// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader, expectTable } from '@/utils/assertions'
import type { Locator, Page } from '@playwright/test'

const TENANT_ID = 'test-detail-tenant'
const TENANT_DISPLAY_NAME = 'Test Detail Tenant'
const TENANT_CLUSTER_TYPE = 'custom-runtime'
const TENANT_CREATED_BY = 'test@nvidia.com'

// 1 initial (creating) + 3 transitions = 4 history entries
const EXPECTED_STATUS_HISTORY_COUNT = 4

function tenantDetailURL(tenantUUID: string): string {
    return `/tenants/${tenantUUID}`
}

function configurationCard(page: Page): Locator {
    return page.locator('nve-card', {
        has: page.getByRole('heading', {
            name: 'Configuration',
            exact: true,
        }),
    })
}

async function expectConfigText(
    locator: Locator,
    configTOML: string
): Promise<void> {
    for (const line of configTOML.split('\n')) {
        await expect(locator).toContainText(line)
    }
}

async function expectCurrentRowHighlight(row: Locator): Promise<void> {
    await expect(row).toHaveClass(/current-row/)
    await expect(row).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
}

test('tenant detail page loads with correct info', async ({
    page,
    testData,
}, testInfo) => {
    const tenantUUID = testData['TENANT_UUID'] ?? ''
    const activeConfigTOML = testData['ACTIVE_CONFIG_TOML'] ?? ''
    expect(tenantUUID, 'TENANT_UUID must be seeded by test setup').toBeTruthy()
    expect(
        activeConfigTOML,
        'ACTIVE_CONFIG_TOML must be seeded by test setup'
    ).toBeTruthy()

    await page.goto(tenantDetailURL(tenantUUID))
    await expectPageHeader(page)

    await test.step('breadcrumb shows tenant ID', async () => {
        await expect(
            page.getByRole('link', { name: 'Tenants', exact: true })
        ).toBeVisible()
        await expect(
            page.getByRole('heading', { name: TENANT_ID })
        ).toBeVisible()
    })

    await test.step('tenant details card shows correct fields', async () => {
        const detailsCard = page.locator('nve-card', {
            has: page.getByRole('heading', { name: 'Tenant Details' }),
        })
        await expect(detailsCard).toBeVisible()

        const detailsGrid = detailsCard.locator(
            '[nve-layout="grid gap:md span-items:2 @lg|span-items:3"]'
        )
        await expect.soft(detailsGrid.getByText(tenantUUID)).toBeVisible()
        await expect.soft(detailsGrid.getByText(TENANT_ID)).toBeVisible()
        await expect
            .soft(detailsGrid.getByText(TENANT_DISPLAY_NAME))
            .toBeVisible()
        await expect
            .soft(detailsGrid.getByText(TENANT_CLUSTER_TYPE))
            .toBeVisible()
        await expect
            .soft(detailsGrid.getByText(TENANT_CREATED_BY))
            .toBeVisible()
    })

    await test.step('status badge shows active', async () => {
        const detailsCard = page.locator('nve-card', {
            has: page.getByRole('heading', { name: 'Tenant Details' }),
        })
        const badge = detailsCard.locator('nve-card-header nve-badge')
        await expect(badge).toContainText('Active')
        await expect(badge).toHaveAttribute('status', 'success')
    })

    await test.step('configuration card shows current status, content, and edit control', async () => {
        const configCard = configurationCard(page)
        await expect(configCard).toBeVisible()
        await expect(
            configCard.locator('nve-card-header nve-badge')
        ).toHaveAttribute('status', 'success')
        await expect(configCard.locator('#config-edit-btn')).toBeVisible()
        await expect(page.locator('#config-edit')).toHaveCount(0)
        await expectConfigText(page.locator('#config-view'), activeConfigTOML)
    })

    await takeScreenshot(page, testInfo)
})

test('configuration edit opens the onboarding wizard with current values', async ({
    page,
    testData,
}) => {
    const tenantUUID = testData['EDIT_TENANT_UUID'] ?? ''
    expect(
        tenantUUID,
        'EDIT_TENANT_UUID must be seeded by test setup'
    ).toBeTruthy()

    await page.goto(tenantDetailURL(tenantUUID))
    await configurationCard(page).locator('#config-edit-btn').click()
    await page.waitForURL(
        new RegExp(`/onboarding/edit/${tenantUUID}(?:\\?tenant=[^&]+)?$`)
    )

    await expect(
        page.getByRole('heading', { name: 'Edit Tenant Configuration' })
    ).toBeVisible()
    await expect(
        page.getByRole('textbox', { name: 'Tenant ID', exact: true })
    ).toHaveValue(testData['EDIT_TENANT_ID'] ?? '')
    await expect(
        page.getByRole('textbox', { name: 'Display Name', exact: true })
    ).toHaveValue(testData['EDIT_TENANT_DISPLAY_NAME'] ?? '')
    await expect(page.locator('#field-cluster-name')).toHaveCount(0)
    await expect(page.locator('#field-csp')).toHaveValue('custom-cloud')
    await expect(page.getByLabel('Default role')).toHaveValue('no-access')
    await expect(page.locator('#field-cluster-type')).toHaveValue(
        'custom-runtime'
    )
    await expect(page.locator('#field-change-reason')).toBeVisible()
    await page.locator('#field-change-reason').fill('Tune feature settings')

    await page.locator('#btn-next').click()
    await expect(page.locator('#module-option-featureflags')).toBeChecked()
    await page.locator('#btn-next').click()

    const featureFlagsStep = page.locator(
        '.onboarding-step[data-step="featureflags"]'
    )
    await featureFlagsStep.locator('.step-header').click()
    await expect(
        featureFlagsStep.getByRole('checkbox', {
            name: 'Use Ambient Feature Flags',
        })
    ).toBeChecked()
    const configStepResponse = page.waitForResponse(
        function isConfigStep(response) {
            return (
                response.request().method() === 'POST' &&
                new URL(response.url()).pathname ===
                    `/api/v1/tenant/${tenantUUID}/edit/config/step`
            )
        }
    )
    await featureFlagsStep.locator('.step-done-btn').click()
    const response = await configStepResponse
    const configStepPayload = response.request().postDataJSON() as {
        cluster_name: string
        module_configs_toml: string
    }
    expect.soft(configStepPayload.cluster_name).toBe('test-dc')
    expect(configStepPayload).not.toHaveProperty('rbac')
    expect
        .soft(configStepPayload.module_configs_toml)
        .toContain(
            `datacenter_node_id = "${testData['EDIT_TENANT_HARDCODED_NODE_ID']}"`
        )
    expect.soft(response.status()).toBe(200)
})

