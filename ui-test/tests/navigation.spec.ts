// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import type { Page } from '@playwright/test'

const NAVIGATION_TENANT_ID_KEY = 'NAVIGATION_TENANT_ID'
const NAVIGATION_TENANT_DISPLAY_NAME_KEY = 'NAVIGATION_TENANT_DISPLAY_NAME'
const RECENT_TENANT_UUIDS_STORAGE_KEY = 'maestro.recentTenantUUIDs.v1'

async function openDropdownNav(page: Page, label: string) {
    const button = page
        .locator('nve-page-header nve-button[slot="suffix"]')
        .filter({ hasText: label })
        .first()
    await expect(button).toBeVisible()

    const dropdownID = await button.getAttribute('popovertarget')
    expect(
        dropdownID,
        `${label} nav button must target a dropdown`
    ).toBeTruthy()

    await button.click()
    const dropdown = page.locator(`#${dropdownID}`)
    await expect(dropdown).toHaveCSS('opacity', '1')
    return dropdown
}

async function expectDropdownNavLinks(
    page: Page,
    label: string,
    links: { label: string; href: string }[],
    expectedLinkCount = links.length
) {
    const dropdown = await openDropdownNav(page, label)
    const actualLinks = dropdown.getByRole('link')
    await expect(actualLinks).toHaveCount(expectedLinkCount)

    for (const [idx, expectedLink] of links.entries()) {
        const actualLink = actualLinks.nth(idx)
        await expect.soft(actualLink).toHaveText(expectedLink.label)
        const href = expectedLink.href.startsWith('/swagger/')
            ? expectedLink.href
            : `${expectedLink.href}?tenant=default`
        await expect.soft(actualLink).toHaveAttribute('href', href)
    }

    await page.keyboard.press('Escape')
}

