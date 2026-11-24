# Policy: the decision point for the agent module's mutating tools

Open Policy Agent (OPA) policies that the agent module consults after a person has approved a mutating
tool call and immediately before the call runs. The engine is OPA as a Go library, compiled into Maestro
together with the Rego sources in this directory (`engine.go`). Maestro builds the input from facts it
holds (the run's parameters, the recorded approval with approver, time, hash and expiry, the code hash,
its clock), evaluates `data.maestro.cdc.decision` in-process, and runs the call only on
`allow`. A non-empty `deny_reasons` list is a refusal with its reasons; an engine or data error, an
undefined decision and a timeout are refusals too (the module fails closed). Every decision gets an id
and a revision, `policy:<hash of the sources> data:<hash of the data document>`, both written to the
run's decision record, so every executed call can be traced to the rules and the data that allowed it.

## Layout

The directory is `agentpolicy`: the name follows the deployment side, where the chart keys are
`agentPolicy.data` and `agentPolicy.rules`, the ConfigMaps `maestro-agent-policy-*` and the mount
`/etc/config/agent-policy/`, and it stays clear of the unrelated policy documents elsewhere in the repository. The Go
import path is `github.com/dsx-ai-factory/remediation-orchestrator/agentpolicy`; the Rego package is `maestro.cdc`,
and the source revision hash is computed over the rule sources by base file name.

| Path | What | Loaded as |
|---|---|---|
| `cdc/cdc.rego` | package `maestro.cdc`: the rules for the programs of the cdc-ops script bundle (`examples/starlark/cdc-ops/`). Configuration gates (tenant → tools → environments, approver groups, business hours on production, repair armed, the DDL allowlist) decided from `data.cdc`; the state gates (a stopped-run record before a repair, a lost or unattended slot before a drop) are enforced by the lakehouse module inside the functions the tools call, because the input carries no live pipeline state | compiled into the binary (`go:embed`); the decision is `data.maestro.cdc.decision` |
| `cdc/cdc_test.rego` | the rules' tests, with their own fixture; the four `example_data` tests leave the fixture out and run the shipped `data.json` | — |
| `data.json` | an example data document in the form the engine loads: the whole object is OPA's `data`, so the policy's part sits under `cdc` (one test rig and one example environment, the two tenants, the DDL allowlist) | `policy_data_file` on a local stack; the Go test |
| `engine.go` | the engine: embeds the sources, compiles them once, reads the data file (again whenever it changes), evaluates one query under the caller's deadline | — |

The input contract is the Go side: `modules/agent/policy.go` builds the request and reads the answer.
A new input field, a renamed tool or a new program changes this tree and the Go code in the same change,
and the tests here are part of the pipeline. A second policy package would be one more file here, one
more line in the `go:embed` directive and its own key in the data document.

## What the rules decide

| Rule | A call is refused when |
|---|---|
| 1 | there is no approval; the approval's code hash is not the call's; it has no expiry or has expired; the approver is not in the list (the environment's `approvers` when the entry has one, the tenant's otherwise) |
| 7 | the tenant is not enrolled, the tool is not in the tenant's `tools`, the environment is unknown or not in the tenant's `envs` |
| 2 | `start_bootstrap` on a production environment: the approver is not in the environment's own group, or the time is outside the environment's `business_hours` |
| 3, 3b | `start_repair` where `repair_armed` is not true; or the run's facts hold no repairable record (`stopped_run_present`, `repair_pending`) |
| 4, 4b, 4c, 4d | a slot drop on a production environment (`drop_slot_remnant`, `stop_pipeline`): the approver is not in the environment's own group. No business-hours limit, because a dead slot retains WAL on the source until it is dropped. And `drop_slot_remnant` whose facts show neither `wal_status = lost` nor `manager_running = false`. And either tool when the facts say the run can continue (`run_can_continue = true`: no manager, a manifest that is not a pending repair, its slot present with its WAL not lost): such a run is resumed, never torn down. And `stop_pipeline` whose facts show neither `manager_running = false` nor `stream_blocked = source_truncate`: a pipeline whose manager runs is torn down only when a TRUNCATE on a published table blocks its stream, the one fault a re-seed alone gets past |
| 5 | `ensure_raw_table` on another schema than the environment's `schema`, with an operation outside `ddl_allowlist`, or on an environment entry that has no `schema` |
| 6 | `restart_pods` without `secret_refresh_confirmed = true` in the facts, or while a repair begin step runs |
| 9 | `resume_pipeline` whose facts do not say `run_can_continue = true`. No production gate beyond rule 1 and no business hours: a resume truncates nothing and drops nothing |
| 8 | (an exemption, not a refusal) an environment with `allow_all = true`, the test rig, skips rules 2, 3, 4 and the refresh half of 6; rule 1, the state halves (3b, 4b, 4c, 4d, 9) and rule 5 still hold |

