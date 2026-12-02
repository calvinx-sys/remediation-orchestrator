// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
)

// mockHistoryQueryProvider implements historyQueryProvider for tests.
type mockHistoryQueryProvider struct {
	QueryFunc       func(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error)
	SerialEventFunc func(ctx context.Context, serial, clusterID string, before time.Time) (*history.NodeHistory, error)
}

func (m *mockHistoryQueryProvider) Query(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
	if m.QueryFunc != nil {
		return m.QueryFunc(ctx, filter)
	}
	return 0, nil, nil
}

func (m *mockHistoryQueryProvider) LatestSerialEvent(ctx context.Context, serial, clusterID string, before time.Time) (*history.NodeHistory, error) {
	if m.SerialEventFunc != nil {
		return m.SerialEventFunc(ctx, serial, clusterID, before)
	}
	return nil, nil
}

// mockRecidivistCheckerForNodeHistory implements recidivismSummarizer for node history adapter tests.
type mockRecidivistCheckerForNodeHistory struct {
	CheckFunc func(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error)
}

func (m *mockRecidivistCheckerForNodeHistory) RecidivistSummary(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
	if m.CheckFunc != nil {
		return m.CheckFunc(ctx, input)
	}
	return &recidivism.RecidivistStatus{}, nil
}

func TestNewNodeHistoryAdapter(t *testing.T) {
	if got := NewNodeHistoryAdapter(nil, nil); got != nil {
		t.Errorf("NewNodeHistoryAdapter(nil, nil) = %v, want nil", got)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_QueryError(t *testing.T) {
	wantErr := errors.New("query failed")
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 0, nil, wantErr
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{Identifier: "node-01"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("GetNodeHistory: got %v, want error wrapping %v", err, wantErr)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SerialNotFound(t *testing.T) {
	hist := &mockHistoryQueryProvider{}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:     "SN-UNKNOWN",
		IdentifierType: IdentifierTypeSerial,
	})
	if err == nil {
		t.Fatal("expected error for unknown serial, got nil")
	}
	if want := "no history found for serial"; !strings.Contains(err.Error(), want) {
		t.Errorf("GetNodeHistory: got %v, want error containing %q", err, want)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SuccessHostname(t *testing.T) {
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	records := []*history.NodeHistory{
		{
			ID:         1,
			OccurredAt: base,
			Hostname:   "node-01",
			ClusterID:  "cluster-1",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"triage_class": "gpu", "reason": "gpu_temp"},
		},
		{
			ID:         2,
			OccurredAt: base.Add(1 * time.Hour),
			Hostname:   "node-01",
			ClusterID:  "cluster-1",
			EventType:  history.EXITED_BREAKFIX,
			Tags:       map[string]string{},
		},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			if filter.Hostname == "node-01" && filter.Tags == nil {
				return len(records), records, nil
			}
			return 0, nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "node-01",
		ClusterID:  "cluster-1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HostName != "node-01" {
		t.Errorf("HostName = %q, want node-01", result.HostName)
	}
	if result.ClusterID != "cluster-1" {
		t.Errorf("ClusterID = %q, want cluster-1", result.ClusterID)
	}
	if result.CurrentState != "HEALTHY" {
		t.Errorf("CurrentState = %q, want HEALTHY", result.CurrentState)
	}
	if len(result.Events) != 2 {
		t.Errorf("len(Events) = %d, want 2", len(result.Events))
	}
	if result.Summary.TotalBreakfixEntries != 1 {
		t.Errorf("TotalBreakfixEntries = %d, want 1", result.Summary.TotalBreakfixEntries)
	}
	if result.Summary.TimeInBreakfixHours <= 0 {
		t.Errorf("TimeInBreakfixHours = %v, want > 0", result.Summary.TimeInBreakfixHours)
	}
	if result.Summary.IsRecidivist {
		t.Error("IsRecidivist = true, want false (no recidivism module)")
	}
}

func TestNodeHistoryStateBeforeLookback(t *testing.T) {
	cutoff := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	hist := &mockHistoryQueryProvider{QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
		if !filter.FromTime.IsZero() {
			return 0, nil, nil
		}
		if filter.Hostname != "node-01" || filter.ClusterID != "c1" || !filter.ToTime.Equal(cutoff) ||
			filter.SortBy != "occurred_at" || filter.SortOrder != "DESC" || filter.Limit != 1 {
			t.Fatalf("unbounded or misdirected state lookup: %+v", filter)
		}
		return 1, []*history.NodeHistory{{EventType: history.EXITED_BREAKFIX, OccurredAt: cutoff.AddDate(0, 0, -8)}}, nil
	}}
	adapter := nodeHistoryAdapterImpl{historyMod: hist}
	params := NodeHistoryParams{Identifier: "node-01", AsOfTime: cutoff.Format(time.RFC3339)}
	for _, tc := range []struct{ cluster, state string }{{"c1", "HEALTHY"}, {"", "UNKNOWN"}} {
		params.ClusterID = tc.cluster
		got, err := adapter.GetNodeHistory(t.Context(), &params)
		if err != nil || got.CurrentState != tc.state || len(got.Events) != 0 {
			t.Fatalf("cluster %q: state %q, events %v, error %v; want %q and no events", tc.cluster, got.CurrentState, got.Events, err, tc.state)
		}
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SerialResolved(t *testing.T) {
	// The serial's state comes from its own latest event, not from a later user of the hostname.
	hostnameRecords := []*history.NodeHistory{
		{
			ID:         1,
			OccurredAt: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC),
			Hostname:   "resolved-host",
			ClusterID:  "c1",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"serial_number": "SN123"},
		},
	}
	replacement := &history.NodeHistory{Hostname: "resolved-host", EventType: history.EXITED_BREAKFIX, Tags: map[string]string{"serial_number": "different-serial"}}
	hist := &mockHistoryQueryProvider{
		SerialEventFunc: func(_ context.Context, serial, _ string, _ time.Time) (*history.NodeHistory, error) {
			if serial == "SN123" {
				return hostnameRecords[0], nil
			}
			return nil, nil
		},
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			if filter.Hostname == "resolved-host" {
				return 2, []*history.NodeHistory{hostnameRecords[0], replacement}, nil
			}
			return 0, nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:     "SN123",
		IdentifierType: IdentifierTypeSerial,
		ClusterID:      "c1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HostName != "resolved-host" {
		t.Errorf("HostName = %q, want resolved-host", result.HostName)
	}
	if result.SerialNumber != "SN123" {
		t.Errorf("SerialNumber = %q, want SN123", result.SerialNumber)
	}
	if result.CurrentState != "IN_BREAKFIX" {
		t.Errorf("state after hostname reuse = %q, want IN_BREAKFIX for SN123", result.CurrentState)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_IsRecidivistFromModule(t *testing.T) {
	records := []*history.NodeHistory{
		{Hostname: "n1", ClusterID: "c1", EventType: history.ENTERED_BREAKFIX, OccurredAt: time.Now().Add(-1 * time.Hour), Tags: map[string]string{}},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 1, records, nil
		},
	}
	recidivismCalled := false
	recChecker := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			recidivismCalled = true
			if input.ClusterID != "c1" || input.Hostname != "n1" || input.TimeWindow != (7*24*time.Hour).String() || input.SameClassCountThreshold >= 0 {
				return &recidivism.RecidivistStatus{IsRecidivist: false}, nil
			}
			return &recidivism.RecidivistStatus{IsRecidivist: true}, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: recChecker}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "n1",
		ClusterID:  "c1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if !recidivismCalled {
		t.Error("recidivism RecidivistSummary was not called")
	}
	if !result.Summary.IsRecidivist {
		t.Error("IsRecidivist = false, want true")
	}
}

// The summary uses a window CheckRecidivistInput can parse, ending at
// as_of_time, and the tenant's configured thresholds, and a failed check
// fails the summary.
func TestNodeHistoryAdapter_GetNodeHistory_RecidivismError(t *testing.T) {
	hist := &mockHistoryQueryProvider{}
	wantErr := errors.New("recidivism failed")
	asOf := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	recChecker := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			if window, err := time.ParseDuration(input.TimeWindow); err != nil || window != 48*time.Hour {
				t.Errorf("TimeWindow %q = %v, %v; want 48h", input.TimeWindow, window, err)
			}
			if !input.Now.Equal(asOf) {
				t.Errorf("Now = %s, want as_of_time %s", input.Now, asOf)
			}
			if input.RepeatCount != 0 || input.SameClassCountThreshold >= 0 {
				t.Errorf("thresholds = %d/%d, want the module's", input.RepeatCount, input.SameClassCountThreshold)
			}
			return nil, wantErr
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: recChecker}
	lookback := 2
	_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{Identifier: "n1", ClusterID: "c1", LookbackDays: &lookback, AsOfTime: asOf.Format(time.RFC3339)})
	if !errors.Is(err, wantErr) {
		t.Fatalf("GetNodeHistory error = %v, want %v", err, wantErr)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_IncludeFlags(t *testing.T) {
	records := []*history.NodeHistory{
		{
			Hostname: "n1", ClusterID: "c1", EventType: history.ENTERED_BREAKFIX,
			OccurredAt: time.Now(), Tags: map[string]string{"ticket": "T-1", "status": "OPEN"},
		},
		{
			Hostname: "n1", ClusterID: "c1", EventType: history.DIAGNOSED,
			OccurredAt: time.Now(), Tags: map[string]string{"component": "gpu", "reason": "failed"},
		},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return len(records), records, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}

	// include_* = false or unset: omit tickets, diagnostics, failure_details
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "n1", ClusterID: "c1", IncludeTickets: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if len(result.RecentTickets) != 0 {
		t.Errorf("IncludeTickets=false: got %d recent_tickets, want 0", len(result.RecentTickets))
	}

	// include_* = true: return tickets, diagnostics, failure_details
	result, err = adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:            "n1",
		ClusterID:             "c1",
		IncludeTickets:        boolPtr(true),
		IncludeDiagnostics:    boolPtr(true),
		IncludeFailureDetails: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if len(result.RecentTickets) != 1 || result.RecentTickets[0].ID != "T-1" {
		t.Errorf("IncludeTickets=true: got recent_tickets %v, want [{ID: T-1}]", result.RecentTickets)
	}
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Type != "gpu" {
		t.Errorf("IncludeDiagnostics=true: got %v", result.Diagnostics)
	}
	if len(result.FailureDetails) != 1 {
		t.Errorf("IncludeFailureDetails=true: got %d, want 1", len(result.FailureDetails))
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_LookbackDays(t *testing.T) {
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 0, nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	three := 3
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:   "n1",
		LookbackDays: &three,
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HistoryWindow.LookbackDays != 3 {
		t.Errorf("LookbackDays = %d, want 3", result.HistoryWindow.LookbackDays)
	}
}

func boolPtr(b bool) *bool { return &b }

// A blank identifier is refused before any history or recurrence read, by
// the single tool and per identifier by the batch tool.
func TestNodeHistoryAdapter_GetNodeHistory_RejectsBlankIdentifier(t *testing.T) {
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			t.Errorf("Query(%+v) called for a blank identifier", filter)
			return 0, nil, nil
		},
	}
	rec := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			t.Errorf("RecidivistSummary(%+v) called for a blank identifier", input)
			return &recidivism.RecidivistStatus{}, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: rec}
	blanks := []string{"", " ", "\t\n "}
	for _, id := range blanks {
		for _, idType := range []string{"", IdentifierTypeHostname, IdentifierTypeSerial} {
			_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{Identifier: id, IdentifierType: idType, ClusterID: "c1"})
			if !errors.Is(err, errEmptyNodeHistoryIdentifier) {
				t.Errorf("GetNodeHistory(%q, %q) error = %v, want %v", id, idType, err, errEmptyNodeHistoryIdentifier)
			}
		}
	}

	result, _, err := handleNodeHistoryBatch(adapter)(context.Background(), nil, &NodeHistoryBatchParams{Identifiers: blanks, IdentifierType: IdentifierTypeSerial, ClusterID: "c1"})
	if err != nil {
		t.Fatalf("handleNodeHistoryBatch: %v", err)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("result.Content[0] = %T, want *mcp.TextContent", result.Content[0])
	}
	var batch NodeHistoryBatchResult
	if err := json.Unmarshal([]byte(text.Text), &batch); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(batch.Results) != 0 || len(batch.Errors) != len(blanks) {
		t.Fatalf("batch = %+v, want an error per blank identifier", batch)
	}
	for i, e := range batch.Errors {
		if e.Identifier != blanks[i] || e.Error != errEmptyNodeHistoryIdentifier.Error() {
			t.Errorf("errors[%d] = %+v, want {%q %q}", i, e, blanks[i], errEmptyNodeHistoryIdentifier)
		}
	}
}

