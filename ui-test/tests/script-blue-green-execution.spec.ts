// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/* eslint-disable maestro/require-playwright-test-take-screenshot -- execution routing test, no visual assertions needed */
import type { Page } from '@playwright/test'
import { test, expect } from '@/utils/fixtures'
import {
    expectButton,
    expectDialog,
    expectNotification,
    expectPageHeader,
} from '@/utils/assertions'

async function triggerBulkReindex(page: Page) {
    await page
        .getByRole('checkbox', { name: 'Select all rows on this page' })
        .check()
    await page.locator('nve-button', { hasText: 'Reindex Workflow' }).click()

    const modal = await expectDialog(page, {
        header: 'Reindex Workflows',
        ignoreStep: true,
    })
    await modal
        .locator('textarea[name="reason"]')
        .fill('UI test: trigger reindex')
    await modal.locator('nve-button', { hasText: 'Reindex' }).last().click()

    const progressModal = page.locator('#bulk-progress-modal')
    await expect(progressModal.locator('[data-progress-title]')).toHaveText(
        'Bulk Reindex Complete',
        { timeout: 30_000 }
    )
    await progressModal.locator('nve-button', { hasText: 'Close' }).click()

    await page.reload()
}

test.describe('Blue/Green Execution Routing', () => {
    test('workflow runs reflect blue/green version routing', async ({
        page,
    }) => {
        test.setTimeout(process.env.CI ? 60_000 : 30_000)

        const fixtureResponse = await page.request.post(
            '/test/script-blue-green-execution/fixture?tenant=default'
        )
        await expect(fixtureResponse).toBeOK()
        const fixture: Record<string, string> = await fixtureResponse.json()
        const scriptName = fixture['BG_SCRIPT_NAME']
        const v1Id = fixture['BG_V1_ID']

        const actions = page.getByTestId('blue-green-actions')
        const markBlue = expectButton(actions, {
            name: 'Set as Blue Deployment',
        })
        const dropdownTrigger = actions.locator(
            'nve-button[popovertarget="blue-green-dropdown"]'
        )

        await test.step('initial state: no blue or green deployment', async () => {
            await page.goto(`/script/${scriptName}/${v1Id}`)
            await expectPageHeader(page)
            const versionsPanel = page.locator('#versions-items')
            await expect
                .soft(versionsPanel)
                .not.toContainText('Blue Deployment:')
            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('blue at 100%: workflow runs show Behind', async () => {
            await markBlue.click()
            const dialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })
            await dialog.getByLabel('Type "confirm" to proceed').fill('confirm')
            await expectButton(dialog, {
                name: 'Set as Blue Deployment',
            }).click()
            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()

            await page.goto(
                `/indexer/workflow_runs?filter_script_name=${scriptName}`
            )
            await expectPageHeader(page)
            await triggerBulkReindex(page)

            await expect(
                page.locator('nve-badge', { hasText: 'Behind' }).first()
            ).toBeVisible()
        })

        await test.step('green at 100%: workflow runs show Up to date', async () => {
            await page.goto(`/script/${scriptName}/${v1Id}`)
            await expectPageHeader(page)

            await dropdownTrigger.click()
            await actions.locator('nve-menu-item', { hasText: 'Clear' }).click()
            const dialog = await expectDialog(page, {
                header: 'Clear Blue Deployment',
                ignoreStep: true,
            })
            await expectButton(dialog, {
                name: 'Clear Blue Deployment',
            }).click()
            await expectNotification(page, { title: 'Blue Deployment cleared' })
            await expect(markBlue).toBeVisible()

            await page.goto(
                `/indexer/workflow_runs?filter_script_name=${scriptName}`
            )
            await expectPageHeader(page)
            await triggerBulkReindex(page)

            await expect(
                page.locator('nve-badge', { hasText: 'Up to date' }).first()
            ).toBeVisible()
        })
    })
})
