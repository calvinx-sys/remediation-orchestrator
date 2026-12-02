// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func (m *Module) addDpuRecoveryBindings(dict scriptrt.StarDict) {
	dict["dpu_recovery_policy"] = scriptrt.MakeStarFn(
		"Build an operator-reviewed recovery policy. No state or health-source names are inferred. The reference must identify the approved site contract; this constructor does not grant approval or enable remediation. Example: nico.dpu_recovery_policy(contract_reference, host_ready_states, dpu_ready_states, health_source, required_probes, timeout, poll_interval, stable_for, max_health_age, dpu_down_states=down_states).",
		[]scriptrt.Param{
			{Name: "contract_reference", Doc: "Reference to the reviewed site recovery contract."},
			{Name: "host_ready_states", Doc: "Exact NICo Core host lifecycle states that permit completion."},
			{Name: "dpu_ready_states", Doc: "Exact NICo Core DPU lifecycle states that permit completion."},
			{Name: "health_source", Doc: "Required reporting source on each DPU."},
			{Name: "required_probes", Doc: "Probe IDs whose successes prove DPU networking and critical health."},
			{Name: "timeout", Doc: "Overall deadline, e.g. 30m; maximum 24h."},
			{Name: "poll_interval", Doc: "Interval between reads, e.g. 10s; minimum 1s."},
			{Name: "stable_for", Doc: "Required span of fresh healthy observations, e.g. 2m."},
			{Name: "max_health_age", Doc: "Maximum age and gap between healthy observations, e.g. 30s."},
			{Name: "dpu_down_states", Doc: "Approved down states; required for restart recovery.", Optional: true, Default: []string{}},
			{Name: "terminal_states", Doc: "Approved terminal lifecycle states that cause immediate escalation.", Optional: true, Default: []string{}},
			{Name: "max_read_failures", Doc: "Consecutive read-failure budget, from 1 to 10.", Optional: true, Default: 3},
		},
		[]scriptrt.Return{{Name: "policy", Doc: "DpuRecoveryPolicy to pass to wait_for_dpu_recovery."}},
		func(_ workflow.Context, reference string, hostReady, dpuReady []string, source string, probes []string,
			timeout, pollInterval, stableFor, maxHealthAge string, down, terminal []string, failures int,
		) (*DpuRecoveryPolicy, error) {
			p := &DpuRecoveryPolicy{
				ContractReference: reference, HostReadyStates: hostReady, DpuReadyStates: dpuReady,
				HealthSource: source, RequiredProbes: probes, DpuDownStates: down, TerminalStates: terminal, MaxReadFailures: failures,
			}
			for _, field := range []struct {
				name, value string
				dest        *time.Duration
			}{
				{"timeout", timeout, &p.Timeout},
				{"poll_interval", pollInterval, &p.PollInterval},
				{"stable_for", stableFor, &p.StableFor},
				{"max_health_age", maxHealthAge, &p.MaxHealthAge},
			} {
				duration, err := time.ParseDuration(field.value)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", field.name, err)
				}
				*field.dest = duration
			}
			if err := p.validate("firmware"); err != nil {
				return nil, err
			}
			return p, nil
		},
	)
	dict["wait_for_dpu_recovery"] = scriptrt.MakeStarFn(
		"Observe recovery without submitting power, reprovision, or rollback actions. Call immediately after the action within the same host-claim owner workflow. Requires NICo REST and site-bound admin gRPC, enabled remediation, an allocation-protected host, and an explicit reviewed policy. The host must be unassigned unless a restart passes the instance and tenant IDs confirmed to nico.dpu_power; every poll then requires that same instance and tenant, or an unassigned host if the instance was released. Restart requires an observed down/up sequence; firmware requires the complete host DPU set, pending firmware requests timestamped within the accepted Set receipt window then clearance, expected inventory, and fresh stable health. A result with recovered=False is an operator escalation; retain the claim and fail the caller workflow with result.reason and result.details. Only a recovered typed result may be passed to claim.complete_dpu_recovery. Example: result = nico.wait_for_dpu_recovery('hall', 'site-id', 'host-id', ['dpu-id'], incident_key, 'restart', policy).",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "Expected NICo site UUID; must match the configured site."},
			{Name: "host_machine_id", Doc: "Authoritative host machine ID."},
			{Name: "dpu_machine_ids", Doc: "One DPU for restart; every attached DPU for firmware."},
			{Name: "incident_key", Doc: "Stable incident key matching the durable claim."},
			{Name: "action", Doc: "restart or firmware."},
			{Name: "policy", Doc: "Explicit policy from nico.dpu_recovery_policy."},
			{Name: "expected_versions", Doc: "Firmware component-name/version baseline required on every host DPU; empty for restart. Mixed baselines require operator handling.", Optional: true, Default: map[string]string{}},
			{Name: "firmware_request", Doc: "Accepted Set result for the same workflow run and incident, returned by nico.dpu_reprovision_set; required for firmware.", Optional: true, Default: (*DpuReprovisionResult)(nil)},
			{Name: "expected_instance_id", Doc: "Restart only: attached instance ID confirmed to nico.dpu_power.", Optional: true, Default: ""},
			{Name: "expected_tenant_id", Doc: "Restart only: owning tenant UUID confirmed to nico.dpu_power.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "result", Doc: "Typed recovery result with recovered, reason, and last-observation details."}},
		func(ctx workflow.Context, dataHall, siteID, hostID string, dpuIDs []string, incident, action string, policy *DpuRecoveryPolicy, versions map[string]string, request *DpuReprovisionResult, expectedInstanceID, expectedTenantID string) (*dpurecovery.Result, error) {
			return m.waitForDpuRecovery(ctx, DpuRecoveryArgs{
				DataHall: dataHall, SiteID: siteID, HostMachineID: hostID,
				DpuMachineIDs: dpuIDs, IncidentKey: incident, Action: action, Policy: policy, ExpectedVersions: versions, FirmwareRequest: request,
				ExpectedInstanceID: expectedInstanceID, ExpectedTenantID: expectedTenantID,
			})
		},
	)
}
