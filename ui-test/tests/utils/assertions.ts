// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@/utils/fixtures'
import type { Locator, Page } from '@playwright/test'

export async function expectPageHeader(page: Page): Promise<void> {
    await expect(page.locator('nve-page-header')).toBeVisible()
}

export async function expectNodeActionsDropdown(
    dropdown: Locator,
    options: { teleportConsole: boolean }
): Promise<void> {
    for (const action of [
        'Restart Breakfix Workflow...',
        'Cancel Breakfix Workflow...',
        'Execute Bash on Node...',
        'Drain for Breakfix...',
    ]) {
        await expect
            .soft(dropdown.getByText(action, { exact: true }))
            .toHaveCount(1)
    }

    await expect
        .soft(dropdown.getByText('Teleport Console...', { exact: true }))
        .toHaveCount(options.teleportConsole ? 1 : 0)
}

export async function expectLineChart(
    page: Page,
    options: { title: string; ignoreStep?: boolean }
): Promise<Locator> {
    const { title } = options

    async function fn(): Promise<Locator> {
        const chart = page.locator('nve-card', {
            has: page.getByRole('heading', { name: title, exact: true }),
        })
        await expect(chart).toBeVisible()
        await expect(chart.locator('canvas')).toBeVisible()
        return chart
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect line chart "${title}" to be visible`, fn)
}

export async function expectBarChart(
    page: Page,
    options: { title: string; ignoreStep?: boolean }
): Promise<Locator> {
    const { title } = options

    async function fn(): Promise<Locator> {
        const chart = page.locator('nve-card', {
            has: page.getByRole('heading', { name: title, exact: true }),
        })
        await expect(chart).toBeVisible()
        await expect(chart.locator('canvas')).toBeVisible()
        return chart
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect bar chart "${title}" to be visible`, fn)
}

export async function expectPieChart(
    page: Page,
    options: { title: string; ignoreStep?: boolean }
): Promise<Locator> {
    const { title } = options

    async function fn(): Promise<Locator> {
        const chart = page.locator('nve-card', {
            has: page.getByRole('heading', { name: title, exact: true }),
        })
        await expect(chart).toBeVisible()
        await expect(chart.locator('canvas')).toBeVisible()
        return chart
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect pie chart "${title}" to be visible`, fn)
}

export async function expectChartLegend(
    chartLocator: Locator,
    options: { items: string[]; ignoreStep?: boolean }
): Promise<Locator> {
    const { items } = options

    async function fn(): Promise<Locator> {
        const legend = chartLocator.getByRole('list', { name: 'Chart legend' })
        await expect(legend).toBeVisible()
        for (const item of items) {
            await expect
                .soft(legend.getByRole('button', { name: item }))
                .toBeVisible()
        }
        return legend
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect chart legend with items: ${items.join(', ')}`, fn)
}

export async function expectDialog(
    page: Page,
    options: { ignoreStep?: boolean } & (
        | { header: string; content?: string }
        | { header?: string; content: string }
    )
): Promise<Locator> {
    const { header, content } = options

    async function fn(): Promise<Locator> {
        let dialog = page.locator('nve-dialog:popover-open')

        if (header) {
            dialog = dialog.filter({
                has: page
                    .locator('nve-dialog-header')
                    .filter({ hasText: header }),
            })
        }

        if (content) {
            dialog = dialog.filter({ hasText: content })
        }

        await expect(dialog).toHaveCSS('opacity', '1')
        return dialog
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              `expect dialog${header ? ` with header "${header}"` : ''}${content ? ` with content "${content}"` : ''} to be visible`,
              fn
          )
}

export async function expectTable(
    page: Page,
    options: {
        tableSelector?: string
        hidden?: boolean
        ignoreStep?: boolean
    } = {}
): Promise<Locator> {
    const { tableSelector = '.table-component', hidden = false } = options

    async function fn(): Promise<Locator> {
        const locator = page.locator(tableSelector)
        await expect(locator).toBeVisible({ visible: !hidden })
        return locator
    }

    return options.ignoreStep
        ? fn()
        : test.step('expect table to be visible', fn)
}

