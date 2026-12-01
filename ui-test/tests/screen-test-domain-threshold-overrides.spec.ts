// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import {
    expectDialog,
    expectNotification,
    expectPageHeader,
    expectRowContextMenuAction,
    expectTable,
} from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'
import type { Locator, Page, Response } from '@playwright/test'

const OVERRIDES_TABLE_SELECTOR =
    '#table-screentest-domain-threshold-overrides-table'
const OVERRIDE_REASON = 'Tenant B threshold override'

function domainDetailURL(domain: string, tenant: string): string {
    return `/screen-test/domain/${encodeURIComponent(domain)}?tenant=${encodeURIComponent(tenant)}`
}

async function selectDomainDetailTab(page: Page, name: string): Promise<void> {
    const tab = page
        .getByLabel('Domain detail sections', { exact: true })
        .getByText(name, { exact: true })
    await tab.click()
    await expect(
        page.getByRole('tabpanel', { name: new RegExp(name) })
    ).toBeVisible()
}

async function openThresholdOverridesTab(page: Page): Promise<void> {
    await selectDomainDetailTab(page, 'Threshold overrides')
    await expect(
        page.getByRole('region', { name: 'Threshold override management' })
    ).toBeVisible()
}

async function thresholdOverridesTable(page: Page) {
    return expectTable(page, {
        tableSelector: OVERRIDES_TABLE_SELECTOR,
        ignoreStep: true,
    })
}

async function addThresholdOverride(
    page: Page,
    options: {
        phases: string[]
        minNodes: number
        reason: string
        expectedDomain: string
        pipelineLabel?: string
        expectReplacementWarning?: boolean
    }
): Promise<Response> {
    await openThresholdOverridesTab(page)
    await page
        .getByRole('region', { name: 'Threshold override management' })
        .getByText('Add override', { exact: true })
        .click()
    const dialog = await expectDialog(page, {
        header: `Add threshold override: ${options.expectedDomain} (${options.pipelineLabel ?? 'e2e_touchless_pipeline'})`,
        ignoreStep: true,
    })
    if (options.expectReplacementWarning) {
        await expect(dialog).toContainText(
            'A new override replaces any active override for the selected phase(s).'
        )
    }
    for (const phase of options.phases) {
        await dialog.getByRole('checkbox', { name: phase }).check()
    }
    await dialog
        .getByRole('spinbutton', { name: 'Minimum nodes' })
        .fill(String(options.minNodes))
    await dialog
        .getByRole('textbox', { name: 'Reason (optional)' })
        .fill(options.reason)

    const responsePromise = page.waitForResponse(function isCreate(response) {
        const request = response.request()
        return (
            request.method() === 'POST' &&
            new URL(response.url()).pathname ===
                '/api/v1/screen-test/domain-threshold-overrides'
        )
    })
    await dialog.getByText('Add override', { exact: true }).click()
    const response = await responsePromise
    expect(response.status()).toBe(201)
    return response
}

function thresholdOverrideRow(
    table: Locator,
    phase: string,
    reason: string
): Locator {
    const phaseTag = table
        .page()
        .getByText(`${phase} override`, { exact: true })
    return table
        .getByTestId('table-row')
        .filter({ has: phaseTag })
        .filter({ hasText: reason })
}

