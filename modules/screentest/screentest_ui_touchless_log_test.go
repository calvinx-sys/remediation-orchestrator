// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline/pipelinetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestSplitTouchlessLogHostnameFilter(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{"single", "host-a", []string{"host-a"}},
		{"multiple", "host-a,host-b,host-c", []string{"host-a", "host-b", "host-c"}},
		{"whitespace and empty entries collapse", " host-a ,, host-b ,", []string{"host-a", "host-b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := splitTouchlessLogHostnameFilter(tc.value)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("splitTouchlessLogHostnameFilter(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

// TestTouchlessLogSQL_HostnameFilterMatchesAny proves a comma-separated hostname filter (as
// built by the missing-badge link) becomes an ANY() match over all hostnames, not just the
// first -- the same query path a single-hostname link already exercises.
func TestTouchlessLogSQL_HostnameFilterMatchesAny(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.New().String())

	parts, err := touchlessLogSQL(ctx, htmlutil.TableRequest{
		Filters: map[string]string{"hostname": "host-a, host-b"},
	}, &Module{pool: pool}, pipeline.TouchlessPipelineScope())
	if err != nil {
		t.Fatalf("touchlessLogSQL: %v", err)
	}

	wantHostnames := []string{"host-a", "host-b"}
	gotHostnames, ok := parts.args["filter_hostname"].([]string)
	if !ok || !reflect.DeepEqual(gotHostnames, wantHostnames) {
		t.Fatalf("args[filter_hostname] = %v, want %v", parts.args["filter_hostname"], wantHostnames)
	}
	if !strings.Contains(parts.whereSQL, "= ANY(@filter_hostname)") {
		t.Fatalf("whereSQL = %q, want it to contain an ANY(@filter_hostname) match", parts.whereSQL)
	}
}

// TestTouchlessLogSQL_LatestOnlyOverridesOrder proves latest_only forces the fixed
// (hostname, created_at DESC) order DISTINCT ON requires, regardless of any sort/group the
// request also asked for.
func TestTouchlessLogSQL_LatestOnlyOverridesOrder(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := withTouchlessLogLatestOnly(tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.New().String()), true)

	parts, err := touchlessLogSQL(ctx, htmlutil.TableRequest{
		SortColumn: "phase",
		GroupBy:    "domain_name",
	}, &Module{pool: pool}, pipeline.TouchlessPipelineScope())
	if err != nil {
		t.Fatalf("touchlessLogSQL: %v", err)
	}
	if !parts.latestOnly {
		t.Fatal("parts.latestOnly = false, want true")
	}
	wantOrder := "ORDER BY t.hostname ASC, t.created_at DESC"
	if parts.orderSQL != wantOrder {
		t.Fatalf("orderSQL = %q, want %q", parts.orderSQL, wantOrder)
	}
}

// TestTouchlessLogGetData_LatestOnlyCollapsesToOneRowPerHostname proves latest_only mode
// returns exactly one row per hostname -- the most recent transition -- instead of every
// matching row, since a hostname can accumulate hundreds of them over its history.
func TestTouchlessLogGetData_LatestOnlyCollapsesToOneRowPerHostname(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)

	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-many", "many-transitions-host",
		pipeline.NodeTransitionPhaseStarted, pipeline.PhaseSNST, pipeline.PhaseStatusInProgress, pipeline.PhaseSNST)
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-many", "many-transitions-host",
		pipeline.NodeTransitionPhasePassed, pipeline.PhaseSNST, pipeline.PhaseStatusPassed, pipeline.PhaseMNST)
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-many", "many-transitions-host",
		pipeline.NodeTransitionMovedToNextPhaseReservation, pipeline.PhaseMNST, pipeline.PhaseStatusDiscovered, pipeline.PhaseMNST)
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-other", "other-host",
		pipeline.NodeTransitionPhaseStarted, pipeline.PhaseSNST, pipeline.PhaseStatusInProgress, pipeline.PhaseSNST)

	provider := &touchlessLogProvider{module: &Module{pool: pool}}
	data, err := provider.GetData(withTouchlessLogLatestOnly(ctx, true), htmlutil.TableRequest{
		Page:     1,
		PageSize: 50,
		Filters:  map[string]string{"hostname": "many-transitions-host,other-host"},
	})
	if err != nil {
		t.Fatalf("GetData: %v", err)
	}
	if data.TotalItems != 2 {
		t.Fatalf("TotalItems = %d, want 2 (one per hostname)", data.TotalItems)
	}
	if len(data.Rows) != 2 {
		t.Fatalf("len(Rows) = %d, want 2", len(data.Rows))
	}

	rowByHostname := map[string]map[string]any{}
	for _, row := range data.Rows {
		m, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row = %#v, want map[string]any", row)
		}
		rowByHostname[m["hostname"].(string)] = m
	}
	many, ok := rowByHostname["many-transitions-host"]
	if !ok {
		t.Fatal("missing row for many-transitions-host")
	}
	wantTransitionType := string(pipeline.NodeTransitionMovedToNextPhaseReservation)
	if many["transition_type"] != wantTransitionType {
		t.Fatalf("many-transitions-host transition_type = %v, want %q (the last transition applied)", many["transition_type"], wantTransitionType)
	}
}

