// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, takeScreenshot, withRole } from '@/utils/fixtures'
import { expectPageHeader, expectTableRow } from '@/utils/assertions'
import { expect, type Locator, type Page } from '@playwright/test'

type WorkflowsTestData = {
    tenant: string
    script: string
    enabled: string
    disabled: string
    breakerClosed: string
    breakerTripped: string
}

function parseWorkflowsTestData(
    testData: Record<string, string>
): WorkflowsTestData {
    function requireKey(key: string): string {
        const value = testData[key] ?? ''
        expect(value, `${key} must be seeded`).toBeTruthy()
        return value
    }

    return {
        tenant: requireKey('TENANT_ID'),
        script: requireKey('SCRIPT_NAME'),
        enabled: requireKey('WORKFLOW_ENABLED'),
        disabled: requireKey('WORKFLOW_DISABLED'),
        breakerClosed: requireKey('WORKFLOW_BREAKER_CLOSED'),
        breakerTripped: requireKey('WORKFLOW_BREAKER_TRIPPED'),
    }
}

function workflowsPageURL(tenantID: string): string {
    return `/workflows?tenant=${tenantID}`
}

async function expectWorkflowAction(
    row: Locator,
    action: string
): Promise<void> {
    await expect(row.getByLabel(action)).toBeVisible()
}

async function expectWorkflowActionHidden(
    row: Locator,
    action: string
): Promise<void> {
    await expect(row.getByLabel(action)).toHaveCount(0)
}

async function expectColumnVisible(page: Page, colId: string): Promise<void> {
    await expect(page.locator(`[data-col-id="${colId}"]`).first()).toBeVisible()
}

async function expectColumnHidden(page: Page, colId: string): Promise<void> {
    await expect(page.locator(`[data-col-id="${colId}"]`)).toHaveCount(0)
}