export async function expectMonitorColumnWidthsPersistAndReset(
    page: Page,
    options: { ticketColumnsEnabled: boolean }
): Promise<void> {
    await page.setViewportSize({ width: 1800, height: 1000 })
    await page.goto('/monitor')
    await expectPageHeader(page)
    await expectTable(page)

    const grid = page.getByTestId('table-grid')
    const columns = grid.getByTestId('table-column')
    const serialColumn = columns.filter({
        has: page.getByText('Serial', { exact: true }),
    })
    const stateColumn = columns.filter({
        has: page.getByText('State', { exact: true }),
    })
    const reset = page.getByLabel('Reset column widths to defaults', {
        exact: true,
    })

    for (const label of ['Ticket', 'Ticket Status']) {
        const header = columns.getByText(label, { exact: true })
        if (options.ticketColumnsEnabled) {
            await expect.soft(header).toBeVisible()
        } else {
            await expect.soft(header).toHaveCount(0)
        }
    }

    const resizeColumn = async function resizeColumn(
        column: typeof serialColumn,
        horizontalDelta: number
    ) {
        const handle = column.locator('[data-col-resize-handle]')
        const box = await handle.boundingBox()
        expect(box).not.toBeNull()

        await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2)
        await page.mouse.down()
        await page.mouse.move(
            box!.x + box!.width / 2 + horizontalDelta,
            box!.y + box!.height / 2
        )
        const preferenceSaved = page.waitForResponse((response) => {
            return (
                response.url().includes('/api/v1/preferences/table/') &&
                response.request().method() === 'PUT' &&
                response.status() === 204
            )
        })
        await page.mouse.up()
        await preferenceSaved
    }

    await test.step('resized widths survive reload', async () => {
        await resizeColumn(serialColumn, 80)
        await resizeColumn(stateColumn, 80)

        await expect(serialColumn).toHaveAttribute('width', '240px')
        await expect(stateColumn).toHaveAttribute('width', '280px')

        await page.reload()
        await expectPageHeader(page)
        await expectTable(page)

        await expect.soft(serialColumn).toHaveAttribute('width', '240px')
        await expect.soft(stateColumn).toHaveAttribute('width', '280px')
    })

    for (const width of [1800, 2600]) {
        await test.step(`reset restores defaults and fills a ${width}px viewport`, async () => {
            await page.setViewportSize({ width, height: 1000 })
            await reset.click()
            await expect.soft(serialColumn).toHaveAttribute('width', '160px')
            await expect.soft(stateColumn).toHaveAttribute('width', '200px')
            await expect
                .configure({ soft: true })
                .poll(function rightEdgeGap() {
                    return grid.evaluate(function measureGap(element) {
                        const scrollbox =
                            element.shadowRoot!.querySelector<HTMLElement>(
                                '[part="_scrollbox"]'
                            )!
                        const lastColumn =
                            element.querySelector(
                                'nve-grid-header'
                            )!.lastElementChild!
                        return Math.abs(
                            scrollbox.getBoundingClientRect().left +
                                scrollbox.clientLeft +
                                scrollbox.clientWidth -
                                lastColumn.getBoundingClientRect().right
                        )
                    })
                })
                .toBeLessThanOrEqual(2)
        })
    }
}

export async function expectTablePagination(
    page: Page,
    options: { ignoreStep?: boolean; hidden?: boolean }
): Promise<void> {
    const { hidden = false } = options

    async function fn(): Promise<void> {
        const tableLocator = await expectTable(page, { ignoreStep: true })
        const paginationToolbar = tableLocator
            .locator('nve-card-footer')
            .getByRole('toolbar')
        if (hidden) {
            await expect(paginationToolbar).not.toBeVisible()
        } else {
            await expect(paginationToolbar).toBeVisible()
        }
    }

    return options.ignoreStep ? fn() : test.step('expect table pagination', fn)
}

export async function expectTableRow(
    page: Page,
    options: {
        hasText: string
        ignoreStep?: boolean
    }
): Promise<Locator> {
    const { hasText } = options

    async function fn(): Promise<Locator> {
        const tableLocator = await expectTable(page, { ignoreStep: true })
        const row = tableLocator.locator('nve-grid-row').filter({ hasText })
        await expect(row).toBeVisible()
        return row
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect table row with text "${hasText}" to be visible`, fn)
}

export async function expectTableRowCount(
    page: Page,
    options: {
        count: number
        ignoreStep?: boolean
    }
): Promise<void> {
    const { count } = options

    async function fn(): Promise<void> {
        const tableLocator = await expectTable(page, { ignoreStep: true })
        const rows = tableLocator.locator('nve-grid-row')
        await expect(rows).toHaveCount(count)
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect table to have ${count} rows`, fn)
}

