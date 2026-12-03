# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# End to end: the choices of an approval. The policy is asked before any person. A person who is asked may
# approve the one call, or have the approval remembered for the rest of the workflow run, for the workflow on
# the environment, or for the environment. A remembered approval lets a later call run without a question
# while the policy still admits it. The model is scripted: an HTTP fake answers each step with the next call.
# The tests answer the questions through the approve route, as the run page does.

load("maestro_test", "assert", "test")

# The policy data: the test rig remembers approvals and "mark" may be remembered up to the environment; the
# second environment remembers nothing. The engine wants a path, so the tests write the document to a file.
POLICY_FILE = "/tmp/approval-choices-policy.json"

POLICY = """{
  "cdc": {
    "tenants": {"default": {"tools": ["mark"], "envs": ["test-rig", "plain-rig"], "approvers": ["operator"]}},
    "envs": {
      "test-rig": {"production": false, "kind": "test-rig", "allow_all": true, "remember_approvals": true},
      "plain-rig": {"production": false, "kind": "test-rig", "allow_all": true}
    },
    "tools": {"mark": {"remember": "cluster", "max_ttl_hours": 2}},
    "ddl_allowlist": []
  }
}"""

CONFIG = """
[modules.llm]
base_url = "%s"
api_key = "test"
default_model = "scripted"

[modules.kv]

[modules.agent]
require_approval = true
policy_data_file = "%s"
policy_first = true
approval_timeout = "2m"
"""

PROGRAM = "approval_choices.star"

def completion(code):
    return {"json": {
        "id": "scripted",
        "object": "chat.completion",
        "created": 0,
        "model": "scripted",
        "choices": [{"index": 0, "message": {"role": "assistant", "content": "```starlark\n" + code + "\n```"}, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
    }}

def setup(steps):
    test.exec(["sh", "-c", "cat > " + POLICY_FILE], stdin = POLICY)
    model = test.http_fake({"POST /chat/completions": [completion(code) for code in steps]})
    return test.environment(scripts = {PROGRAM: "tests/" + PROGRAM}, config = CONFIG % (model.url, POLICY_FILE))

def calls(env):
    # Every call of the marked tool, in order: how the approval ended, whose approval it was, how far the
    # person's choice reached, the remembered approval the call ran on, and what the policy said.
    rows = env.sql.query("""
        SELECT c.approval_result AS approval, c.approved_by AS approver, COALESCE(c.approval_choice, '') AS choice,
               COALESCE(c.approval_grant_id::text, '') AS ran_on, c.policy_decision AS policy
        FROM agent_tool_calls c WHERE c.tool_name = 'mark' ORDER BY c.id""")
    return [[row["approval"], row["approver"], row["choice"], row["ran_on"], row["policy"]] for row in rows]

def remembered(env):
    rows = env.sql.query("""
        SELECT scope, cluster, workflow_name, granted_by, use_count, (revoked_at IS NOT NULL) AS revoked
        FROM agent_approval_grants ORDER BY id""")
    return [[row["scope"], row["cluster"], row["workflow_name"], row["granted_by"], row["use_count"], row["revoked"]] for row in rows]

def executions(env, label):
    # How often mark() ran for the run started with this label: the stand-in counts each execution in kv, so the
    # effect of the gate is read apart from the records. A call that was denied or refused leaves no count.
    rows = env.sql.query(
        "SELECT (value->>'count')::numeric::int AS executions FROM kv_stores WHERE collection = 'approval_choices' AND key = @key",
        args = {"key": "executions/" + label},
    )
    return rows[0]["executions"] if len(rows) > 0 else 0

def start(env, workflow, label, where = "test-rig", stages = 1):
    return env.start(PROGRAM, workflow, args = {"env": where, "run_label": label, "stages": stages})

def run_unasked(env, workflow, label, where = "test-rig"):
    # The run is started the way every other run of these tests is, so it carries the workflow's name. Nobody
    # answers: a run that asked a person would not end before the test's time is up.
    start(env, workflow, label, where = where).wait()

# The one call, as before: the next call of the same tool asks again, and nothing is remembered.
def test_this_call_only_asks_again():
    env = setup(["mark()", "mark()", 'choose("DONE", "two markers")'])
    run = start(env, "marks", "once")
    first = env.answer_approval("approve", actor = "operator")
    assert.eq(first["tool"], "mark")
    assert.eq(first["offer"], ["once", "run", "workflow", "cluster"])
    env.answer_approval("approve", actor = "operator")
    run.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "once", "", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.eq(remembered(env), [])
    assert.eq(executions(env, "once"), 2)

# For the rest of the run: the second call of the same agent and the call of the run's second agent run on
# the remembered approval. Another run of the same workflow asks again.
def test_the_rest_of_the_run_covers_every_agent_of_that_run():
    env = setup([
        "mark()",
        "mark()",
        'choose("DONE", "first agent")',
        "mark()",
        'choose("DONE", "second agent")',
        "mark()",
        'choose("NOT_DONE", "denied")',
    ])
    run = start(env, "marks", "run", stages = 2)
    env.answer_approval("approve", actor = "operator", choice = "run")
    run.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "run", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "", "1", "allow"],
    ])
    assert.eq([row[0] for row in remembered(env)], ["run"])
    assert.eq(remembered(env)[0][4], 2)
    assert.eq(executions(env, "run"), 3)

    again = start(env, "marks", "next run")
    asked = env.answer_approval("deny", actor = "operator")
    assert.eq(asked["tool"], "mark")
    again.wait()
    assert.eq(calls(env)[3], ["denied", "operator", "", "", None])
    assert.eq(executions(env, "next run"), 0)

