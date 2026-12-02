// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test'
import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import {
    expectButton,
    expectDialog,
    expectNotification,
    expectPageHeader,
} from '@/utils/assertions'

async function createBlueGreenScript(
    page: Page
): Promise<Record<string, string>> {
    const fixtureResponse = await page.request.post(
        '/test/script-blue-green/fixture?tenant=default'
    )
    await expect(fixtureResponse).toBeOK()
    return fixtureResponse.json()
}

test.describe('Blue/Green Deployment States', () => {
    test.slow()

    test('correct actions for all 6 version states', async ({
        page,
    }, testInfo) => {
        const fixture = await createBlueGreenScript(page)
        const scriptName = fixture['BG_SCRIPT_NAME']
        const v1Id = fixture['BG_V1_ID']
        const v2Id = fixture['BG_V2_ID']
        const v3Id = fixture['BG_V3_ID']

        const actions = page.getByTestId('blue-green-actions')
        const versionsPanel = page.locator('#versions-items')
        const markBlue = expectButton(actions, {
            name: 'Set as Blue Deployment',
        })
        const dropdownTrigger = actions.locator(
            'nve-button[popovertarget="blue-green-dropdown"]'
        )

        async function expectMarkBlueOnly(): Promise<void> {
            await expect(markBlue).toBeVisible()
            await expect.soft(dropdownTrigger).not.toBeAttached()
        }

        async function expectBlueActions(pct: string): Promise<void> {
            const blueBtn = expectButton(actions, {
                name: `Blue Deployment: ${pct}%`,
            })
            await expect(blueBtn).toBeVisible()
            await expect.soft(markBlue).not.toBeAttached()
        }

        async function expectGreenWithBlueActions(pct: string): Promise<void> {
            const greenBtn = expectButton(actions, {
                name: `Green Deployment: ${pct}%`,
            })
            await expect(greenBtn).toBeVisible()
            await expect.soft(markBlue).not.toBeAttached()
        }

        await test.step('latest, no blue → Set Blue only, no green', async () => {
            await page.goto(`/script/${scriptName}/${v3Id}`)
            await expectPageHeader(page)
            await expectMarkBlueOnly()
            await expect
                .soft(versionsPanel)
                .not.toContainText('Blue Deployment:')
            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('set v2 as blue at 60% and verify treatment text updates', async () => {
            await page.goto(`/script/${scriptName}/${v2Id}`)
            await expectPageHeader(page)

            await markBlue.click()
            const dialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })

            await expect.soft(dialog).toContainText('Blue Deployment: 100%')
            await expect(dialog).toContainText('Green Deployment: 0%')

            await dialog.getByLabel('Blue / Green Deployment Split').fill('60')

            await expect.soft(dialog).toContainText('Blue Deployment: 60%')
            await expect(dialog).toContainText('Green Deployment: 40%')
            await takeScreenshot(page, testInfo)

            let releaseUpdate!: () => void
            const updateReleased = new Promise<void>(function waitForRelease(
                resolve
            ) {
                releaseUpdate = resolve
            })
            const updateURL = `**/api/v1/script/version/${v2Id}/update-percentage`
            await page.route(updateURL, async function holdUpdate(route) {
                await updateReleased
                await route.continue()
            })
            const updateRequest = page.waitForRequest(
                function isUpdate(request) {
                    return (
                        request.method() === 'POST' &&
                        request
                            .url()
                            .endsWith(
                                `/api/v1/script/version/${v2Id}/update-percentage`
                            )
                    )
                }
            )
            await dialog.getByLabel('Type "confirm" to proceed').fill('confirm')
            await expectButton(dialog, {
                name: 'Set as Blue Deployment',
            }).click()
            await updateRequest
            try {
                await expect(dialog).toBeVisible()
                await expect(dialog).not.toHaveAttribute('closable', '')
                await expect(
                    dialog.getByText('Cancel', { exact: true })
                ).toHaveAttribute('disabled', '')
            } finally {
                releaseUpdate()
            }

            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()
        })

        await test.step('not latest, blue → Blue Deployment: 60% + Clear Blue', async () => {
            await expectBlueActions('60')
        })

        await test.step('latest, other blue → Green Deployment: 40% + Set Blue', async () => {
            await page.goto(`/script/${scriptName}/${v3Id}`)
            await expectPageHeader(page)
            await expectGreenWithBlueActions('40')
        })

        await test.step('not latest, other blue → Set Blue only', async () => {
            await page.goto(`/script/${scriptName}/${v1Id}`)
            await expectPageHeader(page)
            await expectMarkBlueOnly()
        })

        await test.step('navigate to blue version and clear blue via modal', async () => {
            await page.goto(`/script/${scriptName}/${v2Id}`)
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
        })

        await test.step('not latest, no blue → Set Blue only', async () => {
            await expectMarkBlueOnly()
        })

        await test.step('clearing blue also clears green designation', async () => {
            await page.goto(`/script/${scriptName}/${v3Id}`)
            await expectPageHeader(page)
            await expectMarkBlueOnly()

            await expect
                .soft(versionsPanel)
                .not.toContainText('Blue Deployment:')
            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('cleared designations persist on reload', async () => {
            await page.reload()
            await expectPageHeader(page)
            await expectMarkBlueOnly()

            await expect
                .soft(versionsPanel)
                .not.toContainText('Blue Deployment:')
            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('100% blue on older version means latest gets 0%', async () => {
            await page.goto(`/script/${scriptName}/${v1Id}`)
            await expectPageHeader(page)

            await markBlue.click()
            const setDialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })
            await setDialog
                .getByLabel('Type "confirm" to proceed')
                .fill('confirm')
            await expectButton(setDialog, {
                name: 'Set as Blue Deployment',
            }).click()
            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()

            await page.goto(`/script/${scriptName}/${v3Id}`)
            await expectPageHeader(page)
            await expectGreenWithBlueActions('0')

            const v1Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v1Id })
            const v3Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v3Id })
            await expect.soft(v1Item).toContainText('Blue Deployment: 100%')
            await expect(v3Item).toContainText('Green Deployment: 0%')
        })

        await test.step('set latest (v3) as blue — range disabled at 100%', async () => {
            await dropdownTrigger.click()
            await actions
                .locator('nve-menu-item', { hasText: 'Set as Blue Deployment' })
                .click()
            const dialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })

            await expect(
                dialog.getByLabel('Blue / Green Deployment Split')
            ).toBeDisabled()
            await expect.soft(dialog).toContainText('Blue Deployment: 100%')
            await expect(dialog).toContainText('Green Deployment: 0%')

            await dialog.getByLabel('Type "confirm" to proceed').fill('confirm')
            await expectButton(dialog, {
                name: 'Set as Blue Deployment',
            }).click()

            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()
        })

        await test.step('latest AND blue → Blue Deployment: 100% + Clear Blue', async () => {
            await expectBlueActions('100')
        })

        await test.step('Edit is disabled when blue deployment is the latest version', async () => {
            await dropdownTrigger.click()
            const editItem = actions.locator('nve-menu-item', {
                hasText: 'Edit',
            })
            await expect(editItem).toHaveAttribute('disabled')
        })

        await test.step('reload and verify latest blue persists', async () => {
            await page.reload()
            await expectPageHeader(page)
            await expectBlueActions('100')
        })

        // --- CRUD edge-case coverage ---

        async function setBlueViaModal(opts?: { pct?: string }): Promise<void> {
            await markBlue.click()
            const dialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })
            if (opts?.pct) {
                await dialog
                    .getByLabel('Blue / Green Deployment Split')
                    .fill(opts.pct)
            }
            await dialog.getByLabel('Type "confirm" to proceed').fill('confirm')
            await expectButton(dialog, {
                name: 'Set as Blue Deployment',
            }).click()
            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()
        }

        async function promoteToBluViaModal(opts?: {
            pct?: string
        }): Promise<void> {
            await dropdownTrigger.click()
            await actions
                .locator('nve-menu-item', { hasText: 'Set as Blue Deployment' })
                .click()
            const dialog = await expectDialog(page, {
                header: 'Set as Blue Deployment',
                ignoreStep: true,
            })
            if (opts?.pct) {
                await dialog
                    .getByLabel('Blue / Green Deployment Split')
                    .fill(opts.pct)
            }
            await dialog.getByLabel('Type "confirm" to proceed').fill('confirm')
            await expectButton(dialog, {
                name: 'Set as Blue Deployment',
            }).click()
            await expectNotification(page, {
                title: 'Version set as Blue Deployment',
            })
            await expect(dropdownTrigger).toBeVisible()
        }

        async function clearBlueViaModal(): Promise<void> {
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
        }

        await test.step('clear blue to get clean state', async () => {
            await clearBlueViaModal()
            const vp = versionsPanel
            await expect.soft(vp).not.toContainText('Blue Deployment:')
            await expect(vp).not.toContainText('Green Deployment:')
        })

        await test.step('set latest (v3) as blue from clean state — no green created', async () => {
            await setBlueViaModal()
            await expectBlueActions('100')

            await expect
                .soft(versionsPanel)
                .not.toContainText('Green Deployment:')
            await expect(
                versionsPanel.locator('nve-tree-node').filter({ hasText: v3Id })
            ).toContainText('Blue Deployment: 100%')
        })

        await test.step('set non-latest (v2) as blue at 50% — latest auto-gets green', async () => {
            await page.goto(`/script/${scriptName}/${v2Id}`)
            await expectPageHeader(page)
            await setBlueViaModal({ pct: '50' })
            await expectBlueActions('50')

            const v2Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v2Id })
            const v3Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v3Id })
            await expect.soft(v2Item).toContainText('Blue Deployment: 50%')
            await expect(v3Item).toContainText('Green Deployment: 50%')
        })

        await test.step('auto-green upsert persists on reload', async () => {
            await page.reload()
            await expectPageHeader(page)
            await expectBlueActions('50')

            const v3Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v3Id })
            await expect(v3Item).toContainText('Green Deployment: 50%')
        })

        await test.step('set latest (v3) as blue when it is currently green — green removed', async () => {
            await page.goto(`/script/${scriptName}/${v3Id}`)
            await expectPageHeader(page)
            await expectGreenWithBlueActions('50')

            await promoteToBluViaModal()
            await expectBlueActions('100')

            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('green-to-blue transition persists on reload', async () => {
            await page.reload()
            await expectPageHeader(page)
            await expectBlueActions('100')
            await expect(versionsPanel).not.toContainText('Green Deployment:')
        })

        await test.step('set oldest (v1) as blue from clean state — auto-green on latest', async () => {
            await clearBlueViaModal()
            await page.goto(`/script/${scriptName}/${v1Id}`)
            await expectPageHeader(page)
            await setBlueViaModal()
            await expectBlueActions('100')

            const v1Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v1Id })
            const v3Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v3Id })
            await expect.soft(v1Item).toContainText('Blue Deployment: 100%')
            await expect(v3Item).toContainText('Green Deployment: 0%')
        })

        await test.step('move blue from v1 to v2 — green stays on latest (v3)', async () => {
            await page.goto(`/script/${scriptName}/${v2Id}`)
            await expectPageHeader(page)
            await setBlueViaModal({ pct: '70' })
            await expectBlueActions('70')

            const v2Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v2Id })
            const v3Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v3Id })
            const v1Item = versionsPanel
                .locator('nve-tree-node')
                .filter({ hasText: v1Id })
            await expect.soft(v2Item).toContainText('Blue Deployment: 70%')
            await expect.soft(v3Item).toContainText('Green Deployment: 30%')
            await expect(v1Item).not.toContainText('Blue Deployment:')
        })
    })
})

