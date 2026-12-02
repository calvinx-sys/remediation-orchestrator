// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package htmlutil

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "embed"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/userpreference"
)

//go:embed templates/table.html
var tableTemplateContent string

var (
	TimestampColumnWidth                = "165px"
	TimestampDateWithoutTimeColumnWidth = "120px"
	TemporalWorkflowIDColumnWidth       = "320px"
	TemporalButtonsColumnWidth          = "180px"
	TemporalStatusColumnWidth           = "175px"
	UuidColumnWidth                     = "290px"
	DurationColumnWidth                 = "110px"
	EventTypeColumnWidth                = "200px"
)

// TemporalWorkflowStatusEnumOptions provides standard filter options for Temporal workflow status columns.
var TemporalWorkflowStatusEnumOptions = map[string]string{
	"RUNNING":          "Running",
	"COMPLETED":        "Completed",
	"FAILED":           "Failed",
	"TERMINATED":       "Terminated",
	"CANCELED":         "Canceled",
	"TIMED_OUT":        "Timed Out",
	"CONTINUED_AS_NEW": "Continued As New",
	"EXPIRED":          "Expired",
}

// RegexFilterDescription should be used as the FilterDescription for any text column that supports regex filtering.
const RegexFilterDescription = "case-insensitive regex (e.g. ^foo, foo|bar). To match literal brackets, escape them: \\[T\\]"

// Table types and constants

// SortDirection is the direction of table column sorting.
type SortDirection string

const (
	SortAsc  SortDirection = "asc"
	SortDesc SortDirection = "desc"
)

// SortOption defines a column sorting configuration
type SortOption struct {
	Column    string
	Direction SortDirection
}

// Column defines a table column with its properties
type Column struct {
	ID                                   string            // Unique identifier for the column
	Header                               string            // Display text for column header
	HeaderHTML                           template.HTML     // HTML content for column header (takes precedence over Header)
	Field                                string            // Field name to access data (supports dotted notation)
	Sortable                             bool              // Whether column is sortable
	Filterable                           bool              // Whether column is filterable
	FilterType                           string            // Type of filter input ("text", "select")
	FilterDescription                    string            // Optional description text shown below filter input (as nve-control-message)
	EnumOptions                          map[string]string // Options for enum dropdown (value -> display text, unordered - for backward compatibility)
	MultiSelectFilter                    bool              // If true, render enum filter as multi-select (nve-select multiple) instead of single-select dropdown
	QuickFilterOptions                   []QuickFilterOpt  // Options for quick filter dropdown (ordered, with encoded filter values)
	QuickFilter                          bool              // If true, show inline icon-based dropdown filter in header (only for select type)
	QuickFilterTooltip                   string            // Tooltip text for quick filter icon (e.g., "Filter by count", "Filter by prefix")
	Width                                string            // Optional CSS fixed width for columns that need a fixed width
	RenderWidth                          string            // Keeps saved overrides separate from Width so reset restores the configured value
	MinWidth                             string            // Optional CSS min-width for auto-width columns that need a lower bound but should still grow
	MaxWidth                             string            // Optional CSS max-width for auto-width columns that need an upper bound but should still shrink
	Class                                string            // Optional CSS class
	CellHorizontalPadding                string            // Optional CSS horizontal padding for cells (e.g., "var(--nve-ref-size-100)"); vertical padding is always 0
	ShowCopyButtonWithFullContentTooltip bool              // Whether to show the full content in a toggletip
	CopyValue                            func(any) string  // Optional function to extract copy-friendly text from value (for complex types)
	WrapContent                          bool              // Whether content should wrap instead of truncate
	ShowInlineFilterButton               bool              // Whether to show an inline filter button that filters by this cell's value
	Href                                 HrefFormatter     // Function to generate href for cell content (wraps content in anchor tag)
	HrefTarget                           string            // Target attribute for the anchor (e.g., "_blank")
	Pinned                               bool              // Pinned columns are always visible and excluded from the column toggle dropdown
	HiddenByDefault                      bool              // Column is hidden on first visit (user can unhide via column toggle)
	Groupable                            bool              // Whether this column can be used for row grouping
	DefaultFilterValue                   string            // Filter value applied when the request carries none for this column. Pair with an explicit "all"-style enum value so users can override; a cleared (empty) filter re-applies the default.
	GroupByPattern                       string            // PostgreSQL regex with capture group for group key extraction. Empty = exact match.
	GroupByLabel                         string            // Label for group-by dropdown/header. Empty = use Header.
}

// DisplayHeader returns HeaderHTML if set, otherwise Header.
func (c Column) DisplayHeader() template.HTML {
	if c.HeaderHTML != "" {
		return c.HeaderHTML
	}
	return template.HTML(template.HTMLEscapeString(c.Header))
}

// QuickFilterOpt represents a single option in a quick filter dropdown
type QuickFilterOpt struct {
	Label       string // The display text shown to users (e.g., "Zero", "One", "Multiple")
	FilterValue string // The encoded filter value sent to backend (e.g., "=0", "=1", ">1")
}

// ExportOption represents an export action in the table's export dropdown
type ExportOption struct {
	Label string // The display text (e.g., "Filtered", "Full")
	URL   string // The export URL. Use "#" to export current URL with query params + format=csv
}

// ExportFormat represents a group of export options for a specific file format
type ExportFormat struct {
	Format  string         // Format label displayed on the button (e.g., "CSV", "JSON")
	Icon    string         // Optional icon name for the button (defaults to "download")
	Options []ExportOption // Export options for this format's dropdown menu
}

// BulkAction represents a bulk action button that operates on selected rows
type BulkAction struct {
	ID      string      // Unique identifier for the action
	Label   string      // Button label text in singular form (e.g., "Restart Workflow"). Pluralization is automatic.
	OnClick template.JS // JavaScript to execute when clicked. Has access to `selectedRows` array.
	Tooltip string      // Optional tooltip text
	Hidden  bool        // Whether the button is hidden by default (e.g., for admin-only actions)
}

// MultiSelectConfig configures row selection behavior for a table
type MultiSelectConfig struct {
	Enabled           bool         // Whether multiselect is enabled
	IDField           string       // Field name for the row's unique identifier (e.g., "workflow_id")
	SecondaryField    string       // Optional secondary identifier field (e.g., "run_id")
	RowStatusField    string       // Row field exposed as data-row-status; consumers can read this client-side from getSelectedRows() to validate eligibility before acting
	BulkActions       []BulkAction // Bulk actions available for selected rows
	ReasonRequired    bool         // Whether a reason input is required for bulk actions
	ReasonPlaceholder string       // Placeholder text for the reason input
}

// SubRowAccordion configures sub-row accordion behavior for a table
type SubRowAccordion struct {
	Enabled     bool   // Whether sub-row accordion is enabled
	IDField     string // Field name for the row's unique identifier (e.g., "id")
	IsToggleAll bool   // Whether all sub-rows are expanded (populated from request, not set by callers)
	// ExpandedSubrowIDs lists IDField values that should render expanded when IsToggleAll is false.
	// Populated from the expand_subrow query/form parameter: one value, a JSON array of id strings.
	ExpandedSubrowIDs []string
}

const expandSubrowQueryKey = "expand_subrow"

func parseExpandedSubrowForm(r *http.Request) []string {
	raw := r.Form[expandSubrowQueryKey]
	if len(raw) != 1 {
		return nil
	}
	s := strings.TrimSpace(raw[0])
	if s == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(s), &ids); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (t *Table) subRowAccordionFromRequest(r *http.Request) *SubRowAccordion {
	if t.options.SubRowAccordion == nil {
		return nil
	}
	a := *t.options.SubRowAccordion
	a.IsToggleAll = strings.EqualFold(r.FormValue("toggle_all"), "true")
	if a.IsToggleAll {
		a.ExpandedSubrowIDs = nil
	} else {
		a.ExpandedSubrowIDs = parseExpandedSubrowForm(r)
	}
	return &a
}

func appendSubRowAccordionQueryValues(values url.Values, state *TableState) {
	if state.SubRowAccordion == nil || !state.SubRowAccordion.Enabled {
		return
	}
	if state.SubRowAccordion.IsToggleAll {
		values.Set("toggle_all", "true")
		return
	}
	var ids []string
	for _, id := range state.SubRowAccordion.ExpandedSubrowIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	sort.Strings(ids)
	b, err := json.Marshal(ids)
	if err != nil {
		return
	}
	values.Set(expandSubrowQueryKey, string(b))
}

// filterSubRowExpandedIDsToCurrentPage drops expand_subrow targets that are not present on
// this page so pagination and filters do not keep absent rows marked expanded.
func filterSubRowExpandedIDsToCurrentPage(a *SubRowAccordion, rows []any) {
	if a == nil || !a.Enabled || a.IsToggleAll || len(a.ExpandedSubrowIDs) == 0 {
		return
	}
	idField := a.IDField
	allowed := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(fmt.Sprint(GetFieldValue(row, idField)))
		if id != "" && id != "<nil>" {
			allowed[id] = struct{}{}
		}
	}
	var keep []string
	for _, id := range a.ExpandedSubrowIDs {
		if _, ok := allowed[id]; ok {
			keep = append(keep, id)
		}
	}
	a.ExpandedSubrowIDs = keep
}

// RowActionStatus mirrors the NVE nve-menu-item status attribute.
type RowActionStatus string

