// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"go.temporal.io/api/serviceerror"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"

	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

const launchScriptName = "launch_controls.star"

// Each workflow launched over HTTP derives its ID from key, so every attempt
// has a distinct ID and a rejected attempt can be looked up afterwards.
const launchScript = `
def launch_id(key, url, gate):
    """Return the workflow ID of one launch attempt.

    Args:
        key: string, launch attempt key
        url: string, effect recorder URL
        gate: bool, whether to wait for the test before the effect

    Returns:
        string: workflow ID
    """
    return "launch-controls/" + key

def record(key, url, gate):
    if gate:
        name = signalstore.register("launch-controls-gate")
        http.post(url + "/waiting/" + key, body = name)
        signalstore.wait(name)
    return http.post(url + "/effect/" + key, body = "{}").status_code

def paused(key, url, gate):
    """Record an effect; paused during maintenance.

    Args:
        key: string, launch attempt key
        url: string, effect recorder URL
        gate: bool, whether to wait for the test before the effect

    Returns:
        int: effect response status
    """
    return record(key, url, gate)

def manual(key, url, gate):
    """Record an effect; disabled by an operator.

    Args:
        key: string, launch attempt key
        url: string, effect recorder URL
        gate: bool, whether to wait for the test before the effect

    Returns:
        int: effect response status
    """
    return record(key, url, gate)

def unaffected(key, url, gate):
    """Record an effect; not affected by any control.

    Args:
        key: string, launch attempt key
        url: string, effect recorder URL
        gate: bool, whether to wait for the test before the effect

    Returns:
        int: effect response status
    """
    return record(key, url, gate)

def breaker(key, url, gate):
    """Record an effect; limited by a circuit breaker.

    Args:
        key: string, launch attempt key
        url: string, effect recorder URL
        gate: bool, whether to wait for the test before the effect

    Returns:
        int: effect response status
    """
    return record(key, url, gate)

register_workflow(paused, workflow_id = launch_id)
register_workflow(manual, workflow_id = launch_id)
register_workflow(unaffected, workflow_id = launch_id)
register_workflow(breaker, workflow_id = launch_id)
`

// effectRecorder is the only place a launched workflow can act, so its record
// shows exactly which launches did work.
type effectRecorder struct {
	*httptest.Server
	mu      sync.Mutex
	effects map[string]int
	waiting map[string]chan string
}

func newEffectRecorder(t *testing.T) *effectRecorder {
	r := &effectRecorder{effects: map[string]int{}, waiting: map[string]chan string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /effect/{key}", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.effects[req.PathValue("key")]++
		r.mu.Unlock()
	})
	mux.HandleFunc("POST /waiting/{key}", func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// A retried activity reports again; the first report already identifies the waiter.
		select {
		case r.waitChannel(req.PathValue("key")) <- string(body):
		default:
		}
	})
	r.Server = httptest.NewServer(mux)
	t.Cleanup(r.Close)
	return r
}

func (r *effectRecorder) waitChannel(key string) chan string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting[key] == nil {
		r.waiting[key] = make(chan string, 1)
	}
	return r.waiting[key]
}

func (r *effectRecorder) snapshot() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.effects)
}

func (r *effectRecorder) assertEffects(t *testing.T, want map[string]int) {
	t.Helper()
	if got := r.snapshot(); !maps.Equal(got, want) {
		t.Fatalf("effects = %v, want %v", got, want)
	}
}

func newLaunchControlsEnvironment(t *testing.T, opts ...TestOption) *TestEnvironment {
	t.Helper()
	opts = append([]TestOption{
		WithModuleConfig("http", ""),
		WithModuleConfig("metrics", ""),
		WithModuleConfig("signalstore", ""),
	}, opts...)
	// A loopback listener keeps admin and launch requests away from any proxy.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opts = append(opts, WithHTTPListener(listener))
	return NewTestEnvironment(t, opts...)
}

// launch starts a workflow through the script API and returns the response
// status and, when accepted, the workflow ID.
func launch(t *testing.T, env *TestEnvironment, recorder *effectRecorder, workflowName, key string, gate bool) (int, string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"key": key, "url": recorder.URL, "gate": gate})
	if err != nil {
		t.Fatal(err)
	}
	res := adminRequest(t, env, http.MethodPost, fmt.Sprintf("/api/v1/script/%s/%s", launchScriptName, workflowName), "application/json", bytes.NewReader(body))
	if res.code != http.StatusAccepted {
		return res.code, ""
	}
	var output map[string]string
	if err := json.Unmarshal(res.body, &output); err != nil {
		t.Fatal(err)
	}
	// Rejections are checked under the derived ID, so accepted launches must use it.
	if want := launchWorkflowID(t, env, key); output["workflow_id"] != want {
		t.Fatalf("%s/%s: workflow ID %q, want %q", workflowName, key, output["workflow_id"], want)
	}
	return res.code, output["workflow_id"]
}

