// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectRowContextMenuAction,
    expectDialog,
} from '@/utils/assertions'

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/system/signals')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('signal metadata initializes on expansion and remains usable after reopening', async ({
    page,
    context,
}) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.goto('/system/signals')
    const table = await expectTable(page)
    const row = table.getByTestId('table-row').first()
    const details = row.getByTestId('table-row-details')
    const copy = details.getByLabel('Copy all metadata')
    await expect(row).toBeVisible()
    await expect.soft(copy).toHaveCount(0)
    await row.getByLabel('Expand row details').click()
    await expect(copy).toBeVisible()
    const metadata = await copy.getAttribute('value')
    expect(metadata).toBeTruthy()
    await copy.click()
    await expect
        .configure({ soft: true })
        .poll(async function readClipboard() {
            return page.evaluate(function readText() {
                return navigator.clipboard.readText()
            })
        })
        .toBe(metadata)
    await row.getByLabel('Expand row details').click()
    await expect(details).toBeHidden()
    await row.getByLabel('Expand row details').click()
    await expect.soft(copy).toHaveCount(1)
    await expect.soft(copy).toBeVisible()
})

test('delete signal via context menu', async ({ page }) => {
    await page.goto('/system/signals')
    await expectPageHeader(page)
    await expectTable(page)

    const dataRows = page.locator('nve-grid-row[data-row-index]')
    await expect(dataRows.first()).toBeVisible()

    const row = dataRows.first()

    const deleteItem = await expectRowContextMenuAction(row, {
        action: 'Delete',
    })

    await deleteItem.click()

    // Confirm via maestro.displayModal
    const confirmDialog = await expectDialog(page, {
        header: 'Delete Signal',
    })

    // Wait for the page to reload after the delete completes
    await Promise.all([
        page.waitForNavigation(),
        confirmDialog.locator('nve-button', { hasText: 'Delete' }).click(),
    ])

    await expectTable(page)

    // After reload, the table should be empty (only 1 signal was seeded)
    await expect(page.locator('nve-grid-row[data-row-index]')).toHaveCount(0, {
        timeout: 5000,
    })
})