export async function expectTableFooter(
    page: Page,
    options: {
        hasText: string
        ignoreStep?: boolean
    }
): Promise<Locator> {
    const { hasText } = options

    async function fn(): Promise<Locator> {
        const tableLocator = await expectTable(page, { ignoreStep: true })
        const footer = tableLocator
            .locator('nve-card-footer')
            .filter({ hasText })
        await expect(footer).toBeVisible()
        return footer
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              `expect table footer with text "${hasText}" to be visible`,
              fn
          )
}

export function expectButton(
    parent: Page | Locator,
    options: { name: string }
): Locator {
    return parent.locator('nve-button', { hasText: options.name })
}

export async function expectTableFooterCount(
    page: Page,
    options: {
        count: number
        ignoreStep?: boolean
    }
): Promise<void> {
    const { count } = options

    async function fn(): Promise<void> {
        await expectTableFooter(page, {
            hasText: `${count} entries`,
            ignoreStep: true,
        })
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect table footer to show ${count} entries`, fn)
}

export function bulkActionId(tableId: string, actionId: string): string {
    return `bulk-action-${tableId}-${actionId}`
}

export function bulkActionButton(
    page: Page,
    tableId: string,
    actionId: string
): Locator {
    return page.locator(`#${bulkActionId(tableId, actionId)}`)
}

export async function expectTableMultiselectEnabled(
    page: Page,
    options: { enabled: boolean; ignoreStep?: boolean }
): Promise<void> {
    async function fn(): Promise<void> {
        const selectAll = page.getByRole('checkbox', {
            name: 'Select all rows on this page',
        })
        if (options.enabled) {
            await expect(selectAll).toBeVisible()
        } else {
            await expect(selectAll).toHaveCount(0)
        }
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              options.enabled
                  ? 'expect table multiselect column'
                  : 'expect no table multiselect column',
              fn
          )
}

export async function expectBulkActionsToolbar(
    page: Page,
    options: { tableId: string; present: boolean; ignoreStep?: boolean }
): Promise<void> {
    async function fn(): Promise<void> {
        const wrapper = page.locator(`#bulk-actions-wrapper-${options.tableId}`)
        if (options.present) {
            await expect(wrapper).toHaveCount(1)
        } else {
            await expect(wrapper).toHaveCount(0)
        }
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              options.present
                  ? 'expect bulk actions toolbar'
                  : 'expect no bulk actions toolbar',
              fn
          )
}

export async function expectBulkActionButton(
    page: Page,
    options: {
        tableId: string
        actionId: string
        state: 'visible' | 'hidden' | 'absent'
        ignoreStep?: boolean
    }
): Promise<void> {
    const { tableId, actionId, state } = options

    async function fn(): Promise<void> {
        const button = bulkActionButton(page, tableId, actionId)
        switch (state) {
            case 'visible':
                await expect(button).not.toHaveCSS('display', 'none')
                break
            case 'hidden':
                await expect(button).toHaveCSS('display', 'none')
                break
            case 'absent':
                await expect(button).toHaveCount(0)
                break
        }
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect bulk action "${actionId}" to be ${state}`, fn)
}

export async function expectSelectedRowCount(
    page: Page,
    options: { tableId: string; count: number; ignoreStep?: boolean }
): Promise<void> {
    async function fn(): Promise<void> {
        await expect(
            page.locator(`#selected-count-${options.tableId}`)
        ).toHaveText(String(options.count))
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              `expect ${options.count} selected rows in table ${options.tableId}`,
              fn
          )
}

export async function expectActiveFilterTag(
    page: Page,
    options: {
        columnHeader: string
        filterValue: string
        ignoreStep?: boolean
    }
): Promise<Locator> {
    const { columnHeader, filterValue } = options

    async function fn(): Promise<Locator> {
        const tag = page.locator('nve-tag[closable]').filter({
            hasText: `${columnHeader}: ${filterValue}`,
        })
        await expect(tag).toBeVisible()
        return tag
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              `expect active filter tag "${columnHeader}: ${filterValue}"`,
              fn
          )
}

