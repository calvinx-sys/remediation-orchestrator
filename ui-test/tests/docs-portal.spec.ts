// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test'
import { test, expect, takeScreenshot } from '@/utils/fixtures'

const GITHUB_URL = 'https://github.com/dsx-ai-factory/remediation-orchestrator'
const DOCS_SOURCE_URL = `${GITHUB_URL}/tree/main/docs`

async function expectSourceLinks(page: Page): Promise<void> {
    await expect
        .soft(page.getByRole('link', { name: 'GitHub' }))
        .toHaveAttribute('href', GITHUB_URL)
    await expect
        .soft(page.getByRole('link', { name: 'Docs Source' }))
        .toHaveAttribute('href', DOCS_SOURCE_URL)
}

test('landing page screenshot', async ({ page }, testInfo) => {
    await page.goto('/')
    await expect(
        page.getByRole('heading', {
            level: 1,
            name: 'Remediation Orchestrator',
            exact: true,
        })
    ).toBeVisible()
    await expectSourceLinks(page)
    await page.evaluate(async function waitForFonts() {
        await document.fonts.ready
    })
    await takeScreenshot(page, testInfo)
    await page.setViewportSize({ width: 768, height: 1024 })
    await takeScreenshot(page, testInfo, 'narrow')
    const favicon = await page.locator('link[rel="icon"]').getAttribute('href')
    expect(favicon).toBeTruthy()
    const faviconPage = await page.context().newPage()
    await faviconPage.goto(new URL(favicon!, page.url()).href)
    const icon = faviconPage.getByRole('img')
    await expect(icon).toBeVisible()
    for (const size of [16, 32, 48]) {
        await faviconPage.setViewportSize({
            width: size + 32,
            height: size + 32,
        })
        await icon.evaluate(async function sizeIconPreview(image, iconSize) {
            document.body.style.cssText =
                'margin: 0; display: grid; place-items: center; height: 100vh; background: white'
            image.style.cssText = `position: absolute; top: 16px; left: 16px; right: auto; bottom: auto; display: block; margin: 0; width: ${iconSize}px; height: ${iconSize}px; max-width: none; max-height: none`
            await (image as HTMLImageElement).decode()
        }, size)
        await takeScreenshot(
            faviconPage,
            testInfo,
            `favicon-preview-${size}`,
            false
        )
    }
    await faviconPage.close()
})

test('landing page dark mode screenshot test', async ({ page }, testInfo) => {
    await page.goto('/?docusaurus-theme=dark')
    await expect(
        page.getByRole('heading', {
            level: 1,
            name: 'Remediation Orchestrator',
            exact: true,
        })
    ).toBeVisible()
    await expectSourceLinks(page)
    await page.evaluate(async function waitForFonts() {
        await document.fonts.ready
    })
    await takeScreenshot(page, testInfo)
    await page.setViewportSize({ width: 768, height: 1024 })
    await takeScreenshot(page, testInfo, 'narrow')
})

test('Getting Started page screenshot', async ({ page }, testInfo) => {
    await page.goto('/docs/getting-started/')
    await expect(
        page.getByRole('heading', {
            level: 1,
            name: 'Getting Started',
            exact: true,
        })
    ).toBeVisible()
    await expectSourceLinks(page)
    await page.evaluate(async function waitForFonts() {
        await document.fonts.ready
    })
    await takeScreenshot(page, testInfo)
    await page.setViewportSize({ width: 768, height: 1024 })
    await takeScreenshot(page, testInfo, 'narrow')
})

const legacyReferenceAnchors: Record<string, string> = {
    '/docs/reference/starlark/': 'maestro-types',
    '/docs/reference/starlark/types/': 'maestro-types',
    '/docs/reference/starlark/globals/': 'maestro',
    '/docs/reference/starlark/globals/maestro/': 'maestro-globals',
    '/docs/reference/starlark/modules/': 'maestro-modules',
}

for (const path of [
    '/docs/reference/starlark/',
    '/docs/reference/starlark/types/',
    '/docs/reference/starlark/globals/',
    '/docs/reference/starlark/globals/maestro/',
    '/docs/reference/starlark/modules/',
    '/docs/reference/starlark/modules/domains/',
    '/docs/reference/starlark/modules/http/',
    '/docs/reference/starlark/modules/jira/',
    '/docs/concepts/architecture/',
    '/docs/concepts/',
    '/docs/concepts/starlark-temporal/',
    '/docs/contributing/',
    '/docs/guides/agent/',
    '/docs/guides/authorization/',
    '/docs/guides/deploying-scripts/',
    '/docs/guides/deployment-checklist/',
    '/docs/guides/file-handling/',
    '/docs/guides/first-scripts-checklist/',
    '/docs/guides/',
    '/docs/guides/receiving-external-events/',
    '/docs/guides/script-development/',
    '/docs/guides/secrets-management/',
    '/docs/ops/circuit-breakers/',
    '/docs/ops/cluster-slos/',
    '/docs/ops/platform-slos/',
    '/docs/reference/',
]) {
    test(`renamed documentation screenshot ${path}`, async ({
        page,
    }, testInfo) => {
        const response = await page.goto(path)
        expect(response?.status(), `documentation route ${path}`).toBe(200)
        await expect(page.getByRole('main')).toBeVisible()
        if (path === '/docs/reference/starlark/globals/maestro/') {
            await expect(page).toHaveTitle(/^Remediation Orchestrator Globals/)
            const title = page
                .getByRole('main')
                .getByRole('heading', { level: 1 })
            await expect(title).toHaveCount(1)
            await expect(title).toBeVisible()
        }
        const legacyAnchor = legacyReferenceAnchors[path]
        if (legacyAnchor) {
            await expect(page.locator(`[id="${legacyAnchor}"]`)).toHaveCount(1)
        }
        const article = page.getByRole('article')
        const diagrams = article.getByRole('document')
        const footer = article.locator('.theme-doc-footer')
        if (
            [
                '/docs/concepts/architecture/',
                '/docs/guides/receiving-external-events/',
            ].includes(path)
        ) {
            await expect(diagrams.first()).toBeVisible()
        }
        await page.evaluate(async function waitForFonts() {
            await document.fonts.ready
        })
        await takeScreenshot(page, testInfo)
        for (let index = 0; index < (await diagrams.count()); index++) {
            const path = testInfo.outputPath(`diagram-${index}.png`)
            await diagrams.nth(index).screenshot({ path })
            await testInfo.attach(`diagram-${index}`, {
                path,
                contentType: 'image/png',
            })
        }
        await footer.scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'bottom-viewport', false)
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(page, testInfo, 'narrow')
        await footer.scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'narrow-bottom-viewport', false)
        for (const width of [1200, 768]) {
            await page.setViewportSize({ width, height: 1024 })
            const height = await page.evaluate(function documentHeight() {
                return document.documentElement.scrollHeight
            })
            if (height <= 7000) continue
            for (let y = 0; y < height; y += 800) {
                await page.evaluate(function scrollToSection(offset) {
                    window.scrollTo(0, offset)
                }, y)
                await takeScreenshot(
                    page,
                    testInfo,
                    `section-${width}-${y}`,
                    false
                )
            }
        }
    })
}
