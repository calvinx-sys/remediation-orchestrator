// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/starlarkutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// Approval notifications tell a person that a tool call is waiting for them,
// and later how the wait ended. They are posted by the engine through the
// slack module when the agent module is configured with a destination
// (approval_notify) and the slack module is loaded. A notification is a
// courtesy, never a gate: posts are scheduled without waiting for them, a
// failed post is logged and forgotten, and the approval wait and the policy
// gate behave exactly as without it. Only the final verdict message is awaited,
// briefly, so it is delivered before the workflow returns.

// approvalNotifyVersionKey gates the notification activities so that
// histories recorded before them replay without scheduling them.
const approvalNotifyVersionKey = "agent-approval-notify"

// ApprovalNotifier posts messages to a destination such as a Slack channel or
// user id. *slack.Module satisfies it; the loaders pass it in only when the
// slack module is configured.
type ApprovalNotifier interface {
	SendMessageToThreadCtx(ctx context.Context, message string, channel string) (string, error)
	ReplyToThreadCtx(ctx context.Context, message string, channel string, threadTS string) error
}

// WithApprovalNotifier supplies the sender used for approval notifications and
// the hostname used to build run page links.
func WithApprovalNotifier(notifier ApprovalNotifier, maestroHostname string) ModuleOption {
	return func(m *Module) {
		m.notifier = notifier
		m.maestroHostname = maestroHostname
	}
}

// Notification kinds, in the order a run produces them.
const (
	notifyApprovalRequested = "approval_requested"
	notifyApprovalResolved  = "approval_resolved"
	notifyPolicyRefused     = "policy_refused"
	notifyRunEnded          = "run_ended"
	// notifyRanOnGrant reports a marked call that ran on a remembered approval,
	// with nobody asked.
	notifyRanOnGrant = "ran_on_remembered_approval"
)

// notifyEvent carries the facts a notification is rendered from. It is built in
// workflow code from workflow state only; the text is rendered inside the
// activity, so map iteration and clock reads stay out of the workflow.
type notifyEvent struct {
	Kind string `json:"kind"`

	AgentLabel string `json:"agent_label"`
	Tenant     string `json:"tenant,omitempty"`
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
	StartedBy  string `json:"started_by,omitempty"`

	Tool string `json:"tool,omitempty"`
	// Code is the tool call as the agent wrote it. It is parsed inside the
	// activity for the call's own arguments and is never rendered.
	Code       string                    `json:"code,omitempty"`
	CodeHash   string                    `json:"code_hash,omitempty"`
	ToolParams map[string]map[string]any `json:"tool_params,omitempty"`
	Timeout    time.Duration             `json:"timeout,omitempty"`

	Result   string `json:"result,omitempty"`
	Approver string `json:"approver,omitempty"`
	Reason   string `json:"reason,omitempty"`

	PolicyReasons []string `json:"policy_reasons,omitempty"`

	// Offer lists the choices an approval request may be answered with; Remember
	// is the one a person picked; GrantID and GrantScope name the remembered
	// approval a call ran on (Approver is then who gave it).
	Offer      []string `json:"offer,omitempty"`
	Remember   string   `json:"remember,omitempty"`
	GrantID    string   `json:"grant_id,omitempty"`
	GrantScope string   `json:"grant_scope,omitempty"`

	Choice      string `json:"choice,omitempty"`
	Description string `json:"description,omitempty"`
}

type notifyArgs struct {
	Destination string      `json:"destination"`
	ThreadTS    string      `json:"thread_ts,omitempty"`
	Event       notifyEvent `json:"event"`
}

type notifyResult struct {
	Posted   bool   `json:"posted"`
	ThreadTS string `json:"thread_ts,omitempty"`
	Error    string `json:"error,omitempty"`
}

// approvalNotifyState is the per-run notification state kept in workflow code:
// the destination from the module settings and the thread the first message
// opened, so later messages land under it.
type approvalNotifyState struct {
	destination string
	threadTS    string
	// entered records that a tool call waited for approval in this run; the
	// verdict message is sent on that fact, not on whether earlier posts worked.
	entered bool
	// pending is the request message still being posted. Its thread id is
	// collected when it is ready, never waited for.
	pending *temporalutil.Future[notifyResult]
}

