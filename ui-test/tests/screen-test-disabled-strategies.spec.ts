// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { takeScreenshot, test, expect } from '@/utils/fixtures'
import { expectPageHeader, expectNotification } from '@/utils/assertions'
import type { Page } from '@playwright/test'

function entrypointSelect(page: Page) {
    return page
        .getByText(/select screen test validation workflow/i)
        .locator('..')
        .first()
        .locator('select')
}

test('disabled grouping strategies are hidden from form and warn on preset load', async ({
    page,
}: { page: Page }, testInfo: any) => {
    await page.goto('/screen-test/new')
    await expectPageHeader(page)
    await page.waitForSelector('select', { state: 'visible' })

    await test.step('selecting an entrypoint whose preset contains a disabled strategy shows a warning', async () => {
        const select = entrypointSelect(page)
        await expect(select.locator('option').nth(1)).toBeAttached()
        await select.selectOption({ index: 1 })

        await expectNotification(page, {
            title: 'Some preset phases were removed',
            ignoreStep: true,
        })
        await expect(
            page.locator(
                '#global-notifications nve-notification[status="warning"]'
            )
        ).toBeVisible()
    })

    await test.step('opening the phase editor does not show disabled strategies', async () => {
        await page.getByText('Add Grouping Phase').click()
        await takeScreenshot(page, testInfo)
        await expect(
            page.getByRole('heading', { name: 'Add New Phase' })
        ).toBeVisible()

        await expect(
            page.getByRole('button', { name: /Slurm Topology/i })
        ).toBeHidden()
    })

    const enabledPhaseButtons = [
        /Individual Nodes/i,
        /Single Group/i,
        /Random Grouping/i,
        /Regex Pattern Grouping/i,
    ]

    await test.step('non-disabled strategies are available in the phase editor', async () => {
        for (const label of enabledPhaseButtons) {
            await expect
                .soft(page.getByRole('button', { name: label }))
                .toBeVisible()
        }
    })
})
