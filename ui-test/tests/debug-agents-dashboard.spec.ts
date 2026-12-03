// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectTableRowCount,
    expectLineChart,
    expectBarChart,
    expectPieChart,
    expectChartLegend,
} from '@/utils/assertions'

test('Agent Dashboard Page loads with charts and table', async ({ page }) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)

    await test.step('page title is visible', async () => {
        const titleRow = page.getByTestId('page-title-row')
        const descriptionRow = page.getByTestId('page-description-row')
        await expect
            .soft(page.getByRole('heading', { level: 1 }))
            .toContainText('Agent Dashboard')
        await expect
            .soft(titleRow.getByTestId('agent-dashboard-last-updated'))
            .toBeVisible()
        await expect
            .soft(
                descriptionRow.getByText(
                    'Agent workflow performance and tool usage'
                )
            )
            .toBeVisible()
        await expect
            .soft(descriptionRow.getByTestId('time-range-picker'))
            .toBeVisible()
        await expect
            .soft(descriptionRow.getByTestId('agent-dashboard-last-updated'))
            .toHaveCount(0)
    })

    const durationChart = await expectLineChart(page, {
        title: 'Agent Run Duration Over Time',
    })

    await test.step('duration chart has subtitle', async () => {
        await expect(durationChart.getByText('(last 30 days)')).toBeVisible()
    })

    await test.step('duration chart has overall stats badges', async () => {
        const badges = durationChart.locator('nve-badge')
        await expect(badges).toHaveCount(5)
        await expect.soft(badges.nth(0)).toContainText(/\d+d Mean:.*min/)
        await expect.soft(badges.nth(1)).toContainText(/\d+d P50:.*min/)
        await expect.soft(badges.nth(2)).toContainText(/\d+d P90:.*min/)
        await expect.soft(badges.nth(3)).toContainText(/\d+d P95:.*min/)
        await expect.soft(badges.nth(4)).toContainText(/runs/)
    })

    await expectChartLegend(durationChart, {
        items: ['Mean', 'P50', 'P90', 'P95'],
    })

    const choiceChart = await expectPieChart(page, {
        title: 'Choice Distribution',
    })

    await test.step('choice distribution pie chart has subtitle', async () => {
        await expect(choiceChart.getByText('(last 30 days)')).toBeVisible()
    })

    await expectBarChart(page, { title: 'Choice Distribution Over Time' })

    await test.step('tool path stats table is visible', async () => {
        const table = await expectTable(page)
        await expect(table.getByText('Agent Tool Call Paths')).toBeVisible()
    })
})

test('Line chart legend click-to-toggle behavior', async ({ page }) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)

    const chart = await expectLineChart(page, {
        title: 'Agent Run Duration Over Time',
        ignoreStep: true,
    })
    const legend = chart.getByRole('list', { name: 'Chart legend' })

    const meanItem = legend.getByRole('button', { name: 'Mean' })
    const p50Item = legend.getByRole('button', { name: 'P50' })
    const p90Item = legend.getByRole('button', { name: 'P90' })
    const p95Item = legend.getByRole('button', { name: 'P95' })

    await test.step('clicking a legend item isolates that series', async () => {
        await meanItem.click()

        await expect.soft(meanItem).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p50Item).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p90Item).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p95Item).toHaveAttribute('aria-pressed', 'false')
    })

    await test.step('clicking same item again shows all series', async () => {
        await meanItem.click()

        await expect.soft(meanItem).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p50Item).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p90Item).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p95Item).toHaveAttribute('aria-pressed', 'true')
    })

    await test.step('clicking different item isolates that series', async () => {
        await p90Item.click()

        await expect.soft(meanItem).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p50Item).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p90Item).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p95Item).toHaveAttribute('aria-pressed', 'false')
    })

    await test.step('shift+click toggles series incrementally', async () => {
        await p50Item.click({ modifiers: ['Shift'] })

        await expect.soft(meanItem).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p50Item).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p90Item).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(p95Item).toHaveAttribute('aria-pressed', 'false')
    })

    await test.step('shift+click can toggle series off', async () => {
        await p50Item.click({ modifiers: ['Shift'] })

        await expect.soft(p50Item).toHaveAttribute('aria-pressed', 'false')
        await expect.soft(p90Item).toHaveAttribute('aria-pressed', 'true')
    })
})

