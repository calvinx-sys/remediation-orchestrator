// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

var approveOrDenySignalName = "approve-deny-code"

const agentAmbientFeatureFlagsVersionKey = "agent-ambient-feature-flags"

const responseFormatInstruction = "Return exactly one ```starlark code block per reply, with the closing ``` on its own line."

// AgentWorkflow is the Temporal-compatible wrapper.
func (mod *Module) AgentWorkflow(ctx workflow.Context, args AgentWorkflowArgs) (*AgentWorkflowResults, error) {
	version := workflow.GetVersion(ctx, agentCallApprovalVersionKey, workflow.DefaultVersion, 1)
	state := &ApprovalState{}
	if version >= 1 {
		state.ProtocolVersion = 1
	}
	if err := workflow.SetQueryHandler(ctx, approvalStateQueryName, func() (ApprovalState, error) { return *state, nil }); err != nil {
		return nil, err
	}
	defer func() { state.Pending = nil }()
	result := mod.agentWorkflowImpl(ctx, args, state)
	if version >= 1 && ctx.Err() != nil {
		return nil, temporal.NewCanceledError()
	}
	return result, nil
}

// agentWorkflowImpl is the actual implementation of the agent workflow
func (mod *Module) agentWorkflowImpl(ctx workflow.Context, args AgentWorkflowArgs, approvalState *ApprovalState) *AgentWorkflowResults {
	// Version gate: (v0) skip indexing, new workflows (v1+) enable it
	enableIndexing := workflow.GetVersion(ctx, "agent-self-indexing", workflow.DefaultVersion, 1) >= 1

	workflowTimeout := mod.config.GetWorkflowTimeout(ctx)
	workflowStartTime := workflow.Now(ctx)
	var deadline time.Time
	if workflowTimeout > 0 {
		deadline = workflowStartTime.Add(workflowTimeout)
	}
	info := workflow.GetInfo(ctx)
	wfID := info.WorkflowExecution.ID
	runID := info.WorkflowExecution.RunID

	var parentWorkflowID, parentRunID *string
	if info.ParentWorkflowExecution != nil {
		parentWorkflowID = &info.ParentWorkflowExecution.ID
		parentRunID = &info.ParentWorkflowExecution.RunID
	}
	// What an approval "for the rest of the run" holds for: the run of the
	// workflow that called the agent, so it reaches every agent that run starts,
	// or the agent's own run when nothing called it.
	approvalRun := runScope{WorkflowID: wfID, RunID: runID}
	if info.ParentWorkflowExecution != nil {
		approvalRun = runScope{WorkflowID: info.ParentWorkflowExecution.ID, RunID: info.ParentWorkflowExecution.RunID}
	}

	tls := scriptrt.NewThreadLocalStorage("", "")
	ctx = scriptrt.WithThreadLocalStorageInContext(ctx, tls)

	// Build tools map
	toolsMap := make(map[string]*RegisteredTool)
	for i := range args.Tools {
		toolsMap[args.Tools[i].Name] = &args.Tools[i]
	}

	// Initialize REPL
	unwrappedParams := unwrapDurableValues(args)
	threadModifiers := []scriptrt.ThreadModifier{scriptrt.WithTemporalThreadModifier(ctx), scriptrt.WithFunctionHooks(mod.functionHooks...)}
	if workflow.GetVersion(ctx, agentAmbientFeatureFlagsVersionKey, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		initialFeatureFlags := args.InitialFeatureFlags
		if initialFeatureFlags == nil {
			flags, err := mod.getAllFeatureFlags(ctx, getAllFeatureFlagsArgs{}).Get(ctx)
			if err != nil {
				desc := fmt.Sprintf("Failed to get initial feature flags: %v", err)
				mod.recordChoiceMade(ctx, "ERROR", 0)
				mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", desc, 1, workflowStartTime, "")
				return &AgentWorkflowResults{Choice: "ERROR", Description: desc, TotalErrors: 1}
			}
			initialFeatureFlags = flags.Flags
		}
		if err := scriptworkflow.SetupAmbientFeatureFlags(ctx, initialFeatureFlags); err != nil {
			desc := fmt.Sprintf("Failed to setup ambient feature flags: %v", err)
			mod.recordChoiceMade(ctx, "ERROR", 0)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", desc, 1, workflowStartTime, "")
			return &AgentWorkflowResults{Choice: "ERROR", Description: desc, TotalErrors: 1}
		}
		if err := scriptworkflow.RegisterAmbientFeatureFlagQueries(ctx); err != nil {
			desc := fmt.Sprintf("Failed to register ambient feature flag queries: %v", err)
			mod.recordChoiceMade(ctx, "ERROR", 0)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", desc, 1, workflowStartTime, "")
			return &AgentWorkflowResults{Choice: "ERROR", Description: desc, TotalErrors: 1}
		}
		threadModifiers = append(threadModifiers, scriptrt.WithFunctionHooks(scriptworkflow.CreateAmbientFeatureFlagHook()))
	}
	repl := scriptrt.NewREPLSession(mod.runtime, nil, threadModifiers...)
	execOpts := []scriptrt.REPLExecuteOption{
		scriptrt.WithExtraBuiltin("choose", createChooseBuiltin()),
		scriptrt.WithExtraBuiltin("param", createParamBuiltin(mod.runtime, unwrappedParams)),
	}

	// lastModel/lastEffort capture the most recent successful generateCode
	// call. Capability ladder can swap models across iterations; the last
	// iteration's value is what produced the choice. lastEffort is the
	// requested value (llmclient doesn't currently mutate effort across
	// fallbacks). lastRanAt is the workflow-deterministic timestamp of the
	// most recent successful generateCode return; zero value if no LLM call
	// has succeeded yet.
	var (
		messages             []llm.Message
		currentIteration     int
		lastError            string
		isWaitingForApproval bool
		totalErrors          int
		maxIterations        int
		requireApproval      bool
		msgSeqID             int
		toolSeqID            int
		totalTokensInput     int64
		totalTokensOutput    int64
		lastModel            string
		lastEffort           string
		lastRanAt            time.Time
	)

	agentLabel := args.Label
	if agentLabel == "" {
		agentLabel = "default"
	}
	// What an approval "for the workflow" holds for: the workflow that called
	// the agent, by its name, or the agent's own label when the caller has none.
	approvalWorkflow := args.Workflow
	if approvalWorkflow == "" {
		approvalWorkflow = agentLabel
	}

	// Preload tools
	if err := mod.preloadTools(repl, args.Tools, execOpts...); err != nil {
		mod.recordChoiceMade(ctx, "ERROR", 0)
		mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", fmt.Sprintf("Failed to preload tools: %v", err), 1, workflowStartTime, lastModel)
		return &AgentWorkflowResults{Choice: "ERROR", Description: fmt.Sprintf("Failed to preload tools: %v", err), TotalErrors: 1, AgentLabel: agentLabel}
	}

	var err error
	maxIterations, err = mod.config.GetMaxIterations(ctx)
	if err != nil {
		mod.recordChoiceMade(ctx, "ERROR", 0)
		mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", fmt.Sprintf("Failed to get max iterations: %v", err), 1, workflowStartTime, lastModel)
		return &AgentWorkflowResults{Choice: "ERROR", Description: fmt.Sprintf("Failed to get max iterations: %v", err), TotalErrors: 1, AgentLabel: agentLabel}
	}

	requireApproval, err = mod.config.GetRequireApproval(ctx)
	if err != nil {
		mod.recordChoiceMade(ctx, "ERROR", 0)
		mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", fmt.Sprintf("Failed to get require approval: %v", err), 1, workflowStartTime, "")
		return &AgentWorkflowResults{Choice: "ERROR", Description: fmt.Sprintf("Failed to get require approval: %v", err), TotalErrors: 1, AgentLabel: agentLabel}
	}

	// The approver's record, the expiry and the policy gate are version-gated so
	// that histories recorded before them replay with the earlier semantics.
	approvalPolicyVersion := workflow.GetVersion(ctx, approvalPolicyVersionKey, workflow.DefaultVersion, approvalPolicyVersionGate)
	var approvalSettings approvalPolicySettings
	if approvalPolicyVersion >= 1 {
		approvalSettings, err = mod.config.GetApprovalPolicySettings(ctx)
		if err != nil {
			mod.recordChoiceMade(ctx, "ERROR", 0)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", fmt.Sprintf("Failed to get approval settings: %v", err), 1, workflowStartTime, "")
			return &AgentWorkflowResults{Choice: "ERROR", Description: fmt.Sprintf("Failed to get approval settings: %v", err), TotalErrors: 1, AgentLabel: agentLabel}
		}
	}
	// Approval notifications are gated separately; they only add activities whose
	// outcome the run ignores.
	notifyVersion := workflow.GetVersion(ctx, approvalNotifyVersionKey, workflow.DefaultVersion, 1)
	var notifyState *approvalNotifyState
	if approvalPolicyVersion >= 1 && notifyVersion >= 1 && approvalSettings.ApprovalNotify != "" {
		notifyState = &approvalNotifyState{destination: approvalSettings.ApprovalNotify}
	}
	tenantName, tenantUUID := "", ""
	if approvalPolicyVersion >= 1 && mod.tenantWorkflowExecutor != nil {
		ident, identErr := mod.tenantWorkflowExecutor.ResolveIdentityInWorkflow(ctx)
		switch {
		case identErr == nil:
			tenantName, tenantUUID = ident.TenantID, ident.TenantUUID
		case approvalSettings.PolicyDataFile != "":
			// The policy decides on the tenant, and remembered approvals are kept
			// per tenant: a run that cannot name its tenant ends here, so that no
			// call is put to the policy with an empty one.
			mod.recordChoiceMade(ctx, "ERROR", 0)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", fmt.Sprintf("Failed to resolve the tenant identity: %v", identErr), 1, workflowStartTime, "")
			return &AgentWorkflowResults{Choice: "ERROR", Description: fmt.Sprintf("Failed to resolve the tenant identity: %v", identErr), TotalErrors: 1, AgentLabel: agentLabel}
		default:
			// Without a policy the tenant only labels approval notifications.
			workflow.GetLogger(ctx).Warn("tenant identity could not be resolved; approval notifications carry no tenant", "error", identErr)
		}
	}

	if enableIndexing {
		timeoutSeconds := int64(workflowTimeout.Seconds())
		maxIterationsCopy := maxIterations
		requireApprovalCopy := requireApproval
		toolsInfo := make([]ToolInfo, 0, len(args.Tools))
		for _, t := range args.Tools {
			toolsInfo = append(toolsInfo, ToolInfo{Name: t.Name, Description: t.Docstring})
		}

		var debugMetaJSON json.RawMessage
		if len(args.DebugMetadata) > 0 {
			if b, err := json.Marshal(args.DebugMetadata); err == nil {
				debugMetaJSON = b
			}
		}

		mod.indexRun(ctx, indexRunArgs{
			WorkflowID:       wfID,
			RunID:            runID,
			ParentWorkflowID: parentWorkflowID,
			ParentRunID:      parentRunID,
			AgentLabel:       agentLabel,
			InitialPrompt:    args.InitialPrompt,
			Choices:          args.Choices,
			Tools:            toolsInfo,
			DebugMetadata:    debugMetaJSON,
			TimeoutSeconds:   &timeoutSeconds,
			MaxIterations:    &maxIterationsCopy,
			RequireApproval:  &requireApprovalCopy,
			StartedBy:        optionalString(args.StartedBy),
			StartedAt:        workflowStartTime,
		}).Get(ctx)
	}

	// Build initial messages
	systemPrompt := mod.buildSystemPromptWithTools(args)
	messages = append(messages, llm.Message{Role: "system", Content: systemPrompt})
	msgSeqID++
	if enableIndexing {
		mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: 0, Role: "system", Content: systemPrompt}).Get(ctx)
	}

	messages = append(messages, llm.Message{Role: "user", Content: args.InitialPrompt})
	msgSeqID++
	if enableIndexing {
		mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: 0, Role: "user", Content: args.InitialPrompt}).Get(ctx)
	}

	// Main loop
	for i := range maxIterations {
		currentIteration = i + 1
		lastError = ""
		workflow.GetLogger(ctx).Info("Agent iteration starting", "iteration", currentIteration)

		// Check remaining time
		urgencyMessage, err := mod.performRemainingTimeCheck(ctx, workflowTimeout, workflowStartTime)
		if err != nil {
			choice := "ERROR"
			if strings.Contains(strings.ToLower(err.Error()), "timed out") || ctx.Err() != nil {
				choice = "TIMEOUT"
			}
			mod.recordChoiceMade(ctx, choice, currentIteration)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, choice, err.Error(), totalErrors+1, workflowStartTime, lastModel)
			return &AgentWorkflowResults{
				Choice: choice, Description: err.Error(),
				IterationsToChoice: currentIteration, TotalErrors: totalErrors + 1,
				TokensInput: totalTokensInput, TokensOutput: totalTokensOutput,
				Model: lastModel, EffortLevel: lastEffort, AgentLabel: agentLabel,
			}
		}

		// Generate code from LLM
		result, err := mod.generateCode(ctx, generateCodeArgs{
			Messages:   messages,
			Capability: mod.config.DefaultCapability,
			Model:      mod.config.DefaultModel,
		}).Get(ctx)
		if err != nil {
			lastError = fmt.Sprintf("Code extraction failed: %v", err)
			totalErrors++
			mod.recordIterationError(ctx, "llm_extraction_failed")

			userMsg := "**Code Extraction Failed**\n\n" + responseFormatInstruction
			messages = append(messages, llm.Message{Role: "user", Content: userMsg})
			msgSeqID++
			if enableIndexing {
				mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
				mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
			}
			continue
		}

		totalTokensInput += int64(result.LLMInputTokens)
		totalTokensOutput += int64(result.LLMOutputTokens)
		lastModel = result.LLMModel
		lastEffort = result.LLMReasoningEffort
		lastRanAt = workflow.Now(ctx)

		// Record assistant message
		assistantMsg := fmt.Sprintf("%s\n```starlark\n%s\n```", result.Reasoning, result.StarlarkCode)
		messages = append(messages, llm.Message{Role: "assistant", Content: assistantMsg})
		msgSeqID++
		if enableIndexing {
			mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "assistant", Content: assistantMsg}).Get(ctx)
		}

		// Validate code
		toolNames := extractToolNames(args.Tools)
		// From approvalPolicyVersionGate on, a tool call is name() and nothing
		// else: an argument would be evaluated beside the tool, outside the
		// approval and the policy check that follow.
		validate := ValidateAgentCode
		if approvalPolicyVersion >= approvalPolicyVersionGate {
			validate = ValidateAgentCodeStrict
		}
		validateResult, vErr := validate(result.StarlarkCode, toolNames, toolsMap, args.Choices)
		if vErr != nil {
			lastError = vErr.Error()
			totalErrors++
			mod.recordIterationError(ctx, "code_validation_failed")

			userMsg := fmt.Sprintf("```console\n%s\n```\n\n%s", vErr.Error(), responseFormatInstruction)
			messages = append(messages, llm.Message{Role: "user", Content: userMsg})
			msgSeqID++
			if enableIndexing {
				mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
				mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
			}
			continue
		}

		// Approval gate, then the policy gate, for the pending tool call. The call ID binds a
		// decision to one proposal and callNeedsApproval says whether a call waits (approval.go).
		// From approvalPolicyVersionGate on, the wait also records who decided and when, can
		// expire, and is followed by the policy consult; the two earlier forms stay for recorded
		// histories.
		approval := approvalOutcome{Result: approvalResultNotRequired}
		var policy *policyRecord
		var approvalErr error
		// Policy first (policy_first): for a marked tool the policy is asked before any
		// person, with the live remembered approvals for the tool in its input. A refuse
		// ends the call and nobody is asked; so does a consult that fails, because a
		// call that the policy cannot allow is refused after an approval as well, and
		// a person would be asked for nothing. An allow that names a remembered approval
		// lets the call run on it, when that approval is one of the rows the policy was
		// given. Every other answer goes on to the approval wait below,
		// with the choices the policy said a person may be offered. The switch is read
		// with the other settings through one side effect, so a run keeps the order it
		// started with.
		refusedFirst, ranOnGrant := false, false
		// grantEnd is the end of the remembered approval the call runs on, when it
		// runs on one: the one claimed below, or the one written after a person
		// approved for more than the call.
		var grantEnd time.Time
		var offer policyOffer
		if !validateResult.IsChooseCall && approvalPolicyVersion >= approvalPolicyVersionGate && approvalSettings.PolicyFirst && approvalSettings.PolicyDataFile != "" {
			if tool, marked := toolsMap[validateResult.Command]; marked && tool.ApprovalRequired {
				input := policyInputBuilder{
					Tenant: tenantName, TenantUUID: tenantUUID, AgentLabel: agentLabel,
					WorkflowID: wfID, RunID: runID, StartedBy: args.StartedBy,
					Tool: validateResult.Command, Code: result.StarlarkCode, CodeHash: codeHash(result.StarlarkCode),
					ToolParams: unwrappedParams, Now: workflow.Now(ctx),
					Workflow: approvalWorkflow, RunScope: approvalRun,
				}
				if parentWorkflowID != nil {
					input.ParentID = *parentWorkflowID
				}
				// A read that fails refuses the call, like a consult that failed. The
				// policy is not asked without the rows: it would answer as if nobody had
				// approved anything, and a question to a person would hide the failure.
				var first *policyRecord
				if live, loadErr := mod.loadApprovalGrants(ctx, loadGrantsArgs{Tool: validateResult.Command}).Get(ctx); loadErr != nil {
					workflow.GetLogger(ctx).Warn("remembered approvals could not be read; refusing the call", "error", loadErr)
					first = &policyRecord{Decision: policyDecisionError, Reasons: []string{grantsUnreadReason(loadErr)}}
				} else {
					if live != nil {
						input.Grants = live.Grants
					}
					first = mod.consultPolicy(ctx, approvalSettings, input)
				}
				switch {
				case first.Answer == policyAnswerRefuse, first.Decision == policyDecisionError:
					policy = first
					refusedFirst = true
				case first.Answer == policyAnswerAllow && first.GrantLayer == grantLayerRemembered && grantEndOf(input.Grants, first.GrantID).IsZero():
					// A call runs only on a row the policy was given, and only while that
					// row's end is known: the end is compared with the clock right before
					// the call. An answer that names any other row is not a decision the
					// call can run on. It is refused before a use is counted on that row,
					// and nobody is asked.
					policy = &policyRecord{Decision: policyDecisionError, Reasons: []string{unknownGrantReason(first.GrantID)}, DecisionID: first.DecisionID, BundleRev: first.BundleRev}
					refusedFirst = true
				case first.Answer == policyAnswerAllow && first.GrantLayer == grantLayerRemembered:
					// Count the use. A count that fails refuses the call, like a consult
					// that failed. A count that answers "not used" means the row was revoked
					// or ended since it was read: the call does not run on it, and a person
					// is asked.
					used, useErr := mod.useApprovalGrant(ctx, useGrantArgs{ID: first.GrantID, WorkflowID: wfID}).Get(ctx)
					switch {
					case useErr != nil:
						workflow.GetLogger(ctx).Warn("the use of a remembered approval could not be counted; refusing the call", "grant", first.GrantID, "error", useErr)
						policy = &policyRecord{Decision: policyDecisionError, Reasons: []string{grantUncountedReason(first.GrantID, useErr)}, DecisionID: first.DecisionID, BundleRev: first.BundleRev}
						refusedFirst = true
					case used != nil && used.Used:
						approval = approvalOutcome{Result: approvalResultApproved, Approver: first.GrantedBy, CodeHash: input.CodeHash, GrantID: first.GrantID}
						if at, parseErr := time.Parse(time.RFC3339, first.GrantedAt); parseErr == nil {
							approval.ApprovedAt = at
						}
						policy = first
						ranOnGrant = true
						grantEnd = grantEndOf(input.Grants, first.GrantID)
						mod.notify(ctx, notifyState, notifyEvent{Kind: notifyRanOnGrant, AgentLabel: agentLabel, Tenant: tenantName, WorkflowID: wfID, RunID: runID, Tool: validateResult.Command, Approver: first.GrantedBy, GrantID: first.GrantID, GrantScope: first.GrantScope})
					}
				default:
					offer = policyOffer{Choices: first.Offer, Cluster: first.Cluster, MaxTTLHours: first.MaxTTLHours}
				}
			}
		}
		if !validateResult.IsChooseCall && !ranOnGrant && !refusedFirst {
			needsApproval := callNeedsApproval(validateResult.Command, requireApproval, toolsMap)
			request := ApprovalRequest{ToolName: validateResult.Command, Code: result.StarlarkCode, Iteration: currentIteration}
			if len(offer.Choices) > 1 {
				// More than the one call is on offer: the question says what a wider
				// choice would hold for.
				request.Offer, request.Cluster, request.Workflow, request.MaxTTLHours = offer.Choices, offer.Cluster, approvalWorkflow, offer.MaxTTLHours
			}
			switch {
			case approvalState.ProtocolVersion >= 1 && !needsApproval:
			case approvalState.ProtocolVersion >= 1 && approvalPolicyVersion >= approvalPolicyVersionGate:
				approval, approvalErr = mod.awaitRecordedApproval(ctx, approvalState, request, deadline, approvalSettings.ApprovalTimeout, &isWaitingForApproval, enableIndexing, wfID, runID, notifyState,
					notifyEvent{AgentLabel: agentLabel, Tenant: tenantName, WorkflowID: wfID, RunID: runID, StartedBy: args.StartedBy, Tool: validateResult.Command, Code: result.StarlarkCode, ToolParams: unwrappedParams, Timeout: approvalSettings.ApprovalTimeout, Offer: request.Offer})
			case approvalState.ProtocolVersion >= 1:
				approved, err := awaitCallApproval(ctx, approvalState, request, deadline)
				approvalErr = err
				approval.Result = approvalResultDenied
				if approved {
					approval.Result = approvalResultApproved
				}
			default:
				// Keep the legacy signal command sequence available for recorded histories.
				if needsApproval {
					approvalState.Pending = &request
				}
				approval.Result = approvalResultDenied
				if mod.handleApproval(ctx, validateResult.Command, requireApproval, toolsMap, &isWaitingForApproval) {
					approval.Result = approvalResultApproved
				}
				approvalState.Pending = nil
			}
		}
		if approvalState.ProtocolVersion >= 1 {
			if approvalErr == nil {
				approvalErr = callExecutionError(ctx, deadline)
			}
			if approvalErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				choice := "ERROR"
				if !deadline.IsZero() && !workflow.Now(ctx).Before(deadline) {
					choice = "TIMEOUT"
				}
				mod.recordChoiceMade(ctx, choice, currentIteration)
				mod.recordCompletion(ctx, enableIndexing, wfID, runID, choice, approvalErr.Error(), totalErrors+1, workflowStartTime, lastModel)
				return &AgentWorkflowResults{Choice: choice, Description: approvalErr.Error(), IterationsToChoice: currentIteration, TotalErrors: totalErrors + 1, TokensInput: totalTokensInput, TokensOutput: totalTokensOutput, Model: lastModel, EffortLevel: lastEffort, AgentLabel: agentLabel}
			}
		}
		if !validateResult.IsChooseCall && refusedFirst {
			// Refused before anyone was asked: the reasons go back to the model.
			mod.notify(ctx, notifyState, notifyEvent{Kind: notifyPolicyRefused, AgentLabel: agentLabel, Tenant: tenantName, WorkflowID: wfID, RunID: runID, Tool: validateResult.Command, PolicyReasons: policy.Reasons})
			lastError = "policy refused: " + strings.Join(policy.Reasons, "; ")
			totalErrors++
			mod.recordIterationError(ctx, "policy_denied")
			if enableIndexing {
				toolSeqID++
				mod.recordRefusedToolCall(ctx, wfID, runID, toolSeqID, currentIteration, validateResult.Command, result.StarlarkCode, lastError, approval, policy)
			}
			userMsg := fmt.Sprintf("**Policy refused this call**\n\n%s\n\nThe code was not executed and nobody was asked. Do not repeat the same call; gather more evidence, ask for help, or conclude with choose().", strings.Join(policy.Reasons, "; "))
			messages = append(messages, llm.Message{Role: "user", Content: userMsg})
			msgSeqID++
			if enableIndexing {
				mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
				mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
			}
			continue
		}
		if !validateResult.IsChooseCall {
			if !approval.granted() {
				reason := "approval denied"
				metric := "approval_denied"
				if approval.Result == approvalResultExpired {
					reason = "approval expired: " + approval.Reason
					metric = "approval_expired"
				}
				lastError = reason
				totalErrors++
				mod.recordIterationError(ctx, metric)
				if approvalPolicyVersion >= 1 && enableIndexing {
					toolSeqID++
					mod.recordRefusedToolCall(ctx, wfID, runID, toolSeqID, currentIteration, validateResult.Command, result.StarlarkCode, reason, approval, nil)
				}

				userMsg := "The code was denied. Please try a different approach."
				if approval.Result == approvalResultExpired {
					userMsg = "No approval arrived in time, so the code was not executed. Do not repeat the same call; ask for help or conclude with choose()."
				}
				messages = append(messages, llm.Message{Role: "user", Content: userMsg})
				msgSeqID++
				if enableIndexing {
					mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
					mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
				}
				continue
			}

			if approvalPolicyVersion >= 1 && approvalSettings.PolicyDataFile != "" && !ranOnGrant && policyApplies(approval, validateResult.Command, toolsMap) {
				// A marked call that did not wait carries no recorded hash; the policy still
				// gets the hash of the code it is asked about.
				callHash := approval.CodeHash
				if callHash == "" {
					callHash = codeHash(result.StarlarkCode)
				}
				input := policyInputBuilder{
					Tenant: tenantName, TenantUUID: tenantUUID, AgentLabel: agentLabel,
					WorkflowID: wfID, RunID: runID, StartedBy: args.StartedBy,
					Tool: validateResult.Command, Code: result.StarlarkCode, CodeHash: callHash,
					Approval: approval, ToolParams: unwrappedParams, Now: workflow.Now(ctx),
				}
				if parentWorkflowID != nil {
					input.ParentID = *parentWorkflowID
				}
				policy = mod.consultPolicy(ctx, approvalSettings, input)
				if policy.Decision != policyDecisionAllow {
					mod.notify(ctx, notifyState, notifyEvent{Kind: notifyPolicyRefused, AgentLabel: agentLabel, Tenant: tenantName, WorkflowID: wfID, RunID: runID, Tool: validateResult.Command, PolicyReasons: policy.Reasons})
					lastError = "policy refused: " + strings.Join(policy.Reasons, "; ")
					totalErrors++
					mod.recordIterationError(ctx, "policy_denied")
					if enableIndexing {
						toolSeqID++
						mod.recordRefusedToolCall(ctx, wfID, runID, toolSeqID, currentIteration, validateResult.Command, result.StarlarkCode, lastError, approval, policy)
					}

					userMsg := fmt.Sprintf("**Policy refused this call**\n\n%s\n\nThe code was not executed. Do not repeat the same call; gather more evidence, ask for help, or conclude with choose().", strings.Join(policy.Reasons, "; "))
					messages = append(messages, llm.Message{Role: "user", Content: userMsg})
					msgSeqID++
					if enableIndexing {
						mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
						mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
					}
					continue
				}
				// The person approved for more than this call and the policy allowed
				// the call: keep the approval. A write that fails leaves it for the
				// one call, and the record says so.
				if remembers(approval.Choice) {
					life := defaultGrantTTL
					if offer.MaxTTLHours > 0 {
						life = time.Duration(offer.MaxTTLHours) * time.Hour
					}
					if _, saveErr := mod.saveApprovalGrant(ctx, saveGrantArgs{
						Scope: approval.Choice, Tool: validateResult.Command, Cluster: offer.Cluster, Workflow: approvalWorkflow,
						RunWorkflowID: approvalRun.WorkflowID, RunRunID: approvalRun.RunID, CodeHash: approval.CodeHash,
						GrantedBy: approval.Approver, GrantedAt: approval.ApprovedAt, ExpiresAt: approval.ApprovedAt.Add(life),
						OriginWorkflowID: wfID, OriginRunID: runID, OriginCallID: approval.CallID,
					}).Get(ctx); saveErr != nil {
						workflow.GetLogger(ctx).Warn("the approval could not be remembered; it holds for this call only", "error", saveErr)
						approval.Choice = approvalChoiceOnce
					} else {
						grantEnd = approval.ApprovedAt.Add(life)
					}
				}
			}

			// An approval holds until its end, and the end is compared with the clock
			// here, with nothing left between the check and the call. Every step that
			// can wait in a queue or be retried lies before it: the row update and the
			// notices that follow a person's decision, the policy consult, the write of
			// a remembered approval and the claim of one. An approval for the one call
			// ends when its wait would have, whether or not a policy is configured. A
			// call that runs on a remembered approval, claimed or just written, ends
			// with that approval.
			if approvalPolicyVersion >= 1 {
				if reason := approvalEnded(approval, grantEnd, workflow.Now(ctx)); reason != "" {
					approval.Result = approvalResultExpired
					approval.Reason = reason
					lastError = "approval expired: " + approval.Reason
					totalErrors++
					mod.recordIterationError(ctx, "approval_expired")
					if enableIndexing {
						toolSeqID++
						mod.recordRefusedToolCall(ctx, wfID, runID, toolSeqID, currentIteration, validateResult.Command, result.StarlarkCode, lastError, approval, policy)
					}
					userMsg := "The approval ended before the code could run, so the code was not executed. Do not repeat the same call; ask for help or conclude with choose()."
					messages = append(messages, llm.Message{Role: "user", Content: userMsg})
					msgSeqID++
					if enableIndexing {
						mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
						mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
					}
					continue
				}
			}
		}

		// The policy consult and the write of a remembered approval above are
		// activities, and the deadline can pass while they run. It is checked once
		// more here, so a call that was allowed late does not start after it.
		if approvalState.ProtocolVersion >= 1 {
			if lateErr := callExecutionError(ctx, deadline); lateErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				mod.recordChoiceMade(ctx, "TIMEOUT", currentIteration)
				mod.recordCompletion(ctx, enableIndexing, wfID, runID, "TIMEOUT", lateErr.Error(), totalErrors+1, workflowStartTime, lastModel)
				return &AgentWorkflowResults{Choice: "TIMEOUT", Description: lateErr.Error(), IterationsToChoice: currentIteration, TotalErrors: totalErrors + 1, TokensInput: totalTokensInput, TokensOutput: totalTokensOutput, Model: lastModel, EffortLevel: lastEffort, AgentLabel: agentLabel}
			}
		}

		// Execute code
		execStart := workflow.Now(ctx)
		var val starlark.Value
		var output string
		var execErr error

		if validateResult.IsExpression {
			val, output, execErr = repl.Execute(validateResult.Expression, execOpts...)
		} else {
			val, output, execErr = repl.Execute(result.StarlarkCode, execOpts...)
		}
		execDuration := int(workflow.Now(ctx).Sub(execStart).Milliseconds())

		// Record tool call
		toolSeqID++
		if enableIndexing {
			toolInput := result.StarlarkCode
			var toolOutput, toolError *string
			if output != "" {
				toolOutput = &output
			} else if val != nil {
				s := val.String()
				toolOutput = &s
			}
			if execErr != nil {
				e := execErr.Error()
				toolError = &e
			}
			rec := indexToolCallArgs{
				WorkflowID: wfID, RunID: runID, SequenceID: toolSeqID, Iteration: currentIteration,
				ToolName: validateResult.Command, ToolInput: &toolInput, ToolOutput: toolOutput, Error: toolError, DurationMs: &execDuration,
			}
			if approvalPolicyVersion >= 1 && !validateResult.IsChooseCall {
				applyApprovalPolicyRecords(&rec, approval, policy)
			}
			mod.indexToolCall(ctx, rec).Get(ctx)
		}

		if execErr != nil {
			lastError = fmt.Sprintf("Code execution failed: %v", execErr)
			totalErrors++
			mod.recordIterationError(ctx, "code_execution_failed")

			userMsg := fmt.Sprintf("**Code Execution Failed**\n\n```console\n%s\n```\n\nPlease fix the error.", execErr.Error())
			messages = append(messages, llm.Message{Role: "user", Content: userMsg})
			msgSeqID++
			if enableIndexing {
				mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
				mod.updateState(ctx, wfID, runID, currentIteration, false, &lastError)
			}
			continue
		}

		if choiceResult := extractChoiceFromValue(val); choiceResult != nil {
			workflow.GetLogger(ctx).Info("Agent made final choice", "choice", choiceResult.Choice, "last_ran_at", lastRanAt)
			mod.recordChoiceMade(ctx, choiceResult.Choice, currentIteration)
			mod.recordCompletion(ctx, enableIndexing, wfID, runID, choiceResult.Choice, choiceResult.Description, totalErrors, workflowStartTime, lastModel)
			mod.notifyRunEnded(ctx, notifyState, agentLabel, tenantName, wfID, runID, choiceResult.Choice, choiceResult.Description)
			gaps, handoff := mod.reflectIfRequested(ctx, args, enableIndexing, wfID, runID, messages, choiceResult.Choice, choiceResult.Description)
			return &AgentWorkflowResults{
				Choice: choiceResult.Choice, Description: choiceResult.Description,
				IterationsToChoice: currentIteration, TotalErrors: totalErrors,
				TokensInput: totalTokensInput, TokensOutput: totalTokensOutput,
				Model: lastModel, EffortLevel: lastEffort, AgentLabel: agentLabel,
				ReflectionGaps: gaps, ReflectionHandoff: handoff,
			}
		}

		// Build follow-up prompt
		if val != nil && output == "" {
			output = val.String()
		}

		followUp := "Based on this result, what would you like to check next? Call another tool or use choose() if ready."
		if currentIteration == maxIterations-1 && urgencyMessage == "" {
			followUp = "This is your final iteration. You must make a choice now using choose(CHOICE, DESCRIPTION)."
		} else if urgencyMessage != "" {
			followUp = urgencyMessage
		}

		var userMsg string
		if output != "" {
			userMsg = fmt.Sprintf("**Execution Output**\n\n```console\n%s\n```\n\n%s", output, followUp)
		} else {
			userMsg = fmt.Sprintf("**Tool executed successfully.**\n\n%s", followUp)
		}
		messages = append(messages, llm.Message{Role: "user", Content: userMsg})
		msgSeqID++
		if enableIndexing {
			mod.indexMessage(ctx, indexMessageArgs{WorkflowID: wfID, RunID: runID, SequenceID: msgSeqID, Iteration: currentIteration, Role: "user", Content: userMsg}).Get(ctx)
			mod.updateState(ctx, wfID, runID, currentIteration, false, nil)
		}
	}

	workflow.GetLogger(ctx).Warn("Agent failed to make choice within max iterations", "last_ran_at", lastRanAt)
	mod.recordMaxIterationsReached(ctx, maxIterations)
	mod.recordChoiceMade(ctx, "ERROR", maxIterations)
	maxIterDesc := "Agent failed to make a choice after maximum iterations"
	mod.recordCompletion(ctx, enableIndexing, wfID, runID, "ERROR", maxIterDesc, totalErrors, workflowStartTime, lastModel)
	mod.notifyRunEnded(ctx, notifyState, agentLabel, tenantName, wfID, runID, "ERROR", maxIterDesc)
	// lets capture if agent has opinions about what gaps and handoff would have been if it had more iterations
	gaps, handoff := mod.reflectIfRequested(ctx, args, enableIndexing, wfID, runID, messages, "ERROR", maxIterDesc)
	return &AgentWorkflowResults{
		Choice: "ERROR", Description: maxIterDesc,
		IterationsToChoice: maxIterations, TotalErrors: totalErrors, MaxIterationsReached: true,
		TokensInput: totalTokensInput, TokensOutput: totalTokensOutput,
		Model: lastModel, EffortLevel: lastEffort, AgentLabel: agentLabel,
		ReflectionGaps: gaps, ReflectionHandoff: handoff,
	}
}