test('Green promotion stays at 100% when a newer version exists', async ({
    page,
}) => {
    const fixture = await createBlueGreenScript(page)
    const scriptName = fixture['BG_SCRIPT_NAME']
    const blueId = fixture['BG_V1_ID']
    const greenId = fixture['BG_V2_ID']

    await page.route(
        '**/api/v1/scripts/*/versions*',
        async function designateOlderGreen(route) {
            const response = await route.fetch()
            const versions = (await response.json()) as { id: string }[]
            await route.fulfill({
                response,
                json: versions.map(function withDesignation(version) {
                    return {
                        ...version,
                        designation:
                            version.id === blueId
                                ? 'stable'
                                : version.id === greenId
                                  ? 'latest'
                                  : '',
                        traffic_percentage:
                            version.id === blueId
                                ? 60
                                : version.id === greenId
                                  ? 40
                                  : 0,
                    }
                }),
            })
        }
    )

    await page.goto(`/script/${scriptName}/${greenId}`)
    await expectPageHeader(page)
    const actions = page.getByTestId('blue-green-actions')
    await expectButton(actions, { name: 'Green Deployment: 40%' }).click()
    await actions.getByTestId('set-blue-deployment').click()
    const dialog = await expectDialog(page, {
        header: 'Set as Blue Deployment',
        ignoreStep: true,
    })
    const split = dialog.getByRole('slider', {
        name: 'Blue / Green Deployment Split',
        exact: true,
    })
    await expect(split).toBeDisabled()
    await expect(split).toHaveValue('100')
    await expect.soft(dialog).toContainText('Blue Deployment: 100%')
    await expect(dialog).toContainText('Green Deployment: 0%')

    const submitted = page.waitForRequest(function isPromotion(request) {
        return (
            request.method() === 'POST' &&
            new URL(request.url()).pathname ===
                `/api/v1/script/version/${greenId}/update-percentage`
        )
    })
    await dialog
        .getByRole('textbox', {
            name: 'Type "confirm" to proceed',
            exact: true,
        })
        .fill('confirm')
    await expectButton(dialog, { name: 'Set as Blue Deployment' }).click()
    const request = await submitted
    const form = await new Response(request.postData(), {
        headers: { 'Content-Type': request.headers()['content-type'] },
    }).formData()
    expect(form.get('designation')).toBe('stable')
    expect(form.get('percentage')).toBe('100')
    await expectNotification(page, { title: 'Version set as Blue Deployment' })
})

