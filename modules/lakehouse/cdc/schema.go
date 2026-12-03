// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// schema.go — Databricks connection config + the schema manager that
// auto-creates/evolves Delta tables and columns via the SQL Statement API.
//
// COPIED from the datainsight module (databricks.go, the schemaManager half) so
// the lakehouse module is fully self-contained (no cross-module import). The
// Zerobus REST client, databricksConfigFromModule, and mergeRecordKeys are
// intentionally NOT copied — the CDC path uses the Zerobus Go SDK
// (cdc_zerobus.go) and its own cdcController.databricksConfig(). Deliberate
// duplicate; may diverge from the datainsight original.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
)

// databricksConfig holds the Databricks/Zerobus connection parameters.
type databricksConfig struct {
	ZerobusEndpoint       string
	DatabricksWorkspace   string
	DatabricksWorkspaceID string
	DatabricksCatalog     string
	DatabricksSchema      string
	DatabricksClientID    string
	DatabricksHTTPPath    string
}

// ---------------------------------------------------------------------------
// Schema manager — auto-create tables and columns in Databricks
// ---------------------------------------------------------------------------

type schemaManager struct {
	cfg          databricksConfig
	pat          string
	logger       *slog.Logger
	client       *http.Client
	knownColumns map[string]map[string]bool
	// knownColumnTypes holds, per table DESCRIBE answered for, each column's
	// Delta type as the catalog prints it. Only the drift report reads it (a
	// table this process created has no entry: its types are the mapping's).
	knownColumnTypes  map[string]map[string]string
	schemaInitialized bool
	warehouseID       string
	// pollEvery is the wait between two polls of a statement that is not
	// terminal yet.
	pollEvery time.Duration
}

func newSchemaManager(cfg databricksConfig, pat string, logger *slog.Logger) (*schemaManager, error) {
	if pat == "" {
		return nil, fmt.Errorf("databricks_pat is required for auto-DDL")
	}
	warehouseID := extractWarehouseID(cfg.DatabricksHTTPPath)
	if warehouseID == "" {
		return nil, fmt.Errorf("cannot extract warehouse ID from databricks_http_path: %q", cfg.DatabricksHTTPPath)
	}
	return &schemaManager{
		cfg:              cfg,
		pat:              pat,
		logger:           logger,
		client:           &http.Client{Timeout: 60 * time.Second},
		knownColumns:     make(map[string]map[string]bool),
		knownColumnTypes: make(map[string]map[string]string),
		warehouseID:      warehouseID,
		pollEvery:        3 * time.Second,
	}, nil
}

// extractWarehouseID returns the warehouse id a databricks_http_path names: its
// last segment (/sql/1.0/warehouses/<warehouse-id>, or the id alone). A path
// that ends at the warehouses collection names no warehouse, like an empty
// path or one of slashes only, and the id is empty.
func extractWarehouseID(httpPath string) string {
	parts := strings.Split(strings.TrimRight(httpPath, "/"), "/")
	id := parts[len(parts)-1]
	if id == "warehouses" {
		return ""
	}
	return id
}

type sqlStatementRequest struct {
	WarehouseID string `json:"warehouse_id"`
	Statement   string `json:"statement"`
	WaitTimeout string `json:"wait_timeout"`
}

type sqlStatementResponse struct {
	StatementID string `json:"statement_id"`
	Status      struct {
		State string `json:"state"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	} `json:"status"`
	Manifest *struct {
		Schema struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"schema"`
	} `json:"manifest,omitempty"`
	Result *struct {
		DataArray [][]interface{} `json:"data_array"`
	} `json:"result,omitempty"`
}

// databricksAPIError is a Databricks REST call answered with a status other
// than 200. It keeps the HTTP status and the error_code of the API's JSON
// error body beside the message, so a caller classifies the failure from them
// and not from the message text.
type databricksAPIError struct {
	call   string // which call was refused: the message's prefix
	Status int
	Code   string // the body's error_code; empty when the body carries none
	Body   string
}