A key a rule needs and does not find never reads as permission: an environment entry without `production` is
treated as production, one without `repair_armed` as not armed, one without `schema` refuses DDL, and a
`restart_pods` call without the refresh fact is refused. The rules decide from configuration and from the
facts the run read before it started; live state (is the slot really unattended, does a stopped-run record
exist) is the lakehouse module's own check inside the function the tool calls, and that check fails closed too.

## Where the rules and the data live, how to read and change them

| | Lives in | Changed through | Read back from |
|---|---|---|---|
| The rules (`cdc/cdc.rego`) | the Maestro binary: this directory at the commit the release was built from | a merge request here. `opa fmt`, `opa check --strict` and `opa test` (the `policy-test` job) and the Go tests run in the pipeline; then a release and a deployment, like any Maestro change. There is no way to change the rules of a running Maestro, by design | this tree at the deployed commit; the `policy:` half of the revision on every decision record names the exact sources |
| The rules, overridden for one deployment | a directory of `.rego` files at `policy_rules_dir` in `[modules.agent]` (on Kubernetes the ConfigMap `maestro-agent-policy-rules` rendered from the deployment's `agentPolicy.rules` and mounted at `/etc/config/agent-policy/rules`). The directory replaces the embedded rules as a whole, so it carries a full copy of `cdc.rego` plus the change as a second file in package `maestro.cdc`; `*_test.rego` and dot-files are skipped; it is re-read whenever a file changes, appears or disappears. Empty, or unset, means the embedded rules. Meant for a rule a deployment cannot wait a release for; the facts that differ between deployments belong in the data document, not here | the deployment's values and the pipeline check that compiles them (`opa check --strict`, a fail-closed canary). A directory without rules or rules that do not compile refuse every reviewed call until fixed | the files in the container; the `policy:` half of the revision, which is the hash of the files that decided (the same files give the same hash whether embedded or mounted), and the `rules=` field of the decision log line |
| The data document | a JSON file at `policy_data_file` in `[modules.agent]`, provided by the deployment (on Kubernetes a ConfigMap rendered from the deployment's values and mounted into the Maestro container; on a local stack any path, for example this directory's `data.json`) | the deployment's values, through its own merge request and sync. The engine re-reads the file whenever its size or modification time changes, so a replaced file is in effect at the next decision without a restart; a deployment that restarts on a ConfigMap change gets the same result one way or the other | the file itself (`cat` it in the container; a ConfigMap's `data.json` key), the deployment's values, the `data:` half of the revision |

What the file holds: `{"cdc": {"tenants": {...}, "envs": {...}, "ddl_allowlist": [...]}}`, every field named
in `cdc/cdc.rego`; `data.json` here is a complete example. An unreadable or malformed file does not stop
Maestro: the module logs an error at start and the gate refuses every reviewed call until the file is
fixed, which is the fail-closed answer. An empty object is a valid document that refuses everything with
"policy data missing": an absent `cdc` document never reads as "nothing forbids" (rules at the top of
`cdc.rego`, pinned by three tests).

What-if before a change, with the OPA binary or image (the same engine version as `go.mod` pins):

```bash
opa eval -d remediation-orchestrator/agentpolicy/cdc/cdc.rego -d <the data document> -i input.json 'data.maestro.cdc.decision'
```

The decision log is Maestro's own log: one `policy decision` line per evaluation (tenant, tool, env,
approver, code hash, decision, deny reasons, decision id, revision) at info level and the complete
input at debug level; the decision id and the revision are on the tool-call row as well.

