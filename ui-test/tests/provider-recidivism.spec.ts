// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/provider_recidivism')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})
