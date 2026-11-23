// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const domainThresholdOverridesTableID = "screentest-domain-threshold-overrides-table"

type domainThresholdOverridesPanelView struct {
	PipelineName   string
	DomainName     string
	Hostnames      []string
	NodeCount      int
	PhasesJSON     string
	ActiveCount    int
	OverridesTable template.HTML
}

type domainThresholdOverridesPanel struct {
	pipeline    pipeline.PipelineRegistration
	domainName  string
	hostnames   []string
	phasesJSON  string
	activeCount int
	table       *htmlutil.Table
}

func (m *Module) newDomainThresholdOverridesPanel(ctx context.Context, domainName string, hostnames []string, spec pipeline.PipelineRegistration) (*domainThresholdOverridesPanel, error) {
	domainOverrides, err := pipeline.GetLatestPipelineDomainThresholdOverridesForDomain(ctx, m.pool, pipeline.GetLatestPipelineDomainThresholdOverridesForDomainArgs{
		Scope:      spec.Scope,
		DomainName: domainName,
	})
	if err != nil {
		return nil, fmt.Errorf("get threshold overrides for Domain %q: %w", domainName, err)
	}
	phases, err := m.thresholdOverridePhases(ctx, spec.Scope)
	if err != nil {
		return nil, err
	}
	phasesJSON, err := json.Marshal(phases)
	if err != nil {
		return nil, fmt.Errorf("encode threshold override phases: %w", err)
	}
	overrides := domainOverrides.Overrides
	activeCount := 0
	for _, override := range overrides {
		if override.Active() {
			activeCount++
		}
	}
	phaseIndex := func(phase pipeline.PhaseType) int {
		return slices.Index(phases, phase)
	}
	slices.SortFunc(overrides, func(a, b pipeline.PipelineDomainThresholdOverride) int {
		if a.Active() != b.Active() {
			if a.Active() {
				return -1
			}
			return 1
		}
		return cmp.Compare(phaseIndex(a.Phase), phaseIndex(b.Phase))
	})
	table, err := newDomainThresholdOverridesTable(ctx, domainName, overrides, spec)
	if err != nil {
		return nil, fmt.Errorf("create threshold overrides table: %w", err)
	}
	return &domainThresholdOverridesPanel{
		pipeline:    spec,
		domainName:  domainName,
		hostnames:   slices.Clone(hostnames),
		phasesJSON:  string(phasesJSON),
		activeCount: activeCount,
		table:       table,
	}, nil
}

func (p *domainThresholdOverridesPanel) serveTableRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("HX-Target") != "table-content-"+domainThresholdOverridesTableID {
		return false
	}
	w.Header().Set("X-Active-Threshold-Override-Count", strconv.Itoa(p.activeCount))
	p.table.ServeHTTP(w, r)
	return true
}

func (p *domainThresholdOverridesPanel) view(r *http.Request) (domainThresholdOverridesPanelView, error) {
	overrideRequest := r.Clone(r.Context())
	overrideRequestURL := *r.URL
	query := url.Values{}
	for _, key := range []string{tenant.QueryParam, "tab", showPreResetRunsParam} {
		if value := r.URL.Query().Get(key); value != "" {
			query.Set(key, value)
		}
	}
	query.Set(screenTestPipelineQueryParam, p.pipeline.Name)
	overrideRequestURL.RawQuery = query.Encode()
	overrideRequest.URL = &overrideRequestURL
	// The status table may have parsed the original query already.
	overrideRequest.Form = nil
	overrideRequest.PostForm = nil
	overridesTable, err := p.table.RenderWithRequest(overrideRequest)
	if err != nil {
		return domainThresholdOverridesPanelView{}, fmt.Errorf("render threshold overrides table: %w", err)
	}
	return domainThresholdOverridesPanelView{
		PipelineName:   p.pipeline.Name,
		DomainName:     p.domainName,
		Hostnames:      p.hostnames,
		NodeCount:      len(p.hostnames),
		PhasesJSON:     p.phasesJSON,
		ActiveCount:    p.activeCount,
		OverridesTable: overridesTable,
	}, nil
}

