// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Base Chart class with shared Chart.js functionality
 */

import Chart from 'chart.js/auto'
import type { ChartType, ChartConfiguration } from 'chart.js'
import type { Tooltip as NveTooltipElement } from '@nvidia-elements/core/tooltip'
import '../components/charts/register-date-adapter'

export type CartesianScaleConfig = {
    ticks?: { color?: string }
    border?: { color?: string }
    grid?: { color?: string; tickColor?: string }
    title?: { color?: string }
    time?: { unit?: string }
}

// Shared brand colors for categorical data visualization
const BRAND_COLOR_VARS = [
    '--nve-sys-visualization-categorical-grass',
    '--nve-sys-visualization-categorical-cyan',
    '--nve-sys-visualization-categorical-rose',
    '--nve-sys-visualization-categorical-amber',
    '--nve-sys-visualization-categorical-violet',
    '--nve-sys-visualization-categorical-pear',
    '--nve-sys-visualization-categorical-ultramarine',
    '--nve-sys-visualization-categorical-saffron',
    '--nve-sys-visualization-categorical-iris',
    '--nve-sys-visualization-categorical-coral',
]

const BRAND_COLOR_FALLBACKS = [
    '#22C55E', // grass
    '#14B8A6', // cyan
    '#EC4899', // rose
    '#F59E0B', // amber
    '#8B5CF6', // violet
    '#84CC16', // pear
    '#0078d4', // ultramarine
    '#ffb900', // saffron
    '#8764b8', // iris
    '#ff6f61', // coral
]

// Shared constants
const LEGEND_COLOR_BOX_SIZE = '12px'
const DEFAULT_CHART_HEIGHT = 250
const LEGEND_ROW_HEIGHT = 24

// Shared types
export type TimeUnit = 'hour' | 'day' | 'week' | 'month'

export type BaseChartOptions<TData = unknown> = {
    container: HTMLElement
    title: string
    /** Optional subtitle displayed to the right of the title with muted styling */
    subtitle?: string
    height?: number
    showLegend?: boolean
    /** Static header content rendered at initialization */
    renderHeaderContent?: () => string
    /** Dynamic header content rendered when data updates, receives the fetched data */
    renderHeaderContentFromData?: (data: TData) => string
}

export abstract class BaseChart<
    TType extends ChartType,
    TData,
    TOptions extends BaseChartOptions<TData>,