// reflectIfRequested runs the post-choice reflection passes when the caller asked
// for them. It runs after the decision is recorded and is best-effort: a failure
// yields nil and never changes the returned choice.
func (mod *Module) reflectIfRequested(ctx workflow.Context, args AgentWorkflowArgs, enableIndexing bool, wfID, runID string, transcript []llm.Message, choice, description string) (*GapReport, *HandoffPlan) {
	if !args.ReflectGaps && !args.ReflectHandoff {
		return nil, nil
	}
	if workflow.GetVersion(ctx, "agent-reflection", workflow.DefaultVersion, 1) < 1 {
		return nil, nil
	}
	gaps, handoff := mod.runReflection(ctx, transcript, choice, description, args.ReflectGaps, args.ReflectHandoff)
	if rows := reflectionRows(gaps, handoff); enableIndexing && len(rows) > 0 {
		// Best-effort persist:
		mod.indexReflections(ctx, indexReflectionsArgs{WorkflowID: wfID, RunID: runID, Reflections: rows}).Get(ctx)
	}
	return gaps, handoff
}

func (mod *Module) updateState(ctx workflow.Context, wfID, runID string, iteration int, waiting bool, lastErr *string) {
	mod.indexStateUpdate(ctx, indexStateUpdateArgs{
		WorkflowID: wfID, RunID: runID, Iteration: iteration, WaitingForApproval: waiting, LastError: lastErr,
	}).Get(ctx)
}

