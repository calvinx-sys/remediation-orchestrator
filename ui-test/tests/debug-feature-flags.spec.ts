// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectTableRow,
    expectRowContextMenuAction,
    expectDialog,
    expectNotification,
} from '@/utils/assertions'

test('overflow menu shows Delete with data-delete-flag for regression', async ({
    page,
}) => {
    await page.goto('/system/feature-flags')
    await expectPageHeader(page)
    await expectTable(page)

    const flagName = `regression_test_${Date.now()}`

    await test.step('create flag', async () => {
        await page.locator('nve-button#create-flag-button').click()
        const dialog = page.locator('nve-dialog:popover-open')
        await expect(
            dialog.getByRole('heading', { name: 'Create Feature Flag' })
        ).toHaveCSS('opacity', '1')
        await dialog.locator('input[name="flag_name"]').fill(flagName)
        await dialog.locator('nve-button', { hasText: 'Create Flag' }).click()
        await expect(dialog).toBeHidden({ timeout: 5000 })
    })

    await test.step('overflow menu has Delete with HtmlAttrs for existing handler', async () => {
        const row = await expectTableRow(page, {
            hasText: flagName,
            ignoreStep: true,
        })
        const deleteItem = await expectRowContextMenuAction(row, {
            action: 'Delete',
            ignoreStep: true,
        })
        await expect(deleteItem).toHaveAttribute('data-delete-flag')
        await expect(deleteItem).toHaveAttribute('data-flag-name', flagName)
    })
})

test('delete feature flag via context menu', async ({ page }) => {
    await page.goto('/system/feature-flags')
    await expectPageHeader(page)
    await expectTable(page)

    const flagName = `delete_test_${Date.now()}`

    await test.step('create a disabled flag', async () => {
        await page.locator('nve-button#create-flag-button').click()
        const dialog = page.locator('nve-dialog:popover-open')
        await expect(
            dialog.getByRole('heading', { name: 'Create Feature Flag' })
        ).toHaveCSS('opacity', '1')
        await dialog.locator('input[name="flag_name"]').fill(flagName)
        await dialog.locator('nve-button', { hasText: 'Create Flag' }).click()
        await expect(dialog).toBeHidden({ timeout: 5000 })
    })

    await test.step('verify flag appears in table', async () => {
        await expectTableRow(page, { hasText: flagName, ignoreStep: true })
    })

    await test.step('delete flag via dropdown context menu', async () => {
        const row = await expectTableRow(page, {
            hasText: flagName,
            ignoreStep: true,
        })

        const deleteItem = await expectRowContextMenuAction(row, {
            action: 'Delete',
            ignoreStep: true,
        })
        await deleteItem.click()

        // Confirm via maestro.displayModal
        const confirmDialog = await expectDialog(page, {
            header: 'Delete Feature Flag',
            ignoreStep: true,
        })
        await confirmDialog.locator('nve-button', { hasText: 'Delete' }).click()

        await expectNotification(page, {
            title: `Feature flag "${flagName}" deleted`,
            ignoreStep: true,
        })
    })

    await test.step('verify flag is removed from table', async () => {
        await expect(
            page.locator('nve-grid-row', { hasText: flagName })
        ).toBeHidden()
    })
})

test('maintenance_mode appears by default as a system flag', async ({
    page,
}) => {
    await page.goto('/system/feature-flags')
    await expectPageHeader(page)

    const row = await expectTableRow(page, {
        hasText: 'maintenance_mode',
        ignoreStep: true,
    })
    await expect(row.locator('nve-tag', { hasText: 'system' })).toBeVisible()
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/system/feature-flags')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
