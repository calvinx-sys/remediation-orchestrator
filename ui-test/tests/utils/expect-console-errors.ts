// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { expect } from '@playwright/test'
import type { ConsoleMessage, Page } from '@playwright/test'

declare module '@playwright/test' {
    interface Page {
        _expectedConsoleErrors?: (string | RegExp)[]
        _matchedConsoleErrors?: string[]
    }
}

const errorMessagesToIgnore: (string | RegExp)[] = [
    /^@nve: Invalid slotted elements detected in nve-grid/, // this seems fixed in a newer version of elements, but upgrading is broken for some reason
    /^@nve: grid-column/, // nve elements doesn't like it when you have extra columns than headers; though, this is how we're implementing subrow functionality
    /^Lit is in dev mode/, // expected if running tests against dev server
    /^@nve: Element .+ already defined/, // duplicate registration warnings during NVE upgrade
    /Ampli is not yet initialized/, // Amplitude not configured in test environment
]

function matchesExpectedError(
    message: string,
    expectedErrors: (string | RegExp)[]
): boolean {
    return expectedErrors.some((expectedError) => {
        return typeof expectedError === 'string'
            ? message === expectedError
            : expectedError.test(message)
    })
}

export function wrapPageWithConsoleErrorHandler(page: Page): void {
    page.on('console', (message: ConsoleMessage) => {
        if (message.type() === 'error' || message.type() === 'warning') {
            const text = message.text()

            if (matchesExpectedError(text, errorMessagesToIgnore)) {
                return
            }

            if (page._expectedConsoleErrors) {
                if (!matchesExpectedError(text, page._expectedConsoleErrors)) {
                    expect(text, 'unexpected console error').toBeUndefined()
                } else {
                    page._matchedConsoleErrors?.push(text)
                }
            } else {
                expect(text, 'unexpected console error').toBeUndefined()
            }
        }
    })
}

export interface WithExpectedConsoleErrorsOptions {
    expectedErrors?: (string | RegExp)[]
    expectedHttpStatuses?: (400 | 401 | 403 | 404)[]
}

export async function withExpectedConsoleErrors<T>(
    page: Page,
    fn: () => Promise<T>,
    options: WithExpectedConsoleErrorsOptions = {}
): Promise<T> {
    const { expectedErrors = [], expectedHttpStatuses } = options

    const allExpectedErrors = [...expectedErrors]

    if (expectedHttpStatuses) {
        allExpectedErrors.push(
            ...expectedHttpStatuses.map((httpStatus) => {
                return new RegExp(
                    `Failed to load resource: the server responded with a status of ${httpStatus}`
                )
            })
        )
    }

    page._expectedConsoleErrors = allExpectedErrors
    page._matchedConsoleErrors = []

    const result = await fn()

    if (allExpectedErrors.length > 0) {
        const missedExpectedErrors = allExpectedErrors.filter(
            (expectedError) => {
                return !page._matchedConsoleErrors?.some((matchedError) => {
                    return matchesExpectedError(matchedError, [expectedError])
                })
            }
        )

        expect(
            missedExpectedErrors,
            'expected console errors did not occur during this test'
        ).toHaveLength(0)
    }

    page._expectedConsoleErrors = undefined
    page._matchedConsoleErrors = undefined

    return result
}
