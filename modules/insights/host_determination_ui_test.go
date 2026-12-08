// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestHostDeterminationTicketMarkupIsText(t *testing.T) {
	baseURL := `https://tickets.example.com/view?id=`
	for _, tc := range []struct {
		name, ticket  string
		unprefixedMap bool
		linked        bool
	}{
		{name: "markup", ticket: `ISSUE-1"><img src=x onerror="alert(1)"> & 'quoted'`},
		{name: "path traversal", ticket: "ISSUE-1/../../other"},
		{name: "ordinary ticket", ticket: "ISSUE-42", linked: true},
		{name: "numeric provider ticket", ticket: "123456", unprefixedMap: true, linked: true},
		{name: "UUID provider ticket", ticket: "123e4567-e89b-12d3-a456-426614174000", unprefixedMap: true, linked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ticket := tc.ticket
			page := &hostDeterminationPage{determinationData: []*HostDetermination{{Hostname: "example-node", Ticket: ticket}}}
			prefix := "ISSUE-"
			if tc.unprefixedMap {
				prefix = ""
			}
			ticketMap := map[string]history.TicketSettings{prefix: {BaseURL: baseURL}}
			table, err := page.getHostDeterminationTable(ticketMap)
			if err != nil {
				t.Fatal(err)
			}
			rendered, err := table.RenderWithRequest(httptest.NewRequest("GET", "/insights/host-determination", nil))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := html.Parse(strings.NewReader(string(rendered)))
			if err != nil {
				t.Fatal(err)
			}
			foundText, foundLink := false, false
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.TextNode && strings.TrimSpace(n.Data) == ticket {
					foundText = true
				}
				if n.Type == html.ElementNode {
					if n.Data == "img" {
						t.Error("ticket injected an image element")
					}
					for _, attr := range n.Attr {
						if attr.Key == "onerror" {
							t.Error("ticket injected an event handler")
						}
						if n.Data == "a" && attr.Key == "href" && attr.Val == baseURL+ticket {
							foundLink = true
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if !foundText {
				t.Error("literal ticket text was not preserved")
			}
			if foundLink != tc.linked {
				t.Errorf("ticket link present = %v, want %v", foundLink, tc.linked)
			}
		})
	}
}

func TestHostDeterminationIrregularityDialogIDIsAttributeData(t *testing.T) {
	irregularity := `NO_WORKFLOW" onmouseover="alert(1)`
	page := &hostDeterminationPage{
		determinationData: []*HostDetermination{{ClusterID: "cluster-a", Hostname: "example-node"}},
		irregularData:     []*IrregularHost{{ClusterID: "cluster-a", Hostname: "example-node", Irregularity: irregularity}},
	}
	table, err := page.getHostDeterminationTable(nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := table.RenderWithRequest(httptest.NewRequest("GET", "/insights/host-determination", nil))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := html.Parse(strings.NewReader(string(rendered)))
	if err != nil {
		t.Fatal(err)
	}
	var dialogIDs []string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			for _, attr := range n.Attr {
				if attr.Key == "onmouseover" {
					t.Errorf("irregularity injected an event handler on %s", n.Data)
				}
				if attr.Key == "data-dialog-id" {
					dialogIDs = append(dialogIDs, attr.Val)
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(doc)
	want := "irregularity-dialog-" + irregularity
	if len(dialogIDs) != 1 || dialogIDs[0] != want {
		t.Errorf("data-dialog-id values = %q, want [%q]", dialogIDs, want)
	}
}

func TestHostDeterminationBadgesFilterTable(t *testing.T) {
	page := &hostDeterminationPage{
		determinationData: []*HostDetermination{
			{Determination: DeterminationBroken},
			{Determination: DeterminationHealthy},
			{Determination: DeterminationUnattended},
		},
		irregularData:  []*IrregularHost{{}},
		recidivismData: []*RecidivousHost{{}},
	}

	badges := string(page.getBadges())
	for _, filter := range []string{
		DeterminationBroken,
		DeterminationHealthy,
		DeterminationUnattended,
		"IRREGULAR",
		"RECIDIVIST",
	} {
		if !strings.Contains(badges, `data-determination-filter="`+filter+`"`) {
			t.Errorf("badges do not expose determination filter %q", filter)
		}
	}
	if got, want := strings.Count(badges, `role="button" tabindex="0"`), 5; got != want {
		t.Errorf("keyboard-accessible badge count = %d, want %d", got, want)
	}
	if got, want := strings.Count(badges, `data-shared-tooltip-id="host-det-badge-tooltip"`), 3; got != want {
		t.Errorf("delegated tooltip badge count = %d, want %d", got, want)
	}
	if strings.Contains(badges, `interestfor=`) {
		t.Error("determination badges use invalid interestfor invokers")
	}
}

func TestHostDeterminationTableHasResizableColumns(t *testing.T) {
	page := &hostDeterminationPage{
		determinationData: []*HostDetermination{{Hostname: "example-node"}},
	}
	table, err := page.getHostDeterminationTable(nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := table.RenderWithRequest(httptest.NewRequest("GET", "/insights/host-determination", nil))
	if err != nil {
		t.Fatal(err)
	}

	markup := string(rendered)
	if !strings.Contains(markup, "data-resizable-columns") {
		t.Error("table does not enable resizable columns")
	}
	if !strings.Contains(markup, "data-col-resize-handle") {
		t.Error("table does not render column resize handles")
	}
}