func (mod *Module) recordCompletion(ctx workflow.Context, enabled bool, wfID, runID, choice, description string, totalErrors int, start time.Time, model string) {
	if !enabled {
		return
	}
	elapsed := elapsedSeconds(start, ctx)
	completedAt := workflow.Now(ctx)
	finalChoice := choice
	finalDesc := description
	errCount := totalErrors
	var modelPtr *string
	if model != "" {
		modelPtr = &model
	}

	mod.indexComplete(ctx, indexCompleteArgs{
		WorkflowID: wfID, RunID: runID, Status: mapCompletionStatus(choice),
		CompletedAt: completedAt, ElapsedSeconds: elapsed,
		FinalChoice: &finalChoice, FinalDescription: &finalDesc, TotalErrors: &errCount, Model: modelPtr,
	}).Get(ctx)
}

// policyRecord is the policy engine's answer as stored on the tool-call row.
type policyRecord struct {
	Decision   string
	Reasons    []string
	DecisionID string
	BundleRev  string
	// Answer is the answer of a policy asked before any person. The grant
	// fields name the remembered approval an allowed call runs on; the offer
	// fields, what a person may choose when the answer is to ask.
	Answer      string
	GrantLayer  string
	GrantID     string
	GrantScope  string
	GrantedBy   string
	GrantedAt   string
	Offer       []string
	Cluster     string
	MaxTTLHours int
}

