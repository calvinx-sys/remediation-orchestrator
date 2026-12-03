// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import type { Page } from '@playwright/test'
import { expectPageHeader } from '@/utils/assertions'

// Open the Profile dropdown via the Popover API.
// force:true on the avatar button doesn't reliably open the popover in
// headless Chromium because the nve-dropdown overlay intercepts pointer
// events and the popover toggle may not fire.
async function openThemeMenu(page: Page) {
    await page.evaluate(() => {
        document.getElementById('user-menu')?.showPopover()
    })
}

async function selectTheme(
    page: Page,
    label: 'Auto (System)' | 'Light' | 'Dark' | 'High Contrast (beta)'
) {
    await openThemeMenu(page)
    const themeSelect = page.getByRole('combobox', { name: 'Theme' })
    await page.getByTestId('theme-selector-control').click()
    await themeSelect.selectOption({ label })
}

test('profile menu contains display preferences and profile link', async ({
    page,
}) => {
    await page.goto('/')

    await expect(page.locator('timezone-indicator')).toBeVisible()
    await page.getByRole('button', { name: 'Profile' }).click()

    const profileMenu = page.locator('#user-menu')
    await expect
        .soft(profileMenu.getByRole('combobox', { name: 'Timezone' }))
        .toBeVisible()
    await expect
        .soft(profileMenu.getByRole('combobox', { name: 'Theme' }))
        .toBeVisible()
    await expect
        .soft(profileMenu.getByRole('link', { name: 'Profile' }))
        .toHaveAttribute('href', '/auth/profile')
    await expect
        .soft(profileMenu.getByRole('link', { name: 'Auth' }))
        .toHaveCount(0)
})

test('theme selector switches between light, dark, and high-contrast', async ({
    page,
}) => {
    await page.emulateMedia({ colorScheme: 'light' })
    await page.goto('/')

    const body = page.locator('body')
    const html = page.locator('html')

    // Default is auto -> resolves to light (emulated)
    await expect(body).not.toHaveClass(/nv-dark/)

    // Switch to dark
    await selectTheme(page, 'Dark')
    await expect(body).toHaveClass(/nv-dark/)
    await expect(html).toHaveAttribute('nve-theme', 'dark nvidia-sans')

    // Switch to high contrast
    await selectTheme(page, 'High Contrast (beta)')
    await expect(body).not.toHaveClass(/nv-dark/)
    await expect(html).toHaveAttribute('nve-theme', 'high-contrast nvidia-sans')

    // Switch to light
    await selectTheme(page, 'Light')
    await expect(body).not.toHaveClass(/nv-dark/)
    await expect(html).toHaveAttribute('nve-theme', 'light nvidia-sans')
})

test('auto theme follows OS dark preference', async ({ page }) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.goto('/')

    const body = page.locator('body')
    const html = page.locator('html')

    // Select auto explicitly
    await selectTheme(page, 'Auto (System)')

    // Should resolve to dark based on emulated OS preference
    await expect(body).toHaveClass(/nv-dark/)
    await expect(html).toHaveAttribute('nve-theme', 'dark nvidia-sans')
})

test('explicit light theme overrides the OS dark preference in Tailwind views', async ({
    page,
}, testInfo) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.goto('/')

    const body = page.locator('body')
    const html = page.locator('html')
    await body.evaluate(function addTailwindThemeProbe(element) {
        const probe = document.createElement('div')
        probe.dataset.testid = 'tailwind-theme-probe'
        probe.className = 'bg-white dark:bg-gray-900'
        element.appendChild(probe)
    })
    const themeProbe = page.getByTestId('tailwind-theme-probe')

    await expect(body).toHaveClass(/nv-dark/)
    const darkBackground = await themeProbe.evaluate(
        function getBackgroundColor(element) {
            return getComputedStyle(element).backgroundColor
        }
    )

    await selectTheme(page, 'Light')

    await expect(body).not.toHaveClass(/nv-dark/)
    await expect(body).toHaveClass(/\blight\b/)
    await expect(html).toHaveAttribute('nve-theme', 'light nvidia-sans')
    await expect(themeProbe).not.toHaveCSS('background-color', darkBackground)
    await takeScreenshot(page, testInfo)
})

test('theme selection persists across page loads', async ({ page }) => {
    await page.emulateMedia({ colorScheme: 'light' })
    await page.goto('/')

    await selectTheme(page, 'Dark')

    // Reload
    await page.reload()

    const body = page.locator('body')
    await expect(body).toHaveClass(/nv-dark/)
})

test('backward compat: darkMode cookie migrates to maestroTheme', async ({
    page,
}) => {
    await page
        .context()
        .addCookies([
            { name: 'darkMode', value: 'true', domain: 'localhost', path: '/' },
        ])
    await page.goto('/')

    const body = page.locator('body')
    await expect(body).toHaveClass(/nv-dark/)

    // Old cookie should be deleted, new one should exist
    const cookies = await page.context().cookies()
    expect(cookies.find((c) => c.name === 'darkMode')).toBeUndefined()
    expect(cookies.find((c) => c.name === 'maestroTheme')?.value).toBe('dark')
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
