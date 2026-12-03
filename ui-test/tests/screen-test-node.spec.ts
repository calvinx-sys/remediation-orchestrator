// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectTable, expectTableFooterCount } from '@/utils/assertions'
import type { Response, Page } from '@playwright/test'

// Deterministic counts from screen-test-node.spec.ts.go seeding:
//   Older run: gpu_health_check PASSED, network_test FAILED
//   Newer run: gpu_health_check FAILED, memory_check PASSED
// Without dedupe: 4 rows (both gpu_health_check entries appear)
// With dedupe: 3 rows (only the newer gpu_health_check is kept)
const TOTAL_ROWS = 4
const DEDUPED_ROWS = 3

const CLUSTER_ID = 'cluster01'
const HOSTNAME = 'node001'
const DEPRECATED_NODE_URL = `/screen-test/node/${CLUSTER_ID}/${HOSTNAME}`
const NODE_URL = `/screen-test/node/${HOSTNAME}`
const NONEXISTENT_NODE_URL = '/screen-test/node/noexisto'
const LATEST_WORKFLOW_ID_KEY = 'LATEST_WORKFLOW_ID'

async function expectPageHeader(page: Page, hasText?: string) {
    // page header exists
    const opts: { hasText?: string } = {}
    if (hasText) {
        opts.hasText = hasText
    }
    await expect.soft(page.locator('h1[nve-text*=heading]', opts)).toBeVisible()
}

test('deprecated node URL redirects correctly', async ({ page }) => {
    await page.goto(DEPRECATED_NODE_URL)
    await expect(page).toHaveURL(new RegExp(`${NODE_URL}(\\?|$)`))
})

test.describe('Screen Test Node View', () => {
    test('page renders with properties card and results table', async ({
        page,
    }) => {
        await page.goto(NODE_URL)

        await test.step('page heading shows node hostname', async () => {
            await expectPageHeader(page, HOSTNAME)
        })

        await test.step('properties card displays node details', async () => {
            const card = page.locator('nve-card').first()
            await expect.soft(card).toBeVisible()

            // Status badge is present
            const badge = card.locator('nve-badge')
            await expect.soft(badge).toBeVisible()

            // Key property labels are rendered in <dt> elements
            await expect
                .soft(card.locator('dt', { hasText: 'Latest Screen Test Run' }))
                .toBeVisible()
            await expect
                .soft(card.locator('dt', { hasText: 'Status' }))
                .toBeVisible()
            await expect
                .soft(card.locator('dt', { hasText: 'DatacenterNodeID' }))
                .toBeVisible()
            await expect
                .soft(card.locator('dt', { hasText: 'Cluster' }))
                .toBeVisible()
            await expect
                .soft(card.locator('dt', { hasText: 'Hostname' }))
                .toBeVisible()
            await expect
                .soft(card.locator('dt', { hasText: 'IP' }))
                .toBeVisible()

            // Actual values are rendered in <dd> elements
            await expect
                .soft(card.locator('dd', { hasText: CLUSTER_ID }))
                .toBeVisible()
            await expect
                .soft(card.locator('dd', { hasText: HOSTNAME }).first())
                .toBeVisible()
        })

        await test.step('results table renders with correct columns', async () => {
            const table = await expectTable(page)

            await expect
                .soft(
                    table
                        .locator('span')
                        .getByText('Timestamp', { exact: true })
                )
                .toBeVisible()
            await expect
                .soft(
                    table
                        .locator('span')
                        .getByText('Parent Run', { exact: true })
                )
                .toBeVisible()
            await expect
                .soft(
                    table
                        .locator('span')
                        .getByText('Test Type', { exact: true })
                )
                .toBeVisible()
            await expect
                .soft(
                    table
                        .locator('span')
                        .getByText('Test Name', { exact: true })
                )
                .toBeVisible()
            await expect
                .soft(
                    table.locator('span').getByText('Status', { exact: true })
                )
                .toBeVisible()
            await expect
                .soft(table.locator('span').getByText('Tags', { exact: true }))
                .toBeVisible()
        })

        await test.step('results table shows all seeded rows', async () => {
            await expectTableFooterCount(page, { count: TOTAL_ROWS })
        })

        await test.step('status badges are rendered in the table', async () => {
            const table = await expectTable(page, { ignoreStep: true })
            const badges = table.locator('nve-badge')
            const badgeCount = await badges.count()
            expect.soft(badgeCount).toBeGreaterThan(0)
        })
    })

    test('status and latest run are sourced from the same history event', async ({
        page,
        testData,
    }) => {
        const latestWorkflowID =
            testData[LATEST_WORKFLOW_ID_KEY] || 'node-view-workflow-2'
        await page.goto(NODE_URL)

        const card = page.locator('nve-card').first()

        await test.step('latest run shows workflow ID link, not Never', async () => {
            const runLink = card.getByRole('link', { name: latestWorkflowID })
            await expect(runLink).toBeVisible()
        })

        await test.step('latest run time shows a timestamp, not Never', async () => {
            const timeValue = card.getByTestId('latest-run-time')
            await expect(timeValue).not.toHaveText('Never')
        })

        await test.step('status badge is present and not unknown', async () => {
            const badge = card.locator('nve-badge')
            await expect(badge).toBeVisible()
            await expect(badge).not.toHaveText('unknown')
        })
    })

    test('deduplicate checkbox filters to most recent of each test', async ({
        page,
    }) => {
        await page.goto(NODE_URL)
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('checkbox is present and unchecked by default', async () => {
            const checkbox = page.locator('#deduplicate')
            await expect(checkbox).toBeVisible()
            await expect(checkbox).not.toBeChecked()
        })

        await test.step('all rows visible before enabling dedupe', async () => {
            await expectTableFooterCount(page, { count: TOTAL_ROWS })
        })

        await test.step('checking deduplicate reduces row count', async () => {
            const checkbox = page.locator('#deduplicate')
            const refreshPromise = page.waitForResponse(
                (resp) =>
                    resp.url().includes('dedupe=true') && resp.status() === 200
            )
            await checkbox.check()
            await refreshPromise

            await expectTableFooterCount(page, { count: DEDUPED_ROWS })
        })

        await test.step('unchecking deduplicate restores all rows', async () => {
            const checkbox = page.locator('#deduplicate')
            const refreshPromise = page.waitForResponse(
                (resp: Response) =>
                    resp.url().includes(NODE_URL) &&
                    !resp.url().includes('dedupe=true') &&
                    resp.status() === 200
            )
            await checkbox.uncheck()
            await refreshPromise

            await expectTableFooterCount(page, { count: TOTAL_ROWS })
        })
    })

    test('deduplicate checkbox state persists via URL parameter', async ({
        page,
    }) => {
        await page.goto(`${NODE_URL}?dedupe=true`)
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('checkbox is checked when dedupe=true in URL', async () => {
            const checkbox = page.locator('#deduplicate')
            await expect(checkbox).toBeChecked()
        })

        await test.step('deduped row count shown', async () => {
            await expectTableFooterCount(page, { count: DEDUPED_ROWS })
        })
    })
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto(NODE_URL)
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('nonexistent node 404', async ({ page }) => {
    // Set expected errors for the entire test lifetime so that late-firing
    // resource-load console errors (from the 404 page) are still captured.
    page._expectedConsoleErrors = [
        /Failed to load resource: the server responded with a status of 404/,
    ]
    page._matchedConsoleErrors = []

    const response = await page.goto(NONEXISTENT_NODE_URL)
    expect(response?.status()).toBe(404)
})
