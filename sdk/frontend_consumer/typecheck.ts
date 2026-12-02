// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Cover the public barrel as well as direct component and hook exports.
export * from '@nvidia/remediation-orchestrator-frontend/charts'
export * from '@nvidia/remediation-orchestrator-frontend/chart-utils'
export type * from '@nvidia/remediation-orchestrator-frontend/chart-types'
export * from '@nvidia/remediation-orchestrator-frontend/hooks'

import {
    useChartTheme,
    useChartTooltip,
    type ChartTheme,
} from '@nvidia/remediation-orchestrator-frontend/charts'
export function useConsumerTooltip() {
    const theme: ChartTheme = useChartTheme()
    return useChartTooltip({ theme })
}
