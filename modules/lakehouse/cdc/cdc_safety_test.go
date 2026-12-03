// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestValidateReplicationDSN(t *testing.T) {
	ok := []string{
		"host=localhost port=5432 user=maestro dbname=maestro replication=database",
		"host=127.0.0.1 dbname=maestro replication=database",
		"host=maestro-postgresql port=5432 user=maestro password=maestro dbname=maestro replication=database",
	}
	for _, dsn := range ok {
		if err := validateReplicationDSN(dsn, nil); err != nil {
			t.Errorf("expected OK for %q, got %v", dsn, err)
		}
	}

	bad := []string{
		"port=5432 dbname=maestro",                                   // no host
		"host=maestro-db-ro.us-west-2.example port=5432",             // remote replica host
		"host=db-cluster-001 dbname=maestro",                         // remote cluster host
		"host=some-remote-host dbname=maestro",                       // not local
		"host=maestro-cluster-rw.maestro.svc.cluster.local dbname=x", // not local
		"host=db.internal.example.com dbname=maestro",                // not local
		"host=10.0.0.5 dbname=maestro",                               // arbitrary IP not allowlisted
	}
	for _, dsn := range bad {
		if err := validateReplicationDSN(dsn, nil); err == nil {
			t.Errorf("expected rejection for %q, got nil", dsn)
		}
	}
}

func TestValidateReplicationDSNConfiguredAllowlist(t *testing.T) {
	allowed := []string{"maestro-cluster-rw", "Maestro-Cluster-RO "} // case+space tolerant

	// An explicitly allowlisted host passes (enabling a real environment is
	// exactly this reviewed values change).
	for _, dsn := range []string{
		"host=maestro-cluster-rw port=5432 user=maestro dbname=maestro replication=database",
		"host=maestro-cluster-ro dbname=maestro",
	} {
		if err := validateReplicationDSN(dsn, allowed); err != nil {
			t.Errorf("expected OK for %q with allowlist, got %v", dsn, err)
		}
	}

	// The configured list REPLACES the built-in local list: local hosts are
	// no longer admitted, and anything else stays refused.
	for _, dsn := range []string{
		"host=maestro-postgresql dbname=maestro", // built-in local, not in the configured list
		"host=localhost dbname=maestro",
		"host=db-cluster-001 dbname=maestro", // remote host not listed
		"port=5432 dbname=maestro",           // no host
	} {
		if err := validateReplicationDSN(dsn, allowed); err == nil {
			t.Errorf("expected rejection for %q with allowlist, got nil", dsn)
		}
	}
}

// Review thread 79efde21: the guard must parse with pgconn's grammar — the
// grammar the runtime actually connects with — so the divergence tricks a
// hand-rolled parser falls for are covered explicitly.
func TestValidateReplicationDSNPgxGrammar(t *testing.T) {
	// Repeated key: libpq semantics = LAST occurrence wins. The old
	// whitespace parser validated the first and pgx dialed the second.
	if err := validateReplicationDSN("host=maestro-postgresql host=evil.example.com dbname=maestro", nil); err == nil {
		t.Error("repeated-host DSN: last host (unallowed) must be rejected")
	}
	if err := validateReplicationDSN("host=evil.example.com host=maestro-postgresql dbname=maestro", nil); err != nil {
		t.Errorf("repeated-host DSN resolving to allowed host rejected: %v", err)
	}
	// Multi-host fallback list: EVERY host must be allowed.
	if err := validateReplicationDSN("host=maestro-postgresql,evil.example.com dbname=maestro", nil); err == nil {
		t.Error("fallback list with unallowed member must be rejected")
	}
	if err := validateReplicationDSN("host=localhost,127.0.0.1 dbname=maestro", nil); err != nil {
		t.Errorf("all-allowed fallback list rejected: %v", err)
	}
	// URL form parses under the same grammar.
	if err := validateReplicationDSN("postgres://maestro@maestro-postgresql:5432/maestro", nil); err != nil {
		t.Errorf("URL-form DSN to allowed host rejected: %v", err)
	}
	if err := validateReplicationDSN("postgres://maestro@evil.example.com:5432/maestro", nil); err == nil {
		t.Error("URL-form DSN to unallowed host must be rejected")
	}
	// Unparseable input fails closed.
	if err := validateReplicationDSN("host==%%% garbage", nil); err == nil {
		t.Error("unparseable DSN must be rejected")
	}
}

