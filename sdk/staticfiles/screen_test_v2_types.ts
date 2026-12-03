// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Types the report's modules share. Response types list only the fields the
// page reads. The browser tests against the real server catch drift.

export type ReportBootstrap = { workflow_id: string; run_id: string }

export type V2Group = { hostnames: string[] }

export type V2Summary = {
    summary_id: number
    updated_at: string
    schema_version: string
    overall_passed: boolean
    // Stored effective counts, subtests included as the writer counts them.
    total_tests: number
    passed_tests: number
    // Null when the summary's node group is unknown, so its hosts are missing.
    group_key: string | null
    // Only the count is read here.
    flagged_results: unknown[]
}

export type V2Overview = {
    workflow_id: string
    run_id: string
    status: string
    started_at: string | null
    completed_at: string | null
    warnings: string[]
    phases: { groups: V2Group[] }[]
    sources: V2Summary[]
    // Only the count is read here.
    artifacts: unknown[]
}

export type RawTest = {
    test_name: string
    // Statuses stay strings so unknown producer values can still be shown.
    status: string
    subtests?: RawTest[]
}

export type ResultsDocument = {
    results: { tests: RawTest[] }
}

export type V2TestAnalysis = {
    test_name: string
    stored_status: string
    overridden: boolean
}

export type V2Analysis = {
    updated_at: string
    results: V2TestAnalysis[]
}

export type TestRecord = {
    // PASS after a false-positive override, else the producer's status.
    status: string
    // The stored analysis. Null in an unmatched summary.
    analysis: V2TestAnalysis | null
}

export type SummaryState =
    | { kind: 'loading' }
    | { kind: 'error'; message: string; action: 'retry' | 'reload' | null }
    | {
          kind: 'loaded'
          results: ResultsDocument
          analysis: V2Analysis
          matched: boolean
          records: TestRecord[]
      }

export type LoadedSummary = Extract<SummaryState, { kind: 'loaded' }>