test('script names and tags remain data in explorer actions', async ({
    page,
}) => {
    const fixture = await createBlueGreenScript(page)
    const scriptName = fixture['BG_SCRIPT_NAME']
    const v2Id = fixture['BG_V2_ID']
    const v3Id = fixture['BG_V3_ID']
    const maliciousName =
        "');document.documentElement.dataset.scriptXss='yes';//"
    const maliciousTag = `x" onmouseover="document.documentElement.dataset.tagXss='yes'`
    let hasStable = false

    await page.route(
        '**/api/v1/scripts/*/versions',
        async function supplyMetadata(route) {
            const response = await route.fetch()
            const versions = (await response.json()) as { id: string }[]
            await route.fulfill({
                response,
                json: versions.map(function withMetadata(version) {
                    return {
                        ...version,
                        name: maliciousName,
                        tags: [maliciousTag],
                        designation: hasStable
                            ? version.id === v2Id
                                ? 'stable'
                                : version.id === v3Id
                                  ? 'latest'
                                  : ''
                            : '',
                        traffic_percentage: version.id === v2Id ? 60 : 40,
                    }
                }),
            })
        }
    )
    await page.route(
        '**/api/v1/script/version/by-id/*',
        async function supplyContent(route) {
            const response = await route.fetch()
            const content = (await response.json()) as Record<string, unknown>
            await route.fulfill({
                response,
                json: { ...content, name: maliciousName, tags: [maliciousTag] },
            })
        }
    )
    await page.route(
        '**/api/v1/scripts/*/clear-stable',
        async function acknowledgeClear(route) {
            await route.fulfill({ json: {} })
        }
    )

    const actions = page.getByTestId('blue-green-actions')
    const root = page.locator('html')
    for (const state of ['unassigned', 'stable', 'latest']) {
        await test.step(`${state} version treats markup and quotes literally`, async () => {
            hasStable = state !== 'unassigned'
            const versionId = state === 'stable' ? v2Id : v3Id
            await page.goto(`/script/${scriptName}/${versionId}`)
            await expect(page.locator('#current-file')).toHaveText(
                maliciousName
            )
            await expectButton(page, { name: 'Edit Tags' }).click()
            const editor = page.locator('#tag-editor-container tag-editor')
            await expect(editor).toBeVisible()
            await expect.soft(editor).toHaveAttribute('data-tags', maliciousTag)
            await expect
                .soft(editor.locator('input[name="tags"]'))
                .toHaveValue(maliciousTag)
            const remove = editor.getByTestId('remove-tag')
            await expect(remove).toHaveAttribute(
                'aria-label',
                `Remove ${maliciousTag}`
            )
            await remove.hover()
            const eventAttributes = await remove.evaluate(
                function eventAttributeNames(button) {
                    return button
                        .getAttributeNames()
                        .filter(function isEvent(name) {
                            return name.toLowerCase().startsWith('on')
                        })
                }
            )
            expect(eventAttributes).toEqual([])
            await expect.soft(page.getByTestId('injected-tag')).toHaveCount(0)
            await expect.soft(root).not.toHaveAttribute('data-tag-xss', 'yes')
            await expect.soft(actions.locator('[onclick]')).toHaveCount(0)

            if (state === 'unassigned') {
                await expectButton(actions, {
                    name: 'Set as Blue Deployment',
                }).click()
                const dialog = await expectDialog(page, {
                    header: 'Set as Blue Deployment',
                    ignoreStep: true,
                })
                await expectButton(dialog, { name: 'Cancel' }).click()
            } else {
                const role = state === 'stable' ? 'Blue' : 'Green'
                const trigger = actions.locator('#blue-green-trigger')
                await trigger.click()
                await actions
                    .locator('nve-menu-item', { hasText: 'Edit' })
                    .click()
                const edit = await expectDialog(page, {
                    header: `Edit ${role} Deployment`,
                    ignoreStep: true,
                })
                await expectButton(edit, { name: 'Cancel' }).click()
                await trigger.click()
                await actions
                    .locator('nve-menu-item', { hasText: 'Clear' })
                    .click()
                const clear = await expectDialog(page, {
                    header: `Clear ${role} Deployment`,
                    ignoreStep: true,
                })
                const requestPromise = page.waitForRequest(
                    function isClear(request) {
                        return (
                            request.method() === 'POST' &&
                            request.url().endsWith('/clear-stable')
                        )
                    }
                )
                await expectButton(clear, {
                    name: `Clear ${role} Deployment`,
                }).click()
                const request = await requestPromise
                expect(
                    decodeURIComponent(new URL(request.url()).pathname)
                ).toBe(`/api/v1/scripts/${maliciousName}/clear-stable`)
                await expectNotification(page, {
                    title: `${role} Deployment cleared`,
                })
            }
            await expect(root).not.toHaveAttribute('data-script-xss', 'yes')
        })
    }
})