// policyOffer is what the policy, asked first, said a person may choose.
type policyOffer struct {
	Choices     []string
	Cluster     string
	MaxTTLHours int
}

// consultPolicy evaluates the input with the policy engine. Any failure to obtain
// an explicit allow is a refusal: the engine fails closed.
func (mod *Module) consultPolicy(ctx workflow.Context, settings approvalPolicySettings, request policyInputBuilder) *policyRecord {
	res, err := mod.evaluatePolicy(ctx, policyEvalArgs{DataFile: settings.PolicyDataFile, RulesDir: settings.PolicyRulesDir, Query: settings.PolicyQuery, Timeout: settings.PolicyTimeout, Request: request}).Get(ctx)
	if err != nil {
		workflow.GetLogger(ctx).Warn("policy evaluation failed; refusing the call", "error", err)
		return &policyRecord{Decision: policyDecisionError, Reasons: []string{"policy unavailable: " + err.Error()}}
	}
	rec := &policyRecord{
		Decision: policyDecisionDeny, Reasons: res.DenyReasons, DecisionID: res.DecisionID, BundleRev: res.Revision,
		Answer: res.Answer, GrantLayer: res.GrantLayer, GrantID: res.GrantID, GrantScope: res.GrantScope,
		GrantedBy: res.GrantedBy, GrantedAt: res.GrantedAt, Offer: res.Offer, Cluster: res.Cluster, MaxTTLHours: res.MaxTTLHours,
	}
	if res.Allow {
		rec.Decision = policyDecisionAllow
		if res.GrantLayer == grantLayerRemembered {
			// The record says on what the call ran.
			rec.Reasons = append(rec.Reasons, fmt.Sprintf("ran on remembered approval %s (%s), given by %s at %s; ends %s", res.GrantID, res.GrantScope, res.GrantedBy, res.GrantedAt, res.GrantExpiresAt))
		}
	} else if len(rec.Reasons) == 0 {
		rec.Reasons = []string{"policy denied without a reason"}
	}
	return rec
}