const RowActionStatusDanger RowActionStatus = "danger"

// RowAction defines one item in a row's overflow actions menu.
// Provide either Href or OnClick, not both.
// HtmlAttrs can be used to add data attributes for page-level event delegation (e.g. data-delete-flag).
type RowAction struct {
	IconName        string
	Label           string
	Href            HrefFormatter
	OnClick         func(any) template.JS
	HtmlAttrs       func(any) map[string]string
	Hidden          func(any) bool
	HiddenFromTable bool
	DisableReason   func(any) string
	Status          RowActionStatus
}

// FieldFormatter formats a field value for display
type FieldFormatter func(value any) template.HTML

// HrefFormatter generates a URL for a cell based on the row data
type HrefFormatter func(row any) string

// SubRowFormatter formats a sub-row that appears beneath each data row.
// It receives the entire row data and returns HTML content that spans the full width of the grid.
// Return empty string to skip rendering the sub-row for a particular row.
type SubRowFormatter func(row any) template.HTML

// RowClassFormatter determines additional CSS classes for a row based on its data.
// It receives the entire row data and all rows (for comparison), and returns CSS class names.
// Return empty string if no additional classes are needed.
type RowClassFormatter func(row any, allRows []any) string

// TableOptions contains settings for creating a new table
type TableOptions struct {
	FitViewport           bool                      // Keeps headers and pagination visible by scrolling rows within the available main area.
	FitWidth              bool                      // Fits resizable columns to the container, allowing overflow only when their minimum widths cannot fit.
	ID                    string                    // Unique ID for the table (used for htmx targeting)
	Name                  string                    // Stable logical table name for preferences; defaults to ID
	Title                 string                    // Optional title displayed in the card header
	Subtitle              string                    // Optional subtitle/description below the title (e.g. "X racks in this workflow")
	EmptyPlaceholder      string                    // Custom message when table has no rows (default: "No results found")
	BasePath              string                    // The base URL path for all HTMX operations
	Columns               []Column                  // Column definitions
	PageSizes             []int                     // Available page sizes (default: [25, 50, 100, 250])
	HidePagination        bool                      // Force hide pagination controls regardless of page count
	DefaultSort           *SortOption               // Default sorting option
	FieldFormatters       map[string]FieldFormatter // Custom formatters for fields
	SubRowFormatter       SubRowFormatter           // Optional formatter for sub-row content displayed below each row
	SubRowAccordion       *SubRowAccordion          // Optional configuration for sub-row accordion. When nil, sub-row accordion is disabled and sub-rows are not rendered
	RowClassFormatter     RowClassFormatter         // Optional formatter to add CSS classes to rows based on data
	TemplateFuncs         template.FuncMap          // Extra template functions for rendering
	Templates             *template.Template        // Optional custom templates
	CursorPagination      bool                      // Use cursor-based pagination instead of page numbers
	NextTokenParam        string                    // Name of the URL parameter for next page token (default "nextToken")
	InfiniteScroll        bool                      // When true with CursorPagination, load next page on scroll instead of Next button
	ExportFormats         []ExportFormat            // Export formats for the table (each format becomes a button with dropdown)
	MultiSelect           *MultiSelectConfig        // Optional multiselect configuration for bulk actions
	ExtraQueryParams      []string                  // Additional params to preserve; the resolved tenant is always preserved
	ExtraFilterParams     []string                  // Extra param names to extract into Filters from request (read directly, no "filter_" prefix)
	RowActions            []RowAction               // Optional per-row inline icon-button actions. Rendered as visible icons in the actions column.
	RowContextMenuActions []RowAction               // Optional per-row overflow menu actions. Rendered in a "..." dropdown in the actions column.
	Compact               bool                      // Omits the grid min-height so the table only takes the space its rows need.
	ResizableColumns      bool                      // Lets users fit variable-length content without changing configured default widths.
}

// TableRequest contains all parameters for a data request
type TableRequest struct {
	Page           int               // Current page (1-based)
	PageSize       int               // Items per page
	SortColumn     string            // Column to sort by
	SortDir        SortDirection     // Sort direction
	Filters        map[string]string // Applied filters by column ID
	NextToken      string            // Token for next page (for cursor-based pagination)
	GroupBy        string            // Column ID to group rows by (empty = no grouping)
	GroupByPattern string            // Regex pattern (populated from Column.GroupByPattern by parseRequest)
}

// ValidateRegexFilters checks that the named filter values are valid regular expressions.
// Call this in DataProvider.GetData before passing filter values to the database.
func (r TableRequest) ValidateRegexFilters(fields ...string) error {
	for _, field := range fields {
		if val := r.Filters[field]; val != "" {
			if _, err := regexp.Compile(val); err != nil {
				return fmt.Errorf("invalid regex in %s filter: %w", field, err)
			}
		}
	}
	return nil
}

// TableData is the result from a data provider
type TableData struct {
	Rows          []any  // The actual data rows
	TotalItems    int    // Total number of items (for pagination)
	NextPageToken string // Token for the next page in cursor pagination
}

// RowGroup represents a group of rows sharing the same column value
type RowGroup struct {
	Value        string        // Raw group column value (used for filter matching)
	DisplayValue template.HTML // Display text for group header
	Rows         []any         // Data rows in this group for the current page
	TotalRows    int           // Total rows in this group (across all pages)
}

// DataProvider interface supplies data to the table
type DataProvider interface {
	GetData(ctx context.Context, req TableRequest) (TableData, error)
}

// GroupSummary describes one group's metadata from a SQL GROUP BY query.
type GroupSummary struct {
	Value     string
	TotalRows int
}

// GroupedTableData is returned by GroupedDataProvider.GetGroupedData.
type GroupedTableData struct {
	// All groups matching current filters, ordered by group value ASC.
	GroupSummaries []GroupSummary
	// Only the rows for the requested page, pre-sorted by (group_value ASC, user_sort).
	Rows []any
}

// GroupedDataProvider is optionally implemented by DataProviders that push
// grouping to the query layer (e.g., SQL GROUP BY) instead of in-memory.
type GroupedDataProvider interface {
	DataProvider
	GetGroupedData(ctx context.Context, req TableRequest) (GroupedTableData, error)
}

// FuncDataProvider wraps a function as a DataProvider
type FuncDataProvider func(ctx context.Context, req TableRequest) (TableData, error)

func (f FuncDataProvider) GetData(ctx context.Context, req TableRequest) (TableData, error) {
	return f(ctx, req)
}

// TablePreferenceState keeps preference metadata together across full and partial
// renders. A nil state disables backend preferences; Exists=false allows legacy migration.
type TablePreferenceState struct {
	Name        string
	ColumnsJSON string
	Revision    int64
	Exists      bool
}

// TableState holds the current table state
type TableState struct {
	ID                        string
	Preferences               *TablePreferenceState
	Title                     string
	Subtitle                  string
	EmptyPlaceholder          string
	BasePath                  string
	CurrentPage               int
	PageSize                  int
	PageSizes                 []int
	HidePagination            bool
	TotalItems                int
	TotalPages                int
	SortColumn                string
	SortDir                   SortDirection
	Filters                   map[string]string
	Rows                      []any
	Columns                   []Column
	RenderedColumns           []Column
	RenderedColumnIDs         []string
	CursorPagination          bool               // Whether cursor-based pagination is enabled
	NextPageToken             string             // Token for next page (if cursor pagination)
	NextTokenParam            string             // Name of the URL parameter for next page token
	InfiniteScroll            bool               // Whether to load next page on scroll (requires CursorPagination)
	NextPageInfiniteScrollURL string             // URL for loading next page when scrolling (set when InfiniteScroll && NextPageToken)
	RowOffset                 int                // For append fragment: offset to add to row index so appended rows have unique IDs
	ExportFormats             []ExportFormat     // Export formats for the table
	MultiSelect               *MultiSelectConfig // Multiselect configuration (nil if disabled)
	ExtraFilterParams         []string           // Param names that use bare names (no "filter_" prefix) in query strings
	SubRowAccordion           *SubRowAccordion   // Sub-rows accordion configuration (nil if disabled)
	ExtraQueryParamValues     map[string]string  // One state map keeps rendered inputs and pushed URLs consistent
	GroupBy                   string             // Active group-by column ID
	Groups                    []RowGroup         // Grouped row data (nil when not grouping)
	FitViewport               bool               // Prevents partial renders from losing the viewport constraint chosen for the page.
	FitWidth                  bool               // Constrains column widths consistently across full and partial renders.
	Compact                   bool               // When true, grid min-height is omitted (from TableOptions.Compact)
	ResizableColumns          bool               // When true, users can drag column edges to resize them (widths saved to localStorage)
}

// flatRowTemplateData is passed to the table_flat_data_row template for ungrouped rows and
// infinite-scroll append rows. EffectiveRowIndex backs data-row-index and row-action element ids
type flatRowTemplateData struct {
	*TableState
	Row any
	// RowOffset+index in Rows: first paint (RowOffset 0) and infinite-scroll append (RowOffset > 0)
	EffectiveRowIndex int
}

func newFlatRowData(ts *TableState, row any, effectiveIndex int) flatRowTemplateData {
	return flatRowTemplateData{
		TableState:        ts,
		Row:               row,
		EffectiveRowIndex: effectiveIndex,
	}
}