// launchAndFinish requires an accepted launch that completes successfully.
func launchAndFinish(t *testing.T, env *TestEnvironment, recorder *effectRecorder, workflowName, key string) {
	t.Helper()
	code, workflowID := launch(t, env, recorder, workflowName, key, false)
	if code != http.StatusAccepted {
		t.Fatalf("%s/%s: launch status %d, want %d", workflowName, key, code, http.StatusAccepted)
	}
	waitForWorkflow(t, env, workflowID)
}

// launchRejected requires a rejection that left no workflow execution behind.
func launchRejected(t *testing.T, env *TestEnvironment, recorder *effectRecorder, workflowName, key string, wantCode int) {
	t.Helper()
	if code, _ := launch(t, env, recorder, workflowName, key, false); code != wantCode {
		t.Fatalf("%s/%s: launch status %d, want %d", workflowName, key, code, wantCode)
	}
	_, err := env.TemporalService.GetClient().DescribeWorkflowExecution(env.Context(), launchWorkflowID(t, env, key), "")
	var notFound *serviceerror.NotFound
	if !errors.As(err, &notFound) {
		t.Fatalf("%s/%s: rejected launch execution lookup = %v, want not found", workflowName, key, err)
	}
}

// launchWorkflowID is the ID the script's workflow_id function gives key.
func launchWorkflowID(t *testing.T, env *TestEnvironment, key string) string {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(env.Context(), tenant.DefaultTenantUUID.String())
	workflowID, err := env.TenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID("launch-controls/"+key))
	if err != nil {
		t.Fatal(err)
	}
	return workflowID
}

// waitForWorkflow requires a successful run. Script workflows return no value,
// so the effect recorder shows what each run did.
func waitForWorkflow(t *testing.T, env *TestEnvironment, workflowID string) {
	t.Helper()
	if err := env.TemporalService.GetClient().GetWorkflow(env.Context(), workflowID, "").Get(env.Context(), nil); err != nil {
		t.Fatalf("workflow %s: %v", workflowID, err)
	}
}

// startGated starts a run that stays in flight until release is called.
func startGated(t *testing.T, env *TestEnvironment, recorder *effectRecorder, workflowName, key string) (workflowID, signalName string) {
	t.Helper()
	code, workflowID := launch(t, env, recorder, workflowName, key, true)
	if code != http.StatusAccepted {
		t.Fatalf("%s/%s: launch status %d", workflowName, key, code)
	}
	select {
	case signalName = <-recorder.waitChannel(key):
	case <-env.Context().Done():
		t.Fatalf("%s/%s did not reach its gate: %v", workflowName, key, env.Context().Err())
	}
	return workflowID, signalName
}

func release(t *testing.T, env *TestEnvironment, workflowID, signalName string) {
	t.Helper()
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), workflowID, "", signalName, nil); err != nil {
		t.Fatal(err)
	}
	waitForWorkflow(t, env, workflowID)
}

type adminResponse struct {
	code int
	body []byte
}

func adminRequest(t *testing.T, env *TestEnvironment, method, path, contentType string, body io.Reader) adminResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(env.Context(), method, env.ServerURL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set(router.TenantHeader, tenant.DefaultTenantUUID.String())
	res, err := env.HTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return adminResponse{code: res.StatusCode, body: data}
}

func adminForm(t *testing.T, env *TestEnvironment, workflowName, action string, values url.Values) {
	t.Helper()
	path := fmt.Sprintf("/workflows/%s/%s/%s", launchScriptName, workflowName, action)
	if res := adminRequest(t, env, http.MethodPost, path, "application/x-www-form-urlencoded", strings.NewReader(values.Encode())); res.code != http.StatusOK {
		t.Fatalf("%s: status %d: %s", path, res.code, res.body)
	}
}

// setMaintenancePause pauses or resumes maintenance and returns the workflows it changed.
func setMaintenancePause(t *testing.T, env *TestEnvironment, pause bool) []string {
	t.Helper()
	body := fmt.Sprintf(`{"pause_workflows": %t}`, pause)
	res := adminRequest(t, env, http.MethodPost, "/api/v1/workflows/workflow_pause", "application/json", strings.NewReader(body))
	if res.code != http.StatusOK {
		t.Fatalf("workflow pause %t: status %d: %s", pause, res.code, res.body)
	}
	var resp struct {
		AffectedWorkflows []store.WorkflowKey `json:"affected_workflows"`
	}
	if err := json.Unmarshal(res.body, &resp); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, key := range resp.AffectedWorkflows {
		names = append(names, key.WorkflowName)
	}
	return names
}