// applyApprovalPolicyRecords copies the approval and policy outcome onto a
// tool-call record.
func applyApprovalPolicyRecords(rec *indexToolCallArgs, approval approvalOutcome, policy *policyRecord) {
	if approval.Result != "" {
		r := approval.Result
		rec.ApprovalResult = &r
	}
	if approval.Approver != "" {
		a := approval.Approver
		rec.ApprovedBy = &a
	}
	if !approval.ApprovedAt.IsZero() {
		t := approval.ApprovedAt
		rec.ApprovedAt = &t
	}
	if approval.CodeHash != "" {
		h := approval.CodeHash
		rec.ApprovalCodeHash = &h
	}
	if approval.Choice != "" {
		c := approval.Choice
		rec.ApprovalChoice = &c
	}
	if id, err := strconv.ParseInt(approval.GrantID, 10, 64); err == nil {
		rec.ApprovalGrantID = &id
	}
	if policy != nil {
		d := policy.Decision
		rec.PolicyDecision = &d
		rec.PolicyReasons = policy.Reasons
		if policy.DecisionID != "" {
			id := policy.DecisionID
			rec.PolicyDecisionID = &id
		}
		if policy.BundleRev != "" {
			rev := policy.BundleRev
			rec.PolicyBundleRev = &rev
		}
	}
}

