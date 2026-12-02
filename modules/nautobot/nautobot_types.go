// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nautobot

import (
	"encoding/json"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type ResourceInfo struct {
	Id string `json:"id"`
}

type CustomFields struct {
	ResourceInfo ResourceInfo `json:"resource_info"`
}

// DeviceScope contains the configured Nautobot locations and device boundary
// from [modules.nautobot], exposed to scripts for queries and workflow logic.
type DeviceScope struct {
	Locations     []string `json:"locations"`
	Vlans         []string `json:"vlans"`
	ComputeModels []string `json:"compute_models"`
}

func (s DeviceScope) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"locations":      scriptrt.MakeStarValue("Configured Nautobot locations, or an empty list when unset", s.Locations),
		"vlans":          scriptrt.MakeStarValue("Untagged VLANs scoping devices to this deployment", s.Vlans),
		"compute_models": scriptrt.MakeStarValue("Nautobot device_type models counted as compute, sorted", s.ComputeModels),
	}
}

// computeModelSet adapts the resolved models for provider membership checks.
func (s DeviceScope) computeModelSet() map[string]struct{} {
	models := make(map[string]struct{}, len(s.ComputeModels))
	for _, model := range s.ComputeModels {
		models[model] = struct{}{}
	}
	return models
}

// Filterable is a generic object that can be filtered on that exposes no activities.
// It is used to filter targets in the workflow as filterFn cannot call activities.
type Filterable struct {
	Id         string       `json:"id"`
	ObjectType string       `json:"__typename"`
	Members    []Filterable `json:"members"`
	Name       string       `json:"name"`
	Role       Role         `json:"role"`
	Status     Status       `json:"status"`
	Tags       []Tag        `json:"tags"`
}

func (f Filterable) Attrs() scriptrt.StarDict {
	tags := tagNames(f.Tags)
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("The ID of the object", f.Id),
		"object_type": scriptrt.MakeStarValue("The type of the object", f.ObjectType),
		"members":     scriptrt.MakeStarValue("The members of the object", f.Members),
		"name":        scriptrt.MakeStarValue("The name of the object", f.Name),
		"role":        scriptrt.MakeStarValue("The role of the object", f.Role.Name),
		"status":      scriptrt.MakeStarValue("The status of the object", f.Status.Name),
		"tags":        scriptrt.MakeStarValue("The tags of the object", tags),
	}
}

// DeviceType is the hardware model of a device, used to tell NVLink compute
// trays apart from the other equipment that shares their rack.
type DeviceType struct {
	Model string `json:"model"`
	// DeviceFamily groups models (GB200, GB300). Only the registry query
	// requests it; nil everywhere else.
	DeviceFamily *registryNamedRef `json:"device_family"`
}

// Rack is the physical rack a device is mounted in; Name is empty when
// Nautobot has no rack assignment for the device.
type Rack struct {
	Name string `json:"name"`
}

// Location is the datahall (Nautobot location of type Module) holding a
// device; Name is empty when Nautobot has no location for it.
type Location struct {
	Name string `json:"name"`
}

type DcimDevice struct {
	Id              string       `json:"id"`
	ObjectType      string       `json:"__typename"`
	Name            string       `json:"name"`
	Role            Role         `json:"role"`
	Status          Status       `json:"status"`
	Tags            []Tag        `json:"tags"`
	Serial          string       `json:"serial"`
	DeviceType      DeviceType   `json:"device_type"`
	Rack            Rack         `json:"rack"`
	Location        Location     `json:"location"`
	CustomFields    CustomFields `json:"_custom_field_data"`
	a               *nautobotActivities
	AltCustomFields CustomFields `json:"custom_fields"`
	AltObjectType   string       `json:"object_type"`
}

