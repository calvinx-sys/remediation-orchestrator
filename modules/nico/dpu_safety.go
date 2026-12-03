// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"fmt"
	"strings"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// DpuMachine keeps the NICo identity and inventory fields needed to verify a
// remediation target before any disruptive DPU action is submitted.
type DpuMachine struct {
	ID                 string                        `json:"id"`
	SiteID             string                        `json:"siteId"`
	HostMachineID      string                        `json:"hostMachineId"`
	State              string                        `json:"state"`
	DpuAgentVersion    string                        `json:"dpuAgentVersion"`
	BMCInfo            *DpuBMCInfo                   `json:"bmcInfo"`
	SoftwareComponents []DpuMachineSoftwareComponent `json:"softwareComponents"`
}

func (d *DpuMachine) Attrs() scriptrt.StarDict {
	components := make([]*DpuMachineSoftwareComponent, len(d.SoftwareComponents))
	for i := range d.SoftwareComponents {
		components[i] = &d.SoftwareComponents[i]
	}
	return scriptrt.StarDict{
		"id":                  scriptrt.MakeStarValue("DPU machine ID", d.ID),
		"site_id":             scriptrt.MakeStarValue("NICo site ID", d.SiteID),
		"host_machine_id":     scriptrt.MakeStarValue("Attached host machine ID", d.HostMachineID),
		"state":               scriptrt.MakeStarValue("DPU lifecycle state", d.State),
		"dpu_agent_version":   scriptrt.MakeStarValue("DPU agent version", d.DpuAgentVersion),
		"bmc_info":            scriptrt.MakeStarValue("DPU BMC inventory", d.BMCInfo),
		"software_components": scriptrt.MakeStarValue("DPU software inventory", components),
	}
}

// DpuBMCInfo preserves both NICo BMC version fields so scripts can compare the
// observed firmware against the expected baseline after remediation.
type DpuBMCInfo struct {
	Version          string `json:"version"`
	FirmwareRevision string `json:"firmwareRevision"`
}

func (b *DpuBMCInfo) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"version":           scriptrt.MakeStarValue("BMC version", b.Version),
		"firmware_revision": scriptrt.MakeStarValue("BMC firmware revision", b.FirmwareRevision),
	}
}

// DpuMachineSoftwareComponent exposes NICo's component inventory to scripts so
// post-action checks can verify the installed software, not just API acceptance.
type DpuMachineSoftwareComponent struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	URL     string `json:"url"`
}

func (c *DpuMachineSoftwareComponent) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"name":    scriptrt.MakeStarValue("Component name", c.Name),
		"version": scriptrt.MakeStarValue("Component version", c.Version),
		"url":     scriptrt.MakeStarValue("Component download URL", c.URL),
	}
}

// GetDpuMachineArgs identifies one DPU and the NICo site containing it.
type GetDpuMachineArgs struct {
	DataHall     string `json:"data_hall"`
	DpuMachineID string `json:"dpu_machine_id"`
	SiteID       string `json:"site_id"`
}

// GetDpuMachineResult is the read-only DPU inventory response.
type GetDpuMachineResult struct {
	Success bool        `json:"success"`
	Cluster string      `json:"cluster"`
	Dpu     *DpuMachine `json:"dpu"`
}

func (r *GetDpuMachineResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the read succeeded", r.Success),
		"cluster": scriptrt.MakeStarValue("Source data hall", r.Cluster),
		"dpu":     scriptrt.MakeStarValue("DPU machine", r.Dpu),
	}
}

// DpuTargetRequest contains the identities that a remediation intends to affect.
// Expected instance and tenant IDs are required when a host is assigned.
type DpuTargetRequest struct {
	HostMachineID               string `json:"host_machine_id"`
	DpuMachineID                string `json:"dpu_machine_id"`
	SiteID                      string `json:"site_id,omitempty"`
	ExpectedInstanceID          string `json:"expected_instance_id,omitempty"`
	ExpectedTenantID            string `json:"expected_tenant_id,omitempty"`
	AcknowledgeAttachedInstance bool   `json:"acknowledge_attached_instance"`
}

func (args DpuReprovisionRestartArgs) dpuTargetRequest() DpuTargetRequest {
	return DpuTargetRequest{
		HostMachineID: args.MachineID, DpuMachineID: args.DpuMachineID, SiteID: args.SiteID,
		ExpectedInstanceID: args.ExpectedInstanceID, ExpectedTenantID: args.ExpectedTenantID,
		AcknowledgeAttachedInstance: args.AcknowledgeAttachedInstance,
	}
}

// DpuTarget is a pair of host and DPU records verified against NICo.
type DpuTarget struct {
	Host       *Machine    `json:"host"`
	Dpu        *DpuMachine `json:"dpu"`
	InstanceID string      `json:"instance_id,omitempty"`
	TenantID   string      `json:"tenant_id,omitempty"`
}

