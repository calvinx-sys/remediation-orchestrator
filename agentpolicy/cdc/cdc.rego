# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# CDC operations policy: the decision point for the mutating tools of the cdc-ops programs. Maestro builds
# the input from facts it holds (the run's parameters, the approval it recorded, its clock) and evaluates
# it in-process (OPA as a library; the policy is compiled into Maestro, see ../engine.go) after the human
# approval, immediately before the tool runs. A call of a marked tool that did not wait for a person reaches
# the policy with no approval in its input, and rule 1 refuses it. At that point a non-empty deny_reason
# set is a refusal; an engine or data error is a refusal too (Maestro fails closed), and so is a key a
# rule needs that the data or the facts do not carry: a missing repair_armed is "not armed", a missing
# production is "production", a missing raw schema or refresh fact denies.
#
# The policy can also be asked first, before any person (policy_first in the agent module). The refusals
# are therefore two sets. hard_deny is what no person can lift: the tenant, tool and environment gates, the
# facts, the DDL allowlist, business hours, the armed repair. approval_deny is what an approval settles:
# rule 1 and the approver-group halves of rules 2 and 4. Asked first, with no approval in the input, the
# policy gives one of three answers: refuse when a hard rule refuses, so nobody is asked about a call the
# rules would refuse anyway; allow when a remembered approval covers the call (the section before the
# decision); ask otherwise, with the choices a person may be offered. Asked again with the approval, it
# answers as it always did.
#
# Two kinds of rule live here. Configuration gates (which tenant may run which tool on which environment,
# approver groups, business hours, repair armed, the DDL allowlist) are decided from data.cdc. State gates
# (a stopped-run record before a repair, a lost or unattended slot before a drop) are enforced by the
# lakehouse module itself, inside the functions the tools call, on the live state at call time. The
# policy input carries no live pipeline state, only the facts the program read just before the run and
# passed as the tool's params: rules 3 and 4 below are the configuration half, rules 3b, 4b, 4c, 4d and 9
# check those facts (a missing fact denies where a rule needs it), and the module's own check is the one
# that binds.
package maestro.cdc

import rego.v1

default allow := false

allow if answer == "allow"

tenant := object.get(data.cdc.tenants, input.tenant, null)

env_name := input.params.env

env := object.get(data.cdc.envs, env_name, null)

# An environment entry that does not say whether it is production is treated as production, so the
# stricter rules apply to it: a missing key must never read as "not production".
production_env if {
	env != null
	object.get(env, "production", true) != false
}

# Rule 8: the test rig allows everything the module itself allows; the approval binding still holds.
env_gate_exempt if {
	env != null
	env.allow_all == true
}

# A tenant or an environment that names no approvers has none: the list is empty, never undefined, so
# "approver not permitted" refuses instead of having no say.
approvers := a if {
	env != null
	a := object.get(env, "approvers", object.get(tenant, "approvers", []))
} else := object.get(tenant, "approvers", [])

# --- the two sets of refusals (see the header); deny_reason is both, as it always was -------------

deny_reason contains r if some r in hard_deny

deny_reason contains r if some r in approval_deny

# What no person can lift. hard_deny counts as a set of rules, not by the text of its reasons: a hard
# refusal that words its reason as an approval rule does stays a refusal, so a remembered approval cannot
# lift it. A rule that an environment's own rules add belongs in hard_deny. A reason such a rule adds to
# deny_reason directly, as an override did before the sets existed, is in here too, unless an approval
# rule gives the same text for the same call: deny_reason holds strings and cannot tell the two apart.
refusals := hard_deny | (deny_reason - approval_deny)

# --- policy data (missing data refuses: an undefined document must not read as "nothing forbids") --

hard_deny contains "policy data missing: data.cdc.tenants" if not data.cdc.tenants

hard_deny contains "policy data missing: data.cdc.envs" if not data.cdc.envs

hard_deny contains "policy data missing: data.cdc.ddl_allowlist" if {
	input.tool == "ensure_raw_table"
	not data.cdc.ddl_allowlist
}

# --- policy data of the wrong shape refuses as well ----------------------------------------------
# object.get on a value that is not an object is undefined, and an undefined tenant or environment
# leaves every rule that reads it without a say. A list, a scalar, null or false where an object belongs,
# or an entry that is not an object, must not read as "nothing forbids". The two documents are bound to a
# name before the test: a bare reference to false fails the rule body, so false would never reach it.

hard_deny contains "policy data malformed: data.cdc.tenants is not an object" if {
	tenants := data.cdc.tenants
	not is_object(tenants)
}