// This is needed because the API returns different fields for custom fields and object type in graphql.
// Can be removed if dcim_search uses graphql.
// UnmarshalJSON implements custom fallback logic for alternate fields.
func (d *DcimDevice) UnmarshalJSON(data []byte) error {
	type Alias DcimDevice // Prevent recursion
	aux := &struct {
		*Alias
	}{
		Alias: (*Alias)(d),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	// Fallback for CustomFields
	if d.CustomFields.ResourceInfo.Id == "" {
		d.CustomFields = d.AltCustomFields
	}
	// Fallback for ObjectType with mapping
	if d.ObjectType == "" {
		d.ObjectType = mapAltObjectType(d.AltObjectType)
	}
	return nil
}

// mapAltObjectType maps alternate object type names to canonical types.
func mapAltObjectType(alt string) string {
	switch alt {
	case "dcim.device":
		return "DeviceType"
	case "nautobot_nvidia_dgx.nvlinkdomain":
		return "NVLinkDomainType"
	default:
		return alt
	}
}

func (d DcimDevice) Attrs() scriptrt.StarDict {
	tags := tagNames(d.Tags)
	endpoint := dcimDevicesPath + d.Id
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("The ID of the device", d.Id),
		"object_type":   scriptrt.MakeStarValue("The type of the object", d.ObjectType),
		"name":          scriptrt.MakeStarValue("The name of the device", d.Name),
		"role":          scriptrt.MakeStarValue("The role of the device", d.Role.Name),
		"status":        scriptrt.MakeStarValue("The status of the device", d.Status.Name),
		"tags":          scriptrt.MakeStarValue("The tags of the device", tags),
		"serial":        scriptrt.MakeStarValue("The serial number of the device", d.Serial),
		"instance_id":   scriptrt.MakeStarValue("The instance ID of the device", d.CustomFields.ResourceInfo.Id),
		"add_tag":       makeAddTagStarFn(endpoint, d.a, "Add a tag to the device"),
		"remove_tag":    makeRemoveTagStarFn(endpoint, d.a, "Remove a tag from the device"),
		"update_status": makeUpdateStatusStarFn(endpoint, d.a, "Update the status of the device"),
		"to_filterable": scriptrt.MakeStarFn(
			"Convert the device to a filterable object",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "filterable", Doc: "The filterable object"},
			},
			func(ctx workflow.Context) (Filterable, error) {
				m := make(map[string]Filterable)
				d.a.addDevicesToFilterableMap(m, []DcimDevice{d})
				return m[d.Id], nil
			},
		),
	}
}

// Status represents a device status in Nautobot
type Status struct {
	Id    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Color string `json:"color,omitempty"`
}

type NvlinkDomain struct {
	Id         string       `json:"id"`
	ObjectType string       `json:"__typename"`
	Name       string       `json:"name"`
	Members    []DcimDevice `json:"members"`
	Role       Role         `json:"role"`
	Status     Status       `json:"status"`
	Tags       []Tag        `json:"tags"`
	a          *nautobotActivities
}

func (n NvlinkDomain) Attrs() scriptrt.StarDict {
	tags := tagNames(n.Tags)
	endpoint := nvlinkDomainsPath + n.Id
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("The ID of the NVLink domain", n.Id),
		"object_type":   scriptrt.MakeStarValue("The type of the object", n.ObjectType),
		"name":          scriptrt.MakeStarValue("The name of the NVLink domain", n.Name),
		"members":       scriptrt.MakeStarValue("The devices that are members of this NVLink domain", n.Members),
		"role":          scriptrt.MakeStarValue("The role of the NVLink domain", n.Role.Name),
		"status":        scriptrt.MakeStarValue("The status of the NVLink domain", n.Status.Name),
		"tags":          scriptrt.MakeStarValue("The tags of the NVLink domain", tags),
		"add_tag":       makeAddTagStarFn(endpoint, n.a, "Add a tag to the NVLink domain"),
		"remove_tag":    makeRemoveTagStarFn(endpoint, n.a, "Remove a tag from the NVLink domain"),
		"update_status": makeUpdateStatusStarFn(endpoint, n.a, "Update the status of the NVLink domain"),
		"to_filterable": scriptrt.MakeStarFn(
			"Convert the NVLink domain to a filterable object",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "filterable", Doc: "The filterable object"},
			},
			func(ctx workflow.Context) (Filterable, error) {
				m := make(map[string]Filterable)
				n.a.addDomainsToFilterableMap(m, []NvlinkDomain{n})
				return m[n.Id], nil
			},
		),
	}
}

