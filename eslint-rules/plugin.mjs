// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import requirePlaywrightTestTakeScreenshot from './require-playwright-test-take-screenshot.mjs'

export default {
    rules: {
        'require-playwright-test-take-screenshot':
            requirePlaywrightTestTakeScreenshot,
    },
}