func newDomainThresholdOverridesTable(ctx context.Context, domain string, overrides []pipeline.PipelineDomainThresholdOverride, spec pipeline.PipelineRegistration) (*htmlutil.Table, error) {
	rows := make([]any, len(overrides))
	for i := range overrides {
		rows[i] = map[string]any{
			"override_id":        overrides[i].ID,
			"phase":              overrides[i].Phase,
			"status":             overrides[i],
			"active":             overrides[i].Active(),
			"override_min_nodes": overrides[i].MinNodes,
			"created_by":         overrides[i].CreatedBy,
			"created_at":         overrides[i].CreatedAt,
			"reason":             overrides[i].OverrideReason,
		}
	}
	var rowContextMenuActions []htmlutil.RowAction
	if rbac.Allowed(ctx, ScopeScreentestManage) {
		rowContextMenuActions = []htmlutil.RowAction{{
			IconName: "cancel",
			Label:    "Revoke",
			Status:   htmlutil.RowActionStatusDanger,
			Hidden: func(row any) bool {
				fields, ok := row.(map[string]any)
				if !ok {
					return true
				}
				active, ok := fields["active"].(bool)
				return !ok || !active
			},
			HtmlAttrs: func(row any) map[string]string {
				fields, ok := row.(map[string]any)
				if !ok {
					return nil
				}
				overrideID, idOK := fields["override_id"].(int64)
				phase, phaseOK := fields["phase"].(pipeline.PhaseType)
				if !idOK || overrideID <= 0 || !phaseOK || phase == pipeline.PhaseNone {
					return nil
				}
				id := strconv.FormatInt(overrideID, 10)
				return map[string]string{
					"data-revoke-threshold-override": "",
					"data-override-id":               id,
					"data-override-phase":            string(phase),
					"data-override-pipeline":         spec.Name,
				}
			},
		}}
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               domainThresholdOverridesTableID,
		BasePath:         "/screen-test/domain/" + url.PathEscape(domain),
		HidePagination:   true,
		Compact:          true,
		EmptyPlaceholder: "No threshold overrides have been created for this domain.",
		ExtraQueryParams: []string{tenant.QueryParam, "tab", screenTestPipelineQueryParam, showPreResetRunsParam},
		ResizableColumns: true,
		Columns: []htmlutil.Column{
			{ID: "phase", Header: "Phase", Field: "phase"},
			{ID: "status", Header: "Status", Field: "status", MinWidth: "235px", WrapContent: true},
			{ID: "override_min_nodes", Header: "Override minimum", Field: "override_min_nodes", Width: "155px"},
			{ID: "created_by", Header: "Created by", Field: "created_by", MinWidth: "180px"},
			{ID: "created_at", Header: "Created", Field: "created_at", Width: htmlutil.TimestampColumnWidth},
			{ID: "reason", Header: "Reason", Field: "reason", MinWidth: "240px", WrapContent: true},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"phase":      formatDomainThresholdOverridePhase,
			"status":     formatDomainThresholdOverrideStatus,
			"created_at": formatDomainThresholdOverrideCreatedAt,
		},
		RowClassFormatter: func(row any, _ []any) string {
			fields, ok := row.(map[string]any)
			if !ok {
				return ""
			}
			if active, ok := fields["active"].(bool); ok && !active {
				return "threshold-override-terminal"
			}
			return ""
		},
		RowContextMenuActions: rowContextMenuActions,
	}, htmlutil.FuncDataProvider(func(_ context.Context, _ htmlutil.TableRequest) (htmlutil.TableData, error) {
		return htmlutil.TableData{Rows: rows, TotalItems: len(rows)}, nil
	}))
}

func formatDomainThresholdOverridePhase(value any) template.HTML {
	phase, ok := value.(pipeline.PhaseType)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	return template.HTML(fmt.Sprintf(`<nve-tag readonly>%s override</nve-tag>`, template.HTMLEscapeString(string(phase))))
}

func formatDomainThresholdOverrideStatus(value any) template.HTML {
	override, ok := value.(pipeline.PipelineDomainThresholdOverride)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	if override.Active() {
		return `<nve-badge status="finished">Active</nve-badge>`
	}

	var b strings.Builder
	b.WriteString(`<div nve-layout="column gap:xs">`)
	if override.UsedAt != nil {
		b.WriteString(`<nve-badge color="gray-slate">Used</nve-badge><span nve-text="body sm muted">Consumed `)
		b.WriteString(string(htmlutil.RenderTime(*override.UsedAt)))
		b.WriteString(`</span>`)
	} else if override.InvalidatedAt != nil {
		b.WriteString(`<nve-badge color="gray-slate">Invalidated</nve-badge><span nve-text="body sm muted">Ended `)
		b.WriteString(string(htmlutil.RenderTime(*override.InvalidatedAt)))
		b.WriteString(`</span>`)
		if override.InvalidatedReason != "" {
			b.WriteString(`<span nve-text="body sm muted">`)
			b.WriteString(template.HTMLEscapeString(override.InvalidatedReason))
			b.WriteString(`</span>`)
		}
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

func formatDomainThresholdOverrideCreatedAt(value any) template.HTML {
	createdAt, ok := value.(time.Time)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	return htmlutil.RenderTime(createdAt)
}