test('Bar chart legend click-to-toggle behavior', async ({ page }) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)

    const chart = await expectBarChart(page, {
        title: 'Choice Distribution Over Time',
        ignoreStep: true,
    })
    const legend = chart.getByRole('list', { name: 'Chart legend' })

    await test.step('legend has toggle buttons', async () => {
        await expect(legend).toBeVisible()
        const buttons = legend.getByRole('button')
        await expect(buttons.first()).toBeVisible()
    })

    await test.step('clicking a legend item isolates that series', async () => {
        const buttons = legend.getByRole('button')
        const firstButton = buttons.first()
        const secondButton = buttons.nth(1)

        const hasMultipleButtons = (await buttons.count()) > 1
        if (!hasMultipleButtons) {
            return
        }

        await firstButton.click()

        await expect.soft(firstButton).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(secondButton).toHaveAttribute('aria-pressed', 'false')
    })

    await test.step('clicking same item again shows all series', async () => {
        const buttons = legend.getByRole('button')
        const firstButton = buttons.first()

        await firstButton.click()

        await expect.soft(firstButton).toHaveAttribute('aria-pressed', 'true')
    })

    await test.step('shift+click toggles series incrementally', async () => {
        const buttons = legend.getByRole('button')
        const hasMultipleButtons = (await buttons.count()) > 1
        if (!hasMultipleButtons) {
            return
        }

        const firstButton = buttons.first()
        const secondButton = buttons.nth(1)

        await firstButton.click()
        await secondButton.click({ modifiers: ['Shift'] })

        await expect.soft(firstButton).toHaveAttribute('aria-pressed', 'true')
        await expect.soft(secondButton).toHaveAttribute('aria-pressed', 'true')
    })
})

test('Period picker controls data across dashboard', async ({ page }) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)
    await expect(page).toHaveURL((url) =>
        Boolean(url.searchParams.get('tenant'))
    )
    const tenantID = new URL(page.url()).searchParams.get('tenant')
    const periodPicker = page.getByTestId('time-range-picker')
    const lastUpdatedTime = page
        .getByTestId('agent-dashboard-last-updated')
        .locator('time-renderer')
    await expect(lastUpdatedTime).toHaveAttribute('timestamp', /.+/)
    const initialLastUpdated =
        (await lastUpdatedTime.getAttribute('timestamp'))!

    await test.step('period picker is visible with default selection', async () => {
        await expect(periodPicker).toBeVisible()
        await expect(
            periodPicker.getByText('30d', { exact: true })
        ).toHaveAttribute('selected', '')
    })

    await test.step('tool path table has rows', async () => {
        await expectTableRowCount(page, { count: 5 })
    })

    await test.step('tool path table does not overflow horizontally', async () => {
        const grid = page.locator('nve-grid').first()
        const hasHorizontalOverflow = await grid.evaluate((el) => {
            const scrollbox = el.shadowRoot?.querySelector(
                "[part='_scrollbox']"
            )
            if (!scrollbox) return false
            return scrollbox.scrollWidth > scrollbox.clientWidth
        })
        expect(
            hasHorizontalOverflow,
            'grid should not have horizontal scroll'
        ).toBe(false)
    })

    await test.step('changing period updates all chart subtitles', async () => {
        await periodPicker.getByText('7d', { exact: true }).click()

        const durationChart = await expectLineChart(page, {
            title: 'Agent Run Duration Over Time',
            ignoreStep: true,
        })
        const choiceChart = await expectPieChart(page, {
            title: 'Choice Distribution',
            ignoreStep: true,
        })
        const barChart = await expectBarChart(page, {
            title: 'Choice Distribution Over Time',
            ignoreStep: true,
        })

        await expect
            .soft(durationChart.getByText('(last 7 days)'))
            .toBeVisible()
        await expect.soft(choiceChart.getByText('(last 7 days)')).toBeVisible()
        await expect.soft(barChart.getByText('(last 7 days)')).toBeVisible()
        await expect
            .soft(lastUpdatedTime)
            .not.toHaveAttribute('timestamp', initialLastUpdated)
        await expect(page).toHaveURL(
            (url) =>
                url.searchParams.get('tenant') === tenantID &&
                url.searchParams.get('period') === '7d'
        )
    })
})