> {
    protected chart!: Chart<TType>
    protected container: HTMLElement
    protected canvas!: HTMLCanvasElement
    protected chartContainer!: HTMLElement
    protected cardContent!: HTMLElement
    protected options: TOptions

    // Overlay state: only one overlay can be active at a time
    protected overlayState: 'loading' | 'no-data' | 'error' | null = null
    protected overlayElement?: HTMLElement
    private retryCallback?: () => void

    // Header loading spinner (added/removed from DOM during update fetches)
    private headerSpinner?: HTMLElement
    private headerSpinnerSpacer?: HTMLElement
    protected headerSpinnerAnchor!: HTMLElement

    // Shared state for legend
    protected legendContainer?: HTMLElement

    // Container for dynamic header content (from renderHeaderContentFromData)
    protected headerContentContainer?: HTMLElement

    // Subtitle element for dynamic updates
    protected subtitleElement?: HTMLElement

    // Shared state for tooltip
    protected tooltipTrigger?: HTMLElement
    protected tooltipElement?: NveTooltipElement
    protected tooltipContent?: HTMLElement
    protected tooltipVisible = false

    // Shared timezone handling
    protected userTimezone: string

    constructor(options: TOptions) {
        this.options = options
        this.container = options.container
        this.userTimezone =
            localStorage.getItem('user-timezone') ||
            Intl.DateTimeFormat().resolvedOptions().timeZone

        this.initializeCard()
        this.initializeCanvas()
        this.chart = new Chart(this.canvas, this.createChartConfig())

        window.addEventListener('theme-changed', () => this.updateThemeColors())
        window.addEventListener('timezone-changed', (e: Event) => {
            const event = e as CustomEvent<{ timezone: string }>
            this.userTimezone = event.detail.timezone
            this.chart.update()
        })
    }

    protected initializeCard(): void {
        // Clear any existing chart card (e.g. from forward/back navigation re-running module scripts)
        const existing = this.container.querySelector(':scope > nve-card')
        if (existing) existing.remove()

        const card = document.createElement('nve-card')
        const cardHeader = document.createElement('nve-card-header')
        const headerRow = document.createElement('div')
        headerRow.setAttribute('nve-layout', 'row gap:xs align:vertical-center')
        headerRow.style.minHeight = '24px' // so that there's not layout jank when rendering nve-badge within header after data loads

        const title = document.createElement('h2')
        title.setAttribute('nve-text', 'heading medium')
        title.textContent = this.options.title
        headerRow.appendChild(title)

        // Subtitle (displayed to the right of title with muted styling)
        this.subtitleElement = document.createElement('span')
        this.subtitleElement.setAttribute('nve-text', 'body muted')
        this.subtitleElement.textContent = this.options.subtitle ?? ''
        headerRow.appendChild(this.subtitleElement)

        // Static header content (rendered once at init)
        if (this.options.renderHeaderContent) {
            headerRow.insertAdjacentHTML(
                'beforeend',
                this.options.renderHeaderContent()
            )
        }

        // Container for dynamic header content (updated when data loads)
        // Use display:contents so it doesn't add extra height in flex layout
        this.headerContentContainer = document.createElement('div')
        this.headerContentContainer.style.display = 'contents'
        headerRow.appendChild(this.headerContentContainer)

        // Anchor point for the header loading spinner
        this.headerSpinnerAnchor = headerRow

        cardHeader.appendChild(headerRow)
        card.appendChild(cardHeader)

        this.cardContent = document.createElement('nve-card-content')
        card.appendChild(this.cardContent)
        this.container.appendChild(card)
    }

    protected initializeCanvas(): void {
        this.chartContainer = document.createElement('div')
        this.chartContainer.style.position = 'relative'
        const totalHeight = this.options.height ?? DEFAULT_CHART_HEIGHT
        // Subtract legend height from canvas when legend is shown
        const canvasHeight =
            this.options.showLegend !== false
                ? totalHeight - LEGEND_ROW_HEIGHT
                : totalHeight
        // Use min-height to prevent collapse during loading
        this.chartContainer.style.minHeight = `${canvasHeight}px`
        this.chartContainer.style.height = `${canvasHeight}px`

        this.canvas = document.createElement('canvas')
        this.canvas.style.width = '100%'
        this.canvas.style.height = `${canvasHeight}px`

        this.chartContainer.appendChild(this.canvas)
        this.cardContent.appendChild(this.chartContainer)
    }

    // --- Overlay Container ---

    /**
     * Returns the container element for loading/error overlays.
     * Override in subclasses to change where overlays are positioned.
     */
    protected getCardContentContainer(): HTMLElement {
        return this.chartContainer
    }

    // --- Overlay State Management ---
    // Only one overlay (loading, no-data, error) can be active at a time.

    /**
     * Sets the overlay state. Clears any existing overlay before showing a new one.
     * @param state - The overlay to display, or null to clear all overlays.
     * @param options - Additional options for specific states.
     */
    protected setOverlayState(
        state: 'loading' | 'no-data' | 'error' | null,
        options?: {
            errorMessage?: string
            onRetry?: () => void
        }
    ): void {
        // Remove existing overlay
        this.overlayElement?.remove()
        this.overlayElement = undefined

        this.overlayState = state

        if (!state) {
            this.canvas.style.visibility = 'visible'
            this.setLegendVisible(true)
            return
        }

        // All overlays hide the canvas and legend
        this.canvas.style.visibility = 'hidden'
        this.setLegendVisible(false)

        const overlay = document.createElement('div')
        Object.assign(overlay.style, {
            position: 'absolute',
            inset: '0',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            backgroundColor: 'var(--nve-sys-background-color)',
            zIndex: '10',
        })

        if (state === 'loading') {
            overlay.setAttribute(
                'nve-layout',
                'row gap:xs align:center align:vertical-center'
            )
            overlay.style.transition = 'opacity 100ms ease-out'

            const progressRing = document.createElement('nve-progress-ring')
            progressRing.setAttribute('size', 'sm')
            overlay.appendChild(progressRing)

            const label = document.createElement('span')
            label.setAttribute('nve-text', 'label sm muted')
            label.textContent = 'Loading...'
            overlay.appendChild(label)
        } else if (state === 'no-data' || state === 'error') {
            const alertContainer = document.createElement('div')
            alertContainer.setAttribute(
                'nve-layout',
                'column gap:sm align:center'
            )
            alertContainer.style.maxWidth = '300px'

            const alert = document.createElement('nve-alert')
            if (state === 'no-data') {
                alert.setAttribute('status', 'info')
                alert.textContent = 'No data available'
            } else {
                alert.setAttribute('status', 'danger')
                alert.textContent =
                    options?.errorMessage ?? 'Failed to load data'
            }
            alertContainer.appendChild(alert)

            if (options?.onRetry) {
                this.retryCallback = options.onRetry
                const retryButton = document.createElement('nve-button')
                retryButton.setAttribute('container', 'flat')
                retryButton.innerHTML =
                    '<nve-icon name="refresh"></nve-icon> Retry'
                retryButton.addEventListener('click', () => {
                    this.setOverlayState('loading')
                    this.retryCallback?.()
                })
                alertContainer.appendChild(retryButton)
            }

            overlay.appendChild(alertContainer)
        }

        this.overlayElement = overlay
        this.getCardContentContainer().appendChild(overlay)
    }

    /** Show/hide the legend container */
    private setLegendVisible(visible: boolean): void {
        if (this.legendContainer) {
            this.legendContainer.style.visibility = visible
                ? 'visible'
                : 'hidden'
        }
    }

    /** Convenience: show error overlay with message and optional retry. */
    public showError(message: string, onRetry?: () => void): void {
        this.setOverlayState('error', {
            errorMessage: message,
            onRetry,
        })
    }

    // --- Header Content ---

    /**
     * Updates the header content with current data.
     * Called automatically after updateData() if renderHeaderContentFromData is provided.
     */
    protected updateHeaderContent(data: TData): void {
        if (
            !this.options.renderHeaderContentFromData ||
            !this.headerContentContainer
        )
            return
        this.headerContentContainer.innerHTML =
            this.options.renderHeaderContentFromData(data)
    }

    // --- Legend ---

    protected createLegendContainer(): HTMLElement {
        const container = document.createElement('div')
        container.className = 'chart-legend'
        container.setAttribute('nve-layout', 'row gap:sm wrap')
        container.setAttribute('role', 'list')
        container.setAttribute('aria-label', 'Chart legend')

        Object.assign(container.style, {
            paddingTop: 'var(--nve-ref-space-xxs)',
            paddingLeft: '50px',
            display: 'flex',
            flexWrap: 'wrap',
            gap: 'var(--nve-ref-space-sm)',
            userSelect: 'none',
            // Reserve space for legend row to prevent layout shift during loading
            minHeight: `${LEGEND_ROW_HEIGHT}px`,
        })

        return container
    }

    /** Creates a color swatch element for legend items with consistent styling */
    protected createLegendColorSwatch(color: string): HTMLElement {
        const swatch = document.createElement('div')
        Object.assign(swatch.style, {
            width: LEGEND_COLOR_BOX_SIZE,
            height: LEGEND_COLOR_BOX_SIZE,
            borderRadius: '2px',
            flexShrink: '0',
            marginTop: '2px',
            backgroundColor: color,
        })
        return swatch
    }

    /** Creates default legend text content with consistent styling */
    protected createLegendTextContent(label: string): HTMLElement {
        const span = document.createElement('span')
        span.setAttribute('nve-text', 'body sm medium')
        span.textContent = label
        return span
    }

    protected createSeriesItemHTML(color: string, labelHTML: string): string {
        // Used for tooltip content - includes color swatch and label inline
        return `
            <div nve-layout="row gap:xxs">
                <div style="width: ${LEGEND_COLOR_BOX_SIZE}; height: ${LEGEND_COLOR_BOX_SIZE}; border-radius: 2px; background-color: ${color}; flex-shrink: 0; margin-top: 2px;"></div>
                <span nve-text="body sm medium">${labelHTML}</span>
            </div>`
    }

    // --- Tooltip ---

    protected initializeTooltip(): void {
        const tooltipId = `chart-tooltip-${Math.random().toString(36).substr(2, 9)}`

        this.container.style.position = 'relative'

        this.tooltipTrigger = document.createElement('button')
        this.tooltipTrigger.id = `${tooltipId}-trigger`
        this.tooltipTrigger.setAttribute('popovertarget', tooltipId)
        Object.assign(this.tooltipTrigger.style, {
            position: 'absolute',
            width: '1px',
            height: '1px',
            padding: '0',
            border: '0',
            opacity: '0',
            pointerEvents: 'none',
        })
        this.container.appendChild(this.tooltipTrigger)

        this.tooltipElement = document.createElement(
            'nve-tooltip'
        ) as NveTooltipElement
        this.tooltipElement.id = tooltipId
        this.tooltipElement.setAttribute('position', 'right')
        this.tooltipElement.setAttribute('alignment', 'start')
        this.tooltipElement.popover = 'manual'
        this.tooltipElement.style.pointerEvents = 'none'
        this.tooltipElement.anchor = this.tooltipTrigger

        this.tooltipContent = document.createElement('div')
        this.tooltipElement.appendChild(this.tooltipContent)
        this.container.appendChild(this.tooltipElement)

        this.canvas.addEventListener(
            'mousemove',
            this.handleTooltipMove.bind(this)
        )
        this.canvas.addEventListener(
            'mouseleave',
            this.handleTooltipLeave.bind(this)
        )

        this.tooltipElement.addEventListener('toggle', (e: Event) => {
            const toggleEvent = e as ToggleEvent
            if (toggleEvent.newState === 'closed' && this.tooltipVisible) {
                requestAnimationFrame(() => {
                    if (!this.tooltipElement?.matches(':popover-open')) {
                        this.tooltipElement?.showPopover()
                    }
                })
            }
        })
    }

    protected handleTooltipMove(e: MouseEvent): void {
        const points = this.chart.getElementsAtEventForMode(
            e,
            'index',
            { intersect: false },
            false
        )

        if (points.length > 0 && this.tooltipTrigger && this.tooltipContent) {
            const dataIndex = points[0].index

            const containerRect = this.container.getBoundingClientRect()
            const relativeX = e.clientX - containerRect.left + 12
            const relativeY = e.clientY - containerRect.top
            this.tooltipTrigger.style.left = `${relativeX}px`
            this.tooltipTrigger.style.top = `${relativeY}px`

            this.updateTooltipContent(dataIndex)

            if (!this.tooltipVisible) {
                this.tooltipVisible = true
                if (!this.tooltipElement?.matches(':popover-open')) {
                    this.tooltipElement?.showPopover()
                }
            }
        } else {
            this.hideTooltip()
        }
    }

    protected handleTooltipLeave(): void {
        this.hideTooltip()
    }

    protected hideTooltip(): void {
        this.tooltipVisible = false
        if (this.tooltipElement?.matches(':popover-open')) {
            this.tooltipElement.hidePopover()
        }
        this.chart.setActiveElements([])
        this.chart.update('none')
    }

    protected updateTooltipContent(_dataIndex: number): void {
        // Override in subclasses to customize tooltip content
    }

    // --- Abstract methods ---

    protected abstract createChartConfig(): ChartConfiguration<TType>

    protected abstract updateThemeColors(): void

    /**
     * Fetches data and updates the chart. Handles errors by showing an error alert with retry button.
     * Stores the fetcher so that no-data and error overlays can offer a Retry button.
     * @param fetcher - Async function that returns the chart data
     * @returns The fetched data, or null if an error occurred
     */
    public async update(fetcher: () => Promise<TData>): Promise<TData | null> {
        // Store retry so subclass updateData can pass it to setOverlayState('no-data')
        this.lastUpdateRetry = () => this.update(fetcher)
        this.setHeaderLoading(true)
        try {
            const data = await fetcher()
            this.updateData(data)
            this.updateHeaderContent(data)
            return data
        } catch (error) {
            const message =
                error instanceof Error ? error.message : String(error)
            this.showError(message, () => this.update(fetcher))
            throw error // Re-throw for global error logging
        } finally {
            this.setHeaderLoading(false)
        }
    }

    /** Stored retry callback from the most recent update() call */
    protected lastUpdateRetry?: () => void

    /** Show or hide the header loading spinner. Skipped when the full loading overlay is active. */
    protected setHeaderLoading(loading: boolean): void {
        if (loading && this.overlayState !== 'loading') {
            if (!this.headerSpinner) {
                this.headerSpinnerSpacer = document.createElement('div')
                this.headerSpinnerSpacer.style.flex = '1'
                this.headerSpinnerAnchor.appendChild(this.headerSpinnerSpacer)

                this.headerSpinner = document.createElement('nve-progress-ring')
                this.headerSpinner.setAttribute('size', 'xs')
                this.headerSpinner.style.flexShrink = '0'
                this.headerSpinnerAnchor.appendChild(this.headerSpinner)
            }
        } else if (this.headerSpinner) {
            this.headerSpinner.remove()
            this.headerSpinner = undefined
            this.headerSpinnerSpacer!.remove()
            this.headerSpinnerSpacer = undefined
        }
    }

    public abstract updateData(data: TData): void

    /** Updates the subtitle text displayed next to the chart title. */
    public setSubtitle(text: string): void {
        if (this.subtitleElement) {
            this.subtitleElement.textContent = text
        }
    }

    // --- Color and style helpers ---

    protected escapeHtml(s: string): string {
        const el = document.createElement('span')
        el.textContent = s
        return el.innerHTML
    }

    protected getTextColor(): string {
        return getComputedStyle(document.documentElement)
            .getPropertyValue('--nve-sys-text-color')
            .trim()
    }

    protected getBorderColor(): string {
        return getComputedStyle(document.documentElement)
            .getPropertyValue('--nve-ref-border-color-muted')
            .trim()
    }

    protected getFontFamily(): string {
        return (
            getComputedStyle(document.documentElement)
                .getPropertyValue('--nve-ref-font-family-nvidia-sans')
                .trim() || 'NVIDIA Sans, system-ui, sans-serif'
        )
    }

    protected getBrandColors(): string[] {
        const style = getComputedStyle(document.documentElement)
        return BRAND_COLOR_VARS.map(
            (varName, index) =>
                style.getPropertyValue(varName).trim() ||
                BRAND_COLOR_FALLBACKS[index]
        )
    }

    protected createFontConfig(): { family: string } {
        return { family: this.getFontFamily() }
    }

    protected createTicksConfig(
        additionalConfig?: Record<string, unknown>
    ): Record<string, unknown> {
        return {
            color: this.getTextColor(),
            font: this.createFontConfig(),
            ...additionalConfig,
        }
    }

    protected createBorderConfig(): { color: string } {
        return { color: this.getBorderColor() }
    }

    protected getPointValue(point: unknown): number | undefined {
        if (point != null && typeof point === 'object' && 'y' in point) {
            const val = point.y
            return typeof val === 'number' ? val : undefined
        }
        return undefined
    }

    protected getScales():
        { x?: CartesianScaleConfig; y?: CartesianScaleConfig } | undefined {
        return this.chart.options?.scales as
            { x?: CartesianScaleConfig; y?: CartesianScaleConfig } | undefined
    }

    protected updateScaleColors(): void {
        const textColor = this.getTextColor()
        const borderColor = this.getBorderColor()
        const scales = this.getScales()

        if (scales?.x?.ticks) {
            scales.x.ticks.color = textColor
        }
        if (scales?.x?.border) {
            scales.x.border.color = borderColor
        }
        if (scales?.y?.ticks) {
            scales.y.ticks.color = textColor
        }
        if (scales?.y?.title) {
            scales.y.title.color = textColor
        }
        if (scales?.y?.border) {
            scales.y.border.color = borderColor
        }
    }

    public destroy(): void {
        this.tooltipTrigger?.remove()
        this.tooltipElement?.remove()
        this.chart.destroy()
    }
}