hard_deny contains "policy data malformed: data.cdc.envs is not an object" if {
	envs := data.cdc.envs
	not is_object(envs)
}

hard_deny contains "policy data malformed: the tenant's entry is not an object" if {
	tenant != null
	not is_object(tenant)
}

hard_deny contains "policy data malformed: the environment's entry is not an object" if {
	env != null
	not is_object(env)
}

# --- required facts (missing facts refuse) -------------------------------------------------------

hard_deny contains "required field missing: tool" if not input.tool

hard_deny contains "required field missing: tenant" if not input.tenant

hard_deny contains "required field malformed: tenant is not a string" if {
	input.tenant
	not is_string(input.tenant)
}

hard_deny contains "required field missing: env" if not input.params.env

hard_deny contains "tenant not enrolled in cdc-ops" if tenant == null

hard_deny contains "tool is not a reviewed cdc operation" if {
	tenant != null
	not input.tool in object.get(tenant, "tools", [])
}

hard_deny contains "environment is unknown" if {
	input.params.env
	env == null
}

# Rule 7: a write goes only to an environment in the tenant's list.
hard_deny contains "environment is not in the tenant's list" if {
	tenant != null
	env != null
	not env_name in object.get(tenant, "envs", [])
}

# --- Rule 1: the approval binds the code hash and has not expired ---------------------------------

approval_deny contains "no approval" if not input.approval

hard_deny contains "required field missing: code_hash" if not input.code_hash

hard_deny contains "required field missing: code_hash" if {
	input.code_hash
	not well_formed_hash(input.code_hash)
}

approval_deny contains "approval code hash missing" if {
	input.approval
	not input.approval.code_hash
}

approval_deny contains "approval does not match this code" if {
	input.approval
	input.approval.code_hash != input.code_hash
}

approval_deny contains "approval has no expiry" if {
	input.approval
	not input.approval.expires_at
}

approval_deny contains "required field missing: now" if {
	input.approval.expires_at
	not input.now
}

approval_deny contains "approval expiry unreadable" if {
	input.approval.expires_at
	not well_formed_time(input.approval.expires_at)
}

approval_deny contains "current time unreadable" if {
	input.approval.expires_at
	input.now
	not well_formed_time(input.now)
}

# An approval ends at its expiry instant, as a remembered approval does (covering, below): at that instant
# it no longer holds.
approval_deny contains "approval expired" if {
	input.approval.expires_at
	time.parse_rfc3339_ns(input.approval.expires_at) <= time.parse_rfc3339_ns(input.now)
}

approval_deny contains "approval has no approver" if {
	input.approval
	not input.approval.approver
}

approval_deny contains "approver not permitted" if {
	input.approval
	tenant != null
	not input.approval.approver in approvers
}

well_formed_hash(h) if {
	is_string(h)
	h != ""
}

well_formed_time(t) if {
	is_string(t)
	is_number(time.parse_rfc3339_ns(t))
}

# --- Rule 2: a fresh bootstrap on a production environment ----------------------------------------

approval_deny contains "start_bootstrap on a production environment needs an approver from the environment's group" if {
	input.tool == "start_bootstrap"
	production_env
	not env_gate_exempt
	not input.approval.approver in object.get(env, "approvers", [])
}

hard_deny contains "start_bootstrap on a production environment is outside business hours" if {
	input.tool == "start_bootstrap"
	production_env
	not env_gate_exempt
	not within_business_hours
}

within_business_hours if {
	bh := env.business_hours
	ns := time.parse_rfc3339_ns(input.now)
	clock := time.clock([ns, bh.tz])
	clock[0] >= bh.start
	clock[0] < bh.end
	wd := time.weekday([ns, bh.tz])
	wd != "Saturday"
	wd != "Sunday"
}

# --- Rule 3: a repair only where the repair path is armed (the stopped-run record is checked by the module)

hard_deny contains "repair is not armed on this environment" if {
	input.tool == "start_repair"
	env != null
	not env_gate_exempt
	object.get(env, "repair_armed", false) != true
}

# Rule 3b (state half, from the facts the program read just before the run and passed as tool params; the
# module re-checks the live record at call time): a repair needs something repairable in those facts.

hard_deny contains "start_repair without a repairable record in the facts (stopped_run_present or repair_pending)" if {
	input.tool == "start_repair"
	not repairable_fact
}

repairable_fact if input.params.stopped_run_present == true

repairable_fact if input.params.repair_pending == true

# --- Rule 4: a slot drop on a production environment needs the environment's approver group ---------
# (drop_slot_remnant drops only a lost or unattended slot, which the module checks itself; stop_pipeline
# tears the run down and drops its slot in any state. No business-hours limit: a dead slot retains WAL
# on the source until it is dropped.)

