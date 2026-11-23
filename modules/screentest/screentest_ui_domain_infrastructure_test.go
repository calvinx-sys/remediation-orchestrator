// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

func TestDomainInfrastructureSummary(t *testing.T) {
	const (
		domainName     = "domain-a"
		unmappedDomain = "domain-unmapped"
		fabricID       = "fabric-a"
		unrelatedID    = "fabric-unrelated"
		unrelatedHosts = 99
	)

	pool := newTouchlessTestDB(t)
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID},
	})
	kg := knowledge.New(pool)

	if _, err := knowledge.InsertTopologyRecords(ctx, kg, []*knowledge.TopologyRecord{
		{Hostname: "node-a", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "oci"}, {Type: topologyFabricIDProperty, Value: fabricID}}},
		{Hostname: "node-b", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "oci"}, {Type: topologyFabricIDProperty, Value: fabricID}}},
		{Hostname: "discovery-node", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "oci"}, {Type: topologyFabricIDProperty, Value: fabricID}}},
	}); err != nil {
		t.Fatalf("insert topology records: %v", err)
	}
	if _, err := kg.Insert(ctx, []*knowledge.Fact{
		{System: domainInfrastructureSlurmSystem, SystemKey: "node-a", Properties: []knowledge.Property{{Type: "hostname", Value: "node-a"}}},
		{System: domainInfrastructureSlurmSystem, SystemKey: "node-b", Properties: []knowledge.Property{{Type: "hostname", Value: "node-b"}}},
	}, knowledge.WithFullSnapshotSystem(domainInfrastructureSlurmSystem)); err != nil {
		t.Fatalf("insert Slurm facts: %v", err)
	}

	cspStore := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(pool)
	if err := cspStore.UpsertCSPDiscoveredDomains(ctx, cspdiscovereddomainsstore.ProviderOCI, []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
		{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: unrelatedID, HostCount: unrelatedHosts, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: fabricID, HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
	}); err != nil {
		t.Fatalf("insert OCI fabric inventory: %v", err)
	}

	domainBlock := topology.NewBlock(0, domainName, "", []string{"node-a", "node-b"})
	domainBlock.DomainName = domainName
	// A domain whose nodes never reached CSP discovery: the state every domain
	// is in until the provider's discovery workflow has run.
	unmappedBlock := topology.NewBlock(1, unmappedDomain, "", []string{"node-x"})
	unmappedBlock.DomainName = unmappedDomain
	registry := newMockNodeRegistryProvider()
	registry.AddNode("", "node-a", "dcn-node-a")
	registry.AddNode("", "node-b", "dcn-node-b")
	registry.AddNode("", "node-x", "dcn-node-x")
	mainStore := mockstore.NewMockStore(mockstore.MockStoreData{})
	if err := mainStore.SetFeatureFlag(ctx, domainInfrastructureSummaryFeatureFlag, false); err != nil {
		t.Fatalf("disable domain infrastructure summary: %v", err)
	}
	module := &Module{
		logger:               slogt.New(t),
		pool:                 pool,
		mainStore:            mainStore,
		kg:                   kg,
		slurmProvider:        &mockSlurmProvider{},
		topologyProvider:     &mockTopologyProvider{topology: &topology.Topology{Blocks: []*topology.Block{domainBlock, unmappedBlock}}},
		nodeRegistryProvider: registry,
	}

	body := domainDetailPage(t, module, domainName, http.StatusOK)
	if strings.Contains(body, `data-domain-infrastructure-stat`) || strings.Contains(body, `>Capacity and node inventory</h2>`) {
		t.Error("page shows domain infrastructure while its feature flag is disabled")
	}
	if err := mainStore.SetFeatureFlag(ctx, domainInfrastructureSummaryFeatureFlag, true); err != nil {
		t.Fatalf("enable domain infrastructure summary: %v", err)
	}
	body = domainDetailPage(t, module, domainName, http.StatusOK)
	infrastructureIndex := strings.Index(body, `data-domain-infrastructure-stat="cloud"`)
	tabsIndex := strings.Index(body, `id="topology-detail-tabs"`)
	thresholdIndex := strings.Index(body, `data-threshold-overrides-panel`)
	if infrastructureIndex < 0 || tabsIndex < 0 || thresholdIndex < 0 || tabsIndex >= infrastructureIndex || infrastructureIndex >= thresholdIndex {
		t.Errorf("Domain detail order = infrastructure %d tabs %d threshold %d", infrastructureIndex, tabsIndex, thresholdIndex)
	}
	for _, want := range []string{`value="capacity-inventory"`, `data-topology-detail-tab-panel="capacity-inventory"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Domain detail missing capacity tab markup %q", want)
		}
	}
	for name, value := range map[string]string{"cloud": "4", "mapped": "3", "scheduler": "2"} {
		pattern := `(?s)data-domain-infrastructure-stat="` + name + `"[^>]*>\s*` + value + `\s*</dd>`
		if !regexp.MustCompile(pattern).MatchString(body) {
			t.Errorf("page does not show %s count %s", name, value)
		}
	}
	if !strings.Contains(body, fabricID) {
		t.Errorf("page does not show cloud resource ID %q", fabricID)
	}
	for _, label := range []string{
		"Capacity and node inventory",
		"Compute hosts in OCI GPU Memory Fabric",
		"BCM nodes linked to this fabric",
		"Domain nodes present in Slurm",
		"OCI GPU Memory Fabric OCID",
		"OCI inventory last checked",
	} {
		if !strings.Contains(body, label) {
			t.Errorf("page does not show infrastructure label %q", label)
		}
	}
	for _, oldLabel := range []string{"Cloud hosts", "Mapped nodes", "Scheduler nodes", "Cloud resource", "Provider hosts", "Provider resource"} {
		if strings.Contains(body, oldLabel) {
			t.Errorf("page still shows abstract infrastructure label %q", oldLabel)
		}
	}

	module.slurmProvider = nil
	body = domainDetailPage(t, module, domainName, http.StatusOK)
	if strings.Contains(body, `data-domain-infrastructure-stat="scheduler"`) {
		t.Error("page shows scheduler inventory when no scheduler provider is configured")
	}
	for _, key := range []string{"cloud", "mapped"} {
		if !strings.Contains(body, `data-domain-infrastructure-stat="`+key+`"`) {
			t.Errorf("page omits %s inventory when no scheduler provider is configured", key)
		}
	}
	module.slurmProvider = &mockSlurmProvider{}

	if _, err := knowledge.InsertTopologyRecords(ctx, kg, []*knowledge.TopologyRecord{
		{Hostname: "node-a", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "oci"}, {Type: topologyFabricIDProperty, Value: "fabric-a"}}},
		{Hostname: "node-b", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "oci"}, {Type: topologyFabricIDProperty, Value: "fabric-b"}}},
	}); err != nil {
		t.Fatalf("replace topology records: %v", err)
	}
	summary, err := module.getDomainInfrastructureSummary(ctx, []string{"node-a", "node-b"})
	if err != nil {
		t.Fatalf("get ambiguous infrastructure summary: %v", err)
	}
	if summary.ResourceID != "" || domainInfrastructureStatExists(summary, "cloud") || domainInfrastructureStatExists(summary, "mapped") {
		t.Errorf("ambiguous summary selected a cloud resource: %#v", summary)
	}
	if want := "Multiple cloud resources are mapped to this domain: oci fabric-a, oci fabric-b."; summary.Note != want {
		t.Errorf("ambiguous summary note = %q, want %q", summary.Note, want)
	}

	gcpResourceID := "reservation-a/block-a/subblock-a"
	if _, err = knowledge.InsertTopologyRecords(ctx, kg, []*knowledge.TopologyRecord{
		{Hostname: "node-a", Properties: gcpTopologyProperties("reservation-a", "block-a", "subblock-a")},
		{Hostname: "node-b", Properties: gcpTopologyProperties("reservation-a", "block-a", "subblock-a")},
		{Hostname: "discovery-node", Properties: gcpTopologyProperties("reservation-a", "block-a", "subblock-a")},
	}); err != nil {
		t.Fatalf("replace topology records with GCP mapping: %v", err)
	}
	if err = cspStore.UpsertCSPDiscoveredDomains(ctx, cspdiscovereddomainsstore.ProviderGCP, []*cspdiscovereddomainsstore.CSPDiscoveredDomain{{
		Provider:     cspdiscovereddomainsstore.ProviderGCP,
		ResourceID:   gcpResourceID,
		HostCount:    5,
		HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy,
	}}); err != nil {
		t.Fatalf("insert GCP resource inventory: %v", err)
	}
	summary, err = module.getDomainInfrastructureSummary(ctx, []string{"node-a", "node-b"})
	if err != nil {
		t.Fatalf("get GCP infrastructure summary: %v", err)
	}
	if summary.ResourceID != gcpResourceID {
		t.Errorf("GCP resource ID = %q, want %q", summary.ResourceID, gcpResourceID)
	}
	for key, want := range map[string]int{"cloud": 5, "mapped": 3, "scheduler": 2} {
		got, ok := domainInfrastructureStatValue(summary, key)
		if !ok || got != want {
			t.Errorf("GCP summary %s stat = %d, %t; want %d, true", key, got, ok, want)
		}
	}

	if _, err = knowledge.InsertTopologyRecords(ctx, kg, []*knowledge.TopologyRecord{
		{Hostname: "node-a", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "nscale"}, {Type: topologyNScaleBlockProperty, Value: "block-a"}}},
		{Hostname: "node-b", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "nscale"}, {Type: topologyNScaleBlockProperty, Value: "block-a"}}},
		{Hostname: "discovery-node", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "nscale"}, {Type: topologyNScaleBlockProperty, Value: "block-a"}}},
		{Hostname: "unrelated-node", Properties: []knowledge.Property{{Type: topologyCSPProperty, Value: "nscale"}, {Type: topologyNScaleBlockProperty, Value: "unrelated-block"}}},
	}); err != nil {
		t.Fatalf("replace topology records with Nscale mapping: %v", err)
	}
	module.pool = nil
	summary, err = module.getDomainInfrastructureSummary(ctx, []string{"node-a", "node-b"})
	module.pool = pool
	if err != nil {
		t.Fatalf("get Nscale infrastructure summary without a database pool: %v", err)
	}
	if count, ok := domainInfrastructureStatValue(summary, "mapped"); !ok || count != 3 {
		t.Errorf("Nscale observed host count = %d, %t; want 3, true", count, ok)
	}
	if domainInfrastructureStatExists(summary, "cloud") || !summary.ObservedAt.IsZero() {
		t.Errorf("Nscale summary implies provider capacity or a scan timestamp: %#v", summary)
	}
	if summary.Note != "Nscale block capacity is unavailable from topology data." {
		t.Errorf("Nscale summary note = %q", summary.Note)
	}
	body = domainDetailPage(t, module, domainName, http.StatusOK)
	for _, want := range []string{
		"Tenant hosts observed in Nscale NVLink block", "Nscale NVLink block ID",
		"Nscale block capacity is unavailable from topology data.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Nscale page missing label %q", want)
		}
	}
	if !regexp.MustCompile(`(?s)data-domain-infrastructure-stat="mapped"[^>]*>\s*3\s*</dd>`).MatchString(body) {
		t.Error("Nscale page does not show observed tenant host count")
	}
	if strings.Contains(body, "unrelated-block") || strings.Contains(body, `data-domain-infrastructure-stat="cloud"`) || strings.Contains(body, "Nscale topology last checked") {
		t.Error("Nscale page implies provider capacity, shows an unrelated block, or displays a scan timestamp")
	}

	body = domainDetailPage(t, module, unmappedDomain, http.StatusOK)
	if !strings.Contains(body, "No cloud resource mapping was found for this domain.") {
		t.Error("unmapped domain page does not explain the missing cloud resource mapping")
	}
	for _, key := range []string{"cloud", "mapped"} {
		if strings.Contains(body, `data-domain-infrastructure-stat="`+key+`"`) {
			t.Errorf("unmapped domain page shows %s inventory with no cloud resource mapping", key)
		}
	}
}

func TestDomainProviderResourcesFromFact(t *testing.T) {
	tests := []struct {
		name       string
		properties []knowledge.Property
		want       domainProviderResource
		wantAnchor knowledge.Property
		wantLabels domainInfrastructureLabels
	}{
		{
			name: "OCI fabric",
			properties: []knowledge.Property{
				{Type: topologyCSPProperty, Value: string(cspdiscovereddomainsstore.ProviderOCI)},
				{Type: topologyFabricIDProperty, Value: "fabric-a"},
			},
			want:       domainProviderResource{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "fabric-a"},
			wantAnchor: knowledge.Property{Type: topologyFabricIDProperty, Value: "fabric-a"},
			wantLabels: domainInfrastructureLabels{
				CapacityStat:  "Compute hosts in OCI GPU Memory Fabric",
				MappedStat:    "BCM nodes linked to this fabric",
				Resource:      "OCI GPU Memory Fabric OCID",
				Observed:      "OCI inventory last checked",
				InventoryName: "OCI GPU Memory Fabric inventory",
			},
		},
		{
			name: "AWS capacity block",
			properties: []knowledge.Property{
				{Type: topologyCSPProperty, Value: string(cspdiscovereddomainsstore.ProviderAWS)},
				{Type: topologyCapacityBlockProperty, Value: "block-a"},
			},
			want:       domainProviderResource{Provider: cspdiscovereddomainsstore.ProviderAWS, ResourceID: "block-a"},
			wantAnchor: knowledge.Property{Type: topologyCapacityBlockProperty, Value: "block-a"},
			wantLabels: domainInfrastructureLabels{
				CapacityStat:  "Instance capacity in AWS Capacity Block",
				MappedStat:    "BCM nodes linked to this Capacity Block",
				Resource:      "AWS Capacity Block ID",
				Observed:      "AWS inventory last checked",
				InventoryName: "AWS Capacity Block inventory",
			},
		},
		{
			name: "Nscale NVLink block",
			properties: []knowledge.Property{
				{Type: topologyCSPProperty, Value: string(nscaleTopologyProvider)},
				{Type: topologyNScaleBlockProperty, Value: "block-a"},
			},
			want:       domainProviderResource{Provider: nscaleTopologyProvider, ResourceID: "block-a"},
			wantAnchor: knowledge.Property{Type: topologyNScaleBlockProperty, Value: "block-a"},
			wantLabels: domainInfrastructureLabels{
				MappedStat: "Tenant hosts observed in Nscale NVLink block",
				Resource:   "Nscale NVLink block ID",
			},
		},
		{
			name: "GCP reservation subblock",
			properties: []knowledge.Property{
				{Type: topologyCSPProperty, Value: string(cspdiscovereddomainsstore.ProviderGCP)},
				{Type: topologyReservationProperty, Value: "reservation-a"},
				{Type: topologyCapacityBlockProperty, Value: "block-a"},
				{Type: topologyCapacitySubblockProperty, Value: "subblock-a"},
			},
			want:       domainProviderResource{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "reservation-a/block-a/subblock-a"},
			wantAnchor: knowledge.Property{Type: topologyCapacitySubblockProperty, Value: "subblock-a"},
			wantLabels: domainInfrastructureLabels{
				CapacityStat:  "Hosts in GCP reservation sub-block",
				MappedStat:    "BCM nodes linked to this sub-block",
				Resource:      "GCP reservation sub-block",
				Observed:      "GCP inventory last checked",
				InventoryName: "GCP reservation sub-block inventory",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fact := &knowledge.Fact{System: knowledge.TopologySystemName, SystemKey: "node-a", Properties: test.properties}
			resources := domainProviderResourcesFromFact(fact)
			if len(resources) != 1 || resources[0] != test.want {
				t.Fatalf("domainProviderResourcesFromFact() = %#v, want %#v", resources, test.want)
			}
			if !test.want.matchesFact(fact) {
				t.Errorf("resource %#v does not match its source fact", test.want)
			}
			anchor, ok := test.want.topologyAnchor()
			if !ok || anchor != test.wantAnchor {
				t.Errorf("topologyAnchor() = %#v, %t; want %#v, true", anchor, ok, test.wantAnchor)
			}
			labels, err := test.want.infrastructureLabels()
			if err != nil {
				t.Fatalf("infrastructureLabels() error: %v", err)
			}
			if labels != test.wantLabels {
				t.Errorf("infrastructureLabels() = %#v, want %#v", labels, test.wantLabels)
			}
		})
	}
}

func gcpTopologyProperties(reservation, block, subblock string) []knowledge.Property {
	return []knowledge.Property{
		{Type: topologyCSPProperty, Value: string(cspdiscovereddomainsstore.ProviderGCP)},
		{Type: topologyReservationProperty, Value: reservation},
		{Type: topologyCapacityBlockProperty, Value: block},
		{Type: topologyCapacitySubblockProperty, Value: subblock},
	}
}

func domainInfrastructureStatExists(summary domainInfrastructureSummary, key string) bool {
	_, ok := domainInfrastructureStatValue(summary, key)
	return ok
}

func domainInfrastructureStatValue(summary domainInfrastructureSummary, key string) (int, bool) {
	for _, stat := range summary.Stats {
		if stat.Key == key {
			return stat.Value, true
		}
	}
	return 0, false
}
