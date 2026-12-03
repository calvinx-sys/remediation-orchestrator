# childworkflow Module

The `childworkflow` module lets a Starlark workflow launch other Remediation Orchestrator workflows as children. The parent gets a handle back immediately and can either block for the result or use `patterns.select()` to wait on multiple children concurrently.

## Starlark namespace

Scripts access this module as `childworkflow`.

## API

### `childworkflow.run_workflow(script_name, workflow_name, args, workflow_id="", detached=False, parent_close_policy=childworkflow.ParentClosePolicy.ABANDON)`

Launches a child workflow and returns immediately.

| Parameter | Type | Description |
|---|---|---|
| `script_name` | `string` | Registered Remediation Orchestrator script containing the child workflow (e.g. `"my_child.star"`). |
| `workflow_name` | `string` | Starlark function name to invoke in the child script. |
| `args` | `dict` | Arguments dict passed to the child workflow function. |
| `workflow_id` | `string` | *(optional)* Explicit Temporal workflow ID. If empty, Remediation Orchestrator generates one. |
| `detached` | `bool` | *(optional, default `False`)* If `True`, launch the child on a disconnected workflow context so parent-context cancellation, including REPL cell exit, does not propagate to the child. The parent-close policy still applies. |
| `parent_close_policy` | `int` | *(optional, default `childworkflow.ParentClosePolicy.ABANDON`)* Temporal policy applied to a running child after the parent closes, including completion, failure, cancellation, or termination. Applies even when `detached=True`. Unsupported values use `ABANDON`. |

**Returns:** `ChildWorkflowHandle`

### `childworkflow.ParentClosePolicy`

These constants use Temporal's enum names and numeric values.

| Constant | Effect when the parent closes |
|---|---|
| `TERMINATE` | Terminate the child. |
| `ABANDON` | Leave the child running. This is the default. |
| `REQUEST_CANCEL` | Request cancellation of the child, allowing it to handle the request. |

#### Interaction with `detached`

Parent-context cancellation and parent closure affect the child separately:

- With `detached=False`, canceling the child's launch context requests cancellation even while the parent is still running. If script workflow cancellation reaches the launch context before the child starts, `run_workflow` returns a handle whose `get()` reports an `exception`. If a successful start and workflow cancellation arrive in the same workflow task, the start wins and `run_workflow` returns the normal handle.
- After its handlers finish, a canceled script workflow also attempts to cancel still-open attached children whose launch context was canceled. Cleanup has one minute of workflow time to wait for starts and send requests; it does not wait for children to finish. This is not a deadline for parent closure: Temporal limits on pending activities or cancellation requests can delay workflow tasks. A restart-with-latest command received after cancellation is ignored.
- An `on_cancel` handler runs on a disconnected context. Children it launches do not inherit the parent's cancellation, even with `detached=False`. With `ABANDON`, they can outlive the parent.
- Once the parent closes, Temporal applies `parent_close_policy` to any child still running, even when `detached=True`.

The following table assumes the child is still running at each stage:

| `detached` | `parent_close_policy` | On parent-context cancellation | When the parent closes |
|---|---|---|---|
| `False` | `ABANDON` | Request child cancellation. | Leave the child running. |
| `False` | `TERMINATE` | Request child cancellation. | Terminate the child. |
| `False` | `REQUEST_CANCEL` | Request child cancellation. | Request child cancellation. |
| `True` | `ABANDON` | No propagated cancellation request. | Leave the child running. |
| `True` | `TERMINATE` | No propagated cancellation request. | Terminate the child. |
| `True` | `REQUEST_CANCEL` | No propagated cancellation request. | Request child cancellation. |

Use `detached=True` together with `parent_close_policy=childworkflow.ParentClosePolicy.ABANDON` when the child must survive both parent-context cancellation and parent closure. `ABANDON` alone does not prevent context cancellation from reaching the child, and `detached=True` alone does not override the parent-close policy.

For REPL launches, set `detached=True` to prevent the cell's context cancellation on exit from reaching the child.

To propagate parent-context cancellation and terminate any still-running child when the parent closes:

```python
handle = childworkflow.run_workflow(
    "child.star", "repair", {"node": node},
    detached=False,
    parent_close_policy=childworkflow.ParentClosePolicy.TERMINATE,
)
```

### `ChildWorkflowHandle`