// PaginationWindow represents a simplified view of pages for pagination UI
type PaginationWindow struct {
	Pages        []int // Page numbers to display
	CurrentPage  int   // Current active page
	HasPrevious  bool  // Whether there's a previous page
	HasNext      bool  // Whether there's a next page
	ShowLeftGap  bool  // Whether to show ellipsis on the left
	ShowRightGap bool  // Whether to show ellipsis on the right
}

// calculatePaginationWindow creates a window of page numbers to display in pagination
// It shows a fixed-width window of 5 pages to prevent layout shifts when navigating
// The current page stays centered (or as centered as possible at boundaries)
func calculatePaginationWindow(currentPage, totalPages int) PaginationWindow {
	window := PaginationWindow{
		CurrentPage: currentPage,
		HasPrevious: currentPage > 1,
		HasNext:     currentPage < totalPages,
	}

	// For small number of pages, show all
	if totalPages <= 7 {
		window.Pages = make([]int, totalPages)
		for i := 0; i < totalPages; i++ {
			window.Pages[i] = i + 1
		}
		return window
	}

	// Always show 5 pages to maintain consistent layout
	const windowSize = 5

	// Calculate the ideal centered window
	leftPage := currentPage - 2
	rightPage := currentPage + 2

	// Adjust window if it goes out of bounds
	if leftPage < 1 {
		// Shift window right if too far left
		shift := 1 - leftPage
		leftPage = 1
		rightPage = min(totalPages, rightPage+shift)
	} else if rightPage > totalPages {
		// Shift window left if too far right
		shift := rightPage - totalPages
		rightPage = totalPages
		leftPage = max(1, leftPage-shift)
	}

	// Show left ellipsis if there's a gap at the start
	window.ShowLeftGap = leftPage > 1

	// Show right ellipsis if there's a gap at the end
	window.ShowRightGap = rightPage < totalPages

	// Build the page list
	window.Pages = []int{}
	for i := leftPage; i <= rightPage; i++ {
		window.Pages = append(window.Pages, i)
	}

	return window
}

// Table is a reusable component for displaying and interacting with tabular data
type Table struct {
	options   TableOptions
	provider  DataProvider
	templates *template.Template
}

type tableColumnState struct {
	renderedColumns []Column
	preferences     *TablePreferenceState
}

func (t *Table) columnsForRequest(r *http.Request) (tableColumnState, error) {
	if (!t.hasToggleableColumns() && !t.options.ResizableColumns) || !userpreference.EnabledForRequest(r) {
		return tableColumnState{renderedColumns: t.options.Columns}, nil
	}

	key := t.options.Name
	if key == "" {
		key = t.options.ID
	}
	prefs, found, err := userpreference.LoadTableForRequest(r, key)
	if err != nil {
		return tableColumnState{}, fmt.Errorf("load preferences for table %q: %w", key, err)
	}

	rendered, retained := t.columnsFromPreferences(prefs)
	encoded, err := json.Marshal(retained)
	if err != nil {
		return tableColumnState{}, fmt.Errorf("encode preferences for table %q: %w", key, err)
	}
	return tableColumnState{
		renderedColumns: rendered,
		preferences: &TablePreferenceState{
			Name:        key,
			ColumnsJSON: string(encoded),
			Exists:      found,
			Revision:    prefs.Revision,
		},
	}, nil
}

func (t *Table) columnsFromPreferences(prefs userpreference.TablePreferences) ([]Column, map[string]userpreference.ColumnPreference) {
	// Preserve overrides for columns absent from this table variant. They do
	// not affect rendering here, but a full-document save must not erase them.
	retained := make(map[string]userpreference.ColumnPreference, len(prefs.Columns))
	for id, preference := range prefs.Columns {
		retained[id] = preference
	}
	rendered := make([]Column, 0, len(t.options.Columns))
	for _, column := range t.options.Columns {
		preference := prefs.Columns[column.ID]
		visible := !column.HiddenByDefault
		if preference.Visible != nil {
			visible = *preference.Visible
		}
		if !column.Pinned && !visible {
			continue
		}
		column.RenderWidth = column.Width
		if preference.WidthPx != nil && t.options.ResizableColumns {
			column.RenderWidth = fmt.Sprintf("%dpx", *preference.WidthPx)
		}
		rendered = append(rendered, column)
	}
	return rendered, retained
}

func columnIDs(columns []Column) []string {
	ids := make([]string, 0, len(columns))
	for _, column := range columns {
		ids = append(ids, column.ID)
	}
	return ids
}

