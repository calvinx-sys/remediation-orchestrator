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
    expectRowAction,
    expectDialog,
    expectTableMultiselectEnabled,
    expectBulkActionsToolbar,
    expectBulkActionButton,
    expectSelectedRowCount,
    bulkActionButton,
} from '@/utils/assertions'

const workflowRunsTableId = 'workflow-runs-table'

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTablePagination(page, { hidden: true })
    await takeScreenshot(page, testInfo)
})

test('site admin workflow runs temporal overflow action opens in new tab', async ({
    page,
}) => {
    await withSiteAdmin(page)
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table.locator('nve-grid-row[data-row-index]').first()
    await expect(row).toBeVisible()

    const temporalBtn = await expectRowAction(row, {
        action: 'Open in Temporal',
    })
    const temporalLink = temporalBtn.locator('a[slot="anchor"]')
    await expect(temporalLink).toHaveAttribute('target', '_blank')
    await expect(temporalLink).toHaveAttribute(
        'href',
        /\/workflows\/iw-workflow-id\/iw-run-id\/history/
    )
})

test('created by column shows created_by value when enabled', async ({
    page,
}) => {
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const rows = table.locator('nve-grid-row[data-row-index]')
    await expect(rows).toHaveCount(1)

    // force: true bypasses the nve-grid overlay that intercepts pointer events on the dropdown.
    await page.locator('#columns-button-workflow-runs-table').click()
    await page.locator('[data-col-toggle="created_by"]').click({ force: true })
    await page.keyboard.press('Escape')

    await expect(
        table.locator('nve-grid-header').getByText('Created By')
    ).toBeVisible()
    await expect(rows.first()).toContainText('testuser@nvidia.com')
})

test('script tags visible', async ({ page }) => {
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const rows = table.locator('nve-grid-row[data-row-index]')
    await expect(rows).toHaveCount(1)

    await expect(rows.first()).toContainText('test_script_tag')
})

test('filter workflow runs by latest function name', async ({ page }) => {
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)

    const table = await expectTable(page)
    const rows = table.locator('nve-grid-row[data-row-index]')
    await expect(rows).toHaveCount(1)

    const activeFilters = page.getByLabel('Active filters')
    await expect(activeFilters.getByText('No filters applied')).toBeVisible()

    await page.goto('/indexer/workflow_runs?filter_latest_function=get_node')
    await expectPageHeader(page)
    await expect(activeFilters.getByText('get_node')).toBeVisible()

    // verify the table has the expected number of rows
    await expect(rows).toHaveCount(1)
    await expect(rows.first()).toContainText('get_node')

    // remove the filter tag via the close button
    const filterTag = activeFilters.locator('nve-tag', { hasText: 'get_node' })
    await filterTag.getByLabel('close').click()
    await expect(activeFilters.getByText('get_node')).toBeHidden()

    // click the latest function filter button
    const filterButton = table.locator(
        'nve-icon-button#filter-button-workflow-runs-table-latest_function'
    )
    await filterButton.click()

    // verify the dropdown is open
    const dropdown = page.locator(
        '#filter-dropdown-workflow-runs-table-latest_function'
    )
    await expect(dropdown).not.toHaveCSS('opacity', '0')

    // filter by nonexistent function name, expect no rows
    await dropdown.getByPlaceholder('Filter ...').fill('nonexistent_function')
    await page.keyboard.press('Enter')

    await expect(activeFilters.getByText('nonexistent_function')).toBeVisible()
    await expect(rows).toHaveCount(0)
})

