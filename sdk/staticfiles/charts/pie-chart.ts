// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Reusable Pie Chart component using Chart.js
 */

import type { Tooltip as NveTooltipElement } from '@nvidia-elements/core/tooltip'
import type Chart from 'chart.js/auto'
import type { ChartConfiguration } from 'chart.js'
import { BaseChart, type BaseChartOptions } from './base-chart'

type ArcElement = {
    outerRadius: number
    x: number
    y: number
    startAngle: number
    endAngle: number
}

// Pie chart styling constants
const PIE_HOVER_OFFSET = 12
const PIE_BORDER_WIDTH = 1
/** Padding must be >= hoverOffset + borderWidth to prevent slice clipping on hover */
const PIE_LAYOUT_PADDING = 14

// Validate styling constants at module load time
if (PIE_LAYOUT_PADDING < PIE_HOVER_OFFSET + PIE_BORDER_WIDTH) {
    console.error(
        `PieChart: PIE_LAYOUT_PADDING (${PIE_LAYOUT_PADDING}) must be >= PIE_HOVER_OFFSET + PIE_BORDER_WIDTH (${PIE_HOVER_OFFSET + PIE_BORDER_WIDTH}) to prevent clipping`
    )
}

// Pie-specific color palette using NVE color tokens with shade variations
const PIE_COLOR_BASES = [
    'blue-cobalt',
    'teal-cyan',
    'green-grass',
    'yellow-amber',
    'orange-pumpkin',
    'red-cardinal',
    'pink-rose',
    'purple-lavender',
    'purple-violet',
    'blue-sky',
    'teal-seafoam',
    'green-jade',
    'lime-pear',
    'yellow-nova',
    'red-tomato',
    'pink-magenta',
    'purple-plum',
    'blue-indigo',
    'green-mint',
    'gray-slate',
]

const PIE_COLOR_SHADES = [900, 800, 1000, 1100]

export type PieChartDataItem<T = unknown> = {
    label: string
    value: number
    metadata?: T
}

export type PieChartOptions<T = unknown> = BaseChartOptions<
    PieChartDataItem<T>[]
> & {
    data: PieChartDataItem<T>[] | null
    onClick?: (item: PieChartDataItem<T>, index: number) => void
    renderTooltip?: (
        item: PieChartDataItem<T>,
        index: number,
        total: number
    ) => string
    /** Custom content renderer for legend items. Color swatch is handled by the chart. */
    renderLegendItemContent?: (
        item: PieChartDataItem<T>,
        index: number,
        total: number
    ) => HTMLElement
    legendWidth?: number
    infoTooltipContent?: string
    /** When true, use the shared brand/categorical color palette instead of the pie-specific palette. Useful for matching colors with bar/line charts on the same page. */
    useBrandColors?: boolean
}

export class PieChart<T = unknown> extends BaseChart<
    'pie',
    PieChartDataItem<T>[],
    PieChartOptions<T>
