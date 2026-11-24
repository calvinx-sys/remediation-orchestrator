---
description: Common questions about workflows, configuration, logs, and API responses.
title: FAQ
---

## About NRO

### Why do I sometimes see the name Maestro?

Maestro is NRO's historical name. You'll still see it in names such as the `maestro` service binary and the `maestroctl` CLI. See [Build and publish images](../deployment/images.md#before-you-begin) and the [CLI reference](https://github.com/dsx-ai-factory/remediation-orchestrator#cli).

### Is NRO specific to GPUs?

No. NRO can run on a CPU-only host and automate systems without GPUs. For example, a workflow can use the `command` module to check disk space on a Linux server over SSH. GPU diagnostics have their own hardware requirements. See [Deployment prerequisites](../guides/deployment-checklist.md#prerequisites) and the [command module reference](starlark/modules/command.mdx#execute).

### What's the difference between NRO and NVIDIA Health Validation?

NVIDIA Health Validation checks a GPU node's hardware and driver state against thresholds and returns a structured health verdict. NRO runs the larger remediation workflow. If Health Validation is installed on the node, a workflow can run it and use the verdict to decide whether to return the node to service or leave it drained for follow-up. See [NVIDIA Health Validation](https://github.com/dsx-ai-factory/health-validation).

## Workflows

### What does NRO automate?

The scripts you deploy can automate anything NRO has access to, for example, what happens when a node needs attention. A workflow can check a node, call an integration to take a repair action, and validate the node before returning it to service. Starlark defines the sequence and modules provide the operations the script can call. See [Architecture](../concepts/architecture.mdx).

### Why does NRO use Starlark?

Starlark gives workflow authors Python-like syntax and deterministic evaluation, which fits Temporal's replay model. Scripts define the workflow's decisions and call modules for external operations such as SSH. Temporal records activity results so it can reuse them during replay. See [Why Starlark](../concepts/starlark-temporal.md#why-starlark).

### What does NRO add on top of Temporal?

Temporal provides durable execution, including retries and recovery after worker restarts. NRO lets you upload and version Starlark scripts that use existing integrations with systems such as Slurm and Jira. It also gives operators a UI and API to start and inspect runs, with controls such as concurrency limits and circuit breakers. See [Architecture](../concepts/architecture.mdx).

### What starts a workflow?

Run a registered workflow from **Automation > Workflow Management** or call its HTTP endpoint. A script can also register a schedule or use a module that starts the workflow when an event occurs, such as a Slurm node drain. For external alerts, send a request to the script endpoint. See [Choose a trigger](../guides/script-development.md#choose-a-trigger) and [Receiving external events](../guides/receiving-external-events.md).

### Will uploading a fix change a running workflow?

A running workflow keeps the script and dependency versions it started with. A new run can use the updated version. Restarting a run on the latest version starts the script from the beginning, so check the current state of any systems it already changed before you restart. See [Repairing a broken workflow](../guides/script-development.md#repairing-a-broken-workflow).

## Configuration

### Where do I change a setting?

Use runtime flags or environment variables for process settings such as the listen port and Temporal connection. A flag takes precedence over its environment variable, which takes precedence over the default. Set up integrations in the tenant's TOML configuration under `[modules.<name>]`. See [Set the runtime environment](../guides/deployment-checklist.md#3-set-the-runtime-environment) and [Enabling modules](../guides/script-development.md#enabling-modules).

On Helm, check `config.mode` before editing tenant settings. In `managedFile` mode, NRO loads the mounted TOML into the default tenant at startup, so a restart can replace settings changed in the UI. In `database` mode, the database holds the configuration. See [Configuration and scripts](../deployment/helm/reference/application-chart.md#configuration-and-scripts).

### Why is a module missing from my script?

Check that the integration is configured for the tenant running the script, then check the name under which it was configured. Use that name in Starlark. Check the module's prerequisites for any credentials or services it needs. See [Enabling modules](../guides/script-development.md#enabling-modules) and the [Starlark reference](starlark/overview.mdx).

### How do I develop my own module?

For private functionality, write Starlark workflow scripts that call existing modules such as `http`, `kv`, and `signalstore`. We plan to make private module development easier over time. See [Calling modules](../guides/script-development.md#calling-modules).

### How do I pass credentials to a module?

Use `{env:NAME}` in TOML for a value injected through the deployment environment. In Starlark, pass a `{secret:NAME}` reference to a module input that supports it. Define that name in the tenant's `[secrets]` configuration. See [Managing secrets](../guides/secrets-management.md).

### Which permissions do I need to start a workflow?

With built-in role-based access control enabled, you need the `workflow:operate` scope for the target tenant. The `operator` role includes it. If you can view a workflow but can't start it, check the role assigned to your identity in that tenant. See the [scope reference](../guides/authorization.md#scope-reference).

## Deployment

### Why isn't there an image or Helm chart in a public registry?

The initial open source release includes the source code and the tools to build the container image and Helm charts yourself. Future releases may publish prebuilt images and charts to a public registry. See [Build and publish images](../deployment/images.md) and [Build Helm artifacts](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/helm/docs/operations/artifacts-build.md).

## Logs and results

### Where should I look when a run fails?

Open **Automation > Workflow Runs** and find the run by its workflow ID. In Temporal, use the workflow ID and run ID to identify the execution and inspect its activity history for errors and retries. See [Repairing a broken workflow](../guides/script-development.md#repairing-a-broken-workflow).

For service startup errors or output from Starlark `print()`, check the NRO process logs. The local quickstart writes them to `nro.log` in the directory it prints at startup. On Kubernetes, check the NRO pod logs. See [Getting started troubleshooting](../getting-started/index.mdx#troubleshooting) and [Helm troubleshooting](../deployment/helm/operations/troubleshooting.md#select-the-installation).

### How do I change the log level?

Add a rule to `[loglevels.path_levels]` in the default tenant's TOML to set a minimum log level for a source path. Restart NRO to apply the change. This example keeps warning and error messages from `modules/ssh`.

```toml
[loglevels.path_levels]
"modules/ssh" = "warn"
```

A matching `[loglevels.function_levels]` rule takes precedence over a path rule. See [Log-level rules](../guides/deployment-checklist.md#log-level-rules).

### What do the workflow-start HTTP codes mean?

These responses apply to `POST /api/v1/script/{script_name}/{function}`.

| Code | Meaning | What to check |
| --- | --- | --- |
| `202 Accepted` | NRO accepted the request. The workflow runs asynchronously. | Use the returned `workflow_id` to check status and fetch any return value. |
| `400 Bad Request` | NRO rejected the request, for example because the entrypoint was missing or the JSON was invalid. | Check the entrypoint name and request body. |
| `413 Request Entity Too Large` | The request body exceeded the size limit. | Reduce the request body. |
| `429 Too Many Requests` | The workflow hit its concurrency limit or its circuit breaker is open. | Read the response body and check the workflow's controls before retrying. |
| `503 Service Unavailable` | The entrypoint is disabled. | Check the workflow's enablement in NRO. |
| `500 Internal Server Error` | The server reported an error handling the start request. | Check the response body and NRO service logs. |

See the [request contract](../guides/receiving-external-events.md#the-request-contract) and [Getting results back](../guides/script-development.md#getting-results-back).

### Does a completed workflow mean the node is back in service?

**Completed** describes the execution. Check the workflow's return value and the node's state in the system that manages it. For example, the breakfix demo records `resolved` after validation and a Slurm resume. It records `needs_attention` when it leaves the node drained for manual follow-up. See [Watch the workflow](../getting-started/index.mdx#watch-the-workflow).

### What does a remote command's exit code tell me?

For `command.execute`, `exit_code` is the status of the remote command. Read `stdout` and `stderr` for details, then check how the workflow handles that result. See the [command module reference](starlark/modules/command.mdx#execute).
