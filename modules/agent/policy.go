// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

// Approval and policy records for tool calls that require approval.
//
// The agent loop proposes one tool call per iteration. A call waits for a
// person's decision when the module's require_approval is on and its tool is
// marked approval_required (callNeedsApproval in approval.go). The decision
// names the pending proposal's call ID; the workflow keeps who decided, when,
// and the hash of the code decided on, and the wait expires after a
// configurable time. Once approved, the call is evaluated by the policy engine
// (Open Policy Agent as a library, package agentpolicy: the rules compiled into
// the binary, the environment's data document read from policy_data_file) and
// executes only on an explicit allow; a deny, an error or no answer refuses the
// call. A marked call that did not wait, because require_approval is off, is
// put to the policy as well, with no approval in its input, so rules that ask
// for one refuse it (policyApplies). Both the approval and the policy decision
// are stored on the tool-call row so an operator can reconstruct a run from its
// records.
//
// With policy_first on, the policy is also asked before any person, with the
// live remembered approvals for the tool in its input (grants.go). It answers
// refuse, and nobody is asked; or allow, naming the remembered approval the
// call runs on; or ask, naming the choices the person may be offered.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/agentpolicy"
)

const (
	approvalDecisionApprove = "approve"
	approvalDecisionDeny    = "deny"

	approvalResultNotRequired = "not_required"
	approvalResultApproved    = "approved"
	approvalResultDenied      = "denied"
	approvalResultExpired     = "expired"

	// The answers of a policy that is asked before any person. Every other
	// answer, an empty one included, asks a person.
	policyAnswerAllow  = "allow"
	policyAnswerRefuse = "refuse"

	policyDecisionAllow   = "allow"
	policyDecisionDeny    = "deny"
	policyDecisionError   = "error"
	policyDecisionSkipped = "skipped"

	// approvalPolicyVersionKey gates the approval and policy behaviour so that
	// workflows started before this change replay with the old semantics.
	approvalPolicyVersionKey = "agent-approval-policy"
	// approvalPolicyVersionGate is the change's version: the recorded wait (who
	// decided, when, the code's hash, an expiry), the policy check, the records,
	// and a function-tool call that may carry no argument
	// (ValidateAgentCodeStrict). What binds a decision to its call is the call
	// ID of approval.go, not anything here.
	approvalPolicyVersionGate = 1
)

// codeHash identifies the exact code an approval covers.
func codeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// approvalOutcome is what the loop learns from the approval gate.
type approvalOutcome struct {
	Result     string    `json:"result"`
	Approver   string    `json:"approver,omitempty"`
	ApprovedAt time.Time `json:"approved_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	CodeHash   string    `json:"code_hash,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	// Choice is how far the person's approval reaches (grants.go); CallID is
	// the question it answered. GrantID is set instead when the call ran on a
	// remembered approval and nobody was asked: Approver and ApprovedAt are then
	// that approval's.
	Choice  string `json:"choice,omitempty"`
	CallID  string `json:"call_id,omitempty"`
	GrantID string `json:"grant_id,omitempty"`
}

func (o approvalOutcome) granted() bool {
	return o.Result == approvalResultApproved || o.Result == approvalResultNotRequired
}

// approvalEnded says why the approval a call would run on no longer holds at
// now, or "" while it holds. A call that runs on a remembered approval ends
// with that approval (grantEnd). Any other approved call ends when its wait
// would have (ExpiresAt). An end that is not known is not compared: a call
// that waited for nobody carries none.
func approvalEnded(approval approvalOutcome, grantEnd, now time.Time) string {
	end, what := approval.ExpiresAt, "the approval"
	if !grantEnd.IsZero() {
		end, what = grantEnd, "the remembered approval"
	}
	if end.IsZero() || now.Before(end) {
		return ""
	}
	return what + " ended before the call could run"
}

// policyApplies reports whether a call is put to the policy before it runs. An
// approved call always is. A call that did not wait is put to it too when its
// tool is marked approval_required: the module's require_approval is off there,
// so no approval is on record, and without this a deployment that left the
// switch off would run a marked tool with neither a person's decision nor a
// policy decision. Rules that ask for an approval, as the compiled-in ones do,
// refuse such a call.
func policyApplies(outcome approvalOutcome, calledTool string, tools map[string]*RegisteredTool) bool {
	switch outcome.Result {
	case approvalResultApproved:
		return true
	case approvalResultNotRequired:
		tool, ok := tools[calledTool]
		return ok && tool.ApprovalRequired
	default:
		return false
	}
}

