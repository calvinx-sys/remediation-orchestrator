// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('API docs appear within the application layout', async ({
    page,
}, testInfo) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.goto('/swagger/index.html')
    await expectPageHeader(page)
    const explorer = page.getByTestId('api-explorer').contentFrame()
    await expect(
        explorer.getByRole('heading', {
            name: /NVIDIA Remediation Orchestration Server API/,
        })
    ).toBeVisible()
    const explorerRoot = explorer.locator('html')
    await expect(explorerRoot).toHaveCSS(
        'filter',
        'invert(1) hue-rotate(180deg)'
    )
    await expect(page.locator('body')).toHaveCSS('opacity', '1')

    await page.emulateMedia({ colorScheme: 'light' })
    await expect(explorerRoot).toHaveCSS('filter', 'none')

    await page.emulateMedia({ colorScheme: 'dark' })
    await expect(explorerRoot).toHaveCSS(
        'filter',
        'invert(1) hue-rotate(180deg)'
    )
    await takeScreenshot(page, testInfo)
})
