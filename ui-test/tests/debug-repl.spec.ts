// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import {
    expectButton,
    expectDialog,
    expectNotification,
    expectPageHeader,
    expectTableRow,
} from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

test('page loads without error', async ({ page }) => {
    await page.goto('/debug/repl')
    await expectPageHeader(page)
})

test('REPL completes nested module functions and shows their parameters', async ({
    page,
}) => {
    const moduleName = 'nico'
    const moduleHeader = { name: moduleName, doc: 'NICo bindings.' }
    await page.route('**/debug/repl/*/completions', async (route) => {
        await route.fulfill({
            json: [
                {
                    ...moduleHeader,
                    functions: [],
                    constants: [],
                    types: [],
                },
            ],
        })
    })
    // The module doc is served in two pages to cover cursor pagination.
    await page.route(
        /\/debug\/repl\/[^/]+\/completions\/nico\?cursor=\d+$/,
        async (route) => {
            const cursor = new URL(route.request().url()).searchParams.get(
                'cursor'
            )
            if (cursor === '0') {
                await route.fulfill({
                    json: {
                        ...moduleHeader,
                        functions: [],
                        constants: [
                            {
                                name: 'grpc',
                                type: 'nico.Module',
                                doc: 'NICo gRPC bindings.',
                            },
                        ],
                        types: [],
                        nextCursor: 1,
                    },
                })
                return
            }
            await route.fulfill({
                json: {
                    ...moduleHeader,
                    functions: [],
                    constants: [],
                    types: [
                        {
                            name: 'nico.Module',
                            doc: 'NICo gRPC bindings.',
                            attributes: [],
                            functions: [
                                {
                                    name: 'find_machine_ids',
                                    doc: 'Find matching machine IDs.',
                                    params: [
                                        {
                                            name: 'request',
                                            type: 'dict[string:any]',
                                            doc: 'Search criteria.',
                                            optional: false,
                                        },
                                        {
                                            name: 'attrs',
                                            type: 'dict[string:any]',
                                            doc: 'Additional attributes.',
                                            optional: true,
                                        },
                                        {
                                            name: 'retry',
                                            type: 'bool',
                                            doc: 'Retry failed requests.',
                                            optional: true,
                                        },
                                    ],
                                    returns: [],
                                },
                            ],
                        },
                    ],
                },
            })
        }
    )

    await page.goto('/debug/repl')
    await page.getByText('Create REPL Session', { exact: true }).first().click()
    const dialog = await expectDialog(page, { header: 'Create REPL Session' })
    await expectButton(dialog, { name: 'Create REPL Session' }).click()

    const editor = page.getByRole('code')
    const suggestionList = page.getByRole('listbox', {
        name: 'Suggest',
        exact: true,
    })
    const suggestions = suggestionList.getByRole('listitem')
    const requestSuggestion = suggestions.filter({ hasText: 'request=' })
    const retrySuggestion = suggestions.filter({ hasText: 'retry=' })
    await editor.click()
    await page.keyboard.type('nico.grpc.fin')
    await expect(
        suggestions.filter({ hasText: 'find_machine_ids' })
    ).toBeVisible()

    await page.keyboard.press('Escape')
    await page.keyboard.press('Shift+Enter')
    await page.keyboard.type('nico.grpc.find_machine_ids(')
    await expect(
        page.locator('.parameter-hints-widget').getByText('find_machine_ids')
    ).toBeVisible()
    await expect(requestSuggestion).toBeVisible()
    await expect(retrySuggestion).toBeVisible()
    await expect(suggestions).toHaveText([/request=/, /attrs=/, /retry=/])
    const parameterDocs = page.getByText('Search criteria.', { exact: true })
    await expect(parameterDocs).toBeVisible()
    for (const height of [1200, 600]) {
        await page.setViewportSize({ width: 1200, height })
        await expect
            .poll(async function () {
                const helpBox = await parameterDocs.boundingBox()
                const suggestBox = await suggestionList.boundingBox()
                if (!helpBox || !suggestBox) return false
                return (
                    helpBox.y >= 0 &&
                    suggestBox.y >= 0 &&
                    helpBox.y + helpBox.height <= suggestBox.y
                )
            })
            .toBe(true)
    }
    await page.keyboard.type('request={},')
    await expect(retrySuggestion).toBeVisible()
    await page.keyboard.type(' ')
    await expect(requestSuggestion).toBeHidden()
    await expect(retrySuggestion).toBeVisible()

    await page.keyboard.press('Escape')
    await page.keyboard.press('Control+A')
    await page.keyboard.type(
        'nico.grpc.find_machine_ids({"query": "a,b", "limit": 1}, '
    )
    await page.keyboard.press('Control+Space')
    await expect(requestSuggestion).toBeHidden()
    await expect(suggestions.filter({ hasText: 'attrs=' })).toBeVisible()
    const activeParameter = page.locator(
        '.parameter-hints-widget .parameter.active'
    )
    await expect(activeParameter).toContainText('attrs=')
    await page.keyboard.type('retry=')
    await page.keyboard.press('Control+Shift+Space')
    await expect(activeParameter).toContainText('retry=')
})

