// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectLineChart, expectPageHeader } from '@/utils/assertions'
import { mockGaugePayload } from '@/utils/gauge-helpers'
import type { Page } from '@playwright/test'

const OPERATOR_DASHBOARD_URL = '/dashboards/operator'
const DASHBOARD_ROUTE = '**/dashboards/operator'
const OPERATOR_DASHBOARD_TENANT_ID_KEY = 'OPERATOR_DASHBOARD_TENANT_ID'
const OPERATOR_DASHBOARD_TENANT_UUID_KEY = 'OPERATOR_DASHBOARD_TENANT_UUID'

type NodeCountMetric = {
    title: string
    ariaLabel: string
}

const nodeCountMetrics: NodeCountMetric[] = [
    { title: 'Known Nodes', ariaLabel: 'About Known Nodes' },
    { title: 'Nodes in Breakfix', ariaLabel: 'About Nodes in Breakfix' },
    { title: 'Nodes with Provider', ariaLabel: 'About Nodes with Provider' },
    { title: 'Nodes with Operator', ariaLabel: 'About Nodes with Operator' },
]

test('renders operator dashboard metric cards and tooltip content', async ({
    page,
}) => {
    await page.goto(OPERATOR_DASHBOARD_URL)
    await expectPageHeader(page)
    await expect
        .soft(page.getByTestId('page-title-row').getByText(/^Last updated:/))
        .toBeVisible()
    await expect
        .soft(
            page
                .getByTestId('page-description-row')
                .getByText(
                    'Cluster health, node routing, and workflow performance',
                    { exact: true }
                )
        )
        .toBeVisible()

    for (const metric of nodeCountMetrics) {
        await expect(
            page.getByText(metric.title, { exact: true })
        ).toBeVisible()
        await expect(
            page.getByLabel(metric.ariaLabel, { exact: true })
        ).toBeVisible()
    }

    for (const metric of nodeCountMetrics) {
        const infoIcon = page.getByLabel(metric.ariaLabel, { exact: true })
        await infoIcon.hover()
        const tooltipId = await infoIcon.getAttribute('interestfor')
        expect(tooltipId).toBeTruthy()
        const tooltip = page.locator(`nve-tooltip#${tooltipId}`)
        await expect(tooltip).toHaveCount(1)
        await expect(tooltip).not.toHaveCSS('opacity', '0')
    }
})

test('range selection preserves the selected tenant', async ({
    page,
    testData,
}) => {
    for (const tenantKey of [
        OPERATOR_DASHBOARD_TENANT_ID_KEY,
        OPERATOR_DASHBOARD_TENANT_UUID_KEY,
    ]) {
        const tenantIdentifier = testData[tenantKey] ?? ''
        expect(tenantIdentifier, `${tenantKey} must be seeded`).toBeTruthy()

        await page.goto(
            `${OPERATOR_DASHBOARD_URL}?tenant=${encodeURIComponent(tenantIdentifier)}`
        )

        await page.getByText('3d', { exact: true }).click()
        await expect(page).toHaveURL((url) => {
            return (
                url.pathname === OPERATOR_DASHBOARD_URL &&
                url.searchParams.get('range') === '3d' &&
                url.searchParams.get('tenant') === tenantIdentifier
            )
        })
    }
})

// Each gauge on the operator dashboard exercises the same three render
// branches (data / decimal rounding / no-data). The cases drive the inline
// JSON payload via `mockGaugePayload`; the shape varies per gauge but the
// assertion shape doesn't.
type GaugeCase = {
    title: string
    scriptId: string
    dataPayload: Record<string, number>
    expectedPercent: string
    decimalPayload: Record<string, number>
    expectedDecimalPercent: string
    noDataPayload: Record<string, number>
    noDataMessage: string
}

const gaugeCases: GaugeCase[] = [
    {
        title: 'Nodes Routed',
        scriptId: 'nodes-routed-gauge-data',
        dataPayload: {
            routed_count: 87,
            error_count: 8,
            no_decision_count: 5,
        },
        expectedPercent: '87.0%',
        decimalPayload: {
            routed_count: 2,
            error_count: 1,
            no_decision_count: 0,
        },
        expectedDecimalPercent: '66.7%',
        noDataPayload: {
            routed_count: 0,
            error_count: 0,
            no_decision_count: 0,
        },
        noDataMessage: 'No routing decisions in the current window.',
    },
    {
        title: 'Cluster Health Index',
        scriptId: 'dashboard-metrics-data',
        dataPayload: {
            operational_count: 100,
            healthy_count: 96,
            automation_count: 0,
        },
        expectedPercent: '96.0%',
        decimalPayload: {
            operational_count: 3,
            healthy_count: 2,
            automation_count: 0,
        },
        expectedDecimalPercent: '66.7%',
        noDataPayload: {
            operational_count: 0,
            healthy_count: 0,
            automation_count: 0,
        },
        noDataMessage:
            'No hosts available to compute the cluster health index.',
    },
    {
        title: 'Nodes In Automation',
        scriptId: 'dashboard-metrics-data',
        dataPayload: {
            operational_count: 100,
            healthy_count: 0,
            automation_count: 15,
        },
        expectedPercent: '15.0%',
        decimalPayload: {
            operational_count: 3,
            healthy_count: 0,
            automation_count: 1,
        },
        expectedDecimalPercent: '33.3%',
        noDataPayload: {
            operational_count: 0,
            healthy_count: 0,
            automation_count: 0,
        },
        noDataMessage: 'No hosts available to compute nodes in automation.',
    },
]

