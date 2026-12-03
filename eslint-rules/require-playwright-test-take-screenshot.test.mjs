// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { RuleTester } from 'eslint'
import rule from './require-playwright-test-take-screenshot.mjs'

const ruleTester = new RuleTester({
    languageOptions: { ecmaVersion: 2024, sourceType: 'module' },
})

ruleTester.run('require-playwright-test-take-screenshot', rule, {
    valid: [
        {
            name: 'single goto + single screenshot',
            code: `
                page.goto('/page-a')
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'same URL multiple times counts as one unique goto',
            code: `
                page.goto('/page-a')
                page.goto('/page-a')
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'same query param key with different values dedupes',
            code: `
                page.goto('/monitor?tenantId=123')
                page.goto('/monitor?tenantId=abc')
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'hash fragments are stripped',
            code: `
                page.goto('/page#section1')
                page.goto('/page#section2')
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'different query param keys dedupe to same pathname',
            code: `
                page.goto('/monitor?filter_hostname=abc')
                page.goto('/monitor?filter_status=success')
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'multiple unique paths with enough screenshots',
            code: `
                page.goto('/page-a')
                page.goto('/page-b')
                takeScreenshot(page, testInfo)
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'dynamic goto (variable) is ignored for count',
            code: `
                page.goto(someVariable)
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'template literal with expressions is ignored for count',
            code: `
                page.goto(\`/system/agents/\${id}\`)
                takeScreenshot(page, testInfo)
            `,
        },
        {
            name: 'expression-less template literal treated as static string',
            code: `
                page.goto(\`/artifacts/\`)
                takeScreenshot(page, testInfo)
            `,
        },
    ],

    invalid: [
        {
            name: 'no screenshots at all',
            code: `page.goto('/page-a')`,
            errors: [{ messageId: 'noScreenshots' }],
        },
        {
            name: 'no screenshots and no gotos',
            code: `const x = 1`,
            errors: [{ messageId: 'noScreenshots' }],
        },
        {
            name: 'insufficient screenshots for unique paths',
            code: `
                page.goto('/page-a')
                page.goto('/page-b')
                page.goto('/page-c')
                takeScreenshot(page, testInfo)
            `,
            errors: [{ messageId: 'insufficientScreenshots' }],
        },
        {
            name: 'same query param key with different values should NOT require extra screenshots',
            code: `
                page.goto('/monitor?tenantId=123')
                page.goto('/monitor?tenantId=abc')
                page.goto('/other')
                takeScreenshot(page, testInfo)
            `,
            errors: [{ messageId: 'insufficientScreenshots' }],
        },
        {
            name: 'query params with different keys still dedupe by pathname',
            code: `
                page.goto('/monitor?filter_hostname=abc')
                page.goto('/monitor?filter_status=success')
                page.goto('/other')
                takeScreenshot(page, testInfo)
            `,
            errors: [{ messageId: 'insufficientScreenshots' }],
        },
    ],
})
