// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { ScatterChart } from '@nvidia/remediation-orchestrator-frontend/components/charts/ScatterChart'
import { Chart } from 'chart.js'
import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'

function baseOptions() {
    return { responsive: false, animation: false }
}
export function mountChart(container: HTMLElement) {
    const root = createRoot(container)
    flushSync(function render() {
        root.render(
            <ScatterChart
                title="scatter"
                state={{ status: 'data' }}
                baseOptions={baseOptions}
                timeUnit="day"
                datasets={[
                    { label: 'Requests', data: [{ x: 1782864000000, y: 4 }] },
                ]}
            />
        )
    })
    return root
}
export function scaleTypes(canvas: HTMLCanvasElement) {
    return Object.values(Chart.getChart(canvas)!.scales).map(
        function scale(scale) {
            return scale.type
        }
    )
}
