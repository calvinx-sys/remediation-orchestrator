// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test.describe('Login Page', () => {
    test('displays expected elements', async ({ page }) => {
        await page.goto('/login')

        await test.step('header shows logo but hides navigation and profile controls', async () => {
            await expect.soft(page.locator('.kui-logo-root')).toBeVisible()
            await expect.soft(page.getByLabel('Profile')).toHaveCount(0)
            await expect.soft(page.getByLabel('Theme')).toHaveCount(0)
            await expect
                .soft(page.locator('nve-button[slot="suffix"]'))
                .toHaveCount(0)
            await expect.soft(page.locator('timezone-indicator')).toHaveCount(0)
            await expect
                .soft(page.locator('environment-switcher'))
                .toHaveCount(0)
        })

        await test.step('shows connector buttons and password form', async () => {
            await expect.soft(page.getByText('Log in with Okta')).toBeVisible()
            await expect.soft(page.getByLabel('Username')).toBeVisible()
            await expect.soft(page.getByLabel('Password')).toBeVisible()
        })
    })

    test('connector button redirects through OIDC flow', async ({ page }) => {
        await page.goto('/login')
        await page.getByText('Log in with Okta').click()
        await page.waitForURL('**/auth/success')
        await expect(
            page.getByRole('heading', { name: 'Authenticated' })
        ).toBeVisible()
    })

    test('password login handles credentials', async ({ page }) => {
        await page.goto('/login')

        await test.step('shows error for invalid credentials', async () => {
            await page.getByLabel('Username').fill('admin')
            await page.getByLabel('Password').fill('wrong')
            await page.locator('nve-button[form="login-form"]').click()
            await expect(page.locator('nve-alert')).toBeVisible()
        })

        await test.step('succeeds with valid credentials', async () => {
            await page.getByLabel('Username').fill('admin')
            await page.getByLabel('Password').fill('password')
            await page.locator('nve-button[form="login-form"]').click()
            await page.waitForURL('**/auth/success')
            await expect(
                page.getByRole('heading', { name: 'Authenticated' })
            ).toBeVisible()
        })
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/login')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(page, testInfo, 'narrow')
        const defaultFavicon = await page
            .locator('link[rel="icon"]')
            .getAttribute('href')
        expect(defaultFavicon).toMatch(
            /^data:image\/vnd.microsoft.icon;base64,/
        )
        for (const tenant of ['default', 'orange', 'blue']) {
            await page.goto(`/login?favicon_test_tenant=${tenant}`)
            const favicon = await page
                .locator('link[rel="icon"]')
                .getAttribute('href')
            expect(favicon).toBe(defaultFavicon)
            const faviconPage = await page.context().newPage()
            await faviconPage.setContent('<img alt="Browser tab icon preview">')
            const icon = faviconPage.getByRole('img', {
                name: 'Browser tab icon preview',
            })
            await icon.evaluate(async function loadIconPreview(image, source) {
                image.setAttribute('src', source!)
                await (image as HTMLImageElement).decode()
            }, favicon)
            const pixels = await icon.evaluate(function readIconPixels(image) {
                const canvas = document.createElement('canvas')
                canvas.width = canvas.height = 32
                const context = canvas.getContext('2d')!
                context.drawImage(image as HTMLImageElement, 0, 0, 32, 32)
                const data = context.getImageData(0, 0, 32, 32).data
                let greenPixels = 0
                for (let i = 0; i < data.length; i += 4) {
                    if (
                        data[i + 1] > data[i] + 20 &&
                        data[i + 1] > data[i + 2] + 20 &&
                        data[i + 3] > 0
                    )
                        greenPixels++
                }
                return greenPixels
            })
            expect(pixels).toBeGreaterThan(30)
            for (const background of ['light', 'dark']) {
                for (const size of [16, 32, 48]) {
                    await faviconPage.setViewportSize({
                        width: size + 32,
                        height: size + 32,
                    })
                    await icon.evaluate(
                        function sizeIconPreview(image, settings) {
                            document.body.style.cssText = `margin: 0; background: ${settings.background === 'light' ? 'white' : '#202124'}`
                            image.style.cssText = `display: block; margin: 16px; width: ${settings.size}px; height: ${settings.size}px`
                        },
                        { size, background }
                    )
                    await takeScreenshot(
                        faviconPage,
                        testInfo,
                        tenant === 'default' && background === 'light'
                            ? `favicon-preview-${size}`
                            : `favicon-${tenant}-${background}-${size}`,
                        false
                    )
                }
            }
            await faviconPage.close()
        }
    })
})
