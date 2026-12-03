// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// cdcSlotLostAfterSeed is the stop-on-slot-loss gate: after a run has been
// seeded, a gone/invalidated slot means STOP (quit), not auto-re-seed; before
// the first seed a missing slot is just the initial bootstrap.
func TestCdcSlotLostAfterSeed(t *testing.T) {
	cases := []struct {
		name       string
		seededOnce bool
		probe      cdcProbeResult
		want       bool
	}{
		{"never seeded, no slot yet → initial bootstrap", false, cdcProbeResult{SlotExists: false}, false},
		{"never seeded, slot present → keep bootstrapping", false, cdcProbeResult{SlotExists: true}, false},
		{"seeded + healthy slot → keep running", true, cdcProbeResult{SlotExists: true, SlotLost: false}, false},
		{"seeded, slot gone (watchdog dropped) → stop", true, cdcProbeResult{SlotExists: false}, true},
		{"seeded, slot invalidated (wal_status=lost) → stop", true, cdcProbeResult{SlotExists: true, SlotLost: true}, true},
	}
	for _, c := range cases {
		p := c.probe
		if got := cdcSlotLostAfterSeed(c.seededOnce, &p); got != c.want {
			t.Errorf("%s: cdcSlotLostAfterSeed(%v, %+v) = %v, want %v", c.name, c.seededOnce, c.probe, got, c.want)
		}
	}
}

// A manager started resume-only (cdc_resume) continues an existing run and
// never bootstraps: where its probe finds nothing to continue it fails,
// non-retryably, before the first bootstrap command. Without the flag the same
// probe takes the bootstrap path, and the flag is not carried into
// continue-as-new.
func TestCDCManagerResumeOnly(t *testing.T) {
	once := temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1})
	// run executes the manager against a probe that finds no run and a
	// prepare-environment step (the bootstrap's first command) that fails, and
	// reports how often the bootstrap path was entered.
	run := func(t *testing.T, in cdcManagerInput, canSuggested bool) (prepares int, err error) {
		t.Helper()
		mod := &Service{}
		mod.cdcProbeFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_probe", mod.cdcProbeActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		mod.cdcPrepareEnvFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_prepare_env", mod.cdcPrepareEnvActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		env.SetContinueAsNewSuggested(canSuggested)
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcProbeResult, error) {
			return &cdcProbeResult{}, nil
		}, activity.RegisterOptions{Name: "lakehouse/cdc_probe"})
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcNoResult, error) {
			prepares++
			return nil, errors.New("prepare environment failed")
		}, activity.RegisterOptions{Name: "lakehouse/cdc_prepare_env"})
		env.ExecuteWorkflow(mod.cdcManagerWorkflow, in)
		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		return prepares, env.GetWorkflowError()
	}
	carried := func(t *testing.T, err error) cdcManagerInput {
		t.Helper()
		var can *workflow.ContinueAsNewError
		if !errors.As(err, &can) || can.WorkflowType == nil || can.WorkflowType.Name != CDCManagerWorkflowName {
			t.Fatalf("want a continue-as-new of the manager, got %v", err)
		}
		var in cdcManagerInput
		if derr := converter.GetDefaultDataConverter().FromPayloads(can.Input, &in); derr != nil {
			t.Fatalf("decode the carried input: %v", derr)
		}
		return in
	}

	// Resume-only, nothing to continue: the failure, and no bootstrap command.
	prepares, err := run(t, cdcManagerInput{ResumeOnly: true}, false)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() || prepares != 0 {
		t.Fatalf("resume-only without a run must fail non-retryably before the bootstrap: err=%v prepares=%d", err, prepares)
	}
	if !strings.Contains(err.Error(), "resume-only") {
		t.Errorf("the failure does not say why: %v", err)
	}

	// Without the flag the same probe is the first bootstrap, attempted and
	// retried until the run continues as new.
	prepares, err = run(t, cdcManagerInput{}, false)
	if prepares == 0 {
		t.Fatalf("a manager without the flag must enter the bootstrap: err=%v", err)
	}
	if in := carried(t, err); in.ResumeOnly {
		t.Errorf("continue-as-new carried ResumeOnly: %+v", in)
	}

	// A resume-only run that continues as new hands over without the flag.
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true, SeededOnce: true}, true)
	if in := carried(t, err); in.ResumeOnly || !in.SeededOnce || prepares != 0 {
		t.Errorf("continue-as-new of a resume-only run: input %+v, prepares %d; want SeededOnce only", in, prepares)
	}
}

// An input recorded without the field decodes it as false, and an input
// without the flag encodes as it did before the field existed.
func TestCDCManagerInputResumeOnlyEncoding(t *testing.T) {
	var recorded cdcManagerInput
	if err := json.Unmarshal([]byte(`{"state":{"breach":2},"seeded_once":true}`), &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.ResumeOnly || !recorded.SeededOnce || recorded.State.Breach != 2 {
		t.Errorf("recorded input decoded as %+v", recorded)
	}
	raw, err := json.Marshal(cdcManagerInput{SeededOnce: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "resume_only") {
		t.Errorf("an input without the flag encodes it: %s", raw)
	}
	if raw, err = json.Marshal(cdcManagerInput{ResumeOnly: true}); err != nil || !strings.Contains(string(raw), `"resume_only":true`) {
		t.Errorf("a resume-only input encodes as %s (%v)", raw, err)
	}
}

// The failure names what the probe found, so the operator sees which part of
// the run is gone.
func TestCDCResumeOnlyError(t *testing.T) {
	err := cdcResumeOnlyError(&cdcProbeResult{ManifestExists: true, SlotExists: true, SlotLost: true})
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() {
		t.Fatalf("want a non-retryable %s error, got %v", cdcResumeOnlyErrType, err)
	}
	for _, want := range []string{"manifest=true", "consistent point=false", "slot=true", "slot lost=true"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
}