test('domain threshold override create and revoke stay in the selected tenant and pipeline', async ({
    page,
    testData,
}, testInfo) => {
    const tenantResponse = await page.request.post(
        '/test/screen-test/domain-threshold-overrides/tenant?tenant=default'
    )
    await expect(tenantResponse).toBeOK()
    const tenantBUUID: string = (await tenantResponse.json())['TENANT_B_UUID']
    const domain = testData['DOMAIN'] ?? ''
    expect(domain, 'DOMAIN must be seeded by test setup').toBeTruthy()

    await withRole(page, 'operator')
    await page.goto(domainDetailURL(domain, tenantBUUID))
    await expectPageHeader(page)
    const thresholdCount = page.locator('[data-threshold-overrides-count]')
    const notificationCount = page.locator('[data-open-notifications-count]')
    await expect.soft(thresholdCount).toHaveText('0 active')
    await expect.soft(notificationCount).toHaveText('0 open')
    await page.evaluate(() => {
        ;(
            window as unknown as {
                updateOpenNotificationCount: (count: number) => void
            }
        ).updateOpenNotificationCount(1)
    })
    await expect
        .soft(notificationCount)
        .toHaveAttribute('prominence', 'emphasis')
    await page.evaluate(() => {
        ;(
            window as unknown as {
                updateOpenNotificationCount: (count: number) => void
            }
        ).updateOpenNotificationCount(0)
    })
    expect
        .soft(
            await notificationCount.evaluate((badge) =>
                badge.hasAttribute('prominence')
            )
        )
        .toBe(false)
    const domainStatusTab = page
        .getByLabel('Domain detail sections', { exact: true })
        .getByText('Domain status', { exact: true })
    await expect.soft(domainStatusTab).toHaveAttribute('selected', '')
    await expect
        .soft(page.getByTestId('topology-status-tab-panel'))
        .toBeVisible()
    await expect
        .soft(
            page.getByRole('region', { name: 'Threshold override management' })
        )
        .toBeHidden()
    await selectDomainDetailTab(page, 'Action notifications')
    await expect
        .soft(page.getByText('No open actions for this domain.'))
        .toBeVisible()
    await page.reload()
    await expect
        .soft(page.getByRole('tabpanel', { name: /Action notifications/ }))
        .toBeVisible()

    const createResponse = await addThresholdOverride(page, {
        phases: ['MRST'],
        minNodes: 1,
        reason: OVERRIDE_REASON,
        expectedDomain: domain,
    })
    expect
        .soft(await createResponse.request().headerValue('X-Tenant-UUID'))
        .toBe(tenantBUUID)
    await expect.soft(thresholdCount).toHaveText('1 active')
    await expect.soft(thresholdCount).toHaveAttribute('prominence', 'emphasis')
    const tenantBTable = await thresholdOverridesTable(page)
    const tenantBRow = thresholdOverrideRow(
        tenantBTable,
        'MRST',
        OVERRIDE_REASON
    )
    await expect(tenantBRow).toBeVisible()
    await expect.soft(tenantBRow).toContainText('1')
    await takeScreenshot(page, testInfo)

    for (const selected of [
        {
            id: 'e2e_touchless_spec_pipeline',
            label: 'e2e_touchless_spec_pipeline',
            phase: 'MRST',
        },
    ]) {
        await test.step(`${selected.label} create, refresh and revoke stay isolated`, async () => {
            const selector = page.getByRole('combobox', {
                name: 'ScreenTest results view',
            })
            await selector.selectOption(selected.id)
            await expect(page).toHaveURL(new RegExp(`pipeline=${selected.id}`))
            await openThresholdOverridesTab(page)
            await expect(thresholdCount).toHaveText('0 active')
            await expect(
                page.getByText(OVERRIDE_REASON, { exact: true })
            ).toHaveCount(0)

            const createResponse = await addThresholdOverride(page, {
                phases: [selected.phase],
                minNodes: 1,
                reason: `${selected.label} threshold override`,
                expectedDomain: domain,
                pipelineLabel: selected.label,
            })
            expect(
                new URL(createResponse.url()).searchParams.get('pipeline')
            ).toBe(selected.id)
            await expect(thresholdCount).toHaveText('1 active')
            await expect(
                page.getByText(`${selected.label} threshold override`, {
                    exact: true,
                })
            ).toBeVisible()
            await expect(
                page.getByText(OVERRIDE_REASON, { exact: true })
            ).toHaveCount(0)

            await page.reload()
            await openThresholdOverridesTab(page)
            await expect(thresholdCount).toHaveText('1 active')
            await expect(
                page.getByText(OVERRIDE_REASON, { exact: true })
            ).toHaveCount(0)
            const selectedTable = await thresholdOverridesTable(page)
            const selectedRow = thresholdOverrideRow(
                selectedTable,
                selected.phase,
                `${selected.label} threshold override`
            )
            const selectedRevokeAction = await expectRowContextMenuAction(
                selectedRow,
                {
                    action: 'Revoke',
                    ignoreStep: true,
                }
            )
            await selectedRevokeAction.click()
            const revokeDialog = await expectDialog(page, {
                header: `Revoke ${selected.phase} threshold override (${selected.label})?`,
                ignoreStep: true,
            })
            const revokeResponsePromise = page.waitForResponse(
                function isSelectedPipelineRevoke(response) {
                    const url = new URL(response.url())
                    return (
                        response.request().method() === 'POST' &&
                        /\/domain-threshold-overrides\/\d+\/revoke$/.test(
                            url.pathname
                        ) &&
                        url.searchParams.get('pipeline') === selected.id
                    )
                }
            )
            await revokeDialog
                .getByText('Revoke override', { exact: true })
                .click()
            expect((await revokeResponsePromise).status()).toBe(204)
            await expect(thresholdCount).toHaveText('0 active')

            await selector.selectOption({ label: 'Manual / Other' })
            await expect(
                page.getByRole('region', {
                    name: 'Threshold override management',
                    includeHidden: true,
                })
            ).toHaveCount(0)
            await selector.selectOption({ label: 'e2e_touchless_pipeline' })
            await openThresholdOverridesTab(page)
            await expect(thresholdCount).toHaveText('1 active')
            await expect(
                page.getByText(OVERRIDE_REASON, { exact: true })
            ).toBeVisible()
            await expect(
                page.getByText(`${selected.label} threshold override`, {
                    exact: true,
                })
            ).toHaveCount(0)
        })
    }
    await page.goto(domainDetailURL(domain, 'default'))
    await openThresholdOverridesTab(page)
    const tenantATable = await thresholdOverridesTable(page)
    await expect(tenantATable.getByText(OVERRIDE_REASON)).toHaveCount(0)

    await page.goto(domainDetailURL(domain, tenantBUUID))
    await openThresholdOverridesTab(page)
    const tenantBRevokeTable = await thresholdOverridesTable(page)
    const tenantBRevokeRow = thresholdOverrideRow(
        tenantBRevokeTable,
        'MRST',
        OVERRIDE_REASON
    )
    const revokeAction = await expectRowContextMenuAction(tenantBRevokeRow, {
        action: 'Revoke',
        ignoreStep: true,
    })
    await revokeAction.click()

    const dialog = await expectDialog(page, {
        header: 'Revoke MRST threshold override (e2e_touchless_pipeline)?',
        ignoreStep: true,
    })
    const responsePromise = page.waitForResponse(function isRevoke(response) {
        const request = response.request()
        return (
            request.method() === 'POST' &&
            /^\/api\/v1\/screen-test\/domain-threshold-overrides\/\d+\/revoke$/.test(
                new URL(response.url()).pathname
            )
        )
    })
    await dialog
        .locator('nve-button')
        .filter({ hasText: /^Revoke override$/ })
        .click()
    const revokeResponse = await responsePromise
    expect(revokeResponse.status()).toBe(204)
    expect
        .soft(await revokeResponse.request().headerValue('X-Tenant-UUID'))
        .toBe(tenantBUUID)
    await expectNotification(page, {
        title: 'MRST threshold override revoked',
        ignoreStep: true,
    })
    await expect.soft(thresholdCount).toHaveText('0 active')
    expect
        .soft(
            await thresholdCount.evaluate((badge) =>
                badge.hasAttribute('prominence')
            )
        )
        .toBe(false)
    await expect(tenantBRevokeRow).toBeVisible()
    await expect(
        tenantBRevokeRow.locator('nve-grid-cell[data-col-id="status"]')
    ).toContainText('Invalidated')
    await expect(
        tenantBRevokeRow.locator('[data-revoke-threshold-override]')
    ).toHaveCount(0)

    await selectDomainDetailTab(page, 'Threshold overrides')
    await selectDomainDetailTab(page, 'Domain status')
    const sortResponsePromise = page.waitForResponse(
        function isSNSTSort(response) {
            const url = new URL(response.url())
            return (
                url.pathname === `/screen-test/domain/${domain}` &&
                url.searchParams.get('sort') === 'phase:SNST'
            )
        }
    )
    await page
        .getByTestId('topology-status-tab-panel')
        .locator('nve-grid-column[data-col-id="phase:SNST"] nve-sort-button')
        .click()
    await sortResponsePromise
    await expect(page).toHaveURL(/[?&]tab=topology-status(?:&|$)/)

    await selectDomainDetailTab(page, 'Action notifications')
    const notificationURL = new URL(page.url())
    expect.soft(notificationURL.searchParams.get('sort')).toBeNull()
    expect.soft(notificationURL.searchParams.get('dir')).toBeNull()
    expect.soft(notificationURL.searchParams.get('page')).toBeNull()
    expect.soft(notificationURL.searchParams.get('page_size')).toBeNull()

    await selectDomainDetailTab(page, 'Domain status')
    const restoredDomainURL = new URL(page.url())
    expect.soft(restoredDomainURL.searchParams.get('sort')).toBe('phase:SNST')
    expect.soft(restoredDomainURL.searchParams.get('dir')).toBe('asc')
    expect.soft(restoredDomainURL.searchParams.get('page')).toBe('1')
    expect.soft(restoredDomainURL.searchParams.get('page_size')).toBe('25')
})