// policyEvalArgs is the activity input for one policy evaluation. The request
// is assembled into the policy document inside the activity, so the workflow
// code stays free of map iteration.
type policyEvalArgs struct {
	DataFile string `json:"data_file"`
	// RulesDir, when set, is the directory of .rego files that replaces the
	// embedded rules (policy_rules_dir); empty means the embedded rules.
	RulesDir string `json:"rules_dir,omitempty"`
	// Query is the decision document to evaluate; empty means policyDecisionQuery.
	Query   string             `json:"query,omitempty"`
	Timeout time.Duration      `json:"timeout"`
	Request policyInputBuilder `json:"request"`
}

// policyEvalResult is the decision as the policy engine returned it.
type policyEvalResult struct {
	Allow       bool     `json:"allow"`
	DenyReasons []string `json:"deny_reasons,omitempty"`
	DecisionID  string   `json:"decision_id,omitempty"`
	// Revision names the policy sources and the data document that answered.
	Revision string `json:"revision,omitempty"`
	// Answer is the decision of a policy asked before any person (allow, ask,
	// refuse). The grant fields name the remembered approval an allowed call
	// runs on; the offer fields, with the answer ask, what a person may choose.
	Answer         string   `json:"answer,omitempty"`
	GrantLayer     string   `json:"grant_layer,omitempty"`
	GrantID        string   `json:"grant_id,omitempty"`
	GrantScope     string   `json:"grant_scope,omitempty"`
	GrantedBy      string   `json:"granted_by,omitempty"`
	GrantedAt      string   `json:"granted_at,omitempty"`
	GrantExpiresAt string   `json:"grant_expires_at,omitempty"`
	Offer          []string `json:"offer,omitempty"`
	Cluster        string   `json:"cluster,omitempty"`
	MaxTTLHours    int      `json:"max_ttl_hours,omitempty"`
}

// policyDecisionQuery is the document the engine evaluates: the decision rule
// of the policy package that governs the module's reviewed tools.
const policyDecisionQuery = "data.maestro.cdc.decision"

// policyEngineFor returns the engine for a data file and a rules directory
// (empty = the embedded rules), one per distinct pair; the engine compiles the
// policy at its first decision.
func (mod *Module) policyEngineFor(dataFile, rulesDir, query string) (*agentpolicy.Engine, error) {
	if dataFile == "" {
		return nil, errors.New("policy data file is empty")
	}
	if query == "" {
		query = policyDecisionQuery
	}
	key := dataFile + "\x00" + rulesDir + "\x00" + query
	mod.policyMu.Lock()
	defer mod.policyMu.Unlock()
	if e, ok := mod.policyEngines[key]; ok {
		return e, nil
	}
	e, err := agentpolicy.NewEngine(query, dataFile, agentpolicy.WithRulesDir(rulesDir))
	if err != nil {
		return nil, err
	}
	if mod.policyEngines == nil {
		mod.policyEngines = map[string]*agentpolicy.Engine{}
	}
	mod.policyEngines[key] = e
	return e, nil
}

// rulesSource names the rules for the decision log: the directory, or "embedded".
func rulesSource(rulesDir string) string {
	if rulesDir == "" {
		return "embedded"
	}
	return rulesDir
}

// policyInputJSON builds the input document once and returns it as the engine
// receives it: the built document round-tripped through JSON, so the policy
// sees plain objects, lists, strings and numbers, the same document the
// decision log records and a replay with the opa CLI evaluates. The third
// result names the flat parameters the document leaves out (flatParams).
func policyInputJSON(req policyInputBuilder) ([]byte, map[string]any, []string, error) {
	doc, omitted := req.build()
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encode policy input: %w", err)
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, nil, nil, fmt.Errorf("decode policy input: %w", err)
	}
	return raw, input, omitted, nil
}

