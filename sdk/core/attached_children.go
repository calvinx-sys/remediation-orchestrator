// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const attachedChildrenKey = "attached-child-workflows"

// cancelAttachedChildrenVersion gates the cleanup's commands, which runs that
// started before the cleanup existed never recorded.
const cancelAttachedChildrenVersion = "cancel-attached-children-before-close"

// cancelAttachedChildrenTimeout bounds the whole cleanup: waiting for children
// to start and every cancel_workflows activity.
const cancelAttachedChildrenTimeout = time.Minute

// interruptAttachedStartVersion gates returning from an attached launch when
// the workflow is cancelled before the child starts. Runs that started before
// it waited for the start, however long it took.
const interruptAttachedStartVersion = "interrupt-attached-child-start-on-cancel"

// cancelWorkflowsBatchSize caps the workflows in one cancel_workflows input.
// Temporal limits a workflow ID to 1000 bytes, which JSON escaping can grow to
// 6000, so an input stays under about 600 KiB. The cleanup schedules one
// activity at a time, so this also bounds what it adds to a workflow task
// completion, well under Temporal's 2 MiB payload and 4 MiB message limits.
const cancelWorkflowsBatchSize = 100

// attachedChildren holds the attached children a script run has started that
// have not closed, in launch order. A child is added when its start command is
// issued, before the launching coroutine can yield, and dropped once it closes,
// so neither closed children nor their results are kept.
type attachedChildren struct {
	// root is the workflow's own context. Only its cancellation interrupts a
	// launch waiting for its child to start.
	root              workflow.Context
	cancelWorkflowsFn temporalutil.ExecuteActivityFunc[cancelWorkflowsArgs, cancelWorkflowsResult]
	open              []attachedChild
	// pruning is set while a coroutine drops closed children from open.
	pruning bool
}

type attachedChild struct {
	// ctx is the context the child was started with. Only a child whose ctx
	// is cancelled is sent a cancellation request.
	ctx    workflow.Context
	future workflow.ChildWorkflowFuture
}

// closed reports whether the child has closed or failed to start. It checks
// IsReady instead of calling Get, which interceptors observe as the script
// reading the result.
func (c attachedChild) closed() bool {
	return c.future.IsReady()
}

// WithAttachedChildren returns a context that records, for
// CancelAttachedChildren, the children started with it or any context derived
// from it using the WithAttached option. root is the workflow's own context.
func WithAttachedChildren(ctx, root workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, attachedChildrenKey, &attachedChildren{root: root})
}

// trackAttachedChild records a child whose start command was just issued with
// ctx. It must not yield, so that a coroutine cannot be cancelled and clean up
// before the child is recorded. It does nothing when ctx does not derive from
// WithAttachedChildren.
func (m *Maestro) trackAttachedChild(ctx workflow.Context, future workflow.ChildWorkflowFuture) {
	list, ok := ctx.Value(attachedChildrenKey).(*attachedChildren)
	if !ok {
		return
	}
	list.cancelWorkflowsFn = m.cancelWorkflowsFn
	list.open = append(list.open, attachedChild{ctx: ctx, future: future})
	if !list.pruning {
		list.pruning = true
		// Cancelling ctx must not stop the pruning, which issues no commands.
		pruneCtx, _ := workflow.NewDisconnectedContext(ctx)
		workflow.Go(pruneCtx, list.dropClosed)
	}
}

