// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type Timeout struct {
	StartToClose     time.Duration
	ScheduleToClose  time.Duration
	HeartbeatTimeout time.Duration
}

// DefaultFastTimeout is the default timeout for fast activities that is generous for retries
var DefaultFastTimeout = Timeout{
	StartToClose:    1 * time.Minute,
	ScheduleToClose: 30 * time.Minute,
	// HeartbeatTimeout: 0, // Explicitly no heartbeat by default
}

// DefaultSlowTimeout is the default timeout for slow activities that is generous for retries
var DefaultSlowTimeout = Timeout{
	StartToClose:    5 * time.Minute,
	ScheduleToClose: 3 * time.Hour,
	// HeartbeatTimeout: 0, // Explicitly no heartbeat by default
}

// RegisterActivity is a wrapper for the default `worker.RegisterActivity` provided by the Temporal SDK. By
// using this wrapper, the ergonomics of executing an activity is far better, because there is full type-safety
// provided, and there is no need to keep track of the string name of the activity.
//
// This function takes in both a `moduleName` and an `activityName`. The full activity name registered into temporal
// is a combination of these parts, separated by a '/' character.
//
// The `activityFunc` passed in must take in one argument, and return a pointer to another argument. These are the
// generic types I and O, and they should both be structs. This is best practice according to Temporal, since it
// allows backwards-compatible changes to the arguments of activities, and self-documents the arguments when viewed
// from the Temporal UI.
//
// The resulting `ExecuteActivityFunc[I, O]` can be called as a function to return a `Future[O]`, which has a
// similar API to a temporal-provided `Future`, except the `Get` function uses the generic type to provide a more
// convenient API.
// It also adds a timeout parameter, which is used to set the start-to-close and schedule-to-close timeouts.
//
// The options parameter at registration time sets default options. The returned ExecuteActivityFunc also accepts
// optional ActivityOption parameters at execution time, which will override the registration-time options.
func RegisterActivity[I, O any](
	worker worker.Worker,
	moduleName, activityName string,
	activityFunc func(ctx context.Context, i I) (*O, error),
	timeout Timeout,
	options ...ActivityOption,
) ExecuteActivityFunc[I, O] {
	fullActivityName := fmt.Sprintf("%s/%s", moduleName, activityName)
	worker.RegisterActivity(fullActivityName, activityFunc)

	return func(ctx workflow.Context, i I, executionOptions ...ActivityOption) Future[O] {
		activityOptions := workflow.ActivityOptions{
			StartToCloseTimeout:    timeout.StartToClose,
			ScheduleToCloseTimeout: timeout.ScheduleToClose,
			HeartbeatTimeout:       timeout.HeartbeatTimeout,
		}

		// apply options in order: defaults, registration-time options, execution-time options
		// later options override earlier ones
		allOptions := append(defaultOptions, options...)
		allOptions = append(allOptions, executionOptions...)
		for _, option := range allOptions {
			option(&activityOptions)
		}

		ctx = workflow.WithActivityOptions(ctx, activityOptions)
		return Future[O]{workflow.ExecuteActivity(ctx, fullActivityName, i)}
	}
}

// NewExecuteActivityFunc is a convenience function that allows type-safe activity execution
// from a workflow.
//
// registrationOptions apply at every dispatch (alongside executionOptions
// passed per-call), mirroring RegisterActivity's layering. The outer
// parameter was previously named "options" and shadowed by the inner closure
// parameter of the same name, silently dropping registration-time options.
func NewExecuteActivityFunc[I, O any](
	moduleName, activityName string,
	activityFunc func(ctx context.Context, i I) (*O, error),
	timeout Timeout,
	registrationOptions ...ActivityOption,
) ExecuteActivityFunc[I, O] {
	fullActivityName := fmt.Sprintf("%s/%s", moduleName, activityName)

	return func(ctx workflow.Context, i I, executionOptions ...ActivityOption) Future[O] {
		activityOptions := workflow.ActivityOptions{
			StartToCloseTimeout:    timeout.StartToClose,
			ScheduleToCloseTimeout: timeout.ScheduleToClose,
			HeartbeatTimeout:       timeout.HeartbeatTimeout,
		}

		// Apply options in order: defaults, registration-time, execution-time.
		// Later options override earlier ones.
		allOptions := append(defaultOptions, registrationOptions...)
		allOptions = append(allOptions, executionOptions...)
		for _, option := range allOptions {
			option(&activityOptions)
		}

		ctx = workflow.WithActivityOptions(ctx, activityOptions)
		return Future[O]{workflow.ExecuteActivity(ctx, fullActivityName, i)}
	}
}

// RenameActivity dispatches to oldFn for workflow histories from before the
// rename and to newFn for new workflows. The changeID must be unique across the
// codebase; the getversiondupes analyzer enforces this.
func RenameActivity[I, O any](
	changeID string,
	oldFn ExecuteActivityFunc[I, O],
	newFn ExecuteActivityFunc[I, O],
) ExecuteActivityFunc[I, O] {
	return func(ctx workflow.Context, i I, options ...ActivityOption) Future[O] {
		if workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return oldFn(ctx, i, options...)
		}
		return newFn(ctx, i, options...)
	}
}

