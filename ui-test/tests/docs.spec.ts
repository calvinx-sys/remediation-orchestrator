// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('page loads without error', async ({ page }) => {
    await page.goto('/docs')
    await expectPageHeader(page)

    const pageHeading = page.getByRole('heading', {
        level: 1,
        name: 'Module Docs',
        exact: true,
    })
    await expect(pageHeading).toBeVisible()
    await expect(
        page.locator('h1').filter({ hasText: 'Module Docs' })
    ).toHaveCount(1)
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/docs')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('renamed runtime documentation screenshot coverage', async ({
    page,
}, testInfo) => {
    await page.goto('/docs')
    await expectPageHeader(page)
    const matches = page.getByText(/orchestrator/i)
    const contentMatches = page.getByRole('main').getByText(/orchestrator/i)
    expect(await contentMatches.count()).toBeGreaterThan(1)
    const count = await matches.count()
    for (let index = 0; index < count; index++) {
        const paragraph = contentMatches.and(matches.nth(index))
        if ((await paragraph.count()) === 0) continue
        await paragraph.scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, `runtime-copy-${index}`, false)
    }
})