// collectThread takes the thread id of the request message once that post has
// completed. It never blocks: a post still in flight leaves the state as is.
func (st *approvalNotifyState) collectThread(ctx workflow.Context) {
	if st.pending == nil || !st.pending.IsReady() {
		return
	}
	res, err := st.pending.Get(ctx)
	st.pending = nil
	switch {
	case err != nil:
		workflow.GetLogger(ctx).Warn("approval notification activity failed; continuing", "error", err)
	case res == nil || !res.Posted:
		reason := ""
		if res != nil {
			reason = res.Error
		}
		workflow.GetLogger(ctx).Info("approval notification not posted; continuing", "reason", reason)
	case st.threadTS == "" && res.ThreadTS != "":
		st.threadTS = res.ThreadTS
	}
}

// notifyActivity renders and posts one notification. It never returns an error
// for a failed post: the failure is reported in the result and logged, because
// a notification must not fail or delay the run.
func (mod *Module) notifyActivity(ctx context.Context, args notifyArgs) (*notifyResult, error) {
	if mod.notifier == nil {
		return &notifyResult{Error: "no notifier configured: the slack module is not loaded"}, nil
	}
	if args.Destination == "" {
		return &notifyResult{Error: "no destination configured"}, nil
	}
	text := renderNotification(args.Event, mod.maestroHostname)
	if args.ThreadTS != "" {
		if err := mod.notifier.ReplyToThreadCtx(ctx, text, args.Destination, args.ThreadTS); err != nil {
			mod.logger.Warn("approval notification not posted", "kind", args.Event.Kind, "workflow_id", args.Event.WorkflowID, "error", err)
			return &notifyResult{Error: err.Error()}, nil
		}
		return &notifyResult{Posted: true, ThreadTS: args.ThreadTS}, nil
	}
	ts, err := mod.notifier.SendMessageToThreadCtx(ctx, text, args.Destination)
	if err != nil {
		mod.logger.Warn("approval notification not posted", "kind", args.Event.Kind, "workflow_id", args.Event.WorkflowID, "error", err)
		return &notifyResult{Error: err.Error()}, nil
	}
	return &notifyResult{Posted: true, ThreadTS: ts}, nil
}

// notify schedules one notification from workflow code and returns at once.
// The request message is remembered so its thread id can be collected later;
// every other message goes under that thread when it is known and stands alone
// otherwise. Nothing here waits on Slack.
func (mod *Module) notify(ctx workflow.Context, st *approvalNotifyState, ev notifyEvent) *temporalutil.Future[notifyResult] {
	if st == nil || st.destination == "" {
		return nil
	}
	st.collectThread(ctx)
	f := mod.notifyApproval(ctx, notifyArgs{Destination: st.destination, ThreadTS: st.threadTS, Event: ev})
	if ev.Kind == notifyApprovalRequested {
		st.entered = true
		st.pending = &f
	}
	return &f
}

// notifyRunEnded posts the verdict, under the request thread when there is one.
// Runs that never waited for approval stay silent.
func (mod *Module) notifyRunEnded(ctx workflow.Context, st *approvalNotifyState, agentLabel, tenant, wfID, runID, choice, description string) {
	if st == nil || !st.entered {
		return
	}
	f := mod.notify(ctx, st, notifyEvent{Kind: notifyRunEnded, AgentLabel: agentLabel, Tenant: tenant, WorkflowID: wfID, RunID: runID, Choice: choice, Description: description})
	if f != nil {
		// The run is over, so a short wait (bounded by the activity timeout)
		// costs nothing and gets the verdict delivered before the workflow returns.
		if _, err := f.Get(ctx); err != nil {
			workflow.GetLogger(ctx).Warn("verdict notification failed; continuing", "error", err)
		}
	}
}

// agentDetailBasePath is the route of the agent run page (see RegisterAuthorizedRoutes).
const agentDetailBasePath = "/system/agents"

