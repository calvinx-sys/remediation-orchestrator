// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"html/template"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestTimelineHistoryPreservesIDsAndPrecision(t *testing.T) {
	base := time.Date(2026, time.October, 22, 10, 0, 0, 0, time.UTC)
	events := []*history.NodeHistory{
		{ID: 5, OccurredAt: base.Add(time.Second + 200*time.Nanosecond), EventType: history.ASSIGNED_TO_ENGINEER},
		{ID: 4, OccurredAt: base.Add(time.Second + 200*time.Nanosecond), EventType: history.AUTOMATED_REMEDIATION},
		{ID: 3, OccurredAt: base.Add(300 * time.Nanosecond), EventType: history.DIAGNOSED},
		{ID: 2, OccurredAt: base.Add(200 * time.Nanosecond), EventType: history.VALIDATION},
		{ID: 1, OccurredAt: base.Add(100 * time.Nanosecond), EventType: history.ENTERED_BREAKFIX},
	}
	original := append([]*history.NodeHistory(nil), events...)
	wantIDs := []string{"5", "4", "3", "2", "1"}
	wantTypes := []string{
		history.ASSIGNED_TO_ENGINEER,
		history.AUTOMATED_REMEDIATION,
		history.DIAGNOSED,
		history.VALIDATION,
		history.ENTERED_BREAKFIX,
	}
	wantTimestamps := []string{
		"2026-10-22T10:00:01.0000002Z",
		"2026-10-22T10:00:01.0000002Z",
		"2026-10-22T10:00:00.0000003Z",
		"2026-10-22T10:00:00.0000002Z",
		"2026-10-22T10:00:00.0000001Z",
	}
	for _, tc := range []struct {
		name   string
		render func([]*history.NodeHistory) template.HTML
	}{
		{"overview", generateTimelineHTML},
		{"node", generateExpandedTimelineHTML},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(string(tc.render(events))))
			if err != nil {
				t.Fatal(err)
			}
			var gotIDs, gotTypes, gotTimestamps []string
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.ElementNode && n.Data == "timeline-event" {
					for _, attr := range n.Attr {
						switch attr.Key {
						case "event-id":
							gotIDs = append(gotIDs, attr.Val)
						case "event-type":
							gotTypes = append(gotTypes, attr.Val)
						case "timestamp":
							gotTimestamps = append(gotTimestamps, attr.Val)
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Errorf("event IDs = %v, want %v", gotIDs, wantIDs)
			}
			if !reflect.DeepEqual(gotTypes, wantTypes) {
				t.Errorf("event order = %v, want %v", gotTypes, wantTypes)
			}
			if !reflect.DeepEqual(gotTimestamps, wantTimestamps) {
				t.Errorf("timestamps = %v, want %v", gotTimestamps, wantTimestamps)
			}
			if !reflect.DeepEqual(events, original) {
				t.Error("rendering changed the caller's event order")
			}
		})
	}
}

