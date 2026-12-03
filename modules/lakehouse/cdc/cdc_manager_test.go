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
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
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
// probe takes the bootstrap path. The flag is carried into continue-as-new,
// so a successor does not bootstrap either. A start that names its run and
// epoch (ResumeRunID, ResumeEpoch) fails at a first probe that does not show
// that run, at that epoch, with a usable slot, before the slot-loss cleanup;
// a probe that matches ends the check, and slot loss after it takes the
// regular stop path.
func TestCDCManagerResumeOnly(t *testing.T) {
	once := temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1})
	// run executes the manager against a probe that answers with the given
	// result and a prepare-environment step (the bootstrap's first command)
	// that fails, and reports how often the bootstrap path was entered. drops
	// counts the slot-loss cleanups (slot and manifest dropped) of the last
	// run. The executor is multitenant with no tenant in the workflow context,
	// so it resolves no consumer id: the manager starts no consumer and the
	// stop on slot loss skips its cancel requests.
	var drops int
	run := func(t *testing.T, in cdcManagerInput, probe cdcProbeResult, canSuggested bool) (prepares int, err error) {
		t.Helper()
		drops = 0
		mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
		mod.cdcProbeFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_probe", mod.cdcProbeActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		mod.cdcPrepareEnvFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_prepare_env", mod.cdcPrepareEnvActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		mod.cdcDropSlotFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_drop_slot", mod.cdcDropSlotActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		env.SetContinueAsNewSuggested(canSuggested)
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcProbeResult, error) {
			return &probe, nil
		}, activity.RegisterOptions{Name: "lakehouse/cdc_probe"})
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcNoResult, error) {
			prepares++
			return nil, errors.New("prepare environment failed")
		}, activity.RegisterOptions{Name: "lakehouse/cdc_prepare_env"})
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcNoResult, error) {
			drops++
			return &cdcNoResult{}, nil
		}, activity.RegisterOptions{Name: "lakehouse/cdc_drop_slot"})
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
	prepares, err := run(t, cdcManagerInput{ResumeOnly: true}, cdcProbeResult{}, false)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() || prepares != 0 {
		t.Fatalf("resume-only without a run must fail non-retryably before the bootstrap: err=%v prepares=%d", err, prepares)
	}
	if !strings.Contains(err.Error(), "resume-only") {
		t.Errorf("the failure does not say why: %v", err)
	}

	// Without the flag the same probe is the first bootstrap, attempted and
	// retried until the run continues as new.
	prepares, err = run(t, cdcManagerInput{}, cdcProbeResult{}, false)
	if prepares == 0 {
		t.Fatalf("a manager without the flag must enter the bootstrap: err=%v", err)
	}
	if in := carried(t, err); in.ResumeOnly {
		t.Errorf("continue-as-new carried ResumeOnly: %+v", in)
	}

	// A resume-only run that continues as new hands the flag over.
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true, SeededOnce: true}, cdcProbeResult{}, true)
	if in := carried(t, err); !in.ResumeOnly || !in.SeededOnce || prepares != 0 {
		t.Errorf("continue-as-new of a resume-only run: input %+v, prepares %d; want ResumeOnly and SeededOnce", in, prepares)
	}

	// A seed that never completes hands over unseeded. A slot lost after that
	// reads as a first bootstrap to an unseeded manager: the successor of a
	// resume-only run fails instead, before the first bootstrap command.
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true}, cdcProbeResult{}, true)
	successor := carried(t, err)
	if !successor.ResumeOnly || successor.SeededOnce || prepares != 0 {
		t.Fatalf("continue-as-new of an unseeded resume-only run: input %+v, prepares %d; want ResumeOnly only", successor, prepares)
	}
	lost := cdcProbeResult{ManifestExists: true, HasC: true, RunID: "run-a", SlotExists: true, SlotLost: true}
	prepares, err = run(t, successor, lost, false)
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || prepares != 0 {
		t.Fatalf("the successor of an unseeded resume-only run must not bootstrap on slot loss: err=%v prepares=%d", err, prepares)
	}
	// The same probe without the flag is an ordinary first bootstrap.
	if prepares, err = run(t, cdcManagerInput{}, lost, false); prepares == 0 {
		t.Fatalf("an unseeded manager without the flag must bootstrap on slot loss: err=%v", err)
	}

	// A start for a named run whose first probe finds the run seeded and its
	// slot lost: the manager fails before the slot-loss cleanup and before any
	// bootstrap command.
	seededLost := cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-a", SlotExists: true, SlotLost: true}
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true, ResumeRunID: "run-a"}, seededLost, false)
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() || prepares != 0 || drops != 0 {
		t.Fatalf("a resume whose slot is lost at the first probe must fail without cleanup or bootstrap: err=%v prepares=%d drops=%d", err, prepares, drops)
	}
	if !strings.Contains(err.Error(), "first probe") {
		t.Errorf("the failure does not say why: %v", err)
	}
	// A manifest that was replaced after the start read it: another run on a
	// healthy slot, or the same run after a repair (the next epoch). The
	// manager does not continue what the start did not report.
	for _, replaced := range []cdcProbeResult{
		{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-b", SlotExists: true},
		{ManifestExists: true, HasC: true, RunID: "run-a", Epoch: 1, SlotExists: true},
	} {
		prepares, err = run(t, cdcManagerInput{ResumeOnly: true, ResumeRunID: "run-a"}, replaced, false)
		if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() || prepares != 0 || drops != 0 {
			t.Fatalf("a resume must not continue the replaced manifest %+v: err=%v prepares=%d drops=%d", replaced, err, prepares, drops)
		}
	}
	// Until a probe answers, the run and epoch to find are carried into
	// continue-as-new.
	_, err = run(t, cdcManagerInput{ResumeOnly: true, ResumeRunID: "run-a", ResumeEpoch: 2}, seededLost, true)
	if in := carried(t, err); !in.ResumeOnly || in.ResumeRunID != "run-a" || in.ResumeEpoch != 2 || drops != 0 {
		t.Errorf("continue-as-new before the first probe: input %+v, drops %d; want the run and epoch to find carried", in, drops)
	}
	// A probe that matches ends the check. The manager goes on to finish the
	// seed (it gets no consumer here, so it retries until it continues as new)
	// and hands over without the run to find.
	seeding := cdcProbeResult{ManifestExists: true, HasC: true, RunID: "run-a", Epoch: 2, SlotExists: true}
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true, ResumeRunID: "run-a", ResumeEpoch: 2}, seeding, false)
	if in := carried(t, err); !in.ResumeOnly || in.ResumeRunID != "" || in.ResumeEpoch != 0 || prepares != 0 || drops != 0 {
		t.Errorf("continue-as-new after a matching first probe: input %+v, prepares %d, drops %d; want ResumeOnly without the run to find", in, prepares, drops)
	}
	// With the check over, slot loss on a seeded run takes the regular stop
	// path: the cleanup runs and the manager completes.
	prepares, err = run(t, cdcManagerInput{ResumeOnly: true, SeededOnce: true}, seededLost, false)
	if err != nil || prepares != 0 || drops != 1 {
		t.Fatalf("slot loss after the first-probe check must take the regular stop path: err=%v prepares=%d drops=%d", err, prepares, drops)
	}
}