// Note: nve-button uses ElementInternals.role='button' (not a native <button> or role attribute),
// which Playwright's getByRole('button') does not reliably detect. Use getByText for nve-button clicks.
test('creates, views, and ends a REPL session', async ({ page }, testInfo) => {
    test.setTimeout(30_000)
    await page.goto('/debug/repl')
    await expectPageHeader(page)

    await page.getByText('Create REPL Session', { exact: true }).first().click()

    const dialog = await expectDialog(page, { header: 'Create REPL Session' })

    await dialog.getByLabel('Datacenter ID (optional)').fill('test-datacenter')
    await expectButton(dialog, { name: 'Create REPL Session' }).click()

    await page.waitForURL(/\/debug\/repl\//)
    await expect(page.locator('maestro-empty-state')).toBeVisible()
    await page.getByText('Snippets', { exact: true }).click()
    await expect(page.getByTestId('repl-snippets-dropdown')).toHaveCSS(
        'opacity',
        '1'
    )
    const dynamicSessionValues = [
        page.getByText(/^repl_[a-f0-9-]+$/, { exact: true }),
        page.getByTestId('repl-started-at'),
        page.getByTestId('repl-duration'),
    ]
    for (const value of dynamicSessionValues) {
        await expect(value).toHaveCount(1)
    }
    await takeScreenshot(page, testInfo, 'repl-snippets', true, {
        hide: dynamicSessionValues,
    })
    await page.setViewportSize({ width: 768, height: 1024 })
    await takeScreenshot(page, testInfo, 'repl-snippets-narrow', true, {
        hide: dynamicSessionValues,
    })
    await page.keyboard.press('Escape')
    await page.setViewportSize({ width: 1200, height: 1200 })

    const sessionId = page.url().split('/debug/repl/')[1].split('?')[0]

    await test.step('execute sleep command and verify timestamps differ', async () => {
        // Type into the Monaco editor
        const editor = page.locator('nve-monaco-editor')
        await editor.click()
        await page.keyboard.type("sleep('1s')")
        await page.keyboard.press('Enter')

        // Wait for execution to complete (output message appears)
        const outputEntry = page.locator(
            '[data-testid="message-sender"][data-message-kind="output"]'
        )
        await expect(outputEntry.first()).toBeVisible({ timeout: 10_000 })

        // Verify input and output timestamps differ (output reflects completion time)
        const timeRenderers = page.locator('#repl-output time-renderer')
        const count = await timeRenderers.count()
        expect(count).toBeGreaterThanOrEqual(2)
        const inputTime = await timeRenderers.nth(0).getAttribute('timestamp')
        const outputTime = await timeRenderers.nth(1).getAttribute('timestamp')
        expect(inputTime).not.toEqual(outputTime)
    })

    await page.getByText('Back to Sessions', { exact: true }).click()
    await expect(page).toHaveURL(/\/debug\/repl(\?|$)/)

    const sessionRow = await expectTableRow(page, { hasText: sessionId })
    await expect(
        sessionRow.locator('maestro-temporal-status-tag[status="RUNNING"]')
    ).toBeVisible({ timeout: 10_000 })

    await sessionRow.getByRole('link', { name: sessionId }).click()
    await expect(page).toHaveURL(new RegExp(`/debug/repl/${sessionId}(\\?|$)`))

    // End session via confirmation dialog
    await page.getByText('End Session', { exact: true }).click()
    const endDialog = await expectDialog(page, { header: 'End REPL Session' })
    await expectButton(endDialog, { name: 'End REPL Session' }).click()

    await expect(
        page.getByText('This session is no longer active.')
    ).toBeVisible()

    await page.getByText('Back to Sessions', { exact: true }).click()
    await expect(page).toHaveURL(/\/debug\/repl(\?|$)/)

    const updatedSessionRow = await expectTableRow(page, { hasText: sessionId })
    await expect(
        updatedSessionRow.locator(
            'maestro-temporal-status-tag[status="COMPLETED"]'
        )
    ).toBeVisible()
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/debug/repl')
    await takeScreenshot(page, testInfo)
})

test('screenshot test repl session detail', async ({
    page,
    testData,
}, testInfo) => {
    const workflowId = testData['REPL_WORKFLOW_ID']
    await page.goto(`/debug/repl/${workflowId}`)
    await expectPageHeader(page)

    await test.step('assert user messages display actual sender username', async () => {
        const userSenders = page.locator(
            '[data-testid="message-sender"][data-message-kind="user"]'
        )
        const count = await userSenders.count()
        for (let i = 0; i < count; i++) {
            await expect.soft(userSenders.nth(i)).not.toHaveText('user')
        }
    })

    await takeScreenshot(page, testInfo)
})

test('copying REPL content confirms with a tooltip', async ({
    page,
    context,
    testData,
}) => {
    const workflowId = testData['REPL_WORKFLOW_ID']
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.emulateMedia({ colorScheme: 'light' })
    await page.goto(`/debug/repl/${workflowId}`)
    await expect(page.locator('html')).toHaveAttribute(
        'nve-theme',
        'light nvidia-sans'
    )

    const copyCommandButton = page.getByLabel('Copy command').first()
    const copyOutputButton = page.getByLabel('Copy output').first()
    const tooltip = page.locator('#repl-actions-tooltip')

    await copyCommandButton.hover()
    await expect(tooltip).toHaveCSS('opacity', '1')
    await expect(tooltip).toHaveText('Copy command')
    await copyCommandButton.click()

    await expect(tooltip).toHaveCSS('opacity', '1')
    await expect(tooltip).toHaveText('Copied')
    await expect(tooltip.locator('nve-icon')).toHaveCount(0)
    await expect(tooltip).toHaveAttribute(
        'style',
        /--background:.*--nve-sys-support-success-color/
    )
    await expect(tooltip).toHaveAttribute(
        'style',
        /--color:.*--nve-sys-text-white-color/
    )
    await expect(page.getByRole('heading', { name: 'Copied' })).toHaveCount(0)

    await page.mouse.move(0, 0)
    await expect(tooltip).toHaveCSS('visibility', 'hidden')
    await expect(tooltip).toHaveCSS('opacity', '0')

    await copyOutputButton.hover()
    await expect(tooltip).toHaveCSS('visibility', 'visible')
    await expect(tooltip).toHaveCSS('opacity', '1')
    await expect(tooltip).toHaveText('Copy output')
    await expect(tooltip).not.toHaveAttribute('style', /--background/)
    await expect(tooltip).not.toHaveAttribute('style', /--border/)
    await expect(tooltip).not.toHaveAttribute('style', /--color/)
})

test('cell analysis endpoint returns valid json for unknown message id', async ({
    page,
    testData,
}) => {
    const workflowId = testData['REPL_WORKFLOW_ID']
    const resp = await page.request.get(
        `/api/v1/repl/debug?workflow_id=${workflowId}&cell_id=nonexistent-msg`
    )
    expect(resp.ok()).toBeTruthy()
    const body = await resp.json()
    expect(body).toHaveProperty('events')
    expect(Array.isArray(body.events)).toBeTruthy()
    expect(body).toHaveProperty('workflow_status', 'COMPLETED')
})

test('opening timeline for an executed cell shows the timeline', async ({
    page,
    testData,
}, testInfo) => {
    const workflowId = testData['REPL_WORKFLOW_ID']
    const messageId = testData['REPL_CELL_MESSAGE_ID']

    await page.goto(`/debug/repl/${workflowId}`)
    await expectPageHeader(page)

    const messageEntry = page.locator(`[data-message-id="${messageId}"]`)
    await messageEntry.getByLabel('View timeline').click()

    const timeline = messageEntry.locator('[data-testid="cell-timeline"]')
    await expect(timeline).toBeVisible()

    await takeScreenshot(page, testInfo)

    await messageEntry.getByLabel('Hide timeline').click()
    await expect(timeline).toBeHidden()
})

test('creates a session with a name and shows it in the list', async ({
    page,
}) => {
    await page.goto('/debug/repl')
    await expectPageHeader(page)

    const sessionName = `test-session-${Date.now()}`

    await test.step('create session with name', async () => {
        await page
            .getByText('Create REPL Session', { exact: true })
            .first()
            .click()
        const dialog = await expectDialog(page, {
            header: 'Create REPL Session',
        })
        await dialog.getByLabel('Session Name (optional)').fill(sessionName)
        await expectButton(dialog, { name: 'Create REPL Session' }).click()
        await expect(page).toHaveURL(/\/debug\/repl\//)
    })

    await test.step('verify name appears in list', async () => {
        await page.getByText('Back to Sessions', { exact: true }).click()
        await expect(page).toHaveURL(/\/debug\/repl(\?|$)/)
        await expectTableRow(page, { hasText: sessionName })
    })
})

test('session name displays in detail panel', async ({ page }) => {
    await page.goto('/debug/repl')
    await expectPageHeader(page)

    const sessionName = `detail-panel-${Date.now()}`

    await page.getByText('Create REPL Session', { exact: true }).first().click()
    const dialog = await expectDialog(page, {
        header: 'Create REPL Session',
    })
    await dialog.getByLabel('Session Name (optional)').fill(sessionName)
    await expectButton(dialog, { name: 'Create REPL Session' }).click()
    await expect(page).toHaveURL(/\/debug\/repl\//)

    const panel = page.locator('#repl-panel')
    await expect(panel.getByText(sessionName)).toBeVisible()
})

test('rename session via edit button', async ({ page }) => {
    await page.goto('/debug/repl')
    await expectPageHeader(page)

    await test.step('create unnamed session', async () => {
        await page
            .getByText('Create REPL Session', { exact: true })
            .first()
            .click()
        const dialog = await expectDialog(page, {
            header: 'Create REPL Session',
        })
        await expectButton(dialog, { name: 'Create REPL Session' }).click()
        await expect(page).toHaveURL(/\/debug\/repl\//)
    })

    const panel = page.locator('#repl-panel')
    await expect(panel.getByText('Unnamed session')).toBeVisible()

    const newName = `renamed-${Date.now()}`

    const workflowID = page.url().split('/debug/repl/')[1].split('?')[0]

    await test.step('rename via API and verify panel updates', async () => {
        const response = await page.request.put(
            `/debug/repl/${workflowID}/name`,
            {
                form: { session_name: newName },
            }
        )
        expect(
            response.ok(),
            `PUT /name returned ${response.status()}`
        ).toBeTruthy()

        // Reload to pick up the new name
        await page.reload()
        await expect(panel.getByText(newName)).toBeVisible({ timeout: 10_000 })
        await expect(panel.getByText('Unnamed session')).toBeHidden()
    })
})

test('ending a session shows the error when the server rejects it', async ({
    page,
}) => {
    await page.goto('/debug/repl')
    await expectPageHeader(page)
    await page.getByText('Create REPL Session', { exact: true }).first().click()
    const dialog = await expectDialog(page, { header: 'Create REPL Session' })
    await expectButton(dialog, { name: 'Create REPL Session' }).click()
    await expect(page).toHaveURL(/\/debug\/repl\//)

    // The browser started this session, so the server would accept its !exit.
    // The stub stands in for the 403 a user who did not start it gets.
    await page.route(
        '**/debug/repl/*/message',
        async function rejectMessage(route) {
            await route.fulfill({
                status: 403,
                json: { error: 'REPL session belongs to a different user' },
            })
        }
    )
    await withExpectedConsoleErrors(
        page,
        async function endRejectedSession() {
            await page.getByText('End Session', { exact: true }).click()
            const endDialog = await expectDialog(page, {
                header: 'End REPL Session',
            })
            await expectButton(endDialog, { name: 'End REPL Session' }).click()
            await expectNotification(page, { title: 'Error ending session' })
            await expect(
                page.locator('#global-notifications nve-notification', {
                    hasText: 'REPL session belongs to a different user',
                })
            ).toBeVisible()
        },
        {
            expectedErrors: [/Error ending session/],
            expectedHttpStatuses: [403],
        }
    )
})

test.describe('REPL actions gated by role', () => {
    test('create session button is hidden for viewer', async ({ page }) => {
        await withRole(page, 'viewer')
        await page.goto('/debug/repl')
        await expectPageHeader(page)

        await expect(
            page.getByText('Create REPL Session', { exact: true })
        ).toHaveCount(0)
    })

    test('viewer can list and open another user session in view-only mode', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['OTHER_USER_REPL_WORKFLOW_ID']
        const sessionName = testData['OTHER_USER_REPL_SESSION_NAME']
        expect(
            workflowId,
            'OTHER_USER_REPL_WORKFLOW_ID must be seeded'
        ).toBeTruthy()
        expect(
            sessionName,
            'OTHER_USER_REPL_SESSION_NAME must be seeded'
        ).toBeTruthy()

        await withRole(page, 'viewer')
        await page.goto('/debug/repl')
        await expectPageHeader(page)

        const sessionRow = await expectTableRow(page, { hasText: sessionName })
        await expect(
            sessionRow.getByText('other-user@example.com')
        ).toBeVisible()

        await sessionRow.getByRole('link', { name: workflowId }).click()
        await expect(page).toHaveURL(
            new RegExp(`/debug/repl/${workflowId}(\\?|$)`)
        )

        const panel = page.locator('#repl-panel')
        await expect(panel.getByText('other-user@example.com')).toBeVisible()

        await expect(page.getByText('Execute', { exact: true })).toHaveCount(0)
        await expect(
            page.getByText('End Session', { exact: true })
        ).toHaveCount(0)
        await expect(
            page.getByText('You have view-only access to this session')
        ).toBeVisible()
    })
})
