// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nautobot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

const registryNodesActivity = "get_registry_nodes"

// registryClusterID fills the required DatacenterNode.ClusterID; cluster_id is
// being sunset, so a constant rather than new config surface.
const registryClusterID = "nautobot"

// Identifier system names stored on registry nodes.
const (
	RegistryIdentifierNautobot = "nautobot"
	RegistryIdentifierAssetTag = "asset_tag"
)

// Scoped by untagged VLAN like the topology query.
const registryDevicesByVlanGraphQLQuery = `
query ($vlans: [String]) {
  interfaces(untagged_vlan: $vlans) {
    connected_interface {
      device {
        id
        name
        serial
        asset_tag
        status { name }
        role { name }
        tenant { name }
        device_type { model device_family { name } }
        primary_ip4 { address }
      }
    }
  }
}`

// RegistryConfig has no keys; the presence of [modules.nautobot.registry]
// enables the node registry populator.
type RegistryConfig struct{}

var errRegistryNotConfigured = errors.New("nautobot registry is not configured; set [modules.nautobot.registry]")

// HasRegistry lets the syncnoderegistry collector fail module load early
// instead of on the first sync run.
func (m *Module) HasRegistry() bool {
	return m.registry != nil
}

// CollectNodeInventory returns the authoritative node set for this
// deployment's fleet. Devices with missing or conflicting identity are
// skipped and counted rather than failing the run, so defective inventory
// data cannot freeze the whole fleet; only an empty result fails.
func (m *Module) CollectNodeInventory(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error) {
	if !m.HasRegistry() {
		return nil, errRegistryNotConfigured
	}
	result, err := m.getRegistryNodesFn(ctx, getRegistryNodesArgs{}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get registry nodes from nautobot: %w", err)
	}
	workflow.GetLogger(ctx).Info("collected nautobot registry nodes",
		"vlans", m.registry.vlans,
		"devicesRead", result.DevicesRead,
		"componentDevicesExcluded", result.ExcludedComponents,
		"missingIdentity", result.MissingIdentity,
		"identityConflicts", result.IdentityConflicts,
		"nodesReturned", len(result.Nodes))
	return result.Nodes, nil
}

type (
	getRegistryNodesArgs   struct{}
	getRegistryNodesResult struct {
		Nodes []*noderegistry.DatacenterNode `json:"nodes"`
		// DevicesRead - len(Nodes) =
		// ExcludedComponents + MissingIdentity + IdentityConflicts.
		DevicesRead        int `json:"devices_read"`
		ExcludedComponents int `json:"excluded_components"`
		// MissingIdentity and IdentityConflicts are data defects, not design
		// choices like ExcludedComponents, so they are reported separately.
		MissingIdentity   int `json:"missing_identity"`
		IdentityConflicts int `json:"identity_conflicts"`
	}
)

type registryProvider struct {
	activities    *nautobotActivities
	vlans         []string
	computeModels map[string]struct{}
}

func newRegistryProvider(a *nautobotActivities, scope *DeviceScope) *registryProvider {
	return &registryProvider{
		activities:    a,
		vlans:         scope.Vlans,
		computeModels: scope.computeModelSet(),
	}
}