for (const gauge of gaugeCases) {
    test(`${gauge.title}: renders the percentage when data is present`, async ({
        page,
    }) => {
        await mockGaugePayload(page, gauge.scriptId, gauge.dataPayload)
        await page.goto(OPERATOR_DASHBOARD_URL)

        await expect
            .soft(page.getByText(gauge.title, { exact: true }))
            .toBeVisible()
        await expect
            .soft(page.getByText(gauge.expectedPercent, { exact: true }))
            .toBeVisible()
    })

    test(`${gauge.title}: renders percentages with one decimal place`, async ({
        page,
    }) => {
        await mockGaugePayload(page, gauge.scriptId, gauge.decimalPayload)
        await page.goto(OPERATOR_DASHBOARD_URL)

        await expect(
            page.getByText(gauge.expectedDecimalPercent, { exact: true })
        ).toBeVisible()
    })

    test(`${gauge.title}: shows the no-data alert when nothing to report`, async ({
        page,
    }) => {
        await mockGaugePayload(page, gauge.scriptId, gauge.noDataPayload)
        await page.goto(OPERATOR_DASHBOARD_URL)

        await expect(page.getByText(gauge.noDataMessage)).toBeVisible()
    })
}

// ---------------------------------------------------------------------------
// Nodes Routed Over Time line chart
// ---------------------------------------------------------------------------

const NODE_ROUTED_SCRIPT_ID = 'node-routed-line-chart-data'
const NODE_ROUTED_CHART_TITLE = 'Nodes Routed Over Time'
const WORKFLOWS_CHART_TITLE = 'Workflows Over Time'
const HOUR_MS = 60 * 60 * 1000

type NodeRoutedSeriesPayload = {
    from: string
    to: string
    bucket_ms: number
    points: { bucket_start: string; percentage?: number }[]
}

// The operator dashboard embeds the series JSON in an inline <script
// type="application/json"> tag. Tests rewrite that tag as the HTML streams
// back so we can drive every render branch without seeding real backend
// state.
async function mockNodeRoutedSeries(
    page: Page,
    payload: NodeRoutedSeriesPayload
): Promise<void> {
    await page.route(
        DASHBOARD_ROUTE,
        async function rewriteDashboardHTML(route) {
            const response = await route.fetch()
            const original = await response.text()
            const replaced = original.replace(
                new RegExp(
                    `(<script[^>]*id="${NODE_ROUTED_SCRIPT_ID}"[^>]*>)[\\s\\S]*?(</script>)`
                ),
                `$1${JSON.stringify(payload)}$2`
            )
            await route.fulfill({ response, body: replaced })
        }
    )
}

function makeNodeRoutedPayload(
    percentages: (number | null)[]
): NodeRoutedSeriesPayload {
    const from = new Date('2026-05-25T00:00:00Z')
    const to = new Date('2026-06-01T00:00:00Z')
    const points = percentages.map(function toPoint(p, i) {
        const t = new Date(from.getTime() + i * HOUR_MS)
        return p === null
            ? { bucket_start: t.toISOString() }
            : { bucket_start: t.toISOString(), percentage: p }
    })
    return {
        from: from.toISOString(),
        to: to.toISOString(),
        bucket_ms: HOUR_MS,
        points,
    }
}

test('Nodes Routed line chart renders when data is present', async ({
    page,
}) => {
    await mockNodeRoutedSeries(
        page,
        makeNodeRoutedPayload([95, 92, 88, 90, 96, 97, 94, 98])
    )

    await page.goto(OPERATOR_DASHBOARD_URL)

    await expectLineChart(page, { title: NODE_ROUTED_CHART_TITLE })
})

