// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type {
    ResultsDocument,
    ReportBootstrap,
    V2Overview,
    V2Analysis,
    V2Summary,
} from './screen_test_v2_types'

class ReportRequestError extends Error {
    status: number
    constructor(message: string, status: number) {
        super(message)
        this.name = 'ReportRequestError'
        this.status = status
    }
}

class ReportStaleError extends Error {
    constructor() {
        super('Its results were recorded again after this report loaded.')
        this.name = 'ReportStaleError'
    }
}

// Stale or missing summary evidence requires refreshing the overview.
// Other client errors need the request or access problem fixed.
export function failureAction(error: unknown): 'retry' | 'reload' | null {
    if (error instanceof ReportStaleError) return 'reload'
    if (!(error instanceof ReportRequestError) || error.status >= 500)
        return 'retry'
    return error.status === 404 ? 'reload' : null
}

// window.maestro.fetch carries the tenant header that a raw fetch drops. A
// failed read throws the server's plain-text message.
async function readReportJSON<T>(
    path: string,
    signal: AbortSignal
): Promise<T> {
    const response = await window.maestro.fetch(path, { signal })
    if (response.ok) {
        const body: T = await response.json()
        return body
    }
    const plainText =
        response.headers.get('Content-Type')?.startsWith('text/plain') ?? false
    const message = plainText ? (await response.text()).trim() : ''
    throw new ReportRequestError(
        message || `Report request failed (${response.status}).`,
        response.status
    )
}

export function readOverview(
    boot: ReportBootstrap,
    signal: AbortSignal
): Promise<V2Overview> {
    return readReportJSON(
        `/api/v1/screen-test/runs/${encodeURIComponent(boot.workflow_id)}/report-overview?run_id=${encodeURIComponent(boot.run_id)}`,
        signal
    )
}

function resultsURL(summaryID: number): string {
    return `/screen-test/results/${summaryID}/json`
}

function analysisURL(summaryID: number): string {
    return `/api/v1/screen-test/summaries/${summaryID}/report-data`
}

// A summary attaches only when both reads succeed, so partial analysis never
// attaches.
export async function readSummary(
    summary: V2Summary,
    signal: AbortSignal
): Promise<{ results: ResultsDocument; analysis: V2Analysis }> {
    const [results, analysis] = await Promise.all([
        readReportJSON<ResultsDocument>(resultsURL(summary.summary_id), signal),
        readReportJSON<V2Analysis>(analysisURL(summary.summary_id), signal),
    ])
    if (analysis.updated_at !== summary.updated_at) throw new ReportStaleError()
    return { results, analysis }
}