// NewTable creates a new table with the provided options and data provider
func NewTable(opts TableOptions, provider DataProvider) (*Table, error) {
	opts.RowActions = omitUnavailableRowActions(opts.RowActions)
	opts.RowContextMenuActions = omitUnavailableRowActions(opts.RowContextMenuActions)

	// Set default values if not provided
	if len(opts.PageSizes) == 0 {
		opts.PageSizes = []int{25, 50, 100, 250}
	}

	// Set default token parameters if cursor pagination is enabled
	if opts.CursorPagination {
		if opts.NextTokenParam == "" {
			opts.NextTokenParam = "nextToken"
		}
	}

	// Automatically prepend "All" option to QuickFilterOptions if present
	for i := range opts.Columns {
		if len(opts.Columns[i].QuickFilterOptions) > 0 {
			// Check if "All" option already exists
			hasAllOption := false
			for _, opt := range opts.Columns[i].QuickFilterOptions {
				if opt.Label == "All" && opt.FilterValue == "" {
					hasAllOption = true
					break
				}
			}

			// Prepend "All" option if not already present
			if !hasAllOption {
				allOption := QuickFilterOpt{
					Label:       "All",
					FilterValue: "",
				}
				opts.Columns[i].QuickFilterOptions = append([]QuickFilterOpt{allOption}, opts.Columns[i].QuickFilterOptions...)
			}
		}
	}

	// If any column is groupable, the provider must implement GroupedDataProvider
	for _, col := range opts.Columns {
		if col.Groupable {
			if _, ok := provider.(GroupedDataProvider); !ok {
				return nil, fmt.Errorf("column %q is Groupable but provider does not implement GroupedDataProvider", col.ID)
			}
			break
		}
	}

	for i, a := range opts.RowActions {
		if a.Label == "" {
			return nil, fmt.Errorf("RowActions[%d]: Label is required", i)
		}
		if a.IconName == "" {
			return nil, fmt.Errorf("RowActions[%d]: IconName is required", i)
		}
	}

	for i, ra := range opts.RowContextMenuActions {
		if ra.Label == "" {
			return nil, fmt.Errorf("RowContextMenuActions[%d]: Label is required", i)
		}
		if ra.IconName == "" {
			return nil, fmt.Errorf("RowContextMenuActions[%d]: IconName is required", i)
		}
	}

	// Create table instance first so we can use its formatField method
	t := &Table{
		options:  opts,
		provider: provider,
	}

	// Load templates
	templates := opts.Templates
	if templates == nil {
		templates = template.New("table").Funcs(template.FuncMap{
			"marshalColumnIDs": func(ids []string) (string, error) {
				encoded, err := json.Marshal(ids)
				return string(encoded), err
			},
			"add":               func(a, b int) int { return a + b },
			"sub":               func(a, b int) int { return a - b },
			"mul":               func(a, b int) int { return a * b },
			"div":               func(a, b int) int { return a / b },
			"mod":               func(a, b int) int { return a % b },
			"queryString":       BuildQueryString,
			"buildQueryString":  buildStateQueryString,
			"isInternalHref":    isInternalHref,
			"formatField":       t.formatField, // Use the method from the table instance
			"hasMetadata":       func(m map[string]any, key string) bool { _, ok := m[key]; return ok },
			"getMetadata":       func(m map[string]any, key string) any { return m[key] },
			"formatTime":        func(t time.Time) string { return t.Format(time.RFC3339Nano) },
			"formatDate":        func(t time.Time) string { return t.Format("2006-01-02") },
			"formatDateTime":    func(t time.Time) string { return t.Format("2006-01-02 15:04:05") },
			"getFieldValue":     GetFieldValue,
			"hasRowKey":         hasRowKey,             // Check if row has key (handles falsy values like false, 0, "")
			"getRowValue":       getRowValueForColumn,  // Get value from row using column ID or Field
			"hasRowValue":       hasRowValueForColumn,  // Check if row has value for column (ID or Field)
			"getCopyValue":      getCopyValueForColumn, // Get copy-friendly string value for column
			"safeHTML":          func(s string) template.HTML { return template.HTML(s) },
			"isCursorPaginated": func(state *TableState) bool { return state.CursorPagination },
			"hasMultiSelect":    func(state *TableState) bool { return state.MultiSelect != nil && state.MultiSelect.Enabled },
			"getMultiSelectIDField": func(state *TableState) string {
				if state.MultiSelect != nil {
					return state.MultiSelect.IDField
				}
				return ""
			},
			"getMultiSelectSecondaryField": func(state *TableState) string {
				if state.MultiSelect != nil {
					return state.MultiSelect.SecondaryField
				}
				return ""
			},
			"getMultiSelectRowStatus": func(state *TableState, row any) string {
				if state.MultiSelect == nil || state.MultiSelect.RowStatusField == "" {
					return ""
				}
				val := GetFieldValue(row, state.MultiSelect.RowStatusField)
				if val == nil {
					return ""
				}
				return fmt.Sprintf("%v", val)
			},
			"multiSelectAriaLabel": multiSelectAriaLabel,
			"hasSubRowFormatter": func() bool {
				return opts.SubRowFormatter != nil
			},
			"hasSubRowAccordion": func(state *TableState) bool {
				return state.SubRowAccordion != nil && state.SubRowAccordion.Enabled
			},
			"isSubRowAccordionToggleAll": func(state *TableState) bool {
				return state.SubRowAccordion != nil && state.SubRowAccordion.IsToggleAll
			},
			"isSubRowExpanded": func(state *TableState, row any) bool {
				if state == nil || state.SubRowAccordion == nil || !state.SubRowAccordion.Enabled {
					return false
				}
				if state.SubRowAccordion.IsToggleAll {
					return true
				}
				rowID := strings.TrimSpace(fmt.Sprint(GetFieldValue(row, state.SubRowAccordion.IDField)))
				if rowID == "" || rowID == "<nil>" {
					return false
				}
				for _, e := range state.SubRowAccordion.ExpandedSubrowIDs {
					if e == rowID {
						return true
					}
				}
				return false
			},
			"subRowAccordionExpandedIDs": func(state *TableState) []string {
				if state == nil || state.SubRowAccordion == nil || state.SubRowAccordion.IsToggleAll {
					return nil
				}
				return state.SubRowAccordion.ExpandedSubrowIDs
			},
			"subRowAccordionExpandSubrowJSON": func(state *TableState) string {
				if state == nil || state.SubRowAccordion == nil || state.SubRowAccordion.IsToggleAll {
					return "[]"
				}
				var ids []string
				for _, id := range state.SubRowAccordion.ExpandedSubrowIDs {
					id = strings.TrimSpace(id)
					if id != "" {
						ids = append(ids, id)
					}
				}
				sort.Strings(ids)
				b, err := json.Marshal(ids)
				if err != nil {
					return "[]"
				}
				return string(b)
			},
			"getSubRowIDField": func(state *TableState) string {
				if state.SubRowAccordion != nil {
					return state.SubRowAccordion.IDField
				}
				return ""
			},
			"formatSubRow": func(row any) template.HTML {
				if opts.SubRowFormatter != nil {
					return opts.SubRowFormatter(row)
				}
				return ""
			},
			"hasRowClassFormatter": func() bool {
				return opts.RowClassFormatter != nil
			},
			"getRowClass": func(row any, allRows []any) string {
				if opts.RowClassFormatter != nil {
					return opts.RowClassFormatter(row, allRows)
				}
				return ""
			},
			"getColumnHref": func(col Column, row any) string {
				if col.Href != nil {
					return col.Href(row)
				}
				return ""
			},
			"containsValue": containsValue,
			"splitByComma":  splitByComma,
			"removeValue":   removeValue,
			"getGroupByHeader": func(state *TableState) string {
				for _, col := range state.Columns {
					if col.ID == state.GroupBy {
						if col.GroupByLabel != "" {
							return col.GroupByLabel
						}
						return col.Header
					}
				}
				return ""
			},
			"hasRowActions": func() bool {
				return len(opts.RowActions) > 0
			},
			"getRowActions": func() []RowAction {
				return opts.RowActions
			},
			"hasVisibleRowActionForRow": func(row any) bool {
				for _, action := range opts.RowActions {
					if action.Hidden == nil || !action.Hidden(row) {
						return true
					}
				}
				return false
			},
			"hasRowContextMenuActions": func() bool {
				return len(opts.RowContextMenuActions) > 0
			},
			"getRowContextMenuActions": func() []RowAction {
				return opts.RowContextMenuActions
			},
			"hasAnyRowActions": func() bool {
				return len(opts.RowActions) > 0 || len(opts.RowContextMenuActions) > 0
			},
			"isRowActionHidden": func(action RowAction, row any) bool {
				return action.Hidden != nil && action.Hidden(row)
			},
			"getRowActionHref": func(action RowAction, row any) string {
				if action.Href != nil {
					return action.Href(row)
				}
				return ""
			},
			"getRowActionOnClick": func(action RowAction, row any) template.JS {
				if action.OnClick != nil {
					return action.OnClick(row)
				}
				return ""
			},
			"hasVisibleRowContextMenuActionForRow": func(row any) bool {
				for _, action := range opts.RowContextMenuActions {
					if action.Hidden == nil || !action.Hidden(row) {
						return true
					}
				}
				return false
			},
			"getRowActionAttrs": func(action RowAction, row any) map[string]string {
				if action.HtmlAttrs != nil {
					return action.HtmlAttrs(row)
				}
				return nil
			},
			"getRowActionDisableReason": func(action RowAction, row any) string {
				if action.DisableReason != nil {
					if reason := strings.TrimSpace(action.DisableReason(row)); reason != "" {
						return reason
					}
				}
				hasHref := action.Href != nil && action.Href(row) != ""
				hasOnClick := action.OnClick != nil && action.OnClick(row) != ""
				hasAttrs := action.HtmlAttrs != nil && len(action.HtmlAttrs(row)) > 0
				if !hasHref && !hasOnClick && !hasAttrs {
					return "Unavailable: no valid link."
				}
				return ""
			},
			"formatRowActionAttrs": func(attrs map[string]string) template.HTMLAttr {
				if len(attrs) == 0 {
					return ""
				}
				var b strings.Builder
				keys := make([]string, 0, len(attrs))
				for k := range attrs {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					v := attrs[k]
					b.WriteString(" ")
					b.WriteString(k)
					b.WriteString("=\"")
					b.WriteString(template.HTMLEscapeString(v))
					b.WriteString("\"")
				}
				return template.HTMLAttr(b.String())
			},
			"newFlatRowData": newFlatRowData,
		})

		// Add user-provided template functions
		if opts.TemplateFuncs != nil {
			templates = templates.Funcs(opts.TemplateFuncs)
		}

		// Parse built-in templates
		var err error
		templates, err = templates.Parse(tableTemplateContent)
		if err != nil {
			return nil, fmt.Errorf("failed to parse default table template: %w", err)
		}
	}

	t.templates = templates
	return t, nil
}

func omitUnavailableRowActions(actions []RowAction) []RowAction {
	available := make([]RowAction, 0, len(actions))
	for _, action := range actions {
		if !action.HiddenFromTable {
			available = append(available, action)
		}
	}
	return available
}

// isHTMX checks if the request is from HTMX
func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// CreateHandler returns an http.HandlerFunc that smartly handles both full page renders and HTMX partial updates
// fullPageRenderer is a function that takes the table HTML and renders a complete page
func (t *Table) CreateHandler(fullPageRenderer func(tableHTML template.HTML, r *http.Request) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Check if the URL path matches the expected path or path with trailing slash
		if r.URL.Path != t.options.BasePath && r.URL.Path != t.options.BasePath+"/" {
			WriteNotFound(w, r)
			return
		}

		// Check for CSV export request
		if r.URL.Query().Get("format") == "csv" {
			t.ExportCSV(w, r)
			return
		}

		// For HTMX requests, just serve the table content
		if r.Header.Get("HX-Request") == "true" {
			t.ServeHTTP(w, r)
			return
		}

		if err := r.ParseForm(); err != nil {
			http.Error(w, "Failed to parse form data", http.StatusBadRequest)
			return
		}

		// For regular requests, render the full page with request parameters
		tableHTML, err := t.RenderWithRequest(r)
		if err != nil {
			slog.ErrorContext(r.Context(), "failed to render table", "path", r.URL.Path, "error", err)
			WriteInternalServerError(w, r, "Failed to render table")
			return
		}

		// Use the provided renderer to create the full page
		page, err := fullPageRenderer(tableHTML, r)
		if err != nil {
			slog.ErrorContext(r.Context(), "failed to create full page", "path", r.URL.Path, "error", err)
			WriteInternalServerError(w, r, "Failed to create full page")
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	}
}

// formatField formats a field value using the appropriate formatter
func (t *Table) formatField(state any, column any, value any) template.HTML {
	// Check if we have a custom formatter for this column
	if col, ok := column.(Column); ok && col.ID != "" {
		if formatter, exists := t.options.FieldFormatters[col.ID]; exists {
			return formatter(value)
		}
		if formatter, exists := t.options.FieldFormatters[col.Field]; exists {
			return formatter(value)
		}
	}

	// Default formatting based on type
	switch v := value.(type) {
	case string:
		return template.HTML(html.EscapeString(v))
	case template.HTML:
		return v
	case fmt.Stringer:
		return template.HTML(html.EscapeString(v.String()))
	default:
		return template.HTML(html.EscapeString(fmt.Sprintf("%v", v)))
	}
}

// isInternalHref reports whether href is relative and has no host. Absolute
// same-origin URLs cannot be identified without request-origin data, so table
// callers should use relative URLs for internal destinations.
func isInternalHref(href string) bool {
	parsed, err := url.Parse(href)
	if err != nil {
		return false
	}
	return !parsed.IsAbs() && parsed.Host == ""
}

