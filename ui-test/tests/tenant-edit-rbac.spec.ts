// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test'
import { expect, takeScreenshot, test } from '@/utils/fixtures'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

async function openSettings(page: Page, tenant: string, csp?: string) {
    await page.goto(`/onboarding/edit/${tenant}?tenant=${tenant}`)
    if (csp) await page.getByLabel('Cloud Service Provider').fill(csp)
    for (const name of [
        'Tenant Information',
        'Select Modules',
        'Configure Modules',
    ]) {
        await expect(
            page.getByRole('heading', { name, exact: true })
        ).toBeVisible()
        await page.getByText('Next', { exact: true }).click()
    }
}

for (const policy of ['implicit', 'legacy'] as const) {
    test(`editing a tenant preserves ${policy} access controls until an explicit grant`, async ({
        page,
        request,
        baseURL,
    }, testInfo) => {
        const seed = await request.post(`/test/rbac/${policy}`)
        await expect(seed).toBeOK()
        const id = await seed.text()
        const owner = {
            'X-Test-Group': 'owners',
            'X-Test-User-Email': 'owner@example.com',
        }
        await page.route(new URL('/**', baseURL).href, (route) =>
            route.fallback({
                headers: { ...route.request().headers(), ...owner },
            })
        )
        const scripts = (group = 'auditors') =>
            request.get(`/api/v1/scripts?tenant=${id}`, {
                headers: {
                    'X-Test-Group': group,
                    'X-Test-User-Email': 'reader@example.com',
                },
            })
        const storedConfig = async (): Promise<string> => {
            const res = await request.get(`/api/v1/tenant/${id}/config`, {
                headers: owner,
            })
            await expect(res).toBeOK()
            return (await res.json()).config_toml
        }
        const saveButton = page.getByText('Save Changes', { exact: true })
        const save = async () => {
            await saveButton.click()
            await page.waitForURL((url) => url.pathname === `/tenants/${id}`)
        }

        expect((await scripts()).status()).toBe(403)
        await openSettings(page, id, 'example-cloud')
        let pendingStatus: number | undefined
        await page.route(
            '**/edit/finalize*',
            async (route) => {
                // The draft has been written, but the active config still serves requests.
                pendingStatus = (await scripts()).status()
                await route.fallback()
            },
            { times: 1 }
        )
        await save()
        expect(pendingStatus).toBe(403)
        expect((await scripts()).status()).toBe(403)
        const active = await storedConfig()
        expect(active).toContain('csp = "example-cloud"')
        if (policy === 'implicit') expect(active).not.toContain('default_role')

        await openSettings(page, id)
        await page.getByRole('heading', { name: 'Access Controls' }).click()
        await expect(page.getByLabel('Default role')).toHaveValue(
            policy === 'implicit' ? 'no-access' : 'viewer'
        )
        await takeScreenshot(page, testInfo, 'restored-access-controls')

        if (policy === 'implicit') {
            await page.getByText('Add group mapping', { exact: true }).click()
            await page
                .getByRole('textbox', { name: 'Group', exact: true })
                .last()
                .fill('auditors')
        } else {
            for (const kind of ['group', 'role', 'client']) {
                const role = page
                    .locator(`#rbac-${kind}-mappings [data-rbac-role]`)
                    .first()
                await expect(role.locator('option:checked')).toContainText(
                    'Unsupported role:'
                )
                await expect(role).toHaveValue(
                    kind === 'client' ? ' viewer ' : 'retired'
                )
                if (kind === 'client') {
                    await withExpectedConsoleErrors(
                        page,
                        async () => {
                            await saveButton.click()
                            await expect(
                                page.getByText(
                                    /rbac\.client_mappings\[0\]\.role must be one of/
                                )
                            ).toBeVisible()
                        },
                        { expectedHttpStatuses: [400] }
                    )
                }
                await role.selectOption('viewer')
            }
        }
        await save()
        expect((await scripts()).status()).toBe(200)
        const granted = await storedConfig()
        if (policy === 'implicit') {
            expect((await scripts('guests')).status()).toBe(403)
            expect(granted).toContain('group = " guests "\nrole = "viewer"')
        } else {
            expect(granted).toMatch(
                /group = "auditors"\nrole = "viewer"[\s\S]*group = "owners"\nrole = "admin"/
            )
            expect(granted).toContain('claim_role = "audit"\nrole = "viewer"')
            expect(granted).toContain('client_id = "reports"\nrole = "viewer"')
        }
    })
}