slot_drop_tools := {"drop_slot_remnant", "stop_pipeline"}

approval_deny contains sprintf("%s on a production environment needs an approver from the environment's group", [input.tool]) if {
	input.tool in slot_drop_tools
	production_env
	not env_gate_exempt
	not input.approval.approver in object.get(env, "approvers", [])
}

# Rule 4b (state half, same facts): the facts must show a slot whose WAL is lost or that no manager
# attends; missing facts deny (undefined is not false). The module's check at call time is stricter: a
# slot a walsender holds, a running stager, or a workflow state it cannot read each refuse the drop.

hard_deny contains "drop_slot_remnant needs a lost or unattended slot in the facts (wal_status lost, or manager_running false)" if {
	input.tool == "drop_slot_remnant"
	not remnant_fact
}

remnant_fact if input.params.wal_status == "lost"

remnant_fact if input.params.manager_running == false

# Rule 4c (state half, same facts): neither tool on a run that can continue. run_can_continue is the
# program's reading just before the run: no manager, a manifest that is not a pending repair, its slot
# present with its WAL not lost, and a complete seed or a consistent point. Such a run is resumed; a
# teardown or a slot drop would turn it into a full re-seed and reset the raw history. A missing fact does
# not deny here (rule 4b and the module's checks still apply).

hard_deny contains sprintf("%s on a run that can continue (run_can_continue in the facts): resume it instead", [input.tool]) if {
	input.tool in slot_drop_tools
	input.params.run_can_continue == true
}

# Rule 4d (state half, same facts, fail closed: missing facts deny): a teardown only of a run no manager
# attends, or of one whose stream the module reports blocked by a source TRUNCATE. Row changes cannot
# carry a TRUNCATE, so the stager fails closed on it on every attempt and no retry, resume or repair
# passes it; the re-seed after the teardown reads the truncated state. A pipeline whose manager runs is
# otherwise live: a person stops it, a recovery does not.

hard_deny contains "stop_pipeline needs no running manager in the facts (manager_running false), or a stream blocked by a source TRUNCATE (stream_blocked)" if {
	input.tool == "stop_pipeline"
	not teardown_fact
}

teardown_fact if input.params.manager_running == false

teardown_fact if input.params.stream_blocked == "source_truncate"

# --- Rule 5: DDL only on the environment's own raw schema and only from the allowlist --------------

hard_deny contains "ensure_raw_table targets a schema that is not the environment's raw schema" if {
	input.tool == "ensure_raw_table"
	env != null
	input.params.schema != env.schema
}

hard_deny contains "the environment has no raw schema in the policy data" if {
	input.tool == "ensure_raw_table"
	env != null
	not env.schema
}

hard_deny contains "required field missing: schema" if {
	input.tool == "ensure_raw_table"
	not input.params.schema
}

hard_deny contains "ensure_raw_table operation is not in the DDL allowlist" if {
	input.tool == "ensure_raw_table"
	some op in object.get(input.params, "operations", [])
	not op in data.cdc.ddl_allowlist
}

hard_deny contains "required field missing: operations" if {
	input.tool == "ensure_raw_table"
	count(object.get(input.params, "operations", [])) == 0
}

# A value that is not a list has no operations to check against the allowlist, so it is refused here.
hard_deny contains "required field malformed: operations is not a list" if {
	input.tool == "ensure_raw_table"
	not is_array(object.get(input.params, "operations", []))
}

# --- Rule 6: a pod restart only after a confirmed credential refresh and never during a repair begin step

hard_deny contains "restart_pods needs a confirmed credential refresh newer than the pod" if {
	input.tool == "restart_pods"
	not env_gate_exempt
	object.get(input.params, "secret_refresh_confirmed", false) != true
}

hard_deny contains "restart_pods is not allowed while a repair begin step runs" if {
	input.tool == "restart_pods"
	input.params.repair_begin_running == true
}

# --- Rule 9: a resume only on a run that can continue ---------------------------------------------
# (state half, same facts, fail closed: a missing fact denies. The module's check at call time binds: it
# reads the manifest and the slot immediately before the start and refuses every state in which a start
# would do anything but continue the run. No production gate beyond rule 1: a resume truncates nothing
# and drops nothing.)

hard_deny contains "resume_pipeline needs a run that can continue in the facts (run_can_continue)" if {
	input.tool == "resume_pipeline"
	object.get(input.params, "run_can_continue", false) != true
}

