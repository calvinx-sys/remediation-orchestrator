// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { loadedSummary } from './screen_test_v2_adapter'
import { failureAction, readSummary } from './screen_test_v2_api'
import type { SummaryState, V2Summary } from './screen_test_v2_types'

// An absent state means the summary has not been requested.
export function useSummaries(summaries: readonly V2Summary[]): {
    states: ReadonlyMap<number, SummaryState>
    request: (summaryID: number) => void
    retry: (summaryID: number) => void
} {
    const [states, setStates] = useState<ReadonlyMap<number, SummaryState>>(
        () => {
            return new Map()
        }
    )
    const summariesByID = useMemo(() => {
        return new Map(
            summaries.map((summary) => {
                return [summary.summary_id, summary]
            })
        )
    }, [summaries])
    const requested = useRef(new Set<number>())
    const controller = useRef(new AbortController())
    // A remount, as StrictMode does in development, must request again.
    useEffect(function abortOnUnmount() {
        const ids = requested.current
        return function abortRequests() {
            controller.current.abort()
            ids.clear()
        }
    }, [])
    const request = useCallback(
        function request(summaryID: number) {
            if (requested.current.has(summaryID)) return
            const summary = summariesByID.get(summaryID)
            if (!summary)
                throw new Error(`Unknown report summary ${summaryID}.`)
            requested.current.add(summaryID)
            if (controller.current.signal.aborted) {
                controller.current = new AbortController()
            }
            const { signal } = controller.current
            function settle(state: SummaryState): void {
                if (signal.aborted) return
                setStates((previous) => {
                    return new Map(previous).set(summaryID, state)
                })
            }
            settle({ kind: 'loading' })
            readSummary(summary, signal)
                .then(function attachAnalysis({ results, analysis }) {
                    settle(loadedSummary(results, analysis))
                })
                .catch(function recordFailure(error: unknown) {
                    settle({
                        kind: 'error',
                        message:
                            error instanceof Error
                                ? error.message
                                : String(error),
                        action: failureAction(error),
                    })
                })
        },
        [summariesByID]
    )
    const retry = useCallback(
        function retry(summaryID: number) {
            requested.current.delete(summaryID)
            request(summaryID)
        },
        [request]
    )
    return { states, request, retry }
}

function useSummaryRetry(
    state: SummaryState | undefined,
    onRetry: () => void,
    restoreFocus: () => void
): () => void {
    const retrying = useRef(false)
    // Retry removes the notice and its button. Restore focus only if it fell to
    // body.
    useEffect(
        function restoreFocusAfterRetry() {
            if (!retrying.current) return
            if (document.activeElement === document.body) restoreFocus()
            if (state?.kind !== 'loading') retrying.current = false
        },
        [state, restoreFocus]
    )
    function retry(): void {
        if (retrying.current) return
        retrying.current = true
        onRetry()
    }
    return retry
}

export function SummaryNotice({
    summary,
    state,
    onRetry,
    restoreFocus,
}: {
    summary: V2Summary
    state: SummaryState | undefined
    onRetry: () => void
    restoreFocus: () => void
}) {
    const retry = useSummaryRetry(state, onRetry, restoreFocus)
    const label = `summary #${summary.summary_id}`
    if (state?.kind === 'loaded' && !state.matched)
        return (
            <nve-alert status="warning" data-testid="report-source-notice">
                Could not load {label}: its result document doesn't match the
                results parsed from it.
            </nve-alert>
        )
    if (state?.kind !== 'error') return null
    const recovery =
        state.action === 'retry'
            ? { label: 'Retry', run: retry }
            : {
                  label: 'Reload report',
                  run: function reloadReport() {
                      window.location.reload()
                  },
              }
    return (
        <nve-alert status="danger" data-testid="report-source-notice">
            Could not load {label}. {state.message}
            {state.action && (
                <nve-button
                    slot="actions"
                    size="sm"
                    container="flat"
                    onClick={recovery.run}
                >
                    {recovery.label}
                </nve-button>
            )}
        </nve-alert>
    )
}

export function useRequestSummaries(
    summaries: readonly V2Summary[],
    request: (summaryID: number) => void
): void {
    useEffect(
        function requestSummaries() {
            for (const summary of summaries) request(summary.summary_id)
        },
        [summaries, request]
    )
}
