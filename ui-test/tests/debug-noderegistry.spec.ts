// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader, expectTable } from '@/utils/assertions'

const NODE_REGISTRY_URL = '/system/noderegistry'

const EXPECTED_COLUMNS = [
    'Datacenter Node ID',
    'Cluster ID',
    'Hostname',
    'Sync Status',
    'System Node IDs',
    'Tags',
    'Version',
] as const

const VALID_SYNC_STATUS_LABELS = ['Current', 'Historical', 'Unknown'] as const

test.describe('Node Registry Page', () => {
    test('displays and validates all page elements', async ({ page }) => {
        // Navigate once for all checks
        await page.goto(NODE_REGISTRY_URL)

        await test.step('page loads without error', async () => {
            await expectPageHeader(page)
        })

        const table = await expectTable(page)

        await test.step('displays table with all expected columns', async () => {
            for (const columnName of EXPECTED_COLUMNS) {
                await expect
                    .soft(
                        table
                            .locator('nve-grid-column')
                            .filter({ hasText: columnName })
                    )
                    .toBeVisible()
            }
        })

        await test.step('hostname links to node details page', async () => {
            // Wait for table to load with data
            await expect(table.locator('nve-grid-row').first()).toBeVisible()

            // Get first row, third cell (hostname column), find the link
            const firstHostnameLink = table
                .locator('nve-grid-row')
                .first()
                .locator('nve-grid-cell')
                .nth(2)
                .locator('a')

            await expect.soft(firstHostnameLink).toBeVisible()

            const href = await firstHostnameLink.getAttribute('href')
            expect.soft(href).toContain('/monitor/node?nodeId=')
        })

        await test.step('sync status displays as nve-badge with valid label', async () => {
            const syncBadge = table
                .locator('nve-badge[interestfor="noderegistry-sync-tooltip"]')
                .first()
            await expect(syncBadge).toBeVisible()

            const label = await syncBadge.textContent()
            expect.soft(label).toBeTruthy()
            expect
                .soft(VALID_SYNC_STATUS_LABELS)
                .toContain(
                    label?.trim() as (typeof VALID_SYNC_STATUS_LABELS)[number]
                )
        })

        await test.step('system node IDs display as compact tags', async () => {
            // Wait for custom elements to load
            await expect(
                table.locator('maestro-system-node-id-tag').first()
            ).toBeVisible()

            const systemNodeIdTag = table
                .locator('maestro-system-node-id-tag')
                .first()

            const system = await systemNodeIdTag.getAttribute('system')
            const nodeId = await systemNodeIdTag.getAttribute('node-id')

            expect.soft(system).toBeTruthy()
            expect.soft(nodeId).toBeTruthy()
        })

        await test.step('tags display with purple styling', async () => {
            // Wait for tags to load (tags column uses nve-badge)
            await expect(
                table.locator('nve-badge[color="purple-plum"]').first()
            ).toBeVisible()

            const tag = table.locator('nve-badge[color="purple-plum"]').first()
            await expect.soft(tag).toBeVisible()
        })

        await test.step('sync status tooltip displays on hover', async () => {
            const syncBadge = table
                .locator('nve-badge[interestfor="noderegistry-sync-tooltip"]')
                .first()
            await expect(syncBadge).toBeVisible()

            await syncBadge.hover()
            await page.waitForTimeout(500)

            const tooltip = page.locator(
                'nve-tooltip#noderegistry-sync-tooltip'
            )
            await expect(tooltip).toHaveCSS('opacity', /^[1-9]/)
            const tooltipText = await tooltip.textContent()
            expect.soft(tooltipText).toBeTruthy()
            expect.soft(tooltipText).toMatch(/(Current|Historical|Unknown)/)
        })

        await test.step('system node ID toggletip keeps the full ID open', async () => {
            await expect(
                table.locator('maestro-system-node-id-tag').first()
            ).toBeVisible()

            const systemNodeIdTag = table
                .locator('maestro-system-node-id-tag')
                .first()
            const nodeId = await systemNodeIdTag.getAttribute('node-id')
            expect.soft(nodeId).toBeTruthy()

            const trigger = systemNodeIdTag.getByRole('button', {
                name: /show full .* system node id/i,
            })
            const toggletipId = await trigger.getAttribute('popovertarget')
            expect.soft(toggletipId).toBeTruthy()

            await trigger.click()

            const toggletip = page.locator(`#${toggletipId}`)
            await expect.soft(toggletip).toHaveCSS('opacity', /^[1-9]/)
            await expect.soft(toggletip).toContainText(nodeId!)
        })
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto(NODE_REGISTRY_URL)
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })
})