func TestHistoryFormattersKeepMarkupAsData(t *testing.T) {
	key := `key" onmouseover="alert(1)`
	value := `<img src=x onerror="alert(2)"> & 'value'`
	ticket := `ISSUE-1"><svg onload="alert(3)">`
	baseURL := `https://tickets.example.com/view?source="history"&id=`
	for _, tc := range []struct {
		name string
		html template.HTML
		text string
		attr string
		want string
	}{
		{"tags", tagsFormatter(map[string]string{key: value}), key + ": " + value, "title", key + ": " + value},
		{"invalid ticket", makeTicketKeyFormatter(map[string]ticketSettings{"ISSUE-": {BaseURL: baseURL}})(ticket), ticket, "", ""},
		{"unlinked ticket", makeTicketKeyFormatter(nil)(ticket), ticket, "", ""},
		{"missing base URL", makeTicketKeyFormatter(map[string]ticketSettings{"": {}})("123456"), "123456", "", ""},
		{"missing ticket ID", makeTicketKeyFormatter(map[string]ticketSettings{"": {BaseURL: baseURL}})(""), "", "", ""},
		{"ordinary ticket", makeTicketKeyFormatter(map[string]ticketSettings{"ISSUE-": {BaseURL: baseURL}})("ISSUE-42"), "ISSUE-42", "href", baseURL + "ISSUE-42"},
		{"numeric provider ticket", makeTicketKeyFormatter(map[string]ticketSettings{"": {BaseURL: baseURL}})("123456"), "123456", "href", baseURL + "123456"},
		{"UUID provider ticket", makeTicketKeyFormatter(map[string]ticketSettings{"": {BaseURL: baseURL}})("123e4567-e89b-12d3-a456-426614174000"), "123e4567-e89b-12d3-a456-426614174000", "href", baseURL + "123e4567-e89b-12d3-a456-426614174000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(string(tc.html)))
			if err != nil {
				t.Fatal(err)
			}
			var text strings.Builder
			var attrCount int
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.TextNode {
					text.WriteString(n.Data)
				}
				if n.Type == html.ElementNode {
					if n.Data == "a" && tc.attr != "href" {
						t.Error("invalid or unconfigured ticket became a link")
					}
					switch n.Data {
					case "html", "head", "body", "div", "span", "u", "a":
					default:
						t.Errorf("unexpected element %s", n.Data)
					}
					for _, attr := range n.Attr {
						if strings.HasPrefix(attr.Key, "on") {
							t.Errorf("unexpected event attribute %s", attr.Key)
						}
						if attr.Key == tc.attr {
							attrCount++
							if attr.Val != tc.want {
								t.Errorf("%s = %q, want %q", tc.attr, attr.Val, tc.want)
							}
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if strings.TrimSpace(text.String()) != tc.text {
				t.Errorf("text = %q, want %q", text.String(), tc.text)
			}
			if tc.attr != "" && attrCount != 1 {
				t.Errorf("got %d %s attributes, want one", attrCount, tc.attr)
			}
		})
	}
}

func TestTimelineRenderersKeepEventTypeAsAttributeData(t *testing.T) {
	eventType := `DIAGNOSED" onmouseover="alert(1)`
	events := []*history.NodeHistory{{ID: 1, OccurredAt: time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC), EventType: eventType}}
	for _, tc := range []struct {
		name   string
		render func([]*history.NodeHistory) template.HTML
	}{
		{"overview", generateTimelineHTML},
		{"node", generateExpandedTimelineHTML},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(string(tc.render(events))))
			if err != nil {
				t.Fatal(err)
			}
			var gotTypes []string
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.ElementNode {
					for _, attr := range n.Attr {
						if strings.HasPrefix(attr.Key, "on") {
							t.Errorf("unexpected event attribute %s on %s", attr.Key, n.Data)
						}
						if n.Data == "timeline-event" && attr.Key == "event-type" {
							gotTypes = append(gotTypes, attr.Val)
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if !reflect.DeepEqual(gotTypes, []string{eventType}) {
				t.Errorf("event-type attributes = %q, want %q", gotTypes, []string{eventType})
			}
		})
	}
}

func TestGetTicketPrefixURLMapIncludesUnprefixedProvider(t *testing.T) {
	providerBaseURL := "https://provider.example.com/tickets/"
	ticketMap := getTicketPrefixURLMap(&ModuleConfig{ProviderIssueBaseURL: providerBaseURL})
	settings, ok := ticketMap[""]
	if !ok {
		t.Fatal("unprefixed provider mapping is missing")
	}
	if settings.BaseURL != providerBaseURL || !settings.IsProvider {
		t.Errorf("provider settings = %+v", settings)
	}
}

func TestFilterTableRows_NodeListSyntax(t *testing.T) {
	baseTime := time.Now()
	events := []*history.NodeHistory{
		{
			Hostname:   "node001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "node002",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "node003",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "compute001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "gpu005",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
	}

	tests := []struct {
		name         string
		filters      map[string]string
		wantCount    int
		wantHostname []string
	}{
		{
			name:         "no filter",
			filters:      map[string]string{},
			wantCount:    5,
			wantHostname: []string{"node001", "node002", "node003", "compute001", "gpu005"},
		},
		{
			name:         "node list range filter",
			filters:      map[string]string{"hostname": "node[001-003]"},
			wantCount:    3,
			wantHostname: []string{"node001", "node002", "node003"},
		},
		{
			name:         "node list single value",
			filters:      map[string]string{"hostname": "node[001]"},
			wantCount:    1,
			wantHostname: []string{"node001"},
		},
		{
			name:         "node list comma-separated",
			filters:      map[string]string{"hostname": "node[001,003]"},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name:         "node list comma-separated with partial completion",
			filters:      map[string]string{"hostname": "de[001,003]"},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name:         "simple substring filter",
			filters:      map[string]string{"hostname": "node"},
			wantCount:    3,
			wantHostname: []string{"node001", "node002", "node003"},
		},
		{
			name:         "substring filter matching multiple prefixes",
			filters:      map[string]string{"hostname": "0"},
			wantCount:    5,
			wantHostname: []string{"node001", "node002", "node003", "compute001", "gpu005"},
		},
		{
			name:         "no matches",
			filters:      map[string]string{"hostname": "node[999]"},
			wantCount:    0,
			wantHostname: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := filterTableRows(events, tt.filters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(result) != tt.wantCount {
				t.Errorf("filterTableRows() count = %d, want %d", len(result), tt.wantCount)
			}

			var gotHostnames []string
			for _, e := range result {
				gotHostnames = append(gotHostnames, e.Hostname)
			}

			// Handle empty slice comparisons
			if len(gotHostnames) == 0 && len(tt.wantHostname) == 0 {
				return
			}

			sort.Strings(gotHostnames)
			sort.Strings(tt.wantHostname)

			if !reflect.DeepEqual(gotHostnames, tt.wantHostname) {
				t.Errorf("filterTableRows() hostnames = %v, want %v", gotHostnames, tt.wantHostname)
			}
		})
	}
}

func TestFilterTableRows_NodeListSyntax_MultipleFilters(t *testing.T) {
	baseTime := time.Now()
	events := []*history.NodeHistory{
		{
			Hostname:   "node001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-123"},
		},
		{
			Hostname:   "node002",
			OccurredAt: baseTime,
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-124"},
		},
		{
			Hostname:   "node003",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-125"},
		},
	}

	tests := []struct {
		name         string
		filters      map[string]string
		wantCount    int
		wantHostname []string
	}{
		{
			name: "hostname node list + event type filter",
			filters: map[string]string{
				"hostname":   "node[001-003]",
				"event_type": history.ENTERED_BREAKFIX,
			},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name: "hostname node list + ticket filter",
			filters: map[string]string{
				"hostname":   "node[001-002]",
				"ticket_key": "123",
			},
			wantCount:    1,
			wantHostname: []string{"node001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := filterTableRows(events, tt.filters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(result) != tt.wantCount {
				t.Errorf("filterTableRows() count = %d, want %d", len(result), tt.wantCount)
			}

			var gotHostnames []string
			for _, e := range result {
				gotHostnames = append(gotHostnames, e.Hostname)
			}

			// Handle empty slice comparisons
			if len(gotHostnames) == 0 && len(tt.wantHostname) == 0 {
				return
			}

			sort.Strings(gotHostnames)
			sort.Strings(tt.wantHostname)

			if !reflect.DeepEqual(gotHostnames, tt.wantHostname) {
				t.Errorf("filterTableRows() hostnames = %v, want %v", gotHostnames, tt.wantHostname)
			}
		})
	}
}

