// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('retired SNST report is absent from navigation and old URLs', async ({
    page,
}, testInfo) => {
    await page.goto('/script')
    await expectPageHeader(page)
    await expect(
        page.getByRole('link', {
            name: 'SNST Insights',
            exact: true,
            includeHidden: true,
        })
    ).toHaveCount(0)
    await takeScreenshot(page, testInfo)

    // Chromium can deliver navigation errors after page.goto resolves, so keep
    // this exact expected error enabled through page teardown.
    page._expectedConsoleErrors = [
        'Failed to load resource: the server responded with a status of 404 (Not Found)',
    ]
    page._matchedConsoleErrors = []

    for (const path of [
        '/datainsight/snst_insight',
        '/datainsight/snst_summary',
        '/datainsight/host/example-host',
        '/datainsight/refresh/status/example-workflow',
    ]) {
        await test.step(path, async () => {
            const response = await page.goto(path)
            expect.soft(response?.status()).toBe(404)
        })
    }
})
