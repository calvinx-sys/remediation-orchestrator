// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import type { Page } from '@playwright/test'

const POLL_INTERVAL = 'every 10s'
const POLL_INTERVAL_MS = 10_000
const SWAP = 'morph:outerHTML'
const SELECT = '#screen-test-status-main'
const STALE_ENTRYPOINT = 'stale-client-value'

// The page nests two <main> landmarks (page shell + content), so the htmx polling
// root is disambiguated by its accessible name rather than a bare id selector.
function statusMain(page: Page) {
    return page.getByRole('main', { name: 'Screen Test Status' })
}

test.describe('Screen Test Status - auto-refresh', () => {
    test('preserves user state while polling and stops once terminal', async ({
        page,
        testData,
    }, testInfo) => {
        const runningId = testData['RUNNING_WORKFLOW_ID']
        const completedId = testData['COMPLETED_WORKFLOW_ID']
        expect(
            runningId,
            'RUNNING_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        expect(
            completedId,
            'COMPLETED_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()

        await page.clock.install()

        await test.step('running run renders htmx polling attributes', async () => {
            await page.goto(`/screen-test/status/${runningId}`)
            await expectPageHeader(page)

            const main = statusMain(page)
            await expect.soft(main).toHaveAttribute('hx-trigger', POLL_INTERVAL)
            await expect
                .soft(main)
                .toHaveAttribute('hx-get', `/screen-test/status/${runningId}`)
            await expect.soft(main).toHaveAttribute('hx-swap', SWAP)
            await expect.soft(main).toHaveAttribute('id', SELECT.substring(1))
            await expect.soft(main).toHaveAttribute('hx-select', SELECT)
            await takeScreenshot(page, testInfo)
        })

        await test.step('running refresh preserves expanded workflow arguments while updating contents', async () => {
            const main = statusMain(page)
            const workflowArguments = main.locator('nve-accordion').filter({
                has: page.getByRole('heading', {
                    name: 'Workflow Arguments',
                    exact: true,
                }),
            })
            const entrypoint = workflowArguments
                .locator('div[nve-layout^="row"]')
                .filter({
                    has: page.getByText('Entrypoint:', { exact: true }),
                })
                .locator('span[nve-text="code sm"]')

            await workflowArguments.locator('nve-accordion-header').click()
            await expect(workflowArguments).toHaveAttribute('expanded', '')
            await expect(entrypoint).toHaveText('alpha_test')
            await entrypoint.evaluate((element, staleEntrypoint) => {
                element.textContent = staleEntrypoint
            }, STALE_ENTRYPOINT)

            await page.clock.fastForward(POLL_INTERVAL_MS)

            // Only a morph can bring the stale value back, so this assertion is
            // what waits for the swap. Checking `expanded` ahead of it would
            // pass against the pre-swap DOM.
            await expect(entrypoint).toHaveText('alpha_test')
            await expect(workflowArguments).toHaveAttribute('expanded', '')
        })

        await test.step('completed run omits htmx polling attributes', async () => {
            await page.goto(`/screen-test/status/${completedId}`)
            await expectPageHeader(page)

            const main = statusMain(page)
            await expect.soft(main).not.toHaveAttribute('hx-trigger')
            await expect.soft(main).not.toHaveAttribute('hx-get')
        })
    })
})
