// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test'

const DASHBOARD_ROUTE = '**/dashboards/operator'

/**
 * Rewrites the dashboard HTML response so that the inline JSON payload
 * embedded in `<script id="<scriptId>" type="application/json">` is replaced
 * with `payload`. Lets gauge specs drive each render branch without seeding
 * real backend state.
 */
export async function mockGaugePayload(
    page: Page,
    scriptId: string,
    payload: Record<string, unknown>
): Promise<void> {
    await page.route(
        DASHBOARD_ROUTE,
        async function rewriteDashboardHTML(route) {
            const response = await route.fetch()
            const original = await response.text()
            const replaced = original.replace(
                new RegExp(
                    `(<script[^>]*id="${scriptId}"[^>]*>)[\\s\\S]*?(</script>)`
                ),
                `$1${JSON.stringify(payload)}$2`
            )
            await route.fulfill({ response, body: replaced })
        }
    )
}
