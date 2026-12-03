// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    test,
    expect,
    takeScreenshot,
    withRole,
    withUserEmail,
    type TestRole,
} from '@/utils/fixtures'
import type { Locator, Page, Response } from '@playwright/test'
import {
    expectActiveFilterTag,
    expectBulkActionsToolbar,
    expectDialog,
    expectPageHeader,
    expectTable,
    expectTableFooterCount,
    expectTableMultiselectEnabled,
    getTableCellText,
} from '@/utils/assertions'

const slurmNodesTableId = 'slurm-nodes'

// Deterministic node counts from slurm-nodes.spec.ts.go via slurm.PrepopulateDB()
// See slurm_seed.go for the seeding logic
const TOTAL_NODES = 100
const NON_CPU_NODE_COUNT = 60

function requiredTestData(
    testData: Record<string, string>,
    key: string
): string {
    const value = testData[key]
    expect(
        value,
        `${key} must be seeded by slurm-nodes.spec.ts.go`
    ).toBeTruthy()
    return value
}

async function selectSlurmNodeForBulkAction({
    page,
    nodeID,
    clusterID,
    filterURL,
}: {
    page: Page
    nodeID: string
    clusterID: string
    filterURL?: string
}): Promise<void> {
    await page.goto(
        filterURL ??
            `/slurm/nodes?filter_node_id_text=${encodeURIComponent(nodeID)}`
    )
    const table = await expectTable(page)
    const checkbox = table.getByRole('checkbox', {
        name: `Select ${clusterID}/${nodeID}`,
    })
    await expect(checkbox).toBeVisible()
    await checkbox.check()
}

async function expectBulkProgressComplete(
    page: Page,
    title: string
): Promise<Locator> {
    const progressModal = page.locator('#bulk-progress-modal')
    await expect(progressModal.locator('[data-progress-title]')).toHaveText(
        title
    )
    await expect(progressModal.locator('[data-results-text]')).toContainText(
        'Total: 1'
    )
    return progressModal
}

async function submitSlurmBulkAction({
    page,
    operation,
    modalTitle,
    confirmLabel,
    progressCompleteTitle,
}: {
    page: Page
    operation: 'cancel' | 'restart'
    modalTitle: string
    confirmLabel: string
    progressCompleteTitle: string
}): Promise<void> {
    await page.locator(`#bulk-action-slurm-nodes-${operation}`).click()

    const confirmationDialog = await expectDialog(page, {
        header: modalTitle,
        ignoreStep: true,
    })
    await confirmationDialog
        .locator('textarea[name="reason"]')
        .fill(`UI test: ${operation} Slurm breakfix workflow`)
    await confirmationDialog
        .locator('nve-button', { hasText: confirmLabel })
        .last()
        .click()

    const progressModal = await expectBulkProgressComplete(
        page,
        progressCompleteTitle
    )
    await progressModal.locator('nve-button', { hasText: 'Close' }).click()
}

test('Not CPU filter shows correct count and active filter tag', async ({
    page,
}) => {
    await page.goto('/slurm/nodes?filter_node_id=%21cpu')
    await expectPageHeader(page)
    await expectTable(page)
    await expectTableFooterCount(page, { count: NON_CPU_NODE_COUNT })
    await expectActiveFilterTag(page, {
        columnHeader: 'Node ID',
        filterValue: '!cpu',
    })
})

test('Not CPU filter reduces total from 100 to 60 nodes', async ({ page }) => {
    await page.goto('/slurm/nodes')
    await expectPageHeader(page)
    await expectTable(page)
    await expectTableFooterCount(page, { count: TOTAL_NODES })

    await page.goto('/slurm/nodes?filter_node_id=%21cpu')
    await expectPageHeader(page)
    await expectTable(page)
    await expectTableFooterCount(page, { count: NON_CPU_NODE_COUNT })
})

test('Not CPU filter excludes both cpu- and cpu1- prefixed nodes', async ({
    page,
}) => {
    // Verify unfiltered view has cpu- nodes first (they sort alphabetically first)
    await page.goto('/slurm/nodes')
    await expectPageHeader(page)
    const table = await expectTable(page)
    await expect(table.locator('nve-grid-row').first()).toBeVisible()

    const firstNodeId = await getTableCellText(table, {
        rowIndex: 0,
        cellIndex: 2,
    })
    expect(firstNodeId).toMatch(/^cpu-/)

    // Apply filter and verify no CPU nodes appear
    await page.goto('/slurm/nodes?filter_node_id=%21cpu')
    await expectPageHeader(page)
    const filteredTable = await expectTable(page)
    await expect(filteredTable.locator('nve-grid-row').first()).toBeVisible()

    const rows = filteredTable.locator('nve-grid-row[data-row-index]')
    const rowCount = await rows.count()

    for (let i = 0; i < rowCount; i++) {
        const nodeId = await getTableCellText(filteredTable, {
            rowIndex: i,
            cellIndex: 2,
        })
        expect(nodeId, `Row ${i} should not be a CPU node`).not.toMatch(
            /^cpu1?-/
        )
    }

    // First filtered node should be a non-CPU node
    const firstFilteredNodeId = await getTableCellText(filteredTable, {
        rowIndex: 0,
        cellIndex: 2,
    })
    expect(firstFilteredNodeId).toMatch(/^(gpu-|gpu1-|pool01-)/)
})

