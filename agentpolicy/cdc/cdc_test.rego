# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

package maestro.cdc_test

import rego.v1

import data.maestro.cdc

cdc_data := {
	"tenants": {"cdc-ops": {
		"tools": ["prepare_source", "start_repair", "start_bootstrap", "resume_pipeline", "stop_pipeline", "drop_slot_remnant", "ensure_raw_table", "restart_pods"],
		"envs": ["test-rig", "uat-a", "prod-a"],
		"approvers": ["jdoe"],
	}},
	"envs": {
		"test-rig": {"catalog": "cat-dev", "schema": "rig_schema", "production": false, "kind": "test-rig", "repair_armed": true, "allow_all": true, "approvers": ["jdoe"]},
		"uat-a": {"catalog": "cat-dev", "schema": "uat_schema", "production": false, "kind": "cnpg", "repair_armed": false, "approvers": ["jdoe"], "business_hours": {"tz": "UTC", "start": 8, "end": 18}},
		"prod-a": {"catalog": "cat-prod", "schema": "prod_schema", "production": true, "kind": "cnpg", "repair_armed": true, "approvers": ["oncall"], "business_hours": {"tz": "UTC", "start": 8, "end": 18}},
		"other": {"catalog": "cat-x", "schema": "x", "production": false, "kind": "cnpg", "repair_armed": true, "approvers": ["jdoe"]},
	},
	"ddl_allowlist": ["create_table_if_not_exists", "add_columns"],
}

good := {
	"tenant": "cdc-ops",
	"agent_label": "cdc_recovery",
	"tool": "start_repair",
	"code": "start_repair()",
	"code_hash": "sha256:abc",
	"params": {"env": "test-rig", "schema": "rig_schema", "operations": ["create_table_if_not_exists", "add_columns"], "stopped_run_present": true, "repair_pending": false, "wal_status": "reserved", "manager_running": false},
	"approval": {"approver": "jdoe", "approved_at": "2026-10-28T10:00:00Z", "code_hash": "sha256:abc", "expires_at": "2026-10-28T10:30:00Z"},
	"now": "2026-10-28T10:10:00Z",
	"started_by": "operator",
}

with_tool(tool) := object.union(good, {"tool": tool, "code": concat("", [tool, "()"])})

with_env(obj, env) := object.union(obj, {"params": object.union(obj.params, {"env": env})})

test_allow_repair_on_rig if {
	cdc.allow with input as good with data.cdc as cdc_data
}

test_allow_every_rig_tool if {
	every tool in ["prepare_source", "start_repair", "start_bootstrap", "stop_pipeline", "drop_slot_remnant", "ensure_raw_table"] {
		cdc.allow with input as with_tool(tool) with data.cdc as cdc_data
	}
}

