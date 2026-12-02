// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { Suspense, startTransition, use, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'
import {
    TagsInput,
    type TagsInputProps,
} from '@nvidia/remediation-orchestrator-frontend/components/TagsInput'
import { ChartLegend } from '@nvidia/remediation-orchestrator-frontend/components/charts/ChartLegend'
import ThemeSwitcher from '@nvidia/remediation-orchestrator-frontend/components/ThemeSwitcher'
import { TimeRangePicker } from '@nvidia/remediation-orchestrator-frontend/components/TimeRangePicker'
import type { TimeRangeValue } from '@nvidia/remediation-orchestrator-frontend/components/TimeRangePicker'
import { formatBound } from '@nvidia/remediation-orchestrator-frontend/chart-utils'
import {
    useAbortableFetch,
    useUrlSyncedState,
} from '@nvidia/remediation-orchestrator-frontend/hooks'
import '@nvidia/remediation-orchestrator-frontend/styles.css'

export { ChartLegend, TagsInput, ThemeSwitcher, formatBound }

function Consumer() {
    const [tags, setTags] = useState<string[]>([])
    const [range, setRange] = useState<TimeRangeValue>({
        type: 'relative',
        range: '1d',
    })
    const [request, setRequest] = useState('')
    const [requestCount, setRequestCount] = useState(0)
    const [clientVersion, setClientVersion] = useState(0)
    const [value, setValue] = useUrlSyncedState(
        function read() {
            return 'initial'
        },
        function write(next) {
            document.documentElement.dataset['consumerValue'] = next
        }
    )
    const { run } = useAbortableFetch()
    return (
        <>
            <ThemeSwitcher />
            <ChartLegend
                datasets={[{ label: 'Requests' }]}
                hidden={new Set()}
                onChange={function change() {
                    setValue('changed')
                }}
            />
            <TagsInput
                tags={tags}
                setTags={setTags}
                suggestionsEndpoint="/suggestions"
                fetcher={async function suggestions(input) {
                    setRequestCount(function increment(count) {
                        return count + 1
                    })
                    setRequest(
                        typeof input === 'string'
                            ? input
                            : input instanceof URL
                              ? input.href
                              : input.url
                    )
                    return {
                        ok: true,
                        json: async function json() {
                            return {
                                tags: [
                                    clientVersion
                                        ? 'database-next'
                                        : 'database',
                                ],
                            }
                        },
                    } as Response
                }}
            />
            <TimeRangePicker value={range} onChange={setRange} />
            <output id="range">
                {range.type === 'relative' ? range.range : range.from}
            </output>
            <output id="request">{request}</output>
            <output id="request-count">{requestCount}</output>
            <button
                id="new-client"
                onClick={function newClient() {
                    setClientVersion(clientVersion + 1)
                }}
            >
                Change client
            </button>
            <button
                id="fetch-hook"
                onClick={function fetchHook() {
                    run(
                        async function fetchValue() {
                            return 'loaded'
                        },
                        {
                            onData: setValue,
                            onError: function fail(error) {
                                throw new Error(error)
                            },
                        }
                    )
                }}
            >
                {value}
            </button>
        </>
    )
}

export function mountFixture(container: HTMLElement) {
    const root = createRoot(container)
    flushSync(function render() {
        root.render(<Consumer />)
    })
    return root
}

// The JavaScript regression deliberately supplies incomplete props at runtime.
export function mountTagsFixture(
    container: HTMLElement,
    props: TagsInputProps
) {
    const root = createRoot(container)
    function update(next: TagsInputProps) {
        flushSync(function render() {
            root.render(<TagsInput {...next} />)
        })
    }
    update(props)
    return {
        update,
        unmount() {
            root.unmount()
        },
    }
}

export function mountSuspendedClientFixture(
    container: HTMLElement,
    committed: typeof fetch,
    discarded: typeof fetch,
    onSuspend: () => void
) {
    const tags: string[] = []
    const pending = new Promise<never>(function pendingRender() {
        // This render remains suspended until the fixture unmounts.
    })
    function Suspend(): never {
        onSuspend()
        return use(pending)
    }
    function Fixture() {
        const [speculate, setSpeculate] = useState(false)
        return (
            <>
                <button
                    id="speculate"
                    onClick={function speculateClient() {
                        startTransition(function beginRender() {
                            setSpeculate(true)
                        })
                    }}
                >
                    Speculate
                </button>
                <Suspense fallback={<span>Pending</span>}>
                    <TagsInput
                        tags={tags}
                        setTags={function keepTags() {
                            return undefined
                        }}
                        suggestionsEndpoint="/committed"
                        fetcher={speculate ? discarded : committed}
                    />
                    {speculate ? <Suspend /> : null}
                </Suspense>
            </>
        )
    }
    const root = createRoot(container)
    flushSync(function mount() {
        root.render(<Fixture />)
    })
    return root
}
