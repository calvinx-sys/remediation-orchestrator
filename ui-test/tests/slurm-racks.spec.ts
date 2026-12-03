// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Playwright tests for the Slurm Racks overview page (/slurm/racks).
 *
 * These tests verify:
 * - Page and chart rendering
 * - URL-based filtering for unhealthy count, healthy count, and reservations
 * - Filter tag display and behavior
 * - Table data accuracy after filtering
 * - Column sizing: which columns track their content and which stay fixed
 *
 * Test data is seeded by slurm-racks.spec.ts.go with deterministic node distribution.
 * See that file for the seeding configuration and expected rack distributions.
 */

import {
    test,
    expect,
    takeScreenshot,
    withUserEmail,
    withRole,
    type TestRole,
} from '@/utils/fixtures'
import {
    expectActiveFilterTag,
    expectBarChart,
    expectDialog,
    expectPageHeader,
    expectPieChart,
    expectTable,
    expectTableFooterCount,
    getTableCellText,
} from '@/utils/assertions'

// =============================================================================
// Test Data Constants
// =============================================================================

/**
 * Deterministic test data from slurm-racks.spec.ts.go seeding:
 * - 180 nodes = 10 racks × 18 nodes per rack
 *
 * Unhealthy distribution by rack (based on rackProfile formula in slurm_seed.go):
 *   - Rack 1:     0 unhealthy (forced all IDLE)
 *   - Racks 9-10: 0 unhealthy (rackProfile < 12)
 *   - Racks 6-8:  2 unhealthy each (rackProfile 12-14)
 *   - Racks 4-5:  3 unhealthy each (rackProfile 15-16)
 *   - Racks 2-3:  6 unhealthy each (rackProfile 17-18)
 */
const TOTAL_RACKS = 10
const RACKS_WITH_6_UNHEALTHY = 2 // Racks 2, 3

// Table column indices (0-based) for data extraction
const COLUMN_INDEX = {
    HEALTHY: 3, // 4th column: healthy node count
    UNHEALTHY: 4, // 5th column: unhealthy node count
} as const

