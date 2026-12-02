// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Table functionality for Remediation Orchestrator
 * Handles multi-select, shift+click range selection, bulk actions, and filtering.
 */

import { pluralize } from './english-utils'

export function parseExpandSubrowFromURLSearch(search: string): string[] {
    const q = search.startsWith('?') ? search.slice(1) : search
    const params = new URLSearchParams(q)
    return parseExpandSubrowRawValues(params.getAll('expand_subrow'))
}

function parseExpandSubrowRawValues(raw: string[]): string[] {
    const nonEmpty = raw.map((s) => s.trim()).filter(Boolean)
    if (nonEmpty.length !== 1) {
        return []
    }
    const s = nonEmpty[0]
    if (!s.startsWith('[')) {
        return []
    }
    try {
        const parsed = JSON.parse(s) as unknown
        if (!Array.isArray(parsed)) {
            return []
        }
        const seen = new Set<string>()
        const out: string[] = []
        for (const x of parsed) {
            if (typeof x !== 'string') {
                continue
            }
            const id = x.trim()
            if (!id || seen.has(id)) {
                continue
            }
            seen.add(id)
            out.push(id)
        }
        return out
    } catch {
        return []
    }
}

/**
 * Stable fingerprint of `toggle_all` and `expand_subrow` query params (for
 * shareable-URL vs sessionStorage alignment). Exported for unit tests.
 */
export function accordionURLSearchSignature(search: string): string {
    const q = search.startsWith('?') ? search.slice(1) : search
    const params = new URLSearchParams(q)
    const toggleAllOn =
        params.get('toggle_all')?.toLowerCase() === 'true' ? 1 : 0
    const expanded = parseExpandSubrowFromURLSearch(search).sort()
    return `${toggleAllOn}|${expanded.join(',')}`
}

// Extend Window interface to include maestroTables
declare global {
    interface Window {
        maestroTables?: Record<string, Table>
        htmx: {
            process: (element: Element) => void
        }
    }
}

// Must match tablePageSizeCookie in table.go. Covered by ui-test/tests/table-page-size.spec.ts.
const TABLE_PAGE_SIZE_COOKIE = 'maestroTablePageSize'

const ONE_YEAR_MS = 365 * 24 * 60 * 60 * 1000
const TABLE_PREFERENCE_SAVE_DELAY_MS = 400

type ColumnPreference = { visible?: boolean; widthPx?: number }
type ColumnPreferences = Record<string, ColumnPreference>

function parseColumnPreferences(raw: string | null): ColumnPreferences {
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error('Invalid table column preferences')
    }
    return parsed as ColumnPreferences
}

function serializeColumnPreferences(columns: ColumnPreferences): string {
    const sorted: ColumnPreferences = {}
    for (const id of Object.keys(columns).sort()) {
        const preference = columns[id]
        sorted[id] = {}
        if (preference.visible !== undefined) {
            sorted[id].visible = preference.visible
        }
        if (preference.widthPx !== undefined) {
            sorted[id].widthPx = preference.widthPx
        }
    }
    return JSON.stringify(sorted)
}

function columnSetsEqual(left: Set<string>, right: Set<string>): boolean {
    return (
        left.size === right.size &&
        [...left].every((columnID) => {
            return right.has(columnID)
        })
    )
}

function parseRenderedColumnIDs(raw: string): string[] {
    const ids: unknown = JSON.parse(raw)
    if (
        !Array.isArray(ids) ||
        !ids.every((id) => {
            return typeof id === 'string'
        })
    ) {
        throw new Error('Rendered column IDs must be a JSON array of strings')
    }
    return ids
}

function columnVisibilityChanged(
    previous: ColumnPreferences,
    next: ColumnPreferences
): boolean {
    return [...new Set([...Object.keys(previous), ...Object.keys(next)])].some(
        (id) => {
            return previous[id]?.visible !== next[id]?.visible
        }
    )
}

function setCookie(name: string, value: string): void {
    const expires = new Date()
    expires.setTime(expires.getTime() + ONE_YEAR_MS)
    const secure = window.location.protocol === 'https:' ? ';Secure' : ''
    document.cookie = `${name}=${value};expires=${expires.toUTCString()};path=/;SameSite=Lax${secure}`
}

function getCookie(name: string): string | null {
    const parts = `; ${document.cookie}`.split(`; ${name}=`)
    if (parts.length !== 2) {
        return null
    }
    return parts[1].split(';')[0]
}

function parsePageSize(value: string): number | null {
    const pageSize = Number.parseInt(value, 10)
    return Number.isInteger(pageSize) && pageSize >= 1 ? pageSize : null
}

// One value for every table, not per-table.
export function savePageSizePreference(value: string): void {
    const pageSize = parsePageSize(value)
    if (pageSize === null) {
        throw new Error(`Invalid page size selection: ${value}`)
    }
    setCookie(TABLE_PAGE_SIZE_COOKIE, String(pageSize))
}

// Nothing else rewrites the cookie, so without this it dies a year after the last change.
export function refreshPageSizePreferenceExpiry(): void {
    const stored = getCookie(TABLE_PAGE_SIZE_COOKIE)
    if (stored === null) {
        return
    }
    const pageSize = parsePageSize(stored)
    if (pageSize !== null) {
        setCookie(TABLE_PAGE_SIZE_COOKIE, String(pageSize))
    }
}

export class Table {
    // Static registry of all table instances
    private static instances: Record<string, Table> = {}

    static get(tableId: string): Table {
        const instance = Table.instances[tableId]
        if (!instance) {
            throw new Error(`Table instance not found: ${tableId}`)
        }
        return instance
    }

    static parseExpandSubrow(search: string): string[] {
        return parseExpandSubrowFromURLSearch(search)
    }

    private tableId: string
    private tableEl: HTMLElement
    private storageKey: string
    private accordionStorageKey: string
    private colStorageKey: string
    private colWidthStorageKey: string
    private tableName: string | null
    private preferenceColumns: ColumnPreferences = {}
    private savedPreferenceJSON = '{}'
    private preferenceSaveTimer: ReturnType<typeof setTimeout> | null = null
    private preferenceSavesInFlight = new Set<number>()
    private preferenceRevision = 0
    private savedPreferenceRevision = 0
    private savedPreferenceVersion = 0
    private preferenceVersion = 0
    private migratingLegacyPreferences = false
    private preferenceRefreshNeeded = false
    private tableRequestSequence = 0
    private acceptedTableResponse = 0
    private htmxRequests = new WeakMap<XMLHttpRequest, number>()
    private pendingTableRequests = new Set<number>()
    private selectedColumnIDs: Set<string> | null = null
    private renderedColumnIDs: Set<string> | null = null
    private preferenceDestroyed = false
    private lastClickedCheckbox: HTMLInputElement | null = null

    // Bound event handlers for cleanup
    private handleClickCapture: (e: MouseEvent) => void
    private handleChange: (e: Event) => void
    private handleHtmxSettle: (e: Event) => void
    private handleHtmxSwap: (e: Event) => void
    private handleHtmxRenderError: (e: Event) => void
    private renderVersion = 0
    private requestRenderVersions = new WeakMap<XMLHttpRequest, number>()
    private handleHtmxRequest: (e: Event) => void
    private handleHtmxResponse: (e: Event) => void
    private handleHtmxRequestEnd: (e: Event) => void
    private handleFilterClose: (e: Event) => void
    private handleFilterDropdownOpen: (e: Event) => void
    private handleColumnResizePointerDown: (e: PointerEvent) => void
    private handlePreferencePageExit: (e: Event) => void

    // Infinite scroll: observer and loading guard
    private infiniteScrollObserver: IntersectionObserver | null = null
    private infiniteScrollLoading = false

    // Scroll vignette: tracks the ResizeObserver for cleanup
    private vignetteResizeObserver: ResizeObserver | null = null

    // Track last click event for shift+click detection
    private lastClickEvent: MouseEvent | null = null

    // After the first `restoreAccordionState`, URL-based session overwrite is skipped
    private accordionInitialSessionResolved = false

    constructor(tableId: string) {
        const el = document.getElementById(`table-${tableId}`)
        if (!el) {
            throw new Error(`Table element not found: table-${tableId}`)
        }

        this.tableId = tableId
        this.tableEl = el
        this.storageKey = `table-multiselect-${tableId}`
        this.accordionStorageKey = `table-accordion-${tableId}`
        this.colStorageKey = `table-columns-${tableId}`
        this.colWidthStorageKey = `table-col-widths-${tableId}`
        this.tableName = el.dataset.tableName ?? null
        if (this.tableName !== null) {
            this.preferenceRevision = Number(el.dataset.preferenceRevision ?? 0)
            this.savedPreferenceRevision = this.preferenceRevision
            this.preferenceColumns = parseColumnPreferences(
                el.dataset.preferenceColumns ?? null
            )
            this.savedPreferenceJSON = serializeColumnPreferences(
                this.preferenceColumns
            )
        }

        // Register this instance
        Table.instances[tableId] = this

        // Also expose on window for easy access from inline scripts
        if (!window.maestroTables) {
            window.maestroTables = {}
        }
        window.maestroTables[tableId] = this

        // Bind event handlers
        this.handleClickCapture = this.onClickCapture.bind(this)
        this.handleChange = this.onChange.bind(this)
        this.handleHtmxSettle = this.onHtmxSettle.bind(this)
        this.handleHtmxSwap = this.onHtmxSwap.bind(this)
        this.handleHtmxRenderError = this.onHtmxRenderError.bind(this)
        this.handleHtmxRequest = (event: Event) => {
            const { target, xhr } = (event as CustomEvent).detail
            if (target?.id === `table-content-${this.tableId}`) {
                const sequence = ++this.tableRequestSequence
                this.htmxRequests.set(xhr, sequence)
                this.pendingTableRequests.add(sequence)
            }
        }
        this.handleHtmxResponse = (event: Event) => {
            const { xhr } = (event as CustomEvent).detail
            const sequence = this.htmxRequests.get(xhr)
            if (
                sequence !== undefined &&
                xhr.status >= 200 &&
                xhr.status < 300
            ) {
                if (!this.acceptTableResponse(sequence)) event.preventDefault()
            }
        }
        this.handleHtmxRequestEnd = (event: Event) => {
            const { xhr } = (event as CustomEvent).detail
            const sequence = this.htmxRequests.get(xhr)
            if (sequence !== undefined) this.finishTableRequest(sequence)
        }
        this.handleFilterClose = this.onFilterClose.bind(this)
        this.handleFilterDropdownOpen = this.onFilterDropdownOpen.bind(this)
        this.handleColumnResizePointerDown =
            this.onColumnResizePointerDown.bind(this)

        this.handlePreferencePageExit = (event: Event) => {
            if (
                event.type === 'pagehide' ||
                document.visibilityState === 'hidden'
            ) {
                void this.flushPreferenceSave(true)
            }
        }

        // Attach event listeners
        this.tableEl.addEventListener('click', this.handleClickCapture, true)
        this.tableEl.addEventListener('change', this.handleChange)
        document.addEventListener('htmx:afterSettle', this.handleHtmxSettle)
        document.addEventListener('htmx:afterSwap', this.handleHtmxSwap)
        document.addEventListener('htmx:swapError', this.handleHtmxRenderError)
        document.addEventListener(
            'htmx:onLoadError',
            this.handleHtmxRenderError
        )
        this.tableEl.addEventListener('close', this.handleFilterClose, true)
        this.tableEl.addEventListener('open', this.handleFilterDropdownOpen)
        if (this.tableName !== null) {
            document.addEventListener(
                'htmx:beforeRequest',
                this.handleHtmxRequest
            )
            document.addEventListener(
                'htmx:beforeSwap',
                this.handleHtmxResponse
            )
            document.addEventListener(
                'htmx:afterRequest',
                this.handleHtmxRequestEnd
            )
            window.addEventListener('pagehide', this.handlePreferencePageExit)
            document.addEventListener(
                'visibilitychange',
                this.handlePreferencePageExit
            )
        }

        // Initial UI sync and restore accordion state (e.g. from sessionStorage after full page load)
        this.updateUI()
        this.restoreAccordionState()
        if (this.tableName !== null) {
            this.initializeBackendColumns()
            this.migrateLegacyColumnPreferences()
        }
        this.applyColumnVisibility()

        this.setupInfiniteScroll()
        this.setupScrollVignette()
        this.restoreColumnWidths()
        this.setupColumnResize()

        // Not table-scoped: touches the shared preference cookie, not this instance.
        refreshPageSizePreferenceExpiry()
    }