func (t *Table) exportFormatsForRequest(r *http.Request) ([]ExportFormat, error) {
	tenantValue := tenant.IdentifierFromContext(r.Context())
	if tenantValue == "" || len(t.options.ExportFormats) == 0 {
		return t.options.ExportFormats, nil
	}

	exportFormats := make([]ExportFormat, len(t.options.ExportFormats))
	copy(exportFormats, t.options.ExportFormats)
	for formatIndex := range exportFormats {
		exportFormats[formatIndex].Options = append([]ExportOption(nil), t.options.ExportFormats[formatIndex].Options...)
		for optionIndex := range exportFormats[formatIndex].Options {
			option := &exportFormats[formatIndex].Options[optionIndex]
			if option.URL == "#" {
				continue
			}

			exportURL, err := url.Parse(option.URL)
			if err != nil {
				return nil, fmt.Errorf("failed to parse export URL %q: %w", option.URL, err)
			}
			if exportURL.IsAbs() || exportURL.Host != "" {
				continue
			}

			query := exportURL.Query()
			if query.Has(tenant.QueryParam) {
				continue
			}
			query.Set(tenant.QueryParam, tenantValue)
			exportURL.RawQuery = query.Encode()
			option.URL = exportURL.String()
		}
	}
	return exportFormats, nil
}

// RenderWithRequest renders the complete table using parameters from an HTTP request
func (t *Table) RenderWithRequest(r *http.Request) (template.HTML, error) {
	// Parse form data
	if err := r.ParseForm(); err != nil {
		return "", fmt.Errorf("failed to parse form data: %w", err)
	}

	// Parse the request parameters
	req := t.parseRequest(r)

	var data TableData
	var groups []RowGroup

	if req.GroupBy != "" {
		var groupCol Column
		for _, col := range t.options.Columns {
			if col.ID == req.GroupBy {
				groupCol = col
				break
			}
		}

		gp := t.provider.(GroupedDataProvider)
		gd, err := gp.GetGroupedData(r.Context(), *req)
		if err != nil {
			var userErr UserVisibleError
			if errors.As(err, &userErr) {
				t.options.EmptyPlaceholder = userErr.DisplayMessage()
			} else {
				return "", fmt.Errorf("failed to get grouped data: %w", err)
			}
		}
		groups = buildRowGroupsFromSummaries(gd, req, groupCol, t.options.FieldFormatters)
		data.Rows = gd.Rows
		data.TotalItems = 0
		for _, gs := range gd.GroupSummaries {
			data.TotalItems += gs.TotalRows
		}
	} else {
		var err error
		data, err = t.provider.GetData(r.Context(), *req)
		if err != nil {
			var userErr UserVisibleError
			if errors.As(err, &userErr) {
				t.options.EmptyPlaceholder = userErr.DisplayMessage()
			} else {
				return "", fmt.Errorf("failed to get data: %w", err)
			}
		}
	}

	// Calculate pagination
	totalPages := (data.TotalItems + req.PageSize - 1) / req.PageSize
	if totalPages == 0 {
		totalPages = 1
	}

	// Get next token for cursor-based pagination
	var nextPageToken string
	if t.options.CursorPagination {
		// Use the direct field instead of extracting from metadata
		nextPageToken = data.NextPageToken
	}
	exportFormats, err := t.exportFormatsForRequest(r)
	if err != nil {
		return "", err
	}
	columnState, err := t.columnsForRequest(r)
	if err != nil {
		return "", err
	}

	// Create state
	state := &TableState{
		ID:                    t.options.ID,
		Preferences:           columnState.preferences,
		Title:                 t.options.Title,
		Subtitle:              t.options.Subtitle,
		EmptyPlaceholder:      t.options.EmptyPlaceholder,
		BasePath:              t.options.BasePath,
		CurrentPage:           req.Page,
		PageSize:              req.PageSize,
		PageSizes:             t.options.PageSizes,
		HidePagination:        t.options.HidePagination,
		TotalItems:            data.TotalItems,
		TotalPages:            totalPages,
		SortColumn:            req.SortColumn,
		SortDir:               req.SortDir,
		Filters:               req.Filters,
		Rows:                  data.Rows,
		Columns:               t.options.Columns,
		RenderedColumns:       columnState.renderedColumns,
		RenderedColumnIDs:     columnIDs(columnState.renderedColumns),
		CursorPagination:      t.options.CursorPagination,
		NextPageToken:         nextPageToken,
		NextTokenParam:        t.options.NextTokenParam,
		ExportFormats:         exportFormats,
		MultiSelect:           t.options.MultiSelect,
		ExtraFilterParams:     t.options.ExtraFilterParams,
		SubRowAccordion:       t.subRowAccordionFromRequest(r),
		ExtraQueryParamValues: t.collectExtraQueryParams(r),
		GroupBy:               req.GroupBy,
		Groups:                groups,
		FitViewport:           t.options.FitViewport,
		FitWidth:              t.options.FitWidth,
		Compact:               t.options.Compact,
		ResizableColumns:      t.options.ResizableColumns,
	}
	state.InfiniteScroll = t.options.InfiniteScroll
	filterSubRowExpandedIDsToCurrentPage(state.SubRowAccordion, state.Rows)
	if state.CursorPagination && state.InfiniteScroll && state.NextPageToken != "" {
		state.NextPageInfiniteScrollURL = buildInfiniteScrollNextURL(state)
	}

	// Render table
	return t.renderTable(state)
}

