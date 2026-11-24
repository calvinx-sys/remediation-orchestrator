// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Test Input/Output structs for the dummy activity
type TestInput struct {
	Value string
}

type TestOutput struct {
	Result string
}

// Dummy activity function
func testActivity(ctx context.Context, input TestInput) (*TestOutput, error) {
	return &TestOutput{Result: "Processed: " + input.Value}, nil
}

// setupTestEnvironment sets up a common test environment with the necessary components
func setupTestEnvironment(t *testing.T) (*testsuite.WorkflowTestSuite, *testsuite.TestWorkflowEnvironment, worker.Worker) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	testWorker := worker.NewMockWorker()
	return testSuite, env, testWorker
}

// TestRetryPolicy verifies that the activity retry policy is correctly applied
func TestRetryPolicy(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Create a counter to track how many times the activity is called
	var attemptCount int32

	// Define an activity that will fail on the first attempt but succeed on the second
	failOnceActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		count := atomic.AddInt32(&attemptCount, 1)
		if count == 1 {
			return nil, errors.New("intentional failure on first attempt")
		}
		return &TestOutput{Result: "Succeeded on attempt " + string(rune('0'+count))}, nil
	}

	moduleName := "retryTest"
	activityName := "failOnceActivity"
	expectedFullName := moduleName + "/" + activityName

	// Create a retry policy with exactly 2 attempts
	retryPolicy := &temporal.RetryPolicy{
		InitialInterval:    100 * time.Millisecond,
		BackoffCoefficient: 1.0,
		MaximumInterval:    1 * time.Second,
		MaximumAttempts:    2, // Important: We expect it to retry once and succeed
	}

	timeout := Timeout{
		StartToClose:    1 * time.Second,
		ScheduleToClose: 10 * time.Second,
	}

	// Register the activity with our custom retry policy
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		failOnceActivity,
		timeout,
		WithActivityRetryPolicy(retryPolicy),
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(failOnceActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "retry-test"}
		future := executeActivity(ctx, input)
		output, err := future.Get(ctx)
		if err != nil {
			return "", err
		}
		return output.Result, nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed successfully
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}
	workflowErr := env.GetWorkflowError()
	if workflowErr != nil {
		t.Fatalf("Workflow failed with error: %v", workflowErr)
	}

	// Verify the activity was attempted exactly twice
	if atomic.LoadInt32(&attemptCount) != 2 {
		t.Errorf("Expected activity to be attempted exactly 2 times, but was attempted %d times", attemptCount)
	}

	// Verify the expected result
	var result string
	err := env.GetWorkflowResult(&result)
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	expectedResult := "Succeeded on attempt 2"
	if result != expectedResult {
		t.Errorf("Expected result %q, got %q", expectedResult, result)
	}
}

// TestRetryPolicyMaximumAttemptsExceeded verifies that the activity fails when maximum retry attempts are exceeded
func TestRetryPolicyMaximumAttemptsExceeded(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Create a counter to track how many times the activity is called
	var attemptCount int32

	// Define an activity that will always fail
	alwaysFailActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		count := atomic.AddInt32(&attemptCount, 1)
		return nil, errors.New("intentional failure, attempt " + string(rune('0'+count)))
	}

	moduleName := "maxRetryTest"
	activityName := "alwaysFailActivity"
	expectedFullName := moduleName + "/" + activityName

	// Create a retry policy with exactly 3 attempts
	retryPolicy := &temporal.RetryPolicy{
		InitialInterval:    50 * time.Millisecond,
		BackoffCoefficient: 1.0,
		MaximumInterval:    500 * time.Millisecond,
		MaximumAttempts:    3, // Important: We expect it to retry twice and then fail
	}

	timeout := Timeout{
		StartToClose:    1 * time.Second,
		ScheduleToClose: 10 * time.Second,
	}

	// Register the activity with our custom retry policy
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		alwaysFailActivity,
		timeout,
		WithActivityRetryPolicy(retryPolicy),
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(alwaysFailActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "max-retry-test"}
		future := executeActivity(ctx, input)
		output, err := future.Get(ctx)
		if err != nil {
			return "Got expected error", err
		}
		return output.Result, nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed with an error
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	workflowErr := env.GetWorkflowError()
	if workflowErr == nil {
		t.Fatal("Expected workflow to fail, but it succeeded")
	}

	// Verify the activity was attempted exactly 3 times (MaximumAttempts)
	if atomic.LoadInt32(&attemptCount) != 3 {
		t.Errorf("Expected activity to be attempted exactly 3 times, but was attempted %d times", attemptCount)
	}
}