func TestNodeHistoryRejectsExplicitZeroCutoffBeforeLookup(t *testing.T) {
	adapter := &nodeHistoryAdapterImpl{}
	_, err := adapter.GetNodeHistory(t.Context(), &NodeHistoryParams{Identifier: "serial", IdentifierType: IdentifierTypeSerial, AsOfTime: "0001-01-01T00:00:00Z"})
	if err == nil {
		t.Fatal("accepted an explicit zero cutoff as an unbounded lookup")
	}
}

// A serial resolves its host by an exact serial_number match as of
// as_of_time, with pattern characters and case kept literal, and the summary
// judges that same literal serial.
func TestNodeHistoryAdapter_GetNodeHistory_SerialIsLiteral(t *testing.T) {
	const serial = `Sn_1%\x`
	asOf := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	resolved := false
	hist := &mockHistoryQueryProvider{
		SerialEventFunc: func(_ context.Context, got, clusterID string, before time.Time) (*history.NodeHistory, error) {
			resolved = true
			if got != serial || !before.Equal(asOf) || clusterID != "c1" {
				t.Errorf("serial lookup = %q in %q before %s, want %q in c1 before %s", got, clusterID, before, serial, asOf)
			}
			return &history.NodeHistory{Hostname: "host-a", ClusterID: "c1"}, nil
		},
	}
	rec := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			if input.Hostname != "host-a" || input.StableIDField != "serial_number" || input.DatacenterNodeID != serial || !input.Now.Equal(asOf) {
				t.Errorf("summary input = %+v, want host-a judged by serial_number %q as of %s", input, serial, asOf)
			}
			return &recidivism.RecidivistStatus{}, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: rec}
	got, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: serial, IdentifierType: IdentifierTypeSerial, ClusterID: "c1", AsOfTime: asOf.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if !resolved || got.HostName != "host-a" || got.SerialNumber != serial {
		t.Errorf("result host/serial = %q/%q (resolved %v), want host-a/%q", got.HostName, got.SerialNumber, resolved, serial)
	}
}