func (e *databricksAPIError) Error() string {
	return fmt.Sprintf("%s %d: %s", e.call, e.Status, e.Body)
}

// newDatabricksAPIError builds the error of a non-200 answer. A body that is
// not the API's JSON error (a proxy's page, for instance) leaves Code empty.
func newDatabricksAPIError(call string, status int, body string) *databricksAPIError {
	e := &databricksAPIError{call: call, Status: status, Body: body}
	var parsed struct {
		ErrorCode interface{} `json:"error_code"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil {
		e.Code, _ = parsed.ErrorCode.(string)
	}
	return e
}

// cancelStatement cancels a server-side statement this client is about to
// abandon (local poll budget exhausted or activity cancelled) and HOLDS
// ownership until the statement is CONFIRMED terminal (review 9a4ae0f4 +
// round-2 46663940): the Statement Execution API keeps running an abandoned
// statement, and the dangerous case is a bootstrap TRUNCATE completing after
// a retry/new run already seeded. A fire-and-forget cancel is not enough —
// the cancel POST can be rejected or delayed — so this polls the statement
// to a terminal state (bounded) before returning; an unconfirmed give-up is
// an ERROR naming the statement. Detached context: the caller's is done.
func (sm *schemaManager) cancelStatement(id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	apiURL := strings.TrimRight(sm.cfg.DatabricksWorkspace, "/") + "/api/2.0/sql/statements/" + id + "/cancel"
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+sm.pat)
	if resp, cerr := sm.client.Do(req); cerr != nil {
		sm.logger.Warn("cancel request for abandoned SQL statement failed; polling for terminal state anyway", "statement_id", id, "err", cerr)
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			sm.logger.Warn("cancel request for abandoned SQL statement rejected; polling for terminal state anyway", "statement_id", id, "status", resp.StatusCode)
		}
	}
	// Confirmation loop: the statement may also finish on its own — any
	// terminal state releases ownership.
	for {
		st, gerr := sm.getStatementState(ctx, id)
		if gerr == nil {
			switch st {
			case "SUCCEEDED", "CLOSED", "FAILED", "CANCELED":
				sm.logger.Info("abandoned SQL statement confirmed terminal", "statement_id", id, "state", st)
				return
			}
		}
		select {
		case <-ctx.Done():
			sm.logger.Error("abandoned SQL statement NOT confirmed terminal — it may still execute (e.g. a bootstrap TRUNCATE landing after a newer run seeds)", "statement_id", id)
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// tokenInfo is one entry of the workspace token API's list for the caller.
type tokenInfo struct {
	TokenID      string `json:"token_id"`
	CreationTime int64  `json:"creation_time"`
	ExpiryTime   int64  `json:"expiry_time"`
	Comment      string `json:"comment"`
}

// listTokens returns the caller's personal access tokens (GET /api/2.0/token/list):
// the token in use is not identified by the API, so the caller reasons over the
// set (the nearest expiry is the reminder's trigger).
func (sm *schemaManager) listTokens(ctx context.Context) ([]tokenInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		strings.TrimRight(sm.cfg.DatabricksWorkspace, "/")+"/api/2.0/token/list", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+sm.pat)
	resp, err := sm.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("token list: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, newDatabricksAPIError("token list: HTTP", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		TokenInfos []tokenInfo `json:"token_infos"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("token list: decode: %w", err)
	}
	return out.TokenInfos, nil
}

// getStatementState fetches a statement's current state (GET, no result data).
func (sm *schemaManager) getStatementState(ctx context.Context, id string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		strings.TrimRight(sm.cfg.DatabricksWorkspace, "/")+"/api/2.0/sql/statements/"+id, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+sm.pat)
	resp, err := sm.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("statement poll returned %d", resp.StatusCode)
	}
	var polled sqlStatementResponse
	if err := json.Unmarshal(body, &polled); err != nil {
		return "", err
	}
	return polled.Status.State, nil
}