// TestTouchlessLogGetData_IsMissingColumnAndFilter proves is_missing is computed live per row
// (not from a caller-supplied snapshot) and that filter_is_missing=true restricts the result
// set to exactly that set -- the behavior the MISSING tile's link now depends on instead of
// enumerating a capped hostname list itself.
func TestTouchlessLogGetData_IsMissingColumnAndFilter(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)

	registerNode := func(datacenterNodeID, hostname string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO datacenter_nodes (tenant_uuid, datacenter_node_id, cluster_id, hostname, version, sync_status, last_synced_at)
			VALUES ($1, $2, 'test-cluster', $3, 0, 'current'::sync_status_enum, now())
		`, tenantUUID, datacenterNodeID, hostname); err != nil {
			t.Fatalf("register node %s: %v", hostname, err)
		}
	}

	// Live-placed in the SNST/MNST reservation -> not missing.
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-live", "live-host",
		pipeline.NodeTransitionMovedToNextPhaseReservation, pipeline.PhaseSNST, pipeline.PhaseStatusDiscovered, pipeline.PhaseSNST)
	placeTouchlessNodesInSlurmReservation(t, ctx, pool, touchlessPipelineSNSTMNSTReservation, "live-host")
	registerNode("dcn-live", "live-host")

	// Registered (node-live) but never placed -> missing.
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-stale", "stale-host",
		pipeline.NodeTransitionMovedToNextPhaseReservation, pipeline.PhaseSNST, pipeline.PhaseStatusDiscovered, pipeline.PhaseSNST)
	registerNode("dcn-stale", "stale-host")

	// Registered (node-live) but never placed, in a different phase -> missing, proving the
	// column reflects the flattened set across every tracked phase, not just SNST.
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRun.ID, "dcn-mrst-stale", "mrst-stale-host",
		pipeline.NodeTransitionPhaseStarted, pipeline.PhaseMRST, pipeline.PhaseStatusInProgress, pipeline.PhaseMRST)
	registerNode("dcn-mrst-stale", "mrst-stale-host")

	module := &Module{pool: pool, slurmProvider: &mockSlurmProvider{}}
	provider := &touchlessLogProvider{module: module}

	t.Run("unfiltered rows carry a per-row is_missing value", func(t *testing.T) {
		data, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page:     1,
			PageSize: 50,
			Filters:  map[string]string{"hostname": "live-host,stale-host,mrst-stale-host"},
		})
		if err != nil {
			t.Fatalf("GetData: %v", err)
		}
		isMissingByHostname := map[string]bool{}
		for _, row := range data.Rows {
			m, ok := row.(map[string]any)
			if !ok {
				t.Fatalf("row = %#v, want map[string]any", row)
			}
			isMissingByHostname[m["hostname"].(string)] = m["is_missing"].(bool)
		}
		if isMissingByHostname["live-host"] {
			t.Error("live-host is_missing = true, want false (placed in its live reservation)")
		}
		if !isMissingByHostname["stale-host"] {
			t.Error("stale-host is_missing = false, want true (never placed)")
		}
		if !isMissingByHostname["mrst-stale-host"] {
			t.Error("mrst-stale-host is_missing = false, want true (never placed, different phase)")
		}
	})

	t.Run("filter_is_missing=true restricts to the missing set", func(t *testing.T) {
		data, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page:     1,
			PageSize: 50,
			Filters:  map[string]string{"hostname": "live-host,stale-host", "is_missing": "true"},
		})
		if err != nil {
			t.Fatalf("GetData: %v", err)
		}
		if data.TotalItems != 1 {
			t.Fatalf("TotalItems = %d, want 1", data.TotalItems)
		}
		if len(data.Rows) != 1 {
			t.Fatalf("len(Rows) = %d, want 1", len(data.Rows))
		}
		row, ok := data.Rows[0].(map[string]any)
		if !ok {
			t.Fatalf("row = %#v, want map[string]any", data.Rows[0])
		}
		if row["hostname"] != "stale-host" {
			t.Fatalf("hostname = %v, want stale-host", row["hostname"])
		}
	})
}

// the log shows the transitions of the pipeline the request names, landing on
// the first registered pipeline as the results views do, and none in the
// manual view since only a pipeline records transitions
func TestTouchlessLogHonoursPipeline(t *testing.T) {
	t.Parallel()
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineSpecScope(), pipeline.E2ETouchlessSpecPipelineTag, nil)
	touchlessRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)
	specRun := createPipelineRunForUITest(t, ctx, pool, tenantUUID, pipeline.TouchlessPipelineSpecScope())
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, touchlessRun.ID, "dcn-touchless", "touchless-host",
		pipeline.NodeTransitionPhaseStarted, pipeline.PhaseSNST, pipeline.PhaseStatusInProgress, pipeline.PhaseSNST)
	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, specRun.ID, "dcn-spec", "spec-host",
		pipeline.NodeTransitionPhaseStarted, pipeline.PhaseSNST, pipeline.PhaseStatusInProgress, pipeline.PhaseSNST)
	module := &Module{logger: slogt.New(t), pool: pool}
	provider := &touchlessLogProvider{module: module}

	tests := []struct {
		name          string
		pipeline      string
		wantHostnames []string
	}{
		// e2e_touchless_pipeline sorts ahead of e2e_touchless_spec_pipeline
		{name: "omitted lands on the first registered", pipeline: "", wantHostnames: []string{"touchless-host"}},
		{name: "named pipeline", pipeline: pipeline.E2ETouchlessSpecPipelineTag, wantHostnames: []string{"spec-host"}},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := htmlutil.TableRequest{Page: 1, PageSize: 50, Filters: map[string]string{screenTestPipelineQueryParam: tt.pipeline}}
			data, err := provider.GetData(ctx, req)
			if err != nil {
				t.Fatalf("GetData: %v", err)
			}
			gotHostnames := []string{}
			for _, row := range data.Rows {
				gotHostnames = append(gotHostnames, row.(map[string]any)["hostname"].(string))
			}
			if data.TotalItems != len(tt.wantHostnames) || !reflect.DeepEqual(gotHostnames, tt.wantHostnames) {
				t.Errorf("rows = %v (total %d), want %v", gotHostnames, data.TotalItems, tt.wantHostnames)
			}

			req.GroupBy = "domain_name"
			grouped, err := provider.GetGroupedData(ctx, req)
			if err != nil {
				t.Fatalf("GetGroupedData: %v", err)
			}
			if len(grouped.Rows) != len(tt.wantHostnames) {
				t.Errorf("grouped rows = %d, want %d", len(grouped.Rows), len(tt.wantHostnames))
			}
		})
	}

	t.Run("unknown or contradicting view is refused", func(t *testing.T) {
		t.Parallel()
		for _, query := range []string{
			"?pipeline=unknown",
			// none names no registered pipeline here and is not the manual view
			"?pipeline=none",
			"?pipeline=" + pipeline.E2ETouchlessSpecPipelineTag + "&view=others",
			"?view=none",
		} {
			rec := httptest.NewRecorder()
			module.handleTouchlessPipelineLog(rec, httptest.NewRequest(http.MethodGet, touchlessLogBasePath+query, nil).WithContext(ctx))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s: status = %d, want 400: %s", query, rec.Code, rec.Body.String())
			}
		}
	})

	// an empty manual view under a selector naming a pipeline would read as
	// that pipeline having no transitions
	t.Run("manual view is refused on the page and its table requests", func(t *testing.T) {
		t.Parallel()
		for _, tableRequest := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, touchlessLogBasePath+"?view=others&page=1", nil).WithContext(ctx)
			if tableRequest {
				req.Header.Set("HX-Request", "true")
			}
			rec := httptest.NewRecorder()
			module.handleTouchlessPipelineLog(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("table request %v: status = %d, want 400: %s", tableRequest, rec.Code, rec.Body.String())
			}
			if want := "has no view=others view"; !strings.Contains(rec.Body.String(), want) {
				t.Errorf("table request %v: body = %q, want it to contain %q", tableRequest, rec.Body.String(), want)
			}
		}
	})
}

func TestTouchlessLogPageOffersRegisteredPipelines(t *testing.T) {
	t.Parallel()
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.New().String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineSpecScope(), pipeline.E2ETouchlessSpecPipelineTag, nil)
	module := &Module{logger: slogt.New(t), pool: pool}

	rec := httptest.NewRecorder()
	module.handleTouchlessPipelineLog(rec, httptest.NewRequest(http.MethodGet, touchlessLogBasePath+"?pipeline="+pipeline.E2ETouchlessSpecPipelineTag+"&latest_only=true&hostname=host-a&page=2", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := strings.Join(strings.Fields(rec.Body.String()), " ")
	for _, want := range []string{
		`aria-label="ScreenTest results view"`,
		`value="` + touchlessLogBasePath + `?hostname=host-a&amp;latest_only=true&amp;pipeline=` + pipeline.E2ETouchlessPipelineTag + `" >`,
		`value="` + touchlessLogBasePath + `?hostname=host-a&amp;latest_only=true&amp;pipeline=` + pipeline.E2ETouchlessSpecPipelineTag + `" selected`,
		"Showing " + pipeline.E2ETouchlessSpecPipelineTag + " pipeline transitions.",
		`hx-get="` + touchlessLogBasePath + `?hostname=host-a&amp;latest_only=true"`,
	} {
		if count := strings.Count(body, want); count != 1 {
			t.Errorf("page contains %q %d times, want once", want, count)
		}
	}
	// the selector and its help only, so unrelated page text cannot match
	_, selector, _ := strings.Cut(body, `data-testid="screen-test-results-view"`)
	selector, _, _ = strings.Cut(selector, "</section>")
	for _, unwanted := range []string{"view=others", "Manual / Other", "runs", "resets"} {
		if strings.Contains(selector, unwanted) {
			t.Errorf("selector contains %q, want no manual view or run wording", unwanted)
		}
	}
}

func TestTouchlessLogPhaseFilterOffersSelectedSpecPhases(t *testing.T) {
	t.Parallel()
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.New().String())
	domain := func(name pipeline.PhaseType) pipeline.SpecPhase {
		return pipeline.SpecPhase{Name: name, ScopeLevel: pipeline.ScopeLevelDomain}
	}
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, []pipeline.SpecPhase{
		domain(pipeline.PhaseSNST), domain(pipeline.PhaseMNST),
	})
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineSpecScope(), pipeline.E2ETouchlessSpecPipelineTag, []pipeline.SpecPhase{
		domain(pipeline.PhaseSNST),
		{Name: pipeline.PhaseFastInRack, ScopeLevel: pipeline.ScopeLevelRack},
	})
	module := &Module{logger: slogt.New(t), pool: pool}

	for _, tt := range []struct {
		pipeline string
		want     []string
		unwanted []string
	}{
		// a phase outside the template is offered by its name
		{pipeline: pipeline.E2ETouchlessSpecPipelineTag, want: []string{"SNST", "FAST_IN_RACK", "NONE"}, unwanted: []string{"MNST"}},
		{pipeline: pipeline.E2ETouchlessPipelineTag, want: []string{"SNST", "MNST", "NONE"}, unwanted: []string{"FAST_IN_RACK"}},
	} {
		rec := httptest.NewRecorder()
		module.handleTouchlessPipelineLog(rec, httptest.NewRequest(http.MethodGet, touchlessLogBasePath+"?pipeline="+tt.pipeline, nil).WithContext(ctx))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200: %s", tt.pipeline, rec.Code, rec.Body.String())
		}
		body := strings.Join(strings.Fields(rec.Body.String()), " ")
		for _, phase := range tt.want {
			if !strings.Contains(body, `<option value="`+phase+`"`) {
				t.Errorf("%s: phase filter does not offer %s", tt.pipeline, phase)
			}
		}
		for _, phase := range tt.unwanted {
			if strings.Contains(body, `<option value="`+phase+`"`) {
				t.Errorf("%s: phase filter offers %s, which its spec does not run", tt.pipeline, phase)
			}
		}
	}
}
