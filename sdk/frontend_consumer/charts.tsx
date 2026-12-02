// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Combined real-browser smoke test; separate Jest entries isolate chart registries.
import { BarChart } from '@nvidia/remediation-orchestrator-frontend/components/charts/BarChart'
import { ScatterChart } from '@nvidia/remediation-orchestrator-frontend/components/charts/ScatterChart'
import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'

export function mountCharts(container: HTMLElement) {
    const root = createRoot(container)
    flushSync(function render() {
        root.render(
            <>
                <BarChart
                    title="Categories"
                    state={{ status: 'data' }}
                    datasets={[{ label: 'Requests', data: [{ x: 'A', y: 4 }] }]}
                />
                <ScatterChart
                    title="Timeline"
                    state={{ status: 'data' }}
                    timeUnit="day"
                    datasets={[
                        {
                            label: 'Requests',
                            data: [{ x: 1782864000000, y: 4 }],
                        },
                    ]}
                />
            </>
        )
    })
    return root
}