// evaluatePolicy asks the engine about a built input document within the
// timeout. Any failure to obtain a decision is an error; the caller treats
// every error as a refusal.
func evaluatePolicy(ctx context.Context, engine *agentpolicy.Engine, input map[string]any, timeout time.Duration) (*policyEvalResult, error) {
	if engine == nil {
		return nil, errors.New("policy engine is not configured")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d, err := engine.Decide(ctx, input)
	if err != nil {
		return nil, err
	}
	return &policyEvalResult{
		Allow: d.Allow, DenyReasons: d.DenyReasons, DecisionID: d.DecisionID, Revision: d.Revision,
		Answer: d.Answer, GrantLayer: d.GrantLayer, GrantID: d.GrantID, GrantScope: d.GrantScope,
		GrantedBy: d.GrantedBy, GrantedAt: d.GrantedAt, GrantExpiresAt: d.GrantExpiresAt,
		Offer: d.Offer, Cluster: d.Cluster, MaxTTLHours: d.MaxTTLHours,
	}, nil
}

// evaluatePolicyActivity is the Temporal activity wrapper. It is also the
// decision log: one line per decision with what was asked and what was
// answered, and the full input at debug level.
func (mod *Module) evaluatePolicyActivity(ctx context.Context, args policyEvalArgs) (*policyEvalResult, error) {
	logger := mod.logger
	if logger == nil {
		logger = slog.Default()
	}
	req := args.Request
	attrs := []any{
		"tenant", req.Tenant, "tool", req.Tool, "env", req.param("env"),
		"approver", req.Approval.Approver, "code_hash", req.CodeHash,
		"workflow_id", req.WorkflowID, "run_id", req.RunID, "data_file", args.DataFile,
		"rules", rulesSource(args.RulesDir),
	}
	engine, err := mod.policyEngineFor(args.DataFile, args.RulesDir, args.Query)
	if err != nil {
		logger.ErrorContext(ctx, "policy engine unavailable; the call is refused", append(attrs, "error", err)...)
		return nil, err
	}
	// The document is built once: the engine decides on it and the debug line
	// below records the same value.
	raw, input, omitted, err := policyInputJSON(req)
	if err != nil {
		logger.ErrorContext(ctx, "policy input could not be built; the call is refused", append(attrs, "error", err)...)
		return nil, err
	}
	if len(omitted) > 0 {
		// The rules are not asked. A rule can refuse on a parameter's value
		// and say nothing when the parameter is absent, so a parameter left
		// out of the flat view could turn a refusal into an allow.
		logger.WarnContext(ctx, "policy input has parameters that modules pass with different values; the call is refused", append(attrs, "params", omitted)...)
		if logger.Enabled(ctx, slog.LevelDebug) {
			logger.DebugContext(ctx, "policy input", "decision_id", "", "input", string(raw))
		}
		return &policyEvalResult{Answer: policyAnswerRefuse, DenyReasons: []string{conflictingParamsReason(omitted)}}, nil
	}
	started := time.Now()
	res, err := evaluatePolicy(ctx, engine, input, args.Timeout)
	attrs = append(attrs, "elapsed", time.Since(started))
	if err != nil {
		logger.ErrorContext(ctx, "policy decision failed; the call is refused", append(attrs, "error", err)...)
		return nil, err
	}
	decision := policyDecisionDeny
	if res.Allow {
		decision = policyDecisionAllow
	}
	logger.InfoContext(ctx, "policy decision", append(attrs, "decision", decision, "answer", res.Answer, "grant_layer", res.GrantLayer, "grant_id", res.GrantID, "deny_reasons", res.DenyReasons, "decision_id", res.DecisionID, "revision", res.Revision)...)
	if logger.Enabled(ctx, slog.LevelDebug) {
		logger.DebugContext(ctx, "policy input", "decision_id", res.DecisionID, "input", string(raw))
	}
	return res, nil
}

// conflictingParamsReason is the refusal for a call whose parameter groups
// pass the named keys with different values.
func conflictingParamsReason(keys []string) string {
	return "parameter groups pass different values for: " + strings.Join(keys, ", ")
}

// policyInputBuilder collects what the loop knows about a pending call. It is
// serialised into the activity, which builds the document.
type policyInputBuilder struct {
	Tenant     string                    `json:"tenant"`
	TenantUUID string                    `json:"tenant_uuid"`
	AgentLabel string                    `json:"agent_label"`
	WorkflowID string                    `json:"workflow_id"`
	RunID      string                    `json:"run_id"`
	ParentID   string                    `json:"parent_id"`
	StartedBy  string                    `json:"started_by"`
	Tool       string                    `json:"tool"`
	Code       string                    `json:"code"`
	CodeHash   string                    `json:"code_hash"`
	Approval   approvalOutcome           `json:"approval"`
	ToolParams map[string]map[string]any `json:"tool_params"`
	Now        time.Time                 `json:"now"`
	// Workflow names the workflow the agent runs in, and RunScope its run: what
	// a remembered approval "for the workflow" and "for the rest of the run"
	// holds for. Grants are the live remembered approvals for the tool, set
	// only when the policy is asked first.
	Workflow string        `json:"workflow,omitempty"`
	RunScope runScope      `json:"run_scope"`
	Grants   []policyGrant `json:"grants,omitempty"`
}

// runScope identifies the workflow run an approval "for the rest of the run"
// holds for: the workflow that called the agent, or the agent's own run when
// nothing called it.
type runScope struct {
	WorkflowID string `json:"workflow_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}

// flatParams merges the parameter groups into the flat view the rules read as
// input.params, walking the groups in name order. A key that several groups
// pass with the same value stays. A key they pass with different values is
// left out, so that nothing decides on the value of an arbitrary group. The
// second result names the keys left out, sorted; evaluatePolicyActivity
// refuses a call that has any, because a rule that refuses on a value says
// nothing when the field is absent.
func (b policyInputBuilder) flatParams() (map[string]any, []string) {
	groups := make([]string, 0, len(b.ToolParams))
	for name := range b.ToolParams {
		groups = append(groups, name)
	}
	sort.Strings(groups)
	flat := map[string]any{}
	conflicting := map[string]struct{}{}
	for _, name := range groups {
		for k, v := range b.ToolParams[name] {
			if _, left := conflicting[k]; left {
				continue
			}
			prev, seen := flat[k]
			if !seen {
				flat[k] = v
				continue
			}
			if !reflect.DeepEqual(prev, v) {
				delete(flat, k)
				conflicting[k] = struct{}{}
			}
		}
	}
	omitted := make([]string, 0, len(conflicting))
	for k := range conflicting {
		omitted = append(omitted, k)
	}
	sort.Strings(omitted)
	return flat, omitted
}

// build returns the input document the policy evaluates and the flat
// parameters it leaves out (flatParams); tool_params carries every group as
// passed. Every value comes from Maestro's own state; nothing is taken from
// the agent's reasoning.
func (b policyInputBuilder) build() (map[string]any, []string) {
	flat, omitted := b.flatParams()
	in := map[string]any{
		"tenant":             b.Tenant,
		"tenant_uuid":        b.TenantUUID,
		"agent_label":        b.AgentLabel,
		"workflow_id":        b.WorkflowID,
		"run_id":             b.RunID,
		"parent_workflow_id": b.ParentID,
		"started_by":         b.StartedBy,
		"tool":               b.Tool,
		"code":               b.Code,
		"code_hash":          b.CodeHash,
		"params":             flat,
		"tool_params":        b.ToolParams,
		"now":                b.Now.UTC().Format(time.RFC3339),
	}
	if b.Workflow != "" {
		in["workflow"] = b.Workflow
	}
	if b.RunScope.WorkflowID != "" {
		in["run_scope"] = map[string]any{"workflow_id": b.RunScope.WorkflowID, "run_id": b.RunScope.RunID}
	}
	if len(b.Grants) > 0 {
		in["grants"] = b.Grants
	}
	if b.Approval.Result == approvalResultApproved {
		appr := map[string]any{
			"approver":    b.Approval.Approver,
			"approved_at": b.Approval.ApprovedAt.UTC().Format(time.RFC3339),
			"code_hash":   b.Approval.CodeHash,
		}
		if !b.Approval.ExpiresAt.IsZero() {
			appr["expires_at"] = b.Approval.ExpiresAt.UTC().Format(time.RFC3339)
		}
		in["approval"] = appr
	}
	return in, omitted
}

// param returns one flat tool parameter as a string, for log lines. It reads
// the view the policy reads, so a parameter left out of it reads as empty.
func (b policyInputBuilder) param(name string) string {
	flat, _ := b.flatParams()
	v, ok := flat[name]
	if !ok {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