Returned by `run_workflow()`. Has these attributes and methods:

| Member | Type | Description |
|---|---|---|
| `workflow_id` | `string` | Child's Temporal workflow ID. Available immediately after launch. |
| `run_id` | `string` | Child's Temporal run ID. |
| `get()` | method | Blocks until the child completes. Returns `WorkflowResult`. |

Handles can also be used as dict keys in `patterns.select()` for event-driven concurrency (see below).

### `WorkflowResult`

Returned by `handle.get()`.

| Field | Type | Description |
|---|---|---|
| `status` | `string` | `"passed"` if the child returned normally, `"failed"` if it called `fail()`, `"exception"` for infrastructure errors. |
| `data` | `string` | JSON-encoded return value from the child. Use `json.decode(result.data)` to parse. Empty on failure. |
| `err` | `string` | Error message when status is `"failed"` or `"exception"`. Empty on success. |
| `workflow_id` | `string` | Child's Temporal workflow ID. |
| `run_id` | `string` | Child's Temporal run ID. |

## Usage patterns

### Launch one child and wait

```python
handle = childworkflow.run_workflow("child.star", "my_child", {"node": node})
result = handle.get()

if result.status != "passed":
    fail("child failed: " + result.err)

data = json.decode(result.data)
```

### Concurrent children with `patterns.select()`

Launch multiple children and process results as they complete:

```python
handles = []
for node in nodes:
    h = childworkflow.run_workflow("child.star", "health_check", {"node": node})
    handles.append(h)

remaining = list(handles)
for _ in range(len(handles)):
    cases = {}
    for h in remaining:
        cases[h] = lambda p: p.value

    winner = patterns.select("process", cases)
    result = winner.get()

    # Process result, remove completed handle from remaining
    remaining = [h for h in remaining if h.workflow_id != result.workflow_id]
```

### Batch with concurrency control

Keep at most N children running at once by backfilling as slots free up:

```python
BATCH_SIZE = 2
remaining = []
next_idx = 0

# Fill initial window
for _ in range(min(BATCH_SIZE, len(nodes))):
    h = childworkflow.run_workflow("child.star", "check", {"node": nodes[next_idx]})
    remaining.append(h)
    next_idx += 1

# Process completions, backfill from queue
for _ in range(len(nodes)):
    cases = {}
    for h in remaining:
        cases[h] = lambda p: p.value

    winner = patterns.select("batch", cases)
    result = winner.get()
    remaining = [h for h in remaining if h.workflow_id != result.workflow_id]

    if next_idx < len(nodes):
        h = childworkflow.run_workflow("child.star", "check", {"node": nodes[next_idx]})
        remaining.append(h)
        next_idx += 1
```

## History events

Record child workflow lifecycle events for observability using the `history` module:

```python
history.record_v2(cluster_id, node, history.CHILD_WORKFLOW_SCHEDULED,
    tags={"operation": "firmware_update", "child_workflow_id": handle.workflow_id})
```

Available enum values on the `history` module:
- `history.CHILD_WORKFLOW_SCHEDULED` -- Parent scheduled the child for execution.
- `history.CHILD_WORKFLOW_STARTED` -- Child began executing.
- `history.CHILD_WORKFLOW_COMPLETED` -- Child finished (check result.status for outcome).

## Error handling

Launch failures do not crash the parent. Instead, `handle.get()` returns a `WorkflowResult` with `status = "exception"`. This lets the parent decide how to handle failures (retry, skip, escalate).

Child workflows that call `fail()` return `status = "failed"` with the error in `result.err`. Infrastructure errors (Temporal timeouts, network issues) return `status = "exception"`.

## Configuration

No `local_config.toml` entry is needed. The module is registered automatically when Remediation Orchestrator starts. It requires no external service connections -- it uses the existing Temporal infrastructure.

## Go implementation

The module is implemented in `modules/childworkflows/module.go`. It delegates to `core.Maestro.ExecuteChildWorkflow()` which handles script loading, validation, and Temporal child workflow execution. The `ChildWorkflowHandle` implements `patterns.EventSourceProvider` so it works with `patterns.select()`.

## Examples

See `examples/starlark/childworkflows_nodeps/` for self-contained examples that work with local development (no external dependencies). See `examples/starlark/childworkflows/` for examples that use additional modules like BCM readiness gates.