## Asked first, and remembered approvals

The agent module can ask the policy before any person (`policy_first`). The refusals are therefore two sets in
the rules. `hard_deny` is what no person can lift: rule 7, the facts, the DDL allowlist, business hours, the
armed repair. `approval_deny` is what an approval settles: rule 1 and the approver-group halves of rules 2 and
4. `deny_reason` is both, as it always was, and with an approval in the input the decision is what it was.

Asked with no approval in the input, the decision carries an `answer`:

| Answer | When | What else the decision carries |
|---|---|---|
| `refuse` | a hard rule refuses the call, so nobody is asked about it | `deny_reasons`: the hard refusals alone |
| `allow` | a remembered approval covers the call | `grant`: the row's id, its reach, who gave it and when it ends |
| `ask` | otherwise | `offer`: the choices a person may be given, narrowest first; `cluster`: the environment; `max_ttl_hours` |

A remembered approval is a row the agent module keeps when a person approved for more than the one call, and
passes in the input as `grants` (the live rows for the tool). It covers a call only while everything an approval
is checked for holds for it: the same tool, the same environment and the same code hash, a giver who is still
in the approver list (the environment's own group where rules 2 and 4 ask for it), a life that has not ended,
and a reach that fits: `cluster` for every workflow on the environment, `workflow` for the workflow it was
given in, `run` for the workflow run it was given in. The narrowest covering row is the one named.

One key of the data turns remembered approvals on for an environment, and it fails closed. On an environment
that has it, a question offers every choice for every tool; two more keys narrow that for one tool:

| Key | Meaning | Missing |
|---|---|---|
| `envs.<env>.remember_approvals` | remembered approvals are on for the environment | off: every question offers the one call, and rows are ignored |
| `tools.<tool>.remember` | the widest choice a question about the tool may offer: `once`, `run`, `workflow` or `cluster` | `cluster`: every choice is offered. A value that is not a choice reads as `once` |
| `tools.<tool>.max_ttl_hours` | the life of a remembered approval for the tool | 24 |

Lowering a key takes effect at the next decision: rows that no longer fit stop matching, and nothing is deleted.

## Running the tests

With the OPA binary, from `remediation-orchestrator/`: `opa fmt --fail -l agentpolicy && opa check --strict agentpolicy && opa test agentpolicy -v`.
Without it, the same through the OPA image:

```bash
docker run --rm -v "$PWD/remediation-orchestrator/agentpolicy:/policy:ro" openpolicyagent/opa:1.21.1 test /policy -v
```

CI runs the three commands as the `policy-test` job on every merge request. The Go side,
`bazel test //agentpolicy:agentpolicy_test //modules/agent:agent_test`, evaluates the compiled policy against the
example document and the module's input builder (an approved marker call allowed, an empty input, an
expired approval, an unlisted tool refused, a missing or malformed data file an error,
a replaced file picked up without a restart).

## Local stacks

In the agent block: `policy_data_file = "<checkout>/remediation-orchestrator/agentpolicy/data.json"` (and, to try an override, `policy_rules_dir = "<a directory with cdc.rego and the change>"`) and
`policy_timeout = "5s"`. Edit the file and the next decision uses it; the module's log carries the
decision lines.

## Considered alternative: an OPA sidecar

One OPA container per Maestro Pod was built first: the upstream OPA image with `cdc/cdc.rego` layered in,
the data document mounted from a ConfigMap, Maestro posting each input to `127.0.0.1:8181` and reading
the answer. Same rules, same data, same decisions. What it adds for a single Go consumer is a second
image to build, tag and pin to the release, a second container to schedule and harden (loopback only, so
no probe can reach it), a network hop that fails closed, and an HTTP client with its own timeouts; what
it would give is a policy engine other programs could ask, which nothing needs today. OPA's own
guidance for one Go consumer is the library, so the engine moved in-process. The sidecar remains the
right shape if a second, non-Go consumer ever needs the same decisions; at that point a shared OPA
service in its own namespace, with this directory as a bundle, is the better form of it.