# For the workflow: the next run of that workflow is not asked; another workflow on the same environment is.
def test_the_workflow_choice_holds_for_that_workflow_only():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("DONE", "not asked")',
        "mark()",
        'choose("DONE", "the other workflow")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "workflow")
    run.wait()
    run_unasked(env, "marks", "second")
    other = start(env, "other_marks", "third")
    env.answer_approval("approve", actor = "operator")
    other.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "workflow", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.eq(remembered(env), [["workflow", "test-rig", PROGRAM + "/marks", "operator", 1, False]])
    assert.eq([executions(env, label) for label in ["first", "second", "third"]], [1, 1, 1])

# For the environment: every workflow there runs on it. An environment that remembers nothing offers the one
# call only, and the route refuses a wider choice for it.
def test_the_cluster_choice_holds_for_every_workflow_there():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("DONE", "the other workflow, not asked")',
        "mark()",
        'choose("DONE", "the other environment")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "cluster")
    run.wait()
    run_unasked(env, "other_marks", "second")

    elsewhere = start(env, "marks", "third", where = "plain-rig")
    assert.fails(lambda: env.answer_approval("approve", actor = "operator", choice = "cluster"), "not offered")
    asked = env.answer_approval("approve", actor = "operator")
    assert.eq(asked["offer"], [])
    elsewhere.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "cluster", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "", "", "allow"],
    ])
    assert.eq(remembered(env), [["cluster", "test-rig", PROGRAM + "/marks", "operator", 1, False]])
    assert.eq([executions(env, label) for label in ["first", "second", "third"]], [1, 1, 1])

# A revoked approval is not run on: the next call asks again.
def test_a_revoked_approval_asks_again():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("NOT_DONE", "denied")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "cluster")
    run.wait()
    env.sql.execute("UPDATE agent_approval_grants SET revoked_at = now(), revoked_by = 'operator' WHERE id = 1")
    again = start(env, "marks", "second")
    env.answer_approval("deny", actor = "operator")
    again.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "cluster", "", "allow"],
        ["denied", "operator", "", "", None],
    ])
    assert.eq(remembered(env)[0][5], True)
    assert.eq([executions(env, label) for label in ["first", "second"]], [1, 0])

# An approval by a person who is not on the approver list is refused by the policy, and nothing is remembered.
def test_an_approval_the_policy_refuses_is_not_remembered():
    env = setup(["mark()", 'choose("NOT_DONE", "refused")'])
    run = start(env, "marks", "stranger")
    env.answer_approval("approve", actor = "stranger", choice = "cluster")
    run.wait()
    assert.eq(calls(env), [["approved", "stranger", "cluster", "", "deny"]])
    assert.eq(remembered(env), [])
    assert.eq(executions(env, "stranger"), 0)

# A call the rules refuse whatever a person says is refused before anyone is asked.
def test_a_hard_refusal_asks_nobody():
    env = setup(["mark()", 'choose("NOT_DONE", "refused")'])
    run_unasked(env, "marks", "nowhere", where = "nowhere")
    assert.eq(calls(env), [["not_required", None, "", "", "deny"]])
    reasons = env.sql.query("SELECT policy_reasons::text AS reasons FROM agent_tool_calls WHERE tool_name = 'mark'")[0]["reasons"]
    assert.true("environment is unknown" in reasons)
    assert.true("no approval" not in reasons)
    assert.eq(executions(env, "nowhere"), 0)
