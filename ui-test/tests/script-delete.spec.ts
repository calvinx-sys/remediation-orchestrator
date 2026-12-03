// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

test('deleting a tenant last script surfaces the backend validation error', async ({
    page,
    testData,
}) => {
    const onlyScriptName = testData['ONLY_SCRIPT_NAME']
    const onlyScriptTenantID = testData['ONLY_SCRIPT_TENANT_ID']
    expect(onlyScriptName, 'ONLY_SCRIPT_NAME must be seeded').toBeTruthy()
    expect(
        onlyScriptTenantID,
        'ONLY_SCRIPT_TENANT_ID must be seeded'
    ).toBeTruthy()

    await page.goto(`/script/${onlyScriptName}?tenant=${onlyScriptTenantID}`)
    await expectPageHeader(page)
    const deleteButton = page.getByLabel('Delete script')
    await expect(deleteButton).not.toHaveAttribute('disabled', '')
    await deleteButton.click()

    // NVE's host is exposed as generic without the shared ARIA overrides.
    const dialog = page.locator('nve-dialog')
    const dialogTitle = dialog.getByRole('heading', {
        name: 'Delete script',
        exact: true,
    })
    await expect(dialogTitle).toBeVisible()
    await withExpectedConsoleErrors(
        page,
        async function verifyBackendValidationError() {
            const submitButton = dialog
                .locator('nve-button')
                .filter({ hasText: 'Delete script' })
            await submitButton.click()

            const validationError = dialog.getByText(
                'invalid script bundle: bundle must contain at least one script'
            )
            await expect(validationError).toBeVisible()
            await expect(dialogTitle).toBeVisible()
            await expect(submitButton).toBeEnabled()

            let releaseUpdate!: () => void
            const released = new Promise<void>(function waitForRelease(
                resolve
            ) {
                releaseUpdate = resolve
            })
            await page.route(
                '**/api/v1/tenant/*/edit/bundle',
                async function holdUpdate(route) {
                    if (route.request().method() === 'PUT') await released
                    await route.continue()
                }
            )
            const update = page.waitForRequest(function isUpdate(request) {
                return (
                    request.method() === 'PUT' &&
                    request.url().includes('/edit/bundle')
                )
            })
            await submitButton.click()
            await update
            await page.keyboard.press('Escape')
            await expect(dialog).toHaveCount(0)
            const failedUpdate = page.waitForResponse(
                function isFailedUpdate(response) {
                    return (
                        response.request().method() === 'PUT' &&
                        response.url().includes('/edit/bundle')
                    )
                }
            )
            releaseUpdate()
            expect((await failedUpdate).status()).toBe(422)
            await expect(
                page.getByRole('heading', {
                    name: `Failed to delete ${onlyScriptName}`,
                    exact: true,
                })
            ).toHaveCount(0)
            await expect(dialog).toHaveCount(0)
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 422/,
            ],
        }
    )
})

test('deletion warns about workflow registrations before removing the script', async ({
    page,
}, testInfo) => {
    const fixtureResponse = await page.request.post(
        '/test/script-delete/fixture?tenant=default'
    )
    await expect(fixtureResponse).toBeOK()
    const fixture: Record<string, string> = await fixtureResponse.json()
    const scriptName = fixture['DELETE_SCRIPT_NAME']

    await page.goto(`/script/${encodeURIComponent(scriptName)}?tenant=default`)
    await expectPageHeader(page)
    await page.getByLabel('Delete script').click()

    // NVE's host is exposed as generic without the shared ARIA overrides.
    const dialog = page.locator('nve-dialog')
    const dialogTitle = dialog.getByRole('heading', {
        name: 'Delete script with workflows?',
        exact: true,
    })
    await expect(dialogTitle).toBeVisible()
    const workflowList = dialog.getByTestId('script-deletion-summary')
    await expect(workflowList).toBeVisible()
    await expect(workflowList).toHaveAttribute(
        'aria-label',
        'Workflow registrations removed with this script'
    )
    await expect(workflowList).toHaveAttribute('tabindex', '0')
    await expect(
        dialog.getByText(
            'The following 1 workflow registration will also be removed:'
        )
    ).toBeVisible()
    const workflowRegistrations = workflowList.getByRole('listitem')
    await expect(workflowRegistrations).toHaveCount(1)
    await expect.soft(workflowRegistrations).toContainText('delete_workflow')
    await expect(workflowRegistrations).toContainText('Disabled')
    const workflowsLink = dialog.getByRole('link', {
        name: 'Review workflow registrations',
        exact: true,
    })
    await expect(workflowsLink).toHaveAttribute('nve-text', 'link')
    await expect(workflowsLink).toHaveAttribute(
        'href',
        `/workflows?filter_script=${encodeURIComponent(scriptName)}&tenant=default`
    )

    const deleteButton = dialog
        .locator('nve-button')
        .filter({ hasText: 'Delete script' })
    await expect(deleteButton).toHaveAttribute('disabled', '')

    await dialog
        .getByRole('textbox', {
            name: `Type ${scriptName} to confirm`,
            exact: true,
        })
        .fill(scriptName)
    await expect(deleteButton).not.toHaveAttribute('disabled', '')
    await takeScreenshot(page, testInfo)

    let releaseBundleUpdate!: () => void
    const bundleUpdateReleased = new Promise<void>(function waitForRelease(
        resolve
    ) {
        releaseBundleUpdate = resolve
    })
    await page.route(
        '**/api/v1/tenant/default/edit/bundle',
        async function holdBundleUpdate(route) {
            if (route.request().method() !== 'PUT') {
                await route.continue()
                return
            }
            await bundleUpdateReleased
            await route.continue()
        }
    )
    const bundleUpdate = page.waitForRequest(function isBundleUpdate(request) {
        return (
            request.url().includes('/api/v1/tenant/default/edit/bundle') &&
            request.method() === 'PUT'
        )
    })

    await deleteButton.click()
    await bundleUpdate
    const cancelButton = dialog.getByText('Cancel', { exact: true })
    await expect(
        dialog.locator('nve-button').filter({ hasText: 'Delete script' })
    ).toHaveAttribute('disabled', '')
    await expect(cancelButton).toHaveAttribute('disabled', '')
    await expect(dialog).not.toHaveAttribute('closable', '')

    // Use a pointer click because locator.click() waits for disabled controls to enable.
    const cancelBounds = await cancelButton.boundingBox()
    expect(cancelBounds).not.toBeNull()
    await page.mouse.click(
        cancelBounds!.x + cancelBounds!.width / 2,
        cancelBounds!.y + cancelBounds!.height / 2
    )
    await expect(dialogTitle).toBeVisible()

    const urlBeforeDismissal = page.url()
    await page.keyboard.press('Escape')
    await expect(dialog).toHaveCount(0)
    const completedUpdate = page.waitForResponse(
        function isCompletedUpdate(response) {
            return (
                response.request().method() === 'PUT' &&
                response.url().includes('/edit/bundle')
            )
        }
    )
    releaseBundleUpdate()
    const response = await completedUpdate
    expect(response.ok()).toBe(true)
    await response.finished()
    await expect(page).toHaveURL(urlBeforeDismissal)
    await expect(
        page.getByRole('heading', { name: 'Script deleted', exact: true })
    ).toHaveCount(0)
    await page.goto('/script')
    await expect(
        page.getByTestId('script-item').filter({ hasText: scriptName })
    ).toHaveCount(0)
})
