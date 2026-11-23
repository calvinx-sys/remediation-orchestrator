// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"
)

const (
	approvalStateQueryName      = "agent-approval-state"
	approveCallSignalName       = "approve-deny-call"
	agentCallApprovalVersionKey = "agent-call-approval"
)

// ApprovalState exposes the live approval protocol and a proposal only while awaiting a decision.
type ApprovalState struct {
	ProtocolVersion int              `json:"protocol_version"`
	Pending         *ApprovalRequest `json:"pending"`
}

// ApprovalRequest binds a decision to one proposal, including repeated proposals with identical code.
type ApprovalRequest struct {
	CallID    string `json:"call_id"`
	ToolName  string `json:"tool_name"`
	Code      string `json:"code"`
	Iteration int    `json:"iteration"`
	// Offer lists the choices this question may be answered with, narrowest
	// first (grants.go); empty means the one call only, as before. Cluster and
	// Workflow say what a wider choice would hold for, and MaxTTLHours how long
	// a remembered approval lives.
	Offer       []string `json:"offer,omitempty"`
	Cluster     string   `json:"cluster,omitempty"`
	Workflow    string   `json:"workflow,omitempty"`
	MaxTTLHours int      `json:"max_ttl_hours,omitempty"`
}

// ApprovalDecision authorizes or rejects only the proposal identified by CallID.
// Approver and ApprovedAt are filled by the route that accepted the decision
// (the signed-in caller and the server's clock); the workflow records them and
// never uses them to bind the decision, which is the call ID's job.
type ApprovalDecision struct {
	CallID     string    `json:"call_id"`
	Decision   string    `json:"decision"`
	Approver   string    `json:"approver,omitempty"`
	ApprovedAt time.Time `json:"approved_at,omitzero"`
	// Choice is how far an approval reaches: the one call when empty or "once",
	// or one of the remembered choices the question offered.
	Choice string `json:"choice,omitempty"`
}

func callNeedsApproval(calledTool string, requireApproval bool, tools map[string]*RegisteredTool) bool {
	if tool, ok := tools[calledTool]; ok && !tool.ApprovalRequired {
		return false
	}
	return requireApproval
}

func callExecutionError(ctx workflow.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !deadline.IsZero() && !workflow.Now(ctx).Before(deadline) {
		return fmt.Errorf("workflow timed out")
	}
	return nil
}

func awaitCallApproval(ctx workflow.Context, state *ApprovalState, request ApprovalRequest, deadline time.Time) (bool, error) {
	vote, _, err := awaitCallDecision(ctx, state, request, deadline, 0, nil)
	return vote.Decision == "approve", err
}

// awaitCallDecision waits for the vote that names this proposal's call ID and
// returns it. wait, when positive, bounds the wait for this one proposal:
// expired is true when it passed with no valid vote. pending, when set, runs
// once the proposal is exposed as pending, so a caller can announce it. With
// wait zero and pending nil the commands are those of awaitCallApproval before
// this function existed, so recorded histories replay unchanged.
func awaitCallDecision(ctx workflow.Context, state *ApprovalState, request ApprovalRequest, deadline time.Time, wait time.Duration, pending func(ApprovalRequest)) (vote ApprovalDecision, expired bool, err error) {
	if err := callExecutionError(ctx, deadline); err != nil {
		return ApprovalDecision{}, false, err
	}
	channel := workflow.GetSignalChannel(ctx, approveCallSignalName)
	// Votes queued before this proposal cannot authorize it.
	var raw json.RawMessage
	for channel.ReceiveAsync(&raw) {
	}
	if err := workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.NewString() }).Get(&request.CallID); err != nil {
		return ApprovalDecision{}, false, fmt.Errorf("create approval call ID: %w", err)
	}
	state.Pending = &request
	defer func() { state.Pending = nil }()
	if pending != nil {
		pending(request)
	}
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	defer cancelTimer()
	var timer workflow.Future
	if !deadline.IsZero() {
		timer = workflow.NewTimer(timerCtx, deadline.Sub(workflow.Now(ctx)))
	}
	var waitTimer workflow.Future
	if wait > 0 {
		waitTimer = workflow.NewTimer(timerCtx, wait)
	}
	for {
		if err := callExecutionError(ctx, deadline); err != nil {
			return ApprovalDecision{}, false, err
		}
		var vote ApprovalDecision
		valid := false
		waited := false
		selector := workflow.NewSelector(ctx)
		selector.AddReceive(ctx.Done(), func(workflow.ReceiveChannel, bool) {})
		selector.AddReceive(channel, func(ch workflow.ReceiveChannel, _ bool) {
			var payload json.RawMessage
			// A corrupt payload can be dropped by the converter; never block past this selector.
			if !ch.ReceiveAsync(&payload) {
				return
			}
			if json.Unmarshal(payload, &vote) == nil && vote.CallID == request.CallID && (vote.Decision == "approve" || vote.Decision == "deny") {
				valid = true
			}
		})
		if timer != nil {
			selector.AddFuture(timer, func(workflow.Future) {})
		}
		if waitTimer != nil {
			selector.AddFuture(waitTimer, func(workflow.Future) { waited = true })
		}
		selector.Select(ctx)
		// The configured deadline and cancellation take precedence over a simultaneous vote.
		if err := callExecutionError(ctx, deadline); err != nil {
			return ApprovalDecision{}, false, err
		}
		if valid {
			return vote, false, nil
		}
		if waited {
			return ApprovalDecision{}, true, nil
		}
	}
}
