// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

export default {
    testEnvironment: 'jsdom',
    testMatch: [
        '**/runtime.test.mjs',
        '**/bar.test.mjs',
        '**/scatter.test.mjs',
    ],
    transform: {},
}
