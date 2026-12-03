// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    test,
    expect,
    takeScreenshot,
    withRole,
    withSiteAdmin,
} from '@/utils/fixtures'
import {
    expectTablePagination,
    expectPageHeader,
    expectTable,
    expectTableFooterCount,
    expectActiveFilterTag,
    expectValidTimeRenderer,
    expectRowAction,
    expectDialog,
    expectTableMultiselectEnabled,
    expectBulkActionsToolbar,
    expectBulkActionButton,
    expectSelectedRowCount,
    bulkActionButton,
} from '@/utils/assertions'

const temporalWorkflowRunsTableId = 'temporal-workflow-runs-table'

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTablePagination(page, { hidden: true })
    await takeScreenshot(page, testInfo)
})

test('table shows seeded temporal workflow runs', async ({ page }) => {
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const rows = table.locator('nve-grid-row[data-row-index]')
    await expect(rows).toHaveCount(3)

    await expectTableFooterCount(page, { count: 3 })
})

test('site admin workflow id links to temporal ui', async ({ page }) => {
    await withSiteAdmin(page)
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const link = table.locator('a[nve-text="link truncate"]').first()
    await expect(link).toBeVisible()

    const href = await link.getAttribute('href')
    expect(href).toContain('workflows/')
    expect(href).toContain('/history')
})

test('site admin temporal row action opens in new tab', async ({ page }) => {
    await withSiteAdmin(page)
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table.locator('nve-grid-row[data-row-index]').first()
    await expect(row).toBeVisible()

    const temporalBtn = await expectRowAction(row, {
        action: 'Open in Temporal',
    })
    const temporalLink = temporalBtn.locator('a[slot="anchor"]')
    await expect(temporalLink).toHaveAttribute('target', '_blank')
    await expect(temporalLink).toHaveAttribute('href', /\/workflows\//)
})

test('filter by status', async ({ page }) => {
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const filterButton = table.locator(
        'nve-icon-button#filter-button-temporal-workflow-runs-table-status'
    )
    await expect(filterButton).toBeVisible()
    await filterButton.click({ force: true })

    const option = page.locator('nve-menu-item', { hasText: 'Running' })
    await expect(option).toBeVisible()
    await option.click()

    const filteredRows = table.locator('nve-grid-row[data-row-index]')
    await expect(filteredRows).toHaveCount(1)
    await expect(filteredRows.first()).toContainText('ti-screen-test-orch-001')

    await expectActiveFilterTag(page, {
        columnHeader: 'Status',
        filterValue: 'Running',
    })
})

test('started_at displays valid timestamps', async ({ page }) => {
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const timeRenderers = table.locator(
        'nve-grid-cell[data-col-id="started_at"] time-renderer'
    )
    const count = await timeRenderers.count()
    expect(count).toBeGreaterThan(0)

    for (let i = 0; i < count; i++) {
        await expectValidTimeRenderer(timeRenderers.nth(i))
    }
})

test('indexing error icon visible for failed run', async ({ page }) => {
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const errorRow = table
        .locator('nve-grid-row[data-row-index]')
        .filter({ hasText: 'ti-screen-test-phase-003' })
    await expect(errorRow).toBeVisible()

    const errorIcon = errorRow.locator(
        'nve-grid-cell[data-col-id="indexing_error"] nve-icon[name="exclamation-triangle"]'
    )
    await expect(errorIcon).toBeVisible()
})

test('bulk reindex uses the shared bulk operation start flow without reason', async ({
    page,
}) => {
    let startPayload: Record<string, unknown> | undefined

    await page.route(
        '**/api/v1/temporal-indexer/bulk_reindex',
        async function fulfillBulkReindexStart(route) {
            expect(route.request().method()).toBe('POST')
            startPayload = route.request().postDataJSON() as Record<
                string,
                unknown
            >
            await route.fulfill({
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify({
                    workflow_id: 'ui-test-temporal-bulk-reindex',
                }),
            })
        }
    )
    await page.route(
        '**/api/v1/temporal-indexer/bulk_reindex/ui-test-temporal-bulk-reindex',
        async function fulfillBulkReindexProgress(route) {
            await route.fulfill({
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify({
                    total_count: 1,
                    success_count: 1,
                    failed_count: 0,
                    completed: true,
                }),
            })
        }
    )

    await page.goto('/temporal-indexer/workflow_runs')
    const table = await expectTable(page)
    await expectSelectedRowCount(page, {
        tableId: temporalWorkflowRunsTableId,
        count: 0,
    })
    await table
        .getByRole('checkbox', {
            name: 'Select ti-run-id-001/ti-screen-test-orch-001',
        })
        .check()
    await expectSelectedRowCount(page, {
        tableId: temporalWorkflowRunsTableId,
        count: 1,
    })
    await bulkActionButton(page, temporalWorkflowRunsTableId, 'reindex').click()

    const dialog = await expectDialog(page, { header: 'Reindex Workflows' })
    await dialog.locator('nve-button', { hasText: 'Reindex' }).last().click()

    const progressModal = page.locator('#bulk-progress-modal')
    await expect(progressModal.locator('[data-progress-title]')).toHaveText(
        'Bulk Reindex Complete'
    )
    await expect(progressModal.locator('[data-results-text]')).toContainText(
        'Total: 1'
    )
    expect(startPayload).toEqual({
        workflows: [
            {
                workflow_id: 'ti-screen-test-orch-001',
                run_id: 'ti-run-id-001',
            },
        ],
    })
    expect(startPayload).not.toHaveProperty('reason')
    await expectSelectedRowCount(page, {
        tableId: temporalWorkflowRunsTableId,
        count: 0,
    })
    await progressModal.locator('nve-button', { hasText: 'Close' }).click()
})

test('maintainer role can perform reindex bulk action', async ({ page }) => {
    await withRole(page, 'maintainer')
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectBulkActionButton(page, {
        tableId: temporalWorkflowRunsTableId,
        actionId: 'reindex',
        state: 'visible',
    })
})

test('operator role has no multiselect column and no bulk actions', async ({
    page,
}) => {
    await withRole(page, 'operator')
    await page.goto('/temporal-indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectTableMultiselectEnabled(page, { enabled: false })
    await expectBulkActionsToolbar(page, {
        tableId: temporalWorkflowRunsTableId,
        present: false,
    })
})