test('chart legend renders a color chip for each series', async ({ page }) => {
    await page.goto(OPERATOR_DASHBOARD_URL)

    // The swatch takes its color from an inline style and its box from
    // ChartLegend.css, which a build extracts into a chunk stylesheet the page
    // has to link. Unlinked, the box collapses to nothing and the legend names
    // three series while coloring none of them. This spec runs against a
    // production build, so it sees what the dev server hides.
    const chart = page.locator('nve-card', {
        has: page.getByRole('heading', {
            name: WORKFLOWS_CHART_TITLE,
            exact: true,
        }),
    })
    const swatches = chart.getByTestId('chart-legend-swatch')
    await expect(swatches).toHaveCount(3)
})

test('Nodes Routed line chart renders the no-data state when no buckets have percentages', async ({
    page,
}) => {
    await mockNodeRoutedSeries(
        page,
        makeNodeRoutedPayload([null, null, null, null])
    )

    await page.goto(OPERATOR_DASHBOARD_URL)

    await expect
        .soft(page.getByText(NODE_ROUTED_CHART_TITLE, { exact: true }))
        .toBeVisible()
    // Scope to the Nodes Routed chart's mount — the MTTR chart on the same
    // page also renders a "No data" alert when there are no fully-automated
    // repairs to plot.
    await expect
        .soft(
            page
                .locator('#node-routed-line-chart-root')
                .getByText('No data', { exact: false })
        )
        .toBeVisible()
})

test('Nodes Routed line chart tooltip header shows a wall-clock time for the hovered point', async ({
    page,
}) => {
    await mockNodeRoutedSeries(
        page,
        makeNodeRoutedPayload([95, 92, 88, 90, 96, 97, 94, 98])
    )

    await page.goto(OPERATOR_DASHBOARD_URL)
    const chart = await expectLineChart(page, {
        title: NODE_ROUTED_CHART_TITLE,
    })
    const canvas = chart.locator('canvas')
    const box = await canvas.boundingBox()
    if (!box) throw new Error('canvas has no bounding box')

    await canvas.hover({ position: { x: box.width / 2, y: box.height / 2 } })

    // The chart's tooltip is portaled to <body>, so scope by text rather than
    // by chart-container ancestry. Match HH:MM (24h, two-digit) — the exact
    // hour depends on tick density, but every header includes a wall clock.
    // getByRole('tooltip') doesn't resolve here: nve-tooltip sets role via
    // ElementInternals, which Playwright's accessibility tree doesn't expose
    // for custom elements (only explicit role="..." attributes).
    const tooltip = page
        .locator('body > nve-tooltip')
        .filter({ hasText: /\d{2}:\d{2}/ })
    await expect(tooltip).toHaveCount(1)
    await expect(tooltip).not.toHaveCSS('opacity', '0')
})

test('MTTR chart info icon opens the explanation tooltip', async ({ page }) => {
    await page.goto(OPERATOR_DASHBOARD_URL)

    const infoIcon = page.getByLabel('About Mean Time To Repair', {
        exact: true,
    })
    await expect(infoIcon).toBeVisible()

    const tooltipId = await infoIcon.getAttribute('interestfor')
    expect(tooltipId).toBe('mttr-line-chart-info')

    // The icon's data-tooltip-content drives what useSharedTooltip renders.
    // Asserting both the wiring (interestfor → tooltip id) and the
    // explanation text catches accidental copy edits.
    const tooltipContent = await infoIcon.getAttribute('data-tooltip-content')
    expect(tooltipContent).toContain('engineer, operator, or provider')

    await infoIcon.hover()
    const tooltip = page.locator(`nve-tooltip#${tooltipId}`)
    await expect(tooltip).toHaveCount(1)
    await expect(tooltip).not.toHaveCSS('opacity', '0')
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.addInitScript(() => {
        document.addEventListener(
            'beforetoggle',
            function trackEmptyTooltipOpen(event) {
                const tooltip = event.target
                if (
                    (event as ToggleEvent).newState === 'open' &&
                    tooltip instanceof HTMLElement &&
                    tooltip.localName === 'nve-tooltip' &&
                    !tooltip.textContent?.trim()
                ) {
                    Reflect.set(window, '__emptyTooltipOpened', true)
                }
            },
            true
        )
    })
    await mockNodeRoutedSeries(
        page,
        makeNodeRoutedPayload([
            91, 93, 90, 95, 96, 94, 92, 97, 98, 95, 93, 96, 97, 99, 96, 95,
        ])
    )
    await page.goto(OPERATOR_DASHBOARD_URL)
    await expectPageHeader(page)
    await expectLineChart(page, { title: NODE_ROUTED_CHART_TITLE })
    expect(
        await page.evaluate(() => {
            return Reflect.get(window, '__emptyTooltipOpened')
        })
    ).not.toBe(true)
    await takeScreenshot(page, testInfo)
})