// ValidateDpuTargetArgs combines the target with the selected data hall.
type ValidateDpuTargetArgs struct {
	DataHall string `json:"data_hall"`
	DpuTargetRequest
}

// ValidateDpuTargetResult returns the identities verified by NICo.
type ValidateDpuTargetResult struct {
	Success bool       `json:"success"`
	Cluster string     `json:"cluster"`
	Target  *DpuTarget `json:"target"`
}

func (r *ValidateDpuTargetResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the target is eligible", r.Success),
		"cluster": scriptrt.MakeStarValue("Source data hall", r.Cluster),
		"target":  scriptrt.MakeStarValue("Verified host and DPU identities", r.Target),
	}
}

func (t *DpuTarget) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"host":        scriptrt.MakeStarValue("Host machine", t.Host),
		"dpu":         scriptrt.MakeStarValue("DPU machine", t.Dpu),
		"instance_id": scriptrt.MakeStarValue("Attached instance ID, if any", t.InstanceID),
		"tenant_id":   scriptrt.MakeStarValue("Owning tenant ID, if any", t.TenantID),
	}
}

func dpuSafetyError(message string) error {
	return temporal.NewNonRetryableApplicationError(message, "dpu_target_ineligible", nil)
}

func (a *activities) validateDpuTarget(ctx context.Context, restClient *client, req DpuTargetRequest) (*DpuTarget, error) {
	if !a.dpuRemediationEnabled {
		return nil, dpuSafetyError("DPU remediation is disabled")
	}
	if strings.TrimSpace(req.HostMachineID) == "" || strings.TrimSpace(req.DpuMachineID) == "" {
		return nil, dpuSafetyError("host_machine_id and dpu_machine_id are required")
	}
	if restClient == nil {
		return nil, dpuSafetyError("NICo REST client is required to validate the DPU target")
	}

	host, err := restClient.GetMachine(ctx, req.HostMachineID)
	if err != nil {
		return nil, fmt.Errorf("read host machine %q: %w", req.HostMachineID, err)
	}
	if host == nil || host.ID != req.HostMachineID || host.SiteID == "" {
		return nil, dpuSafetyError("NICo host identity or site is missing or mismatched")
	}
	if req.SiteID != "" && req.SiteID != host.SiteID {
		return nil, dpuSafetyError("requested site does not match the NICo host site")
	}

	dpu, err := restClient.GetDpuMachine(ctx, req.DpuMachineID, host.SiteID)
	if err != nil {
		return nil, fmt.Errorf("read DPU machine %q: %w", req.DpuMachineID, err)
	}
	if dpu == nil || dpu.ID != req.DpuMachineID || dpu.HostMachineID != host.ID || dpu.SiteID != host.SiteID {
		return nil, dpuSafetyError("NICo DPU identity, host relation, or site is mismatched")
	}

	instanceID, tenantID, err := hostInstanceIdentity(host)
	if err != nil {
		return nil, err
	}
	if instanceID != "" || tenantID != "" || host.Instance != nil {
		if instanceID == "" || tenantID == "" || !req.AcknowledgeAttachedInstance || req.ExpectedInstanceID != instanceID || req.ExpectedTenantID != tenantID {
			return nil, dpuSafetyError("attached instance requires matching instance and tenant IDs and explicit acknowledgement")
		}
	} else if req.AcknowledgeAttachedInstance || req.ExpectedInstanceID != "" || req.ExpectedTenantID != "" {
		return nil, dpuSafetyError("unassigned host cannot carry attached-instance acknowledgement or expected IDs")
	}

	return &DpuTarget{Host: host, Dpu: dpu, InstanceID: instanceID, TenantID: tenantID}, nil
}

func hostInstanceIdentity(host *Machine) (instanceID, tenantID string, err error) {
	instanceID = host.InstanceID
	tenantID = host.TenantID
	if host.Instance != nil {
		if instanceID != "" && host.Instance.ID != "" && host.Instance.ID != instanceID {
			return "", "", dpuSafetyError("NICo host instance identities disagree")
		}
		if tenantID != "" && host.Instance.TenantID != "" && host.Instance.TenantID != tenantID {
			return "", "", dpuSafetyError("NICo host tenant identities disagree")
		}
		if instanceID == "" {
			instanceID = host.Instance.ID
		}
		if tenantID == "" {
			tenantID = host.Instance.TenantID
		}
	}
	return instanceID, tenantID, nil
}

