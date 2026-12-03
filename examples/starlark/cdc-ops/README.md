# cdc-ops script bundle

The programs of this script bundle operate the lakehouse CDC pipeline through the agent module and the lakehouse
module's Starlark surface (`lakehouse.cdc_*`, behind `cdc_agentic_workflows_enabled`). They run inside the
same Maestro as the pipeline; the module keeps every credential and the route-side guards, the
agent module keeps the approval, the policy call and the decision record. Tenant: the one the script bundle is
deployed to; the policy data (`data.cdc.tenants`) is keyed by that tenant's id, which is `default` on a
single-tenant Maestro. During the build phase the programs live here; their home is the tenant's
script deployment.

Two words, defined once. A *script bundle* is Maestro's term for a tenant's deployable set of `.star` files
(the deploying-scripts guide, `maestroctl plan` and `deploy`): this folder is one script bundle, and each file in it is a
*program*. A *test rig* is a developer's local compose Maestro with its own PostgreSQL, replication slot and Delta
schema, used to exercise the programs and the drills; it is never a deployed environment. Its environment key in the
policy data and in the programs' `env` and `kind` arguments is `test-rig`.

| Program | Number, purpose | Class | Tools | Mutating (approval_required) |
|---|---|---|---|---|
| `cdc_triage.star` | 1, health and cause triage | `cdc-health-triage`, then `cdc-cause-classification` (not for DRIFTED and COMPACTION_FAILED, nor for a stream the module reports blocked by a source TRUNCATE: the workflow sets those causes from the reading) | `pipeline_state` (with `retry_watch`: each pending activity's attempt count against the previous reading, and `stream_blocked`), `slot_row`, `freshness` (with `change_log_bytes`, the applier's backlog), `publication_diff` (with `type_mismatches`), `compaction` (the compaction job's state table: OK, STALE, WAITING, WINDOW_NOT_KEPT, RUNNING, NOT_COVERED; STALE or WINDOW_NOT_KEPT under a running stream is the verdict COMPACTION_FAILED, as drift under a running stream is DRIFTED; a stream verdict outranks both, the notice lists them beside it), `env_catalog`, `runbook`, `lessons`; stage 2 adds `evidence`, `budget_eta` | none |
| `cdc_drift_heal.star` | 2, drift and views-flood heal | `cdc-drift-heal` | reads as above | `ensure_raw_table`, `prepare_source` |
| `cdc_recovery.star` | 3, recovery of a stopped pipeline: RESUME (manifest and slot intact, only the manager gone: one start, nothing truncated), REPAIR (slot lost, the stopped-run record present), RESEED (neither, or a source TRUNCATE blocks the stream, the one state in which a pipeline whose manager runs is torn down) | `cdc-recovery-path` (stage A), then `cdc-change-verify` (stage C) | `pipeline_state`, `slot_row`, `preflight` (says which path the facts allow), `runbook`, `lessons`; stage B is workflow code (supervision of the start or the seed, no agent); stage C adds `verify_parity`, `freshness` | `resume_pipeline`, `start_repair`, `start_bootstrap`, `stop_pipeline`, `drop_slot_remnant`, `prepare_source`; the last three belong to RESEED only, and `stop_pipeline` and `drop_slot_remnant` refuse while the run can continue; `stop_pipeline` also refuses while the manager runs, unless the module reports the stream blocked by a source TRUNCATE; both refuse, and `preflight` allows no path, while the module could not read the state store or the manager's state |
| `cdc_stall_responder.star` | 4, stalled applier | `cdc-stall-response` (a proposal beside the five decision classes: RESTART_PODS, ESCALATE, WAIT, NO_ACTION) | `pipeline_state`, `slot_row`, `freshness`, `stall_facts` (thresholds, refresh confirmed, repair begin running, recent restart), `runbook`, `lessons`; `verify_slot` after a restart | `restart_pods` — **honest refusal only in this build**: on the compose test rig ("no pod in this environment") and on every kind where the Kubernetes action is not wired; the restart itself belongs to a Kubernetes environment under the environment owner's go |
| `cdc_credentials.star` | 5, the reminder half | `credential-lifecycle` (ROTATE_NOW, ROTATE_SOON, PROPAGATE, UNKNOWN, OK) | `credential_status` (`lakehouse.cdc_credential_status`: PAT nearest expiry from the token API, SP secret expiry from configuration, days left; no credential value), `auth_probe`, `windows`, `runbook`, `lessons` | none (rotation stays a person's task; the other half of program 5 is by reference only) |
| `cdc_schedule.star` | program 1 on a schedule (the status feed) | none of its own: the schedule's entry runs `cdc_triage` as a child workflow every hour with the environment's constants | none | none |
| `cdc_probe.star` | drill harness, not a program | `smoke` (cdc_probe_gate only) | the surface's reads and one named mutating function, no agent; `cdc_probe_gate` is the approval-gate smoke (one agent run, one approval_required tool that writes a kv marker under the run's own key, so the result shows this run's marker or none) | `mark` (kv marker only) |

Each program has its own verdict vocabulary (five decision classes), and the policy rules are
`agentpolicy/cdc/cdc.rego` (rules 1 to 9 fail closed). Every workflow takes `env` (the policy's environment key), the environment facts the
policy needs (`kind`, `production`, `repair_armed`); the module
configuration decides the slot, the publication, the schema and the budget, so nothing in a program
names an environment, a catalog or a secret.

Eight facts about the script, agent and policy runtimes that shaped the programs, each found by loading or running them, none
by a syntax check: its Starlark has no `while` statement (loops are bounded `for … in range(...)`);
`kv.get()` returns a result with `.found` and `.value` rather than the stored value (each program reads
through a small `kv_value()` helper); `register_workflow` types every entrypoint argument from the
docstring's `Args:` block and accepts only registered type names (`string`, `int`, `bool`,
`list[string]`, …: "list of strings" is a load error); the script API then requires every one of those arguments in the
start body, whatever defaults the `def` declares (a missing one fails the start with "missing required positional
argument"), and a child start through `childworkflow.run_workflow` follows the same rule (the parent's entry ends with
status "exception" and that text in its result, and no child runs: the schedule program hit it when the triage gained an
argument), while an argument documented under `Kwargs:` is optional and passed by keyword (the triage's `notify_tenant`
and `result_key`, so the start bodies written for it keep working); and every module a program names must exist in
the loading Maestro, whatever branch names it (`cdc_triage.star` mentions `slack`, so a deployment
without the slack module cannot load it). Two more, from the agent module: **agent tools take no
arguments** (`tool "x" must be arg-free`); a tool reads its inputs from `param("ctx", …)` or from the
state it re-reads itself, which is why `ensure_raw_table()` takes its batch from the drift report.
An optional parameter of a surface function is **keyword-only**
(`lakehouse.cdc_parity([])` fails with "expected at most 0 positional arguments"; write
`lakehouse.cdc_parity(tables = [...])`). A tool's **function name is the policy's tool name** (`input.tool`): the
reviewed list in `data.cdc.tenants.<tenant>.tools` names `ensure_raw_table`, so the drift-heal tool is
`ensure_raw_table()` and not a plural variant (the first drill was approved and then refused as "not a
reviewed cdc operation" until the names matched). And **a tool is evaluated standalone** (its source alone, in its own session: `repl.star:…: undefined:
kv_value`), so it can use the modules and `param()` but no script-level helper or constant; the kv
unwrapping is inlined in every tool that reads kv, and `kv_value()` survives only in workflow code.

Program 4 is the decision path only: `restart_pods()` never restarts anything in this build. It returns a
refusal that names the reason (the compose test rig has no pod; other kinds are not wired), the agent records
ESCALATE with it, and the decision record shows the approval, the policy decision and the refusal. Wiring
the Kubernetes action (rollout restart of the applier's deployment) is a separate step for a Kubernetes
environment, taken only with that environment owner's go.

Hand-off between tools and workflow code goes through `kv` (a tool cannot return to the workflow
directly), and kv persists across runs. The acting programs use per-environment keys, and each run resets
the keys it reads before its agent starts, otherwise a previous run's `start` record sends the next run into seed
supervision for a step it never took; they hold a claim per environment, so
one run at a time owns those keys. The triage holds none and may run twice at once on one environment (a drill
beside the hourly schedule), so its readings sit under keys that carry the run's id (`<env>/run/<run id>/<name>`)
and the run removes them once it has read them. The triage's slot samples and its attempt samples are the
deliberate carry-overs, per environment (budget_eta needs two runs; the retry watch compares each pending
activity's attempt count with the previous pass or run). The retry watch's baseline is fixed per pass and kept
under the run's own keys: a pass compares with this run's previous pass, or, in the run's first pass, with the
environment's sample, and a second `pipeline_state()` call in the same pass compares with the same baseline
and leaves the environment's sample alone, so a sample another run wrote meanwhile changes neither. `budget_eta()`
estimates from a pair the run keeps under its own keys, the slot row this run read and the environment's sample
before it, so the growth rate and the headroom end at the same reading; a run that read no slot row gets the
headroom fields without an estimate.

Notification: the approval and decision notifications are the agent module's own path (configured on the module, token by
environment name, never in a program). One program posts itself: `cdc_triage` sends a single Slack message through the slack
module when its result says an action is needed (the verdict is not HEALTHY or QUIET, DRIFTED and COMPACTION_FAILED included, and the cause is not QUIET_TENANT),
to the destination the call passes as `notify_channel`: `"default"` for the slack module's configured default channel (the
deployment's CDC watch channel, so no schedule or program carries a channel id), a channel or DM id, or empty (the default:
nothing is posted); the message names the
environment, the verdict, the cause, the program that recovers and the script API call that starts it read-only (with the
environment's raw schema for `cdc_drift_heal`), and every other finding beside the headline (a drift line, the compaction line);
the start call and the run-page link carry `?tenant=<notify_tenant>`, the id of the tenant the script bundle is deployed to
(`NOTIFY_TENANT` beside `NOTIFY_URL_BASE` in the schedule file; `default`, the id on a single-tenant Maestro, when left out);
kv remembers the last notice per environment so the same state repeats only after `notify_repeat_minutes` (and the whole result under `cdc_triage/<env>/last_result`, the environment's latest, whichever triage finished last; the schedule's entry passes its child a key of its own as `result_key` and reads the result there, so it never reports another run's: a script workflow's return value travels through the query endpoint, not the Temporal result a child handle sees); when a
state that needed an action returns to one that does not, one recovered message clears the pending notice (`:large_green_circle:`);
`notify_mention` puts a Slack user id at the top of an action-needed notice, never on the recovered message (the watch
channel's convention: alerts carry the mention, informational posts do not). One notice per state, and one recovered
message, hold for triage runs that do not overlap: the triage holds no claim on the notice record, so a manual run and
the scheduled run at the same time can each read the last notice before either writes it, and both post the same alert
or both post the recovered message. A test rig keeps its slack default on a DM or a
test-rig channel so drill notices stay out of the real environments' channel; when the schedule goes live on a real environment
that another watcher already posts for, retire one of the two for that environment so the channel does not get both. The token is the
slack module's configuration, so a Maestro that runs the triage needs `[modules.slack]` with `bot_token` (the program names the
module, so it does not load without it); the other programs stay Slack-free and load everywhere. The hourly schedule lives in its own file,
`cdc_schedule.star`, because it carries one environment's constants and creates the schedule the moment it loads (a deployment
that wants the triage without the schedule does not ship the file); the temporal and childworkflow modules it uses load on
every Maestro without configuration.

Scheduling: program 1 runs on a schedule per environment through `cdc_schedule.star` (hourly at :30 by default; its
`CRON` constant: pick a minute outside the warehouse's own heavy windows, since the freshness read's one-statement form
waits in compile behind heavy statements and falls back to per-table statements only after its 90 s budget). Maestro derives the Temporal schedule id as `schedule_<script>-<name>`, so the test rig's is
`schedule_cdc_schedule-cdc-triage-test-rig`; `temporal schedule trigger --schedule-id <that>` runs the triage once
outside the hour, and the child run shows the schedule's workflow as its parent. On a test rig most runs are
started by hand through the script API.

## What the programs rely on

- **A tool call is `tool()` and nothing else.** The agent module refuses an argument or anything nested in a
  tool call, so a `lakehouse.cdc_*` function can run only inside a tool, and a mutating one only behind that
  tool's approval and policy decision. Scripts and the REPL can still call the surface directly with the same
  rights the CDC routes ask for; `cdc_probe_mutate` does exactly that and belongs on a test rig only.
- **The deployment turns approvals on.** A marked tool waits for a person only when `[modules.agent]`
  `require_approval` is on, so a deployment that runs these programs sets `require_approval = true` together with
  `policy_data_file` and `approval_timeout`. With the switch off and the policy configured, the policy refuses
  every mutating tool for want of an approval, and the programs can read and report only. With neither, a marked
  tool runs unreviewed: do not load the acting programs on such a deployment.
- **An approval can be remembered, where the policy data says so.** With `policy_first = true` the policy is
  asked before any person. A call the rules refuse whatever a person says is refused at once and nobody is
  asked. A person who is asked may approve the one call or, when the data offers it, have the approval
  remembered for the rest of the workflow run, for the workflow on the environment, or for the environment; a
  later call that the remembered approval still covers then runs without a question, and the run page and the
  record name the approval it ran on. `envs.<env>.remember_approvals` turns it on for an environment; every
  marked tool then offers every choice, and `tools.<tool>.remember` narrows one tool by naming its widest
  choice (`agentpolicy/README.md`). The example data turns it on for the test rig and narrows nothing, so the
  slot drops, the teardown and the bootstrap offer the wider choices as well: narrow them to `once` before an
  environment that matters turns the key on. `tests/approval_choices_test.star` runs the choices end to end with a
  scripted model (`maestroctl scripts test -repository . tests/`, from this folder).
- **Workflow code cannot catch an error**, so a read it makes outside a tool must not raise in the states the
  program exists to report. The triage's drift summary uses `lakehouse.cdc_publication_diff(soft = True)`, which
  returns `{error}` when Databricks or the source cannot be read; the notice then says the drift was not read.
  The compaction state is read there as well when the verdict stage stopped before it:
  `lakehouse.cdc_compaction_status()` answers a read that failed with UNKNOWN and the error, and the notice
  says the compaction was not read. UNKNOWN without an error is a hot table whose old row carries a skip reason
  from an earlier pass (`hot_tables_last_pass_unknown`): the row cannot tell a table the job still skips from
  one whose statements failed.
- **The pipeline's lag is `pipeline_bytes_behind`**, the freshest raw table's distance from the WAL head. The
  triage, the stall responder and the recovery's verify stage compute it in their `freshness()` tool;
  `max_bytes_behind` is the stalest table's distance and only says how long that table has been idle.
- **The slot does not show the applier.** The stager confirms to the source as soon as a change is staged, so
  the slot stays drained while the applier is behind or failing. `lakehouse.cdc_freshness()` returns
  `change_log_bytes`, what is staged and not applied yet; the triage reads a gap above the lagging threshold as
  LAGGING when changes wait on the slot or in the change log, and as QUIET only when neither holds any. The
  stall responder does not conclude NO_ACTION on a backlog above its `backlog_bytes` (1 MiB, the triage's
  number, a constant of the program) unless a second `freshness()` reading shows it lower, nor on a backlog
  that was not read (`change_log_bytes` is -1 then, never zero).
- **A failure loop is told from a failure that is over by two readings.** Temporal keeps an activity's attempt
  count and last failure text while a later attempt works, so one reading cannot tell an applier that fails on
  the same record once a minute from one that failed an hour ago. The triage's `pipeline_state()` compares each
  pending activity's attempt count with the previous reading (`retry_watch`, `failing_again`); the verdict
  pass and the confirm pass are the two readings, and the stall responder reads the triage's last sample: when
  that sample already holds the attempt the responder sees and the activity is still Scheduled (it waits out
  the retry the triage read), the responder keeps `failing_again` without asking for one more rise; a Started
  activity with no rise since the sample has recovered. One retry after a heartbeat timeout is a lost worker,
  not a failure of the activity: a restart or a reschedule
  moves it to another worker with exactly one such failure, and the timeout can fire between the two passes.
  `cdc_status()` names that kind (`last_failure_timeout`), and the watch counts such a retry only from the
  second since the previous reading. With no previous reading (an environment's first triage, or a stall
  responder that finds no triage sample) there is nothing to count against: a recent failure alone sets
  `failing_again`, a single retry after a heartbeat timeout included (`previous_attempt` is None on that
  entry). That first flag is not evidence of two failures; the next reading decides. A record the service or the raw table refuses has its own causes
  (SCHEMA_REJECT, RECORD_REJECTED): no restart and no credential refresh cures it.
- **The bootstrap needs every configured table published.** Its prepare step fails on a table that is not in
  the publication, on every attempt, until the manager gives up. The recovery's `start_bootstrap()` reads the
  publication first and refuses with the step to take (`prepare_source()`), so the order does not rest on the
  model; and the seed supervision ends when the manager is gone on three polls in a row, saying what it was
  retrying.
- **A source TRUNCATE is a blocked stream.** The stager fails closed on a TRUNCATE of a published table on
  every attempt and the slot keeps it, so `lakehouse.cdc_status()` reports `stream_blocked` (reason
  `source_truncate`) as a fact, read from the failure text the module itself writes. The triage sets the cause
  SOURCE_TRUNCATE from it, and the recovery re-seeds: `stop_pipeline()`, then `start_bootstrap()`. This is the
  one state in which the recovery tears down a pipeline whose manager runs; the tool and the policy (rule 4d)
  both ask for it.
- **A raw column of another type than its source column is drift no DDL here heals.**
  `lakehouse.cdc_publication_diff()` lists it under `type_mismatches` (and sets `drifted`); the heal concludes
  CODE_FIX and executes nothing for it. A raw column the source dropped is listed under `extra_columns` and is
  not drift: new rows carry NULL there.
- **The heal executes no more than the drift report its approver saw.** `ensure_raw_table()` takes no argument
  and reads the drift again when it runs, after the approval. It holds that reading against the report
  `publication_diff()` returned last in the run: a table or a column that report did not list (or a run that
  read no report) makes the tool refuse the whole call and execute nothing, and the agent reads the drift
  again and calls the tool once more, which is a new call for the approval and the policy. A reading that
  lists less than the report is executed. The approval request itself names the tool and the call, not the
  tables: the list is the `publication_diff()` result on the run page.
- **`cdc_parity`'s `all_match` means every requested table was compared and matched.** A table that could not
  be counted is listed with its error and counted in `unchecked`; the verify stage answers UNVERIFIED then. So
  is a table that differed and whose recount failed: `verify_parity` keeps the failure on its row
  (`recount_error`), tries the table again with the next recount, and counts it as unchecked when its last
  recount failed, instead of sorting it by its first counts.
- **A count that differs is not yet a loss.** The verify stage's `verify_parity` counts a table that differs
  again after a short settle and sorts what remains: `short` (source rows missing in Delta, the only possible
  loss), `surplus` (Delta holds more rows: deletes made at the source while a slot was missing are not
  replayed by a repair and stay until a re-seed) and `in_flight` (a table written while it is counted: Delta
  reached the source's first count and is below its latest). A surplus does not prevent PASS; the result names
  it under `parity`. An `in_flight` table does: counts cannot show that the rows counted first all arrived, so
  the table is counted again (up to three recounts) while Delta is below the source's latest count, and when it
  still is, the verify stage answers BEHIND while the pipeline runs, never PASS. A count taken while the table
  is quiet settles it. The recovery's default table list is two small tables; an empty
  list counts every configured table on the source.
- **`cdc_credential_status` reports days left as None when an expiry is not known and as a negative number
  when the credential already expired**; the nearest expiry is chosen among the known ones, expired included.
  The reminder concludes UNKNOWN when an expiry is not known and no rotation rule applies, never OK. A
  `cdc_credential_status()` call that fails returns no reading at all, so no expiry is known, the configured
  SP secret's included: the reminder concludes UNKNOWN and quotes the error.
- **The reminder's probe covers the PAT, not the SP secret.** `auth_probe()` returns the freshness probe, which
  authenticates with the PAT. The SP secret, which the applier writes with, is not probed
  (`lakehouse.cdc_freshness()` does not use it), and its expiry is the configured date, not the deployed
  value's. The tool therefore also lists the pending activities that carry a failure (`pipeline_failures`,
  from `lakehouse.cdc_status()`): an authentication failure on a Scheduled activity makes the verdict
  PROPAGATE when the days left are comfortable, one on a Started activity (the previous attempt's, possibly
  over) makes it UNKNOWN. An applier that does not run or has nothing to write shows no failure, so OK means
  the PAT probe passed and no such failure showed, not that the deployed SP secret was accepted; the
  description says so. The activities of a workflow whose state could not be read are not read either, so
  the tool returns `pipeline_read` false with the workflow and the error in `status_read_errors`, and the
  verdict is UNKNOWN when no rotation rule applies: an empty `pipeline_failures` is not evidence then.
- **`cdc_drop_slot_remnant` drops a lost slot, or one nothing attends.** A slot PostgreSQL reports with
  `wal_status = lost` is dropped whatever holds it (an attached walsender is terminated first) and also when
  the workflows' state could not be read; it only has to be lost still when the drop runs. A slot that is not
  lost is dropped only when no walsender holds it and neither the manager nor the stager runs: the function
  refuses one in use, and refuses when the workflows' state cannot be read. The recovery's
  `drop_slot_remnant()` tool is stricter: while the state store or the manager's state could not be read it
  calls the function for no slot, a lost one included, and it refuses a slot whose run's manifest exists and
  whose WAL is not lost, unless this run's own unfinished teardown left that slot behind.
- **A manager that is gone is started again, not torn down.** A manager started on an intact manifest and slot
  continues that run: it restarts the consumers and watches, or finishes an unfinished seed from the run's
  consistent point. `lakehouse.cdc_resume()` starts the manager only in that case and refuses every other state
  with what a start would do there instead (bootstrap from a truncate, stop again on a lost slot, a pending repair
  that `cdc_repair()` owns). The recovery program takes that path first (RESUME), and its `stop_pipeline()` and
  `drop_slot_remnant()` tools re-read the live state and refuse while the run can continue; the policy refuses the
  same two calls from the run's facts (rule 4c). A stop where none is needed costs a full re-seed and resets the
  raw history. A repeat `stop_pipeline()` finishes only a teardown this run left unfinished (workflows still
  stopping, or a warning), and only on the same run: the tool reads the live state on every call and keeps the
  manifest's run id beside its stored result, so the manifest of another run, or a manager the first call did
  not leave stopping, meets the refusals again. `cdc_status()` carries no Temporal run id, so a manager started
  again on the same manifest while the first call's manager was still listed as stopping is not told apart.
- **A state the module could not read is unknown, not empty.** `lakehouse.cdc_status()` answers an unreadable
  state store with `state_store_error` and neither a manifest nor a stopped-run record, and a manager whose state
  Temporal did not give with `Unknown(...)` and `manager_running` false (`lakehouse.cdc_slot()` returns None
  there, with `workflow_state_error`). The recovery program reads neither as "nothing there": `preflight()`
  reports `state_unknown` (`state_store` or `workflow_state`), allows no path and says why in its first note,
  `stop_pipeline()` and `drop_slot_remnant()` refuse on their own reading at call time, a blocked stream and a
  lost slot included, and the run's facts carry `state_unknown` beside the others (no rule reads it). A teardown
  on such a reading would remove a run that can resume or be repaired. When the manager's state is the one that
  was not read, `preflight()` returns `manager_running` as None and the facts leave it out, so rules 4b and 4d,
  which read `manager_running` false as "no manager attends" and deny on a missing fact, refuse a slot drop
  (unless the WAL is lost) and a teardown (unless a source TRUNCATE blocks the stream) for that run. The seed
  supervision does not count such a state as a manager that is gone, and the prompts of the triage's cause
  stage, the stall responder and the drift heal name it as a state that was not read, not as a stopped manager.
- **The notice's start call is complete.** The script API requires every argument an entrypoint documents under
  `Args:`, so `start_body()` in `cdc_triage.star` carries one body per program; keep it in step with each entrypoint.