func (p *registryProvider) getRegistryNodes(ctx context.Context, args getRegistryNodesArgs) (*getRegistryNodesResult, error) {
	var result registryDevicesQueryResult
	variables := map[string]interface{}{"vlans": p.vlans}
	if err := p.activities.callNautobotGraphQLStrict(ctx, registryDevicesByVlanGraphQLQuery, variables, &result); err != nil {
		return nil, fmt.Errorf("failed to query devices for vlans %v: %w", p.vlans, err)
	}

	// A device with several cabled interfaces appears once per interface.
	devices := make([]RegistryDevice, 0, len(result.Data.Interfaces))
	seen := make(map[string]struct{})
	for _, iface := range result.Data.Interfaces {
		if iface.ConnectedInterface == nil {
			continue
		}
		device := iface.ConnectedInterface.Device
		if _, ok := seen[device.Id]; ok {
			continue
		}
		seen[device.Id] = struct{}{}
		devices = append(devices, device)
	}

	if len(devices) == 0 {
		return nil, registryDataError(fmt.Sprintf("nautobot returned no devices for vlans %v; refusing to sync an empty fleet", p.vlans))
	}

	excluded := 0
	var missingIdentity []string
	type candidate struct {
		device RegistryDevice
		ip     netip.Addr
	}
	candidates := make([]candidate, 0, len(devices))
	serialCount := make(map[string]int)
	nameCount := make(map[string]int)
	ipCount := make(map[netip.Addr]int)
	for _, device := range devices {
		// Model filter runs first: component rows carry no serial, so checking
		// identity before excluding them would report every DPU as a defect.
		if _, ok := p.computeModels[device.DeviceType.Model]; !ok {
			excluded++
			continue
		}
		// Missing data is skipped, not failed: the node keeps its existing
		// row and syncnoderegistry marks it stale, rather than one defective
		// tray freezing the whole fleet.
		if device.Serial == "" {
			missingIdentity = append(missingIdentity, device.Name+" (no serial)")
			continue
		}
		if device.Name == "" {
			missingIdentity = append(missingIdentity, device.Serial+" (no name)")
			continue
		}
		var ip netip.Addr
		if device.PrimaryIP4 != nil && device.PrimaryIP4.Address != "" {
			var err error
			ip, err = parseRegistryIP(device.PrimaryIP4.Address)
			if err != nil {
				missingIdentity = append(missingIdentity, fmt.Sprintf("%s (unparseable primary IP %q)", device.Name, device.PrimaryIP4.Address))
				continue
			}
		}
		candidates = append(candidates, candidate{device: device, ip: ip})
		serialCount[device.Serial]++
		nameCount[device.Name]++
		if ip.IsValid() {
			ipCount[ip]++
		}
	}

	// A duplicate serial, hostname, or IP means two machines claim one
	// identity; the registry store enforces uniqueness on all three. Every
	// device in the conflict is skipped — picking a winner would be a guess —
	// but the rest of the fleet still syncs. The skipped nodes keep their
	// existing rows and go stale until the inventory is fixed.
	nodes := make([]*noderegistry.DatacenterNode, 0, len(candidates))
	var conflicts []string
	for _, c := range candidates {
		switch {
		case serialCount[c.device.Serial] > 1:
			conflicts = append(conflicts, fmt.Sprintf("%s (serial %q shared)", c.device.Name, c.device.Serial))
		case nameCount[c.device.Name] > 1:
			conflicts = append(conflicts, fmt.Sprintf("%s (device name shared)", c.device.Name))
		case c.ip.IsValid() && ipCount[c.ip] > 1:
			conflicts = append(conflicts, fmt.Sprintf("%s (primary IP %q shared)", c.device.Name, c.ip))
		default:
			node, err := p.deviceToDatacenterNode(c.device, c.ip)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, node)
		}
	}

	if len(nodes) == 0 {
		return nil, registryDataError(fmt.Sprintf("all %d in-scope devices were excluded or unidentifiable; refusing to sync an empty fleet", len(devices)))
	}

	if len(missingIdentity) > 0 {
		slices.Sort(missingIdentity)
		slog.WarnContext(ctx, "nautobot registry skipped devices with incomplete identity",
			"count", len(missingIdentity), "devices", missingIdentity)
	}
	if len(conflicts) > 0 {
		slices.Sort(conflicts)
		slog.WarnContext(ctx, "nautobot registry skipped devices with conflicting identity",
			"count", len(conflicts), "devices", conflicts)
	}

	slices.SortFunc(nodes, func(a, b *noderegistry.DatacenterNode) int {
		return strings.Compare(a.DatacenterNodeID, b.DatacenterNodeID)
	})

	return &getRegistryNodesResult{
		Nodes:              nodes,
		DevicesRead:        len(devices),
		ExcludedComponents: excluded,
		MissingIdentity:    len(missingIdentity),
		IdentityConflicts:  len(conflicts),
	}, nil
}

// registryDataError is a deterministic function of Nautobot state; retrying
// cannot fix it.
func registryDataError(msg string) error {
	return temporal.NewNonRetryableApplicationError(msg, "NautobotRegistryEmptyFleet", nil)
}

func (p *registryProvider) deviceToDatacenterNode(device RegistryDevice, ip netip.Addr) (*noderegistry.DatacenterNode, error) {
	node := &noderegistry.DatacenterNode{
		DatacenterNodeID: device.Serial,
		ClusterID:        registryClusterID,
		Hostname:         device.Name,
		Identifiers: map[string]*noderegistry.SystemNodeIdentifier{
			RegistryIdentifierNautobot: {
				DatacenterNodeID: device.Serial,
				SystemName:       RegistryIdentifierNautobot,
				SystemNodeID:     device.Id,
			},
		},
		Tags: registryTags(device),
	}
	if device.AssetTag != "" {
		node.Identifiers[RegistryIdentifierAssetTag] = &noderegistry.SystemNodeIdentifier{
			DatacenterNodeID: device.Serial,
			SystemName:       RegistryIdentifierAssetTag,
			SystemNodeID:     device.AssetTag,
		}
	}
	if ip.IsValid() {
		node.IP = ip
	}
	if err := node.Validate(); err != nil {
		return nil, fmt.Errorf("device %q maps to an invalid registry node: %w", device.Id, err)
	}
	return node, nil
}

// parseRegistryIP accepts both the CIDR form Nautobot stores (10.0.0.5/24)
// and a bare address.
func parseRegistryIP(address string) (netip.Addr, error) {
	if prefix, err := netip.ParsePrefix(address); err == nil {
		return prefix.Addr(), nil
	}
	return netip.ParseAddr(address)
}

// registryTags builds the exact-match workflow filters the RFC names. Every
// value must be low-cardinality: syncnoderegistry emits one metric series per
// distinct tag. Location data (datahall, rack, position, site) is metadata,
// not a filter, and is deliberately absent.
func registryTags(device RegistryDevice) []string {
	tags := []string{"source:nautobot"}
	appendTag := func(key, value string) {
		if value != "" {
			tags = append(tags, key+":"+value)
		}
	}
	appendTag("status", device.Status.Name)
	appendTag("role", device.Role.Name)
	appendTag("tenant", device.Tenant.Name)
	if device.DeviceType.DeviceFamily != nil {
		appendTag("device_family", device.DeviceType.DeviceFamily.Name)
	}
	appendTag("device_type", device.DeviceType.Model)
	return tags
}
