// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectTableFooterCount,
    expectActiveFilterTag,
} from '@/utils/assertions'
import type { Page } from '@playwright/test'

// Deterministic counts from screen-test-test-results.spec.ts.go seeding
// Recent data (today): 2 FAILED + 2 ERRORED + 1 PASSED + 1 SKIPPED + 1 UNKNOWN (nil) = 7 total
// Old data (100 days ago): 2 FAILED
// Classify test data (today): 1 transient (FAILED+overridden) + 1 FP (PASSED+overridden) + 1 unclassified (FAILED) = 3
// No default filters: page loads with no filter tags and no hidden time bound.
// Bare page load shows ALL seeded data (recent + old + classify).
const TOTAL_FAILED_ONLY = 4 // recent FAILED nodes within 7d: 2 original + 1 transient + 1 unclassified
const TOTAL_ALL_FAILED = 6 // all FAILED: 4 recent + 2 old
const TOTAL_ERRORED_ONLY = 2
const TOTAL_RECENT_ALL_STATUSES = 10 // 7 original + 3 classify (1 transient-FAILED + 1 FP-PASSED + 1 unclassified-FAILED)
const TOTAL_ALL_DATA = 12 // 10 recent + 2 old

function statusFilterButton(page: Page) {
    return page.locator('nve-icon-button[aria-label="Filter Status"]')
}

async function setStatusFilter(page: Page, values: string[]): Promise<void> {
    const filterResponsePromise = page.waitForResponse(
        (resp) =>
            resp.url().includes('/screen-test/test-results') &&
            resp.url().includes('filter_host_status') &&
            resp.status() === 200
    )

    await statusFilterButton(page).click()

    await expect
        .poll(() =>
            page.evaluate(() => {
                const button = document.querySelector(
                    'nve-icon-button[aria-label="Filter Status"]'
                )
                const popover = button
                    ? Reflect.get(button, 'popoverTargetElement')
                    : null
                return (
                    popover instanceof Element &&
                    popover.matches(':popover-open')
                )
            })
        )
        .toBe(true)

    // force: true bypasses actionability checks - the <select> inside
    // an nve-dropdown popover isn't reliably detected as "visible" by
    // Playwright in headless Chromium despite the popover being open.
    await page.locator('select[multiple]').selectOption(values, {
        force: true,
    })
    await filterResponsePromise
    await page.waitForLoadState('networkidle')
}