// ServeHTTP implements the http.Handler interface for the Table
func (t *Table) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Check if the URL path matches the expected path or path with trailing slash
	if r.URL.Path != t.options.BasePath && r.URL.Path != t.options.BasePath+"/" {
		http.NotFound(w, r)
		return
	}

	ctx := r.Context()

	// Parse form data for GET and POST requests
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Failed to parse form data", http.StatusBadRequest)
		return
	}

	// Parse request to extract parameters
	req := t.parseRequest(r)

	var data TableData
	var groups []RowGroup

	if req.GroupBy != "" {
		var groupCol Column
		for _, col := range t.options.Columns {
			if col.ID == req.GroupBy {
				groupCol = col
				break
			}
		}

		gp := t.provider.(GroupedDataProvider)
		gd, err := gp.GetGroupedData(ctx, *req)
		if err != nil {
			var userErr UserVisibleError
			if errors.As(err, &userErr) {
				t.options.EmptyPlaceholder = userErr.DisplayMessage()
			} else {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		groups = buildRowGroupsFromSummaries(gd, req, groupCol, t.options.FieldFormatters)
		data.Rows = gd.Rows
		data.TotalItems = 0
		for _, gs := range gd.GroupSummaries {
			data.TotalItems += gs.TotalRows
		}
	} else {
		var err error
		data, err = t.provider.GetData(ctx, *req)
		if err != nil {
			var userErr UserVisibleError
			if errors.As(err, &userErr) {
				t.options.EmptyPlaceholder = userErr.DisplayMessage()
			} else {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}

	// Calculate pagination
	totalPages := (data.TotalItems + req.PageSize - 1) / req.PageSize
	if totalPages == 0 {
		totalPages = 1
	}

	// Get next token for cursor-based pagination
	var nextPageToken string
	if t.options.CursorPagination {
		// Use the direct field instead of extracting from metadata
		nextPageToken = data.NextPageToken
	}
	columnState, preferencesErr := t.columnsForRequest(r)
	if preferencesErr != nil {
		http.Error(w, "failed to load table preferences", http.StatusInternalServerError)
		return
	}

	// Append-only response for infinite scroll: return fragment (new rows + sentinel OOB) and exit
	// Without this, the request is handled like other table request, i.e. the code will build the full state and return that.
	// We only need the small append fragment, no need to build the full state.
	if r.FormValue("append") == "1" && t.options.CursorPagination && t.options.InfiniteScroll {
		rowOffset := 0
		if n, err := strconv.Atoi(r.FormValue("row_offset")); err == nil && n >= 0 {
			rowOffset = n
		}
		appendState := &TableState{
			ID:                    t.options.ID,
			Preferences:           columnState.preferences,
			BasePath:              t.options.BasePath,
			PageSize:              req.PageSize,
			SortColumn:            req.SortColumn,
			SortDir:               req.SortDir,
			Filters:               req.Filters,
			Rows:                  data.Rows,
			Columns:               t.options.Columns,
			RenderedColumns:       columnState.renderedColumns,
			RenderedColumnIDs:     columnIDs(columnState.renderedColumns),
			CursorPagination:      true,
			NextPageToken:         nextPageToken,
			NextTokenParam:        t.options.NextTokenParam,
			ExtraFilterParams:     t.options.ExtraFilterParams,
			GroupBy:               req.GroupBy,
			RowOffset:             rowOffset,
			SubRowAccordion:       t.subRowAccordionFromRequest(r),
			MultiSelect:           t.options.MultiSelect,
			ExtraQueryParamValues: t.collectExtraQueryParams(r),
		}
		appendState.InfiniteScroll = true
		if appendState.NextPageToken != "" {
			appendState.NextPageInfiniteScrollURL = buildInfiniteScrollNextURL(appendState)
		}
		fragment, err := t.renderTableAppendFragment(appendState)
		if err != nil {
			http.Error(w, "append fragment failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(fragment))
		return
	}
	exportFormats, err := t.exportFormatsForRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Build state
	state := &TableState{
		ID:                    t.options.ID,
		Preferences:           columnState.preferences,
		Title:                 t.options.Title,
		Subtitle:              t.options.Subtitle,
		EmptyPlaceholder:      t.options.EmptyPlaceholder,
		BasePath:              t.options.BasePath,
		CurrentPage:           req.Page,
		PageSize:              req.PageSize,
		PageSizes:             t.options.PageSizes,
		HidePagination:        t.options.HidePagination,
		TotalItems:            data.TotalItems,
		TotalPages:            totalPages,
		SortColumn:            req.SortColumn,
		SortDir:               req.SortDir,
		Filters:               req.Filters,
		Rows:                  data.Rows,
		Columns:               t.options.Columns,
		RenderedColumns:       columnState.renderedColumns,
		RenderedColumnIDs:     columnIDs(columnState.renderedColumns),
		CursorPagination:      t.options.CursorPagination,
		NextPageToken:         nextPageToken,
		NextTokenParam:        t.options.NextTokenParam,
		ExportFormats:         exportFormats,
		MultiSelect:           t.options.MultiSelect,
		ExtraFilterParams:     t.options.ExtraFilterParams,
		SubRowAccordion:       t.subRowAccordionFromRequest(r),
		ExtraQueryParamValues: t.collectExtraQueryParams(r),
		GroupBy:               req.GroupBy,
		Groups:                groups,
		FitViewport:           t.options.FitViewport,
		FitWidth:              t.options.FitWidth,
		Compact:               t.options.Compact,
		ResizableColumns:      t.options.ResizableColumns,
	}
	state.InfiniteScroll = t.options.InfiniteScroll
	filterSubRowExpandedIDsToCurrentPage(state.SubRowAccordion, state.Rows)
	if state.CursorPagination && state.InfiniteScroll && state.NextPageToken != "" {
		state.NextPageInfiniteScrollURL = buildInfiniteScrollNextURL(state)
	}

	// Build query string for URL update
	stateQuery, _ := buildStateQueryString(state)

	// Add URL state for HTMX to update browser URL
	if r.Header.Get("HX-Push-Url") != "false" {
		w.Header().Set("HX-Push-Url", t.options.BasePath+stateQuery)
	}

	// Render just the table content for HTMX requests or the full table for direct requests
	var html template.HTML
	var renderErr error
	if isHTMX(r) {
		html, renderErr = t.renderTableContent(state)
	} else {
		html, renderErr = t.renderTable(state)
	}
	if renderErr != nil {
		http.Error(w, renderErr.Error(), http.StatusInternalServerError)
		return
	}

	// Send response
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(html))
}

// ExportCSV exports table data as CSV
func (t *Table) ExportCSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Parse form data to get filters
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Failed to parse form data", http.StatusBadRequest)
		return
	}

	// Extract filters (same as parseRequest but without pagination)
	filters := make(map[string]string)
	for _, col := range t.options.Columns {
		if col.Filterable {
			if col.MultiSelectFilter {
				if values, ok := r.Form["filter_"+col.ID]; ok && len(values) > 0 {
					if csv := deduplicateCSV(values); csv != "" {
						filters[col.ID] = csv
					}
				}
			} else if value := r.FormValue("filter_" + col.ID); value != "" {
				filters[col.ID] = value
			}
			if value := r.FormValue("filter_" + col.ID + "_text"); value != "" {
				filters[col.ID+"_text"] = value
			}
			if filters[col.ID] == "" && col.DefaultFilterValue != "" {
				filters[col.ID] = col.DefaultFilterValue
			}
		}
	}
	for _, param := range t.options.ExtraFilterParams {
		if value := r.FormValue(param); value != "" {
			filters[param] = value
		}
	}

	// Get sort parameters
	sortColumn := r.FormValue("sort")
	sortDirStr := r.FormValue("dir")
	sortDir := SortAsc
	if sortColumn == "" && t.options.DefaultSort != nil {
		sortColumn = t.options.DefaultSort.Column
		sortDir = t.options.DefaultSort.Direction
	}
	if sortDirStr == string(SortDesc) {
		sortDir = SortDesc
	}

	// Fetch all data by requesting a large page size
	// Use max page size or a very large number to get all records
	maxPageSize := 1000000 // Large enough to get all records
	req := &TableRequest{
		Page:       1,
		PageSize:   maxPageSize,
		SortColumn: sortColumn,
		SortDir:    sortDir,
		Filters:    filters,
	}

	data, err := t.provider.GetData(ctx, *req)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to get data: %v", err), http.StatusInternalServerError)
		return
	}

	// Generate CSV filename from table ID or base path
	filename := t.options.ID
	if filename == "" {
		filename = strings.TrimPrefix(strings.TrimSuffix(t.options.BasePath, "/"), "/")
		filename = strings.ReplaceAll(filename, "/", "_")
	}
	if filename == "" {
		filename = "export"
	}

	// Set headers for CSV download
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.csv\"", filename))
	w.Header().Set("Cache-Control", "no-cache")

	// Create CSV writer
	csvWriter := csv.NewWriter(w)
	defer csvWriter.Flush()

	// Write header row
	headers := make([]string, len(t.options.Columns))
	for i, col := range t.options.Columns {
		headers[i] = col.Header
	}
	if err := csvWriter.Write(headers); err != nil {
		http.Error(w, fmt.Sprintf("Failed to write CSV header: %v", err), http.StatusInternalServerError)
		return
	}

	// Write data rows
	for _, row := range data.Rows {
		csvRow := make([]string, len(t.options.Columns))
		for i, col := range t.options.Columns {
			// Get field value
			var value any
			if rowMap, ok := row.(map[string]any); ok {
				// Try by ID first
				if val, exists := rowMap[col.ID]; exists {
					value = val
				} else if val, exists := rowMap[col.Field]; exists {
					value = val
				} else {
					// Try using GetFieldValue for nested fields
					value = GetFieldValue(row, col.Field)
				}
			} else {
				value = GetFieldValue(row, col.Field)
			}

			// Format the value for CSV (remove HTML formatting)
			csvRow[i] = t.formatValueForCSV(value, col)
		}
		if err := csvWriter.Write(csvRow); err != nil {
			http.Error(w, fmt.Sprintf("Failed to write CSV row: %v", err), http.StatusInternalServerError)
			return
		}
	}
}

var htmlTagRegex = regexp.MustCompile(`<[^>]*>`)

// formatValueForCSV formats a value for CSV export, removing HTML tags and formatting
func (t *Table) formatValueForCSV(value any, col Column) string {
	if value == nil {
		return ""
	}

	if col.CopyValue != nil {
		return col.CopyValue(value)
	}

	// For simple types that can be directly converted, use raw value
	// This avoids issues where formatters output values in HTML attributes (e.g., <time-renderer timestamp="..."/>)
	// which would become empty after stripping HTML tags
	switch v := value.(type) {
	case string:
		return v
	case []string:
		return strings.Join(v, ", ")
	case time.Time:
		if v.IsZero() {
			return ""
		}
		return v.Format(time.RFC3339)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", v)
	}

	// Skip complex types (maps, slices of any, structs) - they don't serialize well to CSV
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
		return ""
	case reflect.Ptr:
		if rv.IsNil() {
			return ""
		}
		elem := rv.Elem()
		if elem.Kind() == reflect.Map || elem.Kind() == reflect.Struct {
			return ""
		}
	}

	// Fallback for any other types
	if stringer, ok := value.(fmt.Stringer); ok {
		return stringer.String()
	}
	return fmt.Sprintf("%v", value)
}

// containsValue reports whether a comma-separated string contains the given value.
func containsValue(csv, value string) bool {
	for _, v := range strings.Split(csv, ",") {
		if strings.TrimSpace(v) == value {
			return true
		}
	}
	return false
}

// splitByComma splits a comma-separated string into non-empty trimmed parts.
func splitByComma(csv string) []string {
	var parts []string
	for _, v := range strings.Split(csv, ",") {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	return parts
}

// removeValue returns csv with value removed, preserving order.
func removeValue(csv, value string) string {
	var parts []string
	for _, v := range strings.Split(csv, ",") {
		if v = strings.TrimSpace(v); v != "" && v != value {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ",")
}

// deduplicateCSV splits all values by comma, deduplicates them while preserving
// order, and returns a single comma-separated string.
//
// Sort, pagination, and page-size buttons bake existing filter values into their
// hx-get URL at render time (e.g. &filter_status=FAILED%2CERRORED) AND use
// hx-include=".filter-input" which re-submits the <select multiple> live values
// as separate params (filter_status=FAILED, filter_status=ERRORED). The server
// therefore receives ["FAILED,ERRORED","FAILED","ERRORED"]. This function
// normalises that to "FAILED,ERRORED".
func deduplicateCSV(values []string) string {
	seen := make(map[string]struct{})
	var unique []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				if _, exists := seen[part]; !exists {
					seen[part] = struct{}{}
					unique = append(unique, part)
				}
			}
		}
	}
	return strings.Join(unique, ",")
}

// Written by the page-size select in ui/webcomponents/table.ts. A cookie because the server
// needs the value before it renders.
const tablePageSizeCookie = "maestroTablePageSize"

// resolvePageSize returns the effective page size. An explicit parameter wins so a shared
// link renders at the size it was sent with.
func (t *Table) resolvePageSize(r *http.Request, pageSizeStr string) int {
	if pageSizeStr != "" {
		size, err := strconv.Atoi(pageSizeStr)
		if err != nil || size < 1 {
			return t.options.PageSizes[0]
		}
		return size
	}

	// No page-size select on these, so a stored preference would be unchangeable.
	if t.options.HidePagination || t.options.InfiniteScroll {
		return t.options.PageSizes[0]
	}

	cookie, err := r.Cookie(tablePageSizeCookie)
	if err != nil {
		return t.options.PageSizes[0]
	}
	preferred, err := strconv.Atoi(cookie.Value)
	if err != nil || preferred < 1 {
		return t.options.PageSizes[0]
	}
	return clampToPageSizes(preferred, t.options.PageSizes)
}