// TestActivityTimeout verifies that the activity times out with the configured timeout
func TestActivityTimeout(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Define a slow activity that sleeps longer than the timeout
	slowActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		// Try to sleep for longer than the timeout
		select {
		case <-time.After(2 * time.Second):
			return &TestOutput{Result: "This should never be returned"}, nil
		case <-ctx.Done():
			// This is what should happen - the activity should be canceled by timeout
			return nil, ctx.Err()
		}
	}

	moduleName := "timeoutTest"
	activityName := "slowActivity"
	expectedFullName := moduleName + "/" + activityName

	// Set a very short timeout to ensure the activity times out
	shortTimeout := Timeout{
		StartToClose:    500 * time.Millisecond, // Activity should time out after 500ms
		ScheduleToClose: 1 * time.Second,
	}

	// Set the retry policy to not retry on timeouts
	retryPolicy := &temporal.RetryPolicy{
		InitialInterval:        50 * time.Millisecond,
		BackoffCoefficient:     1.0,
		MaximumInterval:        500 * time.Millisecond,
		MaximumAttempts:        1,
		NonRetryableErrorTypes: []string{"TimeoutError"},
	}

	// Register the activity with a short timeout
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		slowActivity,
		shortTimeout,
		WithActivityRetryPolicy(retryPolicy),
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(slowActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "timeout-test"}
		future := executeActivity(ctx, input)
		_, err := future.Get(ctx)
		if err != nil {
			return "Got expected timeout error", err
		}
		return "Activity completed unexpectedly", nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	// Verify we got an error (timeout)
	workflowErr := env.GetWorkflowError()
	if workflowErr == nil {
		t.Fatal("Expected workflow to fail with timeout, but it succeeded")
	}

	// Verify the error is a timeout error
	var result string
	err := env.GetWorkflowResult(&result)
	if err == nil {
		t.Fatalf("Expected timeout error, but got result: %s", result)
	}

	// Check that the error is a timeout error
	if !temporal.IsTimeoutError(workflowErr) {
		t.Errorf("Expected a timeout error, but got: %v", workflowErr)
	}
}

// TestExecutionTimeOptionsOverrideRegistrationOptions verifies that execution-time options override registration-time options
func TestExecutionTimeOptionsOverrideRegistrationOptions(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Create a counter to track how many times the activity is called
	var attemptCount int32

	// Define an activity that will always fail
	alwaysFailActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		atomic.AddInt32(&attemptCount, 1)
		return nil, errors.New("intentional failure")
	}

	moduleName := "overrideTest"
	activityName := "alwaysFailActivity"
	expectedFullName := moduleName + "/" + activityName

	// Registration-time retry policy: 2 attempts
	registrationRetryPolicy := &temporal.RetryPolicy{
		InitialInterval:    50 * time.Millisecond,
		BackoffCoefficient: 1.0,
		MaximumInterval:    500 * time.Millisecond,
		MaximumAttempts:    2,
	}

	// Execution-time retry policy: 5 attempts (should override registration-time)
	executionRetryPolicy := &temporal.RetryPolicy{
		InitialInterval:    50 * time.Millisecond,
		BackoffCoefficient: 1.0,
		MaximumInterval:    500 * time.Millisecond,
		MaximumAttempts:    5,
	}

	timeout := Timeout{
		StartToClose:    1 * time.Second,
		ScheduleToClose: 10 * time.Second,
	}

	// Register the activity with 2 attempts
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		alwaysFailActivity,
		timeout,
		WithActivityRetryPolicy(registrationRetryPolicy),
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(alwaysFailActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow - call with execution-time options that override registration-time options
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "override-test"}
		// Call with execution-time retry policy (5 attempts) that overrides registration-time (2 attempts)
		future := executeActivity(ctx, input, WithActivityRetryPolicy(executionRetryPolicy))
		_, err := future.Get(ctx)
		if err != nil {
			return "Got expected error", err
		}
		return "Unexpected success", nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed with an error
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	workflowErr := env.GetWorkflowError()
	if workflowErr == nil {
		t.Fatal("Expected workflow to fail, but it succeeded")
	}

	// Verify the activity was attempted exactly 5 times (execution-time policy), not 2 (registration-time policy)
	actualAttempts := atomic.LoadInt32(&attemptCount)
	if actualAttempts != 5 {
		t.Errorf("Expected activity to be attempted exactly 5 times (execution-time policy), but was attempted %d times", actualAttempts)
	}
}