// recordRefusedToolCall stores a tool call that was never executed because the
// approval or the policy refused it. Denials leave records too.
func (mod *Module) recordRefusedToolCall(ctx workflow.Context, wfID, runID string, seq, iteration int, toolName, code, reason string, approval approvalOutcome, policy *policyRecord) {
	rec := indexToolCallArgs{
		WorkflowID: wfID, RunID: runID, SequenceID: seq, Iteration: iteration,
		ToolName: toolName, ToolInput: &code, Error: &reason,
	}
	applyApprovalPolicyRecords(&rec, approval, policy)
	mod.indexToolCall(ctx, rec).Get(ctx)
}

// awaitRecordedApproval waits for a person's decision on one proposal through
// the call-bound protocol (approval.go) and adds what the record needs: the
// hash of the code decided on, who decided and when, the expiry, the waiting
// state on the run's row and the notices. An error is the workflow's own
// deadline or cancellation, which the caller handles as upstream's wait does.
func (mod *Module) awaitRecordedApproval(ctx workflow.Context, state *ApprovalState, request ApprovalRequest, deadline time.Time, timeout time.Duration, waiting *bool, indexing bool, wfID, runID string, notifyState *approvalNotifyState, ev notifyEvent) (approvalOutcome, error) {
	hash := codeHash(request.Code)
	outcome := approvalOutcome{CodeHash: hash}
	if timeout > 0 {
		outcome.ExpiresAt = workflow.Now(ctx).Add(timeout)
	}
	*waiting = true
	defer func() { *waiting = false }()
	announced := false
	vote, expired, err := awaitCallDecision(ctx, state, request, deadline, timeout, func(ApprovalRequest) {
		// The proposal is pending and carries its call ID: show it on the run's
		// row and tell whoever approves.
		announced = true
		if indexing {
			mod.updateWaitingState(ctx, wfID, runID, request.Iteration, true, hash)
		}
		ev.Kind, ev.CodeHash = notifyApprovalRequested, hash
		mod.notify(ctx, notifyState, ev)
	})
	if announced && indexing && ctx.Err() == nil {
		mod.updateWaitingState(ctx, wfID, runID, request.Iteration, false, "")
	}
	if err != nil {
		return outcome, err
	}
	switch {
	case expired:
		outcome.Result = approvalResultExpired
		outcome.Reason = fmt.Sprintf("no decision within %s", timeout)
	case vote.Decision == approvalDecisionApprove:
		outcome.Result = approvalResultApproved
		outcome.Approver = vote.Approver
		outcome.ApprovedAt = vote.ApprovedAt
		if outcome.ApprovedAt.IsZero() {
			outcome.ApprovedAt = workflow.Now(ctx)
		}
		outcome.CallID = vote.CallID
		if len(request.Offer) > 0 {
			// The question offered choices: record the one that counts, which is
			// the one call unless the person picked a wider one that was offered.
			outcome.Choice = offeredChoice(vote.Choice, request.Offer)
		}
	default:
		outcome.Result = approvalResultDenied
		outcome.Approver = vote.Approver
		outcome.ApprovedAt = vote.ApprovedAt
		outcome.Reason = "denied by approver"
	}
	ev.Kind, ev.Result, ev.Approver, ev.Reason, ev.Remember = notifyApprovalResolved, outcome.Result, outcome.Approver, outcome.Reason, outcome.Choice
	mod.notify(ctx, notifyState, ev)
	return outcome, nil
}