func configureBreaker(t *testing.T, env *TestEnvironment, threshold int, autoReset bool) {
	t.Helper()
	adminForm(t, env, "breaker", "breaker/config", url.Values{
		"threshold":  {fmt.Sprint(threshold)},
		"interval":   {"1h"},
		"auto_reset": {fmt.Sprint(autoReset)},
		"reason":     {"limit repeated launch attempts"},
	})
}

func breakerState(t *testing.T, env *TestEnvironment) store.CircuitBreakerState {
	t.Helper()
	info, err := env.Store.GetCircuitBreakerInfo(env.Context(), launchScriptName, "breaker")
	if err != nil {
		t.Fatal(err)
	}
	return info.State
}

func TestLaunchControlsStopOnlyNewRuns(t *testing.T) {
	recorder := newEffectRecorder(t)
	env := newLaunchControlsEnvironment(t, WithScript(launchScriptName, launchScript))

	// Maintenance mode stays off: it blocks SSH in running workflows, which this
	// in-flight run does not use.
	inflightID, inflightSignal := startGated(t, env, recorder, "paused", "inflight")
	adminForm(t, env, "manual", "disable", url.Values{"reason": {"operator hold"}})
	for _, name := range []string{"paused", "manual"} {
		adminForm(t, env, name, "pause_on_maintenance", url.Values{"pause": {"true"}})
	}
	if got := setMaintenancePause(t, env, true); len(got) != 1 || got[0] != "paused" {
		t.Fatalf("pause changed %v, want only paused", got)
	}
	// Opting out during the pause only applies to the next pause; the active
	// pause keeps holding both workflows until resume.
	for _, name := range []string{"paused", "manual"} {
		adminForm(t, env, name, "pause_on_maintenance", url.Values{"pause": {"false"}})
	}

	launchRejected(t, env, recorder, "paused", "paused-during", http.StatusServiceUnavailable)
	launchRejected(t, env, recorder, "manual", "manual-during", http.StatusServiceUnavailable)
	// The pause fences the manually disabled workflow against individual enable.
	enable := adminRequest(t, env, http.MethodPost, "/workflows/"+launchScriptName+"/manual/enable", "application/x-www-form-urlencoded", strings.NewReader(url.Values{"reason": {"try during pause"}}.Encode()))
	if enable.code != http.StatusConflict {
		t.Fatalf("enable during pause: status %d, want %d: %s", enable.code, http.StatusConflict, enable.body)
	}
	launchRejected(t, env, recorder, "manual", "manual-after-enable", http.StatusServiceUnavailable)
	launchAndFinish(t, env, recorder, "unaffected", "unaffected-during")
	release(t, env, inflightID, inflightSignal)

	// A new script version keeps both the pause and the manual disable.
	if err := env.AddScript(launchScriptName, launchScript+"\n# replacement\n"); err != nil {
		t.Fatal(err)
	}
	launchRejected(t, env, recorder, "paused", "paused-replaced", http.StatusServiceUnavailable)

	if got := setMaintenancePause(t, env, false); len(got) != 1 || got[0] != "paused" {
		t.Fatalf("resume changed %v, want only paused", got)
	}
	launchAndFinish(t, env, recorder, "paused", "paused-after")
	launchRejected(t, env, recorder, "manual", "manual-after", http.StatusServiceUnavailable)

	// The next pause skips the workflows that opted out.
	if got := setMaintenancePause(t, env, true); len(got) != 0 {
		t.Fatalf("next pause changed %v, want none", got)
	}
	launchAndFinish(t, env, recorder, "paused", "opted-out-next-pause")

	recorder.assertEffects(t, map[string]int{"inflight": 1, "unaffected-during": 1, "paused-after": 1, "opted-out-next-pause": 1})
}