test('revoke reports when the pipeline consumed the override first', async ({
    page,
    testData,
}) => {
    const domain = testData['DOMAIN'] ?? ''
    expect(domain, 'DOMAIN must be seeded by test setup').toBeTruthy()

    await withRole(page, 'operator')
    await page.goto(domainDetailURL(domain, 'default'))
    await expectPageHeader(page)

    const reason = 'Consumed before revoke'
    await addThresholdOverride(page, {
        phases: ['MNST'],
        minNodes: 1,
        reason,
        expectedDomain: domain,
    })
    const table = await thresholdOverridesTable(page)
    const row = thresholdOverrideRow(table, 'MNST', reason)

    const revokeAction = await expectRowContextMenuAction(row, {
        action: 'Revoke',
        ignoreStep: true,
    })
    const overrideID = await revokeAction.getAttribute('data-override-id')
    if (!overrideID) {
        throw new Error('Revoke action is missing its threshold override ID')
    }
    await revokeAction.click()

    const dialog = await expectDialog(page, {
        header: 'Revoke MNST threshold override (e2e_touchless_pipeline)?',
        ignoreStep: true,
    })
    const consumeResponse = await page.request.post(
        `/test/screen-test/domain-threshold-overrides/${overrideID}/consume?tenant=default`
    )
    expect(consumeResponse.status()).toBe(204)

    await withExpectedConsoleErrors(
        page,
        async function revokeConsumedOverride() {
            await dialog
                .locator('nve-button')
                .filter({ hasText: /^Revoke override$/ })
                .click()

            await expectNotification(page, {
                title: 'MNST threshold override was already used',
                ignoreStep: true,
            })
            await expect(
                page.locator('#global-notifications nve-notification', {
                    hasText: 'MNST threshold override was already used',
                })
            ).toContainText(
                'The pipeline consumed this override before it could be revoked.'
            )
            const usedRow = thresholdOverrideRow(table, 'MNST', reason)
            const statusCell = usedRow.locator(
                'nve-grid-cell[data-col-id="status"]'
            )
            await expect(statusCell).toContainText('Used')
            await expect(statusCell.locator('time-renderer')).toBeVisible()
            await expect(
                usedRow.locator('[data-revoke-threshold-override]')
            ).toHaveCount(0)
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 409/,
            ],
        }
    )

    await page.reload()
    await openThresholdOverridesTab(page)
    const reloadedUsedRow = thresholdOverrideRow(
        await thresholdOverridesTable(page),
        'MNST',
        reason
    )
    await expect(reloadedUsedRow).toBeVisible()
    await expect(
        reloadedUsedRow.locator('nve-grid-cell[data-col-id="status"]')
    ).toContainText('Used')
})

