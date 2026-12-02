// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Playwright tests for the "Status By Topology" page (/screen-test/cluster-topology)
 * when the tenant has no topology provider configured.
 *
 * Environment setup (screen-test-topology-unavailable.spec.ts.go) omits
 * slurm.topology_enabled, so TenantContext.TopologyAvailable is false. The handler
 * then renders a "No Topology Available" card (with a link to the tenant config)
 * instead of the waffle topology table.
 */

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('renders the "No Topology Available" card instead of the topology table', async ({
    page,
}, testInfo) => {
    await page.goto('/screen-test/cluster-topology')

    await test.step('page shell and title render', async () => {
        await expectPageHeader(page)
        await expect
            .soft(page.locator('h1'))
            .toContainText('Latest Screen Test State by Topology Block')
    })

    await test.step('empty-state card is shown', async () => {
        const card = page
            .locator('nve-card')
            .filter({ hasText: 'No Topology Available' })
        await expect.soft(card).toBeVisible()
        await expect
            .soft(card.getByText('No Topology Available', { exact: true }))
            .toBeVisible()
        await expect
            .soft(card)
            .toContainText('NVLink topology is not available for this tenant')
    })

    await test.step('no topology table or waffle chart is rendered', async () => {
        await expect
            .soft(page.locator('#table-content-screentest-topology-table'))
            .toHaveCount(0)
        await expect.soft(page.locator('waffle-chart')).toHaveCount(0)
    })

    await test.step('config link points at the tenant configuration', async () => {
        const configLink = page.getByRole('link', {
            name: 'your configuration',
        })
        await expect.soft(configLink).toBeVisible()
        // Href is /tenants/{uuid} for a selected tenant, or /tenants as a
        // fallback when no tenant is selected. It must never be empty or a
        // malformed fmt pointer string.
        await expect
            .soft(configLink)
            .toHaveAttribute('href', /^\/tenants(\/[0-9a-fA-F-]+)?$/)
    })

    await takeScreenshot(page, testInfo)
})