test.describe('Admin actions gated by role', () => {
    test('admin actions are rendered for maintainer', async ({ page }) => {
        const fixture = await createBlueGreenScript(page)
        const scriptName = fixture['BG_SCRIPT_NAME']
        const v3Id = fixture['BG_V3_ID']

        await withRole(page, 'maintainer')
        await page.goto(`/script/${scriptName}/${v3Id}`)
        await expectPageHeader(page)

        await expect(expectButton(page, { name: 'Edit Tags' })).toBeVisible()
        await expect(
            page.getByTestId('blue-green-actions').locator('nve-button').first()
        ).toBeVisible()
    })

    test('admin actions are hidden for viewer', async ({ page }) => {
        const fixture = await createBlueGreenScript(page)
        const scriptName = fixture['BG_SCRIPT_NAME']
        const v3Id = fixture['BG_V3_ID']

        await withRole(page, 'viewer')
        await page.goto(`/script/${scriptName}/${v3Id}`)
        await expectPageHeader(page)

        await expect(expectButton(page, { name: 'Edit Tags' })).toHaveCount(0)
        await expect(
            page.getByTestId('blue-green-actions').locator('nve-button')
        ).toHaveCount(0)
    })
})

test('version links encode script names as one path component', async ({
    page,
}) => {
    const fixture = await createBlueGreenScript(page)
    const name = 'a?b#c/d.star'
    const versionID = fixture['BG_V3_ID']
    await page.route(
        '**/script/**',
        async function renderExistingScriptShell(route) {
            if (!route.request().isNavigationRequest()) {
                await route.continue()
                return
            }
            const url = new URL(route.request().url())
            url.pathname = `/script/${fixture['BG_SCRIPT_NAME']}`
            const response = await route.fetch({ url: url.toString() })
            await route.fulfill({ response })
        }
    )
    await page.route(
        '**/api/v1/scripts/*/versions*',
        async function versionsForEncodedName(route) {
            await route.fulfill({
                json: [
                    {
                        id: versionID,
                        name,
                        tags: [],
                        designation: '',
                        traffic_percentage: 0,
                        active_workflow_count: 0,
                        created_at: '2026-01-01T00:00:00Z',
                        created_by: 'test-user',
                    },
                ],
            })
        }
    )
    await page.goto(`/script/${encodeURIComponent(name)}?view=versions`)
    const link = page.getByTestId('version-item').locator('a')
    await expect(page).toHaveURL(/[?&]view=versions(?:&|$)/)
    await expect(link).toHaveAttribute(
        'href',
        `/script/${encodeURIComponent(name)}/${encodeURIComponent(versionID)}${new URL(page.url()).search}`
    )
})