test('multi-phase create supersedes an active phase and refreshes the table', async ({
    page,
    testData,
}) => {
    const domain = testData['DOMAIN'] ?? ''
    expect(domain, 'DOMAIN must be seeded by test setup').toBeTruthy()

    await withRole(page, 'operator')
    await page.goto(domainDetailURL(domain, 'default'))
    await expectPageHeader(page)

    const previousReason = 'Previous MRST override'
    await addThresholdOverride(page, {
        phases: ['MRST'],
        minNodes: 2,
        reason: previousReason,
        expectedDomain: domain,
    })
    const table = await thresholdOverridesTable(page)
    const currentReason = 'Current MRST and WLST overrides'
    await addThresholdOverride(page, {
        phases: ['MRST', 'WLST'],
        minNodes: 1,
        reason: currentReason,
        expectedDomain: domain,
        expectReplacementWarning: true,
    })
    await expect(
        thresholdOverrideRow(table, 'MRST', previousReason)
    ).toHaveCount(0)
    for (const phase of ['MRST', 'WLST']) {
        const row = thresholdOverrideRow(table, phase, currentReason)
        await expect(row).toBeVisible()
        await expect(
            row.locator('nve-grid-cell[data-col-id="status"]')
        ).toContainText('Active')
        await expect(
            row.locator('nve-grid-cell[data-col-id="override_min_nodes"]')
        ).toHaveText('1')
    }
})
