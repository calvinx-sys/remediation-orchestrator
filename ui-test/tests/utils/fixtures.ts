// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// this is the only spot where this is allowed
// eslint-disable-next-line no-restricted-imports
import { test as base, expect } from '@playwright/test'
import type { Route, TestInfo, Page } from '@playwright/test'

export type TestRole = 'admin' | 'maintainer' | 'operator' | 'viewer'
import { wrapPageWithConsoleErrorHandler } from '@/utils/expect-console-errors'

/**
 * testData is a worker-scoped option populated per-project from the Go test setup via
 * PassDataToPlaywrightTest. Each project only carries data for its own test file.
 * Access values as testData['MY_KEY'] — returns undefined when not seeded.
 */
export const test = base.extend<object, { testData: Record<string, string> }>({
    testData: [
        // Playwright requires object destructuring for fixture args (not a plain param like `_`)
        // eslint-disable-next-line no-empty-pattern
        async ({}, use) => {
            await use({})
        },
        { scope: 'worker', option: true },
    ],

    async page({ page }, use) {
        wrapPageWithConsoleErrorHandler(page)
        await use(page)
    },
})

export { expect }

function isLocalMaestroRequest(url: string): boolean {
    try {
        const { hostname, protocol } = new URL(url)
        return (
            (protocol === 'http:' || protocol === 'https:') &&
            (hostname === 'localhost' || hostname === '127.0.0.1')
        )
    } catch {
        return false
    }
}

// Scope test identity to Maestro so external assets do not receive custom
// authentication headers or require a CORS preflight.
export async function withUserEmail(page: Page, email: string): Promise<void> {
    await page.route('**/*', async function addUserEmailHeader(route: Route) {
        const request = route.request()
        if (!isLocalMaestroRequest(request.url())) {
            await route.fallback()
            return
        }
        await route.fallback({
            headers: {
                ...request.headers(),
                'X-Test-User-Email': email,
            },
        })
    })
}

const pageRoles = new WeakMap<Page, { role: TestRole }>()

// Fall through to the other header routes so role overrides preserve per-test
// identity and site-admin status. Requires integration.WithTestUserRole.
export async function withRole(page: Page, role: TestRole): Promise<void> {
    const existing = pageRoles.get(page)
    if (existing) {
        existing.role = role
        return
    }
    const current = { role }
    pageRoles.set(page, current)
    await page.route('**/*', async function addRoleHeader(route: Route) {
        const request = route.request()
        if (!isLocalMaestroRequest(request.url())) {
            await route.fallback()
            return
        }
        await route.fallback({
            headers: {
                ...request.headers(),
                'X-Test-Role': current.role,
            },
        })
    })
}

export async function withSiteAdmin(page: Page): Promise<void> {
    await page.route('**/*', async function addSiteAdminHeader(route: Route) {
        const request = route.request()
        if (!isLocalMaestroRequest(request.url())) {
            await route.fallback()
            return
        }
        await route.fallback({
            headers: {
                ...request.headers(),
                'X-Test-Site-Admin': 'true',
            },
        })
    })
}

export async function takeScreenshot(
    page: Page,
    testInfo: TestInfo,
    name = 'screenshot',
    fullPage = true,
    comparisonOptions: {
        hide?: ReturnType<Page['locator']>[]
        region?: ReturnType<Page['locator']>
    } = {}
): Promise<void> {
    await page.evaluate(async function waitForScreenshotFonts() {
        await document.fonts.ready
    })
    const screenshotPath = testInfo.outputPath(`${name}.png`)
    await page.screenshot({
        fullPage,
        path: screenshotPath,
        animations: 'disabled',
    })
    await testInfo.attach(name, {
        path: screenshotPath,
        contentType: 'image/png',
    })
    // Attach path + query (no host) so the screenshot gallery can show how to access the page
    const url = page.url()
    const pathAndSearch =
        url && url !== 'about:blank'
            ? new URL(url).pathname + new URL(url).search
            : ''
    await testInfo.attach('screenshot-page-url', {
        body: Buffer.from(pathAndSearch, 'utf8'),
        contentType: 'text/plain',
    })

    if (comparisonOptions.region) {
        const regionPath = testInfo.outputPath(`${name}-region.png`)
        await comparisonOptions.region.screenshot({
            path: regionPath,
            animations: 'disabled',
        })
        await testInfo.attach(`${name}-region`, {
            path: regionPath,
            contentType: 'image/png',
        })
    }

    // Preserve raw attachments; normalize dynamic values only in comparisons.
    if (process.env.VISUAL_SNAPSHOT) {
        const hiddenValues = []
        try {
            for (const locator of comparisonOptions.hide ?? []) {
                const previous = await locator.evaluate(
                    function hideDynamicValue(element) {
                        const previousStyle = element.getAttribute('style')
                        ;(element as HTMLElement).style.setProperty(
                            'opacity',
                            '0',
                            'important'
                        )
                        return previousStyle
                    }
                )
                hiddenValues.push({ locator, previous })
            }
            if (comparisonOptions.region) {
                await expect
                    .soft(comparisonOptions.region)
                    .toHaveScreenshot(`${name}.png`)
            } else if (name === 'screenshot') {
                await expect.soft(page).toHaveScreenshot({ fullPage })
            } else {
                await expect
                    .soft(page)
                    .toHaveScreenshot(`${name}.png`, { fullPage })
            }
        } finally {
            for (const { locator, previous } of hiddenValues) {
                await locator.evaluate(function restoreDynamicValue(
                    element,
                    previousStyle
                ) {
                    if (previousStyle === null) {
                        element.removeAttribute('style')
                    } else {
                        element.setAttribute('style', previousStyle)
                    }
                }, previous)
            }
        }
    }
}
