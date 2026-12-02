// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test'
import {
    test,
    expect,
    takeScreenshot,
    withUserEmail,
    withRole,
    withSiteAdmin,
} from '@/utils/fixtures'
import {
    expectPageHeader,
    expectMonitorColumnWidthsPersistAndReset,
    expectTable,
    expectTableFooter,
    expectTableFooterCount,
    expectTableRowCount,
    expectActiveFilterTag,
    expectNodeActionsDropdown,
    expectRowAction,
    expectRowContextMenuAction,
    expectButton,
    expectDialog,
} from '@/utils/assertions'

// These hostnames must match the ones seeded in monitor.spec.ts.go
const SEEDED_BROKEN_NODES = [
    'test-broken-node-001',
    'test-broken-node-002',
    'test-broken-node-003',
    'test-broken-node-004',
]

// Total breakfix entries seeded (some hostnames have multiple breakfixes)
const TOTAL_BREAKFIX_ENTRIES = 8

test('node actions serialize metadata and commands as Starlark strings', async ({
    page,
    testData,
}) => {
    test.slow()
    const metadata = testData['REPL_METADATA']
    const metadataLiteral = testData['REPL_METADATA_LITERAL']
    const command = testData['REPL_COMMAND']
    const commandLiteral = testData['REPL_COMMAND_LITERAL']
    const fields = [
        'NodeID',
        'NodeHostname',
        'LastSeen',
        'LastSeenStrAgo',
        'BreakfixState',
        'Reason',
        'ReasonUpdatedAgo',
        'Reservation',
        'SlurmState',
        'WorkflowID',
        'BreakfixID',
    ]
    expect(metadataLiteral).toBeTruthy()
    expect(commandLiteral).toBeTruthy()

    await page.route(
        '**/monitor/node?**',
        async function supplyHostileMetadata(route) {
            if (!route.request().isNavigationRequest()) {
                await route.continue()
                return
            }
            const response = await route.fetch()
            let body = await response.text()
            for (const field of fields) {
                body = body.replace(
                    new RegExp(`const ${field} = [^\\n]+`),
                    `const ${field} = ${JSON.stringify(metadata)}`
                )
            }
            await route.fulfill({ response, body })
        }
    )
    await page.route(
        /\/debug\/repl(?:\?.*)?$/,
        async function acknowledgeSession(route) {
            const params = new URLSearchParams(route.request().postData()!)
            const headers: Record<string, string> = params
                .get('initialMessage')!
                .startsWith('#')
                ? { 'HX-Redirect': '/debug/repl/node-security-test' }
                : {}
            await route.fulfill({
                status: 200,
                headers,
                contentType: 'text/plain',
                body: '',
            })
        }
    )
    await page.route(
        /\/debug\/repl\/node-security-test(?:\?.*)?$/,
        async function showSession(route) {
            await route.fulfill({
                contentType: 'text/html',
                body: '<p>Test REPL session</p>',
            })
        }
    )

    for (const action of ['Execute Bash on Node', 'Drain for Breakfix']) {
        await page.goto(`/monitor/node?nodeId=${SEEDED_BROKEN_NODES[0]}`)
        await expectPageHeader(page)
        await expectButton(page, { name: 'Node Actions' }).click()
        await page.getByText(`${action}...`, { exact: true }).click()
        const dialog = await expectDialog(page, {
            header: action,
            ignoreStep: true,
        })
        await dialog
            .getByLabel(
                action === 'Execute Bash on Node'
                    ? 'Bash Command'
                    : 'Drain Reason'
            )
            .fill(command)
        const requestPromise = page.waitForRequest(
            function isREPLRequest(request) {
                return (
                    request.method() === 'POST' &&
                    new URL(request.url()).pathname === '/debug/repl'
                )
            }
        )
        await expectButton(dialog, {
            name: action === 'Execute Bash on Node' ? 'Execute' : action,
        }).click()
        const request = await requestPromise
        const params = new URLSearchParams(request.postData()!)
        const script = params.get('initialMessage')!
        if (action === 'Execute Bash on Node') {
            for (const variable of [
                'node_id',
                'node_hostname',
                'node_last_seen',
                'node_last_seen_str_ago',
                'node_breakfix_state',
                'node_reason',
                'node_reason_updated_ago',
                'node_reservation',
                'node_slurm_state',
                'node_workflow_id',
                'node_breakfix_id',
            ]) {
                expect
                    .soft(script)
                    .toContain(`${variable} = ${metadataLiteral}\n`)
            }
            expect(script).toContain(`print(bash(${commandLiteral}))`)
            await expect(page).toHaveURL(
                /\/debug\/repl\/node-security-test(?:\?.*)?$/
            )
        } else {
            const environmentLiteral = JSON.stringify(params.get('cluster_id'))
            expect(script).toBe(
                `slurm.drain_node(${environmentLiteral}, ${metadataLiteral}, ${commandLiteral})`
            )
        }
        expect(script).not.toMatch(/^injected = True$/m)
    }
})

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(
        page,
        `monitor-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    )
})

test('page loads without error', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expect(
        page.getByRole('heading', { level: 1, name: 'Nodes in Break/Fix' })
    ).toBeVisible()
})

test('table has appropriate rows populated', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)

    const table = await expectTable(page)
    await expectTableFooter(page, {
        hasText: `${TOTAL_BREAKFIX_ENTRIES} entries`,
    })

    for (const hostname of SEEDED_BROKEN_NODES) {
        const row = table.locator('nve-grid-row').filter({ hasText: hostname })
        await expect(row.first()).toBeVisible()
    }

    const rows = table.locator('nve-grid-row')
    await expect(rows).toHaveCount(TOTAL_BREAKFIX_ENTRIES)
})

test('pagination, sorting, and filters remain usable across repeated table updates', async ({
    page,
}) => {
    const pageErrors: string[] = []
    page.on('pageerror', (error) => {
        pageErrors.push(error.message)
    })
    await page.goto('/monitor?page_size=2')
    await expectPageHeader(page)
    const table = await expectTable(page)
    const grid = table.getByTestId('table-grid')
    const firstColumn = table.getByTestId('table-column').first()
    const rows = table.getByTestId('table-row')
    const firstCell = rows.nth(0).getByTestId('table-cell').first()
    const secondCell = rows.nth(1).getByTestId('table-cell').first()
    const gridId = await grid.evaluate((element) => {
        return element.id
    })
    const stateColumn = table
        .getByTestId('table-column')
        .filter({ hasText: 'State' })
    const stateFilter = page
        .getByLabel('State filter options')
        .getByRole('listbox')

    for (let attempt = 0; attempt < 2; attempt++) {
        await test.step(`paginate and filter after update ${attempt + 1}`, async () => {
            await firstColumn.focus()
            await page.keyboard.press('Control+Home')
            await page.keyboard.press('ArrowDown')
            await expect(firstCell.getByRole('link')).toBeFocused()

            await page.getByLabel('next page', { exact: true }).click()
            await expect(page).toHaveURL(/[?&]page=2(?:&|$)/)
            await expect.soft(table.getByTestId('table-row')).toHaveCount(2)

            await firstCell.getByRole('link').focus()
            await page.keyboard.press('ArrowDown')
            await expect.soft(secondCell.getByRole('link')).toBeFocused()
            await page.keyboard.press('ArrowUp')
            await expect.soft(firstCell.getByRole('link')).toBeFocused()

            await stateColumn.getByTestId('column-sort').click()
            await expect.soft(page).toHaveURL(/[?&]sort=event_type(?:&|$)/)
            await expect(page).toHaveURL(/[?&]page=1(?:&|$)/)

            await page.getByLabel('Filter State', { exact: true }).click()
            await stateFilter
                .getByRole('option', { name: 'DIAGNOSED', exact: true })
                .click()
            await expect(page).toHaveURL(
                /[?&]filter_event_type=DIAGNOSED(?:&|$)/
            )
            await expect.soft(table.getByTestId('table-row')).toHaveCount(2)

            await page.getByLabel('Filter State', { exact: true }).click()
            await stateFilter
                .getByRole('option', { name: 'All', exact: true })
                .click()
            await expect(page).not.toHaveURL(
                /[?&]filter_event_type=DIAGNOSED(?:&|$)/
            )
            await expect.soft(table.getByTestId('table-row')).toHaveCount(2)
            await expect.soft(grid).toHaveAttribute('id', gridId)
        })
    }
    expect.soft(pageErrors).toEqual([])
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('site admin monitor inline actions have valid workflow links', async ({
    page,
}) => {
    await withSiteAdmin(page)
    const response = await page.goto('/monitor')
    expect(await response!.request().allHeaders()).toMatchObject({
        'x-test-user-email': expect.stringMatching(
            /^monitor-.+@example\.test$/
        ),
        'x-test-site-admin': 'true',
    })
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table
        .locator('nve-grid-row', {
            hasText: SEEDED_BROKEN_NODES[0],
        })
        .first()
    await expect(row).toBeVisible()

    // Verify Timeline links to the timeline page with workflow params
    const timelineBtn = await expectRowAction(row, { action: 'Timeline' })
    const timelineLink = timelineBtn.locator('a[slot="anchor"]')
    await expect(timelineLink).toHaveAttribute(
        'href',
        /\/script\/timeline\?workflow_id=.+&run_id=.+/
    )

    // Verify Open in Temporal links to the Temporal UI with workflow params
    const temporalBtn = await expectRowAction(row, {
        action: 'Open in Temporal',
    })
    const temporalLink = temporalBtn.locator('a[slot="anchor"]')
    await expect(temporalLink).toHaveAttribute('href', /\/workflows\//)
    await expect(temporalLink).toHaveAttribute('target', '_blank')
})

test('non-site admin monitor inline actions omit the temporal link', async ({
    page,
}) => {
    await withRole(page, 'admin')
    const response = await page.goto('/monitor')
    expect(await response!.request().allHeaders()).toMatchObject({
        'x-test-user-email': expect.stringMatching(
            /^monitor-.+@example\.test$/
        ),
        'x-test-role': 'admin',
    })
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table
        .locator('nve-grid-row', {
            hasText: SEEDED_BROKEN_NODES[0],
        })
        .first()
    await expect(row).toBeVisible()
    await expect(row.getByLabel('Open in Temporal')).toHaveCount(0)
})

test('monitor context menu actions have valid workflow links', async ({
    page,
}) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table
        .locator('nve-grid-row', {
            hasText: SEEDED_BROKEN_NODES[0],
        })
        .first()
    await expect(row).toBeVisible()

    const debugItem = await expectRowContextMenuAction(row, { action: 'Debug' })
    await expect(debugItem).not.toHaveAttribute('disabled', '')
    await expect(debugItem.locator('a')).toHaveAttribute(
        'href',
        /\/script\/debug\?workflow_id=.+&run_id=.+/
    )

    // Grafana Logs should also be in the same menu (already open)
    await expectRowContextMenuAction(row, { action: 'Grafana Logs' })
})

test('monitor inline action is disabled with reason when run_id is missing', async ({
    page,
}) => {
    await withSiteAdmin(page)
    await page.goto('/monitor')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const row = table
        .locator('nve-grid-row', {
            hasText: 'test-broken-node-004',
        })
        .first()
    await expect(row).toBeVisible()

    const temporalBtn = await expectRowAction(row, {
        action: 'Open in Temporal',
    })
    await expect(temporalBtn).toHaveAttribute('disabled', '')
    await expect(temporalBtn).toHaveAttribute(
        'data-tooltip-content',
        'Unavailable: missing workflow or run ID.'
    )
})

test('column visibility toggle persists across reload', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    // Serial column should be visible initially
    const serialHeader = page.locator('nve-grid-column[data-col-id="serial"]')
    await expect(serialHeader).toBeVisible()

    // Click the "Hide columns" button
    const columnsButton = page.getByLabel('Hide columns', { exact: true })
    await columnsButton.click()

    // Toggle the Serial column off
    const serialMenuItem = page.locator('[data-col-toggle="serial"]')
    await serialMenuItem.click()

    // Hidden columns are omitted from the server-rendered table.
    await expect(serialHeader).toHaveCount(0)

    // Assert the button shows "1 hidden" with emphasis
    await expect.soft(columnsButton).toHaveAttribute('data-hidden-count', '1')
    await expect.soft(columnsButton).toHaveText(/1 hidden/)

    // Reload the page and assert persistence
    await page.reload()
    await expectPageHeader(page)
    await expectTable(page)
    await expect
        .soft(page.locator('nve-grid-column[data-col-id="serial"]'))
        .toHaveCount(0)

    // Toggle it back on
    await columnsButton.click()
    await page.locator('[data-col-toggle="serial"]').click()

    // Assert all columns visible again
    await expect
        .soft(page.locator('nve-grid-column[data-col-id="serial"]'))
        .toBeVisible()
    await expect.soft(columnsButton).toHaveAttribute('data-hidden-count', '0')
})

test('resized column widths persist across reload and reset to defaults', async ({
    page,
}) => {
    await expectMonitorColumnWidthsPersistAndReset(page, {
        ticketColumnsEnabled: true,
    })
})

test('screenshot test node details', async ({ page, testData }, testInfo) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('subrow content is hidden by default on monitor page', async ({
    page,
}) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    const table = await expectTable(page)

    const rows = await table.locator('nve-grid-row').all()
    for (const row of rows) {
        await expect(row.locator('nve-grid-cell.subrow-content')).toBeHidden()
    }
})

// --- Group-by tests ---

async function activateGroupBy(page: Page, columnLabel: string) {
    const groupByButton = page.locator('[id^="groupby-button-"]')
    await expect(groupByButton).toBeVisible()

    const responsePromise = page.waitForResponse(
        (resp) => resp.url().includes('/monitor') && resp.status() === 200
    )
    await groupByButton.click()
    const menuItem = page.locator('[id^="groupby-dropdown-"] nve-menu-item', {
        hasText: columnLabel,
    })
    await menuItem.click()
    await responsePromise
}

test('group by button is visible with correct options', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    const groupByButton = page.locator('[id^="groupby-button-"]')
    await expect(groupByButton).toBeVisible()
    await expect(groupByButton).toHaveText(/Group by/)

    // Open the dropdown and check menu items: None + groupable columns
    await groupByButton.click()
    const menuItems = page.locator('[id^="groupby-dropdown-"] nve-menu-item')
    await expect(menuItems).toHaveCount(2)
    await expect(menuItems.nth(0)).toHaveText('None')
    await expect(menuItems.nth(1)).toHaveText('State')
})

test('group by state shows group headers with correct counts', async ({
    page,
}) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    await activateGroupBy(page, 'State')

    // All seeded entries are DIAGNOSED, so expect one group
    const table = await expectTable(page, { ignoreStep: true })
    const groupHeader = table.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(groupHeader).toBeVisible()

    // Verify the count text shows total and current page counts
    const countSpan = groupHeader.locator('span', {
        hasText: `${TOTAL_BREAKFIX_ENTRIES} in group`,
    })
    await expect(countSpan).toBeVisible()

    // Footer should still show total entries
    await expectTableFooter(page, {
        hasText: `${TOTAL_BREAKFIX_ENTRIES} entries`,
    })
})

test('old breakfix session rows are expandable on node details page', async ({
    page,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)

    const table = await expectTable(page)
    const firstMutedRow = table
        .getByTestId('table-row')
        .and(table.locator('.row-muted'))
        .first()
    await expect(firstMutedRow).toBeVisible()
    // check the subrow is collapsed by default
    await expect
        .soft(firstMutedRow.getByTestId('table-row-details'))
        .toBeHidden()

    await expect.soft(firstMutedRow.getByLabel('Copy all tags')).toHaveCount(0)

    // click the expand button to expand and collapse the subrow
    await firstMutedRow.getByLabel('Expand row details').click()
    await expect
        .soft(firstMutedRow.getByTestId('table-row-details'))
        .toBeVisible()
    await expect.soft(firstMutedRow.getByLabel('Copy all tags')).toBeVisible()
    await firstMutedRow.getByLabel('Expand row details').click()
    await expect
        .soft(firstMutedRow.getByTestId('table-row-details'))
        .toBeHidden()

    // click the expand all button to expand all rows
    await table.getByLabel('Expand or collapse all row details').click()
    const rows2 = await table
        .getByTestId('table-row')
        .and(table.locator('.row-muted'))
        .all()
    for (const row of rows2) {
        await expect.soft(row.getByTestId('table-row-details')).toBeVisible()
    }
})

test('group by persists across sort', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    await activateGroupBy(page, 'State')

    // Click the "Last Event At" sort button to trigger a sort while grouped
    const sortButton = page.locator(
        'nve-grid-column[data-col-id="occurred_at"] nve-sort-button'
    )
    const sortResponsePromise = page.waitForResponse(
        (resp) =>
            resp.url().includes('/monitor') &&
            resp.url().includes('sort=') &&
            resp.status() === 200
    )
    await sortButton.click()
    await sortResponsePromise

    // Group header should still be present
    const table = await expectTable(page, { ignoreStep: true })
    const groupHeader = table.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(groupHeader).toBeVisible()

    // Button should still show "Grouped by State"
    const groupByButton = page.locator('[id^="groupby-button-"]')
    await expect(groupByButton).toHaveText(/Grouped by State/)
})

test('group by with filter narrows groups', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    await activateGroupBy(page, 'State')

    // Open the event_type filter dropdown and select a value
    const filterButton = page.locator('#filter-button-node-events-event_type')
    await filterButton.click()

    const eventTypeSelect = page.locator(
        '#filter_dropdown_node-events_event_type'
    )

    const filterResponsePromise = page.waitForResponse(
        (resp) =>
            resp.url().includes('/monitor') &&
            resp.url().includes('filter_event_type') &&
            resp.status() === 200
    )
    // force: true bypasses actionability checks - the <select> inside
    // an nve-dropdown popover isn't reliably detected as "visible" by
    // Playwright in headless Chromium despite the popover being open.
    await eventTypeSelect.selectOption('DIAGNOSED', { force: true })
    await filterResponsePromise

    // Only DIAGNOSED group should remain
    const table = await expectTable(page, { ignoreStep: true })
    const diagnosedGroup = table.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(diagnosedGroup).toBeVisible()

    // Count text should show total rows
    const countSpan = diagnosedGroup.locator('span', {
        hasText: `${TOTAL_BREAKFIX_ENTRIES} in group`,
    })
    await expect(countSpan).toBeVisible()

    // Footer should show filtered count
    await expectTableFooter(page, {
        hasText: `${TOTAL_BREAKFIX_ENTRIES} entries`,
    })
})

test('group by none removes grouping', async ({ page }) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    // Activate grouping first
    await activateGroupBy(page, 'State')

    // Verify group headers are present
    const table = await expectTable(page, { ignoreStep: true })
    const groupHeadersBefore = table.locator('nve-grid-row', {
        has: page.locator('strong'),
    })
    await expect(groupHeadersBefore.first()).toBeVisible()

    // Click "None" to remove grouping
    await activateGroupBy(page, 'None')

    // Button should revert to "Group by" text
    const groupByButton = page.locator('[id^="groupby-button-"]')
    await expect(groupByButton).toHaveText(/Group by/)

    // Group headers should be gone (no full-span cells with <strong>)
    const groupHeadersAfter = page.locator(
        'nve-grid-cell[style*="grid-column: 1 / -1"] strong'
    )
    await expect(groupHeadersAfter).toHaveCount(0)

    // Standard flat rows should be back
    await expectTableRowCount(page, { count: TOTAL_BREAKFIX_ENTRIES })
})

test('group by state across pages shows correct counts', async ({ page }) => {
    // page_size=3 splits 8 DIAGNOSED rows into: page1=3, page2=3, page3=2
    await page.goto('/monitor?group_by=event_type&page_size=3')
    await expectPageHeader(page)
    await expectTable(page, { ignoreStep: true })

    // Page 1: "8 in group, 3 on current page"
    const table1 = await expectTable(page, { ignoreStep: true })
    const groupP1 = table1.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(groupP1).toBeVisible()
    await expect(
        groupP1.locator('span', { hasText: '8 in group, 3 on current page' })
    ).toBeVisible()

    // Navigate to page 2
    const nextButton = page.locator('nve-icon-button[aria-label="next page"]')
    const page2Response = page.waitForResponse(
        (resp) => resp.url().includes('/monitor') && resp.status() === 200
    )
    await nextButton.click()
    await page2Response
    await expectTable(page, { ignoreStep: true })

    // Page 2: "8 in group, 3 on current page"
    const table2 = await expectTable(page, { ignoreStep: true })
    const groupP2 = table2.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(groupP2).toBeVisible()
    await expect(
        groupP2.locator('span', { hasText: '8 in group, 3 on current page' })
    ).toBeVisible()

    // Navigate to page 3
    const page3Response = page.waitForResponse(
        (resp) => resp.url().includes('/monitor') && resp.status() === 200
    )
    await nextButton.click()
    await page3Response
    await expectTable(page, { ignoreStep: true })

    // Page 3: "8 in group, 2 on current page"
    const table3 = await expectTable(page, { ignoreStep: true })
    const groupP3 = table3.locator('nve-grid-row', {
        has: page.locator('strong:has-text("DIAGNOSED")'),
    })
    await expect(groupP3).toBeVisible()
    await expect(
        groupP3.locator('span', { hasText: '8 in group, 2 on current page' })
    ).toBeVisible()
})

test('screenshot test grouped by state', async ({ page }, testInfo) => {
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)
    await activateGroupBy(page, 'State')
    await takeScreenshot(page, testInfo)
})

// --- Node details tag column filter tests ---
// test-broken-node-001 has 8 history events: 2 from a closed breakfix and 6 from 3 active ones.
// Of those, 3 are DIAGNOSED with signature=test-sig; all 8 have component=GPU.

test('filtering by tag via URL shows only matching rows on node details page', async ({
    page,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(
        `/monitor/node?nodeId=${nodeId}&filter_tag_signature=test-sig`
    )
    await expectPageHeader(page)
    await expectTable(page)
    await expectTableFooterCount(page, { count: 3 })
    await expectActiveFilterTag(page, {
        columnHeader: 'signature',
        filterValue: 'test-sig',
    })
})

test('enabling hidden tag column shows values in cells on node details page', async ({
    page,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)
    const table = await expectTable(page)

    // Enable the component tag column.
    // force: true bypasses the nve-grid overlay that intercepts pointer events on the dropdown.
    await page.locator('#columns-button-node-history-table').click()
    await page
        .locator('[data-col-toggle="tag_component"]')
        .click({ force: true })
    await page.keyboard.press('Escape')

    // component column header should now be visible
    await expect(
        table.locator('nve-grid-header').getByText('component')
    ).toBeVisible()
    await expect(table.locator('nve-grid-row').first()).toContainText('GPU')
})

test('copying node history details confirms with a tooltip', async ({
    page,
    context,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)
    const table = await expectTable(page)

    // A busy page can take longer than the confirmation lasts to fade the
    // tooltip in, so the fade-in here outlasts it.
    await page.addStyleTag({
        content: '[data-testid="shared-tooltip"] { --animation-duration: 2s; }',
    })
    const copyButton = table.getByLabel('Copy Details').first()
    await copyButton.hover()
    await copyButton.click()

    const tooltip = page
        .getByTestId('shared-tooltip')
        .filter({ hasText: 'Copied' })
    await expect(tooltip).toHaveCSS('opacity', '1')
    await expect(tooltip).toHaveText('Copied')
    await expect(page.getByRole('heading', { name: 'Copied' })).toHaveCount(0)
})

test('filtering by tag column interactively works on node details page', async ({
    page,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)
    const table = await expectTable(page)

    // Enable the signature tag column.
    // force: true bypasses the nve-grid overlay that intercepts pointer events on the dropdown.
    await page.locator('#columns-button-node-history-table').click()
    await page
        .locator('[data-col-toggle="tag_signature"]')
        .click({ force: true })
    await page.keyboard.press('Escape')

    // signature column header should now be visible
    await expect(
        table.locator('nve-grid-header').getByText('signature')
    ).toBeVisible()

    // Open the filter dropdown for the signature column and fill in the search text
    await page
        .locator('#filter-button-node-history-table-tag_signature')
        .click()
    await page
        .locator('#filter-dropdown-node-history-table-tag_signature')
        .waitFor({ state: 'visible' })
    await page
        .locator('#filter_dropdown_text_node-history-table_tag_signature')
        .fill('test-sig')
    await page.keyboard.press('Escape')

    await expectActiveFilterTag(page, {
        columnHeader: 'signature',
        filterValue: 'test-sig',
    })
    await expectTableFooterCount(page, { count: 3 })
})

// test to verify the workflow action are blocked when the reason box is empty
test('workflow action modal cannot be confirmed when the reason box is empty', async ({
    page,
    testData,
}) => {
    const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
    await page.goto(`/monitor/node?nodeId=${nodeId}`)
    await expectPageHeader(page)

    // Click Node Actions dropdown and open the restart modal
    await page.locator('nve-button', { hasText: 'Node Actions' }).click()
    await page
        .locator('nve-menu-item', { hasText: 'Restart Breakfix Workflow...' })
        .click()
    await expect(page.locator('nve-dialog')).toBeVisible()
    await expect(
        page.locator('nve-input', { hasText: 'Operation Reason' })
    ).toBeVisible()

    // Click the restart button without filling in the reason and verify validation
    await page.locator('nve-button', { hasText: 'Restart' }).click()
    const input = page.locator('nve-input input[name="reason"]')
    expect(
        await input.evaluate((el: HTMLInputElement) => !el.checkValidity())
    ).toBe(true)
})

test.describe('node actions access control', () => {
    const nodeDetailsPath = (nodeId: string) => `/monitor/node?nodeId=${nodeId}`

    test('node action controls are hidden for viewer', async ({
        page,
        testData,
    }) => {
        const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
        await withRole(page, 'viewer')
        await page.goto(nodeDetailsPath(nodeId))
        await expectPageHeader(page)

        await expect(
            page.getByText('Node Actions', { exact: true })
        ).toHaveCount(0)
    })

    test('workflow and REPL actions are visible for operator when Teleport is not configured', async ({
        page,
        testData,
    }) => {
        const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
        await withRole(page, 'operator')
        await page.goto(nodeDetailsPath(nodeId))
        await expectPageHeader(page)

        await page.getByText('Node Actions', { exact: true }).click()
        await expectNodeActionsDropdown(
            page.locator('#node-actions-dropdown'),
            {
                teleportConsole: false,
            }
        )
    })
})
