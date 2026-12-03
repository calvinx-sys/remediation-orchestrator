// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, withUserEmail, takeScreenshot } from '@/utils/fixtures'
import { expectMonitorColumnWidthsPersistAndReset } from '@/utils/assertions'

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(
        page,
        `monitor-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    )
})

test('resized column widths persist across reload and reset to defaults without ticket integration', async ({
    page,
}, testInfo) => {
    await expectMonitorColumnWidthsPersistAndReset(page, {
        ticketColumnsEnabled: false,
    })
    await takeScreenshot(page, testInfo)
})
