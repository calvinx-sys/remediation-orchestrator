// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

const OUTLIERS_API = '**/api/v1/screen-test/thresholds/outliers*'

test('outlier dashboard loads, fetches, and renders seeded outliers', async ({
    page,
    testData,
}, testInfo) => {
    await test.step('navigate and verify header', async () => {
        await page.goto('/screen-test/outliers')
        await expectPageHeader(page)
    })

    await test.step('default lookback (90) populates the grid', async () => {
        const lookbackInput = page.getByTestId('lookback-days-input')
        await expect(lookbackInput).toHaveValue('90')

        const grid = page.getByTestId('outlier-grid')
        await expect(grid).toBeVisible()

        const rows = grid.getByTestId('outlier-row')
        await expect(rows).not.toHaveCount(0)

        // Default hostname grouping orders rows by group key, pushing the
        // seeded nccl outlier past page one — its presence is asserted by the
        // narrow-lookback step below instead of by position here.

        await takeScreenshot(page, testInfo)
    })

    // This step must run while the lookback is still the default 90 days —
    // the later steps shrink the window below the seeded outliers' range.
    await test.step('pagination caps page one at 50 rows', async () => {
        const grid = page.getByTestId('outlier-grid')

        // The seed inserts 56 outliers at the default 90-day lookback, which
        // exceeds the 50-row page size — so page one caps at 50 rows and the
        // pager renders. This exercises the client-side slice + showPagination
        // path that a single-row fixture never reaches.
        await expect(grid.getByTestId('outlier-row')).toHaveCount(50)
        await expect(page.getByTestId('outlier-pagination')).toBeVisible()
    })

    await test.step('default grouping is by hostname', async () => {
        const groupHeaders = page.getByTestId('outlier-group-header')
        await expect.soft(groupHeaders).not.toHaveCount(0)
        await expect
            .soft(page.getByTestId('outlier-groupby-button'))
            .toContainText('Grouped by Hostname')
        // The grouped row path renders the stretched row-link too — assert it
        // here since the deep-link step below runs ungrouped.
        await expect
            .soft(page.getByTestId('outlier-row-link').first())
            .toBeVisible()
        await takeScreenshot(page, testInfo)
    })

    await test.step('metric key grouping orders largest group first', async () => {
        await page.getByTestId('outlier-groupby-button').click()
        await page.getByTestId('outlier-groupby-metric').click()
        // The dropdown must close on selection (no htmx swap closes it here).
        // nve-dropdown hides via opacity (display stays block), so per the
        // Playwright rules assert opacity, not toBeHidden; toHaveCSS retries
        // through the fade transition to a settled 0.
        await expect(page.getByTestId('outlier-groupby-dropdown')).toHaveCSS(
            'opacity',
            '0'
        )
        await expect(page).toHaveURL(/group_by=metric/)
        const firstHeader = page.getByTestId('outlier-group-header').first()
        await expect
            .soft(firstHeader)
            .toContainText(
                `${testData['BULK_TEST_NAME']} / ${testData['BULK_METRIC_NAME']}`
            )
        // Seeded thresholds are global, so the metric key shows (global), not
        // a blank "/ - / -" config suffix (F5).
        await expect.soft(firstHeader).toContainText('(global)')
        await expect
            .soft(firstHeader)
            .toContainText(`${testData['BULK_OUTLIER_COUNT']} in group`)
        await takeScreenshot(page, testInfo)
    })

    await test.step('group by config', async () => {
        await page.getByTestId('outlier-groupby-button').click()
        await page.getByTestId('outlier-groupby-config').click()
        // nve-dropdown hides via opacity (display stays block), so per the
        // Playwright rules assert opacity, not toBeHidden; toHaveCSS retries
        // through the fade transition to a settled 0.
        await expect(page.getByTestId('outlier-groupby-dropdown')).toHaveCSS(
            'opacity',
            '0'
        )
        await expect(page).toHaveURL(/group_by=config/)
        await expect
            .soft(page.getByTestId('outlier-group-header'))
            .not.toHaveCount(0)
        await expect
            .soft(page.getByTestId('outlier-groupby-button'))
            .toContainText('Grouped by Config')
        // config must survive a reload — 'config' is in GROUPABLE_COLUMN_IDS, so
        // readGroupByFromUrl restores it instead of falling back to hostname.
        await page.reload()
        await expect(page.getByTestId('outlier-grid')).toBeVisible()
        await expect
            .soft(page.getByTestId('outlier-groupby-button'))
            .toContainText('Grouped by Config')
        await takeScreenshot(page, testInfo)
    })

    await test.step("collapse hides a group's rows", async () => {
        const rows = page.getByTestId('outlier-row')
        const before = await rows.count()
        await page.getByTestId('outlier-group-toggle').first().click()
        await expect.soft(rows).not.toHaveCount(before)
        await page.getByTestId('outlier-group-toggle').first().click()
        await expect.soft(rows).toHaveCount(before)
        await takeScreenshot(page, testInfo)
    })

    await test.step('None ungroups', async () => {
        await page.getByTestId('outlier-groupby-button').click()
        await page.getByTestId('outlier-groupby-none').click()
        await expect(page.getByTestId('outlier-group-header')).toHaveCount(0)
        await expect.soft(page).toHaveURL(/group_by=(&|$)/)
        await takeScreenshot(page, testInfo)
    })

    await test.step('row links to the explorer', async () => {
        await expect
            .soft(page.getByTestId('outlier-row-link').first())
            .toHaveAttribute(
                'href',
                /\/screen-test\/metrics\/explore\?test_name=.+&metric_name=.+&time_range=90d&node_filter=.+/
            )
        // Each cell (without its own link) is its own anchor (F4), so a single
        // row has multiple row-link anchors — the 2nd one existing proves the
        // link covers more than the first column.
        const firstRow = page.getByTestId('outlier-row').first()
        await expect
            .soft(firstRow.getByTestId('outlier-row-link').nth(1))
            .toBeVisible()
        await takeScreenshot(page, testInfo)
    })

    await test.step('lookback param syncs to URL', async () => {
        const lookbackInput = page.getByTestId('lookback-days-input')
        await lookbackInput.fill('30')
        await expect(page).toHaveURL(/lookback_days=30/)
    })

    await test.step('narrow lookback isolates the seeded outlier', async () => {
        // A 3-day window admits only the 48h-old seeded run: the bulk runs
        // were seeded at 3+ days and have drifted older by test runtime.
        const lookbackInput = page.getByTestId('lookback-days-input')
        await lookbackInput.fill('3')
        const rows = page.getByTestId('outlier-row')
        await expect(rows).toHaveCount(1)
        await expect
            .soft(rows.first())
            .toContainText(testData['TEST_NAME_WITH_OUTLIER'])
        await expect
            .soft(rows.first())
            .toContainText(testData['METRIC_WITH_OUTLIER'])
        await takeScreenshot(page, testInfo)
    })

    await test.step('empty state shows when lookback excludes all outliers', async () => {
        const lookbackInput = page.getByTestId('lookback-days-input')
        await lookbackInput.fill('1')
        await expect(page.getByTestId('outliers-empty')).toBeVisible()
    })

    await test.step('truncated banner shows when the API reports truncation', async () => {
        // The real cap is 5000 rows — far too many to seed. A stubbed
        // response exercises the banner without mass seeding, which the
        // cap-agnostic copy makes safe (nothing in the UI names the cap).
        await page.route(OUTLIERS_API, (route) => {
            return route.fulfill({ json: { outliers: [], truncated: true } })
        })
        await page.getByTestId('lookback-days-input').fill('60')
        await expect(page.getByTestId('outliers-truncated')).toBeVisible()
        await page.unroute(OUTLIERS_API)
        await takeScreenshot(page, testInfo)
    })

    await test.step('error state shows and Retry recovers', async () => {
        // An aborted request logs a browser console error even though the
        // page renders it as state — declare it expected for this step.
        await withExpectedConsoleErrors(
            page,
            async () => {
                await page.route(OUTLIERS_API, (route) => {
                    return route.abort()
                })
                await page.getByTestId('lookback-days-input').fill('45')
                await expect(page.getByTestId('outliers-error')).toBeVisible()
                await takeScreenshot(page, testInfo)

                await page.unroute(OUTLIERS_API)
                await page
                    .getByTestId('outliers-error')
                    .getByText('Retry')
                    .click()
                await expect(page.getByTestId('outlier-grid')).toBeVisible()
            },
            { expectedErrors: [/Failed to load resource/] }
        )
    })

    // Last step: it navigates away. Proves the row-link covers every column —
    // clicking a far cell (its own anchor, not just the first) navigates — and
    // screenshots the hover affordance.
    await test.step('clicking anywhere on the row opens the explorer', async () => {
        const row = page.getByTestId('outlier-row').first()
        await row.hover()
        await takeScreenshot(page, testInfo)
        const box = await row.boundingBox()
        if (!box) throw new Error('outlier row has no bounding box')
        await row.click({
            position: { x: box.width - 20, y: box.height / 2 },
        })
        await expect(page).toHaveURL(/\/screen-test\/metrics\/explore/)
    })
})
