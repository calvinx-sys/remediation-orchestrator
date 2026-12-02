// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectTableRowCount,
    expectValidTimeRenderer,
} from '@/utils/assertions'
import type { Locator, Page } from '@playwright/test'

const BURNUP_URL = '/screen-test/domains-burnup'
const CHART_DATA_SCRIPT_ID = 'domains-burnup-chart-data'
const CHART_CARD_TEST_ID = 'domains-burnup-chart-root-card'
const EXPECTED_DOMAINS_KEY = 'BURNUP_EXPECTED_DOMAINS'
const EXPECTED_IN_PROGRESS_KEY = 'BURNUP_EXPECTED_IN_PROGRESS'
const DOMAIN_COL = 'domain'
const ENTRY_COL = 'entered_at'
const EXIT_COL = 'exited_at'
const DURATION_COL = 'duration'

// The fixture in screen-test-domains-burnup.spec.ts.go seeds five domains:
//
//   domain   entered   exited   span
//   rack-c   40d ago   12d ago  4w
//   rack-a   30d ago   24d ago  6d
//   rack-e   20d ago    6d ago  2w
//   rack-d   15d ago    -       2w 1d
//   rack-b   10d ago    -       1w 3d
//
// The page sorts on entry descending, so the order below is the fixture read
// bottom up, and no two domains share a date or a span.
const DEFAULT_ORDER = ['rack-b', 'rack-d', 'rack-e', 'rack-a', 'rack-c']
const DEFAULT_DURATIONS = ['1w 3d', '2w 1d', '2w', '6d', '4w']

type BurnupSeries = {
    points: { date: string; available: number; completed: number }[]
    in_progress: number
    total_known: number
}

async function readSeries(page: Page): Promise<BurnupSeries> {
    const raw = await page
        .locator(`script#${CHART_DATA_SCRIPT_ID}`)
        .textContent()
    expect(raw).toBeTruthy()
    return JSON.parse(raw!) as BurnupSeries
}

function columnCells(table: Locator, columnID: string): Locator {
    return table.locator(`nve-grid-cell[data-col-id="${columnID}"]`)
}

test('renders the burnup chart and its domain counts', async ({
    page,
}, testInfo) => {
    await page.goto(BURNUP_URL)
    await expectPageHeader(page)

    // The page title is asserted by expectPageHeader; the stat labels below are
    // what distinguish this page from any other.
    await expect(page.getByText('Domains Known', { exact: true })).toBeVisible()
    await expect(page.getByText('In Progress', { exact: true })).toBeVisible()

    const chart = page.getByTestId(CHART_CARD_TEST_ID)
    await expect(chart).toBeVisible()
    await expect(chart.locator('canvas')).toBeVisible()
    await expect(
        page.getByRole('heading', { name: 'Domain burnup', exact: true })
    ).toHaveCount(0)
    await takeScreenshot(page, testInfo)
})

test('serves a monotone series that never reports more complete than available', async ({
    page,
}) => {
    await page.goto(BURNUP_URL)
    const series = await readSeries(page)

    expect(series.points.length).toBeGreaterThan(0)

    // The chart's whole premise is that a domain keeps the day it first
    // arrived and the day it first finished, so neither count may fall.
    let previousAvailable = 0
    let previousCompleted = 0
    for (const point of series.points) {
        expect(point.available).toBeGreaterThanOrEqual(previousAvailable)
        expect(point.completed).toBeGreaterThanOrEqual(previousCompleted)
        expect(point.completed).toBeLessThanOrEqual(point.available)
        previousAvailable = point.available
        previousCompleted = point.completed
    }

    const last = series.points[series.points.length - 1]
    expect(series.total_known).toBe(last.available)
    expect(series.in_progress).toBe(last.available - last.completed)
})

test('counts a domain whose hosts left the cluster as complete', async ({
    page,
    testData,
}) => {
    // The setup seeds a fleet and then drops some domains from the census; it
    // reports the resulting shape rather than the spec restating it, so
    // changing the fixture cannot silently invalidate these assertions.
    const expectedDomains = Number(testData[EXPECTED_DOMAINS_KEY])
    const expectedInProgress = Number(testData[EXPECTED_IN_PROGRESS_KEY])
    expect(
        Number.isInteger(expectedDomains),
        `${EXPECTED_DOMAINS_KEY} must be seeded`
    ).toBe(true)
    expect(
        Number.isInteger(expectedInProgress),
        `${EXPECTED_IN_PROGRESS_KEY} must be seeded`
    ).toBe(true)

    await page.goto(BURNUP_URL)
    const series = await readSeries(page)
    const last = series.points[series.points.length - 1]

    expect(series.total_known).toBe(expectedDomains)
    expect(series.in_progress).toBe(expectedInProgress)
    expect(last.completed).toBe(expectedDomains - expectedInProgress)
})

test('lists every charted domain with its entry, exit, and span', async ({
    page,
}) => {
    await page.goto(BURNUP_URL)

    // The row count comes off the chart payload rather than being restated, so
    // a table fed from a second query would fail here.
    const series = await readSeries(page)
    const table = await expectTable(page)
    await expectTableRowCount(page, { count: series.total_known })

    await test.step('newest arrival leads, and every row reports a span', async () => {
        await expect(columnCells(table, DOMAIN_COL)).toHaveText(DEFAULT_ORDER)
        // Including the domains with no exit, which are measured to now.
        await expect(columnCells(table, DURATION_COL)).toHaveText(
            DEFAULT_DURATIONS
        )
    })

    await test.step('unfinished domains show a dash instead of an exit', async () => {
        // The cell wraps its content in a layout div, so the dash arrives
        // padded with the template's whitespace. hasText does not normalize it
        // for a regex the way toHaveText does for a string.
        const dashed = columnCells(table, EXIT_COL).filter({
            hasText: /^\s*-\s*$/,
        })
        await expect(dashed).toHaveCount(series.in_progress)

        await expectValidTimeRenderer(
            columnCells(table, ENTRY_COL).locator('time-renderer').first(),
            { label: 'entered' }
        )
    })
})