    destroy(): void {
        this.clearRendering(this.renderVersion)
        this.renderVersion++
        this.preferenceDestroyed = true
        if (
            this.preferenceSaveTimer !== null ||
            this.preferenceSavesInFlight.size > 0
        ) {
            void this.flushPreferenceSave(true)
        }
        document.removeEventListener(
            'htmx:beforeRequest',
            this.handleHtmxRequest
        )
        document.removeEventListener('htmx:beforeSwap', this.handleHtmxResponse)
        document.removeEventListener(
            'htmx:afterRequest',
            this.handleHtmxRequestEnd
        )
        window.removeEventListener('pagehide', this.handlePreferencePageExit)
        document.removeEventListener(
            'visibilitychange',
            this.handlePreferencePageExit
        )
        this.infiniteScrollObserver?.disconnect()
        this.infiniteScrollObserver = null
        this.vignetteResizeObserver?.disconnect()
        this.vignetteResizeObserver = null
        if (this.flexFillerRaf != null) {
            cancelAnimationFrame(this.flexFillerRaf)
            this.flexFillerRaf = null
        }
        this.pendingFlexFillerResizedCol = undefined
        this.tableEl.removeEventListener('click', this.handleClickCapture, true)
        this.tableEl.removeEventListener('change', this.handleChange)
        document.removeEventListener('htmx:afterSettle', this.handleHtmxSettle)
        document.removeEventListener('htmx:afterSwap', this.handleHtmxSwap)
        document.removeEventListener(
            'htmx:swapError',
            this.handleHtmxRenderError
        )
        document.removeEventListener(
            'htmx:onLoadError',
            this.handleHtmxRenderError
        )
        this.tableEl.removeEventListener('close', this.handleFilterClose, true)
        this.tableEl.removeEventListener('open', this.handleFilterDropdownOpen)
        this.tableEl.removeEventListener(
            'pointerdown',
            this.handleColumnResizePointerDown
        )

        // Remove from registry
        delete Table.instances[this.tableId]

        // Remove from window
        if (window.maestroTables) {
            delete window.maestroTables[this.tableId]
        }
    }

    /**
     * Infinite scroll: observes the sentinel and loads the next page when it enters view.
     * Shared by any table that enables CursorPagination + InfiniteScroll (server sets
     * data-infinite-scroll-sentinel and data-next-url in the template).
     *
     * How to use: set CursorPagination: true and InfiniteScroll: true in
     * TableOptions, ensure the data provider returns NextPageToken when there is more
     * data, and use a CSS-safe table ID (no dots or colons, e.g. sanitize hostnames).
     */
    private setupInfiniteScroll(): void {
        const sentinel = this.tableEl.querySelector<HTMLElement>(
            '[data-infinite-scroll-sentinel]'
        )
        if (!sentinel) return

        this.infiniteScrollObserver?.disconnect()
        this.infiniteScrollObserver = new IntersectionObserver(
            (entries) => {
                for (const entry of entries) {
                    if (!entry.isIntersecting) continue
                    this.loadNextInfiniteScrollPage()
                    break
                }
            },
            { root: null, rootMargin: '100px', threshold: 0 }
        )
        this.infiniteScrollObserver.observe(sentinel)
    }

    /**
     * Adds gradient vignettes to left/right edges of the table container
     * to hint at horizontal scroll. Attaches to the nve-grid shadow DOM
     * scrollbox and toggles data-scroll-left / data-scroll-right attributes.
     */
    setupScrollVignette(): void {
        const el = document.getElementById(`table-container-${this.tableId}`)
        if (!el) return
        const container: HTMLElement = el

        this.vignetteResizeObserver?.disconnect()
        this.vignetteResizeObserver = null

        const update = (scrollbox: HTMLElement) => {
            const threshold = 2
            if (scrollbox.scrollLeft > threshold) {
                container.setAttribute('data-scroll-left', '')
            } else {
                container.removeAttribute('data-scroll-left')
            }
            if (
                scrollbox.scrollLeft + scrollbox.clientWidth <
                scrollbox.scrollWidth - threshold
            ) {
                container.setAttribute('data-scroll-right', '')
            } else {
                container.removeAttribute('data-scroll-right')
            }
        }

        const attach = (scrollbox: HTMLElement) => {
            if (Table.instances[this.tableId] !== this) return
            scrollbox.addEventListener('scroll', () => update(scrollbox), {
                passive: true,
            })

            const multiselectCol = container.querySelector<HTMLElement>(
                'nve-grid-column[data-col-id="_multiselect"]'
            )
            const actionsCol = container.querySelector<HTMLElement>(
                'nve-grid-column[data-col-id="_row_actions"]'
            )
            const accordionCol = container.querySelector<HTMLElement>(
                'nve-grid-column[data-col-id="_subrow_accordion"]'
            )
            const cardContent =
                container.querySelector<HTMLElement>('nve-card-content')
            const cardHeader =
                container.querySelector<HTMLElement>('nve-card-header')
            const cardFooter =
                container.querySelector<HTMLElement>('nve-card-footer')

            const main = this.tableEl.hasAttribute('data-fit-viewport')
                ? this.tableEl.closest('main')
                : null
            const grid = container.querySelector<HTMLElement>('nve-grid')
            const card = container.querySelector<HTMLElement>('nve-card')

            const updateLayout = () => {
                if (main && grid && card) {
                    const gridRect = grid.getBoundingClientRect()
                    const footerSpace =
                        card.getBoundingClientRect().bottom - gridRect.bottom
                    const trailingSpace = Math.max(
                        0,
                        ...Array.from(main.children, (child) => {
                            return (
                                child.getBoundingClientRect().bottom -
                                this.tableEl.getBoundingClientRect().bottom
                            )
                        })
                    )
                    // Account for existing outer scroll so resizing cannot grow the table in a loop.
                    const height = Math.max(
                        160,
                        Math.floor(
                            main.getBoundingClientRect().bottom -
                                gridRect.top -
                                main.scrollTop -
                                footerSpace -
                                trailingSpace -
                                parseFloat(getComputedStyle(main).paddingBottom)
                        )
                    )
                    const value = `${height}px`
                    if (
                        container.style.getPropertyValue(
                            '--maestro-table-scroll-height'
                        ) !== value
                    ) {
                        container.style.setProperty(
                            '--maestro-table-scroll-height',
                            value
                        )
                    }
                    scrollbox.style.overscrollBehaviorY = 'contain'
                }
                const multiselectWidth = multiselectCol?.offsetWidth ?? 0
                if (multiselectWidth > 0) {
                    container.style.setProperty(
                        '--left-sticky-width',
                        `${multiselectWidth}px`
                    )
                }
                const actionsWidth = actionsCol?.offsetWidth ?? 0
                container.style.setProperty(
                    '--maestro-row-actions-column-width',
                    `${actionsWidth}px`
                )
                const stickyWidth =
                    actionsWidth + (accordionCol?.offsetWidth ?? 0)
                if (stickyWidth > 0) {
                    scrollbox.style.scrollPaddingRight = `${stickyWidth}px`
                }
                // Pinned cells end before the scrollbar; their widths alone do not
                // locate the shadow relative to the outer table container.
                const firstPinnedCol = accordionCol ?? actionsCol
                const controlsLeft = firstPinnedCol
                    ? firstPinnedCol.getBoundingClientRect().left
                    : scrollbox.getBoundingClientRect().left +
                      scrollbox.clientLeft +
                      scrollbox.clientWidth
                container.style.setProperty(
                    '--sticky-column-width',
                    `${container.getBoundingClientRect().right - controlsLeft}px`
                )
                if (cardContent) {
                    const containerRect = container.getBoundingClientRect()
                    const contentRect = cardContent.getBoundingClientRect()
                    const top = Math.round(contentRect.top - containerRect.top)
                    const bottom = Math.round(
                        containerRect.bottom - contentRect.bottom
                    )
                    container.style.setProperty('--gradient-top', `${top}px`)
                    container.style.setProperty(
                        '--gradient-bottom',
                        `${Math.max(0, bottom)}px`
                    )
                }
            }

            this.vignetteResizeObserver = new ResizeObserver(() => {
                update(scrollbox)
                updateLayout()
                if (this.tableEl.hasAttribute('data-fit-width')) {
                    this.scheduleEnsureFlexFillerColumn()
                }
            })
            this.vignetteResizeObserver.observe(scrollbox)
            if (cardContent && this.tableEl.hasAttribute('data-fit-width'))
                this.vignetteResizeObserver.observe(cardContent)
            if (main) this.vignetteResizeObserver.observe(main)
            if (grid) this.vignetteResizeObserver.observe(grid)
            if (cardHeader) this.vignetteResizeObserver.observe(cardHeader)
            if (cardFooter) this.vignetteResizeObserver.observe(cardFooter)

            updateLayout()
            update(scrollbox)
        }

        const findAndAttach = (attempts: number) => {
            const grid = container.querySelector('nve-grid')
            if (!grid?.shadowRoot) {
                if (attempts > 0) {
                    requestAnimationFrame(() => findAndAttach(attempts - 1))
                }
                return
            }
            const sb =
                grid.shadowRoot.querySelector<HTMLElement>(
                    '[part="_scrollbox"]'
                ) ??
                grid.shadowRoot.querySelector<HTMLElement>('[part=_scrollbox]')
            if (sb) {
                attach(sb)
            } else if (attempts > 0) {
                requestAnimationFrame(() => findAndAttach(attempts - 1))
            }
        }

        container.removeAttribute('data-scroll-left')
        container.removeAttribute('data-scroll-right')

        customElements.whenDefined('nve-grid').then(() => {
            const gridEl = container.querySelector('nve-grid')
            if (!gridEl) {
                findAndAttach(20)
                return
            }
            const grid = gridEl as HTMLElement & {
                updateComplete?: Promise<unknown>
            }
            if (grid.updateComplete) {
                grid.updateComplete.then(() => findAndAttach(10))
            } else {
                findAndAttach(20)
            }
        })
    }

    private getSavedColumnWidths(): Record<string, string> {
        if (this.tableName !== null) {
            const saved: Record<string, string> = {}
            for (const [id, preference] of Object.entries(
                this.preferenceColumns
            )) {
                if (preference.widthPx !== undefined) {
                    saved[id] = `${preference.widthPx}px`
                }
            }
            return saved
        }
        try {
            return JSON.parse(
                localStorage.getItem(this.colWidthStorageKey) ?? '{}'
            ) as Record<string, string>
        } catch {
            return {}
        }
    }

    private restoreColumnWidths(): void {
        if (!this.tableEl.hasAttribute('data-resizable-columns')) return
        const saved = this.getSavedColumnWidths()
        const hidden = this.getHiddenColumns()
        const colsById = this.getColumnsById()
        for (const [colId, col] of colsById) {
            if (colId.startsWith('_') || hidden.has(colId)) continue
            // Backend snapshots can predate a reset; absence of an override
            // must restore the configured width as well as remove saved widths.
            const width =
                saved[colId] ??
                (this.tableName !== null
                    ? col.getAttribute('data-col-base-width')
                    : undefined)
            if (width === undefined || width === '0' || width === '0px')
                continue
            // Never re-expand columns collapsed by hide-columns.
            const current = col.getAttribute('width')
            if (current === '0' || current === '0px') continue
            if (width === null) {
                if (current !== null) col.removeAttribute('width')
            } else if (current !== width) {
                col.setAttribute('width', width)
            }
        }
        this.ensureFlexFillerColumn()
        this.scheduleEnsureFlexFillerColumn()
    }