// RenameModule bundles the legacy and canonical Temporal module names and the
// GetVersion change ID used to migrate an activity registration from one
// prefix to another.
type RenameModule struct {
	LegacyName    string
	CanonicalName string
	ChangeID      string
}

// RegisterRenamedActivity registers activityFunc under both the legacy and the
// canonical Temporal module names and returns an ExecuteActivityFunc that
// dispatches by workflow.GetVersion via RenameActivity.
func RegisterRenamedActivity[I, O any](
	worker worker.Worker,
	m RenameModule,
	activityName string,
	activityFunc func(ctx context.Context, i I) (*O, error),
	timeout Timeout,
	options ...ActivityOption,
) ExecuteActivityFunc[I, O] {
	return RenameActivity(
		m.ChangeID,
		RegisterActivity(worker, m.LegacyName, activityName, activityFunc, timeout, options...),
		RegisterActivity(worker, m.CanonicalName, activityName, activityFunc, timeout, options...),
	)
}

func WithActivityRetryPolicy(policy *temporal.RetryPolicy) ActivityOption {
	return func(options *workflow.ActivityOptions) {
		options.RetryPolicy = policy
	}
}

func WithActivityStartToCloseTimeout(timeout time.Duration) ActivityOption {
	return func(options *workflow.ActivityOptions) {
		options.StartToCloseTimeout = timeout
	}
}

// WithActivityScheduleToCloseTimeout bounds the total time an activity may
// spend queued and retrying, rather than only the duration of one attempt.
func WithActivityScheduleToCloseTimeout(timeout time.Duration) ActivityOption {
	return func(options *workflow.ActivityOptions) {
		options.ScheduleToCloseTimeout = timeout
	}
}

// WithActivityMaximumAttempts caps retries. It copies the current policy so the
// registered non-retryable error types survive the override.
func WithActivityMaximumAttempts(maximumAttempts int32) ActivityOption {
	return func(options *workflow.ActivityOptions) {
		policy := temporal.RetryPolicy{}
		if options.RetryPolicy != nil {
			policy = *options.RetryPolicy
		}
		policy.MaximumAttempts = maximumAttempts
		options.RetryPolicy = &policy
	}
}

// ActivityOption is a function that modifies workflow.ActivityOptions
type ActivityOption func(*workflow.ActivityOptions)

var defaultOptions []ActivityOption = []ActivityOption{
	WithActivityRetryPolicy(DefaultRetryPolicy),
}

// DefaultRetryPolicy is the default retry policy for activities.
// the comments are copied out of temporal's SDK for reference
var DefaultRetryPolicy = &temporal.RetryPolicy{
	// Backoff interval for the first retry. If BackoffCoefficient is 1.0 then it is used for all retries.
	// If not set or set to 0, a default interval of 1s will be used.
	InitialInterval: time.Second * 5,
	// Coefficient used to calculate the next retry backoff interval.
	// The next retry interval is previous interval multiplied by this coefficient.
	// Must be 1 or larger. Default is 2.0.
	BackoffCoefficient: 1.8,
	// Maximum backoff interval between retries. Exponential backoff leads to interval increase.
	// This value is the cap of the interval. Default is 100x of initial interval.
	MaximumInterval: 10 * time.Minute,
	// Maximum number of attempts. When exceeded the retries stop even if not expired yet.
	// If not set or set to 0, it means unlimited, and rely on activity ScheduleToCloseTimeout to stop.
	MaximumAttempts: 0,
}

func WithDefaultRetryPolicy() ActivityOption {
	return WithActivityRetryPolicy(DefaultRetryPolicy)
}

func WithQuickPollingRetryPolicy() ActivityOption {
	return WithActivityRetryPolicy(&temporal.RetryPolicy{
		InitialInterval:    time.Second * 5,
		BackoffCoefficient: 1.4,
		MaximumInterval:    5 * time.Minute,
	})
}

func WithSlowPollingRetryPolicy() ActivityOption {
	return WithActivityRetryPolicy(&temporal.RetryPolicy{
		InitialInterval:    time.Second * 10,
		BackoffCoefficient: 2.0,
		MaximumInterval:    20 * time.Minute,
	})
}

func RegisterReplayerActivity[I, O any](
	moduleName, activityName string,
	activityFunc func(ctx context.Context, i I) (*O, error),
) ExecuteActivityFunc[I, O] {
	fullActivityName := fmt.Sprintf("%s/%s", moduleName, activityName)

	return func(ctx workflow.Context, i I, options ...ActivityOption) Future[O] {
		return Future[O]{workflow.ExecuteActivity(ctx, fullActivityName, i)}
	}
}

type ExecuteActivityFunc[I, O any] func(ctx workflow.Context, i I, options ...ActivityOption) Future[O]

type Future[O any] struct{ fut workflow.Future }

func (f Future[O]) Get(ctx workflow.Context) (*O, error) {
	var res *O
	err := f.fut.Get(ctx, &res)
	return res, err
}

func (f Future[O]) IsReady() bool {
	return f.fut.IsReady()
}
