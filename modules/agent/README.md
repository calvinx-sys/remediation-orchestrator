# Agent Module

The agent module provides AI-powered workflow automation with tool execution capabilities.

**Note:** The agent module requires an LLM module to be configured. See the [LLM module documentation](../llm/README.md) for setup instructions.

## How It Works

The agent uses an LLM to:
1. Analyze a problem described in the prompt
2. Execute tools to gather information and take actions
3. Make a decision from predefined choices
4. Return the choice with a description

## Basic Usage

```starlark
result = agent.execute(prompt, choices, tools, tool_params)
```

### Parameters
- `prompt`: Description of what to investigate/fix
- `choices`: Dict of possible outcomes (key: choice ID, value: description)
- `tools`: List of tools (functions or inline expressions)
- `tool_params`: Parameters accessible to tools via `param()`
- `label` (optional): name of this agent in the run index
- `reflect_gaps`, `reflect_handoff` (optional): best-effort reflection passes after the choice

## Defining Tools

### Function Style (Recommended)
Define functions in your script with **no parameters**. Access data via `param()`:

```starlark
def check_disk():
    """Check disk usage on target system."""
    # Access params via param("module_name", "param_key")
    hostname = param("system", "hostname")
    result = ssh.execute(hostname, "df -h")
    return {"disk_usage": result}

def check_memory():
    """Check memory status."""
    hostname = param("system", "hostname")
    result = ssh.execute(hostname, "free -m")
    return {"memory": result}

# Pass functions directly in tools list
tools = [check_disk, check_memory]
```

### Expression Style (For Simple Commands)
Use inline expressions for one-liners:

```starlark
tools = [
    # Function style
    check_disk,
    
    # Expression style - dict with "tool" and "source" keys
    {"tool": "uptime", "source": 'ssh.execute(param("ssh", "host"), "uptime")', "approval_required": False},
    {"tool": "hostname", "source": 'ssh.execute(param("ssh", "host"), "hostname")', "approval_required": False},
]
```

## The `param()` Builtin

The `param()` function is how tools access data without having parameters. It retrieves values from the `tool_params` map you pass to `agent.execute()`.

### Syntax
```starlark
value = param("module_name", "key_name")
```

### Parameter Map Structure
The `tool_params` is a nested dictionary passed as the 4th argument to `agent.execute()`:

```starlark
tool_params = {
    "module_name": {           # First level: module/namespace
        "key1": "value1",       # Second level: actual parameters
        "key2": "value2",
    },
    "another_module": {
        "setting": "value",
    }
}
```

### Example: Passing Different Parameters

```starlark
def check_service():
    """Check if a service is running."""
    # Access nested parameters
    host = param("ssh", "hostname")
    service = param("service", "name")
    timeout = param("service", "timeout")
    
    result = ssh.execute(host, "systemctl status %s" % service, timeout=timeout)
    return {"service": service, "status": result}

def main_workflow(target_host):
    tools = [check_service]
    
    # Define the parameter map - tools will access this via param()
    tool_params = {
        "ssh": {
            "hostname": target_host,
            "port": 22,
        },
        "service": {
            "name": "nginx",
            "timeout": 30,
        },
        "debug": {
            "verbose": True,
        }
    }
    
    result = agent.execute(
        "Check if nginx is running",
        {"running": "Service is active", "stopped": "Service is not running"},
        tools,
        tool_params  # This map is what param() reads from
    )
    return result
```

## Complete Example

```starlark
# Define tools - NO PARAMETERS!
def validate_host():
    """Check if host is reachable."""
    host = param\("runbooks", "hostname")
    return runbooks.validate_host_present(host)

def run_healthcheck():
    """Execute health diagnostics."""
    host = param\("runbooks", "hostname")
    cluster = param\("runbooks", "cluster_config")  # Can access any key in the module
    result = runbooks.health_check(cluster, host)
    return {"status": result.status, "message": result.message}

# Main workflow
def diagnose_issue(hostname, cluster_config):
    # Tools list - mix functions and expressions
    tools = [
        validate_host,
        run_healthcheck,
        {"tool": "check_uptime", "source": 'command.execute(param\("runbooks", "hostname"), "uptime")', "approval_required": False},
    ]
    
    # Choices for the agent
    choices = {
        "healthy": "System is operating normally",
        "needs_repair": "System requires intervention",
        "escalate": "Cannot determine issue, escalate to human",
    }
    
    # Parameters accessible via param() - structured as module -> keys
    tool_params = {
        "config": {
            "hostname": hostname,
            "cluster_config": cluster_config,
        },
        "thresholds": {
            "max_cpu": 80,
            "max_memory": 90,
        }
    }
    
    # Execute agent - passes tool_params as 4th argument
    result = agent.execute(
        "Diagnose the system issue and determine next steps",
        choices,
        tools,
        tool_params  # <-- This is what param() accesses
    )
    
    print("Decision: %s - %s" % (result.choice, result.description))
    return result
```

## Key Rules