func TestDetermineOwnerFromEventType_Repair(t *testing.T) {
	owner := determineOwnerFromEventType(history.REPAIR)
	if owner != "automation" {
		t.Fatalf("expected owner automation for %s, got %s", history.REPAIR, owner)
	}
}

func TestDetermineOwnerFromEventType(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		want      string
	}{
		{name: "provider", eventType: history.ASSIGNED_TO_PROVIDER, want: "provider"},
		{name: "engineer", eventType: history.ASSIGNED_TO_ENGINEER, want: "engineer"},
		{name: "operator", eventType: history.ASSIGNED_TO_OPERATOR, want: "operator"},
		{name: "automation", eventType: history.DIAGNOSED, want: "automation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := determineOwnerFromEventType(tt.eventType); got != tt.want {
				t.Errorf("determineOwnerFromEventType() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGenerateExpandedTimelineHTMLProviderLane(t *testing.T) {
	events := []*history.NodeHistory{{
		OccurredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EventType:  history.ASSIGNED_TO_PROVIDER,
	}}

	got := string(generateExpandedTimelineHTML(events))
	if !strings.Contains(got, `<expanded-timeline>`) {
		t.Errorf("expanded timeline opening tag missing: %s", got)
	}
	if strings.Contains(got, "provider-owner") {
		t.Errorf("expanded timeline contains removed provider-owner attribute: %s", got)
	}
	if !strings.Contains(got, `owner="provider"`) {
		t.Errorf("expanded timeline provider event has wrong lane identity: %s", got)
	}
	if strings.Contains(got, `color=`) {
		t.Errorf("expanded timeline overrides the timeline-event color: %s", got)
	}
}

func TestGenerateTimelineHTMLUsesTimelineEventColor(t *testing.T) {
	events := []*history.NodeHistory{{
		OccurredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EventType:  history.DIAGNOSED,
	}}

	got := string(generateTimelineHTML(events))
	if !strings.Contains(got, `event-type="DIAGNOSED"`) {
		t.Errorf("timeline event type missing: %s", got)
	}
	if strings.Contains(got, `color=`) {
		t.Errorf("timeline overrides the timeline-event color: %s", got)
	}
}