test('UIRegistry navigation renders, orders, and navigates correctly', async ({
    page,
}, testInfo) => {
    await page.goto('/script')
    await expectPageHeader(page)
    const productLink = page.getByRole('link', {
        name: 'Remediation Orchestrator',
        exact: true,
    })
    await expect(productLink).toBeVisible()
    await expect(productLink.locator('svg, img')).toHaveCount(0)

    await test.step('Break/Fix dropdown has correct items', async () => {
        const breakfixBtn = page.getByText('Break/Fix', { exact: true })
        await expect(breakfixBtn).toBeVisible()

        await breakfixBtn.click()

        const dropdown = page.locator('#nav-dropdown-history')
        await expect(dropdown).toHaveCSS('opacity', '1')

        const items = dropdown.getByRole('link')
        await expect(items).toHaveCount(5)

        const first = items.nth(0)
        await expect.soft(first).toHaveText('Nodes in Break/Fix')
        await expect
            .soft(first)
            .toHaveAttribute('href', '/monitor?tenant=default')

        const second = items.nth(1)
        await expect.soft(second).toHaveText('Host Determination')
        await expect
            .soft(second)
            .toHaveAttribute(
                'href',
                '/insights/host-determination?tenant=default'
            )

        const third = items.nth(2)
        await expect.soft(third).toHaveText('History Events')
        await expect
            .soft(third)
            .toHaveAttribute('href', '/history?tenant=default')

        const fourth = items.nth(3)
        await expect.soft(fourth).toHaveText('History Analytics')
        await expect
            .soft(fourth)
            .toHaveAttribute('href', '/history/analytics?tenant=default')

        const fifth = items.nth(4)
        await expect.soft(fifth).toHaveText('Maintenance')
        await expect
            .soft(fifth)
            .toHaveAttribute('href', '/workflows/maintenance?tenant=default')

        // Close the dropdown
        await page.keyboard.press('Escape')
    })

    await test.step('Slurm dropdown has correct items (Racks filtered)', async () => {
        const slurmBtn = page.getByText('Slurm', { exact: true })
        await expect(slurmBtn).toBeVisible()

        await slurmBtn.click()

        const dropdown = page.locator('#nav-dropdown-slurm')
        await expect(dropdown).toHaveCSS('opacity', '1')

        const items = dropdown.getByRole('link')
        // Default config has no rack_naming_pattern, so "Racks" is filtered out
        await expect(items).toHaveCount(1)

        await expect.soft(items.nth(0)).toHaveText('Nodes')
        await expect
            .soft(items.nth(0))
            .toHaveAttribute('href', '/slurm/nodes?tenant=default')
        await expect(dropdown.getByRole('link', { name: 'Racks' })).toHaveCount(
            0
        )

        await page.keyboard.press('Escape')
    })

    await test.step('Navigation route locations are preserved', async () => {
        await expectDropdownNavLinks(page, 'Automation', [
            { label: 'Scripts', href: '/script' },
            { label: 'Workflow Management', href: '/workflows' },
            { label: 'Workflow Runs', href: '/indexer/workflow_runs' },
            { label: 'Schedules', href: '/workflows/schedules' },
            { label: 'REPL Console', href: '/debug/repl' },
        ])
        await expectDropdownNavLinks(page, 'Docs', [
            { label: 'Module Docs', href: '/docs' },
            { label: 'API Docs', href: '/swagger/index.html' },
        ])

        const screenTests = await openDropdownNav(page, 'Screen Tests')
        await expect(
            screenTests.getByRole('link', { name: 'Sniff Coverage' })
        ).toHaveAttribute('href', '/screen-test/sniff-coverage?tenant=default')
        await page.keyboard.press('Escape')
        await expect(
            page.getByRole('button', { name: 'Monitor', exact: true })
        ).toHaveCount(0)

        await expectDropdownNavLinks(page, 'Kubernetes', [
            { label: 'Nodes', href: '/kubernetes/nodes' },
            { label: 'Domains', href: '/kubernetes/domains' },
        ])

        await expectDropdownNavLinks(page, 'Dashboards', [
            { label: 'Operator Dashboard', href: '/dashboards/operator' },
            { label: 'Agent Dashboard', href: '/dashboards/agents' },
        ])

        const systemLinks = [
            { label: 'Agents', href: '/system/agents' },
            { label: 'Remembered Approvals', href: '/system/agent-approvals' },
            { label: 'Node Registry', href: '/system/noderegistry' },
            { label: 'Feature Flags', href: '/system/feature-flags' },
            { label: 'Signal Store', href: '/system/signals' },
        ]
        await expectDropdownNavLinks(
            page,
            'System',
            systemLinks,
            systemLinks.length + 1
        )
    })

    await test.step('UIRegistry nav items appear in correct order', async () => {
        const navLabels: string[] = await page.evaluate(
            function getNavLabels() {
                return Array.from(
                    document.querySelectorAll('nve-page-header nve-button')
                )
                    .filter(function isNavButton(btn) {
                        return (
                            btn.getAttribute('slot') === 'suffix' &&
                            btn.getAttribute('aria-label') !== 'Profile'
                        )
                    })
                    .map(function getLabel(btn) {
                        return btn.textContent?.trim() ?? ''
                    })
            }
        )

        const breakfixIdx = navLabels.findIndex(function findBreakFix(t) {
            return t.includes('Break/Fix')
        })
        const slurmIdx = navLabels.findIndex(function findSlurm(t) {
            return t.includes('Slurm')
        })
        const automationIdx = navLabels.findIndex(function findAutomation(t) {
            return t.includes('Automation')
        })

        expect(breakfixIdx).toBeGreaterThanOrEqual(0)
        expect(slurmIdx).toBeGreaterThan(breakfixIdx)
        expect(automationIdx).toBeGreaterThan(slurmIdx)

        expect(navLabels.at(-1)).toBe('System')
    })

    await test.step('History nav link navigates to the correct page', async () => {
        await page.getByText('Break/Fix', { exact: true }).click()
        await page
            .locator('#nav-dropdown-history')
            .getByRole('link', { name: 'History Events' })
            .click()

        await expect(page).toHaveURL(/\/history/)
        await expectPageHeader(page)
        const lastUpdated = page.getByText(/^Last updated:/)
        await expect(lastUpdated).toHaveCount(1)
        await expect(lastUpdated).toContainText('Last updated:')
        const comparisonOptions = {
            hide: [lastUpdated],
        }
        await takeScreenshot(
            page,
            testInfo,
            'screenshot',
            true,
            comparisonOptions
        )
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(
            page,
            testInfo,
            'navigation-narrow',
            true,
            comparisonOptions
        )
    })
})

test('top navigation links retain the tenant when opened without clicking', async ({
    page,
    context,
    testData,
}) => {
    const tenantID = testData[NAVIGATION_TENANT_ID_KEY] ?? ''
    expect(tenantID).toBeTruthy()
    await page.goto(`/monitor?tenant=${tenantID}`)

    const automation = await openDropdownNav(page, 'Automation')
    const scripts = automation.getByRole('link', {
        name: 'Scripts',
        exact: true,
    })
    await expect(scripts).toHaveAttribute('href', `/script?tenant=${tenantID}`)
    const runs = automation.getByRole('link', {
        name: 'Workflow Runs',
        exact: true,
    })
    await expect(runs).toHaveAttribute(
        'href',
        `/indexer/workflow_runs?tenant=${tenantID}`
    )

    const href = await runs.getAttribute('href')
    expect(href).toBeTruthy()
    const newTab = await context.newPage()
    await newTab.goto(new URL(href!, page.url()).toString())
    await expect(newTab).toHaveURL(new URL(href!, page.url()).toString())
    await expect(
        newTab.getByRole('button', { name: /^Switch tenant:/ })
    ).toContainText(tenantID)
    await newTab.close()
})

