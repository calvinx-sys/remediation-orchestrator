// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// some phases pick up nodes in the same reservation, others pick up nodes in a different reservation
// so sometimes we need to move nodes to a different reservation to start the current phase
export type EdgeRelationship = 'SAME_RESERVATION' | 'PHYSICAL_MOVE'

// nodes failed in a phase may be sent to breakfix or unhealthy
// nodes went all the way through the pipeline are sent to healthy (it may skip some phases)
export type HandoffKind = 'BREAKFIX' | 'UNHEALTHY' | 'HEALTHY'

// a phase is a set of validation workflows that are run on a set of nodes
// e.g. SNST phase has 3 validation workflows: snst_test_1, snst_test_2, snst_test_3
export type PhaseNode = {
    id: string
    label: string
    reservationName?: string
    order: number
}

export type PhaseEdge = {
    id: string
    fromPhaseId: string
    toPhaseId: string
    relationship: EdgeRelationship
}

// represents a handoff reservation (breakfix, unhealthy, healthy)
export type HandoffNode = {
    id: string
    label: string
    kind: HandoffKind
    reservationName?: string
    sourceId?: string // edge ID or phase ID this handoff drains from
    targetId?: string // reservation name of the bucket this handoff returns nodes to
}

export type PhaseMetrics = {
    phaseId: string
    avgRunningSeconds: number
    readyNodeIds: string[]
    runningNodeIds: string[]
    failedNodeIds: string[]
    erroredNodeIds: string[]
    skippedNodeIds: string[]
}

export type HandoffMetrics = {
    handoffId: string
    count: number
    nodeIds: string[]
}

export type PipelineOverviewStats = {
    shortWindowLabel: string
    longWindowLabel: string
    rateUnit: string
    inPipelineCount: number
    inPipelineRunning: number
    throughputCount: number
    throughputRate: number
    throughputAvg: number
    failureRate: number
    avgCycleSeconds: number
    p95CycleSeconds: number
    prevCycleSeconds: number
    breakfixCount: number
    breakfixAvg: number
    unhealthyCount: number
    missingCount: number
}

export type PipelineGraphView = {
    pipeline: string // pipeline variant, e.g.: 'touchless', 'sniff'
    pipelineName: string // registry name; the log links select it, or the log lands on the first registered pipeline
    phases: PhaseNode[]
    edges: PhaseEdge[]
    handoffs: HandoffNode[]
    phaseMetrics: PhaseMetrics[]
    handoffMetrics: HandoffMetrics[]
    updatedAt: string
}