func TestQueryDSN(t *testing.T) {
	// replication=database is stripped so a normal query pool can be opened.
	got := queryDSN("host=maestro-postgresql port=5432 user=maestro dbname=maestro replication=database")
	if want := "host=maestro-postgresql port=5432 user=maestro dbname=maestro"; got != want {
		t.Errorf("queryDSN = %q, want %q", got, want)
	}
	// no replication flag -> unchanged
	if in := "host=maestro-postgresql port=5432 dbname=maestro"; queryDSN(in) != in {
		t.Errorf("queryDSN(no repl) changed %q", in)
	}
	// Keep credentials and non-replication parameters when converting a URL
	// to a query connection. No connection is opened by this test.
	for _, scheme := range []string{"postgres", "postgresql"} {
		t.Run(scheme, func(t *testing.T) {
			password := rand.Text() + ":/@?&"
			input := url.URL{
				Scheme:   scheme,
				User:     url.UserPassword("maestro", password),
				Host:     "maestro-postgresql",
				Path:     "/maestro",
				RawQuery: "replication=database&sslmode=disable",
			}
			got, err := url.Parse(queryDSN(input.String()))
			if err != nil {
				t.Fatal("queryDSN returned an invalid URL")
			}
			if got.Query().Has("replication") {
				t.Error("queryDSN kept the replication parameter")
			}
			if got.User == nil {
				t.Fatal("queryDSN removed user information")
			}
			gotPassword, hasPassword := got.User.Password()
			if got.User.Username() != input.User.Username() || !hasPassword || gotPassword != password {
				t.Error("queryDSN changed user information")
			}
			if got.Scheme != input.Scheme || got.Host != input.Host || got.Path != input.Path || got.Query().Get("sslmode") != "disable" {
				t.Error("queryDSN changed the connection target or SSL mode")
			}
			input.RawQuery = "sslmode=disable"
			if queryDSN(input.String()) != input.String() {
				t.Error("queryDSN changed a URL without replication")
			}
		})
	}
}

// The outcome of the drop-only-while-inactive statement, read against the
// slot's row afterwards: gone is dropped; still present because the statement
// matched no row, or because the drop found the slot in use, is held (a
// refusal, not an error); still present after any other failure is an error.
func TestInactiveDropOutcome(t *testing.T) {
	inUse := &pgconn.PgError{Code: "55006", Message: `replication slot "s" is active for PID 42`}
	denied := &pgconn.PgError{Code: "42501", Message: "permission denied"}
	present := slotObs{exists: true, active: true, walStatus: "reserved"}
	for _, tc := range []struct {
		name    string
		dropErr error
		after   slotObs
		dropped bool
		held    bool
		wantErr bool
	}{
		{"dropped, or already gone", nil, slotObs{}, true, false, false},
		{"gone although the statement failed", errors.New("connection reset"), slotObs{}, true, false, false},
		{"active when the row was read: no row matched", nil, present, false, true, false},
		{"acquired between the row's read and the drop", inUse, present, false, true, false},
		{"in use, wrapped", fmt.Errorf("exec: %w", inUse), present, false, true, false},
		{"another failure, slot still present", denied, slotObs{exists: true, walStatus: "reserved"}, false, false, true},
		{"a transport failure, slot still present", errors.New("connection reset"), slotObs{exists: true, walStatus: "reserved"}, false, false, true},
	} {
		dropped, held, err := inactiveDropOutcome("s", tc.dropErr, tc.after)
		if dropped != tc.dropped || held != tc.held || (err != nil) != tc.wantErr {
			t.Errorf("%s: dropped=%v held=%v err=%v, want dropped=%v held=%v error=%v", tc.name, dropped, held, err, tc.dropped, tc.held, tc.wantErr)
		}
		if tc.wantErr && !errors.Is(err, tc.dropErr) {
			t.Errorf("%s: the error does not wrap the statement's: %v", tc.name, err)
		}
	}
}