func TestLaunchControlsCircuitBreaker(t *testing.T) {
	recorder := newEffectRecorder(t)
	env := newLaunchControlsEnvironment(t, WithScript(launchScriptName, launchScript))
	configureBreaker(t, env, 2, false)

	// The first accepted run is still in flight when the breaker trips, and
	// the trip must not stop it.
	firstID, firstSignal := startGated(t, env, recorder, "breaker", "first")
	launchAndFinish(t, env, recorder, "breaker", "second")
	launchRejected(t, env, recorder, "breaker", "third", http.StatusTooManyRequests)
	launchRejected(t, env, recorder, "breaker", "fourth", http.StatusTooManyRequests)
	release(t, env, firstID, firstSignal)
	launchAndFinish(t, env, recorder, "unaffected", "unaffected")

	adminForm(t, env, "breaker", "breaker/reset", url.Values{})
	launchAndFinish(t, env, recorder, "breaker", "after-reset-1")
	launchAndFinish(t, env, recorder, "breaker", "after-reset-2")
	launchRejected(t, env, recorder, "breaker", "after-reset-3", http.StatusTooManyRequests)

	// Auto-reset is lazy: it happens on the first attempt after the interval.
	// Moving the trip time back stands in for the interval elapsing.
	configureBreaker(t, env, 2, true)
	launchRejected(t, env, recorder, "breaker", "before-cooldown", http.StatusTooManyRequests)
	if state := breakerState(t, env); state != store.CircuitBreakerStateTripped {
		t.Fatalf("breaker state inside the interval = %s, want %s", state, store.CircuitBreakerStateTripped)
	}
	if _, err := env.Pool.Exec(env.Context(), `
		UPDATE circuit_breakers SET tripped_at = tripped_at - interval '2 hours'
		WHERE script_name = $1 AND workflow_name = 'breaker' AND tenant_uuid = $2`,
		launchScriptName, tenant.DefaultTenantUUID); err != nil {
		t.Fatal(err)
	}
	if state := breakerState(t, env); state != store.CircuitBreakerStateTripped {
		t.Fatalf("breaker state before the next attempt = %s, want %s", state, store.CircuitBreakerStateTripped)
	}
	launchAndFinish(t, env, recorder, "breaker", "after-auto-reset")
	if state := breakerState(t, env); state != store.CircuitBreakerStateClosed {
		t.Fatalf("breaker state after auto-reset = %s, want %s", state, store.CircuitBreakerStateClosed)
	}

	recorder.assertEffects(t, map[string]int{
		"first": 1, "second": 1, "unaffected": 1,
		"after-reset-1": 1, "after-reset-2": 1, "after-auto-reset": 1,
	})
}

func TestLaunchControlsSurviveWorkerReplacement(t *testing.T) {
	recorder := newEffectRecorder(t)
	pg := dbtest.NewTestPostgres(t)

	first := newLaunchControlsEnvironment(t,
		WithRetainedState(pg.ConnectionURL, ""),
		WithScript(launchScriptName, launchScript),
	)
	inflightID, inflightSignal := startGated(t, first, recorder, "unaffected", "inflight")
	adminForm(t, first, "manual", "disable", url.Values{"reason": {"operator hold"}})
	for _, name := range []string{"paused", "manual"} {
		adminForm(t, first, name, "pause_on_maintenance", url.Values{"pause": {"true"}})
	}
	if got := setMaintenancePause(t, first, true); len(got) != 1 || got[0] != "paused" {
		t.Fatalf("pause changed %v, want only paused", got)
	}
	configureBreaker(t, first, 1, false)
	launchAndFinish(t, first, recorder, "breaker", "before-restart")
	launchRejected(t, first, recorder, "breaker", "tripped-before-restart", http.StatusTooManyRequests)
	namespace := first.TemporalService.GetNamespace()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := newLaunchControlsEnvironment(t, WithRetainedState(pg.ConnectionURL, namespace))
	release(t, second, inflightID, inflightSignal)
	launchRejected(t, second, recorder, "paused", "paused-after-restart", http.StatusServiceUnavailable)
	launchRejected(t, second, recorder, "manual", "manual-after-restart", http.StatusServiceUnavailable)
	launchRejected(t, second, recorder, "breaker", "tripped-after-restart", http.StatusTooManyRequests)
	launchAndFinish(t, second, recorder, "unaffected", "unaffected-after-restart")

	if got := setMaintenancePause(t, second, false); len(got) != 1 || got[0] != "paused" {
		t.Fatalf("resume changed %v, want only paused", got)
	}
	launchAndFinish(t, second, recorder, "paused", "paused-resumed")
	launchRejected(t, second, recorder, "manual", "manual-resumed", http.StatusServiceUnavailable)
	adminForm(t, second, "breaker", "breaker/reset", url.Values{})
	launchAndFinish(t, second, recorder, "breaker", "breaker-reset")

	recorder.assertEffects(t, map[string]int{
		"inflight": 1, "before-restart": 1, "unaffected-after-restart": 1,
		"paused-resumed": 1, "breaker-reset": 1,
	})
}