// clampToPageSizes returns the largest offered size not above preferred, so a preference can
// never load more rows than a table allows. PageSizes is not guaranteed sorted.
func clampToPageSizes(preferred int, pageSizes []int) int {
	best := 0
	for _, size := range pageSizes {
		if size <= preferred && size > best {
			best = size
		}
	}
	if best == 0 {
		return pageSizes[0]
	}
	return best
}

// parseRequest extracts table request parameters from an HTTP request
func (t *Table) parseRequest(r *http.Request) *TableRequest {
	// Extract parameters from request
	pageStr := r.FormValue("page")
	pageSizeStr := r.FormValue("page_size")
	sortColumn := r.FormValue("sort")
	sortDirStr := r.FormValue("dir")

	// Parse page number
	page := 1
	if pageStr != "" {
		var err error
		page, err = strconv.Atoi(pageStr)
		if err != nil || page < 1 {
			page = 1
		}
	}

	// Parse page size
	pageSize := t.resolvePageSize(r, pageSizeStr)

	// Determine sort column and direction
	sortDir := SortAsc
	if sortColumn == "" && t.options.DefaultSort != nil {
		sortColumn = t.options.DefaultSort.Column
		sortDir = t.options.DefaultSort.Direction
	}

	// Parse sort direction from query parameter
	if sortDirStr != "" {
		if sortDirStr == string(SortDesc) {
			sortDir = SortDesc
		} else {
			sortDir = SortAsc
		}
	}

	// Extract filters
	filters := make(map[string]string)
	for _, col := range t.options.Columns {
		if col.Filterable {
			if col.MultiSelectFilter {
				if values, ok := r.Form["filter_"+col.ID]; ok && len(values) > 0 {
					if csv := deduplicateCSV(values); csv != "" {
						filters[col.ID] = csv
					}
				}
			} else if value := r.FormValue("filter_" + col.ID); value != "" {
				filters[col.ID] = value
			}
			if value := r.FormValue("filter_" + col.ID + "_text"); value != "" {
				filters[col.ID+"_text"] = value
			}
			if filters[col.ID] == "" && col.DefaultFilterValue != "" {
				filters[col.ID] = col.DefaultFilterValue
			}
		}
	}
	for _, param := range t.options.ExtraFilterParams {
		if value := r.FormValue(param); value != "" {
			filters[param] = value
		}
	}

	// Create the request
	req := &TableRequest{
		Page:       page,
		PageSize:   pageSize,
		SortColumn: sortColumn,
		SortDir:    sortDir,
		Filters:    filters,
	}

	// Handle cursor-based pagination if enabled
	if t.options.CursorPagination {
		nextTokenParam := t.options.NextTokenParam

		// Extract token from request
		if nextToken := r.FormValue(nextTokenParam); nextToken != "" {
			req.NextToken = nextToken
		}
	}

	// Parse group_by parameter
	if groupBy := r.FormValue("group_by"); groupBy != "" {
		for _, col := range t.options.Columns {
			if col.ID == groupBy && col.Groupable {
				req.GroupBy = groupBy
				req.GroupByPattern = col.GroupByPattern
				break
			}
		}
	}

	return req
}

// GetFieldValue retrieves a value from a struct using dot notation field path
func GetFieldValue(data any, fieldPath string) any {
	parts := strings.Split(fieldPath, ".")
	current := reflect.ValueOf(data)

	// Handle nil data
	if !current.IsValid() {
		return nil
	}

	// Dereference pointer if needed
	if current.Kind() == reflect.Ptr {
		if current.IsNil() {
			return nil
		}
		current = current.Elem()
	}

	// Navigate the field path
	for _, part := range parts {
		// Handle maps specially
		if current.Kind() == reflect.Map {
			mapKey := reflect.ValueOf(part)
			current = current.MapIndex(mapKey)
			if !current.IsValid() {
				return nil
			}
			continue
		}

		// Must be a struct to navigate further
		if current.Kind() != reflect.Struct {
			return nil
		}

		// Get the field by name
		current = current.FieldByName(part)
		if !current.IsValid() {
			return nil
		}

		// Dereference pointer if needed
		if current.Kind() == reflect.Ptr {
			if current.IsNil() {
				return nil
			}
			current = current.Elem()
		}
	}

	// Return the interface value
	return current.Interface()
}

func multiSelectAriaLabel(row any, idField string, secondaryField string) string {
	rowID := fieldLabelValue(row, idField)
	secondaryID := fieldLabelValue(row, secondaryField)
	if secondaryID != "" {
		return fmt.Sprintf("Select %s/%s", secondaryID, rowID)
	}
	if rowID == "" {
		return "Select row"
	}
	return fmt.Sprintf("Select %s", rowID)
}

func fieldLabelValue(row any, field string) string {
	if field == "" {
		return ""
	}
	value := strings.TrimSpace(fmt.Sprint(GetFieldValue(row, field)))
	if value == "<nil>" {
		return ""
	}
	return value
}

func (t *Table) hasGroupableColumns() bool {
	for _, col := range t.options.Columns {
		if col.Groupable {
			return true
		}
	}
	return false
}

// buildRowGroupsFromSummaries creates RowGroups from pre-computed GroupSummary metadata
// and pre-paginated rows returned by GroupedDataProvider.
func buildRowGroupsFromSummaries(gd GroupedTableData, req *TableRequest, groupCol Column, formatters map[string]FieldFormatter) []RowGroup {
	if len(gd.GroupSummaries) == 0 {
		return nil
	}

	startIdx := (req.Page - 1) * req.PageSize
	endIdx := startIdx + req.PageSize

	var groups []RowGroup
	flatIdx := 0
	cumulativeRows := 0
	for _, gs := range gd.GroupSummaries {
		if flatIdx >= len(gd.Rows) {
			break
		}

		groupStart := cumulativeRows
		groupEnd := cumulativeRows + gs.TotalRows

		overlapStart := groupStart
		if startIdx > overlapStart {
			overlapStart = startIdx
		}
		overlapEnd := groupEnd
		if endIdx < overlapEnd {
			overlapEnd = endIdx
		}

		if overlapStart < overlapEnd {
			count := overlapEnd - overlapStart
			if remaining := len(gd.Rows) - flatIdx; count > remaining {
				count = remaining
			}
			if count <= 0 {
				continue
			}
			displayValue := template.HTML(template.HTMLEscapeString(gs.Value))
			if formatter, exists := formatters[groupCol.ID]; exists {
				displayValue = formatter(gs.Value)
			} else if formatter, exists := formatters[groupCol.Field]; exists {
				displayValue = formatter(gs.Value)
			}

			groups = append(groups, RowGroup{
				Value:        gs.Value,
				DisplayValue: displayValue,
				Rows:         gd.Rows[flatIdx : flatIdx+count],
				TotalRows:    gs.TotalRows,
			})
			flatIdx += count
		}

		cumulativeRows += gs.TotalRows
	}

	return groups
}

// hasRowKey checks if a row map has a specific key.
// Unlike Go template's {{with}}, this properly handles falsy values (false, 0, "").
func hasRowKey(row any, key string) bool {
	if m, ok := row.(map[string]any); ok {
		_, exists := m[key]
		return exists
	}
	return false
}

// getRowValueForColumn retrieves a value from a row using the column's ID first, then Field as fallback.
func getRowValueForColumn(row any, col Column) any {
	m, ok := row.(map[string]any)
	if !ok {
		return nil
	}
	if val, exists := m[col.ID]; exists {
		return val
	}
	if val, exists := m[col.Field]; exists {
		return val
	}
	return nil
}

// hasRowValueForColumn checks if a row has a value for the given column (using ID or Field).
func hasRowValueForColumn(row any, col Column) bool {
	m, ok := row.(map[string]any)
	if !ok {
		return false
	}
	_, existsID := m[col.ID]
	_, existsField := m[col.Field]
	return existsID || existsField
}

// getCopyValueForColumn returns a string suitable for copying to clipboard.
// Uses the column's CopyValue function if set, otherwise only returns string values.
// Non-string types (structs, maps, etc.) return empty string unless CopyValue is defined.
func getCopyValueForColumn(row any, col Column) string {
	value := getRowValueForColumn(row, col)
	if value == nil {
		return ""
	}
	if col.CopyValue != nil {
		return col.CopyValue(value)
	}
	// Only copy string values by default - complex types need explicit CopyValue
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

// BuildQueryString builds a URL query string from a map of parameters
func BuildQueryString(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}

	values := url.Values{}
	for key, value := range params {
		values.Add(key, value)
	}

	return "?" + values.Encode()
}

func (t *Table) hasToggleableColumns() bool {
	for _, col := range t.options.Columns {
		if !col.Pinned {
			return true
		}
	}
	return false
}