test('tenant switcher shows recent tenants and searches all tenants', async ({
    page,
    testData,
}, testInfo) => {
    const tenantID = testData[NAVIGATION_TENANT_ID_KEY] ?? ''
    const tenantDisplayName = testData[NAVIGATION_TENANT_DISPLAY_NAME_KEY] ?? ''
    expect(tenantID, `${NAVIGATION_TENANT_ID_KEY} must be seeded`).toBeTruthy()
    expect(
        tenantDisplayName,
        `${NAVIGATION_TENANT_DISPLAY_NAME_KEY} must be seeded`
    ).toBeTruthy()
    const tenantLabel = `${tenantID} - ${tenantDisplayName}`
    const defaultTenantLabel = 'default - Default Tenant'

    const tenantSwitcherButton = page.getByRole('button', {
        name: /^Switch tenant:/,
    })
    const tenantSwitcherDropdown = page.getByLabel('Tenant switcher', {
        exact: true,
    })
    const tenantSearch = tenantSwitcherDropdown.getByRole('searchbox', {
        name: 'Search all tenants',
    })
    const tenantList = tenantSwitcherDropdown.getByRole('menu', {
        name: 'Tenant options',
    })
    const visibleTenantItems = tenantList.getByRole('menuitem')
    const recentTenantItem = tenantList.getByRole('menuitem', {
        name: tenantLabel,
        includeHidden: true,
    })
    const defaultTenantItem = tenantList.getByRole('menuitem', {
        name: defaultTenantLabel,
        includeHidden: true,
    })
    const manageTenantsLink = tenantSwitcherDropdown.getByRole('link', {
        name: 'Manage tenants',
        exact: true,
    })
    const removeRecentTenantButton = tenantSwitcherDropdown.getByRole(
        'button',
        {
            name: `Remove ${tenantLabel} from recently visited`,
            exact: true,
        }
    )

    await test.step('Open the switcher with the current tenant in recents', async () => {
        await page.goto('/')
        await page.evaluate(function clearRecentTenantHistory(storageKey) {
            localStorage.removeItem(storageKey)
        }, RECENT_TENANT_UUIDS_STORAGE_KEY)
        await page.goto(`/monitor?tenant=${tenantID}`)
        await expectPageHeader(page)
        await expect(page).toHaveURL(
            new RegExp(`/monitor\\?tenant=${tenantID}$`)
        )
        await expect(tenantSwitcherButton).toBeVisible()

        await tenantSwitcherButton.click()
        await expect(tenantSwitcherDropdown).toHaveCSS('opacity', '1')
        await expect.soft(tenantSearch).toBeFocused()
        await expect
            .soft(tenantSearch)
            .toHaveAttribute('placeholder', 'Search all tenants...')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('Recently visited', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect
            .soft(recentTenantItem)
            .toHaveAttribute('aria-current', 'true')
        await expect
            .soft(defaultTenantItem)
            .not.toHaveAttribute('aria-current', 'true')
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(defaultTenantItem).toBeHidden()
        await expect.soft(visibleTenantItems).toHaveCount(1)
        await takeScreenshot(page, testInfo)
    })

    await test.step('Search all tenants and switch to another tenant', async () => {
        await tenantSearch.fill('Default Tenant')
        await expect(
            tenantSwitcherDropdown.getByText('Search results', { exact: true })
        ).toBeVisible()
        await expect(defaultTenantItem).toBeVisible()
        await defaultTenantItem.click()

        await expect(page).toHaveURL(/\/monitor\?tenant=default$/)
    })

    await test.step('Show recently visited tenants in visit order', async () => {
        await tenantSwitcherButton.click()
        await expect(tenantSwitcherDropdown).toHaveCSS('opacity', '1')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('Recently visited', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect.soft(defaultTenantItem).toBeVisible()
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(visibleTenantItems).toHaveCount(2)
        await expect
            .soft(visibleTenantItems.nth(0))
            .toContainText(defaultTenantLabel)
        await expect.soft(visibleTenantItems.nth(1)).toContainText(tenantLabel)
        await expect
            .soft(defaultTenantItem)
            .toHaveAttribute('aria-current', 'true')
        await expect
            .soft(recentTenantItem)
            .not.toHaveAttribute('aria-current', 'true')
    })

    await test.step('Remove a tenant from recently visited', async () => {
        await removeRecentTenantButton.click()
        await expect.soft(page).toHaveURL(/\/monitor\?tenant=default$/)
        await expect.soft(recentTenantItem).toBeHidden()
        await expect.soft(visibleTenantItems).toHaveCount(1)
    })

    await test.step('Search still finds a removed recent tenant', async () => {
        await tenantSearch.fill(tenantLabel)
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(removeRecentTenantButton).toBeHidden()
    })

    await test.step('Keep tenant management visible for an empty search', async () => {
        await tenantSearch.fill('tenant that does not exist')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('No tenants found', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect(manageTenantsLink).toBeVisible()
        await manageTenantsLink.click()

        await expect(page).toHaveURL(/\/tenants\?tenant=default$/)
    })
})