test('status history table shows transitions', async ({ page, testData }) => {
    const tenantUUID = testData['TENANT_UUID'] ?? ''
    expect(tenantUUID, 'TENANT_UUID must be seeded by test setup').toBeTruthy()

    await page.goto(`/tenants/${tenantUUID}`)
    await expectPageHeader(page)

    const statusTable = await expectTable(page, {
        tableSelector: '#table-status-history-table',
    })
    await expect(
        statusTable.getByRole('heading', { name: 'Status History' })
    ).toBeVisible()

    const statusRows = statusTable.locator('nve-grid-row')
    await expect(statusRows).toHaveCount(EXPECTED_STATUS_HISTORY_COUNT)

    const currentStatusRow = statusRows.first()
    await expect(currentStatusRow).toContainText('Active')
    await expectCurrentRowHighlight(currentStatusRow)

    await expect
        .soft(statusTable.locator('nve-grid-row', { hasText: 'Creating' }))
        .toBeVisible()
    await expect
        .soft(statusTable.locator('nve-grid-row', { hasText: 'In Progress' }))
        .toBeVisible()
    await expect
        .soft(statusTable.locator('nve-grid-row', { hasText: 'Registered' }))
        .toBeVisible()
    await expect
        .soft(statusTable.locator('nve-grid-row', { hasText: 'Active' }))
        .toBeVisible()
})

test('config history table shows configuration', async ({ page, testData }) => {
    const tenantUUID = testData['TENANT_UUID'] ?? ''
    expect(tenantUUID, 'TENANT_UUID must be seeded by test setup').toBeTruthy()

    await page.goto(tenantDetailURL(tenantUUID))
    await expectPageHeader(page)

    const configTable = await expectTable(page, {
        tableSelector: '#table-config-history-table',
    })
    await expect(
        configTable.getByRole('heading', { name: 'Configuration History' })
    ).toBeVisible()

    const configRows = configTable.locator('nve-grid-row')
    await expect(configRows).toHaveCount(1)
    await expect(configRows.first()).toContainText('v1')
    await expectCurrentRowHighlight(configRows.first())
    await expect(
        configTable.locator('nve-grid-row', {
            hasText: 'Initial configuration',
        })
    ).toBeVisible()
})

test('tenant without active config shows empty configuration state', async ({
    page,
    testData,
}) => {
    const tenantUUID = testData['NO_ACTIVE_CONFIG_TENANT_UUID'] ?? ''
    expect(
        tenantUUID,
        'NO_ACTIVE_CONFIG_TENANT_UUID must be seeded by test setup'
    ).toBeTruthy()

    await page.goto(tenantDetailURL(tenantUUID))
    await expectPageHeader(page)

    const configCard = configurationCard(page)
    await expect(configCard).toBeVisible()
    await expect(configCard).toContainText('No active configuration.')
    await expect(configCard.locator('#config-edit-btn')).toHaveCount(0)
    await expect(configCard.locator('#config-edit')).toHaveCount(0)

    const configTable = await expectTable(page, {
        tableSelector: '#table-config-history-table',
    })
    await expect(
        configTable.getByRole('heading', { name: 'Configuration History' })
    ).toBeVisible()
})

test('validating tenant status preserves warning badge semantics', async ({
    page,
    testData,
}) => {
    const validatingTenantUUID = testData['VALIDATING_STATUS_TENANT_UUID'] ?? ''
    expect(
        validatingTenantUUID,
        'VALIDATING_STATUS_TENANT_UUID must be seeded by test setup'
    ).toBeTruthy()

    await page.goto(tenantDetailURL(validatingTenantUUID))
    await expectPageHeader(page)

    const detailsCard = page.locator('nve-card', {
        has: page.getByRole('heading', { name: 'Tenant Details' }),
    })
    const tenantStatusBadge = detailsCard.locator('nve-card-header nve-badge')
    await expect(tenantStatusBadge).toContainText('Validating')
    await expect(tenantStatusBadge).toHaveAttribute('status', 'warning')
})

test('stale validation write preserves active config badge', async ({
    page,
    testData,
}) => {
    const staleValidationTenantUUID =
        testData['STALE_VALIDATION_TENANT_UUID'] ?? ''
    expect(
        staleValidationTenantUUID,
        'STALE_VALIDATION_TENANT_UUID must be seeded by test setup'
    ).toBeTruthy()

    await page.goto(tenantDetailURL(staleValidationTenantUUID))
    await expectPageHeader(page)

    const configCard = configurationCard(page)
    const validationStatusBadge = configCard.locator(
        'nve-card-header nve-badge'
    )
    await expect.soft(validationStatusBadge).toContainText('active')
    await expect
        .soft(validationStatusBadge)
        .toHaveAttribute('status', 'success')
})