    private resetColumnWidths(): void {
        if (!this.tableEl.hasAttribute('data-resizable-columns')) return
        if (this.tableName !== null) {
            let changed = false
            for (const [id, preference] of Object.entries(
                this.preferenceColumns
            )) {
                if (preference.widthPx === undefined) continue
                delete preference.widthPx
                if (Object.keys(preference).length === 0) {
                    delete this.preferenceColumns[id]
                }
                changed = true
            }
            if (changed) this.schedulePreferenceSave()
        } else {
            localStorage.removeItem(this.colWidthStorageKey)
        }
        for (const col of this.tableEl.querySelectorAll<HTMLElement>(
            'nve-grid-column[data-col-id]'
        )) {
            const colId = col.getAttribute('data-col-id')
            if (!colId || colId.startsWith('_')) continue
            // Leave hide-columns collapses alone.
            const width = col.getAttribute('width')
            if (width === '0' || width === '0px') continue
            const baseWidth = col.getAttribute('data-col-base-width')
            if (baseWidth) {
                if (width !== baseWidth) {
                    col.setAttribute('width', baseWidth)
                }
            } else if (width) {
                col.removeAttribute('width')
            }
        }
        // Schedule only: nve-grid-header recomputes its track vars from the
        // width attributes asynchronously, so measuring in this tick returns
        // pre-reset widths, and the filler pass would pin those stale pixels
        // back onto the columns it just cleared.
        this.scheduleEnsureFlexFillerColumn()
    }

    private saveResizedColumnWidths(columns: HTMLElement[]): void {
        const saved = this.getSavedColumnWidths()
        for (const col of columns) {
            const colId = col.getAttribute('data-col-id')
            const width = col.getAttribute('width')
            if (
                !colId ||
                colId.startsWith('_') ||
                width === '0' ||
                width === '0px'
            )
                continue

            const px = this.parsePxWidth(width)
            const basePx = this.parsePxWidth(
                col.getAttribute('data-col-base-width')
            )
            const overridden =
                px !== null &&
                px >= Table.MIN_COLUMN_WIDTH_PX &&
                px <= Table.MAX_COLUMN_WIDTH_PX &&
                px !== basePx

            if (this.tableName !== null) {
                const preference = { ...(this.preferenceColumns[colId] ?? {}) }
                if (overridden) {
                    preference.widthPx = Math.round(px)
                } else {
                    delete preference.widthPx
                }
                if (Object.keys(preference).length === 0) {
                    delete this.preferenceColumns[colId]
                } else {
                    this.preferenceColumns[colId] = preference
                }
            } else if (overridden && width) {
                saved[colId] = width
            } else {
                delete saved[colId]
            }
        }

        if (this.tableName !== null) {
            this.schedulePreferenceSave()
            if (this.preferenceSaveTimer !== null) {
                clearTimeout(this.preferenceSaveTimer)
                this.preferenceSaveTimer = null
            }
            void this.flushPreferenceSave()
            return
        }

        if (Object.keys(saved).length === 0) {
            localStorage.removeItem(this.colWidthStorageKey)
        } else {
            localStorage.setItem(this.colWidthStorageKey, JSON.stringify(saved))
        }
    }

