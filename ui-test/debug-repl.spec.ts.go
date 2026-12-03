// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/replserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const otherUserREPLSessionName = "other-user-session"

func init() {
	RegisterBeforeEnvStartedSetup("debug-repl.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
		}
	})

	RegisterAfterEnvStartedSetup("debug-repl.spec.ts", func(env *integration.TestEnvironment) {
		ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())
		ctx = tenantcontext.WithTenantIDInContext(ctx, tenant.DefaultTenantID)
		temporalClient := env.TemporalService.GetClient()

		otherUserRun, err := env.TenantWorkflowExecutor.Execute(ctx, temporalClient, workflowexec.TenantStartRequest{
			ID: workflowexec.AutoID(),
			Options: client.StartWorkflowOptions{
				TaskQueue: core.ScriptWorkflowName,
				TypedSearchAttributes: temporal.NewSearchAttributes(
					temporal.NewSearchAttributeKeyKeyword("CreatedBy").ValueSet("other-user@example.com"),
				),
			},
		}, "repl_session", replserver.REPLWorkflowArgs{
			UserID:      "other-user@example.com",
			SessionName: otherUserREPLSessionName,
		})
		if err != nil {
			env.T.Fatalf("Failed to start other-user REPL workflow: %v", err)
		}
		otherUserWorkflowID := otherUserRun.GetID()

		workflowRun, err := env.TenantWorkflowExecutor.Execute(ctx, temporalClient, workflowexec.TenantStartRequest{
			ID: workflowexec.AutoID(),
			Options: client.StartWorkflowOptions{
				TaskQueue: core.ScriptWorkflowName,
			},
		}, "repl_session", replserver.REPLWorkflowArgs{
			UserID: "test-user",
		})
		if err != nil {
			env.T.Fatalf("Failed to start REPL workflow: %v", err)
		}
		workflowID := workflowRun.GetID()

		code := `def greet(name):
    return "hello " + name

greet("world")`
		err = replserver.SendMessageSignal(ctx, temporalClient, workflowID, code, "test-user")
		if err != nil {
			env.T.Fatalf("Failed to send message signal: %v", err)
		}

		// The REPL workflow processes signals sequentially — executeCode blocks until
		// the cell completes before the next signal is dispatched. Sending !exit after
		// the code signal and waiting for the workflow to finish is therefore sufficient
		// to guarantee the cell has been executed and its CellEvents recorded.
		err = replserver.SendMessageSignal(ctx, temporalClient, workflowID, "!exit", "test-user")
		if err != nil {
			env.T.Fatalf("Failed to send exit signal: %v", err)
		}
		if err = workflowRun.Get(ctx, nil); err != nil {
			env.T.Fatalf("REPL workflow did not complete: %v", err)
		}

		queryVal, err := temporalClient.QueryWorkflow(ctx, workflowID, "", "messages")
		if err != nil {
			env.T.Fatalf("Failed to query workflow messages: %v", err)
		}
		var messages []replserver.ChatMessage
		if err = queryVal.Get(&messages); err != nil {
			env.T.Fatalf("Failed to decode workflow messages: %v", err)
		}

		var cellMessageID string
		for _, msg := range messages {
			if msg.Kind == replserver.MessageKindExecutionOutput &&
				msg.ExecutionStatus != replserver.ExecutionStatusPending {
				cellMessageID = msg.ID
				break
			}
		}
		if cellMessageID == "" {
			env.T.Fatal("no executed cell message found after workflow completed")
		}

		PassDataToPlaywrightTest(env.T, "debug-repl.spec.ts", map[string]string{
			"REPL_WORKFLOW_ID":             workflowID,
			"REPL_CELL_MESSAGE_ID":         cellMessageID,
			"OTHER_USER_REPL_WORKFLOW_ID":  otherUserWorkflowID,
			"OTHER_USER_REPL_SESSION_NAME": otherUserREPLSessionName,
		})
		env.T.Logf("Seeded REPL_WORKFLOW_ID=%s REPL_CELL_MESSAGE_ID=%s OTHER_USER_REPL_WORKFLOW_ID=%s",
			workflowID, cellMessageID, otherUserWorkflowID)
	})
}