// runPageURL builds the absolute link to a run page. A hostname without a
// scheme gets http for local addresses and https otherwise.
func runPageURL(maestroHostname, workflowID, runID, tenant string) string {
	base := strings.TrimRight(maestroHostname, "/")
	if base == "" {
		base = "http://localhost:6787"
	}
	if !strings.Contains(base, "://") {
		host := strings.ToLower(base)
		if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.0.0.1") {
			base = "http://" + base
		} else {
			base = "https://" + base
		}
	}
	q := url.Values{}
	q.Set("run_id", runID)
	if tenant != "" {
		q.Set("tenant", tenant)
	}
	return fmt.Sprintf("%s%s/%s?%s", base, agentDetailBasePath, url.PathEscape(workflowID), q.Encode())
}

// secretKey matches parameter names whose values must not reach a chat channel.
var secretKey = regexp.MustCompile(`(?i)(token|secret|password|passwd|credential|api[_-]?key|private[_-]?key|authorization)`)

// slackEscape neutralises Slack control syntax (mentions, links, commands) in
// values that come from tool parameters or model output.
func slackEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// formatValue renders a parameter value. Numbers arrive as float64 after the
// JSON round trip, so they are printed in plain notation rather than
// scientific; everything else is printed as Go would.
func formatValue(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return x
	default:
		return fmt.Sprint(v)
	}
}

// targetKeys are the parameter names that identify what a tool call acts on.
// A notification shows these and the call's own arguments; the rest of the
// run's parameters are context that the run page shows in full.
var targetKeys = map[string]bool{
	"certificate": true, "cluster": true, "namespace": true, "tenant": true, "node": true, "nodes": true,
	"host": true, "hostname": true, "pod": true, "target": true, "resource": true, "name": true, "id": true,
}

func isScalar(v any) bool {
	switch v.(type) {
	case nil, string, bool, float64, int, int64:
		return true
	}
	return false
}

// kv renders one name=value pair for a chat message: secret-looking names are
// redacted, values are bounded and escaped.
func kv(name, value string) string {
	if secretKey.MatchString(name) {
		return name + "=[redacted]"
	}
	return name + "=" + slackEscape(truncate(value, 120))
}

// argumentText renders a Starlark call argument: literals and names as
// written, anything more complex as an ellipsis.
func argumentText(e syntax.Expr) string {
	switch x := e.(type) {
	case *syntax.Literal:
		return fmt.Sprint(x.Value)
	case *syntax.Ident:
		return x.Name
	default:
		return "…"
	}
}

// callArguments returns the arguments of the single tool call in code, in
// order, as name=value pairs (positional ones as argN). Unparseable code
// yields nothing; the hash and the run page still identify the call.
func callArguments(code string) []string {
	expr, err := starlarkutil.ValidateSingleExpression(strings.TrimSpace(code))
	if err != nil {
		return nil
	}
	call, _, err := starlarkutil.ExtractTopLevelFunctionCall(expr)
	if err != nil || call == nil {
		return nil
	}
	parts := make([]string, 0, len(call.Args))
	for i, a := range call.Args {
		if kw, ok := a.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
			if id, ok := kw.X.(*syntax.Ident); ok {
				parts = append(parts, kv(id.Name, argumentText(kw.Y)))
				continue
			}
		}
		parts = append(parts, kv(fmt.Sprintf("arg%d", i+1), argumentText(a)))
	}
	return parts
}

