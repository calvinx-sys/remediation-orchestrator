// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nautobot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

const defaultTopologySyncInterval = time.Hour

// defaultComputeModels lists the device models that count as domain members
// when compute_models is unset. Everything else in a domain (switches, power
// shelves, management leaves, DPU child devices) is rack co-residence.
var defaultComputeModels = []string{
	"GB200 Compute Tray",
	"GB300 Compute Tray",
}

// TopologyConfig enables the screen test topology provider; the presence of
// [modules.nautobot.topology] is the toggle.
type TopologyConfig struct {
	// SyncInterval is how often the topology is refetched into the local
	// table. It only changes on hardware allocation events.
	SyncInterval string `toml:"sync_interval"`
}

// Validate checks the config and returns the sync interval with its default
// applied.
func (tc *TopologyConfig) Validate() (syncInterval time.Duration, err error) {
	if tc == nil {
		return 0, nil
	}

	syncInterval = defaultTopologySyncInterval
	if tc.SyncInterval != "" {
		syncInterval, err = time.ParseDuration(tc.SyncInterval)
		if err != nil {
			return 0, fmt.Errorf("invalid sync_interval format: %w", err)
		}
		if syncInterval <= 0 {
			return 0, errors.New("sync_interval must be positive")
		}
	}

	return syncInterval, nil
}

// topologyProvider answers screen test topology questions from the locally
// synced copy of Nautobot's NVLink domains. Reads never contact Nautobot; the
// scheduled sync does, so answers are at most syncInterval stale.
type topologyProvider struct {
	activities    *nautobotActivities
	pool          *pgxpool.Pool
	vlans         []string
	syncInterval  time.Duration
	computeModels map[string]struct{}
}

func newTopologyProvider(a *nautobotActivities, pool *pgxpool.Pool, config *TopologyConfig, scope *DeviceScope) (*topologyProvider, error) {
	syncInterval, err := config.Validate()
	if err != nil {
		return nil, err
	}
	// A nil pool must load: wiring-only callers (schedule reconciliation,
	// cmd/replay) construct modules with no infra; uses reject it instead.
	return &topologyProvider{
		activities:    a,
		pool:          pool,
		vlans:         scope.Vlans,
		syncInterval:  syncInterval,
		computeModels: scope.computeModelSet(),
	}, nil
}

// HasTopology reports whether [modules.nautobot.topology] was configured;
// the module loader uses it to decide whether to wire this module in as
// screentest's topology provider.
func (m *Module) HasTopology() bool {
	return m.topology != nil
}

// GetTopologyCtx returns the NVLink domains that belong to this deployment.
func (m *Module) GetTopologyCtx(ctx context.Context) (*topology.Topology, error) {
	if m.topology == nil {
		return nil, errTopologyNotConfigured
	}
	return m.topology.getTopology(ctx)
}

// GetTopologyHierarchyCtx returns the topology as explicit domain, rack, and
// node containment scopes. Hosts Nautobot leaves without a rack assignment
// hang directly off their domain.
func (m *Module) GetTopologyHierarchyCtx(ctx context.Context) (*topology.Hierarchy, error) {
	if m.topology == nil {
		return nil, errTopologyNotConfigured
	}
	locations, err := m.topology.getNodeLocations(ctx)
	if err != nil {
		return nil, err
	}
	return topology.NewHierarchy(locations)
}

// GetHostnamesInDomain returns every hostname sharing an NVLink domain with
// the given hostname.
func (m *Module) GetHostnamesInDomain(ctx context.Context, hostname string) ([]string, error) {
	if m.topology == nil {
		return nil, errTopologyNotConfigured
	}
	return m.topology.getHostnamesInDomain(ctx, hostname)
}

// GetDomainName returns the NVLink domain the given hostname belongs to,
// according to Nautobot's own membership data.
func (m *Module) GetDomainName(ctx context.Context, hostname string) (string, error) {
	if m.topology == nil {
		return "", fmt.Errorf("%w; set [modules.nautobot.topology]", topology.ErrRackNamingNotConfigured)
	}
	return m.topology.getDomainName(ctx, hostname)
}

// GetNodeLocation satisfies screentest.TopologyProvider. Domain and rack come
// from the synced snapshot.
func (m *Module) GetNodeLocation(ctx context.Context, hostname string) (topology.NodeLocation, error) {
	if m.topology == nil {
		return topology.NodeLocation{}, fmt.Errorf("%w; set [modules.nautobot.topology]", topology.ErrRackNamingNotConfigured)
	}
	return m.topology.getNodeLocation(ctx, hostname)
}

