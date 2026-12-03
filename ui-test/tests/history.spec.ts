// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Locator, Page, TestInfo } from '@playwright/test'
import { test, expect, takeScreenshot, withUserEmail } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectActiveFilterTag,
    expectTableFooterCount,
    expectTableRowCount,
} from '@/utils/assertions'

function historyRowByID(
    page: Page,
    table: Locator,
    rowID: string | null
): Locator {
    return table.getByTestId('table-row').filter({
        has: page.getByTestId('table-cell').locator(`[data-row-id="${rowID}"]`),
    })
}

function historyUserEmail(testInfo: TestInfo): string {
    return `history-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
}

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(page, historyUserEmail(testInfo))
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/history')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('history events table loads with expected structure', async ({ page }) => {
    await page.goto('/history')
    await expectPageHeader(page)

    const table = await expectTable(page)

    await test.step('table preserves the original default columns', async () => {
        const header = table.getByTestId('table-header')
        for (const label of [
            'ID',
            'Hostname',
            'Occurred At',
            'Breakfix ID',
            'State',
            'Cluster ID',
        ]) {
            await expect
                .soft(header.getByText(label, { exact: true }))
                .toBeVisible()
        }
        // Six data columns plus the row-details and row-actions columns.
        await expect(
            header.getByTestId('table-column').filter({ visible: true })
        ).toHaveCount(8)
        await expect(
            header.getByText('Tag: Ticket', { exact: true })
        ).toBeHidden()
        await expect(
            header.getByText('Tag: Status', { exact: true })
        ).toBeHidden()
        await expect(header.getByText('Details', { exact: true })).toHaveCount(
            0
        )
    })

    await test.step('subrow is collapsible and expandable with accordion icon', async () => {
        const firstRow = table.getByTestId('table-row').first()
        await expect(firstRow).toBeVisible()

        // check the subrow is collapsed by default
        await expect
            .soft(firstRow.getByTestId('table-row-details'))
            .toBeHidden()

        // click the accordion icon to expand the subrow
        await firstRow.getByLabel('Expand row details').click()
        await expect
            .soft(firstRow.getByTestId('table-row-details'))
            .toBeVisible()
        await expect.soft(firstRow.getByText('Tags')).toBeVisible()
        // verify tags from history.spec.ts.go (cluster excluded from subrow; model and reason/component shown)
        const subrowContent = firstRow.getByTestId('table-row-details')
        await expect.soft(subrowContent.getByText('test-model')).toBeVisible()
        await expect
            .soft(subrowContent.getByText(/reason|component/))
            .toBeVisible()

        // click the accordion icon to collapse the subrow
        await firstRow.getByLabel('Expand row details').click()
        await expect
            .soft(firstRow.getByTestId('table-row-details'))
            .toBeHidden()

        // click the expand tags icon to expand all rows
        await table.getByLabel('Expand or collapse all row details').click()
        const rowLocators = await table.getByTestId('table-row').all()
        for (const row of rowLocators) {
            await expect
                .soft(row.getByTestId('table-row-details'))
                .toBeVisible()
        }

        // click the icon to collapse all rows
        await table.getByLabel('Expand or collapse all row details').click()
        for (const row of rowLocators) {
            await expect.soft(row.getByTestId('table-row-details')).toBeHidden()
        }
    })

    await test.step('expanded subrow persists after sorting', async () => {
        const firstRow = table.getByTestId('table-row').first()
        const rowId = await firstRow
            .getByLabel('Expand row details')
            .getAttribute('data-row-id')
        await firstRow.getByLabel('Expand row details').click()
        await expect
            .soft(firstRow.getByTestId('table-row-details'))
            .toBeVisible()

        // Wait for the sorted response before interacting with the preserved subrow.
        const sortButton = table
            .getByTestId('table-header')
            .getByTestId('table-column')
            .filter({ hasText: 'Occurred At' })
            .getByTestId('column-sort')
        await sortButton.click()
        await expect(sortButton).toHaveAttribute('sort', 'ascending')
        await expect(table).not.toHaveAttribute('aria-busy', 'true')
        const expandedRow = historyRowByID(page, table, rowId).first()
        await expect(expandedRow).toBeVisible()
        await expect
            .soft(expandedRow.getByTestId('table-row-details'))
            .toBeVisible()

        // collapse it after the test
        await expandedRow.getByLabel('Expand row details').click()
        await expect
            .soft(expandedRow.getByTestId('table-row-details'))
            .toBeHidden()
    })
})

test('filtering by tag column via URL shows only matching rows', async ({
    page,
}) => {
    // Both seeded events have model=test-model; scoping by cluster_id avoids interference from other data
    await page.goto(
        '/history?filter_cluster_id=test-cluster&filter_tag_model=test-model'
    )
    await expectPageHeader(page)
    await expectTable(page)
    await expectTableFooterCount(page, { count: 2 })
    await expectActiveFilterTag(page, {
        columnHeader: 'model',
        filterValue: 'test-model',
    })
})

test('enabling hidden tag column shows tag values in cells', async ({
    page,
}) => {
    await page.goto('/history?filter_cluster_id=test-cluster')
    await expectPageHeader(page)
    const table = await expectTable(page)

    await setHistoryColumns(page, ['Tag: Model'], true)

    // model column header should now be visible
    await expect(historyColumn(page, 'Tag: Model')).toBeVisible()

    // all visible rows should show the test-model value
    const rows = table.getByTestId('table-row')
    await expect(rows.first()).toContainText('test-model')
})

test('filtering by tag column interactively works', async ({ page }) => {
    // Widen the viewport so the reason tag column filter button is not covered
    // by pinned columns (row actions + subrow accordion).
    await page.setViewportSize({ width: 1600, height: 900 })

    // Only the ENTERED_BREAKFIX event has a reason tag
    await page.goto('/history?filter_cluster_id=test-cluster')
    await expectPageHeader(page)
    const table = await expectTable(page)

    await setHistoryColumns(page, ['Tag: Reason'], true)

    // reason column header should now be visible
    await expect(historyColumn(page, 'Tag: Reason')).toBeVisible()

    // Open the filter dropdown for the reason column
    await table.getByLabel('Filter Tag: Reason', { exact: true }).click()
    await expect(
        page.getByLabel('Tag: Reason filter options', { exact: true })
    ).toHaveCSS('opacity', '1')
    await page
        .getByPlaceholder('Filter Tag: Reason...', { exact: true })
        .fill('Test history event for UI tests')
    await page
        .getByPlaceholder('Filter Tag: Reason...', { exact: true })
        .press('Enter')
    await page.keyboard.press('Escape')

    // verify the active filter tag and row count
    await expectActiveFilterTag(page, {
        columnHeader: 'reason',
        filterValue: 'Test history event for UI tests',
    })
    await expectTableFooterCount(page, { count: 1 })
})

test('history table keeps subrow expanded across pagination', async ({
    page,
}) => {
    await page.goto(
        '/history?filter_cluster_id=test-cluster&page_size=1&page=1'
    )
    await expectPageHeader(page)
    const table = await expectTable(page)
    await expectTableRowCount(page, { count: 1 })

    const firstRow = table.getByTestId('table-row').first()
    const rowId = await firstRow
        .getByLabel('Expand row details')
        .getAttribute('data-row-id')
    expect(rowId).toBeTruthy()

    await firstRow.getByLabel('Expand row details').click()
    await expect.soft(firstRow.getByTestId('table-row-details')).toBeVisible()
    await expect(page).toHaveURL(/expand_subrow=%5B/)

    const footer = table.getByTestId('table-footer')
    await footer.getByLabel('next page').click()
    await expectTableRowCount(page, { count: 1 })

    await footer.getByLabel('previous page').click()
    await expectTableRowCount(page, { count: 1 })

    const rowAfterReturn = historyRowByID(page, table, rowId).first()
    await expect
        .soft(rowAfterReturn.getByTestId('table-row-details'))
        .toBeVisible()

    await rowAfterReturn.getByLabel('Expand row details').click()
    await expect
        .soft(rowAfterReturn.getByTestId('table-row-details'))
        .toBeHidden()
})

test('history table expand_subrow query expands row on load and survives sort reversal', async ({
    page,
}) => {
    await page.goto('/history?filter_cluster_id=test-cluster')
    await expectPageHeader(page)
    const table = await expectTable(page)
    const rowId = await table
        .getByLabel('Expand row details')
        .first()
        .getAttribute('data-row-id')
    expect(rowId).toBeTruthy()

    const expandParam = encodeURIComponent(JSON.stringify([rowId]))
    await page.goto(
        `/history?filter_cluster_id=test-cluster&expand_subrow=${expandParam}`
    )
    await expectPageHeader(page)
    const tableLoaded = await expectTable(page)
    const expandedRow = historyRowByID(page, tableLoaded, rowId).first()
    await expect
        .soft(expandedRow.getByTestId('table-row-details'))
        .toBeVisible()

    const occurredAtSort = tableLoaded
        .getByTestId('table-header')
        .getByTestId('table-column')
        .filter({ hasText: 'Occurred At' })
        .getByTestId('column-sort')
    await occurredAtSort.click()
    await expect(
        tableLoaded.getByLabel('Expand row details', { exact: true }).first()
    ).not.toHaveAttribute('data-row-id', rowId!)
    await expect
        .soft(
            historyRowByID(page, tableLoaded, rowId)
                .first()
                .getByTestId('table-row-details')
        )
        .toBeVisible()
    await occurredAtSort.click()
    await expect(
        tableLoaded.getByLabel('Expand row details', { exact: true }).first()
    ).toHaveAttribute('data-row-id', rowId!)
    await expect
        .soft(
            historyRowByID(page, tableLoaded, rowId)
                .first()
                .getByTestId('table-row-details')
        )
        .toBeVisible()

    await historyRowByID(page, tableLoaded, rowId)
        .first()
        .getByLabel('Expand row details')
        .click()
    await expect
        .soft(
            historyRowByID(page, tableLoaded, rowId)
                .first()
                .getByTestId('table-row-details')
        )
        .toBeHidden()
})

test('history table expand_subrow in URL overwrites stale accordion sessionStorage', async ({
    page,
}) => {
    await page.goto('/history?filter_cluster_id=test-cluster')
    await expectPageHeader(page)
    const table = await expectTable(page)
    const rowId = await table
        .getByLabel('Expand row details')
        .first()
        .getAttribute('data-row-id')
    expect(rowId).toBeTruthy()

    await page.evaluate((storageKey: string) => {
        sessionStorage.setItem(
            storageKey,
            JSON.stringify({
                isToggleAll: false,
                toggledIDs: ['stale-nonexistent-row-id'],
                urlSig: '0|',
            })
        )
    }, 'table-accordion-node-history')

    const expandParam = encodeURIComponent(JSON.stringify([rowId]))
    await page.goto(
        `/history?filter_cluster_id=test-cluster&expand_subrow=${expandParam}`
    )
    await expectPageHeader(page)
    const tableAfter = await expectTable(page)
    await expect
        .soft(
            historyRowByID(page, tableAfter, rowId)
                .first()
                .getByTestId('table-row-details')
        )
        .toBeVisible()

    await historyRowByID(page, tableAfter, rowId)
        .first()
        .getByLabel('Expand row details')
        .click()
    await expect
        .soft(
            historyRowByID(page, tableAfter, rowId)
                .first()
                .getByTestId('table-row-details')
        )
        .toBeHidden()
})

for (const groupBy of ['', 'event_type']) {
    test(`history tag columns reveal and copy full values in ${groupBy ? 'grouped' : 'flat'} views`, async ({
        page,
        context,
        testData,
    }, testInfo) => {
        const hostname = testData['HISTORY_HOSTNAME']
        await context.grantPermissions(['clipboard-read', 'clipboard-write'])

        await test.step(
            groupBy ? 'grouped events' : 'flat events',
            async () => {
                await page.goto(
                    `/history?filter_hostname=${hostname}&group_by=${groupBy}`
                )
                const table = await expectTable(page)
                await expectTableFooterCount(page, { count: 2 })

                await setHistoryColumns(
                    page,
                    ['Tag: Reason', 'Tag: Note', 'Tag: Ticket', 'Tag: Status'],
                    true
                )

                for (const label of [
                    'ID',
                    'Occurred At',
                    'Breakfix ID',
                    'State',
                    'Cluster ID',
                    'Tag: Ticket',
                    'Tag: Status',
                ]) {
                    await expect(
                        table.getByLabel(`Copy ${label}`, { exact: true })
                    ).toHaveCount(0)
                }
                await expect(
                    table.getByLabel('Copy Hostname', { exact: true }).first()
                ).toBeVisible()

                const ticketLink = table.getByRole('link', {
                    name: testData['HISTORY_TICKET'],
                    exact: true,
                })
                await expect
                    .soft(ticketLink)
                    .toHaveAttribute('href', testData['HISTORY_TICKET_URL'])
                await expect
                    .soft(ticketLink)
                    .toHaveAttribute('target', '_blank')
                await expect
                    .soft(ticketLink)
                    .toHaveAttribute('rel', 'noopener noreferrer')

                for (const { label, value, truncated } of [
                    {
                        label: 'Tag: Reason',
                        value: testData['HISTORY_REASON'],
                        truncated: true,
                    },
                    {
                        label: 'Tag: Note',
                        value: testData['HISTORY_NOTE'],
                        truncated: false,
                    },
                ]) {
                    const cell = table.getByTestId('table-cell').filter({
                        has: page.getByText(value, { exact: true }),
                    })
                    await expect(cell).toContainText(value)
                    // Navigation can replace a cell under a stationary pointer.
                    await page.mouse.move(0, 0)
                    const textRegion = cell.getByTestId('table-cell-text')
                    const text = textRegion.getByText(value, { exact: true })
                    await text.hover()
                    const bounds = (await textRegion.boundingBox())!
                    const textBounds = (await text.boundingBox())!
                    expect
                        .soft(bounds.height)
                        .toBeGreaterThan(textBounds.height)
                    if (!truncated) {
                        expect
                            .soft(bounds.width)
                            .toBeGreaterThan(textBounds.width)
                    }
                    if (truncated) {
                        const tooltip = page
                            .getByTestId('shared-tooltip')
                            .filter({ hasText: value })
                        await expect(tooltip).toHaveCSS('opacity', '1')
                        await expect(tooltip).toHaveText(value)
                        for (const position of [
                            { x: 2, y: 2 },
                            { x: bounds.width - 2, y: bounds.height - 2 },
                        ]) {
                            await textRegion.hover({ position })
                            await expect.soft(tooltip).toHaveCSS('opacity', '1')
                        }
                    } else {
                        for (const tooltip of await page
                            .getByTestId('shared-tooltip')
                            .all()) {
                            await expect(tooltip).toHaveCSS('opacity', '0')
                        }
                    }
                    const copyButton = cell.getByLabel(`Copy ${label}`, {
                        exact: true,
                    })
                    await copyButton.hover()
                    await expect
                        .soft(
                            copyButton.getByText(`Copy ${label}`, {
                                exact: true,
                            })
                        )
                        .toHaveCSS('opacity', '1')
                    if (truncated) {
                        await expect
                            .soft(
                                page
                                    .getByTestId('shared-tooltip')
                                    .filter({ hasText: value })
                            )
                            .toHaveCSS('opacity', '0')
                    }
                    await copyButton.click()
                    const confirmation = page
                        .getByTestId('shared-tooltip')
                        .and(page.locator('#maestro-copy-tooltip'))
                    await expect.soft(confirmation).toHaveCSS('opacity', '1')
                    await expect.soft(confirmation).toHaveText('Copied')
                    await expect
                        .soft(confirmation)
                        .not.toHaveAttribute('hidden')
                    await expect
                        .soft(
                            copyButton.getByText(`Copy ${label}`, {
                                exact: true,
                            })
                        )
                        .toHaveCount(0)
                    await page.mouse.move(0, 0)
                    await expect.soft(confirmation).toHaveCSS('opacity', '0')
                    await expect
                        .soft(confirmation)
                        .toHaveJSProperty('anchor', '')
                    await expect
                        .poll(async () => {
                            return page.evaluate(() =>
                                navigator.clipboard.readText()
                            )
                        })
                        .toBe(value)
                }
                if (!groupBy) {
                    await test.step('hover and keyboard focus independently keep the text tooltip open', async () => {
                        const cell = table
                            .getByTestId('table-cell')
                            .filter({
                                has: page.getByRole('link', {
                                    name: hostname,
                                    exact: true,
                                }),
                            })
                            .first()
                        const textRegion = cell.getByTestId('table-cell-text')
                        const link = textRegion.getByRole('link', {
                            name: hostname,
                            exact: true,
                        })
                        const tooltip = page
                            .getByTestId('shared-tooltip')
                            .and(
                                page.locator(
                                    '#table-copy-tooltip-node-history-hostname'
                                )
                            )
                        await link.focus()
                        await textRegion.hover({ position: { x: 2, y: 2 } })
                        await expect(tooltip).toHaveCSS('opacity', '1')
                        const outsideLink = page.getByRole('link', {
                            name: 'Remediation Orchestrator',
                            exact: true,
                        })
                        await outsideLink.focus()
                        await expect.soft(tooltip).toHaveCSS('opacity', '1')
                        await page.mouse.move(0, 0)
                        await expect.soft(tooltip).toHaveCSS('opacity', '0')
                        await expect
                            .soft(tooltip)
                            .toHaveJSProperty('anchor', '')

                        await link.focus()
                        await textRegion.hover({ position: { x: 2, y: 2 } })
                        await expect(tooltip).toHaveCSS('opacity', '1')
                        await page.mouse.move(0, 0)
                        await expect.soft(tooltip).toHaveCSS('opacity', '1')
                        await outsideLink.focus()
                        await expect.soft(tooltip).toHaveCSS('opacity', '0')
                        await expect
                            .soft(tooltip)
                            .toHaveJSProperty('anchor', '')

                        await textRegion.hover()
                        await expect(tooltip).toHaveCSS('opacity', '1')
                        await cell
                            .locator(
                                'nve-icon-button[icon-name="filter-stroke"]'
                            )
                            .hover()
                        const filterTooltip = page
                            .getByTestId('shared-tooltip')
                            .filter({ hasText: `Unfilter by "${hostname}"` })
                        await expect
                            .soft(filterTooltip)
                            .toHaveCSS('opacity', '1')
                        await expect.soft(tooltip).toHaveCSS('opacity', '0')
                        await textRegion.hover()
                        await expect.soft(tooltip).toHaveCSS('opacity', '1')
                        await expect
                            .soft(filterTooltip)
                            .toHaveCSS('opacity', '0')
                    })
                }
                await takeScreenshot(page, testInfo)
            }
        )
    })
}

for (const groupBy of ['', 'event_type']) {
    test(`history tooltips move between rows and yield to copy hints while text retains focus in ${groupBy ? 'grouped' : 'flat'} views`, async ({
        page,
        context,
        testData,
    }) => {
        await context.grantPermissions(['clipboard-read', 'clipboard-write'])
        await test.step(
            groupBy ? 'grouped events' : 'flat events',
            async () => {
                await page.goto(`/history?group_by=${groupBy}`)
                const table = await expectTable(page)
                const regions = table
                    .getByTestId('table-cell-text')
                    .and(
                        page.locator(
                            '[data-shared-tooltip-id="table-copy-tooltip-node-history-hostname"]'
                        )
                    )
                const firstLink = page.getByRole('link', {
                    name: testData['HISTORY_HOSTNAME'],
                    exact: true,
                })
                const first = regions.filter({ has: firstLink }).first()
                const second = regions.filter({ hasNot: firstLink }).first()
                const link = first.getByRole('link')
                await expect(link).toBeVisible()
                await expect(second.getByRole('link')).toBeVisible()
                const firstValue = (await link.textContent())!.trim()
                const secondValue = (await second
                    .getByRole('link')
                    .textContent())!.trim()
                expect(secondValue).not.toBe(firstValue)
                const tooltip = page
                    .getByTestId('shared-tooltip')
                    .and(
                        page.locator(
                            '#table-copy-tooltip-node-history-hostname'
                        )
                    )

                await page.mouse.move(0, 0)
                await first.click({ position: { x: 2, y: 2 } })
                await page.keyboard.press('Tab')
                await first.hover()
                await expect(tooltip).toHaveCSS('opacity', '1')
                await page.mouse.move(0, 0)
                await expect(tooltip).toHaveCSS('opacity', '1')
                await expect(link).toBeFocused()
                await second.hover({ position: { x: 2, y: 2 } })
                await expect(tooltip).toHaveCSS('opacity', '1')
                await expect.soft(tooltip).toHaveText(secondValue)
                await expect
                    .configure({ soft: true })
                    .poll(async () => {
                        const tip = (await tooltip.boundingBox())!
                        const target = (await second.boundingBox())!
                        return Math.abs(tip.y + tip.height - target.y)
                    })
                    .toBeLessThanOrEqual(2)
                await expect.soft(link).toBeFocused()

                await page.mouse.move(0, 0)
                await expect(tooltip).toHaveCSS('opacity', '1')
                await expect.soft(tooltip).toHaveText(firstValue)
                await expect
                    .configure({ soft: true })
                    .poll(async () => {
                        const tip = (await tooltip.boundingBox())!
                        const target = (await first.boundingBox())!
                        return Math.abs(tip.y + tip.height - target.y)
                    })
                    .toBeLessThanOrEqual(2)

                await first.hover()
                const copy = table
                    .getByTestId('table-cell')
                    .filter({ has: firstLink })
                    .first()
                    .getByLabel('Copy Hostname', { exact: true })
                await copy.hover()
                await expect(
                    copy.getByText('Copy Hostname', { exact: true })
                ).toHaveCSS('opacity', '1')
                await expect.soft(link).toBeFocused()
                await expect.soft(tooltip).toHaveCSS('opacity', '0')
                await expect.soft(tooltip).toHaveJSProperty('anchor', '')
                await page.keyboard.press('Tab')
                await expect(copy).toBeFocused()
                await page.keyboard.press('Shift+Tab')
                await expect(link).toBeFocused()
                await expect(tooltip).toHaveCSS('opacity', '1')
                await expect.soft(tooltip).toHaveText(firstValue)
                await expect
                    .soft(copy.getByText('Copy Hostname', { exact: true }))
                    .toHaveCSS('opacity', '0')

                await page.mouse.move(0, 0)
                await copy.hover()
                await expect(
                    copy.getByText('Copy Hostname', { exact: true })
                ).toHaveCSS('opacity', '1')
                await expect.soft(tooltip).toHaveCSS('opacity', '0')
                await copy.click()
                const confirmation = page
                    .getByTestId('shared-tooltip')
                    .and(page.locator('#maestro-copy-tooltip'))
                await expect.soft(confirmation).toHaveCSS('opacity', '1')
                await expect.soft(confirmation).toHaveText('Copied')
                await page.mouse.move(0, 0)
                await first.hover()
                await expect(tooltip).toHaveCSS('opacity', '1')
                await page.keyboard.press('Escape')
                await expect.soft(tooltip).toHaveCSS('opacity', '0')
                await expect.soft(tooltip).toHaveJSProperty('anchor', '')
            }
        )
    })
}

function historyColumn(page: Page, label: string) {
    return page.getByTestId('table-column').filter({
        has: page.getByText(label, { exact: true }),
    })
}

async function expectHistoryLayout(page: Page, overflow: boolean) {
    const grid = page.getByTestId('table-grid')
    const firstRow = grid.getByTestId('table-row').first()
    await expect
        .poll(async () => {
            const columns = await grid
                .getByTestId('table-column')
                .filter({ visible: true })
                .evaluateAll((elements) => {
                    return elements.map((element) => {
                        const { left, right, width } =
                            element.getBoundingClientRect()
                        return { left, right, width }
                    })
                })
            const cells = await firstRow
                .getByTestId('table-cell')
                .filter({ visible: true })
                .evaluateAll((elements) => {
                    return elements.map((element) => {
                        const { left, width } = element.getBoundingClientRect()
                        return { left, width }
                    })
                })
            const bounds = await grid.boundingBox()
            if (!bounds) return null
            const available = bounds.width
            const width =
                Math.max(
                    ...columns.map((column) => {
                        return column.right
                    })
                ) -
                Math.min(
                    ...columns.map((column) => {
                        return column.left
                    })
                )
            return {
                fills: width >= available - 2,
                overflow: width > available + 2,
                aligned:
                    columns.length === cells.length &&
                    columns.every((column, index) => {
                        // NVE adds 1px of header padding.
                        return (
                            Math.abs(column.left - cells[index].left) <= 2 &&
                            Math.abs(column.width - cells[index].width) <= 2
                        )
                    }),
            }
        })
        .toEqual({ fills: true, overflow, aligned: true })
}

test('history uses fixed columns with a single filler and horizontal scrolling', async ({
    page,
    testData,
}, testInfo) => {
    for (const groupBy of ['', 'event_type']) {
        await page.setViewportSize({ width: 2000, height: 1000 })
        await page.goto(
            `/history?filter_hostname=${testData['HISTORY_HOSTNAME']}&group_by=${groupBy}`
        )
        await expectTable(page)
        await expectHistoryLayout(page, false)
        await setHistoryColumns(page, ['Tag: Reason', 'Tag: Note'], true)
        await expectHistoryLayout(page, false)
        await takeScreenshot(page, testInfo)

        await page.setViewportSize({ width: 1000, height: 1000 })
        await expectHistoryLayout(page, true)

        const firstColumn = historyColumn(page, 'ID')
        const beforeScroll = (await firstColumn.boundingBox())!.x
        await page.getByTestId('table-grid').hover()
        await page.mouse.wheel(1200, 0)
        await expect
            .poll(async () => {
                return (await firstColumn.boundingBox())!.x
            })
            .toBeLessThan(beforeScroll)

        await page.setViewportSize({ width: 2000, height: 1000 })
        await expectHistoryLayout(page, false)
    }
})

async function setHistoryColumns(
    page: Page,
    labels: string[],
    visible: boolean
): Promise<void> {
    await page.getByLabel('Hide columns', { exact: true }).click()
    const dropdown = page.getByLabel('Column visibility', { exact: true })
    await expect(dropdown).toHaveCSS('opacity', '1')
    for (const label of labels) {
        const toggle = dropdown.getByText(label, { exact: true })
        const selected = (await toggle.getAttribute('selected')) !== null
        if (selected !== visible) {
            await toggle.click()
        }
    }
    await page.keyboard.press('Escape')
    await expect(dropdown).toHaveCSS('opacity', '0')
}

async function resizeHistoryColumn(
    page: Page,
    label: string,
    delta: number
): Promise<number> {
    const column = historyColumn(page, label)
    const handle = column.getByTestId('column-resize-handle')
    await handle.hover()
    const before = (await column.boundingBox())!.width
    const box = (await handle.boundingBox())!
    await page.mouse.down()
    await page.mouse.move(
        box.x + box.width / 2 + delta,
        box.y + box.height / 2,
        { steps: 5 }
    )
    const preferenceSaved = page.waitForResponse((response) => {
        return (
            response.url().includes('/api/v1/preferences/table/node-history') &&
            response.request().method() === 'PUT' &&
            response.status() === 204
        )
    })
    await page.mouse.up()
    await preferenceSaved
    const expected = Math.round(before + delta)
    await expect(column).toHaveAttribute('width', `${expected}px`)
    return expected
}

test('history resizing preserves chosen widths across sorting, hidden tags, reloads and reset', async ({
    page,
    testData,
}) => {
    await page.setViewportSize({ width: 2000, height: 1000 })
    await page.goto(`/history?filter_hostname=${testData['HISTORY_HOSTNAME']}`)
    const table = await expectTable(page)
    const idColumn = historyColumn(page, 'ID')
    const idWidth = await resizeHistoryColumn(page, 'ID', 90)
    await expect(idColumn).toHaveAttribute('width', `${idWidth}px`)

    const firstID = table
        .getByTestId('table-row')
        .first()
        .getByTestId('table-cell')
        .filter({ visible: true })
        .first()
    const initialID = await firstID.textContent()
    await historyColumn(page, 'Occurred At').getByTestId('column-sort').click()
    await expect(firstID).not.toHaveText(initialID!)
    await expect(idColumn).toHaveAttribute('width', `${idWidth}px`)

    await setHistoryColumns(page, ['Tag: Reason'], true)
    const reasonColumn = historyColumn(page, 'Tag: Reason')
    const reasonWidth = await resizeHistoryColumn(page, 'Tag: Reason', 350)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await setHistoryColumns(page, ['Tag: Reason'], false)
    await expect.soft(reasonColumn).toHaveCount(0)
    await setHistoryColumns(page, ['Tag: Reason'], true)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await expect(idColumn).toHaveAttribute('width', `${idWidth}px`)

    await page.reload()
    await expectTable(page)
    await expect(idColumn).toHaveAttribute('width', `${idWidth}px`)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await page.goto(
        `/history?filter_hostname=${testData['HISTORY_HOSTNAME']}&group_by=event_type`
    )
    await expectTable(page)
    await expect(idColumn).toHaveAttribute('width', `${idWidth}px`)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    const clusterColumn = historyColumn(page, 'Cluster ID')
    const clusterWidth = await resizeHistoryColumn(page, 'Cluster ID', -100)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await page.reload()
    await expectTable(page)
    await expect(clusterColumn).toHaveAttribute('width', `${clusterWidth}px`)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await page.goto('/monitor')
    await expectTable(page)
    await page.goto('/history')
    await expectTable(page)
    await expect(clusterColumn).toHaveAttribute('width', `${clusterWidth}px`)
    await expect(reasonColumn).toHaveAttribute('width', `${reasonWidth}px`)
    await page
        .getByLabel('Reset column widths to defaults', { exact: true })
        .click()
    await expect(idColumn).toHaveAttribute('width', '120px')
    await expect(reasonColumn).toHaveAttribute('width', '160px')
    await expectHistoryLayout(page, false)
    await expect
        .poll(async () =>
            page.evaluate(() =>
                localStorage.getItem('table-col-widths-node-history')
            )
        )
        .toBeNull()
})

for (const groupBy of ['', 'event_type']) {
    test(`history deferred details initialize on demand in ${groupBy ? 'grouped' : 'flat'} views`, async ({
        page,
        context,
        testData,
    }, testInfo) => {
        const hostname = testData['HISTORY_HOSTNAME']
        await context.grantPermissions(['clipboard-read', 'clipboard-write'])
        let detailRequests = 0
        await page.route(
            '**/deferred-details-fixture',
            async function fulfillDetail(route) {
                detailRequests++
                await route.fulfill({
                    contentType: 'text/html',
                    body: `Loaded detail ${detailRequests}`,
                })
            }
        )
        await page.route(
            function isHistoryRequest(url) {
                return (
                    url.pathname === '/history' &&
                    url.searchParams.get('filter_hostname') === hostname
                )
            },
            async function addHTMXFixture(route) {
                // Fetching here bypasses the identity route registered in beforeEach.
                const response = await route.fetch({
                    headers: {
                        ...route.request().headers(),
                        'X-Test-User-Email': historyUserEmail(testInfo),
                    },
                })
                const body = await response.text()
                const template = '<template data-role="subrow-template">'
                expect(body).toContain(template)
                await route.fulfill({
                    response,
                    body: body.replace(
                        template,
                        `${template}<button aria-label="Load detail fixture" hx-get="/deferred-details-fixture" hx-target="this" hx-swap="innerHTML">Load detail fixture</button>`
                    ),
                })
            }
        )
        await page.goto(
            `/history?filter_hostname=${hostname}&group_by=${groupBy}`
        )
        const table = await expectTable(page)
        const header = table.getByTestId('table-header')
        const footer = table.getByTestId('table-footer')
        const rows = table.getByTestId('table-row')
        await expect(rows).toHaveCount(2)
        await expect
            .soft(table.getByRole('button', { name: 'Load detail fixture' }))
            .toHaveCount(0)
        await expect.soft(table.getByLabel('Copy all tags')).toHaveCount(0)
        const firstRow = rows.first()
        const toggle = firstRow.getByLabel('Expand row details')
        const details = firstRow.getByTestId('table-row-details')
        await toggle.click()
        await expect(details).toBeVisible()
        await expect.soft(header).toBeInViewport({ ratio: 1 })
        await expect.soft(footer).toBeInViewport({ ratio: 1 })
        const load = details.getByRole('button', {
            name: 'Load detail fixture',
        })
        await expect(load).toBeInViewport({ ratio: 1 })
        await load.click()
        await expect(load).toHaveText('Loaded detail 1')
        expect.soft(detailRequests).toBe(1)
        await details.getByLabel('Copy all tags').click()
        await expect
            .configure({ soft: true })
            .poll(async function readCopiedTags() {
                return page.evaluate(function readClipboard() {
                    return navigator.clipboard.readText()
                })
            })
            .toContain('status:')
        await expect
            .soft(rows.last().getByLabel('Copy all tags'))
            .toHaveCount(0)
        await toggle.click()
        await expect(details).toBeHidden()
        await toggle.click()
        await expect(load).toHaveText('Loaded detail 1')
        await expect(load).toBeInViewport({ ratio: 1 })
        await load.click()
        await expect(load).toHaveText('Loaded detail 2')
        expect.soft(detailRequests).toBe(2)
        await expect.soft(header).toBeInViewport({ ratio: 1 })
        await expect.soft(footer).toBeInViewport({ ratio: 1 })
        await table.getByLabel('Expand or collapse all row details').click()
        for (const row of await rows.all()) {
            await expect
                .soft(row.getByTestId('table-row-details'))
                .toBeVisible()
            await expect.soft(row.getByLabel('Copy all tags')).toHaveCount(1)
        }
        await expect.soft(header).toBeInViewport({ ratio: 1 })
        await expect.soft(footer).toBeInViewport({ ratio: 1 })
    })
}