test('Period query param is respected on direct navigation', async ({
    page,
}) => {
    await page.goto('/dashboards/agents?period=90d')
    await expectPageHeader(page)

    await test.step('picker reflects the period from URL', async () => {
        const picker = page.getByTestId('time-range-picker')
        await expect(picker).toBeVisible()
        await expect(picker.getByText('90d', { exact: true })).toHaveAttribute(
            'selected',
            ''
        )
    })

    await test.step('chart subtitles reflect the period from URL', async () => {
        const durationChart = await expectLineChart(page, {
            title: 'Agent Run Duration Over Time',
            ignoreStep: true,
        })
        await expect(durationChart.getByText('(last 90 days)')).toBeVisible()
    })

    await test.step('URL retains the period param', async () => {
        const url = new URL(page.url())
        expect(url.searchParams.get('period')).toBe('90d')
    })

    await test.step('invalid period falls back to 30d', async () => {
        await page.goto('/dashboards/agents?period=invalid')
        await expectPageHeader(page)

        const picker = page.getByTestId('time-range-picker')
        await expect(picker.getByText('30d', { exact: true })).toHaveAttribute(
            'selected',
            ''
        )

        const durationChart = await expectLineChart(page, {
            title: 'Agent Run Duration Over Time',
            ignoreStep: true,
        })
        await expect(durationChart.getByText('(last 30 days)')).toBeVisible()
    })
})

test('Agent dashboard requests preserve the page tenant', async ({
    page,
    testData,
}) => {
    const tenantID = testData['AGENT_DASHBOARD_EMPTY_TENANT_ID']
    if (!tenantID) {
        throw new Error('Agent dashboard tenant fixture data is required')
    }

    const chartPaths = [
        '/dashboards/agents/duration_stats',
        '/dashboards/agents/choice_stats',
        '/dashboards/agents/choice_over_time_stats',
    ]
    const chartRequestPromises = chartPaths.map((path) =>
        page.waitForRequest(
            (request) => new URL(request.url()).pathname === path
        )
    )

    await page.goto(`/dashboards/agents?tenant=${encodeURIComponent(tenantID)}`)

    for (const request of await Promise.all(chartRequestPromises)) {
        expect.soft(await request.headerValue('X-Tenant-UUID')).toBe(tenantID)
    }

    await expectTableRowCount(page, { count: 0 })
    const durationCard = page.locator('nve-card').filter({
        has: page.getByRole('heading', {
            name: 'Agent Run Duration Over Time',
            exact: true,
        }),
    })
    await expect(durationCard).toBeVisible()
    await expect(
        durationCard.getByText('0 runs', { exact: true })
    ).toBeVisible()

    const tableRequestPromise = page.waitForRequest((request) => {
        const url = new URL(request.url())
        return (
            url.pathname === '/dashboards/agents' &&
            url.searchParams.get('period') === '7d'
        )
    })
    const chartResponsePromises = chartPaths.map(
        function waitForRefreshedChartResponse(path) {
            return page.waitForResponse(
                function isRefreshedChartResponse(response) {
                    const url = new URL(response.url())
                    return (
                        url.pathname === path &&
                        url.searchParams.get('period') === '7d'
                    )
                }
            )
        }
    )
    await page
        .getByTestId('time-range-picker')
        .getByText('7d', { exact: true })
        .click()
    const [tableRequest, chartResponses] = await Promise.all([
        tableRequestPromise,
        Promise.all(chartResponsePromises),
    ])
    for (const response of chartResponses) {
        const request = response.request()
        expect.soft(await request.headerValue('X-Tenant-UUID')).toBe(tenantID)
    }
    expect(new URL(tableRequest.url()).searchParams.get('tenant')).toBe(
        tenantID
    )
    await expect(durationCard.getByText('(last 7 days)')).toBeVisible()
    await expect(
        durationCard.getByText('0 runs', { exact: true })
    ).toBeVisible()
    await expect(page).toHaveURL(
        (url) =>
            url.searchParams.get('tenant') === tenantID &&
            url.searchParams.get('period') === '7d'
    )
})