func (sm *schemaManager) executeSQL(ctx context.Context, statement string) (*sqlStatementResponse, error) {
	reqBody, err := json.Marshal(sqlStatementRequest{
		WarehouseID: sm.warehouseID,
		Statement:   statement,
		WaitTimeout: "30s",
	})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	apiURL := strings.TrimRight(sm.cfg.DatabricksWorkspace, "/") + "/api/2.0/sql/statements"
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("creating SQL request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sm.pat)

	resp, err := sm.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SQL API request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, newDatabricksAPIError("SQL API returned", resp.StatusCode, string(respBody))
	}

	var result sqlStatementResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing SQL response: %w", err)
	}
	return sm.awaitSQLResult(ctx, &result)
}

// awaitSQLResult drives a statement to a TERMINAL state. The initial POST
// long-polls only wait_timeout (30s): against a cold auto-stopped warehouse
// (minutes to start) the statement comes back PENDING — treating that as
// success would let DDL and the bootstrap's phantom-row TRUNCATE silently
// not run. Non-terminal states are polled via GET until they resolve.
func (sm *schemaManager) awaitSQLResult(ctx context.Context, result *sqlStatementResponse) (*sqlStatementResponse, error) {
	deadline := time.Now().Add(10 * time.Minute) // warehouse cold start budget
	for {
		switch result.Status.State {
		case "SUCCEEDED":
			return result, nil
		case "CLOSED":
			// CLOSED means the statement EXECUTED but its result is no longer
			// fetchable — success for completion-only statements (all our DDL:
			// CREATE/ALTER/GRANT/TRUNCATE/CREATE VIEW). Treating it as failure
			// would retry side effects that already ran. Result-consuming
			// callers (DESCRIBE) must check Result != nil themselves.
			sm.logger.Info("SQL statement closed (executed, result expired)", "statement_id", result.StatementID)
			result.Result = nil
			return result, nil
		case "FAILED", "CANCELED":
			errMsg := "unknown error"
			if result.Status.Error != nil {
				errMsg = result.Status.Error.Message
			}
			return nil, fmt.Errorf("SQL %s: %s", strings.ToLower(result.Status.State), errMsg)
		}
		if result.StatementID == "" {
			return nil, fmt.Errorf("SQL statement in state %q with no statement_id to poll", result.Status.State)
		}
		if time.Now().After(deadline) {
			// Cancel before abandoning (review 9a4ae0f4): the server keeps
			// executing an abandoned statement, and a zombie bootstrap
			// TRUNCATE landing after a retried run has already seeded would
			// silently delete rows beyond the new consistent point.
			sm.cancelStatement(result.StatementID)
			return nil, fmt.Errorf("SQL statement %s still %s after poll budget (cancel requested)", result.StatementID, result.Status.State)
		}
		select {
		case <-ctx.Done():
			sm.cancelStatement(result.StatementID) // see the poll-budget note above
			return nil, ctx.Err()
		case <-time.After(sm.pollEvery):
		}
		req, err := http.NewRequestWithContext(ctx, "GET",
			strings.TrimRight(sm.cfg.DatabricksWorkspace, "/")+"/api/2.0/sql/statements/"+result.StatementID, nil)
		if err != nil {
			return nil, fmt.Errorf("creating SQL poll request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+sm.pat)
		resp, err := sm.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				// The caller's context ended during the poll request: the
				// statement is abandoned here as in the wait above, so it is
				// cancelled here too.
				sm.cancelStatement(result.StatementID)
			}
			return nil, fmt.Errorf("SQL poll request failed: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if err != nil {
			// The poll's answer did not arrive whole: the caller's context
			// ended after the headers came, or the connection broke. The
			// statement's state is not known and the statement is abandoned,
			// so it is cancelled before the read's error is returned.
			sm.cancelStatement(result.StatementID)
			return nil, fmt.Errorf("reading SQL poll response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			// A poll the API does not answer leaves the statement's state
			// unknown and the statement abandoned, as in the wait above: it
			// is cancelled before the poll's error is returned.
			sm.cancelStatement(result.StatementID)
			return nil, newDatabricksAPIError("SQL poll returned", resp.StatusCode, string(body))
		}
		var polled sqlStatementResponse
		if err := json.Unmarshal(body, &polled); err != nil {
			return nil, fmt.Errorf("parsing SQL poll response: %w", err)
		}
		result = &polled
	}
}

func (sm *schemaManager) fullTableName(table string) string {
	return fmt.Sprintf("`%s`.`%s`.`%s`", sm.cfg.DatabricksCatalog, sm.cfg.DatabricksSchema, table)
}

func (sm *schemaManager) ensureSchemaAndGrants(ctx context.Context) error {
	if sm.schemaInitialized {
		return nil
	}
	catalog := sm.cfg.DatabricksCatalog
	schema := sm.cfg.DatabricksSchema
	clientID := sm.cfg.DatabricksClientID

	if _, err := sm.executeSQL(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS `%s`.`%s`", catalog, schema)); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	sm.logger.Info("ensured schema exists", "catalog", catalog, "schema", schema)

	if _, err := sm.executeSQL(ctx, fmt.Sprintf("GRANT USE CATALOG ON CATALOG `%s` TO `%s`", catalog, clientID)); err != nil {
		return fmt.Errorf("grant use catalog: %w", err)
	}
	if _, err := sm.executeSQL(ctx, fmt.Sprintf("GRANT USE SCHEMA ON SCHEMA `%s`.`%s` TO `%s`", catalog, schema, clientID)); err != nil {
		return fmt.Errorf("grant use schema: %w", err)
	}
	sm.logger.Info("granted USE CATALOG + USE SCHEMA to SP", "client_id", clientID)

	sm.schemaInitialized = true
	return nil
}

// describeSectionRow reports a DESCRIBE row that is not a column: the blank
// separator, a section header such as "# Partition Information" or
// "# Clustering Information" (it has no data type), or a section's column
// titles ("# col_name", "data_type"). A column whose name starts with "#" has
// a data type, so it is a column.
func describeSectionRow(name, dataType string) bool {
	if name == "" {
		return true
	}
	return strings.HasPrefix(name, "#") && (dataType == "" || dataType == "data_type")
}

func (sm *schemaManager) loadExistingColumns(ctx context.Context, table string) error {
	resp, err := sm.executeSQL(ctx, fmt.Sprintf("DESCRIBE TABLE %s", sm.fullTableName(table)))
	if err != nil {
		// Only a genuine not-found takes the CREATE TABLE path. Any other
		// failure (auth, network, warehouse) must propagate: treating it as
		// "absent" makes CREATE IF NOT EXISTS a no-op and fills the column
		// cache from the requested record — bootstrap then continues past
		// slot creation with a schema view that may not match the real table.
		if strings.Contains(err.Error(), "TABLE_OR_VIEW_NOT_FOUND") {
			sm.knownColumns[table] = make(map[string]bool)
			return nil
		}
		return fmt.Errorf("describe table %s: %w", table, err)
	}
	if resp.Result == nil {
		// CLOSED result (executed, data expired): we cannot know the columns.
		// Fail the attempt rather than guess; the retry re-describes.
		return fmt.Errorf("describe table %s: result expired before it was read", table)
	}

	cols := make(map[string]bool)
	// The types are taken from the column list only: DESCRIBE prints the
	// columns first, and a blank row or a section header starts the
	// partitioning and clustering sections, whose rows are not column types.
	types := make(map[string]string)
	inColumnList := true
	for _, row := range resp.Result.DataArray {
		if len(row) == 0 {
			continue
		}
		colName, _ := row[0].(string)
		dataType, hasType := "", false
		if len(row) > 1 {
			dataType, hasType = row[1].(string)
		}
		if describeSectionRow(colName, dataType) {
			inColumnList = false
			continue
		}
		cols[colName] = true
		if inColumnList && hasType {
			types[colName] = dataType
		}
	}
	sm.knownColumns[table] = cols
	sm.knownColumnTypes[table] = types
	sm.logger.Info("loaded existing columns", "table", table, "count", len(cols))
	return nil
}

// columnType returns the Delta SQL type for a column. Falls back to STRING if
// the column's PG type is unknown (e.g. lakehouse_config_tables, synthetic cols).
func (sm *schemaManager) columnType(col string, colTypes map[string]string) string {
	if pgType, ok := colTypes[col]; ok {
		return pgTypeToDeltaType(pgType)
	}
	return "STRING"
}

// ensureTableAndColumns ensures the Delta table exists with columns matching
// record. Returns newlyCreated=true if this call ran CREATE TABLE; callers
// skip TRUNCATE then to dodge a Delta error on truncating empty tables.
func (sm *schemaManager) ensureTableAndColumns(ctx context.Context, table string, record map[string]interface{}, colTypes map[string]string) (bool, error) {
	if _, ok := sm.knownColumns[table]; !ok {
		if err := sm.loadExistingColumns(ctx, table); err != nil {
			return false, err
		}
	}

	known := sm.knownColumns[table]

	newlyCreated := false
	if len(known) == 0 {
		if err := sm.ensureSchemaAndGrants(ctx); err != nil {
			return false, err
		}

		var colDefs []string
		created := make(map[string]bool)
		for _, col := range sortedKeys(record) {
			colDefs = append(colDefs, fmt.Sprintf("`%s` %s", col, sm.columnType(col, colTypes)))
			created[col] = true
		}

		ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", sm.fullTableName(table), strings.Join(colDefs, ", "))
		sm.logger.Info("creating table", "table", table, "columns", len(colDefs))
		if _, err := sm.executeSQL(ctx, ddl); err != nil {
			return false, fmt.Errorf("create table %s: %w", table, err)
		}
		sm.knownColumns[table] = created
		newlyCreated = true
	}

	// The grant is required by the Zerobus writer and runs UNCONDITIONALLY —
	// for freshly created AND already-existing tables (review thread 04562cb9,
	// round 2). Create-branch-only was a trap that survived a first fix: a
	// grant failure fails the activity, the retry constructs a FRESH schema
	// manager whose DESCRIBE finds the table existing, and the create branch
	// (with the grant inside) never runs again — an in-memory cache eviction
	// cannot reach across instances. GRANT is idempotent, so any ensure that
	// returns success has provably granted, no matter which attempt ran it.
	grant := fmt.Sprintf("GRANT MODIFY, SELECT ON TABLE %s TO `%s`", sm.fullTableName(table), sm.cfg.DatabricksClientID)
	if _, err := sm.executeSQL(ctx, grant); err != nil {
		return false, fmt.Errorf("grant on table %s: %w", table, err)
	}
	if newlyCreated {
		sm.logger.Info("granted MODIFY, SELECT on table to SP", "table", table)
		return true, nil
	}

	var newCols []string
	for col := range record {
		if !known[col] {
			newCols = append(newCols, col)
		}
	}
	if len(newCols) > 0 {
		sort.Strings(newCols)
		for _, col := range newCols {
			alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN `%s` %s", sm.fullTableName(table), col, sm.columnType(col, colTypes))
			sm.logger.Info("adding column", "table", table, "column", col)
			_, err := sm.executeSQL(ctx, alter)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "already exists") {
					known[col] = true // learn it, or this ALTER re-fires on every ensure
					continue
				}
				return false, fmt.Errorf("alter table %s add column %s: %w", table, col, err)
			}
			known[col] = true
		}
	}
	return false, nil
}

func sortedKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