// waitForAttachedStart waits for a child recorded with trackAttachedChild to
// start or fail to start. If the workflow is cancelled first, and so is ctx,
// it returns an error instead, so that the script can reach
// CancelAttachedChildren, which still holds the child and waits a bounded time
// for it to start. A launch from a context the workflow's cancellation does not
// reach, such as a cancellation handler's, waits as before. It does not wait
// when ctx does not derive from WithAttachedChildren.
func waitForAttachedStart(ctx workflow.Context, future workflow.ChildWorkflowFuture) error {
	list, ok := ctx.Value(attachedChildrenKey).(*attachedChildren)
	if !ok {
		return nil
	}
	execution := future.GetChildWorkflowExecution()
	interrupted := func() bool { return ctx.Err() != nil && list.root.Err() != nil }
	// Await on a cancelled ctx would return at once.
	waitCtx, _ := workflow.NewDisconnectedContext(ctx)
	_ = workflow.Await(waitCtx, func() bool { return execution.IsReady() || interrupted() })
	if execution.IsReady() || workflow.GetVersion(ctx, interruptAttachedStartVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	return ctx.Err()
}

// dropClosed removes children from open as they close, and returns once none
// is open. While it waits, each scheduler pass checks open children only up
// to the first closed one, and changes nothing.
func (l *attachedChildren) dropClosed(ctx workflow.Context) {
	for len(l.open) > 0 {
		// Await fails only when ctx is cancelled, and ctx is disconnected.
		_ = workflow.Await(ctx, func() bool { return slices.ContainsFunc(l.open, attachedChild.closed) })
		l.open = slices.DeleteFunc(l.open, attachedChild.closed)
	}
	l.pruning = false
}

// CancelAttachedChildren makes one bounded attempt, of about a minute in all,
// to request cancellation of each recorded child that is still open and whose
// start context is cancelled. It sends the requests for started children
// first, and waits for others to start only when it has nothing to send. A
// failure is logged and the caller goes on to close. It does not wait for the
// children to finish.
//
// The SDK already requests cancellation of such children, but the server
// drops that request when the workflow closes before delivering it, so a
// workflow calls this before it closes. Activities send the requests, so they
// do not count against the workflow's limit on pending cancel requests, and
// each names the child's first run, so it follows the child across
// continue-as-new but never reaches another workflow that reused the ID.
func CancelAttachedChildren(ctx workflow.Context) {
	list, ok := ctx.Value(attachedChildrenKey).(*attachedChildren)
	if !ok {
		return
	}
	var pending []attachedChild
	for _, c := range list.open {
		// A child's future resolves only when the child closes, not when the
		// context it was started with is cancelled.
		if c.ctx.Err() != nil && !c.closed() {
			pending = append(pending, c)
		}
	}
	if len(pending) == 0 || workflow.GetVersion(ctx, cancelAttachedChildrenVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	ctx, _ = workflow.NewDisconnectedContext(ctx)
	logger := workflow.GetLogger(ctx)
	deadline := workflow.Now(ctx).Add(cancelAttachedChildrenTimeout)

	// send requests cancellation of a batch, and reports false once the
	// cleanup is out of time.
	send := func(batch []workflowToCancel) bool {
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			logger.Warn("Ran out of time to cancel attached child workflows")
			return false
		}
		_, err := list.cancelWorkflowsFn(ctx, cancelWorkflowsArgs{Workflows: batch},
			temporalutil.WithActivityMaximumAttempts(3),
			temporalutil.WithActivityStartToCloseTimeout(remaining),
			temporalutil.WithActivityScheduleToCloseTimeout(remaining),
		).Get(ctx)
		if err != nil {
			logger.Warn("Failed to cancel attached child workflows", "count", len(batch), "error", err)
		}
		return true
	}
	started := func(c attachedChild) bool {
		return c.closed() || c.future.GetChildWorkflowExecution().IsReady()
	}

	for len(pending) > 0 {
		var unstarted []attachedChild
		var batch []workflowToCancel
		for _, c := range pending {
			if c.closed() {
				continue
			}
			execution := c.future.GetChildWorkflowExecution()
			if !execution.IsReady() {
				unstarted = append(unstarted, c)
				continue
			}
			var we workflow.Execution
			if err := execution.Get(ctx, &we); err != nil {
				// The child did not start, so there is nothing to cancel.
				continue
			}
			batch = append(batch, workflowToCancel{WorkflowID: we.ID, FirstExecutionRunID: we.RunID})
			if len(batch) == cancelWorkflowsBatchSize {
				if !send(batch) {
					return
				}
				batch = nil
			}
		}
		if len(batch) > 0 && !send(batch) {
			return
		}
		pending = unstarted
		if len(pending) == 0 || slices.ContainsFunc(pending, started) {
			continue
		}
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining > 0 {
			ok, err := workflow.AwaitWithTimeout(ctx, remaining, func() bool { return slices.ContainsFunc(pending, started) })
			if ok && err == nil {
				continue
			}
		}
		logger.Warn("Attached child workflows did not start in time to be cancelled", "count", len(pending))
		return
	}
}