// GetNodeLocations satisfies screentest.TopologyProvider with one query for
// all hostnames. A host the synced topology does not list is absent from the
// answer, so an unsynced topology yields an empty map
func (m *Module) GetNodeLocations(ctx context.Context, hostnames []string) (map[string]topology.NodeLocation, error) {
	if m.topology == nil {
		return nil, fmt.Errorf("%w; set [modules.nautobot.topology]", topology.ErrRackNamingNotConfigured)
	}
	return m.topology.hostLocationsFor(ctx, hostnames)
}

var errTopologyNotConfigured = errors.New("nautobot topology is not configured; set [modules.nautobot.topology]")

// newDomainBlock builds a block; for nautobot a block is a domain.
func newDomainBlock(index int, name string, hostnames []string) *topology.Block {
	block := topology.NewBlock(index, name, "", hostnames)
	block.DomainName = name
	return block
}

// topologyBlockRow is one block reassembled from nautobot_topology_nodes rows.
// Block index is not stored: blocks are keyed by domain name, and the index is
// just the block's position in the name-ordered read.
type topologyBlockRow struct {
	DomainName string    `db:"domain_name"`
	Hostnames  []string  `db:"hostnames"`
	UpdatedAt  time.Time `db:"updated_at"`
}

// errNoTopologyPool rejects a missing pool at use, as an error rather than a
// panic, as the kv and gdco modules do.
var errNoTopologyPool = errors.New("nautobot topology database pool not configured")

// getTopology reads every synced block for this tenant into a fresh Topology
// per call: Topology indexes hostnames lazily, so sharing one would race.
func (p *topologyProvider) getTopology(ctx context.Context) (*topology.Topology, error) {
	if p.pool == nil {
		return nil, errNoTopologyPool
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := p.pool.Query(ctx, `
		SELECT domain_name, array_agg(hostname ORDER BY hostname) AS hostnames, max(updated_at) AS updated_at
		FROM nautobot_topology_nodes
		WHERE tenant_uuid = @tenant_uuid
		GROUP BY domain_name
		ORDER BY domain_name`, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to query nautobot topology blocks: %w", err)
	}

	scanned, err := pgx.CollectRows(rows, pgx.RowToStructByName[topologyBlockRow])
	if err != nil {
		return nil, fmt.Errorf("failed to read nautobot topology blocks: %w", err)
	}

	top := &topology.Topology{Blocks: make([]*topology.Block, 0, len(scanned))}
	for i, row := range scanned {
		top.Blocks = append(top.Blocks, newDomainBlock(i, row.DomainName, row.Hostnames))
		// Rows are rewritten together, so any row's updated_at is the sync time.
		top.SyncedAt = row.UpdatedAt
	}
	return top, nil
}

// hostLocationRow is one placed host as nautobot_topology_nodes stores it
type hostLocationRow struct {
	Hostname   string `db:"hostname"`
	DomainName string `db:"domain_name"`
	Rack       string `db:"rack"`
}

// hostLocationsQuery is the one query that places hosts. A host Nautobot lists
// in two domains takes the first domain by name, and every reader goes through
// here so they cannot disagree. The hostname filter is appended rather than
// written as an "@hostnames IS NULL OR" branch: a parameterised OR can keep
// the planner off the (tenant_uuid, hostname) index once pgx switches to a
// generic plan
const (
	hostLocationsQuery = `
		SELECT DISTINCT ON (hostname) hostname, domain_name, rack
		FROM nautobot_topology_nodes
		WHERE tenant_uuid = @tenant_uuid`
	hostLocationsFilter = `
		AND hostname = ANY(@hostnames)`
	hostLocationsOrder = `
		ORDER BY hostname, domain_name`
)

// allHostLocations places every host in this tenant's synced topology
func (p *topologyProvider) allHostLocations(ctx context.Context) (map[string]topology.NodeLocation, error) {
	return p.queryHostLocations(ctx, hostLocationsQuery+hostLocationsOrder, pgx.NamedArgs{})
}

// hostLocationsFor places the given hosts; a host the synced topology does not
// list is absent, and no hostnames asked means none answered without a query
func (p *topologyProvider) hostLocationsFor(ctx context.Context, hostnames []string) (map[string]topology.NodeLocation, error) {
	if len(hostnames) == 0 {
		return map[string]topology.NodeLocation{}, nil
	}
	return p.queryHostLocations(ctx, hostLocationsQuery+hostLocationsFilter+hostLocationsOrder, pgx.NamedArgs{"hostnames": hostnames})
}

func (p *topologyProvider) queryHostLocations(ctx context.Context, query string, args pgx.NamedArgs) (map[string]topology.NodeLocation, error) {
	if p.pool == nil {
		return nil, errNoTopologyPool
	}
	args["tenant_uuid"] = tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := p.pool.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query nautobot topology locations: %w", err)
	}
	scanned, err := pgx.CollectRows(rows, pgx.RowToStructByName[hostLocationRow])
	if err != nil {
		return nil, fmt.Errorf("failed to read nautobot topology locations: %w", err)
	}

	locations := make(map[string]topology.NodeLocation, len(scanned))
	for _, row := range scanned {
		locations[row.Hostname] = topology.NodeLocation{NodeName: row.Hostname, DomainName: row.DomainName, RackName: row.Rack}
	}
	return locations, nil
}

