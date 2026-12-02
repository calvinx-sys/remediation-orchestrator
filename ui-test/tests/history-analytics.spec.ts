// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectLineChart,
    waitForLoadingIndicatorHidden,
} from '@/utils/assertions'

test('History Analytics page loads with charts', async ({ page }) => {
    const chartRequests = [
        '/api/v1/history/broken_over_time',
        '/api/v1/history/events_by_type_over_time',
    ].map((path) => {
        return page.waitForRequest((request) => {
            return new URL(request.url()).pathname === path
        })
    })

    await page.goto('/history/analytics')
    await expectPageHeader(page)

    await test.step('chart requests preserve tenant context', async () => {
        const tenantID = new URL(page.url()).searchParams.get('tenant')
        expect(tenantID).toBeTruthy()

        for (const request of await Promise.all(chartRequests)) {
            expect
                .soft(await request.headerValue('X-Tenant-UUID'))
                .toBe(tenantID)
        }
    })

    await test.step('page title is visible', async () => {
        const descriptionRow = page.getByTestId('page-description-row')
        await expect(page.getByRole('heading', { level: 1 })).toContainText(
            'Break/Fix Analytics'
        )
        await expect
            .soft(
                descriptionRow.getByText(
                    'Break/Fix node and event trends over time'
                )
            )
            .toBeVisible()
        await expect
            .soft(descriptionRow.getByTestId('time-range-picker'))
            .toBeVisible()
    })

    await test.step('current broken count badge is visible', async () => {
        await expect(
            page.locator('nve-badge', { hasText: 'Nodes in Break/Fix' })
        ).toBeVisible()
    })

    // Load both charts in parallel, each handling its own loading indicator
    const [mainChart, eventTypeChart] = await Promise.all([
        (async () => {
            const chart = await expectLineChart(page, {
                title: 'Nodes in Break/Fix Over Time',
            })
            await waitForLoadingIndicatorHidden(chart)
            return chart
        })(),
        (async () => {
            const chart = await expectLineChart(page, {
                title: 'Events by Type Over Time',
            })
            await waitForLoadingIndicatorHidden(chart)
            return chart
        })(),
    ])

    const timeRangePicker = page.getByTestId('time-range-picker')

    await test.step('time range picker is visible', async () => {
        await expect(timeRangePicker).toBeVisible()
        await expect(
            timeRangePicker.getByText('1d', { exact: true })
        ).toHaveAttribute('selected', '')
        for (const range of ['3d', '7d', '14d', '30d']) {
            await expect
                .soft(timeRangePicker.getByText(range, { exact: true }))
                .toBeVisible()
        }
    })

    await test.step('change time range to 7 days and charts re-render', async () => {
        await timeRangePicker.getByText('7d', { exact: true }).click()
        await expect.soft(mainChart.locator('canvas')).toBeVisible()
        await expect.soft(eventTypeChart.locator('canvas')).toBeVisible()
    })

    await test.step('change time range to 30 days and charts re-render', async () => {
        await timeRangePicker.getByText('30d', { exact: true }).click()
        await expect.soft(mainChart.locator('canvas')).toBeVisible()
        await expect.soft(eventTypeChart.locator('canvas')).toBeVisible()
    })

    const eventTypeChartContainer = page.locator('#event-type-chart')

    async function getEventTypeChartTooltipText(): Promise<string> {
        const canvas = eventTypeChart.locator('canvas')
        const box = await canvas.boundingBox()
        expect(box).toBeTruthy()
        await canvas.hover({
            position: { x: box!.width / 2, y: box!.height / 2 },
        })
        const tooltip = eventTypeChartContainer.locator('nve-tooltip')
        await expect(tooltip).toBeVisible()
        const text = await tooltip.textContent()
        expect(text).toBeTruthy()
        return text!
    }

    await test.step('eventTypeChart tooltip is visible when hovering over a data point', async () => {
        const tooltipText = await getEventTypeChartTooltipText()
        expect(tooltipText).toMatch(/ENTERED_BREAKFIX/)
        expect(tooltipText).toMatch(/EXITED_BREAKFIX/)
    })

    await test.step('eventTypeChart tooltip updated after event type is changed', async () => {
        await eventTypeChart
            .getByRole('list', { name: 'Chart legend' })
            .getByRole('button', { name: 'ASSIGNED_TO_PROVIDER' })
            .click()
        await waitForLoadingIndicatorHidden(eventTypeChart)

        const tooltipText = await getEventTypeChartTooltipText()
        expect(tooltipText).toMatch(/ASSIGNED_TO_PROVIDER/)
        expect(tooltipText).not.toMatch(/ENTERED_BREAKFIX/)
        expect(tooltipText).not.toMatch(/EXITED_BREAKFIX/)
    })
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/history/analytics')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