    /**
     * Keep the table at container width when columns shrink: give leftover space to
     * one data column (authored flex if present, else the last visible data column)
     * that has no saved manual width, so accordion/actions stay on the right.
     *
     * Uses definite px widths only — never 1fr — because header and row are separate
     * grid formatting contexts; 1fr/minmax(auto, ...) resolve differently and misalign.
     */
    private static readonly MIN_COLUMN_WIDTH_PX = 60
    private static readonly MAX_COLUMN_WIDTH_PX = 4000
    private static readonly PX_WIDTH_RE = /^(\d+(?:\.\d+)?)px$/
    private static readonly MINMAX_MIN_RE = /^minmax\((\d+(?:\.\d+)?)px,/

    private flexFillerRaf: number | null = null
    private pendingFlexFillerResizedCol: HTMLElement | undefined

    private getColumnsById(): Map<string, HTMLElement> {
        const map = new Map<string, HTMLElement>()
        for (const col of this.tableEl.querySelectorAll<HTMLElement>(
            'nve-grid-column[data-col-id]'
        )) {
            const colId = col.getAttribute('data-col-id')
            if (colId) map.set(colId, col)
        }
        return map
    }

    private parsePxWidth(width: string | null): number | null {
        if (!width) return null
        const match = Table.PX_WIDTH_RE.exec(width)
        return match ? Number(match[1]) : null
    }

    /** Coalesce layout work to once per frame (critical during drag). */
    private scheduleEnsureFlexFillerColumn(resizedCol?: HTMLElement): void {
        if (resizedCol) {
            this.pendingFlexFillerResizedCol = resizedCol
        }
        if (this.flexFillerRaf != null) return
        this.flexFillerRaf = requestAnimationFrame(() => {
            this.flexFillerRaf = null
            const col = this.pendingFlexFillerResizedCol
            this.pendingFlexFillerResizedCol = undefined
            this.ensureFlexFillerColumn(col)
        })
    }

    private ensureFlexFillerColumn(resizedCol?: HTMLElement): void {
        if (!this.tableEl.hasAttribute('data-resizable-columns')) return

        const viewport =
            this.tableEl.querySelector<HTMLElement>('nve-card-content') ??
            this.tableEl.querySelector<HTMLElement>('nve-grid')
        if (!viewport) return
        const available = viewport.clientWidth
        if (available <= 0) return

        const allCols = Array.from(
            this.tableEl.querySelectorAll<HTMLElement>(
                'nve-grid-column[data-col-id]'
            )
        )
        const dataCols = Table.visibleDataColumns(allCols)
        if (dataCols.length === 0) return

        if (this.tableEl.hasAttribute('data-fit-width')) {
            // Each divider between two data columns has one handle, on the
            // left column. The last column ends at the container edge.
            const lastColumn = dataCols[dataCols.length - 1]
            for (const col of allCols) {
                col.toggleAttribute(
                    'data-col-resize-disabled',
                    col === lastColumn
                )
            }

            const scrollbox = this.tableEl
                .querySelector('nve-grid')
                ?.shadowRoot?.querySelector<HTMLElement>('[part="_scrollbox"]')
            this.fitColumnWidths(
                allCols,
                dataCols,
                Math.min(available, scrollbox?.clientWidth || available)
            )
            return
        }

        const saved = this.getSavedColumnWidths()
        const hasSavedWidth = (col: HTMLElement): boolean => {
            return (
                (this.parsePxWidth(saved[col.dataset.colId!] ?? null) ?? 0) > 0
            )
        }
        // Automatic fill must not replace a width the user explicitly chose.
        const authoredFlex = dataCols.find((col) => {
            return (
                !hasSavedWidth(col) &&
                (col.getAttribute('data-col-base-width') ?? '').includes('1fr')
            )
        })

        let filler: HTMLElement | undefined
        if (authoredFlex && authoredFlex !== resizedCol) {
            filler = authoredFlex
        } else {
            // Prefer the last data column as filler. If the user resized that
            // column, skip filler so the table can shrink instead of stealing
            // width from an earlier column.
            const last = dataCols[dataCols.length - 1]
            if (last && last !== resizedCol && !hasSavedWidth(last)) {
                filler = last
            }
        }
        if (!filler) return

        // Pin every non-filler data column to a definite px width.
        for (const col of dataCols) {
            if (col === filler) continue
            const width = col.getAttribute('width')
            if (this.parsePxWidth(width) != null) continue
            const px = Math.max(
                Table.MIN_COLUMN_WIDTH_PX,
                Math.round(col.getBoundingClientRect().width)
            )
            col.setAttribute('width', `${px}px`)
        }

        let used = 0
        for (const col of allCols) {
            if (col === filler) continue
            const width = col.getAttribute('width')
            if (width === '0' || width === '0px') continue
            used +=
                this.parsePxWidth(width) ??
                Math.round(col.getBoundingClientRect().width)
        }

        const minMatch = Table.MINMAX_MIN_RE.exec(
            filler.getAttribute('data-col-base-width') ?? ''
        )
        const minPx = minMatch
            ? Math.round(Number(minMatch[1]))
            : Math.max(
                  Table.MIN_COLUMN_WIDTH_PX,
                  Math.round(filler.getBoundingClientRect().width)
              )
        const nextWidth = `${Math.max(minPx, Math.floor(available - used))}px`
        if (filler.getAttribute('width') !== nextWidth) {
            filler.setAttribute('width', nextWidth)
        }
    }

    /** Data columns that are not hidden, in display order. */
    private static visibleDataColumns(columns: HTMLElement[]): HTMLElement[] {
        return columns.filter((col) => {
            const colId = col.getAttribute('data-col-id')
            if (!colId || colId.startsWith('_')) return false
            const width = col.getAttribute('width')
            return width !== '0' && width !== '0px'
        })
    }

    private columnMinimumWidths(columns: HTMLElement[]): number[] {
        const firstRow = this.tableEl.querySelector(
            'nve-grid-row[data-row-index]'
        )
        const cellMinimums = new Map(
            Array.from(
                firstRow?.querySelectorAll<HTMLElement>(
                    'nve-grid-cell[data-col-id]'
                ) ?? [],
                (cell) => {
                    return [
                        cell.dataset.colId,
                        parseFloat(getComputedStyle(cell).minWidth) || 0,
                    ]
                }
            )
        )
        return columns.map((col) => {
            return Math.ceil(
                Math.max(
                    Table.MIN_COLUMN_WIDTH_PX,
                    parseFloat(getComputedStyle(col).minWidth) || 0,
                    cellMinimums.get(col.dataset.colId) ?? 0,
                    Number(
                        Table.MINMAX_MIN_RE.exec(
                            col.dataset.colBaseWidth ?? ''
                        )?.[1] ?? 0
                    )
                )
            )
        })
    }

    private fitColumnWidths(
        allColumns: HTMLElement[],
        columns: HTMLElement[],
        available: number
    ): void {
        const minimums = this.columnMinimumWidths(columns)
        const widths = columns.map((col, index) => {
            return Math.max(
                minimums[index],
                Math.round(
                    this.parsePxWidth(col.getAttribute('width')) ??
                        col.getBoundingClientRect().width
                )
            )
        })
        const reserved = allColumns
            .filter((col) => {
                return (
                    !columns.includes(col) &&
                    col.getAttribute('width') !== '0' &&
                    col.getAttribute('width') !== '0px'
                )
            })
            .reduce((sum, col) => {
                return (
                    sum +
                    (this.parsePxWidth(col.getAttribute('width')) ??
                        col.getBoundingClientRect().width)
                )
            }, 0)
        const minimumTotal = minimums.reduce((sum, width) => {
            return sum + width
        }, 0)
        // Preserve minimums when a narrow viewport cannot contain every column.
        const budget = Math.max(minimumTotal, Math.floor(available - reserved))

        let excess =
            widths.reduce((sum, width) => {
                return sum + width
            }, 0) - budget
        let capacity = widths.reduce((sum, width, index) => {
            return sum + width - minimums[index]
        }, 0)
        for (let index = 0; index < columns.length && excess > 0; index++) {
            const room = widths[index] - minimums[index]
            if (room <= 0) continue
            const reduction = Math.min(
                room,
                Math.ceil((excess * room) / capacity)
            )
            widths[index] -= reduction
            excess -= reduction
            capacity -= room
        }

        const flexIndex = columns.findIndex((col) => {
            return (col.dataset.colBaseWidth ?? '').includes('1fr')
        })
        const fillerIndex = flexIndex >= 0 ? flexIndex : columns.length - 1
        widths[fillerIndex] += Math.max(
            0,
            budget -
                widths.reduce((sum, width) => {
                    return sum + width
                }, 0)
        )
        for (const [index, col] of columns.entries()) {
            const width = `${widths[index]}px`
            if (col.getAttribute('width') !== width)
                col.setAttribute('width', width)
        }
    }

    private setupColumnResize(): void {
        if (!this.tableEl.hasAttribute('data-resizable-columns')) return
        this.tableEl.addEventListener(
            'pointerdown',
            this.handleColumnResizePointerDown
        )
    }

    private onColumnResizePointerDown(e: PointerEvent): void {
        const handle = (e.target as Element).closest('[data-col-resize-handle]')
        if (!(handle instanceof HTMLElement)) return

        const col = handle.closest('nve-grid-column')
        if (!(col instanceof HTMLElement)) return

        if (this.tableEl.hasAttribute('data-fit-width')) {
            this.startDividerResize(e, handle, col)
            return
        }

        e.preventDefault()
        handle.classList.add('dragging')

        const startX = e.clientX
        const startWidth = col.getBoundingClientRect().width
        handle.setPointerCapture(e.pointerId)

        const onMove = (moveEvent: PointerEvent): void => {
            const next = `${Math.round(
                Math.max(
                    Table.MIN_COLUMN_WIDTH_PX,
                    Math.min(
                        Table.MAX_COLUMN_WIDTH_PX,
                        startWidth + (moveEvent.clientX - startX)
                    )
                )
            )}px`
            if (col.getAttribute('width') === next) return
            col.setAttribute('width', next)
            this.scheduleEnsureFlexFillerColumn(col)
        }

        const onUp = (): void => {
            handle.classList.remove('dragging')
            handle.removeEventListener('pointermove', onMove)
            handle.removeEventListener('pointerup', onUp)
            handle.removeEventListener('pointercancel', onUp)
            // Flush any coalesced frame, then finalize synchronously.
            if (this.flexFillerRaf != null) {
                cancelAnimationFrame(this.flexFillerRaf)
                this.flexFillerRaf = null
            }
            this.pendingFlexFillerResizedCol = undefined
            this.ensureFlexFillerColumn(col)
            this.saveResizedColumnWidths([col])
        }

        handle.addEventListener('pointermove', onMove)
        handle.addEventListener('pointerup', onUp)
        handle.addEventListener('pointercancel', onUp)
    }

    /**
     * Drags the divider on the right edge of `col` in a fit-width table.
     * Every move starts from the widths at pointer down, so dragging back
     * restores them and growing and shrinking follow the same rule.
     */
    private startDividerResize(
        e: PointerEvent,
        handle: HTMLElement,
        col: HTMLElement
    ): void {
        // Start from the fitted widths, not from a fit still waiting for a frame.
        if (this.flexFillerRaf != null) {
            cancelAnimationFrame(this.flexFillerRaf)
            this.flexFillerRaf = null
        }
        this.pendingFlexFillerResizedCol = undefined
        this.ensureFlexFillerColumn()

        const columns = Table.visibleDataColumns(
            Array.from(this.getColumnsById().values())
        )
        const divider = columns.indexOf(col)
        // The last column ends at the container edge and has no divider.
        if (divider < 0 || divider === columns.length - 1) return

        e.preventDefault()
        handle.classList.add('dragging')
        handle.setPointerCapture(e.pointerId)

        const startX = e.clientX
        const minimums = this.columnMinimumWidths(columns)
        const startWidths = columns.map((column) => {
            return (
                this.parsePxWidth(column.getAttribute('width')) ??
                Math.round(column.getBoundingClientRect().width)
            )
        })

        const onMove = (moveEvent: PointerEvent): void => {
            const widths = Table.moveDivider(
                startWidths,
                minimums,
                divider,
                Math.round(moveEvent.clientX - startX)
            )
            for (const [index, column] of columns.entries()) {
                const width = `${widths[index]}px`
                if (column.getAttribute('width') !== width)
                    column.setAttribute('width', width)
            }
        }

        const onUp = (): void => {
            handle.classList.remove('dragging')
            handle.removeEventListener('pointermove', onMove)
            handle.removeEventListener('pointerup', onUp)
            handle.removeEventListener('pointercancel', onUp)
            this.saveResizedColumnWidths(columns)
        }

        handle.addEventListener('pointermove', onMove)
        handle.addEventListener('pointerup', onUp)
        handle.addEventListener('pointercancel', onUp)
    }

    /**
     * Returns the widths after moving the divider between columns `divider`
     * and `divider + 1` by `delta` pixels. The column behind the divider
     * grows; the columns ahead of it shrink, nearest first, down to their
     * minimums. The total width does not change.
     */
    private static moveDivider(
        widths: number[],
        minimums: number[],
        divider: number,
        delta: number
    ): number[] {
        const next = [...widths]
        const grower = delta > 0 ? divider : divider + 1
        const ahead: number[] = []
        if (delta > 0) {
            for (let index = divider + 1; index < widths.length; index++)
                ahead.push(index)
        } else {
            for (let index = divider; index >= 0; index--) ahead.push(index)
        }
        const room = function columnRoom(index: number): number {
            return Math.max(0, widths[index] - minimums[index])
        }
        let remaining = Math.min(
            Math.abs(delta),
            ahead.reduce((sum, index) => {
                return sum + room(index)
            }, 0),
            Math.max(0, Table.MAX_COLUMN_WIDTH_PX - widths[grower])
        )
        next[grower] += remaining
        for (const index of ahead) {
            const take = Math.min(remaining, room(index))
            next[index] -= take
            remaining -= take
        }
        return next
    }

    private finishTableRequest(sequence: number): void {
        this.pendingTableRequests.delete(sequence)
        // Failed or discarded navigation leaves the old sentinel in place.
        // Reobserve it so pagination can resume without another scroll gesture.
        if (
            !this.preferenceDestroyed &&
            !this.infiniteScrollLoading &&
            this.pendingTableRequests.size === 0
        ) {
            this.setupInfiniteScroll()
        }
    }

    private async loadNextInfiniteScrollPage(): Promise<void> {
        const sentinel = this.tableEl.querySelector<HTMLElement>(
            '[data-infinite-scroll-sentinel]'
        )
        if (!sentinel) return
        const nextUrl = sentinel.dataset.nextUrl
        if (
            !nextUrl ||
            this.infiniteScrollLoading ||
            this.pendingTableRequests.size > 0
        )
            return

        const requestSequence = this.tableRequestSequence
        const responseSequence = this.acceptedTableResponse
        this.infiniteScrollLoading = true
        sentinel.textContent = 'Loading'
        sentinel.style.width = '100%'
        sentinel.style.textAlign = 'center'
        sentinel.style.padding = 'var(--nve-ref-size-200, 8px) 0'
        const rowOffset = this.tableEl.querySelectorAll(
            'nve-grid-row[data-row-index]'
        ).length
        const url = `${nextUrl}${nextUrl.includes('?') ? '&' : '?'}row_offset=${rowOffset}`

        try {
            const resp = await window.maestro.fetch(url, {
                headers: { Accept: 'text/html' },
            })
            const html = await resp.text()
            if (
                !resp.ok ||
                this.preferenceDestroyed ||
                responseSequence !== this.acceptedTableResponse ||
                requestSequence !== this.tableRequestSequence
            )
                return
            const parser = new DOMParser()
            const doc = parser.parseFromString(html, 'text/html')
            const oob = doc.querySelector<HTMLElement>(
                '[id^="infinite-scroll-sentinel-"][hx-swap-oob="true"]'
            )
            if (this.tableName !== null) {
                const columns = oob?.dataset.renderedColumns
                if (columns === undefined) {
                    throw new Error(
                        'Infinite-scroll response is missing its column layout'
                    )
                }
                // Another tab can change the shared layout without advancing
                // this instance's request sequence. Replace headers and rows together.
                const appendedIDs = parseRenderedColumnIDs(columns)
                const renderedIDs = [...this.renderedColumnIDs!]
                if (
                    appendedIDs.length !== renderedIDs.length ||
                    appendedIDs.some((id, index) => {
                        return id !== renderedIDs[index]
                    })
                ) {
                    // The existing column refresh resets pagination and includes
                    // live filters; the address bar can contain the next-page cursor.
                    this.renderedColumnsInput().dispatchEvent(
                        new CustomEvent('columns-change', { bubbles: true })
                    )
                    return
                }
            }
            const rowNodes: ChildNode[] = []
            doc.body.childNodes.forEach((node) => {
                if (node !== oob && node.nodeType === Node.ELEMENT_NODE) {
                    rowNodes.push(node)
                }
            })
            // Sentinel may be outside nve-grid (grid allows only row/header/footer/placeholder). Append rows into the grid when possible.
            const grid = sentinel.previousElementSibling
            if (grid?.localName === 'nve-grid') {
                for (let i = 0; i < rowNodes.length; i++) {
                    grid.appendChild(rowNodes[i])
                }
            } else {
                const parent = sentinel.parentElement
                if (!parent) return
                for (let i = 0; i < rowNodes.length; i++) {
                    parent.insertBefore(rowNodes[i], sentinel)
                }
            }
            if (oob) {
                const newSentinel = oob.cloneNode(true) as HTMLElement
                newSentinel.removeAttribute('hx-swap-oob')
                sentinel.replaceWith(newSentinel)
                this.infiniteScrollObserver?.disconnect()
                this.infiniteScrollObserver?.observe(newSentinel)
            }
            const contentEl = document.getElementById(
                `table-content-${this.tableId}`
            )
            if (contentEl) {
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSettle', {
                        detail: { target: contentEl },
                    })
                )
            }
            this.updateUI()
            this.restoreAccordionState()
            this.applyColumnVisibility()
            ;(
                window as unknown as {
                    maestro?: { refreshSharedTooltips?: () => void }
                }
            ).maestro?.refreshSharedTooltips?.()
        } finally {
            this.infiniteScrollLoading = false
            const currentSentinel = this.tableEl.querySelector<HTMLElement>(
                '[data-infinite-scroll-sentinel]'
            )
            if (currentSentinel) {
                currentSentinel.textContent = ''
                currentSentinel.style.width = ''
                currentSentinel.style.textAlign = ''
                currentSentinel.style.padding = ''
            }
            if (
                !this.preferenceDestroyed &&
                this.pendingTableRequests.size === 0 &&
                (responseSequence !== this.acceptedTableResponse ||
                    requestSequence !== this.tableRequestSequence)
            ) {
                this.setupInfiniteScroll()
            }
        }
    }

    /**
     * Refresh the table data by fetching the current URL with HTMX headers.
     * This will update the table content without a full page reload.
     */
    async refresh(): Promise<Response> {
        const contentEl = document.getElementById(
            `table-content-${this.tableId}`
        )
        if (!contentEl) {
            throw new Error(
                `Table content element not found: table-content-${this.tableId}`
            )
        }

        // Get the current table URL with all query parameters
        const currentUrl = new URL(window.location.href)
        const sequence = ++this.tableRequestSequence
        this.pendingTableRequests.add(sequence)

        try {
            const response = await window.maestro.fetch(currentUrl.toString(), {
                headers: {
                    'HX-Request': 'true',
                    'HX-Target': `table-content-${this.tableId}`,
                },
            })

            if (!response.ok) {
                throw new Error(
                    `Failed to refresh table: ${response.statusText}`
                )
            }

            const html = await response.text()
            if (!this.acceptTableResponse(sequence)) return response
            contentEl.innerHTML = html

            // Native innerHTML replacement does not initialize HTMX behavior
            // on the newly inserted pagination and filtering controls.
            window.htmx.process(contentEl)

            // Trigger htmx:afterSettle event for our listener to update UI
            const event = new CustomEvent('htmx:afterSettle', {
                detail: { target: contentEl, tableRequestSequence: sequence },
            })
            document.dispatchEvent(event)
            return response
        } catch (error) {
            console.error('Error refreshing table:', error)
            throw error
        } finally {
            this.finishTableRequest(sequence)
        }
    }

    private onClickCapture(e: MouseEvent): void {
        const target = e.target as HTMLElement

        const dropdownTrigger = e
            .composedPath()
            .find((element): element is HTMLElement => {
                if (!(element instanceof HTMLElement)) return false
                const target = element.getAttribute('popovertarget') ?? ''
                return (
                    target === `columns-dropdown-${this.tableId}` ||
                    target === `groupby-dropdown-${this.tableId}` ||
                    target.startsWith(`filter-dropdown-${this.tableId}-`)
                )
            })
        if (dropdownTrigger) {
            const dropdownId = dropdownTrigger.getAttribute('popovertarget')
            const dropdown = dropdownId
                ? document.getElementById(dropdownId)
                : null
            if (
                !(dropdown instanceof HTMLElement) ||
                dropdown.localName !== 'nve-dropdown'
            ) {
                throw new Error(`Table dropdown not found: ${dropdownId}`)
            }
            // Elements observes hidden and can open the popover itself; prevent
            // the browser's trigger action from immediately toggling it closed.
            e.preventDefault()
            if (dropdown.matches(':popover-open')) {
                dropdown.hidePopover()
            } else {
                dropdown.hidden = false
                dropdown.showPopover()
            }
        }

        const paginationControl = e
            .composedPath()
            .find((element): element is HTMLElement => {
                return (
                    element instanceof HTMLElement &&
                    element.hasAttribute('hx-get') &&
                    element.closest('[data-role="table-pagination"]') !== null
                )
            })
        if (paginationControl) {
            if (this.tableEl.hasAttribute('data-fit-viewport')) {
                this.tableEl
                    .querySelector('nve-grid')
                    ?.scrollTo({ top: 0, behavior: 'instant' })
            } else {
                this.tableEl.scrollIntoView({
                    behavior: 'auto',
                    block: 'start',
                })
            }
        }

        if (target.getAttribute('data-role') === 'multiselect-checkbox') {
            this.lastClickEvent = e
            return
        }

        const subrowToggle = target.closest<HTMLElement>(
            '[data-role="subrow-toggle"]'
        )
        if (subrowToggle) {
            this.handleSubrowAccordionChange(subrowToggle)
            return
        }

        const expandCollapseAll = target.closest<HTMLElement>(
            '[data-role="subrow-expand-collapse-all"]'
        )
        if (expandCollapseAll) {
            this.handleSubrowExpandCollapseAll(expandCollapseAll)
            return
        }

        // Handle column visibility toggle via menu item click
        const menuItem = target.closest<HTMLElement>('[data-col-toggle]')
        if (menuItem) {
            e.preventDefault()
            const colId = menuItem.dataset.colToggle!
            if (this.tableName !== null) {
                this.toggleBackendColumn(colId)
                return
            }
            const hidden = this.getHiddenColumns()
            if (hidden.has(colId)) {
                hidden.delete(colId)
            } else {
                hidden.add(colId)
            }
            this.saveHiddenColumns(hidden)
            this.applyColumnVisibility()
            this.restoreColumnWidths()
        }

        // nve-button may retarget clicks into shadow DOM; walk composedPath.
        const resetWidthsBtn = e
            .composedPath()
            .find(
                (el): el is HTMLElement =>
                    el instanceof HTMLElement &&
                    el.getAttribute('data-role') === 'reset-column-widths'
            )
        if (resetWidthsBtn) {
            e.preventDefault()
            this.resetColumnWidths()
            return
        }

        // Handle group-by menu item click
        const groupbyItem = target.closest<HTMLElement>('[data-groupby-option]')
        if (groupbyItem) {
            e.preventDefault()
            const value = groupbyItem.dataset.groupbyOption ?? ''
            const input = document.getElementById(
                `groupby-input-${this.tableId}`
            ) as HTMLInputElement | null
            if (input) {
                input.value = value
                input.dispatchEvent(new Event('change'))
            }
        }
    }

    private onChange(e: Event): void {
        const target = e.target as HTMLInputElement

        // Handle row checkbox
        if (target.getAttribute('data-role') === 'multiselect-checkbox') {
            if (this.lastClickEvent?.shiftKey) {
                const handled = this.handleShiftClick(
                    target,
                    this.lastClickEvent
                )
                if (handled) {
                    this.lastClickEvent = null
                    return
                }
            }
            this.handleRowCheckboxChange(target)
            this.setLastClicked(target)
            this.lastClickEvent = null
        }

        // Handle select-all checkbox
        if (target.id === `select-all-${this.tableId}`) {
            this.handleSelectAllChange(target)
        }

        // Delegated because the select is replaced on every swap.
        if (
            target instanceof HTMLSelectElement &&
            target.name === 'page_size'
        ) {
            savePageSizePreference(target.value)
        }
    }

    private onHtmxSwap(evt: Event): void {
        const { target, xhr } = (
            evt as CustomEvent<{
                target: HTMLElement
                xhr: XMLHttpRequest
            }>
        ).detail
        if (target.id !== `table-content-${this.tableId}`) return
        if (this.htmxRequests.has(xhr)) {
            // A save can finish before afterSettle. Refresh decisions must
            // already reflect the columns that this swap put in the DOM.
            this.renderedColumnIDs = new Set(
                parseRenderedColumnIDs(this.renderedColumnsInput().value)
            )
            this.preferenceRefreshNeeded = !columnSetsEqual(
                this.selectedColumnIDs!,
                this.renderedColumnIDs
            )
        }
        this.requestRenderVersions.set(xhr, ++this.renderVersion)
        this.tableEl.setAttribute('data-rendering', '')
        this.tableEl.setAttribute('aria-busy', 'true')
    }

    private onHtmxRenderError(evt: Event): void {
        const { xhr } = (evt as CustomEvent<{ xhr: XMLHttpRequest }>).detail
        const version = this.requestRenderVersions.get(xhr)
        if (version !== undefined) {
            this.requestRenderVersions.delete(xhr)
            this.clearRendering(version)
        }
    }

    private clearRendering(version: number): void {
        if (version !== this.renderVersion) return
        this.tableEl.removeAttribute('data-rendering')
        this.tableEl.removeAttribute('aria-busy')
    }

    private async finishRendering(
        version: number,
        resetScroll: boolean
    ): Promise<void> {
        let previousLayout = ''
        let stableFrames = 0
        let layoutFrames = 0
        let elements: (Element & {
            updateComplete?: Promise<boolean>
            isUpdatePending?: boolean
        })[] = []
        let refreshComponents = true
        try {
            while (version === this.renderVersion && this.tableEl.isConnected) {
                // Discover shadow children again after their parents update, but avoid
                // walking every cell on frames that only settle column geometry.
                if (refreshComponents) {
                    const roots: (Element | ShadowRoot)[] = [this.tableEl]
                    elements = []
                    for (let i = 0; i < roots.length; i++) {
                        for (const element of roots[i].querySelectorAll('*')) {
                            if (element.localName.includes('-'))
                                elements.push(element)
                            if (element.shadowRoot)
                                roots.push(element.shadowRoot)
                        }
                    }
                    const pending = elements.some((element) => {
                        return element.isUpdatePending
                    })
                    await Promise.all(
                        elements
                            .map((element) => {
                                return element.updateComplete
                            })
                            .filter((update): update is Promise<boolean> => {
                                return update !== undefined
                            })
                    )
                    refreshComponents = pending
                }
                await new Promise<void>((resolve) => {
                    requestAnimationFrame(() => {
                        resolve()
                    })
                })
                if (version !== this.renderVersion || !this.tableEl.isConnected)
                    return

                // A continuously changing layout must not leave a blocking mask forever.
                if (++layoutFrames > 60) {
                    throw new Error('Table layout did not settle')
                }
                refreshComponents ||= elements.some((element) => {
                    return element.isUpdatePending
                })

                // Width restoration and ResizeObservers can change pinned actions after
                // components render. Require consecutive painted layouts to agree.
                const layout = [
                    this.tableEl,
                    ...this.tableEl.querySelectorAll(
                        'nve-grid-header, nve-grid-column'
                    ),
                ]
                    .map((element) => {
                        const { x, y, width, height } =
                            element.getBoundingClientRect()
                        return `${x},${y},${width},${height}`
                    })
                    .join(';')
                if (
                    layout === previousLayout &&
                    !refreshComponents &&
                    this.flexFillerRaf === null
                ) {
                    stableFrames++
                    if (stableFrames >= 2) {
                        // Morphing and focus restoration can move the new grid after
                        // the click-time reset. Reset pagination once layout settles.
                        if (
                            resetScroll &&
                            this.tableEl.hasAttribute('data-fit-viewport')
                        ) {
                            this.tableEl.querySelector('nve-grid')!.scrollTo({
                                top: 0,
                                behavior: 'instant',
                            })
                        }
                        return
                    }
                } else {
                    stableFrames = 0
                }
                previousLayout = layout
            }
        } finally {
            this.clearRendering(version)
        }
    }

    // Visibility changes invalidate earlier reads because their rows have a
    // different column layout. Width-only saves can retain pending navigation.
    private acceptTableResponse(sequence: number): boolean {
        if (this.tableName === null) return true
        if (this.preferenceDestroyed || sequence < this.acceptedTableResponse)
            return false
        this.acceptedTableResponse = sequence
        return true
    }

    private onHtmxSettle(evt: Event): void {
        const customEvt = evt as CustomEvent<{
            target: HTMLElement
            xhr?: XMLHttpRequest
            requestConfig?: { elt: HTMLElement }
            tableRequestSequence?: number
        }>
        const contentEl = document.getElementById(
            `table-content-${this.tableId}`
        )
        if (
            contentEl &&
            (customEvt.detail.target === contentEl ||
                contentEl.contains(customEvt.detail.target))
        ) {
            const xhr = customEvt.detail.xhr
            const version = xhr
                ? this.requestRenderVersions.get(xhr)
                : undefined
            try {
                this.updateUI()
                // URL (HX-Push-Url) reflects server-filtered expand_subrow; resync so session
                // and hidden inputs match after pagination, even though those hiddens sit
                // outside the swapped fragment.
                this.resyncAccordionFromURL()
                this.restoreAccordionState()
                const sequence =
                    customEvt.detail.tableRequestSequence ??
                    (customEvt.detail.xhr
                        ? this.htmxRequests.get(customEvt.detail.xhr)
                        : undefined)
                // Appending infinite-scroll rows does not supply a new preference snapshot.
                if (
                    sequence !== undefined &&
                    sequence === this.acceptedTableResponse
                ) {
                    this.syncBackendColumnsAfterSettle()
                }
                this.applyColumnVisibility()
                this.restoreColumnWidths()
                window.maestro.refreshSharedTooltips()
                this.setupInfiniteScroll()
                this.setupScrollVignette()
                if (xhr && version !== undefined) {
                    this.requestRenderVersions.delete(xhr)
                    const source = customEvt.detail.requestConfig?.elt
                    const resetScroll = Boolean(
                        source?.closest('[data-role="table-pagination"]') ||
                        source?.matches('select[name="page_size"]')
                    )
                    void this.finishRendering(version, resetScroll).catch(
                        (error: unknown) => {
                            window.maestro.displayNotification({
                                title: 'Could not finish rendering table',
                                description: String(error),
                                type: 'error',
                            })
                        }
                    )
                }
            } catch (error) {
                if (version !== undefined) this.clearRendering(version)
                throw error
            }
        }
    }

    /** Row IDs that have subrow toggles in the current table fragment. */
    private getVisibleSubrowRowIds(): Set<string> {
        const ids = new Set<string>()
        this.tableEl
            .querySelectorAll<HTMLElement>('[data-role="subrow-toggle"]')
            .forEach((btn) => {
                const id = btn.dataset.rowId?.trim()
                if (id) {
                    ids.add(id)
                }
            })
        return ids
    }

    /**
     * Merge stored accordion state with the current location after HTMX swaps.
     * The URL often lists only expansions relevant to the server response; we keep
     * off-page IDs in session so pagination/sort restores prior row expansion.
     * Visible rows are synced from the URL so the DOM and query string stay aligned.
     */
    private resyncAccordionFromURL(): void {
        const params = new URLSearchParams(window.location.search)
        const prev = this.getAccordionState()
        if (params.get('toggle_all')?.toLowerCase() === 'true') {
            this.saveAccordionState({
                isToggleAll: true,
                toggledIDs: prev.isToggleAll
                    ? new Set(prev.toggledIDs)
                    : new Set<string>(),
            })
            return
        }

        const fromUrl = new Set(
            parseExpandSubrowFromURLSearch(window.location.search)
        )
        const onPage = this.getVisibleSubrowRowIds()

        let toggledIDs: Set<string>
        if (prev.isToggleAll) {
            // expand-all was on; URL now lists explicit expansions — trust URL only
            toggledIDs = new Set(fromUrl)
        } else {
            toggledIDs = new Set(prev.toggledIDs)
            // Keep expansions for rows not on this page; URL may only mention the current fragment.
            for (const id of fromUrl) {
                if (!onPage.has(id)) {
                    toggledIDs.add(id)
                }
            }
            for (const id of onPage) {
                if (fromUrl.has(id)) {
                    toggledIDs.add(id)
                } else {
                    toggledIDs.delete(id)
                }
            }
        }

        this.saveAccordionState({
            isToggleAll: false,
            toggledIDs,
        })
    }

    private onFilterClose(event: Event): void {
        const target = event.target as HTMLElement
        if (
            target.matches(
                `nve-dropdown[id^="filter-dropdown-${this.tableId}-"]`
            )
        ) {
            target.hidden = true
            return
        }

        const tag = target.closest('nve-tag')
        if (!tag) {
            return
        }

        const tableId = (tag as HTMLElement).dataset.tableId
        const columnId = (tag as HTMLElement).dataset.columnId

        if (tableId !== this.tableId || !columnId) {
            return
        }

        const selectEl = document.getElementById(
            `filter_dropdown_${tableId}_${columnId}`
        ) as HTMLSelectElement | null
        const textInputEl = document.getElementById(
            `filter_dropdown_text_${tableId}_${columnId}`
        ) as HTMLInputElement | null

        if (selectEl) {
            const filterValue = (tag as HTMLElement).dataset.filterValue
            if (selectEl.multiple && filterValue) {
                for (const opt of selectEl.options) {
                    if (opt.value === filterValue) {
                        opt.selected = false
                    }
                }
            } else {
                selectEl.value = ''
            }
        }
        if (textInputEl) {
            textInputEl.value = ''
        }
    }

    private onFilterDropdownOpen(e: Event): void {
        const dropdown = e.target as HTMLElement
        if (dropdown?.id?.startsWith('filter-dropdown-')) {
            const autofocusEl =
                dropdown.querySelector<HTMLElement>('[autofocus]')
            autofocusEl?.focus()
        }
    }

    private getHiddenColumns(): Set<string> {
        if (this.tableName !== null) {
            const selected = this.selectedColumnIDs ?? new Set<string>()
            return new Set(
                this.toggleableColumnIDs().filter((id) => {
                    return !selected.has(id)
                })
            )
        }
        try {
            const stored = localStorage.getItem(this.colStorageKey)
            return stored ? new Set(JSON.parse(stored)) : new Set()
        } catch {
            return new Set()
        }
    }

    private saveHiddenColumns(hidden: Set<string>): void {
        try {
            if (hidden.size === 0) {
                localStorage.removeItem(this.colStorageKey)
            } else {
                localStorage.setItem(
                    this.colStorageKey,
                    JSON.stringify([...hidden])
                )
            }
        } catch (e) {
            console.error('Failed to save column visibility:', e)
        }
    }

    private applyColumnVisibility(): void {
        if (this.tableName !== null) {
            this.applyBackendColumnVisibility()
            return
        }

        const initKey = `${this.colStorageKey}_init`
        const hidden = this.getHiddenColumns()

        // On first visit, seed hidden set from columns marked data-col-default-hidden.
        // Only set initKey after we find at least one such column, so if the column
        // dropdown is not in the DOM yet (e.g. table content loaded via HTMX), we
        // will seed on the next run (e.g. after htmx:afterSettle).
        if (localStorage.getItem(initKey) === null) {
            const defaultHidden = this.tableEl.querySelectorAll<HTMLElement>(
                '[data-col-default-hidden]'
            )
            defaultHidden.forEach((item) => {
                const colId = item.dataset.colToggle
                if (colId) hidden.add(colId)
            })
            this.saveHiddenColumns(hidden)
            if (defaultHidden.length > 0) {
                localStorage.setItem(initKey, '1')
            }
        }

        // Build set of known column IDs from the DOM to validate against
        const knownColIds = new Set(
            Array.from(
                this.tableEl.querySelectorAll<HTMLElement>(
                    'nve-grid-column[data-col-id]'
                )
            ).map((col) => col.dataset.colId!)
        )

        // Remove any pinned columns from the hidden set so they can't be hidden
        this.tableEl
            .querySelectorAll<HTMLElement>('nve-grid-column[data-col-pinned]')
            .forEach((col) => {
                const colId = col.dataset.colId
                if (colId) hidden.delete(colId)
            })

        // Dynamic columns can disappear temporarily; retain their saved preferences.
        this.saveHiddenColumns(hidden)
        const cleaned = new Set([...hidden].filter((id) => knownColIds.has(id)))

        // Collapse hidden column tracks by setting width="0" on nve-grid-column
        this.tableEl
            .querySelectorAll<HTMLElement>('nve-grid-column[data-col-id]')
            .forEach((col) => {
                const colId = col.dataset.colId!
                if (colId.startsWith('_')) {
                    return
                }
                if (cleaned.has(colId)) {
                    col.setAttribute('width', '0')
                } else {
                    // Restore to canonical base width; distributeColumnWidths() will scale
                    const baseWidth = col.dataset.colBaseWidth
                    if (baseWidth) {
                        col.setAttribute('width', baseWidth)
                    } else if (
                        col.getAttribute('width') === '0' ||
                        col.getAttribute('width') === '0px'
                    ) {
                        col.removeAttribute('width')
                    }
                }
            })

        // Inject CSS to hide content of collapsed columns, only for known IDs
        const styleEl = document.getElementById(
            `table-col-style-${this.tableId}`
        ) as HTMLStyleElement | null
        if (styleEl) {
            const rules = [...cleaned]
                .filter((colId) => knownColIds.has(colId))
                .map(
                    (colId) =>
                        `#table-${this.tableId} [data-col-id="${colId}"] { visibility: hidden !important; overflow: hidden !important; --padding: 0 !important; }`
                )
                .join('\n')
            styleEl.textContent = rules
        }

        // Sync check icons and selected state in the dropdown
        this.tableEl
            .querySelectorAll<HTMLElement>('[data-col-toggle]')
            .forEach((item) => {
                const colId = item.dataset.colToggle!
                const isVisible = !cleaned.has(colId)
                if (isVisible) {
                    item.setAttribute('selected', '')
                } else {
                    item.removeAttribute('selected')
                }
                const icon = item.querySelector<HTMLElement>(
                    `[data-col-check="${colId}"]`
                )
                if (icon) {
                    icon.style.visibility = isVisible ? 'visible' : 'hidden'
                }
            })

        this.updateColumnButtonState(cleaned)
    }

    private renderedColumnsInput(): HTMLInputElement {
        const input = this.tableEl.querySelector<HTMLInputElement>(
            'input[data-role="rendered-columns"]'
        )
        if (!input) {
            throw new Error(
                `Rendered columns input not found for table: ${this.tableId}`
            )
        }
        return input
    }

    private toggleableColumnIDs(): string[] {
        return Array.from(
            this.tableEl.querySelectorAll<HTMLElement>('[data-col-toggle]')
        ).map((item) => {
            const id = item.dataset.colToggle
            if (!id) {
                throw new Error('Column toggle is missing data-col-toggle')
            }
            return id
        })
    }

    private initializeBackendColumns(): void {
        const selected = new Set(
            parseRenderedColumnIDs(this.renderedColumnsInput().value)
        )
        this.selectedColumnIDs = selected
        this.renderedColumnIDs = new Set(selected)
    }

    private migrateLegacyColumnPreferences(): void {
        if (this.tableEl.hasAttribute('data-preference-exists')) return

        const storedHidden = localStorage.getItem(this.colStorageKey)
        const storedWidth = localStorage.getItem(this.colWidthStorageKey)
        let localVisibilityExists =
            storedHidden !== null ||
            localStorage.getItem(`${this.colStorageKey}_init`) !== null
        if (!localVisibilityExists && storedWidth === null) {
            return
        }

        // Recover visibility and widths independently so one malformed value
        // cannot discard the other. Successful saves replace the legacy data.
        let localHidden = new Set<string>()
        if (storedHidden !== null) {
            try {
                const parsed = JSON.parse(storedHidden) as unknown
                if (!Array.isArray(parsed)) {
                    throw new Error('Expected an array of column IDs')
                }
                const validIDs = parsed.filter((id): id is string => {
                    return typeof id === 'string'
                })
                if (validIDs.length !== parsed.length) {
                    console.warn(
                        'Ignoring invalid column IDs in legacy column visibility'
                    )
                }
                localHidden = new Set(validIDs)
            } catch (error) {
                localVisibilityExists = false
                console.warn(
                    'Could not migrate legacy column visibility; using table defaults',
                    error
                )
            }
        }

        for (const item of this.tableEl.querySelectorAll<HTMLElement>(
            '[data-col-toggle]'
        )) {
            const id = item.dataset.colToggle!
            if (!localVisibilityExists) continue
            const visible = !localHidden.has(id)
            const defaultVisible = !item.hasAttribute('data-col-default-hidden')
            const preference = { ...(this.preferenceColumns[id] ?? {}) }
            if (visible === defaultVisible) {
                delete preference.visible
            } else {
                preference.visible = visible
            }
            if (Object.keys(preference).length === 0) {
                delete this.preferenceColumns[id]
            } else {
                this.preferenceColumns[id] = preference
            }
            if (visible) {
                this.selectedColumnIDs!.add(id)
            } else {
                this.selectedColumnIDs!.delete(id)
            }
        }

        if (storedWidth !== null) {
            let widthEntries: [string, unknown][] = []
            try {
                const widths: unknown = JSON.parse(storedWidth)
                if (
                    widths === null ||
                    typeof widths !== 'object' ||
                    Array.isArray(widths)
                ) {
                    throw new Error('Expected an object of column widths')
                }
                widthEntries = Object.entries(widths)
            } catch (error) {
                console.warn(
                    'Could not migrate legacy column widths; using table defaults',
                    error
                )
            }
            const known = new Set([
                ...this.toggleableColumnIDs(),
                ...this.getColumnsById().keys(),
            ])
            for (const [id, width] of widthEntries) {
                if (!known.has(id) || id.startsWith('_')) continue
                const px =
                    typeof width === 'string' ? this.parsePxWidth(width) : null
                if (
                    px === null ||
                    px < Table.MIN_COLUMN_WIDTH_PX ||
                    px > Table.MAX_COLUMN_WIDTH_PX
                ) {
                    console.warn(
                        'Could not migrate legacy column width; using table default',
                        id
                    )
                    continue
                }
                const preference = { ...(this.preferenceColumns[id] ?? {}) }
                preference.widthPx = Math.round(px)
                this.preferenceColumns[id] = preference
            }
        }

        this.preferenceRefreshNeeded = !columnSetsEqual(
            this.selectedColumnIDs!,
            this.renderedColumnIDs!
        )
        this.migratingLegacyPreferences = true
        this.schedulePreferenceSave()
    }

    private schedulePreferenceSave(): void {
        if (this.tableName === null) return
        this.preferenceVersion++
        if (this.preferenceSaveTimer !== null) {
            clearTimeout(this.preferenceSaveTimer)
        }
        this.preferenceSaveTimer = setTimeout(() => {
            this.preferenceSaveTimer = null
            void this.flushPreferenceSave()
        }, TABLE_PREFERENCE_SAVE_DELAY_MS)
    }

    private async flushPreferenceSave(pageExit = false): Promise<void> {
        if (this.preferenceSaveTimer !== null) {
            clearTimeout(this.preferenceSaveTimer)
            this.preferenceSaveTimer = null
        }
        if (this.tableName === null) return
        if (
            this.preferenceSavesInFlight.size > 0 &&
            (!pageExit ||
                this.preferenceSavesInFlight.has(this.preferenceVersion))
        )
            return
        const columnsJSON = serializeColumnPreferences(this.preferenceColumns)
        if (
            columnsJSON === this.savedPreferenceJSON &&
            !this.migratingLegacyPreferences &&
            (this.preferenceSavesInFlight.size === 0 ||
                this.savedPreferenceVersion >= this.preferenceVersion)
        ) {
            this.refreshSavedColumns()
            return
        }

        const version = this.preferenceVersion
        this.preferenceSavesInFlight.add(version)
        let saved = false
        const url = `/api/v1/preferences/table/${encodeURIComponent(this.tableName)}`
        try {
            const revision = await this.putPreferenceSnapshot(
                url,
                columnsJSON,
                version
            )
            if (revision === null || revision < this.savedPreferenceRevision)
                return
            saved = true
            this.savedPreferenceRevision = revision
            this.savedPreferenceVersion = version
            // A reversal can match the current DOM while an earlier visibility
            // refresh is still pending. Width-only saves retain pending navigation.
            const visibilityChanged = columnVisibilityChanged(
                parseColumnPreferences(this.savedPreferenceJSON),
                parseColumnPreferences(columnsJSON)
            )
            this.savedPreferenceJSON = columnsJSON
            if (visibilityChanged) {
                this.acceptedTableResponse = ++this.tableRequestSequence
            }
            this.tableEl.dataset.preferenceRevision = String(revision)
            this.tableEl.dataset.preferenceColumns = columnsJSON
            this.tableEl.setAttribute('data-preference-exists', '')
            if (this.migratingLegacyPreferences) {
                localStorage.removeItem(this.colStorageKey)
                localStorage.removeItem(`${this.colStorageKey}_init`)
                localStorage.removeItem(this.colWidthStorageKey)
                this.migratingLegacyPreferences = false
            }
        } catch (error) {
            if (version === this.preferenceVersion) {
                window.maestro.displayNotification({
                    title: 'Could not save table preferences',
                    description: String(error),
                    type: 'error',
                })
            }
        } finally {
            this.preferenceSavesInFlight.delete(version)
            if (
                this.preferenceVersion !== version &&
                this.preferenceSaveTimer === null &&
                this.preferenceSavesInFlight.size === 0
            ) {
                void this.flushPreferenceSave(pageExit)
            } else if (saved && this.preferenceVersion === version) {
                this.refreshSavedColumns()
            }
        }
    }

    // Revisions let the exit snapshot overtake an in-flight save. A stale tab
    // can retry once from the stored revision; superseded snapshots stop here.
    private async putPreferenceSnapshot(
        url: string,
        columnsJSON: string,
        version: number,
        retryConflict = true
    ): Promise<number | null> {
        const revision = ++this.preferenceRevision
        const response = await window.maestro.fetch(url, {
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': String(revision),
            },
            body: JSON.stringify({
                formatVersion: 1,
                columns: JSON.parse(columnsJSON),
            }),
            keepalive: true,
        })
        if (response.status === 409) {
            if (
                version !== this.preferenceVersion ||
                revision < this.savedPreferenceRevision
            )
                return null
            if (retryConflict) {
                const current = await window.maestro.fetch(url, {
                    keepalive: true,
                    cache: 'no-store',
                })
                if (!current.ok)
                    throw new Error(`Server returned ${current.status}`)
                const currentRevision = Number(
                    current.headers.get('X-Preference-Revision')
                )
                if (
                    !Number.isSafeInteger(currentRevision) ||
                    currentRevision <= 0
                ) {
                    throw new Error(
                        'Server returned an invalid preference revision'
                    )
                }
                this.preferenceRevision = Math.max(
                    this.preferenceRevision,
                    currentRevision
                )
                if (version !== this.preferenceVersion) return null
                return this.putPreferenceSnapshot(
                    url,
                    columnsJSON,
                    version,
                    false
                )
            }
        }
        if (!response.ok) throw new Error(`Server returned ${response.status}`)
        return revision
    }

    private refreshSavedColumns(): void {
        if (this.preferenceDestroyed || !this.preferenceRefreshNeeded) return
        if (!this.selectedColumnIDs || !this.renderedColumnIDs) return
        if (columnSetsEqual(this.selectedColumnIDs, this.renderedColumnIDs)) {
            this.preferenceRefreshNeeded = false
            return
        }
        this.preferenceRefreshNeeded = false
        this.renderedColumnsInput().dispatchEvent(
            new CustomEvent('columns-change', { bubbles: true })
        )
    }

    private syncBackendColumnsAfterSettle(): void {
        if (this.tableName === null) return
        const input = this.renderedColumnsInput()
        this.renderedColumnIDs = new Set(parseRenderedColumnIDs(input.value))
        const responseColumns = parseColumnPreferences(
            input.dataset.preferenceColumns ?? null
        )
        const responseJSON = serializeColumnPreferences(responseColumns)
        const hasLocalChanges =
            this.preferenceSavesInFlight.size > 0 ||
            this.preferenceSaveTimer !== null ||
            serializeColumnPreferences(this.preferenceColumns) !==
                this.savedPreferenceJSON
        const responseRevision = Number(input.dataset.preferenceRevision ?? 0)
        if (
            !hasLocalChanges &&
            responseRevision >= this.savedPreferenceRevision
        ) {
            this.preferenceRevision = Math.max(
                this.preferenceRevision,
                responseRevision
            )
            this.savedPreferenceRevision = responseRevision
            this.tableEl.dataset.preferenceRevision = String(responseRevision)
            this.preferenceColumns = responseColumns
            this.savedPreferenceJSON = responseJSON
            this.tableEl.dataset.preferenceColumns = this.savedPreferenceJSON
            this.tableEl.toggleAttribute(
                'data-preference-exists',
                input.hasAttribute('data-preference-exists')
            )
            this.selectedColumnIDs = new Set(this.renderedColumnIDs)
        } else {
            this.preferenceRefreshNeeded = !columnSetsEqual(
                this.selectedColumnIDs!,
                this.renderedColumnIDs
            )
        }
    }

    private toggleBackendColumn(columnID: string): void {
        const selected = this.selectedColumnIDs!
        const visible = !selected.has(columnID)
        selected[visible ? 'add' : 'delete'](columnID)
        const item = Array.from(
            this.tableEl.querySelectorAll<HTMLElement>('[data-col-toggle]')
        ).find((candidate) => {
            return candidate.dataset.colToggle === columnID
        })
        if (!item) {
            throw new Error(`Column toggle not found: ${columnID}`)
        }
        const defaultVisible = !item.hasAttribute('data-col-default-hidden')
        const preference = { ...(this.preferenceColumns[columnID] ?? {}) }
        if (visible === defaultVisible) {
            delete preference.visible
        } else {
            preference.visible = visible
        }
        if (Object.keys(preference).length === 0) {
            delete this.preferenceColumns[columnID]
        } else {
            this.preferenceColumns[columnID] = preference
        }
        this.preferenceRefreshNeeded = !columnSetsEqual(
            selected,
            this.renderedColumnIDs!
        )
        this.applyBackendColumnVisibility()
        this.schedulePreferenceSave()
    }

    private applyBackendColumnVisibility(): void {
        const selected = this.selectedColumnIDs!
        const hidden = new Set(
            this.toggleableColumnIDs().filter((id) => {
                return !selected.has(id)
            })
        )
        this.tableEl
            .querySelectorAll<HTMLElement>('[data-col-toggle]')
            .forEach((item) => {
                const id = item.dataset.colToggle!
                const isVisible = selected.has(id)
                item.toggleAttribute('selected', isVisible)
                const icon = item.querySelector<HTMLElement>(
                    `[data-col-check="${id}"]`
                )
                if (icon) {
                    icon.classList.toggle('invisible', !isVisible)
                }
            })
        this.updateColumnButtonState(hidden)
    }

    private updateColumnButtonState(hidden: Set<string>): void {
        const btn = document.getElementById(`columns-button-${this.tableId}`)
        const label = document.getElementById(`columns-label-${this.tableId}`)
        if (!btn || !label) return

        const count = hidden.size
        btn.dataset.hiddenCount = String(count)
        if (count > 0) {
            label.textContent = `${count} hidden ${pluralize('column', count)}`
            btn.style.setProperty(
                '--background',
                'color-mix(in oklab, var(--nve-ref-color-blue-cobalt-1100) var(--nve-sys-contrast-mute-ratio), var(--nve-sys-contrast-mute-color))'
            )
            btn.style.setProperty(
                '--color',
                'color-mix(in oklab, var(--nve-ref-color-blue-cobalt-1100), var(--nve-sys-text-emphasis-color) 16%)'
            )
        } else {
            label.textContent = 'Hide columns'
            btn.style.removeProperty('--background')
            btn.style.removeProperty('--color')
        }
    }

    getSelectedRows(): { id: string; secondary: string; status: string }[] {
        try {
            const stored = sessionStorage.getItem(this.storageKey)
            const parsed = (stored ? JSON.parse(stored) : []) as {
                id: string
                secondary: string
                status?: string
            }[]
            // Normalize so callers can rely on `status` being a string. Older builds
            // stored selections without a status field; this keeps the return type
            // narrow without a runtime branch downstream.
            return parsed.map((s) => {
                return { ...s, status: s.status || '' }
            })
        } catch {
            return []
        }
    }

    private saveSelections(
        selections: { id: string; secondary: string; status: string }[]
    ): void {
        try {
            sessionStorage.setItem(this.storageKey, JSON.stringify(selections))
        } catch (e) {
            console.error('Failed to save selections:', e)
        }
    }

    updateUI(): void {
        const selections = this.getSelectedRows()
        const checkboxes = this.tableEl.querySelectorAll<HTMLInputElement>(
            '[data-role="multiselect-checkbox"]'
        )
        const bulkActionsPanel = document.getElementById(
            `bulk-actions-wrapper-${this.tableId}`
        )
        const selectedCountEl = document.getElementById(
            `selected-count-${this.tableId}`
        )
        const hiddenCountEl = document.getElementById(
            `hidden-count-${this.tableId}`
        )
        const selectAllCheckbox = document.getElementById(
            `select-all-${this.tableId}`
        ) as HTMLInputElement | null

        let visibleSelected = 0
        const visibleSelectedKeys = new Set<string>()
        checkboxes.forEach((cb) => {
            const rowId = cb.dataset.rowId || ''
            const secondaryId = cb.dataset.secondaryId || ''
            const isSelected = selections.some((s) => {
                return s.id === rowId && (s.secondary || '') === secondaryId
            })
            cb.checked = isSelected
            if (isSelected) {
                visibleSelected++
                visibleSelectedKeys.add(`${rowId}|${secondaryId}`)
            }
        })

        if (selectAllCheckbox) {
            selectAllCheckbox.checked =
                checkboxes.length > 0 && visibleSelected === checkboxes.length
            selectAllCheckbox.indeterminate =
                visibleSelected > 0 && visibleSelected < checkboxes.length
        }

        const totalSelected = selections.length
        // Use the deduped key count, not the raw checkbox count: MNST tables fan a
        // single result row out into one checkbox per node, which would otherwise
        // make hiddenSelected go negative and silently hide the indicator.
        const hiddenSelected = totalSelected - visibleSelectedKeys.size

        if (selectedCountEl) {
            selectedCountEl.textContent = String(totalSelected)
        }
        if (hiddenCountEl) {
            if (hiddenSelected > 0) {
                hiddenCountEl.textContent = `(${hiddenSelected} not visible)`
                hiddenCountEl.style.display = 'inline'
            } else {
                hiddenCountEl.style.display = 'none'
            }
        }

        if (bulkActionsPanel) {
            const isVisible = totalSelected > 0
            bulkActionsPanel.classList.toggle('fade-visible', isVisible)
            bulkActionsPanel.classList.toggle('fade-hidden', !isVisible)

            // Only update button labels when visible (keeps text stable during fade out)
            if (isVisible) {
                const bulkButtons =
                    bulkActionsPanel.querySelectorAll<HTMLElement>(
                        '[data-label]'
                    )
                bulkButtons.forEach((btn) => {
                    btn.textContent = pluralize(
                        btn.dataset.label || '',
                        totalSelected
                    )
                })
            }
        }
    }

    private handleRowCheckboxChange(cb: HTMLInputElement): void {
        const rowId = cb.dataset.rowId || ''
        const secondaryId = cb.dataset.secondaryId || ''
        const status = cb.dataset.rowStatus || ''
        const selections = this.getSelectedRows()

        if (cb.checked) {
            const alreadySelected = selections.some((s) => {
                return s.id === rowId && (s.secondary || '') === secondaryId
            })
            if (!alreadySelected) {
                // Persist row status alongside id so cross-page eligibility checks see all statuses,
                // not just visible ones.
                selections.push({ id: rowId, secondary: secondaryId, status })
            }
        } else {
            const idx = selections.findIndex((s) => {
                return s.id === rowId && (s.secondary || '') === secondaryId
            })
            if (idx !== -1) {
                selections.splice(idx, 1)
            }
        }

        this.saveSelections(selections)
        this.updateUI()
    }

    private handleSelectAllChange(selectAll: HTMLInputElement): void {
        const checkboxes = this.tableEl.querySelectorAll<HTMLInputElement>(
            '[data-role="multiselect-checkbox"]'
        )
        const selections = this.getSelectedRows()
        const shouldSelect = selectAll.checked

        checkboxes.forEach((cb) => {
            const rowId = cb.dataset.rowId || ''
            const secondaryId = cb.dataset.secondaryId || ''
            const status = cb.dataset.rowStatus || ''
            const existingIdx = selections.findIndex((s) => {
                return s.id === rowId && (s.secondary || '') === secondaryId
            })

            if (shouldSelect && existingIdx === -1) {
                selections.push({ id: rowId, secondary: secondaryId, status })
            } else if (!shouldSelect && existingIdx !== -1) {
                selections.splice(existingIdx, 1)
            }
        })

        this.saveSelections(selections)
        this.updateUI()
    }

    clearSelections(): void {
        sessionStorage.removeItem(this.storageKey)
        this.updateUI()
    }

    private getAccordionState(): {
        isToggleAll: boolean
        toggledIDs: Set<string>
    } {
        try {
            const stored = sessionStorage.getItem(this.accordionStorageKey)
            if (stored) {
                const parsed = JSON.parse(stored) as {
                    isToggleAll?: boolean
                    toggledIDs?: string[]
                }
                return {
                    isToggleAll: parsed.isToggleAll ?? false,
                    toggledIDs: new Set<string>(parsed.toggledIDs ?? []),
                }
            }
        } catch (e) {
            console.error('Failed to get accordion state:', e)
        }
        return { isToggleAll: false, toggledIDs: new Set<string>() }
    }

    private accordionURLSignature(search: string): string {
        return accordionURLSearchSignature(search)
    }

    private saveAccordionState(state: {
        isToggleAll: boolean
        toggledIDs: Set<string>
    }): void {
        try {
            sessionStorage.setItem(
                this.accordionStorageKey,
                JSON.stringify({
                    isToggleAll: state.isToggleAll,
                    toggledIDs: Array.from(state.toggledIDs),
                    urlSig: this.accordionURLSignature(window.location.search),
                })
            )
        } catch (e) {
            console.error('Failed to save accordion state:', e)
        }
    }

    private setSubrowExpanded(subrow: HTMLElement, expanded: boolean): void {
        if (expanded) {
            const template = subrow.querySelector<HTMLTemplateElement>(
                ':scope > template[data-role="subrow-template"]'
            )
            if (template) {
                subrow.append(template.content)
                template.remove()
                // HTMX skips inert templates during initial page processing.
                ;(
                    window as unknown as {
                        htmx: { process: (element: Element) => void }
                    }
                ).htmx.process(subrow)
            }
        }
        subrow.toggleAttribute('data-expanded', expanded)
    }

    private handleSubrowAccordionChange(btn: HTMLElement): void {
        const row = btn.closest('nve-grid-row')
        const sub = row?.querySelector<HTMLElement>('.subrow-content')
        if (!sub) return
        const willExpand = !sub.hasAttribute('data-expanded')
        this.setSubrowExpanded(sub, willExpand)
        btn.setAttribute('direction', willExpand ? 'up' : 'down')
        const rowId = btn.dataset.rowId || ''
        const state = this.getAccordionState()
        // We add the row to toggledIDs when it’s the exception case (collapsed while expand-all is on, or expanded while expand-all is off)
        if (state.isToggleAll !== willExpand) {
            state.toggledIDs.add(rowId)
        } else {
            state.toggledIDs.delete(rowId)
        }
        this.syncSubrowHiddenFormInputs(state)
        this.applySubrowExpansionToBrowserURL(state)
        this.saveAccordionState(state)
    }

    /** Updates URL query (toggle_all / expand_subrow) */
    private applySubrowExpansionToBrowserURL(state: {
        isToggleAll: boolean
        toggledIDs: Set<string>
    }): void {
        const loc = new URL(window.location.href)
        const params = new URLSearchParams(loc.search)
        params.delete('toggle_all')
        params.delete('expand_subrow')
        if (state.isToggleAll) {
            params.set('toggle_all', 'true')
        } else {
            const ids = [...state.toggledIDs].filter(Boolean).sort()
            if (ids.length > 0) {
                params.set('expand_subrow', JSON.stringify(ids))
            }
        }
        loc.search = params.toString() ? `?${params.toString()}` : ''
        history.replaceState(null, '', loc.pathname + loc.search + loc.hash)
    }

    /**
     * Keeps hidden expand_subrow inputs in sync so hx-include preserves expansion across
     * filter/sort/pagination requests.
     */
    private syncSubrowHiddenFormInputs(state: {
        isToggleAll: boolean
        toggledIDs: Set<string>
    }): void {
        const container = document.getElementById(
            `table-container-${this.tableId}`
        )
        if (!container) {
            return
        }
        container
            .querySelectorAll('input[name="expand_subrow"].filter-input')
            .forEach((el) => el.remove())
        if (state.isToggleAll) {
            return
        }
        const toggleAllInput = container.querySelector<HTMLInputElement>(
            'input[name="toggle_all"].filter-input'
        )
        const ids = [...state.toggledIDs].filter(Boolean).sort()
        if (ids.length === 0) {
            return
        }
        const inp = document.createElement('input')
        inp.type = 'hidden'
        inp.className = 'filter-input'
        inp.name = 'expand_subrow'
        inp.value = JSON.stringify(ids)
        if (toggleAllInput) {
            toggleAllInput.insertAdjacentElement('afterend', inp)
        } else {
            container.prepend(inp)
        }
    }

    private handleSubrowExpandCollapseAll(toggleAll: HTMLElement): void {
        const state = this.getAccordionState()
        const subrowToggles = this.tableEl.querySelectorAll<HTMLElement>(
            '[data-role="subrow-toggle"]'
        )

        const willExpand = !state.isToggleAll
        toggleAll.setAttribute('direction', willExpand ? 'up' : 'down')
        toggleAll.setAttribute('data-expanded', willExpand ? 'true' : 'false')
        toggleAll.setAttribute(
            'data-tooltip-content',
            willExpand ? 'Collapse rows' : 'Expand rows'
        )

        subrowToggles.forEach((toggle) => {
            toggle.setAttribute('direction', willExpand ? 'up' : 'down')
            const row = toggle.closest('nve-grid-row')
            const sub = row?.querySelector<HTMLElement>('.subrow-content')
            if (sub) {
                this.setSubrowExpanded(sub, willExpand)
            }
        })
        state.toggledIDs.clear()
        state.isToggleAll = willExpand

        const toggleAllInput = this.tableEl.querySelector<HTMLInputElement>(
            'input[name="toggle_all"].filter-input'
        )
        if (toggleAllInput) toggleAllInput.disabled = !willExpand

        this.syncSubrowHiddenFormInputs(state)
        this.applySubrowExpansionToBrowserURL(state)
        this.saveAccordionState(state)
    }

    private restoreAccordionState(): void {
        const params = new URLSearchParams(window.location.search)
        const urlExpandSubrows = parseExpandSubrowFromURLSearch(
            window.location.search
        )

        if (
            urlExpandSubrows.length > 0 &&
            !this.accordionInitialSessionResolved
        ) {
            this.saveAccordionState({
                isToggleAll: false,
                toggledIDs: new Set(urlExpandSubrows),
            })
        } else if (!sessionStorage.getItem(this.accordionStorageKey)) {
            const container = document.getElementById(
                `table-container-${this.tableId}`
            )
            const toggleAllInput = container?.querySelector<HTMLInputElement>(
                'input[name="toggle_all"].filter-input'
            )
            if (toggleAllInput && container) {
                const isToggleAll = !toggleAllInput.disabled
                const ids = isToggleAll
                    ? []
                    : parseExpandSubrowRawValues(
                          Array.from(
                              container.querySelectorAll<HTMLInputElement>(
                                  'input[name="expand_subrow"].filter-input'
                              )
                          ).map((i) => {
                              return i.value
                          })
                      )
                this.saveAccordionState({
                    isToggleAll,
                    toggledIDs: new Set(ids),
                })
            } else {
                const urlToggleAll = params.get('toggle_all')
                if (urlToggleAll?.toLowerCase() === 'true') {
                    this.saveAccordionState({
                        isToggleAll: true,
                        toggledIDs: new Set(),
                    })
                }
            }
        }

        const state = this.getAccordionState()

        // Sync the expand-all header button
        const expandAllBtn = this.tableEl.querySelector<HTMLElement>(
            '[data-role="subrow-expand-collapse-all"]'
        )
        if (expandAllBtn) {
            const allExpanded = state.isToggleAll
            expandAllBtn.setAttribute('direction', allExpanded ? 'up' : 'down')
            expandAllBtn.setAttribute(
                'data-expanded',
                allExpanded ? 'true' : 'false'
            )
            expandAllBtn.setAttribute(
                'data-tooltip-content',
                allExpanded ? 'Collapse rows' : 'Expand rows'
            )
        }

        // Sync the subrow toggles
        const subrowToggles = this.tableEl.querySelectorAll<HTMLElement>(
            '[data-role="subrow-toggle"]'
        )
        subrowToggles.forEach((toggle) => {
            const rowId = toggle.dataset.rowId || ''
            const shouldExpand = state.isToggleAll
                ? !state.toggledIDs.has(rowId) // isToggleAll = true, toggledIDs stores the ids of the rows that are collapsed
                : state.toggledIDs.has(rowId) // isToggleAll = false, toggledIDs stores the ids of the rows that are expanded
            toggle.setAttribute('direction', shouldExpand ? 'up' : 'down')
            const row = toggle.closest('nve-grid-row')
            const sub = row?.querySelector<HTMLElement>('.subrow-content')
            if (sub) {
                this.setSubrowExpanded(sub, shouldExpand)
            }
        })

        const toggleAllInput = this.tableEl.querySelector<HTMLInputElement>(
            'input[name="toggle_all"].filter-input'
        )
        if (toggleAllInput) toggleAllInput.disabled = !state.isToggleAll

        this.syncSubrowHiddenFormInputs(state)
        this.accordionInitialSessionResolved = true
    }

    private handleShiftClick(
        currentCheckbox: HTMLInputElement,
        event: MouseEvent
    ): boolean {
        if (!event.shiftKey || !this.lastClickedCheckbox) {
            this.lastClickedCheckbox = currentCheckbox
            return false
        }

        const checkboxes = Array.from(
            this.tableEl.querySelectorAll<HTMLInputElement>(
                '[data-role="multiselect-checkbox"]'
            )
        )
        const currentIndex = checkboxes.indexOf(currentCheckbox)
        const lastIndex = checkboxes.indexOf(this.lastClickedCheckbox)

        if (currentIndex === -1 || lastIndex === -1) {
            this.lastClickedCheckbox = currentCheckbox
            return false
        }

        const startIndex = Math.min(currentIndex, lastIndex)
        const endIndex = Math.max(currentIndex, lastIndex)
        const selections = this.getSelectedRows()
        const shouldSelect = currentCheckbox.checked

        for (let i = startIndex; i <= endIndex; i++) {
            const cb = checkboxes[i]
            const rowId = cb.dataset.rowId || ''
            const secondaryId = cb.dataset.secondaryId || ''
            const status = cb.dataset.rowStatus || ''
            const existingIdx = selections.findIndex((s) => {
                return s.id === rowId && (s.secondary || '') === secondaryId
            })

            if (shouldSelect && existingIdx === -1) {
                selections.push({ id: rowId, secondary: secondaryId, status })
            } else if (!shouldSelect && existingIdx !== -1) {
                selections.splice(existingIdx, 1)
            }
        }

        this.saveSelections(selections)
        this.updateUI()
        this.lastClickedCheckbox = currentCheckbox
        return true
    }

    private setLastClicked(cb: HTMLInputElement): void {
        this.lastClickedCheckbox = cb
    }

    static exportFiltered(e: Event, basePath: string): void {
        e.preventDefault()
        const params = new URLSearchParams(window.location.search)
        params.set('format', 'csv')

        // Include values from .filter-input elements (e.g., hidden nodeId inputs)
        document
            .querySelectorAll<HTMLInputElement>('.filter-input')
            .forEach((input) => {
                if (input.name && input.value && !params.has(input.name)) {
                    params.set(input.name, input.value)
                }
            })

        const url = `${basePath}?${params.toString()}`
        window.open(url, '_blank')
    }
}
