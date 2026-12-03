// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import {
    headerFacts,
    loadedSummary,
    reportVerdict,
} from './screen_test_v2_adapter.js'
import {
    failureAction,
    readOverview,
    readSummary,
} from './screen_test_v2_api.js'
import type {
    ResultsDocument,
    SummaryState,
    V2Analysis,
    V2Overview,
    V2Summary,
} from './screen_test_v2_types.js'

const document: ResultsDocument = {
    results: {
        tests: [
            {
                test_name: 'suite',
                status: 'FAIL',
                subtests: [
                    { test_name: 'repeat', status: 'PASS' },
                    { test_name: 'repeat', status: 'ERROR' },
                ],
            },
            { test_name: 'finish', status: 'SKIPPED' },
        ],
    },
}
const analysis: V2Analysis = {
    updated_at: '2026-10-20T08:30:00Z',
    results: [
        { test_name: 'suite', stored_status: 'FAILED', overridden: false },
        { test_name: 'repeat', stored_status: 'PASSED', overridden: false },
        { test_name: 'repeat', stored_status: 'FAILED', overridden: false },
        { test_name: 'finish', stored_status: 'SKIPPED', overridden: false },
    ],
}
const summary: V2Summary = {
    summary_id: 1,
    updated_at: analysis.updated_at,
    schema_version: '2.1.0',
    overall_passed: false,
    total_tests: 4,
    passed_tests: 1,
    group_key: 'group',
    flagged_results: [{ position: 0 }, { position: 2 }],
}
const overview: V2Overview = {
    workflow_id: 'workflow',
    run_id: 'run',
    status: 'COMPLETED',
    started_at: null,
    completed_at: null,
    warnings: [],
    phases: [{ groups: [{ hostnames: ['node-1', 'node-2', 'node-1'] }] }],
    sources: [summary],
    artifacts: [],
}

describe('loadedSummary', () => {
    test.each([
        ['as recorded', false, 'FAILED', 'ERROR'],
        ['false positive', true, 'PASSED', 'PASS'],
        ['classification only', true, 'FAILED', 'ERROR'],
    ] as const)(
        '%s keeps nested duplicate tests in order',
        (_name, overridden, stored_status, expected) => {
            const data = structuredClone(analysis)
            Object.assign(data.results[2], { overridden, stored_status })
            const loaded = loadedSummary(document, data)
            expect(loaded.matched).toBe(true)
            expect(
                loaded.records.map((r) => {
                    return r.status
                })
            ).toEqual(['FAIL', 'PASS', expected, 'SKIPPED'])
        }
    )

    test.each(['name', 'missing', 'extra'])(
        'a %s mismatch cannot attach analysis',
        (mismatch) => {
            const data = structuredClone(analysis)
            if (mismatch === 'name') data.results[0].test_name = 'different'
            if (mismatch === 'missing') data.results.pop()
            if (mismatch === 'extra') data.results.push({ ...data.results[0] })
            const loaded = loadedSummary(document, data)
            expect(loaded.matched).toBe(false)
            expect(
                loaded.records.map((r) => {
                    return [r.status, r.analysis]
                })
            ).toEqual([
                ['FAIL', null],
                ['PASS', null],
                ['ERROR', null],
                ['SKIPPED', null],
            ])
        }
    )

    test('an empty summary loads without a failure', () => {
        const loaded = loadedSummary(
            { results: { tests: [] } },
            { ...analysis, results: [] }
        )
        expect(loaded).toMatchObject({ matched: true, records: [] })
    })

    test.each([undefined, null])(
        'a missing tests list fails to load (%s)',
        (tests) => {
            const malformed = {
                results: { tests },
            } as unknown as ResultsDocument
            expect(() => {
                loadedSummary(malformed, analysis)
            }).toThrow(TypeError)
            try {
                loadedSummary(malformed, analysis)
            } catch (error) {
                expect(failureAction(error)).toBe('retry')
            }
        }
    )
})