// targetSummary is the "target" line of the approval request: the call's own
// arguments first, then the identifier-like scalar parameters of the run in a
// stable order. A key that appears in more than one module keeps its module
// prefix so no value hides another.
func targetSummary(code string, params map[string]map[string]any) string {
	parts := callArguments(code)
	count := map[string]int{}
	for _, group := range params {
		for k, v := range group {
			if targetKeys[k] && isScalar(v) {
				count[k]++
			}
		}
	}
	groups := make([]string, 0, len(params))
	for g := range params {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		keys := make([]string, 0, len(params[g]))
		for k := range params[g] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := params[g][k]
			if !targetKeys[k] || !isScalar(v) {
				continue
			}
			name := k
			if count[k] > 1 {
				name = g + "." + k
			}
			parts = append(parts, kv(name, formatValue(v)))
		}
	}
	return strings.Join(parts, " ")
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// renderNotification turns an event into Slack-flavoured text. Free-form
// fields (label, tool, approver, reasons, description) are escaped and bounded;
// the code itself is never sent, only its hash and the run page link.
func renderNotification(ev notifyEvent, maestroHostname string) string {
	label := slackEscape(truncate(ev.AgentLabel, 80))
	if ev.Tenant != "" {
		label = fmt.Sprintf("%s (tenant %s)", label, slackEscape(truncate(ev.Tenant, 80)))
	}
	tool := slackEscape(truncate(ev.Tool, 80))
	link := runPageURL(maestroHostname, ev.WorkflowID, ev.RunID, ev.Tenant)
	switch ev.Kind {
	case notifyApprovalRequested:
		var b strings.Builder
		fmt.Fprintf(&b, ":hourglass_flowing_sand: *Approval needed* for agent run `%s`\n", label)
		fmt.Fprintf(&b, "Tool: `%s`", tool)
		if target := targetSummary(ev.Code, ev.ToolParams); target != "" {
			fmt.Fprintf(&b, "  ·  target: %s", target)
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "Code hash `%s`", slackEscape(ev.CodeHash))
		if ev.Timeout > 0 {
			fmt.Fprintf(&b, "  ·  expires in %s", ev.Timeout)
		}
		if ev.StartedBy != "" {
			fmt.Fprintf(&b, "  ·  started by %s", slackEscape(truncate(ev.StartedBy, 80)))
		}
		b.WriteString("\n")
		if len(ev.Offer) > 1 {
			fmt.Fprintf(&b, "It can be approved for this call, or remembered for: %s\n", slackEscape(strings.Join(ev.Offer[1:], ", ")))
		}
		fmt.Fprintf(&b, "Approve or deny: %s", link)
		return b.String()
	case notifyApprovalResolved:
		who := slackEscape(truncate(ev.Approver, 80))
		if who == "" {
			who = "an approver"
		}
		switch ev.Result {
		case approvalResultApproved:
			reach := ""
			if remembers(ev.Remember) {
				reach = " and remembered for the " + slackEscape(ev.Remember)
			}
			return fmt.Sprintf(":white_check_mark: `%s` approved by %s%s (code hash `%s`); the policy check runs next.", tool, who, reach, slackEscape(ev.CodeHash))
		case approvalResultDenied:
			return fmt.Sprintf(":no_entry: `%s` denied by %s; the call did not run.", tool, who)
		case approvalResultExpired:
			return fmt.Sprintf(":alarm_clock: `%s` not approved in time (%s); the call did not run.", tool, slackEscape(truncate(ev.Reason, 200)))
		default:
			return fmt.Sprintf("`%s` approval ended: %s %s", tool, slackEscape(ev.Result), slackEscape(truncate(ev.Reason, 200)))
		}
	case notifyRanOnGrant:
		return fmt.Sprintf(":repeat: `%s` ran on remembered approval %s (%s) given by %s; nobody was asked. %s", tool, slackEscape(ev.GrantID), slackEscape(ev.GrantScope), slackEscape(truncate(ev.Approver, 80)), link)
	case notifyPolicyRefused:
		return fmt.Sprintf(":no_entry_sign: policy refused `%s`: %s", tool, slackEscape(truncate(strings.Join(ev.PolicyReasons, "; "), 300)))
	case notifyRunEnded:
		return fmt.Sprintf(":checkered_flag: run `%s` ended with *%s*: %s\n%s", label, slackEscape(truncate(ev.Choice, 80)), slackEscape(truncate(ev.Description, 300)), link)
	default:
		return fmt.Sprintf("agent run `%s`: %s\n%s", label, slackEscape(ev.Kind), link)
	}
}