// getDomainName answers from the synced snapshot, never Nautobot, and is
// strictly current: a host Nautobot no longer lists misses with the sentinel.
// Attributing departed hosts is deliberately unsupported — the "departed
// domain" derivation the history pages use is slurm-graduation-specific and
// needs its own rework before nautobot grows an equivalent.
//
// Callers (domains summary, burnup, run analysis) invoke this once per host in
// a census, so it must stay a single cheap lookup — no member-list aggregation.
func (p *topologyProvider) getDomainName(ctx context.Context, hostname string) (string, error) {
	location, err := p.getNodeLocation(ctx, hostname)
	if err != nil {
		return "", err
	}
	return location.DomainName, nil
}

// getNodeLocation is the single-host form of getNodeLocations, with the same
// miss contract as getDomainName: a wrapped ErrNoDomainForHostname for a host
// Nautobot does not list, and no sentinel on a query failure.
func (p *topologyProvider) getNodeLocation(ctx context.Context, hostname string) (topology.NodeLocation, error) {
	locations, err := p.hostLocationsFor(ctx, []string{hostname})
	if err != nil {
		return topology.NodeLocation{}, fmt.Errorf("hostname %q: %w", hostname, err)
	}
	location, ok := locations[hostname]
	if !ok {
		return topology.NodeLocation{}, fmt.Errorf("%w: no NVLink domain lists %q as a member", topology.ErrNoDomainForHostname, hostname)
	}
	return location, nil
}

// getNodeLocations reads each host's domain and rack placement, in hostname
// order so callers see a stable list
func (p *topologyProvider) getNodeLocations(ctx context.Context) ([]topology.NodeLocation, error) {
	locations, err := p.allHostLocations(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]topology.NodeLocation, 0, len(locations))
	for _, hostname := range slices.Sorted(maps.Keys(locations)) {
		result = append(result, locations[hostname])
	}
	return result, nil
}

// getHostnamesInDomain enumerates the domain containing a hostname: departed
// hosts must not reappear here. A miss wraps ErrNoDomainForHostname; a query
// failure does not, so callers can skip unlisted machines while an outage
// propagates.
func (p *topologyProvider) getHostnamesInDomain(ctx context.Context, hostname string) ([]string, error) {
	if p.pool == nil {
		return nil, errNoTopologyPool
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Nautobot can list one host in two domains, so the inner lookup needs an
	// order; the first domain by name wins, matching the other read paths. The
	// outer query enumerates that domain's full member list.
	rows, err := p.pool.Query(ctx, `
		SELECT hostname
		FROM nautobot_topology_nodes
		WHERE tenant_uuid = @tenant_uuid AND domain_name = (
			SELECT domain_name FROM nautobot_topology_nodes
			WHERE tenant_uuid = @tenant_uuid AND hostname = @hostname
			ORDER BY domain_name
			LIMIT 1)
		ORDER BY hostname`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"hostname":    hostname,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query nautobot topology domain members for hostname %q: %w", hostname, err)
	}

	hostnames, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to read nautobot topology domain members for hostname %q: %w", hostname, err)
	}
	if len(hostnames) == 0 {
		return nil, fmt.Errorf("%w: no NVLink domain lists %q as a member", topology.ErrNoDomainForHostname, hostname)
	}
	return hostnames, nil
}
