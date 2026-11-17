// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/temporal"
)

func TestAgentCallApprovalUndecodableSignalPreservesBounds(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		name := "deadline"
		if cancel {
			name = "cancellation"
		}
		t.Run(name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()")
			f.mod.config.WorkflowTimeout = 5 * time.Second
			f.env.RegisterDelayedCallback(func() {
				// The protobuf converter cannot decode this payload into json.RawMessage.
				f.env.SignalWorkflow("approve-deny-call", &commonpb.WorkflowExecution{WorkflowId: "not-an-approval"})
			}, time.Second)
			bound := 5 * time.Second
			if cancel {
				bound = 2 * time.Second
				f.env.RegisterDelayedCallback(f.env.CancelWorkflow, bound)
			}
			// Release a blocking receive after the bound so a regression fails promptly.
			f.env.RegisterDelayedCallback(func() { f.vote("does-not-match", "approve") }, 6*time.Second)
			start := f.env.Now()
			f.env.ExecuteWorkflow(f.mod.AgentWorkflow, f.args)
			err := f.env.GetWorkflowError()
			if cancel {
				if !temporal.IsCanceledError(err) {
					t.Fatalf("error=%v, want cancellation", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var result AgentWorkflowResults
				if err := f.env.GetWorkflowResult(&result); err != nil {
					t.Fatal(err)
				}
				if result.Choice != "TIMEOUT" {
					t.Fatalf("choice=%q, want TIMEOUT", result.Choice)
				}
			}
			if f.effects != 0 {
				t.Fatalf("undecodable approval executed %d effects", f.effects)
			}
			if elapsed := f.env.Now().Sub(start); elapsed > bound {
				t.Fatalf("undecodable signal delayed termination: elapsed=%s bound=%s", elapsed, bound)
			}
			if state := f.state(); state.Pending != nil {
				t.Fatalf("pending approval survived termination: %+v", state)
			}
		})
	}
}