func (mod *Module) updateWaitingState(ctx workflow.Context, wfID, runID string, iteration int, waiting bool, pendingHash string) {
	mod.indexStateUpdate(ctx, indexStateUpdateArgs{
		WorkflowID: wfID, RunID: runID, Iteration: iteration, WaitingForApproval: waiting, PendingCodeHash: pendingHash,
	}).Get(ctx)
}

func mapCompletionStatus(choice string) string {
	switch choice {
	case "ERROR":
		return "ERROR"
	case "TIMEOUT":
		return "TIMED_OUT"
	default:
		return "COMPLETED"
	}
}

func elapsedSeconds(start time.Time, ctx workflow.Context) *int64 {
	secs := int64(workflow.Now(ctx).Sub(start).Seconds())
	return &secs
}

func unwrapDurableValues(args AgentWorkflowArgs) map[string]map[string]any {
	unwrappedParams := make(map[string]map[string]any)
	for module, params := range wfutil.Iterate(args.ToolParams) {
		unwrappedParams[module] = make(map[string]any)
		for key, durableVal := range wfutil.Iterate(params) {
			if durableVal != nil {
				unwrappedParams[module][key] = durableVal.Value
			}
		}
	}
	return unwrappedParams
}

func extractToolNames(tools []RegisteredTool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return names
}