test('Chart legends display choice items with description tooltips', async ({
    page,
}) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)

    const expectedChoices = ['OK', 'ERROR', 'RETRY', 'ESCALATE']

    const choiceChart = await expectPieChart(page, {
        title: 'Choice Distribution',
        ignoreStep: true,
    })
    const barChart = await expectBarChart(page, {
        title: 'Choice Distribution Over Time',
        ignoreStep: true,
    })

    await test.step('pie chart legend has items for each choice', async () => {
        const legend = choiceChart.getByRole('list', { name: 'Chart legend' })
        await expect(legend).toBeVisible()
        for (const choice of expectedChoices) {
            await expect
                .soft(legend.getByText(choice, { exact: true }))
                .toBeVisible()
        }
    })

    await test.step('hovering pie chart legend item shows tooltip with description', async () => {
        const legend = choiceChart.getByRole('list', { name: 'Chart legend' })
        const firstItem = legend.locator('[data-legend-index="0"]')
        await firstItem.hover()

        const tooltip = choiceChart
            .locator('nve-tooltip')
            .filter({ hasText: 'Count:' })
        await expect(tooltip).toHaveCSS('opacity', '1')
    })

    await test.step('bar chart legend has items for each choice', async () => {
        const legend = barChart.getByRole('list', { name: 'Chart legend' })
        await expect(legend).toBeVisible()
        for (const choice of expectedChoices) {
            await expect
                .soft(legend.getByRole('button', { name: choice }))
                .toBeVisible()
        }
    })

    await test.step('bar chart legend items have description tooltips after period change', async () => {
        // Trigger a period change to ensure choiceDescriptions map is populated
        // (on initial load there is a race between choice stats and bar chart data fetches)
        const picker = page.getByTestId('time-range-picker')
        await picker.getByText('7d', { exact: true }).click()
        await expect(barChart.getByText('(last 7 days)')).toBeVisible()

        const legend = barChart.getByRole('list', { name: 'Chart legend' })
        const legendButtons = legend.getByRole('button')
        const count = await legendButtons.count()
        expect(count).toBeGreaterThanOrEqual(expectedChoices.length)

        for (let i = 0; i < count; i++) {
            const button = legendButtons.nth(i)
            const tooltipSpan = button.locator('[data-tooltip-content]')
            await expect
                .soft(tooltipSpan)
                .toHaveAttribute('data-tooltip-content', /.+/)
        }
    })

    await test.step('hovering bar chart legend item shows description tooltip', async () => {
        const legend = barChart.getByRole('list', { name: 'Chart legend' })
        const firstButton = legend.getByRole('button').first()
        const tooltipSpan = firstButton.locator('[data-tooltip-content]')
        await expect(tooltipSpan).toBeVisible()
        await tooltipSpan.hover({ force: true })

        const tooltip = page.locator('#bar-legend-tooltip')
        await expect(tooltip).toHaveCSS('opacity', '1', { timeout: 10000 })
    })
})

test('Table headers have truncation with tooltips', async ({ page }) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)

    const table = await expectTable(page, { ignoreStep: true })

    await test.step('standard headers have tooltip attributes', async () => {
        const dateHeader = table.locator('nve-grid-column').filter({
            hasText: 'Date',
        })
        const headerSpan = dateHeader.locator(
            'span[data-tooltip-content="Date"]'
        )
        await expect.soft(headerSpan).toBeVisible()
        await expect
            .soft(headerSpan)
            .toHaveAttribute('data-shared-tooltip-id', /table-header-tooltip/)
    })

    await test.step('choice column headers have tooltip attributes', async () => {
        const headerSpan = table.locator('span[data-tooltip-content="OK"]')
        await expect.soft(headerSpan).toBeVisible()
        await expect
            .soft(headerSpan)
            .toHaveAttribute('data-shared-tooltip-id', /table-header-tooltip/)
    })
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/dashboards/agents')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