func (a *activities) GetDpuMachineActivity(ctx context.Context, args GetDpuMachineArgs) (*GetDpuMachineResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.DpuMachineID) == "" || strings.TrimSpace(args.SiteID) == "" {
		return nil, dpuSafetyError("dpu_machine_id and site_id are required")
	}
	restClient, err := entry.restClient()
	if err != nil {
		return nil, err
	}
	dpu, err := restClient.GetDpuMachine(ctx, args.DpuMachineID, args.SiteID)
	if err != nil {
		return nil, err
	}
	if dpu == nil || dpu.ID != args.DpuMachineID || dpu.SiteID != args.SiteID {
		return nil, dpuSafetyError("NICo DPU identity or site is mismatched")
	}
	return &GetDpuMachineResult{Success: true, Cluster: entry.cluster, Dpu: dpu}, nil
}

func (a *activities) ValidateDpuTargetActivity(ctx context.Context, args ValidateDpuTargetArgs) (*ValidateDpuTargetResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	restClient, err := entry.restClient()
	if err != nil {
		return nil, err
	}
	target, err := a.validateDpuTarget(ctx, restClient, args.DpuTargetRequest)
	if err != nil {
		return nil, err
	}
	return &ValidateDpuTargetResult{Success: true, Cluster: entry.cluster, Target: target}, nil
}

func (m *Module) registerDpuSafetyActivities(w worker.Worker, moduleName string) {
	m.getDpuMachineActFn = temporalutil.RegisterActivity(w, moduleName, "get_dpu_machine", m.activities.GetDpuMachineActivity, temporalutil.DefaultFastTimeout)
	m.validateDpuTargetActFn = temporalutil.RegisterActivity(w, moduleName, "validate_dpu_target", m.activities.ValidateDpuTargetActivity, temporalutil.DefaultFastTimeout)
}

func dpuSafetyStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("NICo DPU machine inventory", &DpuMachine{}),
		scriptrt.MakeStarType("NICo DPU BMC inventory", &DpuBMCInfo{}),
		scriptrt.MakeStarType("NICo DPU software component", &DpuMachineSoftwareComponent{}),
		scriptrt.MakeStarType("Result of nico.get_dpu_machine()", &GetDpuMachineResult{}),
		scriptrt.MakeStarType("Verified DPU remediation target", &DpuTarget{}),
		scriptrt.MakeStarType("Result of nico.validate_dpu_target()", &ValidateDpuTargetResult{}),
	}
}

func (m *Module) addDpuSafetyBindings(dict scriptrt.StarDict) {
	dict["get_dpu_machine"] = scriptrt.MakeStarFn(
		"Read one DPU from NICo, including its authoritative host relation and software inventory. Example: nico.get_dpu_machine('hall', 'dpu-id', 'site-uuid').dpu.host_machine_id",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "dpu_machine_id", Doc: "NICo DPU machine ID."},
			{Name: "site_id", Doc: "NICo site UUID containing the DPU."},
		},
		[]scriptrt.Return{{Name: "result", Doc: "GetDpuMachineResult with .dpu inventory."}},
		func(ctx workflow.Context, dataHall, dpuMachineID, siteID string) (*GetDpuMachineResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.getDpuMachineActFn(ctx, GetDpuMachineArgs{DataHall: dataHall, DpuMachineID: dpuMachineID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("get_dpu_machine activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["validate_dpu_target"] = scriptrt.MakeStarFn(
		"Check the current NICo host-to-DPU and attached-instance identities before remediation. The DPU remediation switch must be enabled. Example: nico.validate_dpu_target('hall', 'host-id', 'dpu-id').success",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host_machine_id", Doc: "Expected NICo host machine ID."},
			{Name: "dpu_machine_id", Doc: "Expected NICo DPU machine ID."},
			{Name: "site_id", Doc: "Expected site UUID; omit to use the host record's site.", Optional: true, Default: ""},
			{Name: "expected_instance_id", Doc: "Current attached instance ID, required for an assigned host.", Optional: true, Default: ""},
			{Name: "expected_tenant_id", Doc: "Current owning tenant ID, required for an assigned host.", Optional: true, Default: ""},
			{Name: "acknowledge_attached_instance", Doc: "Explicit approval to act on the expected attached instance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{{Name: "result", Doc: "ValidateDpuTargetResult with .target.host, .target.dpu, .target.instance_id and .target.tenant_id."}},
		func(ctx workflow.Context, dataHall, hostMachineID, dpuMachineID, siteID, expectedInstanceID, expectedTenantID string, acknowledgeAttachedInstance bool) (*ValidateDpuTargetResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.validateDpuTargetActFn(ctx, ValidateDpuTargetArgs{DataHall: dataHall, DpuTargetRequest: DpuTargetRequest{
				HostMachineID: hostMachineID, DpuMachineID: dpuMachineID, SiteID: siteID,
				ExpectedInstanceID: expectedInstanceID, ExpectedTenantID: expectedTenantID, AcknowledgeAttachedInstance: acknowledgeAttachedInstance,
			}}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("validate_dpu_target activity failed: %w", err)
			}
			return result, nil
		},
	)
}