// The first-probe check of a resume-only start passes exactly where the guard
// of cdc_resume allows a resume, and only for the run and epoch the start
// read.
func TestCDCResumeTargetIntact(t *testing.T) {
	cases := []struct {
		name  string
		probe cdcProbeResult
		want  bool
	}{
		{"seeded run, slot intact", cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-a", SlotExists: true}, true},
		{"seed unfinished, consistent point, slot intact", cdcProbeResult{ManifestExists: true, HasC: true, RunID: "run-a", SlotExists: true}, true},
		{"seeded run, WAL lost", cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-a", SlotExists: true, SlotLost: true}, false},
		{"seeded run, slot gone", cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-a"}, false},
		{"no manifest", cdcProbeResult{SlotExists: true}, false},
		{"neither a complete seed nor a consistent point", cdcProbeResult{ManifestExists: true, RunID: "run-a", SlotExists: true}, false},
		{"another run on a healthy slot", cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-b", SlotExists: true}, false},
		{"the same run after a repair", cdcProbeResult{ManifestExists: true, HasC: true, RunID: "run-a", Epoch: 1, SlotExists: true}, false},
	}
	for _, c := range cases {
		p := c.probe
		if got := cdcResumeTargetIntact("run-a", 0, &p); got != c.want {
			t.Errorf("%s: cdcResumeTargetIntact(run-a, 0, %+v) = %v, want %v", c.name, c.probe, got, c.want)
		}
	}
	// A repaired run is continued at the epoch the start read, and only there.
	repaired := cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-a", Epoch: 2, SlotExists: true}
	if !cdcResumeTargetIntact("run-a", 2, &repaired) || cdcResumeTargetIntact("run-a", 1, &repaired) {
		t.Errorf("a repaired run must match its own epoch only: %+v", repaired)
	}
}

// A cdc_resume start binds the manager to the run and epoch of the manifest
// its guard judged, and the probe reports the epoch the manager compares.
func TestResumeManagerInput(t *testing.T) {
	in := resumeManagerInput(&cdcManifest{RunID: "run-a", Epoch: 2, SeedComplete: true})
	if !in.ResumeOnly || in.ResumeRunID != "run-a" || in.ResumeEpoch != 2 || in.SeededOnce {
		t.Errorf("resume input = %+v, want resume-only for run-a at epoch 2", in)
	}
	raw, err := json.Marshal(in)
	if err != nil || !strings.Contains(string(raw), `"resume_run_id":"run-a"`) || !strings.Contains(string(raw), `"resume_epoch":2`) {
		t.Errorf("a resume input encodes as %s (%v)", raw, err)
	}
	// A probe result recorded without the epoch decodes it as zero.
	var recorded cdcProbeResult
	if err = json.Unmarshal([]byte(`{"manifest_exists":true,"run_id":"run-a","slot_exists":true}`), &recorded); err != nil || recorded.Epoch != 0 || recorded.RunID != "run-a" {
		t.Errorf("recorded probe result decoded as %+v (%v)", recorded, err)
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
	if strings.Contains(string(raw), "resume") {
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

	// The first-probe failure names the run the start read and the run the
	// probe found.
	err = cdcResumeTargetError("run-a", 1, &cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true, RunID: "run-b", SlotExists: true})
	if !errors.As(err, &app) || app.Type() != cdcResumeOnlyErrType || !app.NonRetryable() {
		t.Fatalf("want a non-retryable %s error, got %v", cdcResumeOnlyErrType, err)
	}
	for _, want := range []string{"for run run-a (epoch 1)", `run="run-b"`, "epoch=0", "seed complete=true", "slot lost=false"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
}
