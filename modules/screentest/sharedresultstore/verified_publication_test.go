// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestPublishVerifiedDispatchInActivity_Envelope(t *testing.T) {
	const contract = `{
  "schema_version": "3.0.0",
  "message_id": "arbitrary-message-id",
  "correlation_id": "dispatch-correlation",
  "test_invocation": {"framework_config": {"run.max_parallel": 2}}
}`
	config := validConfig()
	config.BaseURL = "https://ingest.example.com/posting"
	config.AuthProfile = "exporter"
	client := &fakeFilePoster{
		readFileBodies: true,
		responses:      []httpmodule.Response{{StatusCode: http.StatusCreated, Body: `{"status":"Created"}`}},
		hasAuthProfile: func(name string) bool { return name == "uploader" || name == "exporter" },
	}
	publisher, _ := newTestPublisher(t, &config, client)
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(publisher.PublishVerifiedDispatchInActivity)
	_, err := env.ExecuteActivity(publisher.PublishVerifiedDispatchInActivity, config, contract,
		DocumentIdentity{ID: "arbitrary-message-id", ContentHash: receiptContentHash})
	if err != nil {
		t.Fatalf("export verified dispatch through nested file registries: %v", err)
	}
	if len(client.calls) != 1 || len(client.bodies) != 1 {
		t.Fatalf("POSTs=%d bodies=%d, want one streamed dispatch", len(client.calls), len(client.bodies))
	}
	call := client.calls[0]
	if call.endpoint != config.BaseURL || call.auth != config.AuthProfile || call.contentType != "application/json" {
		t.Fatalf("PostFile arguments = %+v, want configured profile and JSON export", call)
	}
	if len(client.urlChecks) == 0 {
		t.Fatal("publisher did not check the destination authentication policy")
	}
	for _, check := range client.urlChecks {
		if check[0] != config.AuthProfile || check[1] != config.BaseURL {
			t.Fatalf("export checked the wrong authentication destination: %v", check)
		}
	}
	var envelope publicationEnvelope
	if decodeErr := json.Unmarshal([]byte(client.bodies[0]), &envelope); decodeErr != nil {
		t.Fatalf("decode posted body: %v", decodeErr)
	}
	if envelope.Kind != "dispatch" || envelope.DocumentID != "arbitrary-message-id" || envelope.CorrelationID != "dispatch-correlation" || envelope.SchemaVersion != "3.0.0" || envelope.ContentHash != "" || envelope.PublishedAt <= 0 || envelope.Payload != `{"schema_version":"3.0.0","message_id":"arbitrary-message-id","correlation_id":"dispatch-correlation","test_invocation":{"framework_config":{"run.max_parallel":2}}}` {
		t.Fatalf("posted body = %s, want a dispatch envelope carrying the compact document and identity", client.bodies[0])
	}
}

func TestVerifiedPublicationRejectsConflictingReceipt(t *testing.T) {
	for _, record := range []bool{false, true} {
		client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: 409, Body: `{"stored_content_hash":"` + receiptContentHash + `"}`}}}
		assertNonRetryable(t, runVerifiedPublication(t, client, record, DocumentIdentity{ID: "document-1", ContentHash: receiptContentHash}))
		if len(client.calls) != 1 {
			t.Fatalf("conflict retried or selected another destination: %+v", client.calls)
		}
	}
}

func TestVerifiedPublicationValidatesActivitySuppliedIdentity(t *testing.T) {
	for _, check := range []struct {
		name     string
		identity DocumentIdentity
	}{
		{"missing ID", DocumentIdentity{ContentHash: receiptContentHash}},
		{"oversized ID", DocumentIdentity{ID: strings.Repeat("a", 257), ContentHash: receiptContentHash}},
		{"NUL ID", DocumentIdentity{ID: "invalid\x00id", ContentHash: receiptContentHash}},
		{"missing hash", DocumentIdentity{ID: "document"}},
		{"invalid hash", DocumentIdentity{ID: "document", ContentHash: "sha256:" + strings.Repeat("F", 64)}},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := &fakeFilePoster{}
			err := runVerifiedPublication(t, client, true, check.identity)
			assertNonRetryable(t, err)
			if len(client.calls) != 0 {
				t.Fatal("invalid document identity scheduled an HTTP request")
			}
		})
	}
	t.Run("receiver accepts opaque ID", func(t *testing.T) {
		response := acceptedResponse()
		client := &fakeFilePoster{responses: []httpmodule.Response{response}}
		if err := runVerifiedPublication(t, client, true, DocumentIdentity{ID: " ", ContentHash: receiptContentHash}); err != nil {
			t.Fatal(err)
		}
	})
}

func runVerifiedPublication(t *testing.T, client *fakeFilePoster, record bool, identity DocumentIdentity) error {
	t.Helper()
	config := validConfig()
	publisher, env := newTestPublisher(t, &config, client)
	document := scriptrt.NewFile("document.json", "results", "document.json")
	if !record {
		return publisher.PublishVerifiedDispatchInActivity(t.Context(), config, `{}`, identity)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishVerifiedRecordTo(ctx, config, document, identity)
	})
	return env.GetWorkflowError()
}