test('screenshot test', async ({ page, testData }, testInfo) => {
    const { tenant } = parseWorkflowsTestData(testData)

    await page.goto(workflowsPageURL(tenant))
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('action buttons are rendered for maintainer', async ({
    page,
    testData,
}) => {
    const data = parseWorkflowsTestData(testData)

    await withRole(page, 'maintainer')
    await page.goto(workflowsPageURL(data.tenant))
    await expectPageHeader(page)

    await test.step('run and circuit breaker columns are visible', async () => {
        await expectColumnVisible(page, 'run')
        await expectColumnVisible(page, 'circuit_breaker_actions')
    })

    const enabledRow = await expectTableRow(page, { hasText: data.enabled })
    await expectWorkflowAction(enabledRow, 'Disable Workflow')
    await expectWorkflowAction(enabledRow, 'Add Circuit Breaker')
    await expectWorkflowAction(enabledRow, 'Run Workflow')

    await test.step('pause on maintenance shows an editable switch', async () => {
        const pauseCell = enabledRow.locator(
            'nve-grid-cell[data-col-id="pause_on_maintenance"]'
        )
        await expect(pauseCell.locator('nve-switch')).toBeVisible()
        await expect(pauseCell.locator('nve-badge')).toHaveCount(0)
    })

    const disabledRow = await expectTableRow(page, { hasText: data.disabled })
    await expectWorkflowAction(disabledRow, 'Enable Workflow')
    await expectWorkflowAction(disabledRow, 'Run Workflow')

    const breakerClosedRow = await expectTableRow(page, {
        hasText: data.breakerClosed,
    })
    await expectWorkflowAction(breakerClosedRow, 'Edit Circuit Breaker')
    await expectWorkflowAction(breakerClosedRow, 'Remove Circuit Breaker')
    await expectWorkflowActionHidden(breakerClosedRow, 'Reset Circuit Breaker')

    const breakerTrippedRow = await expectTableRow(page, {
        hasText: data.breakerTripped,
    })
    await expectWorkflowAction(breakerTrippedRow, 'Edit Circuit Breaker')
    await expectWorkflowAction(breakerTrippedRow, 'Reset Circuit Breaker')
    await expectWorkflowAction(breakerTrippedRow, 'Remove Circuit Breaker')
})

test('actions are hidden for viewer role', async ({ page, testData }) => {
    const data = parseWorkflowsTestData(testData)

    await withRole(page, 'viewer')
    await page.goto(workflowsPageURL(data.tenant))
    await expectPageHeader(page)

    await test.step('run and circuit breaker columns are not rendered', async () => {
        await expectColumnHidden(page, 'run')
        await expectColumnHidden(page, 'circuit_breaker_actions')
    })

    const enabledRow = await expectTableRow(page, { hasText: data.enabled })
    await expectWorkflowActionHidden(enabledRow, 'Disable Workflow')

    await test.step('pause on maintenance shows On/Off badges instead of switches', async () => {
        const enabledPauseCell = enabledRow.locator(
            'nve-grid-cell[data-col-id="pause_on_maintenance"]'
        )
        await expect(enabledPauseCell.locator('nve-switch')).toHaveCount(0)
        await expect(
            enabledPauseCell.locator('nve-badge', { hasText: 'On' })
        ).toBeVisible()

        const disabledRow = await expectTableRow(page, {
            hasText: data.disabled,
        })
        const disabledPauseCell = disabledRow.locator(
            'nve-grid-cell[data-col-id="pause_on_maintenance"]'
        )
        await expect(disabledPauseCell.locator('nve-switch')).toHaveCount(0)
        await expect(
            disabledPauseCell.locator('nve-badge', { hasText: 'Off' })
        ).toBeVisible()
    })
})

test('run dialog rejects invalid numeric arguments and submits corrected values', async ({
    page,
    testData,
}) => {
    const data = parseWorkflowsTestData(testData)
    const requests: unknown[] = []
    await withRole(page, 'maintainer')
    await page.route(
        `**/api/v1/script/${encodeURIComponent(data.script)}/${data.enabled}*`,
        async function captureWorkflowStart(route) {
            requests.push(route.request().postDataJSON())
            await route.fulfill({
                status: 202,
                json: { workflow_id: 'test-workflow' },
            })
        }
    )
    await page.goto(workflowsPageURL(data.tenant))
    const row = await expectTableRow(page, { hasText: data.enabled })
    const dialog = page.locator('#run-dialog')
    const seconds = dialog.locator('input[name="seconds"]')
    const runButton = dialog.locator('#run-submit-btn')
    await row.getByLabel('Run Workflow').click()
    await dialog.locator('input[name="version"]').fill('v1')

    for (const { name, type, values } of [
        {
            name: 'seconds',
            type: 'integer',
            values: [
                'not-a-number',
                '12abc',
                '1.5',
                '1e3',
                '0x10',
                '9007199254740992',
                '-9007199254740992',
            ],
        },
        {
            name: 'optional_seconds',
            type: 'integer',
            values: ['not-a-number'],
        },
        {
            name: 'ratio',
            type: 'number',
            values: [
                'abc',
                '12abc',
                '1.5.2',
                '1e',
                'NaN',
                'Infinity',
                '1e309',
                '0x10',
            ],
        },
    ]) {
        const input = dialog.locator(`input[name="${name}"]`)
        for (const [index, value] of values.entries()) {
            await input.fill(value)
            await runButton.click()
            await expect(input).toBeFocused()
            await expect(runButton).toBeEnabled()
            if (index === 0) {
                const notification = page.locator('nve-notification').filter({
                    has: page.getByRole('heading', {
                        name: `Invalid argument: ${name}`,
                        exact: true,
                    }),
                })
                await expect(notification).toBeVisible()
                await expect(notification).toContainText(
                    `must be a valid ${type}`
                )
            }
            expect(requests).toHaveLength(0)
        }
        await input.fill(name === 'seconds' ? '0' : '')
    }

    const validValues: [string, string, number][] = [
        ['seconds', '0', 0],
        ['seconds', '-1', -1],
        ['seconds', ' +12 ', 12],
        ['seconds', '9007199254740991', 9007199254740991],
        ['seconds', '-9007199254740991', -9007199254740991],
        ['ratio', '0', 0],
        ['ratio', '1.5', 1.5],
        ['ratio', '-.5', -0.5],
        ['ratio', '1.25e2', 125],
    ]
    for (const [name, value, expected] of validValues) {
        await seconds.fill('0')
        await dialog.locator(`input[name="${name}"]`).fill(value)
        await dialog.locator('input[name="suffix"]').fill('after-optional')
        const [response] = await Promise.all([
            page.waitForResponse(
                `**/api/v1/script/${encodeURIComponent(data.script)}/${data.enabled}*`
            ),
            runButton.click(),
        ])
        const expectedBody: Record<string, string | number> = {
            version: 'v1',
            seconds: 0,
            suffix: 'after-optional',
        }
        expectedBody[name] = expected
        expect(response.request().postDataJSON()).toEqual(expectedBody)
        await expect(dialog).toHaveCSS('opacity', '0')
        await row.getByLabel('Run Workflow').click()
        await dialog.locator('input[name="version"]').fill('v1')
    }
    expect(requests).toHaveLength(validValues.length)
})