func (mod *Module) preloadTools(repl *scriptrt.REPLSession, tools []RegisteredTool, execOpts ...scriptrt.REPLExecuteOption) error {
	for _, tool := range tools {
		if tool.ToolType == ToolTypeFunction {
			if _, _, err := repl.Execute(tool.Source, execOpts...); err != nil {
				return fmt.Errorf("failed to load tool %s: %w", tool.Name, err)
			}
		}
	}
	return nil
}

func (mod *Module) handleApproval(ctx workflow.Context, calledTool string, requireApproval bool, toolsMap map[string]*RegisteredTool, waiting *bool) bool {
	needsApproval := requireApproval
	if t, ok := toolsMap[calledTool]; ok && !t.ApprovalRequired {
		needsApproval = false
	}
	if !needsApproval {
		return true
	}

	*waiting = true
	ch := workflow.GetSignalChannel(ctx, approveOrDenySignalName)
	var decision string
	ch.Receive(ctx, &decision)
	*waiting = false

	return decision != "deny"
}

func (mod *Module) buildSystemPromptWithTools(args AgentWorkflowArgs) string {
	var prompt strings.Builder

	prompt.WriteString(`You are the maestro, an automation system capable of safely and reliably executing starlark code blocks. Your goal is
to complete the requested task.

ITERATIVE PROCESS:
1. Think step by step, perform one tool call at a time and decide the next step based on the result.
2. Start with simple tools and work your way up to more complex tools.
3. Examine the result you receive
4. Based on what you learned, decide the next step
5. Use validations to check if node is healthy.
6. Continue until you have enough information to make a decision. 
7. Conclude with choose("CHOICE", "DESCRIPTION") when ready

CRITICAL: Execute EXACTLY ONE tool call per iteration. This incremental approach allows informed decisions based on actual results rather than trying to predict all outcomes in advance.`)

	prompt.WriteString("\n\nAVAILABLE FINAL CHOICES (use choose(CHOICE, DESCRIPTION) when ready):\n")
	for choice, desc := range wfutil.Iterate(args.Choices) {
		fmt.Fprintf(&prompt, "- %s: %s\n", choice, desc)
	}

	prompt.WriteString(`

OUTPUT FORMAT FOR EACH ITERATION:

  - First provide your reasoning explaining what you're doing and why
  - Then provide the Starlark code in a markdown code block with ` + "```starlark" + `
  - Generate valid Starlark code (not Python)
  - Function tools are called without arguments: tool_name()
  - Expression tools must be executed EXACTLY as shown in their documentation
  - Each response should follow this format:
    [Your reasoning here explaining your approach]
    ` + "```starlark" + `
    [Your Starlark code here]
    ` + "```" + `

EXAMPLES:
✓ CORRECT (single tool calls):
  - ssh_connect_test()  # Function tool
  - ssh.execute(param("ctx", "host"), "uptime")  # Expression tool (exact code)
  - choose("HEALTHY", "System is functioning normally")

✗ INCORRECT (multiple tools in one statement):
  - ssh_connect_test() if check_network() else ssh_basic_diag()
  - {"connectivity": ssh_connect_test(), "disk": ssh_disk_health()}
  - choose("CRITICAL" if ssh_disk_health() else "OK", "status")

`)

	if len(args.Tools) > 0 {
		prompt.WriteString(mod.GetAvailableToolsInfo(args.Tools))
	} else {
		prompt.WriteString("No tools are available for this agent workflow. But still make an appropriate choice.\n")
	}

	return prompt.String()
}

func (mod *Module) GetAvailableToolsInfo(tools []RegisteredTool) string {
	if len(tools) == 0 {
		return "# Available Tools\nNo tools are available for this agent workflow.\n"
	}

	var moduleFunctionRefs []scriptrt.ModuleFunctionRef
	for _, tool := range tools {
		if tool.ToolType == ToolTypeExpression && tool.ModuleName != "" {
			moduleFunctionRefs = append(moduleFunctionRefs, scriptrt.ModuleFunctionRef{
				ToolName: tool.Name, ModuleName: tool.ModuleName, FunctionName: tool.FunctionName,
			})
		}
	}

	moduleDocs := scriptrt.GetDocsByModuleFunction(mod.runtime, moduleFunctionRefs)

	var info strings.Builder
	info.WriteString("# Available Tools\n")
	info.WriteString("These are the tools you can use in your Starlark code:\n\n")
	info.WriteString("To use a tool, execute exact code as shown in starlark code block:\n")

	for _, tool := range tools {
		switch tool.ToolType {
		case ToolTypeFunction:
			fmt.Fprintf(&info, "## %s\n%s\n```starlark\n%s()\n```\n\n", tool.Name, tool.Docstring, tool.Name)
		case ToolTypeExpression:
			docstring := tool.Docstring
			if moduleDoc, ok := moduleDocs[tool.Name]; ok && moduleDoc != "" {
				if docstring != "" {
					docstring = fmt.Sprintf("%s. %s", docstring, moduleDoc)
				} else {
					docstring = moduleDoc
				}
			}
			if docstring == "" {
				docstring = fmt.Sprintf("Execute %s.%s", tool.ModuleName, tool.FunctionName)
			}
			fmt.Fprintf(&info, "## %s\n%s\n```starlark\n%s\n```\n\n", tool.Name, docstring, tool.Source)
		default:
			fmt.Fprintf(&info, "## %s\n%s\n\n", tool.Name, tool.Docstring)
		}
	}

	return info.String()
}

func (mod *Module) recordIterationError(ctx workflow.Context, errorType string) {
	if mod.metrics != nil {
		mod.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
			CounterName: MetricAgentIterationErrorsTotal, IncrementValue: 1,
			AttributeValues: map[string]string{"error_type": errorType},
		})
	}
}

func (mod *Module) recordChoiceMade(ctx workflow.Context, choice string, iterations int) {
	if mod.metrics != nil {
		mod.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
			CounterName: MetricAgentChoiceMadeTotal, IncrementValue: 1,
			AttributeValues: map[string]string{"choice": choice},
		})
		mod.metrics.RecordFloatHistogramFromWorkflow(ctx, metrics.RecordFloatHistogramArgs{
			HistogramName: MetricAgentIterationsToChoiceHistogram, Value: float64(iterations),
			AttributeValues: map[string]string{"choice": choice},
		})
		if choice == "ERROR" {
			mod.recordIterationError(ctx, "workflow_error")
		}
	}
}

func (mod *Module) recordMaxIterationsReached(ctx workflow.Context, maxIterations int) {
	if mod.metrics != nil {
		mod.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
			CounterName: MetricAgentMaxIterationsReachedTotal, IncrementValue: 1,
		})
		mod.recordChoiceMade(ctx, "HELP", maxIterations)
	}
}