test.describe('Screen Test Results Page', () => {
    test('page renders with expected structure and default data', async ({
        page,
    }) => {
        await page.goto('/screen-test/test-results')
        await expectPageHeader(page)

        await test.step('heading shows page title', async () => {
            await expect
                .soft(page.getByRole('heading', { level: 1 }))
                .toContainText('Test Results')
        })

        const table = await expectTable(page)

        await test.step('table has correct column headers', async () => {
            const header = table.locator('nve-grid-header')
            await expect
                .soft(header.getByText('Timestamp', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Hostname', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Phase Name', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Test Name', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Status', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Screen Test Run', { exact: true }))
                .toBeVisible()
            await expect
                .soft(header.getByText('Tags', { exact: true }))
                .toBeVisible()
        })

        await test.step('no default filters applied, all data shown', async () => {
            await expectTableFooterCount(page, {
                count: TOTAL_ALL_DATA,
            })
            // No filter tags on default load — no hidden time bound is applied.
            // All data (recent + old) is returned, paginated.
            const filterTags = page.locator('nve-tag[closable]')
            await expect(filterTags).toHaveCount(0)
        })

        await test.step('status badges are rendered', async () => {
            const statusBadges = table.locator('nve-badge')
            const badgeCount = await statusBadges.count()
            expect.soft(badgeCount).toBeGreaterThan(0)
            await expect
                .soft(table.getByText('FAILED', { exact: true }).first())
                .toBeVisible()
        })

        await test.step('hostname inline filter button is visible', async () => {
            const firstRow = table.locator('nve-grid-row').first()
            await expect.soft(firstRow).toBeVisible()
            // nth(2): index 0 = multiselect checkbox, 1 = timestamp, 2 = hostname
            const hostnameCell = firstRow.locator('nve-grid-cell').nth(2)
            const filterButton = hostnameCell.locator(
                'nve-icon-button[icon-name="filter-stroke"]'
            )
            await expect.soft(filterButton).toBeVisible()
        })

        await test.step('old data (100 days ago) is included when no time filter', async () => {
            const oldHostRow = table
                .locator('nve-grid-row')
                .filter({ hasText: 'old-node-' })
            await expect.soft(oldHostRow).toHaveCount(2, { timeout: 2000 })
        })
    })

    test('status filter shows all entries when set to All', async ({
        page,
    }) => {
        await page.goto('/screen-test/test-results?filter_host_status=ALL')
        await expectPageHeader(page)
        await expectTable(page)
        await expectTableFooterCount(page, {
            count: TOTAL_ALL_DATA,
        })
    })

    test('status filter can filter to FAILED only', async ({ page }) => {
        // Without a time filter: all FAILED nodes (recent + old) are returned.
        await page.goto('/screen-test/test-results?filter_host_status=FAILED')
        await expectPageHeader(page)
        await expectTable(page)
        await expectTableFooterCount(page, { count: TOTAL_ALL_FAILED })

        // With a 7d time filter: only recent FAILED nodes are returned.
        await page.goto(
            '/screen-test/test-results?filter_host_status=FAILED&filter_test_timestamp=7d'
        )
        await expectTableFooterCount(page, { count: TOTAL_FAILED_ONLY })
        await expectActiveFilterTag(page, {
            columnHeader: 'Status',
            filterValue: 'FAILED',
        })
    })

    test('status filter can filter to ERRORED only', async ({ page }) => {
        await page.goto('/screen-test/test-results?filter_host_status=ERRORED')
        await expectPageHeader(page)
        await expectTable(page)
        await expectTableFooterCount(page, { count: TOTAL_ERRORED_ONLY })
        await expectActiveFilterTag(page, {
            columnHeader: 'Status',
            filterValue: 'ERRORED',
        })
    })

    test('hostname filter works with partial match', async ({ page }) => {
        await page.goto('/screen-test/test-results?filter_hostname=node-00')
        await expectPageHeader(page)
        const table = await expectTable(page)

        // Verify filtered results contain the hostname pattern.
        // Use filter({ hasText }) instead of iterating cells by index,
        // which is fragile when multiselect adds extra grid rows.
        const matchingRows = table
            .locator('nve-grid-row')
            .filter({ hasText: 'node-00' })
        const count = await matchingRows.count()
        expect(count).toBeGreaterThan(0)
    })

    test('test name and hostname filters isolate one test on one node', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_name=GPU_health&filter_hostname=node-001'
        )
        await expectPageHeader(page)
        const table = await expectTable(page)

        await expectTableFooterCount(page, { count: 1 })
        const resultRow = table
            .locator('nve-grid-row')
            .filter({ hasText: 'node-001' })
        await expect.soft(resultRow).toContainText('gpu_health_check')
        await expectActiveFilterTag(page, {
            columnHeader: 'Test Name',
            filterValue: 'GPU_health',
        })
        await expectActiveFilterTag(page, {
            columnHeader: 'Hostname',
            filterValue: 'node-001',
        })
    })

    test('empty state shows when no results match filters', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_hostname=nonexistent-host-xyz'
        )
        await expectPageHeader(page)
        await expectTableFooterCount(page, { count: 0 })
    })

    test('7d quick filter via URL shows only recent data', async ({ page }) => {
        await page.goto('/screen-test/test-results?filter_test_timestamp=7d')
        await expectPageHeader(page)
        await expectTable(page)
        await expectTableFooterCount(page, {
            count: TOTAL_RECENT_ALL_STATUSES,
        })
    })

    test('multi-select status filter updates results on selection change', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_host_status=FAILED&filter_test_timestamp=7d'
        )
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('starts with FAILED only', async () => {
            await expectTableFooterCount(page, { count: TOTAL_FAILED_ONLY })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
        })

        await test.step('open status filter and add ERRORED via multi-select', async () => {
            const filterButton = page.locator(
                'nve-icon-button[aria-label="Filter Status"]'
            )
            await filterButton.click()

            const multiSelect = page.locator('select[multiple]')
            // force: true bypasses actionability checks - the <select> inside
            // an nve-dropdown popover isn't reliably detected as "visible" by
            // Playwright in headless Chromium despite the popover being open.
            await multiSelect.selectOption(['FAILED', 'ERRORED'], {
                force: true,
            })
            await page.waitForLoadState('networkidle')
        })

        await test.step('table shows FAILED + ERRORED results with individual tags', async () => {
            await expectTableFooterCount(page, {
                count: TOTAL_FAILED_ONLY + TOTAL_ERRORED_ONLY,
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
        })
    })

    test('status filter popover remains usable after repeated morph updates', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_host_status=FAILED&filter_test_timestamp=7d'
        )
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('starts with FAILED only', async () => {
            await expectTableFooterCount(page, { count: TOTAL_FAILED_ONLY })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
        })

        await test.step('reopen after first morph and add ERRORED', async () => {
            await setStatusFilter(page, ['FAILED', 'ERRORED'])

            await expectTableFooterCount(page, {
                count: TOTAL_FAILED_ONLY + TOTAL_ERRORED_ONLY,
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
        })

        await test.step('reopen after second morph and switch to ERRORED only', async () => {
            await setStatusFilter(page, ['ERRORED'])

            const failedTag = page
                .locator('nve-tag[closable]')
                .filter({ hasText: 'Status: FAILED' })
            await expect(failedTag).toHaveCount(0)
            await expectTableFooterCount(page, {
                count: TOTAL_ERRORED_ONLY,
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
        })

        await test.step('reopen after third morph and restore FAILED + ERRORED', async () => {
            await setStatusFilter(page, ['FAILED', 'ERRORED'])

            await expectTableFooterCount(page, {
                count: TOTAL_FAILED_ONLY + TOTAL_ERRORED_ONLY,
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
        })
    })

    test('closing individual multi-select tag removes only that value', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_host_status=FAILED,ERRORED&filter_test_timestamp=7d'
        )
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('two individual status tags are visible', async () => {
            await expectTableFooterCount(page, {
                count: TOTAL_FAILED_ONLY + TOTAL_ERRORED_ONLY,
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
        })

        await test.step('close the FAILED tag', async () => {
            const failedTag = page
                .locator('nve-tag[closable]')
                .filter({ hasText: 'Status: FAILED' })
            await failedTag.evaluate((el: HTMLElement) =>
                el.dispatchEvent(new Event('close', { bubbles: true }))
            )
            await page.waitForLoadState('networkidle')
        })

        await test.step('only ERRORED remains, FAILED tag is gone', async () => {
            const failedTag = page
                .locator('nve-tag[closable]')
                .filter({ hasText: 'Status: FAILED' })
            await expect(failedTag).toHaveCount(0)
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'ERRORED',
            })
            await expectTableFooterCount(page, {
                count: TOTAL_ERRORED_ONLY,
            })
        })
    })

    test('closing last multi-select tag shows all results', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_host_status=FAILED&filter_test_timestamp=7d'
        )
        await expectPageHeader(page)
        await expectTable(page)

        await test.step('single status tag visible', async () => {
            await expectTableFooterCount(page, { count: TOTAL_FAILED_ONLY })
            await expectActiveFilterTag(page, {
                columnHeader: 'Status',
                filterValue: 'FAILED',
            })
        })

        await test.step('close the FAILED tag', async () => {
            const statusTag = page
                .locator('nve-tag[closable]')
                .filter({ hasText: 'Status: FAILED' })
            await statusTag.evaluate((el: HTMLElement) =>
                el.dispatchEvent(new Event('close', { bubbles: true }))
            )
            await page.waitForLoadState('networkidle')
        })

        await test.step('no status tags and all results shown', async () => {
            const statusTag = page
                .locator('nve-tag[closable]')
                .filter({ hasText: 'Status:' })
            await expect(statusTag).toHaveCount(0)
            await expectTableFooterCount(page, {
                count: TOTAL_RECENT_ALL_STATUSES,
            })
        })
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/screen-test/test-results')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })

    // === Override Classification Tests ===
    // These tests use the classify-* seeded data (3 results: 1 transient, 1 FP, 1 unclassified)

    test('override column shows badges for classified results', async ({
        page,
    }) => {
        await page.goto('/screen-test/test-results?filter_test_timestamp=7d')
        await expectPageHeader(page)
        const table = await expectTable(page)

        await test.step('overridden badge is visible for classified rows', async () => {
            const overriddenBadges = table.locator(
                'nve-badge:has-text("Overridden")'
            )
            // At least 2 classified results (transient + FP from seed; may be more
            // if the classify e2e test ran first in a parallel worker)
            const badgeCount = await overriddenBadges.count()
            expect(badgeCount).toBeGreaterThanOrEqual(2)
        })

        await test.step('transient result stays FAILED with overridden badge', async () => {
            const transientRow = table
                .locator('nve-grid-row')
                .filter({ hasText: 'ovr-host-alpha' })
            await expect(transientRow).toBeVisible()
            await expect(
                transientRow.locator('nve-badge:has-text("FAILED")')
            ).toBeVisible()
            await expect(
                transientRow.locator('nve-badge:has-text("Overridden")')
            ).toBeVisible()
        })

        await test.step('false positive result shows PASSED with overridden badge', async () => {
            const fpRow = table
                .locator('nve-grid-row')
                .filter({ hasText: 'ovr-host-beta' })
            await expect(fpRow).toBeVisible()
            await expect(
                fpRow.locator('nve-badge:has-text("PASSED")')
            ).toBeVisible()
            await expect(
                fpRow.locator('nve-badge:has-text("Overridden")')
            ).toBeVisible()
        })

        await test.step('unclassified result has no overridden badge', async () => {
            const unclassifiedRow = table
                .locator('nve-grid-row')
                .filter({ hasText: 'ovr-host-gamma' })
            await expect(unclassifiedRow).toBeVisible()
            await expect(
                unclassifiedRow.locator('nve-badge:has-text("FAILED")')
            ).toBeVisible()
            await expect(
                unclassifiedRow.locator('nve-badge:has-text("Overridden")')
            ).toHaveCount(0)
        })
    })

    test('multiselect checkboxes are visible on rows', async ({ page }) => {
        await page.goto('/screen-test/test-results?filter_test_timestamp=7d')
        await expectPageHeader(page)
        const table = await expectTable(page)

        const checkboxes = table.locator(
            'input[data-role="multiselect-checkbox"]'
        )
        const count = await checkboxes.count()
        expect(count).toBeGreaterThan(0)
    })

    test('bulk action bar appears when rows are selected', async ({ page }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-gamma'
        )
        await expectPageHeader(page)
        const table = await expectTable(page)

        await test.step('select a checkbox', async () => {
            const checkbox = table
                .locator('input[data-role="multiselect-checkbox"]')
                .first()
            await checkbox.check()
        })

        await test.step('bulk action bar is visible with both buttons', async () => {
            const bulkBar = page.locator(
                '#bulk-actions-wrapper-screentest-test-results-table'
            )
            await expect(bulkBar).toBeVisible()
            await expect(
                bulkBar.getByText('Mark Transient', { exact: true })
            ).toBeVisible()
            await expect(
                bulkBar.getByText('Mark False Positive', { exact: true })
            ).toBeVisible()
        })
    })

    test('classify modal opens with correct preset for transient', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-gamma'
        )
        const table = await expectTable(page)

        // Select the unclassified row
        const checkbox = table
            .locator('input[data-role="multiselect-checkbox"]')
            .first()
        await checkbox.check()

        // Click Mark Transient
        const bulkBar = page.locator(
            '#bulk-actions-wrapper-screentest-test-results-table'
        )
        await bulkBar.getByText('Mark Transient', { exact: true }).click()

        await test.step('modal opens with correct title and preset', async () => {
            const dialog = page.locator('nve-dialog')
            await expect(dialog).toBeVisible()
            await expect(
                dialog.getByText('Classify 1 Test Result')
            ).toBeVisible()

            // Category should be pre-selected to Transient Failure
            const select = dialog.locator('select[name="override_category"]')
            await expect(select).toHaveValue('transient_failure')

            // Hint should say status stays FAILED
            const hint = dialog.locator('#classify-status-hint')
            await expect(hint).toContainText('Status stays FAILED')
        })

        await test.step('hint changes when switching to error category', async () => {
            const select = page.locator('select[name="override_category"]')
            await select.selectOption('infrastructure_error', {
                force: true,
            })

            const hint = page.locator('#classify-status-hint')
            await expect(hint).toContainText(
                'Status will change from FAILED to PASSED'
            )
        })

        await test.step('hint reverts when switching back to transient', async () => {
            const select = page.locator('select[name="override_category"]')
            await select.selectOption('transient_failure', { force: true })

            const hint = page.locator('#classify-status-hint')
            await expect(hint).toContainText('Status stays FAILED')
        })

        // Cancel the modal (don't actually apply — preserve test data)
        await page.locator('nve-dialog nve-button:has-text("Cancel")').click()
    })

    test('classify modal shows optional operator_category picker', async ({
        page,
    }, testInfo) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-gamma'
        )
        const table = await expectTable(page)

        const checkbox = table
            .locator('input[data-role="multiselect-checkbox"]')
            .first()
        await checkbox.check()

        const bulkBar = page.locator(
            '#bulk-actions-wrapper-screentest-test-results-table'
        )
        await bulkBar.getByText('Mark Transient', { exact: true }).click()

        const dialog = page.locator('nve-dialog')
        await expect(dialog).toBeVisible()

        await test.step('operator_category picker is optional and offers the 7-value taxonomy', async () => {
            const select = dialog.getByTestId('operator-category-select')
            await expect.soft(select).toHaveValue('')
            await expect.soft(select).not.toHaveAttribute('required')
            await expect
                .soft(select.locator('option'))
                .toHaveText([
                    '— No correction —',
                    'GPU',
                    'Network',
                    'Memory',
                    'Health',
                    'Infrastructure',
                    'Software',
                    'Unknown',
                ])
        })

        await takeScreenshot(page, testInfo)

        // Cancel — don't apply, preserve test data.
        await page.locator('nve-dialog nve-button:has-text("Cancel")').click()
    })

    test('classify API applies override with operator_category via modal and reloads', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-gamma'
        )
        const table = await expectTable(page)

        // Verify unclassified row is FAILED
        const row = table
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-gamma' })
        await expect(row.locator('nve-badge:has-text("FAILED")')).toBeVisible()

        // Select and classify
        const checkbox = table
            .locator('input[data-role="multiselect-checkbox"]')
            .first()
        await checkbox.check()

        const bulkBar = page.locator(
            '#bulk-actions-wrapper-screentest-test-results-table'
        )
        await bulkBar.getByText('Mark Transient', { exact: true }).click()

        const dialog = page.locator('nve-dialog')
        await test.step('classify with an operator_category and apply', async () => {
            await dialog
                .locator('textarea[name="override_reason"]')
                .fill('Playwright test classification')
            await dialog
                .getByTestId('operator-category-select')
                .selectOption('GPU', { force: true })
            await dialog.locator('nve-button:has-text("Apply")').click()
        })

        // Wait for reload
        await page.waitForLoadState('networkidle')

        // After reload: row should still be FAILED (transient) but now overridden
        const tableAfter = await expectTable(page)
        const rowAfter = tableAfter
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-gamma' })
        await expect(rowAfter).toBeVisible()
        await expect(
            rowAfter.locator('nve-badge:has-text("FAILED")')
        ).toBeVisible()
        await expect(
            rowAfter.locator('nve-badge:has-text("Overridden")')
        ).toBeVisible()

        // Bulk action bar stays in DOM but is hidden via fade-hidden (opacity:0).
        // Playwright considers opacity:0 as "visible", so check the class instead.
        const bulkBarAfter = page.locator(
            '#bulk-actions-wrapper-screentest-test-results-table'
        )
        await expect(bulkBarAfter).toHaveClass(/fade-hidden/)
    })

    test('mixed selection opens classify modal with eligibility breakdown banner', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-%5Bbg%5D'
        )
        await expectPageHeader(page)
        const table = await expectTable(page)

        const failedRow = table
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-gamma' })
        const passedRow = table
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-beta' })
        const transientBtn = page.locator(
            '#bulk-action-screentest-test-results-table-mark-transient'
        )

        await failedRow
            .locator('input[data-role="multiselect-checkbox"]')
            .check()
        await passedRow
            .locator('input[data-role="multiselect-checkbox"]')
            .check()

        await transientBtn.click()

        const dialog = page
            .locator('nve-dialog')
            .filter({ hasText: 'Classify' })
        await expect(dialog).toContainText(
            '1 of 2 selected rows will be classified'
        )
        await expect(dialog).toContainText('1 skipped (not FAILED)')

        await dialog.locator('nve-button', { hasText: 'Cancel' }).click()
    })

    test('all-non-FAILED selection opens info modal and skips classify modal', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-beta'
        )
        await expectPageHeader(page)
        const table = await expectTable(page)

        const passedRow = table.locator('nve-grid-row').first()
        await expect(passedRow).toContainText('ovr-host-beta')
        const passedCheckbox = passedRow.locator(
            'input[data-role="multiselect-checkbox"]'
        )
        const transientBtn = page.locator(
            '#bulk-action-screentest-test-results-table-mark-transient'
        )

        await passedCheckbox.check()
        await transientBtn.click()

        const dialog = page
            .locator('nve-dialog')
            .filter({ hasText: 'No FAILED rows selected' })
        await expect(dialog).toContainText(
            'Classification applies to FAILED rows only'
        )
        await expect(
            dialog.locator('nve-button', { hasText: 'Apply' })
        ).toHaveCount(0)
    })

    test('off-screen selections appear in the modal breakdown (cross-page parity)', async ({
        page,
    }) => {
        await page.goto(
            '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-%5Bbg%5D'
        )
        await expectPageHeader(page)
        let table = await expectTable(page)

        const failedRow = table
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-gamma' })
        const passedRow = table
            .locator('nve-grid-row')
            .filter({ hasText: 'ovr-host-beta' })
        const transientBtn = page.locator(
            '#bulk-action-screentest-test-results-table-mark-transient'
        )

        await test.step('select FAILED + PASSED while both visible', async () => {
            await failedRow
                .locator('input[data-role="multiselect-checkbox"]')
                .check()
            await passedRow
                .locator('input[data-role="multiselect-checkbox"]')
                .check()
        })

        await test.step('narrow filter so PASSED row leaves the DOM; off-screen selection persists in sessionStorage', async () => {
            await page.goto(
                '/screen-test/test-results?filter_test_timestamp=7d&filter_hostname=ovr-host-gamma'
            )
            await expectPageHeader(page)
            table = await expectTable(page)
            await expect(
                table
                    .locator('nve-grid-row')
                    .filter({ hasText: 'ovr-host-beta' })
            ).toHaveCount(0)
        })

        await test.step('click Mark Transient; modal lists the off-screen non-FAILED row in the skipped breakdown', async () => {
            await transientBtn.click()
            const dialog = page
                .locator('nve-dialog')
                .filter({ hasText: 'Classify' })
            await expect(dialog).toContainText(
                '1 of 2 selected rows will be classified'
            )
            await expect(dialog).toContainText('1 skipped (not FAILED)')
            await dialog.locator('nve-button', { hasText: 'Cancel' }).click()
        })
    })
})
