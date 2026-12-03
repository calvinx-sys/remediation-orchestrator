// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import type { Page, Route, TestInfo } from '@playwright/test'

const STATUS_ROUTE = '**/api/v1/workflows/maintenance_status'
const PAUSE_ROUTE = '**/api/v1/workflows/workflow_pause'

function mockMaintenanceStatus(
    page: Page,
    response: {
        status: string
        maintenance_mode: boolean
        workflows: unknown[]
    }
) {
    return page.route(STATUS_ROUTE, async function (route: Route) {
        await route.fulfill({ json: response })
    })
}

const runningStatus = {
    status: 'running',
    maintenance_mode: false,
    workflows: [],
}

test.describe('site configuration page', () => {
    test('shows Pause button when not paused', async ({
        page,
    }, testInfo: TestInfo) => {
        await mockMaintenanceStatus(page, runningStatus)
        await page.goto('/workflows/maintenance')
        await expectPageHeader(page)
        await expect(
            page.getByRole('heading', {
                level: 1,
                name: 'Break/Fix Maintenance',
            })
        ).toBeVisible()

        const btn = page.locator('#maintenance-toggle-btn')
        await expect(btn).toHaveText('Pause')
        await takeScreenshot(page, testInfo)
    })

    test.describe('maintenance mode only', () => {
        test.afterEach(async ({ page }) => {
            await page.request.post(
                '/api/v1/workflows/workflow_pause?tenant=default',
                {
                    data: {
                        pause_workflows: false,
                        set_maintenance_mode: true,
                    },
                }
            )
        })

        test('shows Resume button when only maintenance mode is active', async ({
            page,
        }) => {
            await page.goto('/workflows/maintenance')

            const toggleButton = page.locator('#maintenance-toggle-btn')
            await expect(toggleButton).toHaveText('Pause')
            await toggleButton.click()

            const pauseDialog = page
                .locator('nve-dialog')
                .filter({ hasText: 'Pause Workflows for Maintenance' })
            await pauseDialog
                .getByRole('checkbox', {
                    name: 'Enable maintenance mode for running workflows',
                })
                .check()

            await pauseDialog.getByText('Pause', { exact: true }).click()

            await expect(toggleButton).toHaveText('Resume')
            const alert = page
                .getByTestId('maintenance-banner')
                .locator('nve-alert')
            await expect
                .soft(alert)
                .toHaveAttribute('title', 'Maintenance Mode Is Enabled')
            await expect
                .soft(alert)
                .toContainText(
                    'SSH commands on breakfix nodes are blocked. Resume them from Break/Fix > Maintenance.'
                )
        })
    })

    test('Pause button is hidden for operator role', async ({ page }) => {
        await mockMaintenanceStatus(page, runningStatus)
        await withRole(page, 'operator')
        await page.goto('/workflows/maintenance')
        await expectPageHeader(page)

        await expect(page.locator('#maintenance-toggle-btn')).toHaveCount(0)
    })

    test('Pause button is hidden for viewer role', async ({ page }) => {
        await mockMaintenanceStatus(page, runningStatus)
        await withRole(page, 'viewer')
        await page.goto('/workflows/maintenance')
        await expectPageHeader(page)

        await expect(page.locator('#maintenance-toggle-btn')).toHaveCount(0)
    })

    test('Pause button is visible for maintainer role', async ({ page }) => {
        await mockMaintenanceStatus(page, runningStatus)
        await withRole(page, 'maintainer')
        await page.goto('/workflows/maintenance')
        await expectPageHeader(page)

        await expect(page.locator('#maintenance-toggle-btn')).toHaveText(
            'Pause'
        )
    })

    test('Pause button opens pause modal', async ({ page }) => {
        await mockMaintenanceStatus(page, runningStatus)
        await page.goto('/workflows/maintenance')

        await page.locator('#maintenance-toggle-btn').click()

        // maestro.displayModal() creates dialogs dynamically — locate by title text
        const modal = page
            .locator('nve-dialog')
            .filter({ hasText: 'Pause Workflows for Maintenance' })
        await expect(modal).toBeVisible()
        await expect(modal.locator('h3')).toContainText(
            'Pause Workflows for Maintenance'
        )
        await modal.getByText('Cancel', { exact: true }).click()
        await expect(modal).toHaveCount(0)
    })

    test('pause modal has maintenance mode checkbox', async ({ page }) => {
        await mockMaintenanceStatus(page, runningStatus)
        await page.goto('/workflows/maintenance')

        await page.locator('#maintenance-toggle-btn').click()

        const checkbox = page.locator('input[name="enable_maintenance_mode"]')
        await expect(checkbox).toBeVisible()
        await expect(checkbox).not.toBeChecked()
    })

    test('clicking Pause confirm calls workflow_pause API', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, runningStatus)
        let pauseRequestBody: unknown = null
        await page.route(PAUSE_ROUTE, async function (route: Route) {
            pauseRequestBody = JSON.parse(route.request().postData() ?? '{}')
            await route.fulfill({ json: { affected: [] } })
        })

        await page.goto('/workflows/maintenance')
        await page.locator('#maintenance-toggle-btn').click()

        // Confirm button inside the dynamically created dialog (nve-button, not native button)
        const confirmBtn = page
            .locator('nve-dialog')
            .filter({ hasText: 'Pause Workflows for Maintenance' })
            .locator('nve-button[type="submit"]')
        await confirmBtn.click()

        await expect
            .poll(() => pauseRequestBody)
            .toMatchObject({ pause_workflows: true })
    })

    test('clicking Pause confirm with maintenance mode checked sets flag', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, runningStatus)
        let pauseRequestBody: unknown = null
        await page.route(PAUSE_ROUTE, async function (route: Route) {
            pauseRequestBody = JSON.parse(route.request().postData() ?? '{}')
            await route.fulfill({ json: { affected: [] } })
        })

        await page.goto('/workflows/maintenance')
        await page.locator('#maintenance-toggle-btn').click()

        const dialog = page
            .locator('nve-dialog')
            .filter({ hasText: 'Pause Workflows for Maintenance' })
        await dialog.locator('input[name="enable_maintenance_mode"]').check()
        await dialog.locator('nve-button[type="submit"]').click()

        await expect
            .poll(() => pauseRequestBody)
            .toMatchObject({
                pause_workflows: true,
                set_maintenance_mode: true,
            })
    })
})
