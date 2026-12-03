// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package htmlutil

import (
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantfetchtest"
)

func TestCancelUsesTenantAwareFetch(t *testing.T) {
	action := Cancel("/workflow/cancel", "RUNNING", ExtractWorkflowIDs)
	source := string(action.OnClickFn("workflow-1", "run-1"))
	tenantfetchtest.AssertSource(t, "cancel handler", source)
	for _, want := range []string{"window.maestro.fetch('/workflow/cancel'", "method:'POST'", "'Content-Type':'application/json'", "workflow_id:'workflow-1'", "run_id:'run-1'"} {
		if !strings.Contains(source, want) {
			t.Errorf("cancel handler missing %q: %s", want, source)
		}
	}
}

func TestAuthorizedTemporalUIBaseURLRequiresSiteAdmin(t *testing.T) {
	const baseURL = "https://temporal.example/"
	ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{TemporalUIBaseURL: baseURL})
	if got := AuthorizedTemporalUIBaseURL(ctx); got != "" {
		t.Fatalf("non-admin Temporal URL = %q, want empty", got)
	}

	ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
		return scope == rbac.ScopeSiteAdmin
	})
	if got := AuthorizedTemporalUIBaseURL(ctx); got != baseURL {
		t.Fatalf("site admin Temporal URL = %q, want %q", got, baseURL)
	}
}

func TestTemporalActionIsHiddenFromTableWithoutBaseURL(t *testing.T) {
	rowAction := NewRowAction(TemporalWorkflow("", ExtractWorkflowIDs))
	if !rowAction.HiddenFromTable {
		t.Fatal("expected Temporal action to be hidden from the table without a Temporal URL")
	}
}

func TestExtractNestedWorkflowIDsUsesSnakeCaseKeysOnly(t *testing.T) {
	extract := ExtractNestedWorkflowIDs("workflow_info")

	wfID, runID := extract(map[string]any{
		"workflow_info": map[string]any{
			"workflow_id": "wf-snake",
			"run_id":      "run-snake",
		},
	})
	if wfID != "wf-snake" || runID != "run-snake" {
		t.Fatalf("expected snake_case IDs, got workflow=%q run=%q", wfID, runID)
	}

	wfID, runID = extract(map[string]any{
		"workflow_info": map[string]any{
			"workflowID": "wf-camel",
			"runID":      "run-camel",
		},
	})
	if wfID != "" || runID != "" {
		t.Fatalf("expected empty IDs for camelCase keys, got workflow=%q run=%q", wfID, runID)
	}
}

func TestTemporalActionAddsExternalLinkAttrsAndDisableReason(t *testing.T) {
	rowAction := NewRowAction(TemporalWorkflow("https://temporal.example/", ExtractWorkflowIDs))

	validRow := map[string]any{
		"workflow_id": "wf-1",
		"run_id":      "run-1",
	}
	if href := rowAction.Href(validRow); href != "https://temporal.example/workflows/wf-1/run-1/history" {
		t.Fatalf("unexpected temporal href: %q", href)
	}
	attrs := rowAction.HtmlAttrs(validRow)
	if attrs["target"] != "_blank" {
		t.Fatalf("expected target=_blank, got %q", attrs["target"])
	}
	if attrs["rel"] != "noopener noreferrer" {
		t.Fatalf("expected rel noopener noreferrer, got %q", attrs["rel"])
	}
	if reason := rowAction.DisableReason(validRow); reason != "" {
		t.Fatalf("expected no disable reason for valid row, got %q", reason)
	}

	colonRow := map[string]any{
		"workflow_id": "wf-abc.start:123",
		"run_id":      "run-2",
	}
	if href := rowAction.Href(colonRow); href != "https://temporal.example/workflows/wf-abc.start%3A123/run-2/history" {
		t.Fatalf("expected path-escaped temporal href, got %q", href)
	}

	invalidRow := map[string]any{
		"workflow_id": "wf-1",
	}
	if href := rowAction.Href(invalidRow); href != "" {
		t.Fatalf("expected empty href for invalid row, got %q", href)
	}
	if reason := rowAction.DisableReason(invalidRow); reason == "" {
		t.Fatal("expected disable reason when run_id is missing")
	}
}

func TestAnalysisActionEncodesQueryAndStaysInCurrentTab(t *testing.T) {
	rowAction := NewRowAction(Analysis(ExtractWorkflowIDs))
	row := map[string]any{
		"workflow_id": "workflow/one?state=running",
		"run_id":      "run&one",
	}

	if href := rowAction.Href(row); href != "/script/analysis?run_id=run%26one&workflow_id=workflow%2Fone%3Fstate%3Drunning" {
		t.Fatalf("unexpected analysis href: %q", href)
	}
	if rowAction.HtmlAttrs != nil {
		t.Fatal("expected no new-window attributes for internal analysis link")
	}
}

func TestWorkflowAnalysisDownloadActionEncodesIdentity(t *testing.T) {
	action := NewRowAction(DownloadWorkflowAnalysis(ExtractWorkflowIDs))
	row := map[string]any{"workflow_id": "workflow/one?state=running", "run_id": "run&one"}
	if got := action.Href(row); got != "/api/v1/script/debug/download?run_id=run%26one&workflow_id=workflow%2Fone%3Fstate%3Drunning" {
		t.Errorf("download URL = %q", got)
	}
	if got, ok := action.HtmlAttrs(row)["download"]; !ok || got != "" {
		t.Errorf("download attribute = %q, present = %t; want server-selected filename", got, ok)
	}
	if action.DisableReason(map[string]any{}) == "" {
		t.Error("download should be disabled without a workflow ID")
	}
}