/**
 * Asserts that an inline row action button (icon button rendered directly in
 * the actions cell) is visible for the given row. Returns the button locator.
 */
export async function expectRowAction(
    row: Locator,
    options: { action: string; ignoreStep?: boolean }
): Promise<Locator> {
    const { action } = options

    async function fn(): Promise<Locator> {
        const cell = row.locator('nve-grid-cell[data-col-id="_row_actions"]')
        await expect(cell).toBeVisible()
        const btn = cell.locator(`nve-icon-button[aria-label="${action}"]`)
        await expect(btn).toBeVisible()
        return btn
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect inline row action: ${action}`, fn)
}

/**
 * Opens the overflow context menu ("...") for the given row (if not already
 * open) and asserts that the expected menu item is present. Returns the menu
 * item locator. The shared dropdown renders outside the row, so items are
 * scoped to the page.
 */
export async function expectRowContextMenuAction(
    row: Locator,
    options: { action: string; ignoreStep?: boolean }
): Promise<Locator> {
    const { action } = options

    async function fn(): Promise<Locator> {
        const page = row.page()
        const item = page.locator('nve-menu-item', { hasText: action })

        // Only open the menu if the item isn't already visible
        if (!(await item.isVisible())) {
            const moreBtn = row.locator(
                'nve-grid-cell[data-col-id="_row_actions"] nve-icon-button[icon-name="more-actions"]'
            )
            await expect(moreBtn).toBeVisible()
            await moreBtn.click()
        }

        await expect(item).toBeVisible()
        return item
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect context menu action: ${action}`, fn)
}

export async function getTableCellText(
    table: Locator,
    options: {
        rowIndex: number
        cellIndex: number
    }
): Promise<string> {
    const { rowIndex, cellIndex } = options
    const cell = table
        .locator('nve-grid-row')
        .nth(rowIndex)
        .locator('nve-grid-cell')
        .nth(cellIndex)
    const text = await cell.textContent()
    return text?.trim().toLowerCase() ?? ''
}

/**
 * Asserts that a time-renderer component displays a valid, parseable date.
 * This catches issues where Go templates output time.Time values in formats
 * that JavaScript's Date() cannot parse, resulting in "Invalid date" display.
 */
export async function expectValidTimeRenderer(
    locator: Locator,
    options: { label?: string; ignoreStep?: boolean } = {}
): Promise<void> {
    const { label } = options

    async function fn(): Promise<void> {
        await expect(locator).toBeVisible()
        // time-renderer shows "Invalid date" badge when parsing fails
        await expect(locator).not.toContainText('Invalid date')
        // Also check for dash which is shown for null/empty timestamps
        const text = await locator.textContent()
        expect(text?.trim()).not.toBe('-')
        expect(text?.trim()).not.toBe('')
    }

    return options.ignoreStep
        ? fn()
        : test.step(
              `expect time-renderer${label ? ` for "${label}"` : ''} to display valid date`,
              fn
          )
}

export async function expectNotification(
    page: Page,
    options: { title: string; ignoreStep?: boolean }
): Promise<void> {
    const { title } = options

    async function fn(): Promise<void> {
        await expect(
            page.locator('#global-notifications nve-notification', {
                hasText: title,
            })
        ).toBeVisible()
    }

    return options.ignoreStep
        ? fn()
        : test.step(`expect notification "${title}"`, fn)
}

/**
 * Waits for loading to complete.
 * If the loading indicator is visible, waits for it to disappear.
 * If already hidden (loading completed), succeeds immediately.
 */
export async function waitForLoadingIndicatorHidden(
    parent: Page | Locator,
    options: { ignoreStep?: boolean } = {}
): Promise<void> {
    async function fn(): Promise<void> {
        const loadingLocator = parent.locator('nve-progress-ring')
        // Wait for loading to complete (either already done or wait for it to finish)
        await expect(loadingLocator).toBeHidden()
    }

    return options.ignoreStep
        ? fn()
        : test.step('expect loading to complete', fn)
}

export function waitForApiResponse(
    page: Page,
    pathname: string,
    status: number
) {
    return page.waitForResponse((resp) => {
        return (
            new URL(resp.url()).pathname === pathname &&
            resp.status() === status
        )
    })
}