> {
    private colors: string[] = []
    private currentHoveredIndex: number | null = null

    /** Returns the sum of all data values */
    private getTotal(): number {
        return this.options.data!.reduce((sum, item) => sum + item.value, 0)
    }

    constructor(options: PieChartOptions<T>) {
        const hasData = (options.data?.length ?? 0) > 0
        if (!options.data) options.data = []
        super(options)

        this.colors = this.getPieColors()
        if (!hasData) this.setOverlayState('loading')

        if (options.renderTooltip) {
            this.initializePieTooltip()
        }

        this.initializeCanvasEvents()

        if (options.showLegend !== false) {
            this.initializePieLegend()
            this.renderLegend()
            window.addEventListener('theme-changed', () => this.renderLegend())
        }

        if (options.infoTooltipContent) {
            this.initializeInfoTooltip()
        }
    }

    /** Override to center loading/error overlays within the full card content area */
    protected override getCardContentContainer(): HTMLElement {
        return this.cardContent
    }

    protected override initializeCanvas(): void {
        const height = this.options.height || 250

        // Enable absolute positioning for overlays within cardContent
        this.cardContent.style.position = 'relative'

        // Create row layout for chart + legend
        const rowContainer = document.createElement('div')
        rowContainer.setAttribute('nve-layout', 'row gap:md')
        rowContainer.style.height = `${height}px`
        rowContainer.style.minHeight = `${height}px`

        // Chart container with fixed size
        this.chartContainer = document.createElement('div')
        this.chartContainer.style.position = 'relative'
        this.chartContainer.style.width = `${height}px`
        this.chartContainer.style.height = `${height}px`
        this.chartContainer.style.minHeight = `${height}px`
        this.chartContainer.style.flexShrink = '0'

        this.canvas = document.createElement('canvas')
        this.canvas.style.width = '100%'
        this.canvas.style.height = `${height}px`

        this.chartContainer.appendChild(this.canvas)
        rowContainer.appendChild(this.chartContainer)

        this.cardContent.appendChild(rowContainer)
    }

    private initializeInfoTooltip(): void {
        const infoId = `pie-info-${Math.random().toString(36).slice(2)}`

        const infoButton = document.createElement('nve-icon-button')
        infoButton.setAttribute('popovertarget', infoId)
        infoButton.setAttribute('icon-name', 'information-circle-stroke')
        infoButton.setAttribute('label', 'Chart info')
        infoButton.setAttribute('container', 'flat')
        infoButton.setAttribute('size', 'sm')
        Object.assign(infoButton.style, {
            position: 'absolute',
            bottom: '0',
            right: '0',
        })

        const infoTooltip = document.createElement('nve-tooltip')
        infoTooltip.id = infoId
        infoTooltip.setAttribute('position', 'top')

        const contentDiv = document.createElement('div')
        contentDiv.style.maxWidth = '280px'
        contentDiv.innerHTML = this.options.infoTooltipContent!
        infoTooltip.appendChild(contentDiv)

        this.chartContainer.appendChild(infoButton)
        this.chartContainer.appendChild(infoTooltip)
    }

    private initializePieLegend(): void {
        const legendWidth = this.options.legendWidth || 350

        this.legendContainer = document.createElement('div')
        Object.assign(this.legendContainer.style, {
            flex: '1',
            width: `${legendWidth}px`,
            height: '100%',
            minHeight: '0',
            overflowX: 'hidden',
            overflowY: 'auto',
            scrollbarColor:
                'var(--nve-sys-scrollbar-thumb-color) var(--nve-sys-scrollbar-track-color)',
            scrollbarWidth: 'var(--nve-sys-scrollbar-width)',
        })

        this.chartContainer.parentElement?.appendChild(this.legendContainer)

        this.legendContainer.onmouseover = (e) => {
            const li = (e.target as HTMLElement).closest<HTMLElement>(
                '[data-legend-index]'
            )
            if (li) {
                const dataIndex = parseInt(li.dataset.legendIndex!, 10)
                if (dataIndex === this.currentHoveredIndex) return
                this.currentHoveredIndex = dataIndex
                const item = this.options.data![dataIndex]
                this.showTooltipForElement(item, dataIndex, li)
                this.highlightSlice(dataIndex)
            }
        }

        this.legendContainer.onmouseleave = () => {
            this.currentHoveredIndex = null
            this.hidePieTooltip()
            this.clearHighlight()
        }

        this.legendContainer.onclick = (e) => {
            const li = (e.target as HTMLElement).closest<HTMLElement>(
                '[data-legend-index]'
            )
            if (li && this.options.onClick) {
                this.hidePieTooltip()
                const dataIndex = parseInt(li.dataset.legendIndex!, 10)
                this.options.onClick(this.options.data![dataIndex], dataIndex)
            }
        }
    }

    private renderLegend(): void {
        if (!this.legendContainer) return

        this.legendContainer.innerHTML = ''

        const ul = document.createElement('ul')
        ul.style.listStyle = 'none'
        ul.style.margin = '0'
        ul.style.padding = '0'
        ul.style.minWidth = '0'
        ul.style.width = '100%'
        ul.setAttribute('nve-layout', 'column gap:xs')
        ul.setAttribute('role', 'list')
        ul.setAttribute('aria-label', 'Chart legend')

        this.options.data!.forEach((item, index) => {
            const color = this.getColorForIndex(index)
            const li = document.createElement('li')
            li.dataset.legendIndex = String(index)
            // Match line/bar legend gap, align to top so swatch aligns with first text line
            li.setAttribute('nve-layout', 'row gap:xxs')
            li.setAttribute('aria-label', item.label || 'Unknown')
            Object.assign(li.style, {
                cursor: 'pointer',
                width: '100%',
                minWidth: '0',
            })

            // Color swatch - use shared method from base chart
            const colorBox = this.createLegendColorSwatch(color)
            li.appendChild(colorBox)

            // Content: use custom renderer or default text with truncation
            if (this.options.renderLegendItemContent) {
                const content = this.options.renderLegendItemContent(
                    item,
                    index,
                    this.getTotal()
                )
                li.appendChild(content)
            } else {
                const textSpan = this.createLegendTextContent(
                    item.label || 'Unknown'
                )
                // Add truncate styles for pie chart (can have long labels)
                Object.assign(textSpan.style, {
                    flex: '1',
                    minWidth: '0',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                })
                li.appendChild(textSpan)
            }

            ul.appendChild(li)
        })

        this.legendContainer.appendChild(ul)
    }

    private initializePieTooltip(): void {
        const tooltipId = `pie-tooltip-${Math.random().toString(36).slice(2)}`

        this.tooltipTrigger = document.createElement('button')
        this.tooltipTrigger.id = `${tooltipId}-trigger`
        this.tooltipTrigger.setAttribute('popovertarget', tooltipId)
        Object.assign(this.tooltipTrigger.style, {
            position: 'fixed',
            width: '1px',
            height: '1px',
            padding: '0',
            border: '0',
            background: 'transparent',
            pointerEvents: 'none',
        })
        this.chartContainer.appendChild(this.tooltipTrigger)

        this.tooltipElement = document.createElement(
            'nve-tooltip'
        ) as NveTooltipElement
        this.tooltipElement.id = tooltipId
        this.tooltipElement.setAttribute('position', 'right')
        this.tooltipElement.popover = 'manual'
        this.tooltipElement.style.pointerEvents = 'none'
        this.tooltipElement.anchor = this.tooltipTrigger

        this.tooltipContent = document.createElement('div')
        this.tooltipElement.appendChild(this.tooltipContent)
        this.chartContainer.appendChild(this.tooltipElement)
    }

    private initializeCanvasEvents(): void {
        this.canvas.style.cursor = 'default'

        this.canvas.addEventListener('mousemove', (event) => {
            const points = this.chart.getElementsAtEventForMode(
                event,
                'nearest',
                { intersect: true },
                false
            )
            if (points.length > 0) {
                this.canvas.style.cursor = 'pointer'
            } else {
                this.canvas.style.cursor = 'default'
                this.hidePieTooltip()
            }
        })

        this.canvas.addEventListener('mouseleave', () => {
            this.hidePieTooltip()
        })
    }

    protected override createChartConfig(): ChartConfiguration<'pie'> {
        this.colors = this.getPieColors()

        const labels = this.options.data!.map((d) => d.label)
        const values = this.options.data!.map((d) => d.value)
        const backgroundColors = this.options.data!.map(
            (_, i) => this.colors[i % this.colors.length]
        )

        return {
            type: 'pie',
            data: {
                labels,
                datasets: [
                    {
                        data: values,
                        backgroundColor: backgroundColors,
                        hoverBackgroundColor: backgroundColors,
                        borderColor: 'oklch(0% 0 0)',
                        borderWidth: PIE_BORDER_WIDTH,
                        hoverOffset: PIE_HOVER_OFFSET,
                    },
                ],
            },
            options: {
                responsive: true,
                maintainAspectRatio: false,
                animation: { duration: 0 }, // Disable initial animation, keep hover effects
                layout: { padding: PIE_LAYOUT_PADDING },
                interaction: {
                    mode: 'nearest',
                    intersect: true,
                },
                onClick: (_event, elements) => {
                    if (elements.length > 0 && this.options.onClick) {
                        this.hidePieTooltip()
                        const index = elements[0].index
                        this.options.onClick(this.options.data![index], index)
                    }
                },
                plugins: {
                    legend: { display: false },
                    tooltip: {
                        enabled: false,
                        position: 'nearest',
                        external: (context) => {
                            const { chart, tooltip } = context
                            this.handleExternalTooltip({
                                chart: chart as Chart<'pie'>,
                                tooltip: {
                                    opacity: tooltip.opacity,
                                    dataPoints: tooltip.dataPoints,
                                },
                            })
                        },
                    },
                },
            },
        }
    }

    private handleExternalTooltip(context: {
        chart: Chart<'pie'>
        tooltip: { opacity: number; dataPoints?: { dataIndex: number }[] }
    }): void {
        const { tooltip } = context

        if (tooltip.opacity === 0) {
            this.hidePieTooltip()
            return
        }

        const dataIndex = tooltip.dataPoints?.[0]?.dataIndex
        if (dataIndex === undefined) {
            this.hidePieTooltip()
            return
        }

        if (
            !this.tooltipTrigger ||
            !this.tooltipContent ||
            !this.options.renderTooltip
        ) {
            return
        }

        const item = this.options.data![dataIndex]
        this.tooltipContent.innerHTML = this.options.renderTooltip(
            item,
            dataIndex,
            this.getTotal()
        )

        const position = this.getSliceTooltipPosition(dataIndex)
        this.tooltipTrigger.style.left = `${position.x}px`
        this.tooltipTrigger.style.top = `${position.y}px`

        this.showPieTooltip()
    }

    private getSliceTooltipPosition(dataIndex: number): {
        x: number
        y: number
    } {
        const meta = this.chart.getDatasetMeta(0)
        const arc = meta.data[dataIndex] as unknown as ArcElement

        const outerRadius = arc.outerRadius
        const centerX = arc.x
        const centerY = arc.y
        const startAngle = arc.startAngle
        const endAngle = arc.endAngle

        const rightEdgeX = centerX + outerRadius
        const midAngle = (startAngle + endAngle) / 2
        const sliceMidY = centerY + Math.sin(midAngle) * outerRadius

        const canvasRect = this.canvas.getBoundingClientRect()
        return {
            x: canvasRect.left + rightEdgeX + 12,
            y: canvasRect.top + sliceMidY,
        }
    }

    private showPieTooltip(): void {
        if (this.tooltipVisible || !this.tooltipElement) return
        this.tooltipVisible = true
        if (!this.tooltipElement.matches(':popover-open')) {
            this.tooltipElement.showPopover()
        }
    }

    private hidePieTooltip(): void {
        if (!this.tooltipElement || !this.tooltipVisible) return
        this.tooltipVisible = false
        if (this.tooltipElement.matches(':popover-open')) {
            this.tooltipElement.hidePopover()
        }
    }

    public showTooltipForElement(
        item: PieChartDataItem<T>,
        index: number,
        element: HTMLElement
    ): void {
        if (
            !this.tooltipTrigger ||
            !this.tooltipContent ||
            !this.options.renderTooltip
        ) {
            return
        }

        this.tooltipContent.innerHTML = this.options.renderTooltip(
            item,
            index,
            this.getTotal()
        )
        // Position tooltip to the right of the content element (second child), not the full li
        const contentElement = element.children[1] as HTMLElement | undefined
        const targetElement = contentElement || element
        const rect = targetElement.getBoundingClientRect()
        this.tooltipTrigger.style.left = `${rect.right + 8}px`
        this.tooltipTrigger.style.top = `${rect.top + rect.height / 2}px`
        this.showPieTooltip()
    }

    protected updateThemeColors(): void {
        this.colors = this.getPieColors()
        const newColors = this.options.data!.map(
            (_, i) => this.colors[i % this.colors.length]
        )
        this.chart.data.datasets[0].backgroundColor = newColors
        this.chart.data.datasets[0].hoverBackgroundColor = newColors
        this.chart.update('none')
    }

    public override updateData(data: PieChartDataItem<T>[]): void {
        if (data.length === 0) {
            this.setOverlayState('no-data', {
                onRetry: this.lastUpdateRetry,
            })
            return
        }
        this.setOverlayState(null)

        this.options.data = data

        const labels = data.map((d) => d.label)
        const values = data.map((d) => d.value)
        const backgroundColors = data.map(
            (_, i) => this.colors[i % this.colors.length]
        )

        this.chart.data.labels = labels
        this.chart.data.datasets[0].data = values
        this.chart.data.datasets[0].backgroundColor = backgroundColors
        this.chart.data.datasets[0].hoverBackgroundColor = backgroundColors
        this.chart.update()

        // Re-render legend with new data
        this.renderLegend()
    }

    public getColorForIndex(index: number): string {
        return this.colors[index % this.colors.length]
    }

    public getColors(): string[] {
        return [...this.colors]
    }

    public highlightSlice(index: number): void {
        this.chart.setActiveElements([{ datasetIndex: 0, index }])
        this.chart.render()
    }

    public clearHighlight(): void {
        this.chart.setActiveElements([])
        this.chart.render()
    }

    public getCanvas(): HTMLCanvasElement {
        return this.canvas
    }

    public getChartInstance(): Chart<'pie'> {
        return this.chart
    }

    private getPieColors(): string[] {
        if (this.options.useBrandColors) {
            return this.getBrandColors()
        }
        const style = getComputedStyle(document.documentElement)
        const result: string[] = []
        for (const shade of PIE_COLOR_SHADES) {
            for (const base of PIE_COLOR_BASES) {
                const color = style
                    .getPropertyValue(`--nve-ref-color-${base}-${shade}`)
                    .trim()
                if (color) {
                    result.push(color)
                }
            }
        }
        return result
    }
}