// NvlinkDomainRef is the domain reference a device carries in topology
// queries; the full domain is fetched separately.
type NvlinkDomainRef struct {
	Id   string `json:"id"`
	Name string `json:"name"`
}

// TopologyDevice is the slim device shape returned by the topology scope query.
// Nautobot returns nvlink_domain as a list, empty for a device that belongs to
// no domain.
type TopologyDevice struct {
	Name         string            `json:"name"`
	NvlinkDomain []NvlinkDomainRef `json:"nvlink_domain"`
}

// ConnectedInterface is the far end of a cabled interface.
type ConnectedInterface struct {
	Device TopologyDevice `json:"device"`
}

// TopologyInterface is one row of the interfaces-by-VLAN scope query. A
// nil ConnectedInterface means the port is not cabled to anything.
type TopologyInterface struct {
	ConnectedInterface *ConnectedInterface `json:"connected_interface"`
}

// registryNamedRef is any relation the registry only needs a name from.
type registryNamedRef struct {
	Name string `json:"name"`
}

type registryIPAddress struct {
	Address string `json:"address"`
}

// RegistryDevice is the device shape the registry populator reads. Separate
// from DcimDevice, which carries REST fallback unmarshal logic and workflow
// helpers this path does not want.
type RegistryDevice struct {
	Id         string             `json:"id"`
	Name       string             `json:"name"`
	Serial     string             `json:"serial"`
	AssetTag   string             `json:"asset_tag"`
	Status     Status             `json:"status"`
	Role       Role               `json:"role"`
	Tenant     registryNamedRef   `json:"tenant"`
	DeviceType DeviceType         `json:"device_type"`
	PrimaryIP4 *registryIPAddress `json:"primary_ip4"`
}

// registryInterface is one row of the registry's devices-by-VLAN query.
type registryInterface struct {
	ConnectedInterface *struct {
		Device RegistryDevice `json:"device"`
	} `json:"connected_interface"`
}

// registryDevicesQueryResult is the response envelope of the registry's
// devices-by-VLAN query.
type registryDevicesQueryResult struct {
	Data struct {
		Interfaces []registryInterface `json:"interfaces"`
	} `json:"data"`
}

// Tag represents a tag that can be applied to devices
type Tag struct {
	Id    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Color string `json:"color,omitempty"`
}

// Role represents a device role in Nautobot
type Role struct {
	Id    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Color string `json:"color,omitempty"`
}

// NvlinkDomain represents a group of devices connected via NVLink

// tagNames returns a slice of tag names from a slice of Tag
func tagNames(tags []Tag) []string {
	names := make([]string, len(tags))
	for i, t := range tags {
		names[i] = t.Name
	}
	return names
}

// makeUpdateStatusStarFn returns a Starlark function for updating status
func makeUpdateStatusStarFn(endpoint string, a *nautobotActivities, doc string) scriptrt.StarValue {
	return scriptrt.MakeStarFn(
		doc,
		[]scriptrt.Param{{Name: "status", Doc: "New status to set."}},
		[]scriptrt.Return{},
		func(ctx workflow.Context, status string) error {
			_, err := a.updateStatusFn(ctx, updateStatusArgs{Endpoint: endpoint, Status: status}).Get(ctx)
			return err
		},
	)
}

func makeAddTagStarFn(endpoint string, a *nautobotActivities, doc string) scriptrt.StarValue {
	return scriptrt.MakeStarFn(
		doc,
		[]scriptrt.Param{{Name: "tag", Doc: "Tag to add."}},
		[]scriptrt.Return{},
		func(ctx workflow.Context, tag string) error {
			_, err := a.addTagFn(ctx, tagArgs{Endpoint: endpoint, Tag: tag}).Get(ctx)
			return err
		},
	)
}

func makeRemoveTagStarFn(endpoint string, a *nautobotActivities, doc string) scriptrt.StarValue {
	return scriptrt.MakeStarFn(
		doc,
		[]scriptrt.Param{{Name: "tag", Doc: "Tag to remove."}},
		[]scriptrt.Return{},
		func(ctx workflow.Context, tag string) error {
			_, err := a.removeTagFn(ctx, tagArgs{Endpoint: endpoint, Tag: tag}).Get(ctx)
			return err
		},
	)
}
