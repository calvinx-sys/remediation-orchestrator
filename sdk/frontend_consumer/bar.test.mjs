// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect } from '@jest/globals'
import { installCanvas, loadChart } from './chart-test-support.mjs'

test('bar chart registers its own categorical and linear scales', async function bar() {
    installCanvas()
    const fixture = await loadChart('bar.tsx')
    const container = document.createElement('div')
    document.body.append(container)
    const root = fixture.mountChart(container)
    try {
        expect(fixture.scaleTypes(container.querySelector('canvas'))).toEqual([
            'category',
            'linear',
        ])
    } finally {
        root.unmount()
    }
})