test('bulk actions use the shared bulk operation start flow', async ({
    page,
}) => {
    // 4 sequential operations each take ~4-5s; bump timeout to avoid flakiness.
    test.setTimeout(30_000)

    const operations = [
        {
            id: 'restart',
            apiPath: '/api/v1/script/bulk_restart_workflow',
            modalTitle: 'Restart Workflows',
            confirmLabel: 'Restart',
            progressCompleteTitle: 'Bulk Restart Complete',
            workflowID: 'ui-test-bulk-restart',
            pagePath: '/indexer/workflow_runs',
        },
        {
            id: 'cancel',
            apiPath: '/api/v1/script/bulk_cancel_workflow',
            modalTitle: 'Cancel Workflows',
            confirmLabel: 'Confirm',
            progressCompleteTitle: 'Bulk Cancel Complete',
            workflowID: 'ui-test-bulk-cancel',
            pagePath: '/indexer/workflow_runs',
        },
        {
            id: 'terminate',
            apiPath: '/api/v1/script/bulk_terminate_workflow',
            modalTitle: 'Terminate Workflows',
            confirmLabel: 'Terminate',
            progressCompleteTitle: 'Bulk Terminate Complete',
            workflowID: 'ui-test-bulk-terminate',
            pagePath: '/indexer/workflow_runs',
        },
        {
            id: 'reindex',
            apiPath: '/api/v1/indexer/bulk_reindex',
            modalTitle: 'Reindex Workflows',
            confirmLabel: 'Reindex',
            progressCompleteTitle: 'Bulk Reindex Complete',
            workflowID: 'ui-test-bulk-reindex',
            pagePath: '/indexer/workflow_runs',
        },
    ]

    for (const operation of operations) {
        await test.step(`bulk ${operation.id} uses shared start flow`, async function runBulkOperationStep() {
            let startPayload: Record<string, unknown> | undefined
            const reason = `UI test: ${operation.id} workflows`

            await page.route(
                `**${operation.apiPath}`,
                async function fulfillBulkOperationStart(route) {
                    expect(route.request().method()).toBe('POST')
                    startPayload = route.request().postDataJSON() as Record<
                        string,
                        unknown
                    >
                    await route.fulfill({
                        status: 200,
                        contentType: 'application/json',
                        body: JSON.stringify({
                            workflow_id: operation.workflowID,
                        }),
                    })
                }
            )
            await page.route(
                `**${operation.apiPath}/${operation.workflowID}`,
                async function fulfillBulkOperationProgress(route) {
                    expect(route.request().method()).toBe('GET')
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

            await page.goto(operation.pagePath)
            const table = await expectTable(page)
            await expectSelectedRowCount(page, {
                tableId: workflowRunsTableId,
                count: 0,
                ignoreStep: true,
            })
            await table
                .getByRole('checkbox', {
                    name: 'Select iw-run-id/iw-workflow-id',
                })
                .check()
            await expectSelectedRowCount(page, {
                tableId: workflowRunsTableId,
                count: 1,
                ignoreStep: true,
            })
            await bulkActionButton(
                page,
                workflowRunsTableId,
                operation.id
            ).click()

            const dialog = await expectDialog(page, {
                header: operation.modalTitle,
            })
            await dialog.locator('textarea[name="reason"]').fill(reason)
            await dialog
                .locator('nve-button', { hasText: operation.confirmLabel })
                .last()
                .click()

            const progressModal = page.locator('#bulk-progress-modal')
            await expect(
                progressModal.locator('[data-progress-title]')
            ).toHaveText(operation.progressCompleteTitle)
            await expect(
                progressModal.locator('[data-results-text]')
            ).toContainText('Total: 1')
            expect(startPayload).toEqual({
                workflows: [
                    { workflow_id: 'iw-workflow-id', run_id: 'iw-run-id' },
                ],
                reason,
            })
            await expectSelectedRowCount(page, {
                tableId: workflowRunsTableId,
                count: 0,
                ignoreStep: true,
            })
            await progressModal
                .locator('nve-button', { hasText: 'Close' })
                .click()
        })
    }
})

test('viewer role has no multiselect column and no bulk actions', async ({
    page,
}) => {
    await withRole(page, 'viewer')
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectTableMultiselectEnabled(page, { enabled: false })
    await expectBulkActionsToolbar(page, {
        tableId: workflowRunsTableId,
        present: false,
    })
})

test('operator role sees multiselect column but cannot reindex workflows', async ({
    page,
}) => {
    await withRole(page, 'operator')
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectTableMultiselectEnabled(page, { enabled: true })

    await test.step('restart and cancel actions are available', async () => {
        await expectBulkActionButton(page, {
            tableId: workflowRunsTableId,
            actionId: 'restart',
            state: 'visible',
            ignoreStep: true,
        })
        await expectBulkActionButton(page, {
            tableId: workflowRunsTableId,
            actionId: 'cancel',
            state: 'visible',
            ignoreStep: true,
        })
    })

    await test.step('reindex and skip indexing actions are not available', async () => {
        await expectBulkActionButton(page, {
            tableId: workflowRunsTableId,
            actionId: 'reindex',
            state: 'hidden',
            ignoreStep: true,
        })
        await expectBulkActionButton(page, {
            tableId: workflowRunsTableId,
            actionId: 'skip',
            state: 'hidden',
            ignoreStep: true,
        })
    })
})

test('maintainer role can perform indexing bulk actions', async ({ page }) => {
    await withRole(page, 'maintainer')
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectTableMultiselectEnabled(page, { enabled: true })

    for (const action of ['reindex', 'skip'] as const) {
        await expectBulkActionButton(page, {
            tableId: workflowRunsTableId,
            actionId: action,
            state: 'visible',
            ignoreStep: true,
        })
    }
})

test('admin role can perform terminate bulk action', async ({ page }) => {
    await withRole(page, 'admin')
    await page.goto('/indexer/workflow_runs')
    await expectPageHeader(page)
    await expectTable(page)

    await expectBulkActionButton(page, {
        tableId: workflowRunsTableId,
        actionId: 'terminate',
        state: 'visible',
    })
})
