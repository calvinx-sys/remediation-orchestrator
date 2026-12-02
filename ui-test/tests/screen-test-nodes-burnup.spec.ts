// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectLineChart,
    expectPageHeader,
    expectTable,
    expectTableRowCount,
    expectValidTimeRenderer,
} from '@/utils/assertions'
import type { Locator, Page } from '@playwright/test'

const BURNUP_URL = '/screen-test/nodes-burnup'
const CHART_DATA_SCRIPT_ID = 'nodes-burnup-chart-data'
const CHART_TITLE = 'Node burnup'
const EXPECTED_NODES_KEY = 'BURNUP_EXPECTED_NODES'
const EXPECTED_IN_PROGRESS_KEY = 'BURNUP_EXPECTED_IN_PROGRESS'
const NODE_COL = 'node'
const ENTRY_COL = 'entered_at'
const EXIT_COL = 'exited_at'
const DURATION_COL = 'duration'

// The fixture in screen-test-nodes-burnup.spec.ts.go seeds the same five
// hosts, dates, and rack naming pattern as screen-test-domains-burnup.spec.ts
// (one host per domain instead of two), plus a host that never matches the
// rack naming pattern and so must not appear anywhere below:
//
//   node       entered   exited   span
//   rack-c-1   40d ago   12d ago  4w
//   rack-a-1   30d ago   24d ago  6d
//   rack-e-1   20d ago    6d ago  2w
//   rack-d-1   15d ago    -       2w 1d
//   rack-b-1   10d ago    -       1w 3d
//
// The page sorts on entry descending, so the order below is the fixture read
// bottom up, and no two nodes share a date or a span.
const DEFAULT_ORDER = [
    'rack-b-1',
    'rack-d-1',
    'rack-e-1',
    'rack-a-1',
    'rack-c-1',
]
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

test('renders the burnup chart and its node counts', async ({
    page,
}, testInfo) => {
    await page.goto(BURNUP_URL)
    await expectPageHeader(page)

    await expect(page.getByText('Nodes Known', { exact: true })).toBeVisible()
    await expect(page.getByText('In Progress', { exact: true })).toBeVisible()

    await expectLineChart(page, { title: CHART_TITLE })
    await takeScreenshot(page, testInfo)
})

test('serves a monotone series that never reports more complete than available', async ({
    page,
}) => {
    await page.goto(BURNUP_URL)
    const series = await readSeries(page)

    expect(series.points.length).toBeGreaterThan(0)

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

test('excludes a host topology cannot place from the count and the chart start date', async ({
    page,
    testData,
}) => {
    // The fixture seeds one host outside the rack naming pattern, arriving
    // 100 days ago — before every counted node. If buildNodeMilestones
    // stopped filtering by topology, this host would inflate total_known and
    // drag the chart's first point back to its own arrival date.
    const expectedNodes = Number(testData[EXPECTED_NODES_KEY])
    expect(
        Number.isInteger(expectedNodes),
        `${EXPECTED_NODES_KEY} must be seeded`
    ).toBe(true)

    await page.goto(BURNUP_URL)
    const series = await readSeries(page)

    expect(series.total_known).toBe(expectedNodes)
    // The oldest counted node (rack-c-1) arrived 40 days ago; the unplaceable
    // host arrived 100 days ago. This only needs to tell those two apart, so
    // it doesn't pin the exact day: day-truncation in buildBurnupSeries plus
    // however long the test takes to run can shift the seeded 40 by an hour
    // or two either side of a UTC day boundary.
    const oldestArrival = new Date(series.points[0].date)
    const daysAgo =
        (Date.now() - oldestArrival.getTime()) / (24 * 60 * 60 * 1000)
    expect(daysAgo).toBeLessThan(50)
})

test('counts a node whose host left the cluster as complete', async ({
    page,
    testData,
}) => {
    const expectedNodes = Number(testData[EXPECTED_NODES_KEY])
    const expectedInProgress = Number(testData[EXPECTED_IN_PROGRESS_KEY])
    expect(
        Number.isInteger(expectedInProgress),
        `${EXPECTED_IN_PROGRESS_KEY} must be seeded`
    ).toBe(true)

    await page.goto(BURNUP_URL)
    const series = await readSeries(page)
    const last = series.points[series.points.length - 1]

    expect(series.total_known).toBe(expectedNodes)
    expect(series.in_progress).toBe(expectedInProgress)
    expect(last.completed).toBe(expectedNodes - expectedInProgress)
})

test('lists every charted node with its entry, exit, and span', async ({
    page,
}) => {
    await page.goto(BURNUP_URL)

    const series = await readSeries(page)
    const table = await expectTable(page)
    await expectTableRowCount(page, { count: series.total_known })

    await test.step('newest arrival leads, and every row reports a span', async () => {
        await expect(columnCells(table, NODE_COL)).toHaveText(DEFAULT_ORDER)
        await expect(columnCells(table, DURATION_COL)).toHaveText(
            DEFAULT_DURATIONS
        )
    })

    await test.step('unfinished nodes show a dash instead of an exit', async () => {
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