test('State filter supports selecting multiple states', async ({ page }) => {
    await page.goto('/slurm/nodes?page_size=100')
    const table = await expectTable(page)
    const filterDropdown = page.getByLabel('State filter options')
    const stateSelect = page.locator('#filter_dropdown_slurm-nodes_state')

    await page.getByLabel('Filter State').click({ force: true })
    await expect(filterDropdown).toHaveCSS('opacity', '1')
    await expect(stateSelect).toHaveAttribute('multiple', '')

    const filterResponse = page.waitForResponse(
        (response: Response) =>
            response.url().includes('/slurm/nodes') &&
            response.url().includes('filter_state') &&
            response.status() === 200
    )
    await stateSelect.selectOption(['DRAIN', 'DOWN'], { force: true })
    await filterResponse

    await expectActiveFilterTag(page, {
        columnHeader: 'State',
        filterValue: 'DRAIN',
    })
    await expectActiveFilterTag(page, {
        columnHeader: 'State',
        filterValue: 'DOWN',
    })

    const stateCells = table.locator(
        'nve-grid-row[data-row-index] nve-grid-cell[data-col-id="state"]'
    )
    await expect(stateCells.first()).toBeVisible()
    const states = await stateCells.allTextContents()
    const returnedStates = new Set<string>()
    for (const state of states) {
        const normalizedState = state.toUpperCase()
        expect(normalizedState).toMatch(/\b(?:DRAIN|DOWN)\b/)
        if (normalizedState.includes('DRAIN')) {
            returnedStates.add('DRAIN')
        }
        if (normalizedState.includes('DOWN')) {
            returnedStates.add('DOWN')
        }
    }
    expect(returnedStates).toEqual(new Set(['DRAIN', 'DOWN']))
})

test('anchored export dropdown remains functional after multiple table morphs', async ({
    page,
}) => {
    await page.goto('/slurm/nodes')
    const table = await expectTable(page)

    await test.step('first morph: apply state filter', async () => {
        await table
            .locator('nve-icon-button#filter-button-slurm-nodes-state')
            .click({ force: true })
        await expect(
            page.locator('nve-dropdown[aria-label="State filter options"]')
        ).toHaveCSS('opacity', '1')
        await page
            .locator('#filter_dropdown_slurm-nodes_state')
            .selectOption('ALLOCATED', { force: true })
        await expectActiveFilterTag(page, {
            columnHeader: 'State',
            filterValue: 'ALLOCATED',
            ignoreStep: true,
        })
    })

    await test.step('second morph: remove state filter', async () => {
        await page
            .locator('nve-tag[closable]')
            .filter({ hasText: 'State: ALLOCATED' })
            .getByLabel('close')
            .click()
        await expectTableFooterCount(page, {
            count: TOTAL_NODES,
            ignoreStep: true,
        })
    })

    await test.step('export dropdown opens correctly after multiple morphs', async () => {
        const exportBtn = page.locator('nve-button#export-button-slurm-nodes-0')
        await exportBtn.click()

        const exportDropdown = page.locator(
            '[id^="export-dropdown-slurm-nodes"]'
        )
        await expect(exportDropdown).toHaveCSS('opacity', '1')

        const buttonBox = await exportBtn.boundingBox()
        const dropdownBox = await exportDropdown.boundingBox()
        // Dropdown should open anchored to the button, not displaced to (0,0)
        expect(dropdownBox!.y).toBeGreaterThanOrEqual(
            buttonBox!.y + buttonBox!.height
        )
        expect(dropdownBox!.x).toBeGreaterThan(0)
    })
})

test('node_id text filter stays open while typing', async ({ page }) => {
    await page.goto('/slurm/nodes')
    await expectTable(page)

    const filterButton = page.locator('#filter-button-slurm-nodes-node_id')
    const filterDropdown = page.locator('#filter-dropdown-slurm-nodes-node_id')
    const filterInput = page.locator(
        '#filter_dropdown_text_slurm-nodes_node_id'
    )

    await test.step('open filter dropdown and type a value', async () => {
        await filterButton.click({ force: true })
        await expect(filterDropdown).toHaveCSS('opacity', '1')
        await filterInput.pressSequentially('gpu')
    })

    await test.step('filter dropdown and input remain visible after morph', async () => {
        // Wait for the active filter tag to appear — proves the HTMX
        // request completed and the table morphed with the new filter.
        await expectActiveFilterTag(page, {
            columnHeader: 'Node ID',
            filterValue: '"gpu"',
            ignoreStep: true,
        })
        await expect(filterDropdown).toHaveCSS('opacity', '1')
        await expect(filterInput).toBeVisible()
        await expect(filterInput).toHaveValue('gpu')
    })
})

