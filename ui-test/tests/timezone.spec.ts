// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('changing timezone updates timestamps and persists after refresh', async ({
    page,
}, testInfo) => {
    await page.goto('/history')
    await expectPageHeader(page)

    const lastUpdatedText = page.getByText(/Last updated:/).first()
    await expect(lastUpdatedText).toBeVisible()

    const profileButton = page.getByRole('button', { name: 'Profile' })
    await profileButton.click()
    const timezoneSelect = page.getByRole('combobox', { name: 'Timezone' })

    await timezoneSelect.click()
    await timezoneSelect.selectOption({ value: 'UTC' })
    await expect(timezoneSelect).toHaveValue('UTC')
    const utcTimestamp = await lastUpdatedText.innerText()

    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
    await profileButton.click()
    await timezoneSelect.click()
    await timezoneSelect.selectOption({ value: 'America/Chicago' })
    await expect(timezoneSelect).toHaveValue('America/Chicago')
    await expect(lastUpdatedText).not.toHaveText(utcTimestamp)

    await page.reload()
    await expectPageHeader(page)

    await profileButton.click()
    await expect(timezoneSelect).toHaveValue('America/Chicago')
    await takeScreenshot(page, testInfo)
})
