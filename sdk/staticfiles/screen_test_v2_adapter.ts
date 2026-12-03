// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type {
    RawTest,
    SummaryState,
    LoadedSummary,
    ResultsDocument,
    V2Analysis,
    TestRecord,
    V2Group,
    V2Overview,
} from './screen_test_v2_types'

export type Verdict = {
    status: 'success' | 'danger' | 'unknown'
    text: string
}

function participants(groups: V2Group[]): {
    hosts: string[]
    partial: boolean
} {
    return {
        hosts: [
            ...new Set(
                groups.flatMap((group) => {
                    return group.hostnames
                })
            ),
        ],
        partial: groups.some((group) => {
            return !group.hostnames.length
        }),
    }
}

export function reportVerdict(
    summaryCount: number,
    loaded: number,
    recordedAttention: boolean,
    hasEffectiveAttention: boolean
): Verdict {
    if (summaryCount === 0)
        return { status: 'unknown', text: 'NO RESULTS RECORDED' }
    if (hasEffectiveAttention || recordedAttention)
        return { status: 'danger', text: 'FAILED' }
    if (loaded === summaryCount)
        return { status: 'success', text: 'ALL PASSED' }
    return { status: 'unknown', text: 'RESULTS NOT LOADED' }
}

const ATTENTION_ORDER = ['FAIL', 'ERROR', 'TIMEOUT', 'ABORTED']

// Every value except PASS and SKIPPED needs attention, so a status this page
// does not know is never hidden.
function needsAttention(status: string): boolean {
    return status !== 'PASS' && status !== 'SKIPPED'
}

// Stored analysis uses pre-order, so association must keep the same order.
function flattenTests(tests: RawTest[]): RawTest[] {
    return tests.flatMap((test) => {
        return [test, ...flattenTests(test.subtests ?? [])]
    })
}

export function loadedSummary(
    results: ResultsDocument,
    analysis: V2Analysis
): LoadedSummary {
    const { tests } = results.results
    const flattened = flattenTests(tests)
    const { results: testAnalyses } = analysis
    const matched =
        testAnalyses.length === flattened.length &&
        flattened.every((test, position) => {
            return test.test_name === testAnalyses[position].test_name
        })
    const records = flattened.map((test, position): TestRecord => {
        if (!matched) return { status: test.status, analysis: null }
        const testAnalysis = testAnalyses[position]
        const { stored_status, overridden } = testAnalysis
        // Stored FAILED drops the producer's precise failure status, so the
        // page keeps the producer's status.
        const status =
            overridden && stored_status === 'PASSED' ? 'PASS' : test.status
        return { status, analysis: testAnalysis }
    })
    return { kind: 'loaded', results, analysis, matched, records }
}

export type HeaderFacts = {
    passed: number
    total: number
    summaryCount: number
    // Null when no group recorded a hostname, so the page never claims 0.
    nodeCount: number | null
    // True when some group or summary recorded no membership, or a phase of a
    // finished execution recorded no groups, so nodeCount is a floor.
    partialNodes: boolean
    schemas: string[]
    verdict: Verdict
    recordedAttention: boolean
    effectiveAttention: [status: string, count: number][]
    // Stored attention for unloaded, unavailable or unmatched summaries.
    storedAttention: number
    overriddenCount: number
    loaded: number
    unavailable: number
}

export function headerFacts(
    overview: V2Overview,
    states: ReadonlyMap<number, SummaryState>
): HeaderFacts {
    const counts = new Map<string, number>()
    const facts = {
        passed: 0,
        total: 0,
        storedAttention: 0,
        overriddenCount: 0,
        loaded: 0,
        unavailable: 0,
    }
    let recordedAttention = false
    const schemas = new Set<string>()
    for (const summary of overview.sources) {
        facts.passed += summary.passed_tests
        facts.total += summary.total_tests
        recordedAttention ||=
            !summary.overall_passed || summary.flagged_results.length > 0
        schemas.add(summary.schema_version)
        const state = states.get(summary.summary_id)
        if (state?.kind !== 'loaded' || !state.matched) {
            facts.storedAttention += summary.flagged_results.length
            if (state?.kind === 'error' || state?.kind === 'loaded')
                facts.unavailable++
            continue
        }
        facts.loaded++
        for (const { status, analysis } of state.records) {
            if (analysis?.overridden) facts.overriddenCount++
            if (needsAttention(status))
                counts.set(status, (counts.get(status) ?? 0) + 1)
        }
    }
    const effectiveAttention = [...counts].sort(([a], [b]) => {
        const order = rank(a) - rank(b)
        if (order !== 0) return order
        if (a < b) return -1
        return a > b ? 1 : 0
    })
    const summaryCount = overview.sources.length
    const verdict = reportVerdict(
        summaryCount,
        facts.loaded,
        recordedAttention,
        effectiveAttention.length > 0
    )
    const members = participants(
        overview.phases.flatMap((phase) => {
            return phase.groups
        })
    )
    const pending = ['NOT_STARTED', 'RUNNING'].includes(overview.status)
    return {
        ...facts,
        recordedAttention,
        summaryCount,
        nodeCount: members.hosts.length || null,
        partialNodes:
            members.partial ||
            overview.sources.some((summary) => {
                return summary.group_key === null
            }) ||
            (!pending &&
                overview.phases.some((phase) => {
                    return phase.groups.length === 0
                })),
        schemas: [...schemas].sort(),
        verdict,
        effectiveAttention,
    }
}

function rank(status: string): number {
    const i = ATTENTION_ORDER.indexOf(status)
    return i < 0 ? ATTENTION_ORDER.length : i
}