# --- Remembered approvals: an approval a person gave for more than the one call --------------------
# A person who is asked may approve the call once, or for the rest of the workflow run, for the workflow
# on this environment, or for the environment. Maestro keeps the wider choices as rows and passes the live
# rows for the tool as input.grants when it asks first. A row covers a call only while everything an
# approval is checked for still holds for it: the same tool, the same environment, the same code, a giver
# who is still on the approver list (the environment's group where rules 2 and 4 ask for it), a life that
# has not ended. One key of the data turns remembered approvals on for an environment and fails closed:
# envs.<env>.remember_approvals (a missing key is off, and every question offers the one call). On such an
# environment a question offers every choice for every tool. tools.<tool>.remember narrows that for one tool
# by naming its widest choice, down to "once"; a value that is not a choice reads as "once". Lowering either
# key stops the rows that no longer fit from matching; nothing is deleted.

scope_rank := {"once": 0, "run": 1, "workflow": 2, "cluster": 3}

remembering if {
	env != null
	object.get(env, "remember_approvals", false) == true
}

tool_entry := object.get(object.get(data.cdc, "tools", {}), object.get(input, "tool", ""), {})

ceiling := c if {
	remembering
	c := object.get(tool_entry, "remember", "cluster")
	c in object.keys(scope_rank)
} else := "once"

max_ttl_hours := object.get(tool_entry, "max_ttl_hours", 24)

# The choices a question about this call may offer, narrowest first.
offer := [s | some s in ["once", "run", "workflow", "cluster"]; scope_rank[s] <= scope_rank[ceiling]]

group_tools := slot_drop_tools | {"start_bootstrap"}

group_needed if {
	input.tool in group_tools
	production_env
	not env_gate_exempt
}

giver_permitted(person) if {
	tenant != null
	person in approvers
	not group_needed
}

giver_permitted(person) if {
	tenant != null
	person in approvers
	group_needed
	person in object.get(env, "approvers", [])
}

scope_holds(g) if g.scope == "cluster"

scope_holds(g) if {
	g.scope == "workflow"
	g.workflow != ""
	g.workflow == input.workflow
}

scope_holds(g) if {
	g.scope == "run"
	g.run_workflow_id != ""
	g.run_workflow_id == input.run_scope.workflow_id
	g.run_run_id == input.run_scope.run_id
}

covering contains g if {
	remembering
	some g in object.get(input, "grants", [])
	g.tool == input.tool
	g.cluster == env_name
	g.code_hash == input.code_hash
	scope_rank[g.scope] >= 1
	scope_rank[g.scope] <= scope_rank[ceiling]
	scope_holds(g)
	well_formed_time(g.expires_at)
	well_formed_time(input.now)
	time.parse_rfc3339_ns(g.expires_at) > time.parse_rfc3339_ns(input.now)
	giver_permitted(g.granted_by)
}

# The narrowest covering row is the one the call runs on; among equals, the lowest id.
ranked := sort([[scope_rank[g.scope], g.id] | some g in covering])

chosen := g if {
	count(ranked) > 0
	some g in covering
	scope_rank[g.scope] == ranked[0][0]
	g.id == ranked[0][1]
}

# --- The answer -----------------------------------------------------------------------------------

default answer := "ask"

answer := "refuse" if count(refusals) > 0

answer := "allow" if {
	count(refusals) == 0
	input.approval
	count(approval_deny) == 0
}

answer := "refuse" if {
	count(refusals) == 0
	input.approval
	count(approval_deny) > 0
}

answer := "allow" if {
	count(refusals) == 0
	not input.approval
	count(covering) > 0
}

# With an approval in the input the reasons are every refusal, as before. Asked first, a hard refusal
# is reported alone: "no approval" would only hide why the call cannot run.
reasons := sort(deny_reason) if {
	input.approval
} else := sort(refusals) if {
	count(refusals) > 0
} else := [] if {
	answer == "allow"
} else := sort(deny_reason)

decision := d if {
	answer == "allow"
	not input.approval
	d := {
		"allow": true,
		"answer": "allow",
		"deny_reasons": [],
		"grant": {
			"layer": "remembered",
			"id": chosen.id,
			"scope": chosen.scope,
			"granted_by": chosen.granted_by,
			"granted_at": object.get(chosen, "granted_at", ""),
			"expires_at": chosen.expires_at,
		},
	}
} else := d if {
	answer == "ask"
	d := {
		"allow": false,
		"answer": "ask",
		"deny_reasons": reasons,
		"offer": offer,
		"cluster": object.get(object.get(input, "params", {}), "env", ""),
		"max_ttl_hours": max_ttl_hours,
	}
} else := {
	"allow": allow,
	"answer": answer,
	"deny_reasons": reasons,
}