test_deny_unknown_tenant if {
	bad := object.union(good, {"tenant": "someone"})
	not cdc.allow with input as bad with data.cdc as cdc_data
	"tenant not enrolled in cdc-ops" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_env_not_in_tenant_list if {
	bad := with_env(good, "other")
	not cdc.allow with input as bad with data.cdc as cdc_data
	"environment is not in the tenant's list" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_unknown_env if {
	bad := with_env(good, "nowhere")
	"environment is unknown" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_missing_env if {
	bad := json.remove(good, ["/params/env"])
	"required field missing: env" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_hash_mismatch_even_on_rig if {
	bad := json.patch(good, [{"op": "replace", "path": "/approval/code_hash", "value": "sha256:other"}])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"approval does not match this code" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_expired_even_on_rig if {
	bad := json.patch(good, [{"op": "replace", "path": "/now", "value": "2026-10-28T11:00:00Z"}])
	"approval expired" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# The expiry instant itself is past the approval's life; the second before it is not.
test_deny_expired_at_the_expiry_instant if {
	at := json.patch(good, [{"op": "replace", "path": "/now", "value": "2026-10-28T10:30:00Z"}])
	not cdc.allow with input as at with data.cdc as cdc_data
	"approval expired" in cdc.deny_reason with input as at with data.cdc as cdc_data
	before := json.patch(good, [{"op": "replace", "path": "/now", "value": "2026-10-28T10:29:59Z"}])
	cdc.allow with input as before with data.cdc as cdc_data
}

test_deny_no_approval if {
	bad := json.remove(good, ["/approval"])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"no approval" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_missing_code_hash if {
	bad := json.remove(good, ["/code_hash"])
	not cdc.allow with input as bad with data.cdc as cdc_data
}

test_deny_approver_not_permitted if {
	bad := json.patch(good, [{"op": "replace", "path": "/approval/approver", "value": "mallory"}])
	"approver not permitted" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_repair_not_armed if {
	bad := with_env(good, "uat-a")
	not cdc.allow with input as bad with data.cdc as cdc_data
	"repair is not armed on this environment" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_allow_prepare_source_on_uat if {
	cdc.allow with input as with_env(with_tool("prepare_source"), "uat-a") with data.cdc as cdc_data
}

test_deny_bootstrap_prod_wrong_group if {
	bad := with_env(with_tool("start_bootstrap"), "prod-a")
	not cdc.allow with input as bad with data.cdc as cdc_data
	"start_bootstrap on a production environment needs an approver from the environment's group" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

prod_bootstrap := json.patch(with_env(with_tool("start_bootstrap"), "prod-a"), [{"op": "replace", "path": "/approval/approver", "value": "oncall"}])

test_allow_bootstrap_prod_in_hours if {
	cdc.allow with input as prod_bootstrap with data.cdc as cdc_data
}

test_deny_bootstrap_prod_outside_hours if {
	bad := json.patch(prod_bootstrap, [{"op": "replace", "path": "/now", "value": "2026-10-28T03:00:00Z"}, {"op": "replace", "path": "/approval/expires_at", "value": "2026-10-28T03:30:00Z"}])
	"start_bootstrap on a production environment is outside business hours" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_bootstrap_prod_weekend if {
	bad := json.patch(prod_bootstrap, [{"op": "replace", "path": "/now", "value": "2026-10-31T10:10:00Z"}, {"op": "replace", "path": "/approval/expires_at", "value": "2026-10-31T10:30:00Z"}])
	"start_bootstrap on a production environment is outside business hours" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# --- rule 4: a slot drop on production needs the environment's approver group, at any hour ----------

prod_drop := json.patch(with_facts(with_env(with_tool("drop_slot_remnant"), "prod-a"), {"wal_status": "lost", "manager_running": false}), [{"op": "replace", "path": "/approval/approver", "value": "oncall"}])

prod_stop := json.patch(with_env(with_tool("stop_pipeline"), "prod-a"), [{"op": "replace", "path": "/approval/approver", "value": "oncall"}])

# the environment entry without its own approver group: the tenant's approver passes the general rule,
# so only rule 4 stands between that approver and the drop
prod_without_group := json.remove(cdc_data, ["/envs/prod-a/approvers"])

test_allow_drop_slot_on_prod_with_env_group if {
	cdc.allow with input as prod_drop with data.cdc as cdc_data
}

test_allow_drop_slot_on_prod_outside_hours if {
	night := json.patch(prod_drop, [{"op": "replace", "path": "/now", "value": "2026-10-31T03:00:00Z"}, {"op": "replace", "path": "/approval/expires_at", "value": "2026-10-31T03:30:00Z"}])
	cdc.allow with input as night with data.cdc as cdc_data
}

test_deny_drop_slot_on_prod_without_env_group if {
	bad := json.patch(prod_drop, [{"op": "replace", "path": "/approval/approver", "value": "jdoe"}])
	d := cdc.decision with input as bad with data.cdc as prod_without_group
	d.deny_reasons == ["drop_slot_remnant on a production environment needs an approver from the environment's group"]
}

test_allow_stop_pipeline_on_prod_with_env_group if {
	cdc.allow with input as prod_stop with data.cdc as cdc_data
}

test_deny_stop_pipeline_on_prod_without_env_group if {
	bad := json.patch(prod_stop, [{"op": "replace", "path": "/approval/approver", "value": "jdoe"}])
	d := cdc.decision with input as bad with data.cdc as prod_without_group
	d.deny_reasons == ["stop_pipeline on a production environment needs an approver from the environment's group"]
}

test_allow_stop_pipeline_on_uat if {
	cdc.allow with input as with_env(with_tool("stop_pipeline"), "uat-a") with data.cdc as cdc_data
}

test_deny_ddl_wrong_schema if {
	bad := object.union(with_tool("ensure_raw_table"), {"params": {"env": "test-rig", "schema": "someone_elses", "operations": ["add_columns"]}})
	"ensure_raw_table targets a schema that is not the environment's raw schema" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_ddl_operation_not_allowed if {
	bad := object.union(with_tool("ensure_raw_table"), {"params": {"env": "test-rig", "schema": "rig_schema", "operations": ["drop_table"]}})
	"ensure_raw_table operation is not in the DDL allowlist" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_allow_ddl_on_own_schema if {
	cdc.allow with input as with_tool("ensure_raw_table") with data.cdc as cdc_data
}

test_deny_restart_pods_without_refresh if {
	bad := object.union(with_env(with_tool("restart_pods"), "uat-a"), {"params": {"env": "uat-a", "secret_refresh_confirmed": false}})
	"restart_pods needs a confirmed credential refresh newer than the pod" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_restart_pods_during_repair_begin if {
	bad := object.union(with_tool("restart_pods"), {"params": {"env": "test-rig", "secret_refresh_confirmed": true, "repair_begin_running": true}})
	"restart_pods is not allowed while a repair begin step runs" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_decision_shape if {
	d := cdc.decision with input as good with data.cdc as cdc_data
	d.allow == true
	count(d.deny_reasons) == 0
}

# --- a key or a fact a rule needs is missing: the rule denies (an undefined comparison must not allow) --

test_deny_repair_when_env_does_not_say_armed if {
	data_without := json.remove(cdc_data, ["/envs/prod-a/repair_armed"])
	bad := json.patch(with_env(good, "prod-a"), [{"op": "replace", "path": "/approval/approver", "value": "oncall"}])
	"repair is not armed on this environment" in cdc.deny_reason with input as bad with data.cdc as data_without
}

test_env_that_does_not_say_production_is_production if {
	data_without := json.remove(cdc_data, ["/envs/uat-a/production"])
	night := json.patch(with_env(with_tool("start_bootstrap"), "uat-a"), [{"op": "replace", "path": "/now", "value": "2026-10-28T03:00:00Z"}, {"op": "replace", "path": "/approval/expires_at", "value": "2026-10-28T03:30:00Z"}])
	"start_bootstrap on a production environment is outside business hours" in cdc.deny_reason with input as night with data.cdc as data_without
	cdc.allow with input as night with data.cdc as cdc_data
}

test_deny_ddl_when_env_has_no_schema if {
	data_without := json.remove(cdc_data, ["/envs/test-rig/schema"])
	"the environment has no raw schema in the policy data" in cdc.deny_reason with input as with_tool("ensure_raw_table") with data.cdc as data_without
}

test_deny_restart_pods_when_refresh_fact_missing if {
	bad := with_env(with_tool("restart_pods"), "uat-a")
	not bad.params.secret_refresh_confirmed
	"restart_pods needs a confirmed credential refresh newer than the pod" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# --- rules 3b and 4b: the state half from the facts the program passes (fail closed) ------------------

with_facts(obj, facts) := object.union(obj, {"params": object.union(obj.params, facts)})

test_deny_repair_without_repairable_fact if {
	bad := with_facts(good, {"stopped_run_present": false, "repair_pending": false})
	"start_repair without a repairable record in the facts (stopped_run_present or repair_pending)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_allow_repair_with_pending_manifest if {
	ok := with_facts(good, {"stopped_run_present": false, "repair_pending": true})
	cdc.allow with input as ok with data.cdc as cdc_data
}

test_deny_repair_when_facts_missing if {
	bad := json.remove(good, ["/params/stopped_run_present", "/params/repair_pending"])
	"start_repair without a repairable record in the facts (stopped_run_present or repair_pending)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_remnant_when_slot_attended if {
	bad := with_facts(with_tool("drop_slot_remnant"), {"wal_status": "reserved", "manager_running": true})
	"drop_slot_remnant needs a lost or unattended slot in the facts (wal_status lost, or manager_running false)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_allow_remnant_when_wal_lost if {
	ok := with_facts(with_tool("drop_slot_remnant"), {"wal_status": "lost", "manager_running": true})
	cdc.allow with input as ok with data.cdc as cdc_data
}

test_deny_remnant_when_facts_missing if {
	bad := json.remove(with_tool("drop_slot_remnant"), ["/params/wal_status", "/params/manager_running"])
	"drop_slot_remnant needs a lost or unattended slot in the facts (wal_status lost, or manager_running false)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# --- rules 9 and 4c: a run that can continue is resumed, never torn down ---------------------------

resume := with_facts(with_tool("resume_pipeline"), {"run_can_continue": true, "stopped_run_present": false})

test_allow_resume_on_a_run_that_can_continue if {
	cdc.allow with input as resume with data.cdc as cdc_data
}

test_deny_resume_when_fact_false if {
	bad := with_facts(resume, {"run_can_continue": false})
	not cdc.allow with input as bad with data.cdc as cdc_data
	"resume_pipeline needs a run that can continue in the facts (run_can_continue)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_resume_when_fact_missing if {
	bad := with_tool("resume_pipeline")
	not cdc.allow with input as bad with data.cdc as cdc_data
	"resume_pipeline needs a run that can continue in the facts (run_can_continue)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# A resume truncates nothing and drops nothing: on production it needs the approval of rule 1 (the
# environment's approvers) and no business hours.
test_allow_resume_prod_outside_hours if {
	ok := json.patch(with_env(resume, "prod-a"), [
		{"op": "replace", "path": "/approval/approver", "value": "oncall"},
		{"op": "replace", "path": "/now", "value": "2026-10-31T03:00:00Z"},
		{"op": "replace", "path": "/approval/expires_at", "value": "2026-10-31T03:30:00Z"},
	])
	cdc.allow with input as ok with data.cdc as cdc_data
}

test_deny_resume_prod_approver_outside_group if {
	bad := with_env(resume, "prod-a")
	"approver not permitted" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_teardown_on_a_run_that_can_continue if {
	every tool in ["stop_pipeline", "drop_slot_remnant"] {
		bad := with_facts(with_tool(tool), {"run_can_continue": true})
		not cdc.allow with input as bad with data.cdc as cdc_data
		sprintf("%s on a run that can continue (run_can_continue in the facts): resume it instead", [tool]) in cdc.deny_reason with input as bad with data.cdc as cdc_data
	}
}

test_allow_teardown_when_the_run_cannot_continue if {
	every tool in ["stop_pipeline", "drop_slot_remnant"] {
		ok := with_facts(with_tool(tool), {"run_can_continue": false, "wal_status": "lost"})
		cdc.allow with input as ok with data.cdc as cdc_data
	}
}

# --- missing policy data refuses (an undefined document is not an empty deny set) ------------------

# --- rule 4d: a teardown of a pipeline whose manager runs only when a source TRUNCATE blocks it -----

test_deny_teardown_of_a_live_pipeline if {
	bad := with_facts(with_tool("stop_pipeline"), {"manager_running": true, "run_can_continue": false})
	not cdc.allow with input as bad with data.cdc as cdc_data
	"stop_pipeline needs no running manager in the facts (manager_running false), or a stream blocked by a source TRUNCATE (stream_blocked)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_allow_teardown_of_a_pipeline_a_truncate_blocks if {
	ok := with_facts(with_tool("stop_pipeline"), {"manager_running": true, "run_can_continue": false, "stream_blocked": "source_truncate"})
	cdc.allow with input as ok with data.cdc as cdc_data
}

test_deny_teardown_when_the_block_is_another_reason if {
	bad := with_facts(with_tool("stop_pipeline"), {"manager_running": true, "run_can_continue": false, "stream_blocked": "something_else"})
	not cdc.allow with input as bad with data.cdc as cdc_data
}

test_deny_teardown_when_manager_fact_missing if {
	bad := json.remove(with_tool("stop_pipeline"), ["/params/manager_running"])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"stop_pipeline needs no running manager in the facts (manager_running false), or a stream blocked by a source TRUNCATE (stream_blocked)" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_truncate_block_does_not_open_the_remnant_drop if {
	bad := with_facts(with_tool("drop_slot_remnant"), {"manager_running": true, "wal_status": "reserved", "stream_blocked": "source_truncate"})
	not cdc.allow with input as bad with data.cdc as cdc_data
}

test_truncate_block_keeps_the_production_approver_rule if {
	bad := with_env(with_facts(with_tool("stop_pipeline"), {"manager_running": true, "stream_blocked": "source_truncate"}), "prod-a")
	"stop_pipeline on a production environment needs an approver from the environment's group" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_when_policy_data_absent if {
	not cdc.allow with input as good with data.cdc as {}
	"policy data missing: data.cdc.tenants" in cdc.deny_reason with input as good with data.cdc as {}
	"policy data missing: data.cdc.envs" in cdc.deny_reason with input as good with data.cdc as {}
}

test_deny_when_tenants_absent if {
	partial := object.remove(cdc_data, ["tenants"])
	not cdc.allow with input as good with data.cdc as partial
	"policy data missing: data.cdc.tenants" in cdc.deny_reason with input as good with data.cdc as partial
}

test_deny_ddl_without_allowlist if {
	partial := object.remove(cdc_data, ["ddl_allowlist"])
	ddl := with_tool("ensure_raw_table")
	cdc.allow with input as ddl with data.cdc as cdc_data
	not cdc.allow with input as ddl with data.cdc as partial
	"policy data missing: data.cdc.ddl_allowlist" in cdc.deny_reason with input as ddl with data.cdc as partial
}

# --- policy data and facts of the wrong shape refuse ---------------------------------------------

test_deny_tenants_not_an_object if {
	bad_data := object.union(cdc_data, {"tenants": []})
	bad := json.patch(good, [{"op": "replace", "path": "/approval/approver", "value": "nobody"}])
	not cdc.allow with input as bad with data.cdc as bad_data
	"policy data malformed: data.cdc.tenants is not an object" in cdc.deny_reason with input as bad with data.cdc as bad_data
}

test_deny_envs_not_an_object if {
	bad_data := object.union(cdc_data, {"envs": []})
	not cdc.allow with input as good with data.cdc as bad_data
	"policy data malformed: data.cdc.envs is not an object" in cdc.deny_reason with input as good with data.cdc as bad_data
}

# A scalar, null and false where the object belongs refuse like the list does. false is the case a bare
# reference in the rule body would let through.
test_deny_tenants_scalar_null_or_false if {
	every value in [7, "x", null, false] {
		bad_data := object.union(cdc_data, {"tenants": value})
		d := cdc.decision with input as good with data.cdc as bad_data
		d.allow == false
		d.answer == "refuse"
		"policy data malformed: data.cdc.tenants is not an object" in d.deny_reasons
	}
}

test_deny_envs_scalar_null_or_false if {
	call := with_tool("prepare_source")
	cdc.allow with input as call with data.cdc as cdc_data
	every value in [7, "x", null, false] {
		bad_data := object.union(cdc_data, {"envs": value})
		d := cdc.decision with input as call with data.cdc as bad_data
		d.allow == false
		d.answer == "refuse"
		"policy data malformed: data.cdc.envs is not an object" in d.deny_reasons
	}
}

test_deny_tenant_entry_not_an_object if {
	bad_data := json.patch(cdc_data, [{"op": "replace", "path": "/tenants/cdc-ops", "value": "x"}])
	not cdc.allow with input as good with data.cdc as bad_data
	"policy data malformed: the tenant's entry is not an object" in cdc.deny_reason with input as good with data.cdc as bad_data
}

test_deny_env_entry_not_an_object if {
	bad_data := json.patch(cdc_data, [{"op": "replace", "path": "/envs/prod-a", "value": "x"}])
	bad := with_env(good, "prod-a")
	not cdc.allow with input as bad with data.cdc as bad_data
	"policy data malformed: the environment's entry is not an object" in cdc.deny_reason with input as bad with data.cdc as bad_data
}

test_deny_missing_tenant if {
	bad := json.remove(good, ["/tenant"])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"required field missing: tenant" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_tenant_not_a_string if {
	bad := object.union(good, {"tenant": 7})
	not cdc.allow with input as bad with data.cdc as cdc_data
	"required field malformed: tenant is not a string" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# A key the data does not carry is never permission: no tool list reviews no tool, no environment list
# holds no environment, no approver list permits nobody.

test_deny_tenant_without_tools if {
	bad_data := json.remove(cdc_data, ["/tenants/cdc-ops/tools"])
	not cdc.allow with input as good with data.cdc as bad_data
	"tool is not a reviewed cdc operation" in cdc.deny_reason with input as good with data.cdc as bad_data
}

test_deny_tenant_without_envs if {
	bad_data := json.remove(cdc_data, ["/tenants/cdc-ops/envs"])
	not cdc.allow with input as good with data.cdc as bad_data
	"environment is not in the tenant's list" in cdc.deny_reason with input as good with data.cdc as bad_data
}

test_deny_no_approvers_anywhere if {
	bad_data := json.remove(cdc_data, ["/tenants/cdc-ops/approvers", "/envs/test-rig/approvers"])
	not cdc.allow with input as good with data.cdc as bad_data
	"approver not permitted" in cdc.deny_reason with input as good with data.cdc as bad_data
}

test_deny_approval_without_approver if {
	bad := json.remove(good, ["/approval/approver"])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"approval has no approver" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

test_deny_operations_not_a_list if {
	bad := json.patch(with_tool("ensure_raw_table"), [{"op": "replace", "path": "/params/operations", "value": "drop_table"}])
	not cdc.allow with input as bad with data.cdc as cdc_data
	"required field malformed: operations is not a list" in cdc.deny_reason with input as bad with data.cdc as cdc_data
}

# Smoke tests against the shipped example document (../data.json, loaded by `opa test` as the data
# root): no `with data.cdc` override, so a broken or drifted example fails `opa test` on this
# directory in seconds, and the Go test of this package in CI. The cases above carry their own fixture.
example_input := {
	"tenant": "default",
	"tool": "mark",
	"code_hash": "sha256:feed",
	"params": {"env": "test-rig"},
	"now": "2026-10-28T10:10:00Z",
	"approval": {
		"approver": "anonymous",
		"approved_at": "2026-10-28T10:09:00Z",
		"code_hash": "sha256:feed",
		"expires_at": "2026-10-28T10:20:00Z",
	},
}

test_example_data_allows_marker_on_rig if {
	cdc.allow with input as example_input
}

test_example_data_denies_unreviewed_tool if {
	bad := object.union(example_input, {"tool": "drop_everything"})
	not cdc.allow with input as bad
	"tool is not a reviewed cdc operation" in cdc.deny_reason with input as bad
}

test_example_data_denies_env_outside_tenant_list if {
	bad := object.union(example_input, {"params": {"env": "example-uat"}})
	not cdc.allow with input as bad
	"environment is not in the tenant's list" in cdc.deny_reason with input as bad
}

test_example_data_denies_empty_input if {
	not cdc.allow with input as {}
}

# --- Asked first, and remembered approvals ---------------------------------------------------------

mem_data := object.union(cdc_data, {
	"envs": object.union(cdc_data.envs, {
		"test-rig": object.union(cdc_data.envs["test-rig"], {"remember_approvals": true}),
		"prod-a": object.union(cdc_data.envs["prod-a"], {"remember_approvals": true}),
	}),
	"tools": {
		"start_repair": {"remember": "cluster", "max_ttl_hours": 48},
		"resume_pipeline": {"remember": "workflow"},
		"drop_slot_remnant": {"remember": "cluster"},
	},
})

# The call before any person is asked: no approval, the program and the run it belongs to.
first := object.union(object.remove(good, ["approval"]), {
	"workflow": "cdc_recovery",
	"run_scope": {"workflow_id": "wf-1", "run_id": "run-1"},
})

row := {
	"id": "41", "scope": "cluster", "tool": "start_repair", "cluster": "test-rig",
	"workflow": "cdc_recovery", "run_workflow_id": "wf-1", "run_run_id": "run-1",
	"code_hash": "sha256:abc", "granted_by": "jdoe",
	"granted_at": "2026-10-28T09:00:00Z", "expires_at": "2026-10-29T09:00:00Z",
}

with_rows(rows) := object.union(first, {"grants": rows})

test_first_without_a_row_asks if {
	d := cdc.decision with input as first with data.cdc as mem_data
	d.answer == "ask"
	d.allow == false
	d.deny_reasons == ["no approval"]
	d.offer == ["once", "run", "workflow", "cluster"]
	d.cluster == "test-rig"
	d.max_ttl_hours == 48
}

test_first_offers_up_to_the_tool_ceiling if {
	call := object.union(first, {
		"tool": "resume_pipeline", "code": "resume_pipeline()",
		"params": object.union(first.params, {"run_can_continue": true}),
	})
	d := cdc.decision with input as call with data.cdc as mem_data
	d.answer == "ask"
	d.offer == ["once", "run", "workflow"]
	d.max_ttl_hours == 24
}

test_first_offers_every_choice_for_a_tool_without_an_entry if {
	d := cdc.decision with input as object.union(first, {"tool": "stop_pipeline", "code": "stop_pipeline()"}) with data.cdc as mem_data
	d.answer == "ask"
	d.offer == ["once", "run", "workflow", "cluster"]
	d.max_ttl_hours == 24
}

test_first_offers_every_choice_without_a_tools_section if {
	d := cdc.decision with input as first with data.cdc as object.remove(mem_data, ["tools"])
	d.answer == "ask"
	d.offer == ["once", "run", "workflow", "cluster"]
}

test_first_offers_once_for_a_tool_the_data_narrows_to_once if {
	narrowed := object.union(mem_data, {"tools": {"stop_pipeline": {"remember": "once"}}})
	d := cdc.decision with input as object.union(first, {"tool": "stop_pipeline", "code": "stop_pipeline()"}) with data.cdc as narrowed
	d.answer == "ask"
	d.offer == ["once"]
}

test_first_offers_once_for_a_ceiling_that_is_not_a_choice if {
	odd := object.union(mem_data, {"tools": {"start_repair": {"remember": "forever"}}})
	d := cdc.decision with input as with_rows([row]) with data.cdc as odd
	d.answer == "ask"
	d.offer == ["once"]
}

test_first_offers_once_where_remembering_is_off if {
	d := cdc.decision with input as first with data.cdc as object.union(cdc_data, {"tools": mem_data.tools})
	d.answer == "ask"
	d.offer == ["once"]
}

test_first_hard_refusal_asks_nobody if {
	bad := object.union(first, {"params": object.union(first.params, {"stopped_run_present": false})})
	d := cdc.decision with input as bad with data.cdc as mem_data
	d.answer == "refuse"
	d.allow == false
	d.deny_reasons == ["start_repair without a repairable record in the facts (stopped_run_present or repair_pending)"]
}

test_hard_refusal_wins_over_a_row if {
	bad := object.union(with_rows([row]), {"params": object.union(first.params, {"stopped_run_present": false})})
	d := cdc.decision with input as bad with data.cdc as mem_data
	d.answer == "refuse"
}

test_cluster_row_allows if {
	d := cdc.decision with input as with_rows([row]) with data.cdc as mem_data
	d.answer == "allow"
	d.allow == true
	d.deny_reasons == []
	d.grant == {"layer": "remembered", "id": "41", "scope": "cluster", "granted_by": "jdoe", "granted_at": "2026-10-28T09:00:00Z", "expires_at": "2026-10-29T09:00:00Z"}
}

test_row_for_another_tool_env_or_code_asks if {
	every change in [{"tool": "resume_pipeline"}, {"cluster": "uat-a"}, {"code_hash": "sha256:other"}] {
		d := cdc.decision with input as with_rows([object.union(row, change)]) with data.cdc as mem_data
		d.answer == "ask"
	}
}

test_workflow_row_holds_for_its_workflow_only if {
	wf := object.union(row, {"scope": "workflow"})
	d := cdc.decision with input as with_rows([wf]) with data.cdc as mem_data
	d.answer == "allow"
	d.grant.scope == "workflow"
	other := cdc.decision with input as object.union(with_rows([wf]), {"workflow": "cdc_other"}) with data.cdc as mem_data
	other.answer == "ask"
}

test_run_row_holds_for_its_run_only if {
	run := object.union(row, {"scope": "run"})
	d := cdc.decision with input as with_rows([run]) with data.cdc as mem_data
	d.answer == "allow"
	d.grant.scope == "run"
	other := cdc.decision with input as object.union(with_rows([run]), {"run_scope": {"workflow_id": "wf-1", "run_id": "run-2"}}) with data.cdc as mem_data
	other.answer == "ask"
}

test_expired_row_asks if {
	d := cdc.decision with input as with_rows([object.union(row, {"expires_at": "2026-10-28T10:00:00Z"})]) with data.cdc as mem_data
	d.answer == "ask"
}

test_row_of_a_giver_off_the_list_asks if {
	d := cdc.decision with input as with_rows([object.union(row, {"granted_by": "stranger"})]) with data.cdc as mem_data
	d.answer == "ask"
}

test_row_wider_than_the_ceiling_asks if {
	lowered := object.union(mem_data, {"tools": {"start_repair": {"remember": "run"}}})
	d := cdc.decision with input as with_rows([row]) with data.cdc as lowered
	d.answer == "ask"
	d.offer == ["once", "run"]
}

test_rows_are_ignored_where_remembering_is_off if {
	d := cdc.decision with input as with_rows([row]) with data.cdc as object.union(cdc_data, {"tools": mem_data.tools})
	d.answer == "ask"
}

test_the_narrowest_row_is_the_one_named if {
	rows := [row, object.union(row, {"id": "52", "scope": "run"}), object.union(row, {"id": "47", "scope": "workflow"})]
	d := cdc.decision with input as with_rows(rows) with data.cdc as mem_data
	d.answer == "allow"
	d.grant.id == "52"
}

test_production_slot_drop_row_needs_the_environment_group if {
	call := object.union(first, {
		"tool": "drop_slot_remnant", "code": "drop_slot_remnant()",
		"params": object.union(first.params, {"env": "prod-a", "wal_status": "lost", "run_can_continue": false}),
	})
	prod_row := object.union(row, {"tool": "drop_slot_remnant", "cluster": "prod-a", "granted_by": "oncall"})
	with_group := object.union(mem_data, {"tenants": {"cdc-ops": object.union(mem_data.tenants["cdc-ops"], {"approvers": ["jdoe", "oncall"]})}})
	d := cdc.decision with input as object.union(call, {"grants": [prod_row]}) with data.cdc as with_group
	d.answer == "allow"
	outsider := cdc.decision with input as object.union(call, {"grants": [object.union(prod_row, {"granted_by": "jdoe"})]}) with data.cdc as with_group
	outsider.answer == "ask"
}

test_with_an_approval_the_answer_is_allow_or_refuse if {
	ok := cdc.decision with input as good with data.cdc as mem_data
	ok.answer == "allow"
	ok.allow == true
	bad := cdc.decision with input as object.union(good, {"approval": object.union(good.approval, {"approver": "stranger"})}) with data.cdc as mem_data
	bad.answer == "refuse"
	bad.deny_reasons == ["approver not permitted"]
}

# A rule that an environment's own rules add to deny_reason still refuses, with an approval and without one.
test_a_reason_added_to_deny_reason_refuses if {
	extra := {"override: this tool is refused here"}
	with_approval := cdc.decision with input as good with data.cdc as mem_data with cdc.deny_reason as extra
	with_approval.allow == false
	with_approval.answer == "refuse"
	asked_first := cdc.decision with input as with_rows([row]) with data.cdc as mem_data with cdc.deny_reason as extra
	asked_first.answer == "refuse"
	asked_first.deny_reasons == ["override: this tool is refused here"]
}

# A hard refusal is hard by its rule set, not by its text: one that words its reason as an approval rule
# does is not taken for that rule, so a remembered approval that covers the call does not lift it.
test_a_hard_refusal_worded_like_an_approval_rule_refuses if {
	same_text := {"no approval"}
	covered := cdc.decision with input as with_rows([row]) with data.cdc as mem_data
	covered.answer == "allow"
	d := cdc.decision with input as with_rows([row]) with data.cdc as mem_data with cdc.hard_deny as same_text
	d.answer == "refuse"
	d.allow == false
	d.deny_reasons == ["no approval"]
}