1. **No Parameters in Tool Functions**: Tools must be parameter-free. Use `param()` to access data
2. **Same Script**: All tools must be defined in the same script that calls `agent.execute()`
3. **Return Values**: Tools should return dicts or simple values the agent can interpret
4. **Docstrings**: Add clear docstrings - the agent uses these to understand tool purpose

## Tool Parameters Pattern

```starlark
# BAD - Don't do this
def bad_tool(hostname):  # No parameters allowed!
    return ssh.execute(hostname, "ls")

# GOOD - Use param() instead
def good_tool():  #No parameters
    hostname = param("ssh", "hostname")  # Access via param()
    return ssh.execute(hostname, "ls")
```

### Approval Required
Set `approval_required: true` on a tool that changes something:

```starlark
tools = [
    {"tool": "reboot", "source": 'power.reboot(param("sys", "host"))', "approval_required": True},
]
```

Such a call waits for a person when `require_approval` in `[modules.agent]` is on. The module's switch decides
whether calls wait at all; the mark says which tools do, and a tool without it never waits. With the switch off
a marked call does not wait. The person answers on the run page's Approve/Deny panel, or with
`POST /system/agents/{workflowID}/approve` and `run_id`, `decision` and `call_id`.

The decision is bound to the call that waits:

- **The call is `name()` and nothing else.** Tools take no arguments, so the validator refuses an argument or
  anything nested in a tool call: Starlark would evaluate it beside the tool and under the tool's name, outside
  the wait and the policy check.
- **The decision names the call.** Every proposal that waits has a call ID. The route reads the pending proposal
  from the workflow and answers 409 when the run is not waiting or the decision names another call (the page
  showed an earlier request). The workflow takes only the decision that names the pending call, so a second
  click, a second approver or an answer that arrives after its request expired cannot answer the next call.
- **The record.** The workflow keeps who decided (the signed-in caller the route saw), when, and the hash of the
  code decided on, on the tool-call row (`approval_result`, `approved_by`, `approved_at`, `approval_code_hash`).

The wait expires after `approval_timeout`. When `policy_data_file` is set, the approved call is evaluated by the
embedded policy engine (`agentpolicy/`: OPA as a library, the data document from that file; `policy_rules_dir`
names a directory of `.rego` files that replaces the compiled-in rules, for a deployment that must run other
rules without a release) before it runs and executes only on an explicit allow (`policy_decision`,
`policy_reasons`, `policy_decision_id`). A marked call that did not wait, because `require_approval` is off, is
put to the policy as well, with no approval in its input: rules that ask for one, as the compiled-in rules do,
refuse it. A call whose parameter groups pass one key with different values is refused before the rules are
asked, with the keys in the reasons: the rules read one flat view of the parameters, and a key left out of it
could let a rule that refuses on its value pass. With neither the switch nor `policy_data_file`, a marked tool
runs like any other. When
`approval_notify` names a Slack channel or user id, the engine posts the request, its outcome and the verdict
there. The setting needs the slack module: the agent module does not start when it is set and `[modules.slack]`
is not configured.

Steps that take time lie between a decision and the call: the row update and the notices after a person's
decision, the policy consult, the write of a remembered approval and the claim of one. The workflow therefore
looks at its clock again right before the call runs, with or without a policy. An approval for the one call
that ended in the meantime does not run the call, and neither does a remembered approval that ended after it
was claimed: the tool-call row reads `approval_result = expired`, beside the policy's `allow` when a policy
was consulted, and the model is told. A call that the policy allowed only after `workflow_timeout` passed does
not start, and the run ends with `TIMEOUT`.

**Policy first, and the choices of an approval.** With `policy_first = true` and `policy_data_file` set, a
marked call is put to the policy before anyone is asked, with the live remembered approvals for the tool in its
input (`grants`), and the policy's `answer` decides what happens next:

| Answer | What the engine does | The tool-call row |
|---|---|---|
| `refuse` | does not run the call, nobody is asked, and the reasons go back to the model | `approval_result = not_required`, `policy_decision = deny`, the reasons, and the refusal as the call's error |
| `allow`, naming a remembered approval | counts one use of that approval and runs the call; nobody is asked | `approval_result = approved` with the person and the time of the remembered approval, `approval_grant_id`, `policy_decision = allow` and a reason that names the approval |
| any other (`ask`, none) | waits for a person as described above, offering the choices the policy named (`offer`); the approved call is then put to the policy again, with the approval in its input | as described above, plus `approval_choice` |

A call runs only on a remembered approval that is among the `grants` the policy was given and whose end can be
read, because that end is what the workflow compares with its clock before the call. An `allow` that names any
other approval is refused like a consult that failed: no use is counted, nobody is asked, and the row reads
`policy_decision = error` with the reason. A read of the remembered approvals that fails, or a count of a use
that fails, is refused the same way; the policy is not asked without the rows. A count that answers that the
approval was revoked or ended since it was read is not a failure: the call does not run on it, and a person is
asked.

A person who is asked approves the one call, as before, or picks a wider choice when the policy offered one:

| Choice | The approval then also covers |
|---|---|
| `once` | nothing more: the next call asks again |
| `run` | later calls of the same tool in the same workflow run, in every agent that run starts |
| `workflow` | later calls of the same tool by the same workflow on the same cluster or environment |
| `cluster` | later calls of the same tool by any workflow on that cluster or environment |

A wider choice is kept as a row of `agent_approval_grants`, written after the policy allowed the approved call,
with the life the policy named (`max_ttl_hours`, 24 hours when it names none). The row is only what a person
chose. Whether it covers a later call is the policy's decision at every use, on the input of that call: the
compiled-in rules ask for the same tool, the same environment and the same code, a giver who is still an
approver, a life that has not ended, and a reach the policy data still admits. The approve route refuses a
choice the pending question did not offer. `GET /system/agent-approvals` lists the remembered approvals with
their uses, and `POST /system/agent-approvals/{id}/revoke` ends one; the next call it covered asks a person again.
The page shows up to 200 rows: the approvals still in force first, then the ended and the revoked ones, each
newest first. A tenant with more than 200 in force sees the newest 200 of them and no ended row; the table
`agent_approval_grants` holds them all.

`policy_query` names the decision the engine evaluates; empty means the compiled-in default,
`data.maestro.cdc.decision`. Rules that give no `answer` send every marked call to the wait, as before. Both
settings are read once at the start of a run, with the other approval settings, so a run keeps the order it
started with, and with `policy_first` off nothing changes: no question is asked earlier, no row is read or written.

### Decision record
Every run has one row in the `decision_records` view (who decided: label, model, `started_by`, approver; what it
saw: the run's context and the ids of its messages and tool calls; what it concluded: status, final choice, verdict text,
the handoff reflection as the recommendation; what it caused: the mutating calls with approval time, code hash, policy
decision id and bundle revision, whether each reached the tool (`executed`), finished without an error (`succeeded`) and the recorded error or refusal reason). The run page links to it;
`GET /system/agents/{workflowID}/decision_record?run_id=...` returns it as JSON for the caller's tenant.

### Tool Results
The agent receives tool results and uses them for decision-making. Structure your returns for clarity:

```starlark
def agent_nvidia_smi():
    """Query NVIDIA GPU status and visibility using nvidia-smi management interface.
    
    Lists all detected GPUs, verifies driver functionality, and checks basic GPU health.
    Exit code 0 with GPU list indicates healthy GPU subsystem.
    """
    result = command.execute(param("command", "node_id"), "nvidia-smi -L", maestro = {"use_result": True})
    if result.is_err():
        return {"exit_code": -1, "stdout": "", "stderr": "Command failed: %s" % result.unwrap_or(None)}
    res = result.unwrap()
    return {"exit_code": res.exit_code, "stdout": res.stdout, "stderr": res.stderr}
```

## Configuration

```toml
[modules.agent]
default_capability = "high_reasoning"
default_model = ""
max_iterations = 20
workflow_timeout = "4h"
require_approval = false

# Approval and policy for tools flagged approval_required (see "Approval Required"); all optional.
approval_timeout = "30m"                                  # how long a call waits for a person; 0 = until the workflow times out
policy_data_file = "/etc/config/agent-policy/data.json"   # the policy engine's data document; empty = no policy gate
policy_timeout = "5s"                                     # one policy evaluation; the default, 20s at most
policy_rules_dir = ""                                     # a directory of .rego files that replaces the compiled-in rules
policy_query = ""                                         # the decision to evaluate; empty = data.maestro.cdc.decision
policy_first = false                                      # ask the policy before any person and offer the choices of an approval; see "Policy first"
approval_notify = ""                                      # a Slack channel or user id for the request, the decision and the verdict; needs [modules.slack]
```

With `policy_data_file` set and the compiled-in rules in use (`policy_rules_dir` empty), `approval_timeout` is
required, and the module does not start without it: those rules refuse an approval that carries no expiry, so
every approved call would be denied. A deployment with its own `policy_rules_dir` decides that in its rules.
`policy_timeout` is at most 20s, the time one attempt of the policy evaluation may run; a larger value is
rejected at start. A deployment whose programs mark tools `approval_required` sets `require_approval = true`:
with it off those calls do not wait, and the compiled-in rules then refuse them for want of an approval.

## How it works

`agent.execute` starts a child workflow that loops: generate next tool call (LLM) → validate → execute → feed output back to the LLM until it calls `choose(choice, description)` or hits limits.

The agent continues until it calls `choose(choice, description)` internally, which triggers the return of results.

## Per-run LLM overrides

You can override the configured defaults per agent run:

```starlark
agent.execute(
    prompt="...",
    choices={"OK": "done"},
    tools=[...],
    tool_params={...},
    llm_capability="fast_cheap",
)

agent.execute(
    prompt="...",
    choices={"OK": "done"},
    tools=[...],
    tool_params={...},
    llm_capability="high_reasoning",
)
```

## Agents Page

The agent module provides a page at `/system/agents` (**System > Agents**) that lets you inspect your agent runs.

The timeline dot colors are currently determined based on the tool name by rules that may need adjustment as new tools are added.
See `toolColorRules` in [`agent_ui.go`](agent_ui.go).