// TestExecutionTimeOptionsWithMultipleOptions verifies that multiple execution-time options can be applied
func TestExecutionTimeOptionsWithMultipleOptions(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Create a counter to track how many times the activity is called
	var attemptCount int32

	// Define an activity that will fail on the first attempt but succeed on the second
	failOnceActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		count := atomic.AddInt32(&attemptCount, 1)
		if count == 1 {
			return nil, errors.New("intentional failure on first attempt")
		}
		return &TestOutput{Result: "Success"}, nil
	}

	moduleName := "multiOptionTest"
	activityName := "failOnceActivity"
	expectedFullName := moduleName + "/" + activityName

	// Custom retry policy for execution time
	executionRetryPolicy := &temporal.RetryPolicy{
		InitialInterval:    100 * time.Millisecond,
		BackoffCoefficient: 1.5,
		MaximumInterval:    2 * time.Second,
		MaximumAttempts:    3,
	}

	// Custom activity option to set TaskQueue
	withTaskQueue := func(options *workflow.ActivityOptions) {
		options.TaskQueue = "custom-task-queue"
	}

	timeout := Timeout{
		StartToClose:    1 * time.Second,
		ScheduleToClose: 5 * time.Second,
	}

	// Register the activity with default options
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		failOnceActivity,
		timeout,
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(failOnceActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow - call with multiple execution-time options
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "multi-option-test"}
		// Call with multiple execution-time options
		future := executeActivity(ctx, input,
			WithActivityRetryPolicy(executionRetryPolicy),
			withTaskQueue,
		)
		output, err := future.Get(ctx)
		if err != nil {
			return "", err
		}
		return output.Result, nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed successfully
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}
	workflowErr := env.GetWorkflowError()
	if workflowErr != nil {
		t.Fatalf("Workflow failed with error: %v", workflowErr)
	}

	// Verify the activity was attempted exactly 2 times (failed once, then succeeded)
	actualAttempts := atomic.LoadInt32(&attemptCount)
	if actualAttempts != 2 {
		t.Errorf("Expected activity to be attempted exactly 2 times, but was attempted %d times", actualAttempts)
	}

	// Verify the expected result
	var result string
	err := env.GetWorkflowResult(&result)
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	expectedResult := "Success"
	if result != expectedResult {
		t.Errorf("Expected result %q, got %q", expectedResult, result)
	}
}

