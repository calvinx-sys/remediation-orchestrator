# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Drill harness for the lakehouse module's Starlark surface (not an operator program).

Two plain script workflows that call the lakehouse.cdc_* functions directly, so the
functions can be exercised on a test rig without an agent run: the reads as one
dictionary, and one named mutating function. The module's own guards apply; there is
no approval or policy gate here, which is why this file is a harness and the
cdc_* files beside it are the programs.
"""

READS = ["cdc_status", "cdc_slot", "cdc_publication_diff", "cdc_freshness", "cdc_parity", "cdc_compaction_status"]

MUTATING = ["cdc_prepare_source", "cdc_start", "cdc_resume", "cdc_stop", "cdc_repair", "cdc_drop_slot_remnant", "cdc_ensure_raw_table"]

def cdc_probe_reads(skip = ""):
    """Call every read function of the lakehouse CDC surface and return their results.

    Args:
        skip: string, comma-separated read functions to leave out (for example "cdc_freshness,cdc_publication_diff,cdc_parity" to avoid the Databricks round trips).

    Returns:
        dict: one entry per read function: its result dictionary, or {"skipped": True}. A read that fails raises and fails the run (a program cannot catch an error).
    """
    skipped = [s.strip() for s in skip.split(",") if s.strip()]
    out = {}
    for name in READS:
        if name in skipped:
            out[name] = {"skipped": True}
            continue
        if name == "cdc_status":
            out[name] = lakehouse.cdc_status()
        elif name == "cdc_slot":
            out[name] = lakehouse.cdc_slot()
        elif name == "cdc_publication_diff":
            out[name] = lakehouse.cdc_publication_diff()
        elif name == "cdc_freshness":
            out[name] = lakehouse.cdc_freshness()
        elif name == "cdc_parity":
            out[name] = lakehouse.cdc_parity(tables = [])
        elif name == "cdc_compaction_status":
            out[name] = lakehouse.cdc_compaction_status()
    return out

def cdc_probe_mutate(function, table = ""):
    """Call one mutating function of the lakehouse CDC surface and return its handle or refusal.

    Args:
        function: string, one of cdc_prepare_source, cdc_start, cdc_resume, cdc_stop, cdc_repair, cdc_drop_slot_remnant, cdc_ensure_raw_table.
        table: string, the source table for cdc_ensure_raw_table.

    Returns:
        dict: the function's result dictionary.
    """
    if function not in MUTATING:
        return {"error": "unknown function %s; one of %s" % (function, ", ".join(MUTATING))}
    if function == "cdc_prepare_source":
        return lakehouse.cdc_prepare_source()
    elif function == "cdc_start":
        return lakehouse.cdc_start()
    elif function == "cdc_resume":
        return lakehouse.cdc_resume()
    elif function == "cdc_stop":
        return lakehouse.cdc_stop()
    elif function == "cdc_repair":
        return lakehouse.cdc_repair()
    elif function == "cdc_drop_slot_remnant":
        return lakehouse.cdc_drop_slot_remnant()
    return lakehouse.cdc_ensure_raw_table(table)

register_workflow(cdc_probe_reads)
register_workflow(cdc_probe_mutate)

GATE_CHOICES = {
    "DONE": "mark() ran under approval and returned ok; the marker is in the kv store.",
    "NOT_DONE": "mark() did not run (approval denied or expired, policy refusal); nothing was written.",
}

GATE_PROMPT = """You are a smoke test of the approval gate (env ctx.env). Call mark() exactly once; it waits for a
person's approval and a policy decision before it runs. If it returns ok, conclude DONE. If it is refused, denied
or expired, conclude NOT_DONE. Never call it
twice. Conclude with choose(CHOICE, DESCRIPTION) and say in one sentence what happened."""

# The same smoke with several calls, for the choices of an approval: a person who approves the first call for the
# rest of the run is not asked about the others.
GATE_PROMPT_SEVERAL = """You are a smoke test of the approval gate (env ctx.env). Call mark() exactly N_CALLS times, one
call per step; each call waits for a person's approval or runs on an approval a person had remembered, and a
policy decision. If every call returns ok, conclude DONE. If a call is refused, denied or expired, stop calling
it and conclude NOT_DONE. Conclude with choose(CHOICE, DESCRIPTION) and say in one sentence what happened."""

def mark():
    """Write a marker into the kv store (collection cdc_probe, key gate/<env>/<run id>, this run's own) and return it. Mutating: waits for approval and a policy decision; it writes nothing anywhere else.

    Returns:
        dict: {ok, key, value}
    """
    key = param("ctx", "marker_key")
    value = {"marked": True, "run_label": param("ctx", "run_label")}
    kv.set("cdc_probe", key, value)
    return {"ok": True, "key": key, "value": value}

def cdc_probe_gate(env = "test-rig", run_label = "smoke", calls = 1):
    """Approval-gate smoke (the post-merge approval check): one agent run with a single approval_required tool that writes a kv marker. The run waits for a person, then writes and concludes DONE; a denied or expired approval leaves the tool unexecuted and the run concludes NOT_DONE. The decision record shows the approver and the bound code hash. The marker is kept under a key that carries this run's id, so the result shows the marker this run wrote, or none: an earlier run's marker never stands in for a call that did not run.

    Args:
        env: string, the environment key the policy sees.
        run_label: string, a label stored in the marker so runs can be told apart.
        calls: int, how many times the agent calls the tool (default 1).

    Returns:
        dict: {choice, description, iterations, model, marker (None when mark() did not run in this run)}
    """
    marker_key = "gate/" + env + "/" + temporal.run_id()
    ctx = {"env": env, "run_label": run_label, "kind": "test-rig", "production": False, "marker_key": marker_key}
    prompt = GATE_PROMPT.replace("ctx.env", env)
    if calls > 1:
        prompt = GATE_PROMPT_SEVERAL.replace("ctx.env", env).replace("N_CALLS", str(calls))
    result = agent.execute(
        prompt,
        GATE_CHOICES,
        [{"tool": mark, "approval_required": True}],
        {"ctx": ctx},
        label = "cdc_probe_gate",
        debug_metadata = {"class": "smoke", "program": "cdc_probe", "env": env, "run_label": run_label},
    )
    stored = kv.get("cdc_probe", marker_key)
    return {"choice": result.choice, "description": result.description, "iterations": result.iterations_to_choice, "model": result.model, "marker": stored.value if stored.found else None}

register_workflow(cdc_probe_gate)