// =============================================================================
// Page Load, Rendering, and Chart Interaction Tests
// =============================================================================

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(
        page,
        `slurm-racks-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    )
})

// Timeout raised from the default 15s because this single test chains 8
// sequential test.step blocks (page load, bar chart render, pie chart render,
// canvas click against an animating chart, HTMX-driven table update, fresh
// navigation, networkidle wait, footer assertion). In isolation each run
// takes ~24s; under parallel ui-test load Playwright kills it mid-step
// (e.g. canvas.click waiting for "stable", or page.goto/networkidle). The
// product code isn't broken — only the test budget. Bump rather than split
// to keep the slurm-racks owner's existing structure intact.
test('page loads with charts and supports chart interactions', async ({
    page,
}) => {
    test.setTimeout(30_000)
    await page.goto('/slurm/racks')

    await test.step('page header renders', async () => {
        await expectPageHeader(page)
    })

    await test.step('bar chart renders', async () => {
        await expectBarChart(page, {
            title: 'Racks by Unhealthy Node Count',
        })
    })

    await test.step('pie chart renders', async () => {
        await expectPieChart(page, { title: 'Nodes by Reservation' })
    })

    await test.step('pie chart click triggers filter', async () => {
        const chart = await expectPieChart(page, {
            title: 'Nodes by Reservation',
        })
        const canvas = chart.locator('canvas')
        await expect(canvas).toBeVisible()

        const box = await canvas.boundingBox()
        expect(box).not.toBeNull()
        await canvas.click({
            position: { x: box!.width / 3, y: box!.height / 2 },
        })

        // Pie chart uses HTMX to update table, verify filter tag appears
        const filterTags = page.locator('nve-tag[closable]')
        await expect(filterTags.first()).toBeVisible()

        // Wait for HTMX table update to complete before next step to avoid race when navigating
        await page.waitForLoadState('networkidle')
    })

    await test.step('table shows correct total count', async () => {
        // Navigate fresh to verify table footer without filters
        await page.goto('/slurm/racks')
        await page.waitForLoadState('networkidle')
        await expectTableFooterCount(page, { count: TOTAL_RACKS })
    })
})

// =============================================================================
// URL Filter Tests - Unhealthy Count
// =============================================================================
//
// Note on URL encoding: `filter_unhealthy_count==0` works correctly because
// URL parsers split on `&` first, then on the FIRST `=` only. So:
//   - Key: `filter_unhealthy_count`
//   - Value: `=0`
// The `=` operator in the value doesn't need encoding. However, `>=` and `<=`
// DO need encoding because `>` and `<` are reserved URL characters.

test('URL filter for unhealthy count =0 shows only healthy racks', async ({
    page,
}) => {
    await page.goto('/slurm/racks?filter_unhealthy_count==0')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '=0',
    })

    const table = await expectTable(page)
    await expect(table.locator('nve-grid-row').first()).toBeVisible()
    await page.waitForLoadState('networkidle')

    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()
    expect(rowCount).toBeGreaterThan(0)
    expect(rowCount).toBeLessThan(TOTAL_RACKS)

    // Verify all displayed racks have 0 unhealthy nodes
    for (let i = 0; i < rowCount; i++) {
        const unhealthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.UNHEALTHY,
        })
        expect(unhealthyCount.trim()).toBe('0')
    }
})

test('URL filter for unhealthy count >=1 shows only unhealthy racks', async ({
    page,
}) => {
    // >= must be URL-encoded as %3E%3D
    await page.goto('/slurm/racks?filter_unhealthy_count=%3E%3D1')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '>=1',
    })

    const table = await expectTable(page)
    await page.waitForLoadState('networkidle')

    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()
    expect(rowCount).toBeGreaterThan(0)
    expect(rowCount).toBeLessThan(TOTAL_RACKS)

    // Verify all displayed racks have at least 1 unhealthy node
    for (let i = 0; i < rowCount; i++) {
        const unhealthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.UNHEALTHY,
        })
        const count = parseInt(unhealthyCount.trim(), 10)
        expect(count).toBeGreaterThanOrEqual(1)
    }
})

// =============================================================================
// URL Filter Tests - Healthy Count
// =============================================================================

test('URL filter for healthy count =18 shows fully healthy racks', async ({
    page,
}) => {
    // healthy_count=18 means all 18 nodes in rack are healthy (0 unhealthy)
    await page.goto('/slurm/racks?filter_healthy_count==18')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Healthy',
        filterValue: '=18',
    })

    const table = await expectTable(page)
    await page.waitForLoadState('networkidle')

    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()
    expect(rowCount).toBeGreaterThan(0)
    expect(rowCount).toBeLessThan(TOTAL_RACKS)

    // Verify all displayed racks have full healthy count
    for (let i = 0; i < rowCount; i++) {
        const healthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.HEALTHY,
        })
        expect(healthyCount.trim()).toBe('18')
    }
})

// =============================================================================
// URL Filter Tests - Reservations
// =============================================================================

test('URL filter for reservation shows racks with that reservation', async ({
    page,
}) => {
    // Filter for "No Reservation" (space URL-encoded as %20)
    await page.goto('/slurm/racks?filter_reservation=No%20Reservation')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Reservation',
        filterValue: 'No Reservation',
    })

    const table = await expectTable(page)
    await expect(table.locator('nve-grid-row').first()).toBeVisible()
})

// =============================================================================
// Combined Filter Tests
// =============================================================================

test('multiple filters work together', async ({ page }) => {
    // Both filters target the same racks (fully healthy: 18 healthy, 0 unhealthy)
    await page.goto(
        '/slurm/racks?filter_unhealthy_count==0&filter_healthy_count==18'
    )
    await expectPageHeader(page)

    // Verify both filter tags are displayed
    await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '=0',
    })
    await expectActiveFilterTag(page, {
        columnHeader: 'Healthy',
        filterValue: '=18',
    })

    const table = await expectTable(page)
    await page.waitForLoadState('networkidle')

    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()
    expect(rowCount).toBeGreaterThan(0)
    expect(rowCount).toBeLessThan(TOTAL_RACKS)

    // Verify all displayed racks match both criteria
    for (let i = 0; i < rowCount; i++) {
        const healthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.HEALTHY,
        })
        const unhealthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.UNHEALTHY,
        })
        expect(healthyCount.trim()).toBe('18')
        expect(unhealthyCount.trim()).toBe('0')
    }
})

// =============================================================================
// Filter Tag Behavior Tests
// =============================================================================

test('filter tag has closable attribute', async ({ page }) => {
    await page.goto('/slurm/racks?filter_unhealthy_count==0')
    await expectPageHeader(page)

    const filterTag = await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '=0',
    })

    // Verify tag has closable attribute (enables X button)
    await expect(filterTag).toHaveAttribute('closable', '')

    // Verify navigating without filters clears all filter tags
    await page.goto('/slurm/racks')
    await expectPageHeader(page)

    const filterTags = page.locator('nve-tag[closable]')
    await expect(filterTags).toHaveCount(0)
})

// =============================================================================
// Exact Count Filter Tests (Deterministic Validation)
// =============================================================================

test('URL filter for unhealthy count =2 shows racks with 2 unhealthy', async ({
    page,
}) => {
    await page.goto('/slurm/racks?filter_unhealthy_count==2')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '=2',
    })

    const table = await expectTable(page)
    await page.waitForLoadState('networkidle')

    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()
    expect(rowCount).toBeGreaterThan(0)
    expect(rowCount).toBeLessThan(TOTAL_RACKS)

    // Verify all displayed racks have exactly 2 unhealthy nodes
    for (let i = 0; i < rowCount; i++) {
        const unhealthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.UNHEALTHY,
        })
        expect(unhealthyCount.trim()).toBe('2')
    }
})

test('URL filter for unhealthy count =6 shows deterministic rack count', async ({
    page,
}) => {
    await page.goto('/slurm/racks?filter_unhealthy_count==6')
    await expectPageHeader(page)

    await expectActiveFilterTag(page, {
        columnHeader: 'Unhealthy',
        filterValue: '=6',
    })

    // This filter has a known deterministic count from seed data
    await expectTableFooterCount(page, { count: RACKS_WITH_6_UNHEALTHY })

    const table = await expectTable(page)
    const rows = table.locator('nve-grid-row')
    const rowCount = await rows.count()

    // Verify all displayed racks have exactly 6 unhealthy nodes
    for (let i = 0; i < rowCount; i++) {
        const unhealthyCount = await getTableCellText(table, {
            rowIndex: i,
            cellIndex: COLUMN_INDEX.UNHEALTHY,
        })
        expect(unhealthyCount.trim()).toBe('6')
    }
})

// =============================================================================
// Metadata Editor Modal Tests
// =============================================================================

test('metadata editor modal opens with static title and rack name in body', async ({
    page,
}) => {
    await page.goto('/slurm/racks')
    await expectPageHeader(page)
    await expectTable(page)

    const editButton = page.locator('[data-edit-md]').first()
    await expect(editButton).toBeVisible()
    const rackName = await editButton.getAttribute('data-rack-name')
    expect(rackName).toBeTruthy()

    await editButton.click()

    const dialog = await expectDialog(page, {
        header: 'Edit Slurm Rack Metadata',
        content: `Editing metadata for rack ${rackName}`,
    })

    await expect(dialog.locator('#md-rows')).toBeVisible()
    await expect(dialog.locator('#md-rows [data-md-row]').first()).toBeVisible()
    await expect(dialog.locator('[data-md-add]')).toBeVisible()
})

test('rack metadata edit button is gated by role', async ({ page }) => {
    const cases: { role: TestRole; expectEditButton: boolean }[] = [
        { role: 'viewer', expectEditButton: false },
        { role: 'operator', expectEditButton: false },
        { role: 'maintainer', expectEditButton: true },
    ]

    for (const { role, expectEditButton } of cases) {
        await test.step(`${role} role`, async () => {
            await withRole(page, role)
            await page.goto('/slurm/racks')
            await expectPageHeader(page)
            await expectTable(page)

            const editButtons = page.locator('[data-edit-md]')
            if (expectEditButton) {
                await expect(editButtons.first()).toBeVisible()
            } else {
                await expect(editButtons).toHaveCount(0)
            }
        })
    }
})

// =============================================================================
// Column Sizing Tests
// =============================================================================

/**
 * Columns that size to their content instead of a fixed pixel width.
 *
 * The table template only emits data-col-base-width for a column that declares
 * a fixed Width in Go, so the absence of that attribute is what tells us the
 * column is still content-sized. The width attribute itself is no help: the
 * flex-filler logic in table.ts stamps a measured pixel width onto every
 * non-filler column after layout, so they all carry one once the page settles.
 */
const CONTENT_SIZED_COLUMN_IDS = [
    'cluster_id',
    'rack_name',
    'healthy_count',
    'unhealthy_count',
    'domain_state',
] as const

test('rack table columns size to their content instead of a fixed width', async ({
    page,
}) => {
    await page.goto('/slurm/racks')
    await expectPageHeader(page)
    const table = await expectTable(page)

    for (const columnId of CONTENT_SIZED_COLUMN_IDS) {
        await test.step(`${columnId} tracks its content`, async () => {
            const column = table.locator(
                `nve-grid-column[data-col-id="${columnId}"]`
            )
            await expect(column).toHaveCount(1)

            // Pinning one of these back to a fixed width starts truncating
            // long values, which is the regression this guards: rack names
            // carrying a rack suffix and the "with_provider" domain state both
            // outgrew the widths they used to be given.
            await expect(column).not.toHaveAttribute('data-col-base-width')

            // MinWidth is the floor that keeps the column from collapsing now
            // that its width is no longer pinned.
            await expect(column).toHaveAttribute('style', /min-width:/)
        })
    }

    // The heatmap draws a fixed-geometry row of node squares, so it keeps its
    // fixed width on purpose. Asserted so the exception stays a decision
    // rather than an oversight.
    await expect(
        table.locator('nve-grid-column[data-col-id="rack_nodes"]')
    ).toHaveAttribute('data-col-base-width', '360px')
})

test('reservation column supports wrapping, resizing, and width reset', async ({
    page,
}) => {
    await page.goto('/slurm/racks')
    const table = await expectTable(page)
    const reservationCell = table
        .locator('nve-grid-cell[data-col-id="reservation"]')
        .filter({ hasText: 'oos_val_rackscaleup_reservation' })
        .first()
    const rackColumn = table.locator('nve-grid-column[data-col-id="rack_name"]')
    const reservationColumn = table.locator(
        'nve-grid-column[data-col-id="reservation"]'
    )

    await expect(reservationCell).toBeVisible()
    await expect(reservationCell).not.toHaveAttribute('nve-text', 'truncate')
    await expect(table).toHaveAttribute('data-resizable-columns', '')
    await expect(
        reservationColumn.locator('[data-col-resize-handle]')
    ).toHaveCount(1)

    await expect(rackColumn).toHaveAttribute('width', /^\d+px$/)
    await expect(reservationColumn).toHaveAttribute('width', /^\d+px$/)
    const initialRackWidth = await rackColumn.getAttribute('width')
    const initialReservationWidth =
        await reservationColumn.getAttribute('width')

    const resizeColumn = async (column: typeof rackColumn) => {
        const handle = column.locator('[data-col-resize-handle]')
        await handle.scrollIntoViewIfNeeded()
        const box = await handle.boundingBox()
        expect(box).not.toBeNull()
        await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2)
        await page.mouse.down()
        await page.mouse.move(
            box!.x + box!.width / 2 + 80,
            box!.y + box!.height / 2
        )
        await page.mouse.up()
    }

    await resizeColumn(rackColumn)
    await resizeColumn(reservationColumn)
    await expect(rackColumn).not.toHaveAttribute('width', initialRackWidth!)
    await expect(reservationColumn).not.toHaveAttribute(
        'width',
        initialReservationWidth!
    )

    await table.locator('[data-role="reset-column-widths"]').click()
    await expect(rackColumn).toHaveAttribute('width', initialRackWidth!)
    await expect(reservationColumn).toHaveAttribute(
        'width',
        initialReservationWidth!
    )
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/slurm/racks')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