// renderTable renders the table HTML using the provided state
func (t *Table) renderTable(state *TableState) (template.HTML, error) {
	// Calculate whether the table has filterable columns
	hasFilterableColumns := false
	var filterableColumns []Column
	for _, col := range t.options.Columns {
		if col.Filterable {
			hasFilterableColumns = true
			filterableColumns = append(filterableColumns, col)
		}
	}

	// Calculate pagination indexes
	var firstItemIndex, lastItemIndex int
	if state.CursorPagination {
		// For cursor pagination, we don't have meaningful index numbers
		// These values won't be displayed but need to be set to avoid template errors
		firstItemIndex = 1
		lastItemIndex = len(state.Rows)
	} else {
		// For standard pagination, calculate based on page number
		firstItemIndex = (state.CurrentPage-1)*state.PageSize + 1
		lastItemIndex = firstItemIndex + len(state.Rows) - 1
		if lastItemIndex < firstItemIndex {
			lastItemIndex = firstItemIndex
		}
	}

	// Create pagination window
	paginationWindow := calculatePaginationWindow(state.CurrentPage, state.TotalPages)

	// Build state query string for navigation
	stateQuery, _ := buildStateQueryString(state)

	// Check if any filters are active
	hasActiveFilters := len(state.Filters) > 0

	// Collect groupable columns
	hasGroupableColumns := t.hasGroupableColumns()
	var groupableColumns []Column
	if hasGroupableColumns {
		for _, col := range t.options.Columns {
			if col.Groupable {
				groupableColumns = append(groupableColumns, col)
			}
		}
	}

	// Create template data
	templateData := struct {
		*TableState
		HasFilterableColumns bool
		HasToggleableColumns bool
		HasGroupableColumns  bool
		HasActiveFilters     bool
		FilterableColumns    []Column
		GroupableColumns     []Column
		ShowPagination       bool
		FirstItemIndex       int
		LastItemIndex        int
		StateQueryString     string
		PaginationWindow     PaginationWindow
	}{
		TableState:           state,
		HasFilterableColumns: hasFilterableColumns,
		HasToggleableColumns: t.hasToggleableColumns(),
		HasGroupableColumns:  hasGroupableColumns,
		HasActiveFilters:     hasActiveFilters,
		FilterableColumns:    filterableColumns,
		GroupableColumns:     groupableColumns,
		ShowPagination:       !state.HidePagination && len(state.PageSizes) > 0 && state.TotalPages > 1,
		FirstItemIndex:       firstItemIndex,
		LastItemIndex:        lastItemIndex,
		StateQueryString:     stateQuery,
		PaginationWindow:     paginationWindow,
	}

	var buf strings.Builder
	err := t.templates.ExecuteTemplate(&buf, "table", templateData)
	if err != nil {
		return "", fmt.Errorf("failed to render table template: %w", err)
	}

	return template.HTML(buf.String()), nil
}

// renderTableContent renders just the table content for HTMX requests
func (t *Table) renderTableContent(state *TableState) (template.HTML, error) {
	// Calculate whether the table has filterable columns
	hasFilterableColumns := false
	var filterableColumns []Column
	for _, col := range t.options.Columns {
		if col.Filterable {
			hasFilterableColumns = true
			filterableColumns = append(filterableColumns, col)
		}
	}

	// Calculate pagination indexes
	var firstItemIndex, lastItemIndex int
	if state.CursorPagination {
		// For cursor pagination, we don't have meaningful index numbers
		// These values won't be displayed but need to be set to avoid template errors
		firstItemIndex = 1
		lastItemIndex = len(state.Rows)
	} else {
		// For standard pagination, calculate based on page number
		firstItemIndex = (state.CurrentPage-1)*state.PageSize + 1
		lastItemIndex = firstItemIndex + len(state.Rows) - 1
		if lastItemIndex < firstItemIndex {
			lastItemIndex = firstItemIndex
		}
	}

	// Create pagination window
	paginationWindow := calculatePaginationWindow(state.CurrentPage, state.TotalPages)

	// Build state query string for navigation
	stateQuery, _ := buildStateQueryString(state)

	// Check if any filters are active
	hasActiveFilters := len(state.Filters) > 0

	// Collect groupable columns
	hasGroupableColumns := t.hasGroupableColumns()
	var groupableColumns []Column
	if hasGroupableColumns {
		for _, col := range t.options.Columns {
			if col.Groupable {
				groupableColumns = append(groupableColumns, col)
			}
		}
	}

	// Create template data
	templateData := struct {
		*TableState
		HasFilterableColumns bool
		HasToggleableColumns bool
		HasGroupableColumns  bool
		HasActiveFilters     bool
		FilterableColumns    []Column
		GroupableColumns     []Column
		ShowPagination       bool
		FirstItemIndex       int
		LastItemIndex        int
		StateQueryString     string
		PaginationWindow     PaginationWindow
	}{
		TableState:           state,
		HasFilterableColumns: hasFilterableColumns,
		HasToggleableColumns: t.hasToggleableColumns(),
		HasGroupableColumns:  hasGroupableColumns,
		HasActiveFilters:     hasActiveFilters,
		FilterableColumns:    filterableColumns,
		GroupableColumns:     groupableColumns,
		ShowPagination:       !state.HidePagination && len(state.PageSizes) > 0,
		FirstItemIndex:       firstItemIndex,
		LastItemIndex:        lastItemIndex,
		StateQueryString:     stateQuery,
		PaginationWindow:     paginationWindow,
	}

	var buf strings.Builder
	err := t.templates.ExecuteTemplate(&buf, "table_content", templateData)
	if err != nil {
		return "", fmt.Errorf("failed to render table content template: %w", err)
	}

	return template.HTML(buf.String()), nil
}

// renderTableAppendFragment renders only the new rows plus an OOB sentinel for infinite-scroll append responses.
func (t *Table) renderTableAppendFragment(state *TableState) (string, error) {
	// table_append_fragment only iterates rows and renders the updated sentinel;
	// it does not render pagination, filters, or grouping controls.
	templateData := struct {
		*TableState
		ShowPagination bool
	}{
		TableState:     state,
		ShowPagination: false,
	}
	var buf strings.Builder
	if err := t.templates.ExecuteTemplate(&buf, "table_append_fragment", templateData); err != nil {
		return "", fmt.Errorf("failed to render table append fragment: %w", err)
	}
	return buf.String(), nil
}

func (t *Table) collectExtraQueryParams(r *http.Request) map[string]string {
	values := make(map[string]string, len(t.options.ExtraQueryParams)+1)
	for _, param := range t.options.ExtraQueryParams {
		if param == tenant.QueryParam {
			continue
		}
		if v := r.FormValue(param); v != "" {
			values[param] = v
		}
	}
	// Table interactions must retain the tenant that scoped the rendered data.
	if tenantID := tenant.IdentifierFromContext(r.Context()); tenantID != "" {
		values[tenant.QueryParam] = tenantID
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

// buildStateQueryString builds a query string from the current state for maintaining state in URLs
func buildStateQueryString(state *TableState) (string, error) {
	values := url.Values{}

	// Skip pagination params if pagination is hidden
	if !state.HidePagination {
		// Handle cursor-based pagination differently
		if state.CursorPagination {
			// Add page size for cursor pagination
			values.Set("page_size", strconv.Itoa(state.PageSize))

			// Add token parameters if present
			if state.NextPageToken != "" {
				values.Set(state.NextTokenParam, state.NextPageToken)
			}
		} else {
			// Add core pagination parameters for standard pagination
			values.Set("page", strconv.Itoa(state.CurrentPage))
			values.Set("page_size", strconv.Itoa(state.PageSize))
		}
	}

	// Add sorting parameters if applicable
	if state.SortColumn != "" {
		values.Set("sort", state.SortColumn)
		values.Set("dir", string(state.SortDir))
	}

	// Build set of extra filter param names for quick lookup
	extraParams := make(map[string]struct{}, len(state.ExtraFilterParams))
	for _, p := range state.ExtraFilterParams {
		extraParams[p] = struct{}{}
	}

	// Add filters if present
	for k, v := range state.Filters {
		if v != "" {
			if _, isExtra := extraParams[k]; isExtra {
				values.Set(k, v)
			} else {
				values.Set("filter_"+k, v)
			}
		}
	}

	appendSubRowAccordionQueryValues(values, state)

	// Add group_by if set
	if state.GroupBy != "" {
		values.Set("group_by", state.GroupBy)
	}
	for param, value := range state.ExtraQueryParamValues {
		if value != "" {
			values.Set(param, value)
		}
	}

	if len(values) > 0 {
		return "?" + values.Encode(), nil
	}
	return "", nil
}

// buildInfiniteScrollNextURL returns the URL to fetch the next page for infinite scroll (cursor + append=1).
func buildInfiniteScrollNextURL(state *TableState) string {
	if state.NextPageToken == "" {
		return ""
	}
	values := url.Values{}
	values.Set(state.NextTokenParam, state.NextPageToken)

	// append=1 indicates that we want to append the new rows to the existing table
	// instead of returning the full table
	values.Set("append", "1")
	values.Set("page_size", strconv.Itoa(state.PageSize))
	if state.SortColumn != "" {
		values.Set("sort", state.SortColumn)
		values.Set("dir", string(state.SortDir))
	}
	extraParams := make(map[string]struct{}, len(state.ExtraFilterParams))
	for _, p := range state.ExtraFilterParams {
		extraParams[p] = struct{}{}
	}
	for k, v := range state.Filters {
		if v != "" {
			if _, isExtra := extraParams[k]; isExtra {
				values.Set(k, v)
			} else {
				values.Set("filter_"+k, v)
			}
		}
	}
	if state.GroupBy != "" {
		values.Set("group_by", state.GroupBy)
	}
	appendSubRowAccordionQueryValues(values, state)
	for param, value := range state.ExtraQueryParamValues {
		if value != "" {
			values.Set(param, value)
		}
	}
	return state.BasePath + "?" + values.Encode()
}