test('bulk cancel resolves Slurm nodes and shows unresolved cluster identity', async ({
    page,
    testData,
}) => {
    const activeNodeID = requiredTestData(
        testData,
        'SLURM_BULK_ACTIVE_CANCEL_NODE'
    )
    const activeClusterID = requiredTestData(
        testData,
        'SLURM_BULK_ACTIVE_CANCEL_CLUSTER'
    )
    const activeReasonFilter = requiredTestData(
        testData,
        'SLURM_BULK_ACTIVE_CANCEL_REASON_FILTER'
    )
    const unresolvedNodeID = requiredTestData(
        testData,
        'SLURM_BULK_UNRESOLVED_NODE'
    )
    const unresolvedClusterID = requiredTestData(
        testData,
        'SLURM_BULK_UNRESOLVED_CLUSTER'
    )
    await expect(
        await page.request.post(
            '/test/slurm/bulk-cancel/fixture?tenant=default'
        )
    ).toBeOK()

    await selectSlurmNodeForBulkAction({
        page,
        nodeID: activeNodeID,
        clusterID: activeClusterID,
        filterURL: `/slurm/nodes?filter_reason=${encodeURIComponent(activeReasonFilter)}&filter_node_id_text=${encodeURIComponent(activeNodeID)}`,
    })
    await expectActiveFilterTag(page, {
        columnHeader: 'Reason',
        filterValue: activeReasonFilter,
    })
    await selectSlurmNodeForBulkAction({
        page,
        nodeID: unresolvedNodeID,
        clusterID: unresolvedClusterID,
    })

    await expect(page.locator('#selected-count-slurm-nodes')).toHaveText('2')
    await page.locator('#bulk-action-slurm-nodes-cancel').click()

    const confirmationDialog = await expectDialog(page, {
        header: 'Cancel Workflows',
        content: 'Found 1 active workflow across 2 selected nodes.',
    })
    await expect(confirmationDialog).toContainText(
        `${unresolvedClusterID}/${unresolvedNodeID}`
    )
    await confirmationDialog
        .locator('textarea[name="reason"]')
        .fill('UI test: cancel Slurm breakfix workflow')
    await confirmationDialog
        .locator('nve-button', { hasText: 'Cancel Workflows' })
        .last()
        .click()

    const progressModal = await expectBulkProgressComplete(
        page,
        'Bulk Cancel Complete'
    )
    await expect(page.locator('#selected-count-slurm-nodes')).toHaveText('0')
    await progressModal.locator('nve-button', { hasText: 'Close' }).click()
})

test('bulk restart completes through the shared bulk progress modal', async ({
    page,
    testData,
}) => {
    const activeNodeID = requiredTestData(
        testData,
        'SLURM_BULK_ACTIVE_RESTART_NODE'
    )
    const activeClusterID = requiredTestData(
        testData,
        'SLURM_BULK_ACTIVE_RESTART_CLUSTER'
    )

    await selectSlurmNodeForBulkAction({
        page,
        nodeID: activeNodeID,
        clusterID: activeClusterID,
    })
    await expect(page.locator('#selected-count-slurm-nodes')).toHaveText('1')
    await submitSlurmBulkAction({
        page,
        operation: 'restart',
        modalTitle: 'Restart Workflows',
        confirmLabel: 'Restart Workflows',
        progressCompleteTitle: 'Bulk Restart Complete',
    })
})

test('multiselect column is gated by role', async ({ page }, testInfo) => {
    const email = `slurm-roles-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    await withUserEmail(page, email)
    const cases: {
        role: TestRole
        multiselectEnabled: boolean
        bulkActionsPresent: boolean
    }[] = [
        {
            role: 'viewer',
            multiselectEnabled: false,
            bulkActionsPresent: false,
        },
        {
            role: 'operator',
            multiselectEnabled: true,
            bulkActionsPresent: true,
        },
        {
            role: 'maintainer',
            multiselectEnabled: true,
            bulkActionsPresent: true,
        },
    ]

    for (const { role, multiselectEnabled, bulkActionsPresent } of cases) {
        await test.step(`${role} role`, async () => {
            await withRole(page, role)
            const response = await page.goto('/slurm/nodes')
            expect(await response!.request().allHeaders()).toMatchObject({
                'x-test-role': role,
                'x-test-user-email': email,
            })
            await expectPageHeader(page)
            await expectTable(page)

            await expectTableMultiselectEnabled(page, {
                enabled: multiselectEnabled,
            })
            await expectBulkActionsToolbar(page, {
                tableId: slurmNodesTableId,
                present: bulkActionsPresent,
            })
        })
    }
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/slurm/nodes')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
