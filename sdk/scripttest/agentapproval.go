// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/serviceerror"

	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// The agent module's approval-state query and its approve route, as the run
// page uses them.
const (
	agentApprovalStateQuery = "agent-approval-state"
	agentApprovePathFormat  = "%s/system/agents/%s/approve"
	// testUserEmailHeader is the test server's header for the signed-in user.
	testUserEmailHeader = "X-Test-User-Email"
)

// answerAgentApproval implements env.answer_approval: it waits until an agent
// run of the environment is waiting for a person, then answers the pending
// call through the approve route, the way the run page does. choice is how far
// an approval reaches: the one call by default, or one of the choices the
// question offered (run, workflow, cluster). It returns the tool that was
// waiting and the choices the question offered, so a test can check what it
// approved or denied and what it could have picked.
func (e *execution) answerAgentApproval(env *testenv.Environment) *starlark.Builtin {
	const name = "env.answer_approval"
	// A question stays readable for a moment after its answer was sent; one
	// that this helper answered is not answered twice, or the second answer
	// would be spent on it and the next question would wait for nobody.
	answeredCalls := map[string]struct{}{}
	return starlark.NewBuiltin(name, func(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		decision, actor, timeoutText, choice := "approve", "", "30s", ""
		if err := starlark.UnpackArgs(name, args, kwargs, "decision?", &decision, "actor?", &actor, "timeout?", &timeoutText, "choice?", &choice); err != nil {
			return nil, err
		}
		if decision != "approve" && decision != "deny" {
			return nil, fmt.Errorf("%s: decision must be approve or deny, got %q", name, decision)
		}
		timeout, err := time.ParseDuration(timeoutText)
		if err != nil || timeout <= 0 {
			return nil, fmt.Errorf("%s: timeout must be a positive duration, got %q", name, timeoutText)
		}
		if env.Pool == nil {
			return nil, errors.New(name + " requires a PostgreSQL-backed environment")
		}
		var answered starlark.Value
		err = e.waiting(thread, name, func() error {
			// The timeout bounds the reads and the answer as well as the wait between
			// two looks: a query or a request that stalls ends with it.
			ctx, cancel := context.WithTimeout(env.Context(), timeout)
			defer cancel()
			for {
				value, done, answerErr := answerPendingAgentApproval(ctx, env, decision, actor, choice, answeredCalls)
				if answerErr != nil {
					if ctx.Err() != nil && env.Context().Err() == nil {
						return fmt.Errorf("no approval was answered within %s: %w", timeout, answerErr)
					}
					return answerErr
				}
				if done {
					answered = value
					return nil
				}
				select {
				case <-ctx.Done():
					if envErr := env.Context().Err(); envErr != nil {
						return envErr
					}
					return fmt.Errorf("no agent run asked for an approval within %s", timeout)
				case <-time.After(200 * time.Millisecond):
				}
			}
		})
		if err != nil {
			return nil, err
		}
		return answered, nil
	})
}

// answerPendingAgentApproval answers one pending approval if an agent run is
// waiting. It reports done=false while nothing waits yet. A query that fails
// for any reason other than a run that is gone, and an answer that does not
// decode, are errors: looking again would not change them, and the caller
// would only report that nothing asked for an approval. ctx carries the
// caller's timeout into the two reads and the request.
func answerPendingAgentApproval(ctx context.Context, env *testenv.Environment, decision, actor, choice string, answeredCalls map[string]struct{}) (starlark.Value, bool, error) {
	var workflowID, runID string
	err := env.Pool.QueryRow(ctx, "SELECT workflow_id, run_id FROM agent_runs WHERE waiting_for_approval ORDER BY started_at DESC LIMIT 1").Scan(&workflowID, &runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("find a waiting agent run: %w", err)
	}
	encoded, err := env.TemporalService.GetClient().QueryWorkflow(ctx, workflowID, runID, agentApprovalStateQuery)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			// The run is gone between the two reads; look again.
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read the approval state of %s: %w", workflowID, err)
	}
	var state struct {
		Pending *struct {
			CallID   string   `json:"call_id"`
			ToolName string   `json:"tool_name"`
			Offer    []string `json:"offer"`
		} `json:"pending"`
	}
	if decodeErr := encoded.Get(&state); decodeErr != nil {
		return nil, false, fmt.Errorf("decode the approval state of %s: %w", workflowID, decodeErr)
	}
	if state.Pending == nil {
		return nil, false, nil
	}
	if _, answered := answeredCalls[state.Pending.CallID]; answered {
		return nil, false, nil
	}
	form := url.Values{"run_id": {runID}, "decision": {decision}, "call_id": {state.Pending.CallID}}
	if choice != "" {
		form.Set("choice", choice)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf(agentApprovePathFormat, env.ServerURL, url.PathEscape(workflowID)), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if actor != "" {
		// The approve route records the signed-in user as the approver; the test
		// server takes that user from this header.
		request.Header.Set(testenv.TestActorHeader, actor)
		request.Header.Set(testUserEmailHeader, actor)
	}
	response, err := env.HTTPClient().Do(request)
	if err != nil {
		return nil, false, fmt.Errorf("answer the approval: %w", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
	if response.StatusCode == http.StatusConflict && strings.Contains(string(body), "not offered") {
		// The route refuses a choice the question did not offer; looking again
		// would not change that.
		return nil, false, fmt.Errorf("answer the approval: %s (offered: %s)", strings.TrimSpace(string(body)), strings.Join(state.Pending.Offer, ", "))
	}
	if response.StatusCode == http.StatusConflict {
		// The proposal changed or the run stopped waiting; look again.
		return nil, false, nil
	}
	if response.StatusCode >= http.StatusBadRequest {
		return nil, false, fmt.Errorf("answer the approval: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	answeredCalls[state.Pending.CallID] = struct{}{}
	answer := starlark.NewDict(6)
	// A Starlark dict keeps insertion order, so the keys go in one fixed order:
	// a test that prints the answer or walks its keys sees the same thing each run.
	for _, field := range [][2]string{{"workflow_id", workflowID}, {"run_id", runID}, {"tool", state.Pending.ToolName}, {"decision", decision}, {"choice", choice}} {
		if setErr := answer.SetKey(starlark.String(field[0]), starlark.String(field[1])); setErr != nil {
			return nil, false, setErr
		}
	}
	offered := make([]starlark.Value, 0, len(state.Pending.Offer))
	for _, o := range state.Pending.Offer {
		offered = append(offered, starlark.String(o))
	}
	if setErr := answer.SetKey(starlark.String("offer"), starlark.NewList(offered)); setErr != nil {
		return nil, false, setErr
	}
	return answer, true, nil
}