describe('headerFacts', () => {
    test('counts failed loads without hiding tests whose evidence is pending', () => {
        const sources = [1, 2, 3, 4, 5].map((summary_id) => {
            return { ...summary, summary_id }
        })
        const states: ReadonlyMap<number, SummaryState> = new Map<
            number,
            SummaryState
        >([
            [2, { kind: 'loading' }],
            [3, { kind: 'error', message: 'unavailable', action: 'retry' }],
            [4, loadedSummary(document, { ...analysis, results: [] })],
            [5, loadedSummary(document, analysis)],
        ])
        const facts = headerFacts({ ...overview, sources }, states)
        expect(facts).toMatchObject({
            passed: 5,
            total: 20,
            summaryCount: 5,
            nodeCount: 2,
            loaded: 1,
            unavailable: 2,
            storedAttention: 8,
            effectiveAttention: [
                ['FAIL', 1],
                ['ERROR', 1],
            ],
        })
    })

    test('orders all failure statuses and counts overrides without losing unknown statuses', () => {
        const statuses = [
            'FUTURE_STATUS',
            'ABORTED',
            'ERROR',
            'FAIL',
            'TIMEOUT',
            'PASS',
            'SKIPPED',
        ]
        const results = {
            results: {
                tests: statuses.map((status) => {
                    return { test_name: status, status }
                }),
            },
        }
        const data = {
            ...analysis,
            results: statuses.map((test_name) => {
                return {
                    test_name,
                    stored_status: 'FAILED',
                    overridden: test_name === 'ERROR',
                }
            }),
        }
        const facts = headerFacts(
            { ...overview, sources: [{ ...summary, total_tests: 7 }] },
            new Map([[1, loadedSummary(results, data)]])
        )
        expect(facts.effectiveAttention).toEqual([
            ['FAIL', 1],
            ['ERROR', 1],
            ['TIMEOUT', 1],
            ['ABORTED', 1],
            ['FUTURE_STATUS', 1],
        ])
        expect(facts.overriddenCount).toBe(1)
    })
})

describe('reportVerdict', () => {
    test.each([
        [0, 0, false, false, 'unknown', 'NO RESULTS RECORDED'],
        [1, 0, false, false, 'unknown', 'RESULTS NOT LOADED'],
        [1, 1, false, false, 'success', 'ALL PASSED'],
        [1, 0, true, false, 'danger', 'FAILED'],
        [1, 1, true, false, 'danger', 'FAILED'],
        [2, 1, false, true, 'danger', 'FAILED'],
    ] as const)(
        '%i summaries, %i loaded, recorded failure %s, effective failure %s',
        (count, loaded, recorded, effective, status, text) => {
            expect(reportVerdict(count, loaded, recorded, effective)).toEqual({
                status,
                text,
            })
        }
    )
})

describe('failureAction', () => {
    const fetchReport = jest.fn<typeof fetch>()
    const previous = Object.getOwnPropertyDescriptor(globalThis, 'window')
    beforeEach(() => {
        fetchReport.mockReset()
        Object.defineProperty(globalThis, 'window', {
            configurable: true,
            value: { maestro: { fetch: fetchReport } },
        })
    })
    afterEach(() => {
        if (previous) Object.defineProperty(globalThis, 'window', previous)
        else Reflect.deleteProperty(globalThis, 'window')
    })

    test.each([
        [403, null],
        [404, 'reload'],
        [422, null],
        [502, 'retry'],
    ] as const)('HTTP %i offers %s', async (status, action) => {
        fetchReport.mockResolvedValue(
            new Response('Request failed', { status })
        )
        await expect(
            readOverview(overview, new AbortController().signal).catch(
                failureAction
            )
        ).resolves.toBe(action)
    })

    test('reingested analysis requires an overview reload', async () => {
        fetchReport.mockImplementation(async function read(input) {
            const url = input instanceof Request ? input.url : String(input)
            return Response.json(
                url.endsWith('/report-data')
                    ? { ...analysis, updated_at: '2026-10-20T08:30:00.000001Z' }
                    : document
            )
        })
        await expect(
            readSummary(summary, new AbortController().signal).catch(
                failureAction
            )
        ).resolves.toBe('reload')
    })

    test('network failures remain retryable', () => {
        expect(failureAction(new Error('network failure'))).toBe('retry')
    })
})