// TestExecutionTimeOptionsWithDifferentTimeouts verifies that execution-time timeout options override registration-time timeouts
func TestExecutionTimeOptionsWithDifferentTimeouts(t *testing.T) {
	_, env, testWorker := setupTestEnvironment(t)

	// Define a slow activity
	slowActivity := func(ctx context.Context, input TestInput) (*TestOutput, error) {
		// Simulate work that takes time
		select {
		case <-time.After(1500 * time.Millisecond):
			return &TestOutput{Result: "Completed"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	moduleName := "timeoutOverrideTest"
	activityName := "slowActivity"
	expectedFullName := moduleName + "/" + activityName

	// Registration-time timeout: 500ms (should cause timeout)
	shortTimeout := Timeout{
		StartToClose:    500 * time.Millisecond,
		ScheduleToClose: 2 * time.Second,
	}

	// Custom option to set a longer timeout at execution time
	withLongerTimeout := func(options *workflow.ActivityOptions) {
		options.StartToCloseTimeout = 3 * time.Second
		options.ScheduleToCloseTimeout = 5 * time.Second
	}

	// No retry on timeout
	noRetryPolicy := &temporal.RetryPolicy{
		MaximumAttempts: 1,
	}

	// Register the activity with short timeout
	executeActivity := RegisterActivity(
		testWorker,
		moduleName, activityName,
		slowActivity,
		shortTimeout,
		WithActivityRetryPolicy(noRetryPolicy),
	)

	// Register the activity with the test environment
	env.RegisterActivityWithOptions(slowActivity, activity.RegisterOptions{
		Name: expectedFullName,
	})

	// Define the test workflow - call with longer timeout at execution time
	testWorkflow := func(ctx workflow.Context) (string, error) {
		input := TestInput{Value: "timeout-override-test"}
		// Call with execution-time timeout option that overrides registration-time short timeout
		future := executeActivity(ctx, input, withLongerTimeout)
		output, err := future.Get(ctx)
		if err != nil {
			return "", err
		}
		return output.Result, nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	// Verify the workflow completed successfully (should not timeout with longer execution-time timeout)
	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}
	workflowErr := env.GetWorkflowError()
	if workflowErr != nil {
		t.Fatalf("Workflow should have succeeded with longer execution-time timeout, but failed with error: %v", workflowErr)
	}

	// Verify the expected result
	var result string
	err := env.GetWorkflowResult(&result)
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	expectedResult := "Completed"
	if result != expectedResult {
		t.Errorf("Expected result %q, got %q", expectedResult, result)
	}
}

func TestRenameActivityUsesOldFnForDefaultVersion(t *testing.T) {
	testRenameActivityVersion(t, workflow.DefaultVersion, "legacy")
}

func TestRenameActivityUsesNewFnForVersionOne(t *testing.T) {
	testRenameActivityVersion(t, workflow.Version(1), "canonical")
}

func testRenameActivityVersion(t *testing.T, version workflow.Version, want string) {
	t.Helper()

	_, env, testWorker := setupTestEnvironment(t)

	const changeID = "test-rename-activity"

	legacyFn := RegisterActivity(testWorker, "legacy", "do", testActivity, DefaultFastTimeout)
	canonicalFn := RegisterActivity(testWorker, "canonical", "do", testActivity, DefaultFastTimeout)
	executeActivity := RenameActivity(changeID, legacyFn, canonicalFn)

	env.RegisterActivityWithOptions(func(ctx context.Context, input TestInput) (*TestOutput, error) {
		return &TestOutput{Result: "legacy"}, nil
	}, activity.RegisterOptions{Name: "legacy/do"})
	env.RegisterActivityWithOptions(func(ctx context.Context, input TestInput) (*TestOutput, error) {
		return &TestOutput{Result: "canonical"}, nil
	}, activity.RegisterOptions{Name: "canonical/do"})
	env.OnGetVersion(changeID, workflow.DefaultVersion, workflow.Version(1)).Return(version)

	testWorkflow := func(ctx workflow.Context) (string, error) {
		output, err := executeActivity(ctx, TestInput{Value: "test"}).Get(ctx)
		if err != nil {
			return "", err
		}
		return output.Result, nil
	}

	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)

	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed with error: %v", err)
	}

	var result string
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("failed to get workflow result: %v", err)
	}
	if result != want {
		t.Fatalf("result = %q, want %q", result, want)
	}
}

func TestWithActivityMaximumAttemptsKeepsTheRegisteredPolicy(t *testing.T) {
	registered := &temporal.RetryPolicy{NonRetryableErrorTypes: []string{"user_timeout"}}
	options := workflow.ActivityOptions{RetryPolicy: registered}
	WithActivityMaximumAttempts(3)(&options)
	if options.RetryPolicy.MaximumAttempts != 3 {
		t.Fatalf("MaximumAttempts = %d, want 3", options.RetryPolicy.MaximumAttempts)
	}
	if got := options.RetryPolicy.NonRetryableErrorTypes; len(got) != 1 || got[0] != "user_timeout" {
		t.Fatalf("NonRetryableErrorTypes = %v, want the registered types kept", got)
	}
	if registered.MaximumAttempts != 0 {
		t.Fatal("the shared registered policy was mutated")
	}

	var bare workflow.ActivityOptions
	WithActivityMaximumAttempts(1)(&bare)
	if bare.RetryPolicy == nil || bare.RetryPolicy.MaximumAttempts != 1 {
		t.Fatalf("RetryPolicy = %+v, want a fresh policy with one attempt", bare.RetryPolicy)
	}
}
