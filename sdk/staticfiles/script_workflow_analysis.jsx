// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ReactDOM from 'react-dom/client'
import { calculateTimelineMarkerPositions } from '../../ui/webcomponents/timeline_event'
import { RawWorkflowEventDetails } from './raw_workflow_event_details'
import { WorkflowTimelineApp } from './script_workflow_timeline'
import { ReadOnlyStarlarkEditor } from './read_only_starlark_editor'
import {
    assertWorkflowAnalysisHasEvents,
    buildWorkflowAnalysisDebugURL,
    buildWorkflowAnalysisDownloadURL,
    parseUploadedWorkflowAnalysis,
    readWorkflowAnalysisResponse,
    WorkflowAnalysisEventsError,
} from './workflow_analysis_client.js'
import {
    formatWorkflowDuration,
    getWorkflowBadgeStatus,
    getWorkflowTimeRange,
    isWorkflowAnalysisEventError,
    normalizeWorkflowStatus,
} from './timeline_utils.js'
import {
    buildSourceCatalog,
    buildWorkflowAnalysisRunURL,
    findAdjacentNodeHistoryEventIndex,
    findEventIndexBySequenceID,
    findNodeHistoryMarkers,
    findWorkflowRegistrationSourceLocation,
    resolveEventSourceLocation,
} from './workflow_analysis_model.js'

const PANE_DIVIDER_SIZE_PX = 32
const ANALYSIS_REFRESH_INTERVAL_MS = 30_000

function initialTimelinePaneRatio() {
    const defaultView = document
        .getElementById('workflow-analysis-root')
        ?.getAttribute('data-default-view')
    if (defaultView === 'timeline') return 1
    if (defaultView === 'debugger') return 0
    return 0.5
}

function WorkflowAnalysisApp() {
    const [workflowID, setWorkflowID] = useState('')
    const [runID, setRunID] = useState('')
    const [analysisData, setAnalysisData] = useState(null)
    const [selectedEventIndex, setSelectedEventIndex] = useState(0)
    const [selectedSourceName, setSelectedSourceName] = useState('')
    const [showUploadPanel, setShowUploadPanel] = useState(false)
    const [rawJsonInput, setRawJsonInput] = useState('')
    const [uploadError, setUploadError] = useState('')
    const [isUploadedData, setIsUploadedData] = useState(false)
    const [uploadVersion, setUploadVersion] = useState(0)
    const [isLoading, setIsLoading] = useState(true)
    const [isRefreshing, setIsRefreshing] = useState(false)
    const refreshAnalysisRef = useRef(null)
    const [error, setError] = useState(null)
    const [errorStatus, setErrorStatus] = useState(null)
    const [timelinePaneRatio, setTimelinePaneRatio] = useState(
        initialTimelinePaneRatio
    )
    const [paneLayoutHeight, setPaneLayoutHeight] = useState(0)
    const [sliderMarkerWidth, setSliderMarkerWidth] = useState(0)
    const jsonMenuButtonRef = useRef(null)
    const paneDragSurfaceRef = useRef(null)
    const paneLayoutRef = useRef(null)
    const paneResizeHandleRef = useRef(null)
    const sliderMarkerTrackRef = useRef(null)

    useEffect(function initializeDownloadTooltip() {
        window.maestro.useSharedTooltip({
            id: 'analysis-download-tooltip',
            position: 'bottom',
        })
    }, [])

    useEffect(function readWorkflowIdentity() {
        const params = new URLSearchParams(window.location.search)
        const nextWorkflowID = params.get('workflow_id')
        if (!nextWorkflowID) {
            setError('workflow_id query parameter is missing.')
            setIsLoading(false)
            return
        }
        setIsUploadedData(false)
        setWorkflowID(nextWorkflowID)
        setRunID(params.get('run_id') || '')
    }, [])

    useEffect(
        function fetchAnalysisData() {
            if (!workflowID || isUploadedData) return
            const dataURL = buildWorkflowAnalysisDebugURL(workflowID, runID)
            let cancelled = false
            let requestInFlight = false
            let hasLoaded = false
            let isRunning = false
            let refreshTimer

            async function loadAnalysis() {
                if (requestInFlight || cancelled) return
                clearTimeout(refreshTimer)
                requestInFlight = true
                setIsRefreshing(hasLoaded)
                if (!hasLoaded) setIsLoading(true)
                try {
                    const response = await window.maestro.fetch(dataURL)
                    const data = assertWorkflowAnalysisHasEvents(
                        await readWorkflowAnalysisResponse(response)
                    )
                    if (cancelled) return
                    isRunning =
                        normalizeWorkflowStatus(data.workflow_status) ===
                        'RUNNING'
                    setAnalysisData(data)
                    if (hasLoaded) {
                        setSelectedEventIndex(
                            function retainSelectedEvent(index) {
                                return Math.min(index, data.events.length - 1)
                            }
                        )
                    } else {
                        setSelectedEventIndex(0)
                    }
                    setError(null)
                    setErrorStatus(null)
                    hasLoaded = true
                } catch (fetchError) {
                    if (cancelled) return
                    if (hasLoaded) {
                        window.maestro.displayNotification({
                            title: 'Unable to refresh workflow analysis',
                            description: fetchError.message,
                            type: 'error',
                        })
                    } else {
                        setAnalysisData(null)
                        setError(fetchError.message)
                        setErrorStatus(fetchError.status ?? null)
                    }
                } finally {
                    if (!cancelled) {
                        requestInFlight = false
                        setIsLoading(false)
                        setIsRefreshing(false)
                        if (isRunning) {
                            refreshTimer = setTimeout(
                                loadAnalysis,
                                ANALYSIS_REFRESH_INTERVAL_MS
                            )
                        }
                    }
                }
            }

            setIsLoading(true)
            refreshAnalysisRef.current = loadAnalysis
            loadAnalysis()
            return function stopRefreshingAnalysis() {
                cancelled = true
                clearTimeout(refreshTimer)
                refreshAnalysisRef.current = null
            }
        },
        [isUploadedData, runID, workflowID]
    )

    function handleRefreshAnalysis() {
        refreshAnalysisRef.current()
    }

    const events = useMemo(
        function selectAnalysisEvents() {
            return analysisData?.events || []
        },
        [analysisData]
    )
    const selectedEvent = events[selectedEventIndex] || null
    const selectedSequenceID = selectedEvent?.sequence_id ?? null
    const errorEventIndexes = useMemo(
        function findErrorEventIndexes() {
            const indexes = []
            events.forEach(function collectErrorEventIndex(event, eventIndex) {
                if (isWorkflowAnalysisEventError(event)) {
                    indexes.push(eventIndex)
                }
            })
            return indexes
        },
        [events]
    )
    const selectedEventIsError = isWorkflowAnalysisEventError(selectedEvent)
    const nodeHistoryMarkers = useMemo(
        function collectNodeHistoryMarkers() {
            return findNodeHistoryMarkers(events)
        },
        [events]
    )
    const nodeHistoryMarkerPositions = useMemo(
        function calculateNodeHistoryMarkerPositions() {
            const rawPositions = nodeHistoryMarkers.map(
                function calculateRawMarkerPosition(marker) {
                    return events.length > 1
                        ? (marker.eventIndex / (events.length - 1)) * 100
                        : 0
                }
            )
            return calculateTimelineMarkerPositions(
                rawPositions,
                sliderMarkerWidth,
                24
            )
        },
        [events.length, nodeHistoryMarkers, sliderMarkerWidth]
    )
    const previousNodeHistoryEventIndex = findAdjacentNodeHistoryEventIndex(
        nodeHistoryMarkers,
        selectedEventIndex,
        -1
    )
    const nextNodeHistoryEventIndex = findAdjacentNodeHistoryEventIndex(
        nodeHistoryMarkers,
        selectedEventIndex,
        1
    )
    const workflowTimeRange = useMemo(
        function calculateWorkflowTimeRange() {
            if (!analysisData) return null
            return getWorkflowTimeRange(
                events,
                analysisData.workflow_start_time,
                analysisData.workflow_close_time
            )
        },
        [analysisData, events]
    )
    const workflowStatusLabel = normalizeWorkflowStatus(
        analysisData?.workflow_status
    )
    const executionInfo = analysisData?.workflow_execution_info || {}
    const activeRunID = isUploadedData ? runID : executionInfo.run_id || runID
    const previousRunID = isUploadedData
        ? ''
        : executionInfo.previous_run_id || ''
    const previousRunURL = previousRunID
        ? buildWorkflowAnalysisRunURL(
              window.location.search,
              workflowID,
              previousRunID
          )
        : ''
    const workflowLogsURL = useMemo(
        function findWorkflowLogsURL() {
            const workflowLogsEvent = events.find(
                function isWorkflowLogsEvent(event) {
                    return (
                        event.type === 'ActivityComplete' &&
                        event.details?.activityType?.includes(
                            'get_workflow_logs_url'
                        )
                    )
                }
            )
            return workflowLogsEvent?.details?.result?.WorkflowLogsURL || ''
        },
        [events]
    )
    const configuredGrafanaBasePath =
        document
            .getElementById('workflow-analysis-root')
            ?.getAttribute('data-grafana-base-path') || ''
    const grafanaBasePath = workflowLogsURL || configuredGrafanaBasePath
    const sourceCatalog = useMemo(
        function createSourceCatalog() {
            return buildSourceCatalog(analysisData)
        },
        [analysisData]
    )
    const registrationSourceLocation = useMemo(
        function findRegistrationSourceLocation() {
            return findWorkflowRegistrationSourceLocation(
                sourceCatalog,
                analysisData?.workflow_name
            )
        },
        [analysisData?.workflow_name, sourceCatalog]
    )
    const sourceLocation = useMemo(
        function findSourceLocation() {
            return resolveEventSourceLocation(
                events,
                selectedEventIndex,
                registrationSourceLocation
            )
        },
        [events, registrationSourceLocation, selectedEventIndex]
    )

    const rootSourceName = useMemo(
        function findRootSourceName() {
            for (const source of sourceCatalog.values()) {
                if (source.role === 'root') return source.name
            }
            return sourceCatalog.keys().next().value || ''
        },
        [sourceCatalog]
    )

    useEffect(
        function selectEventSource() {
            setSelectedSourceName(function retainAvailableSource(current) {
                if (current && sourceCatalog.has(current)) return current
                if (
                    sourceLocation &&
                    sourceCatalog.has(sourceLocation.filename)
                ) {
                    return sourceLocation.filename
                }
                return rootSourceName
            })
        },
        [rootSourceName, sourceCatalog, sourceLocation]
    )

    useEffect(
        function observeSliderMarkerWidth() {
            const markerTrack = sliderMarkerTrackRef.current
            if (!markerTrack) return

            function updateSliderMarkerWidth() {
                setSliderMarkerWidth(markerTrack.getBoundingClientRect().width)
            }

            updateSliderMarkerWidth()
            const resizeObserver = new ResizeObserver(updateSliderMarkerWidth)
            resizeObserver.observe(markerTrack)
            return function stopObservingSliderMarkerWidth() {
                resizeObserver.disconnect()
            }
        },
        [analysisData]
    )

    useEffect(
        function observePaneLayoutHeight() {
            const paneLayout = paneLayoutRef.current
            if (!paneLayout) return

            function updatePaneLayoutHeight() {
                setPaneLayoutHeight(paneLayout.getBoundingClientRect().height)
            }

            updatePaneLayoutHeight()
            const resizeObserver = new ResizeObserver(updatePaneLayoutHeight)
            resizeObserver.observe(paneLayout)
            return function stopObservingPaneLayoutHeight() {
                resizeObserver.disconnect()
            }
        },
        [analysisData]
    )

    useEffect(
        function listenForPaneResize() {
            const resizeHandle = paneResizeHandleRef.current
            if (!resizeHandle) return undefined

            function handlePaneResize(event) {
                const maximum = Number(event.currentTarget.max)
                const value = Number(event.currentTarget.value)
                if (!maximum || !Number.isFinite(value)) return
                setTimelinePaneRatio(Math.max(0, Math.min(1, value / maximum)))
            }

            resizeHandle.addEventListener('input', handlePaneResize)
            return function removePaneResizeListener() {
                resizeHandle.removeEventListener('input', handlePaneResize)
            }
        },
        [analysisData]
    )

    useEffect(
        function listenForPaneDrag() {
            const dragSurface = paneDragSurfaceRef.current
            if (!dragSurface) return undefined

            function resizePanesAtPointer(clientY) {
                const paneLayout = paneLayoutRef.current
                if (!paneLayout) return

                const layoutBounds = paneLayout.getBoundingClientRect()
                const maximum = Math.max(
                    0,
                    layoutBounds.height - PANE_DIVIDER_SIZE_PX
                )
                if (!maximum) return

                const value =
                    clientY - layoutBounds.top - PANE_DIVIDER_SIZE_PX / 2
                setTimelinePaneRatio(Math.max(0, Math.min(1, value / maximum)))
            }

            function handlePaneMouseMove(moveEvent) {
                resizePanesAtPointer(moveEvent.clientY)
            }

            function handlePaneMouseUp() {
                window.removeEventListener(
                    'mousemove',
                    handlePaneMouseMove,
                    true
                )
                window.removeEventListener('mouseup', handlePaneMouseUp, true)
            }

            function handlePaneMouseDown(event) {
                if (event.button !== 0) return
                event.preventDefault()
                resizePanesAtPointer(event.clientY)
                window.addEventListener('mousemove', handlePaneMouseMove, true)
                window.addEventListener('mouseup', handlePaneMouseUp, true)
            }

            dragSurface.addEventListener('mousedown', handlePaneMouseDown)
            return function removePaneDragListener() {
                dragSurface.removeEventListener(
                    'mousedown',
                    handlePaneMouseDown
                )
                handlePaneMouseUp()
            }
        },
        [analysisData]
    )

    const selectEventIndex = useCallback(
        function selectEventIndex(eventIndex) {
            const nextSourceLocation = resolveEventSourceLocation(
                events,
                eventIndex,
                registrationSourceLocation
            )
            setSelectedEventIndex(eventIndex)
            if (
                nextSourceLocation &&
                sourceCatalog.has(nextSourceLocation.filename)
            ) {
                setSelectedSourceName(nextSourceLocation.filename)
            }
        },
        [events, registrationSourceLocation, sourceCatalog]
    )

    const handleTimelineSelection = useCallback(
        function handleTimelineSelection(sequenceID) {
            const eventIndex = findEventIndexBySequenceID(events, sequenceID)
            if (eventIndex >= 0) selectEventIndex(eventIndex)
        },
        [events, selectEventIndex]
    )

    function handleSliderChange(event) {
        selectEventIndex(Number.parseInt(event.target.value, 10))
    }

    function handlePreviousEvent() {
        selectEventIndex(selectedEventIndex - 1)
    }

    function handleNextEvent() {
        selectEventIndex(selectedEventIndex + 1)
    }

    function handlePreviousNodeHistoryEvent() {
        if (previousNodeHistoryEventIndex >= 0) {
            selectEventIndex(previousNodeHistoryEventIndex)
        }
    }

    function handleNextNodeHistoryEvent() {
        if (nextNodeHistoryEventIndex >= 0) {
            selectEventIndex(nextNodeHistoryEventIndex)
        }
    }

    function handleSliderKeyDown(event) {
        if (!event.altKey) return
        if (event.key === 'ArrowLeft' && previousNodeHistoryEventIndex >= 0) {
            event.preventDefault()
            selectEventIndex(previousNodeHistoryEventIndex)
        }
        if (event.key === 'ArrowRight' && nextNodeHistoryEventIndex >= 0) {
            event.preventDefault()
            selectEventIndex(nextNodeHistoryEventIndex)
        }
    }

    function handleSourceChange(event) {
        setSelectedSourceName(event.target.value)
    }

    function handleToggleUploadPanel() {
        setShowUploadPanel(function toggleUploadPanel(current) {
            return !current
        })
        setUploadError('')
    }

    function handleRawJsonInputChange(event) {
        setRawJsonInput(event.target.value)
        setUploadError('')
    }

    function handleClearUpload() {
        setRawJsonInput('')
        setUploadError('')
    }

    function handleUploadRawJson() {
        try {
            const uploadedAnalysisData = assertWorkflowAnalysisHasEvents(
                parseUploadedWorkflowAnalysis(rawJsonInput)
            )

            window.history.replaceState(
                null,
                '',
                window.location.pathname + window.location.search
            )
            setIsRefreshing(false)
            setIsUploadedData(true)
            setUploadVersion(function nextUploadVersion(version) {
                return version + 1
            })
            setSelectedSourceName('')
            setAnalysisData(uploadedAnalysisData)
            setSelectedEventIndex(0)
            setWorkflowID(uploadedAnalysisData.workflow_id || 'Uploaded Data')
            setRunID(uploadedAnalysisData.run_id || '')
            setRawJsonInput('')
            setUploadError('')
            setShowUploadPanel(false)
            setError(null)
            setIsLoading(false)
        } catch (uploadFailure) {
            const uploadMessage =
                uploadFailure instanceof WorkflowAnalysisEventsError
                    ? 'Uploaded JSON must contain a non-empty events array.'
                    : uploadFailure.message
            setUploadError(`Invalid JSON: ${uploadMessage}`)
        }
    }

    function handleCopyAnalysisJSON() {
        return window.maestro.copyToClipboard(
            JSON.stringify(analysisData, null, 2),
            { tooltipTrigger: jsonMenuButtonRef.current }
        )
    }

    function renderUploadPanel(canClose = false) {
        return (
            <section
                aria-labelledby="analysis-upload-heading"
                className="min-w-0 shrink-0"
                data-testid="analysis-upload-panel"
                id="analysis-upload-panel"
            >
                <nve-card>
                    <nve-card-header className="[--padding:0.5rem_0.75rem]">
                        <div className="flex w-full items-center justify-between">
                            <h2
                                id="analysis-upload-heading"
                                nve-text="body semibold"
                            >
                                Upload raw JSON
                            </h2>
                            {canClose && (
                                <nve-icon-button
                                    aria-label="Close JSON upload"
                                    container="flat"
                                    size="sm"
                                    icon-name="cancel"
                                    onClick={function closeUploadPanel() {
                                        setShowUploadPanel(false)
                                        jsonMenuButtonRef.current.focus()
                                    }}
                                />
                            )}
                        </div>
                    </nve-card-header>
                    <div className="flex min-w-0 flex-col gap-2 px-3 py-2">
                        <p
                            id="analysis-upload-description"
                            nve-text="body sm muted"
                        >
                            Paste workflow analysis JSON. The JSON must contain
                            an events array and workflow timing information.
                        </p>
                        <nve-textarea
                            className={`[--control-width:100%] [--background:transparent] ${uploadError ? '[--border:var(--nve-ref-border-width-md)_solid_var(--nve-sys-support-danger-emphasis-color)]' : '[--border:1px_solid_var(--nve-ref-border-color)]'}`}
                            layout="vertical-inline"
                            status={uploadError ? 'error' : undefined}
                        >
                            <textarea
                                aria-label="Raw workflow analysis JSON"
                                aria-describedby="analysis-upload-description"
                                className="w-full resize-y font-mono leading-4"
                                data-testid="analysis-upload-json"
                                id="analysis-upload-json"
                                onChange={handleRawJsonInputChange}
                                placeholder='{"events": [...], "workflow_status": "COMPLETED", ...}'
                                rows="6"
                                value={rawJsonInput}
                            />
                        </nve-textarea>
                        {uploadError && (
                            <nve-alert-group status="danger">
                                <nve-alert data-testid="analysis-upload-error">
                                    {uploadError}
                                </nve-alert>
                            </nve-alert-group>
                        )}
                        <div className="flex items-center justify-end gap-2">
                            <nve-button
                                container="flat"
                                data-testid="analysis-upload-clear"
                                onClick={handleClearUpload}
                                size="sm"
                            >
                                Clear
                            </nve-button>
                            <nve-button
                                data-testid="analysis-upload-load"
                                disabled={!rawJsonInput.trim()}
                                interaction="emphasis"
                                onClick={handleUploadRawJson}
                                size="sm"
                            >
                                Load Analysis
                            </nve-button>
                        </div>
                    </div>
                </nve-card>
            </section>
        )
    }

    function renderDownloadLink(inMenu = false) {
        if (!workflowID || isUploadedData || errorStatus === 404) return null
        const DownloadAction = inMenu ? 'nve-menu-item' : 'nve-button'
        return (
            <DownloadAction
                {...(inMenu ? {} : { container: 'flat', size: 'sm' })}
                data-shared-tooltip-id="analysis-download-tooltip"
                data-tooltip-content="Download the complete workflow analysis JSON. Generating the file may take a while."
            >
                <a
                    data-testid="analysis-download-json"
                    href={window.maestro.navigate(
                        buildWorkflowAnalysisDownloadURL(
                            workflowID,
                            activeRunID
                        )
                    )}
                    download=""
                >
                    Download JSON
                </a>
            </DownloadAction>
        )
    }

    function renderBackLink() {
        return (
            <nve-button container="flat" size="sm" className="shrink-0">
                <a
                    data-testid="analysis-back-link"
                    href="/indexer/workflow_runs"
                    aria-label="Workflows"
                    title="Workflows"
                    className="flex items-center justify-center"
                >
                    <nve-icon
                        name="arrow"
                        direction="left"
                        size="sm"
                        aria-hidden="true"
                    ></nve-icon>
                </a>
            </nve-button>
        )
    }

    if (isLoading) {
        return (
            <div className="h-full flex items-center justify-center">
                <span nve-text="body">Loading Workflow Analysis...</span>
            </div>
        )
    }

    if (error || !analysisData) {
        return (
            <div className="min-h-screen w-full max-w-full min-w-0">
                <header className="flex items-center gap-3 px-3 py-2">
                    {renderBackLink()}
                    <div className="min-w-0">
                        <h1 nve-text="heading">Workflow Analysis</h1>
                        {workflowID && (
                            <p nve-text="code sm" className="break-all">
                                {workflowID}
                                {runID ? `/${runID}` : ''}
                            </p>
                        )}
                    </div>
                </header>
                <section className="mx-auto max-w-5xl p-density-lg">
                    <nve-alert-group status="danger">
                        <nve-alert
                            data-testid="analysis-load-error"
                            role="alert"
                        >
                            <div nve-layout="column gap:sm">
                                <h2 nve-text="heading sm">
                                    Unable to display workflow analysis
                                </h2>
                                <p>
                                    {error || 'No analysis data is available.'}
                                </p>
                                {workflowID && errorStatus !== 404 && (
                                    <p>
                                        Try downloading the complete analysis
                                        JSON for offline inspection. Generating
                                        the file may take a while. Downloads
                                        still require available workflow history
                                        and successful server-side analysis,
                                        including its size and processing
                                        limits.
                                    </p>
                                )}
                                <p>
                                    You can also upload an analysis JSON file
                                    below. Large files may still exceed browser
                                    limits.
                                </p>
                                {workflowID && (
                                    <div nve-layout="row wrap gap:sm">
                                        {renderDownloadLink()}
                                        <nve-button
                                            size="sm"
                                            data-testid="analysis-retry"
                                            onClick={handleRefreshAnalysis}
                                        >
                                            Retry
                                        </nve-button>
                                    </div>
                                )}
                            </div>
                        </nve-alert>
                    </nve-alert-group>
                    <div nve-layout="pad-top:lg">{renderUploadPanel()}</div>
                </section>
            </div>
        )
    }

    const selectedSource = sourceCatalog.get(selectedSourceName)
    const sourceUnavailable =
        sourceLocation && !sourceCatalog.has(sourceLocation.filename)
    const selectedSourceLine =
        selectedSource &&
        sourceLocation &&
        selectedSource.name === sourceLocation.filename
            ? sourceLocation.line
            : null
    const temporalUIBaseURL =
        document
            .getElementById('workflow-analysis-root')
            ?.getAttribute('data-temporal-ui-base-url') || ''
    const paneResizeMaximum = Math.max(
        0,
        Math.round(paneLayoutHeight - PANE_DIVIDER_SIZE_PX)
    )
    const timelinePaneHeight = Math.round(paneResizeMaximum * timelinePaneRatio)
    const layoutMode =
        timelinePaneRatio === 0
            ? 'debugger'
            : timelinePaneRatio === 1
              ? 'timeline'
              : 'split'
    const paneGridRows =
        timelinePaneRatio === 0
            ? `0px ${PANE_DIVIDER_SIZE_PX}px minmax(0, 1fr)`
            : timelinePaneRatio === 1
              ? `minmax(0, 1fr) ${PANE_DIVIDER_SIZE_PX}px 0px`
              : `${timelinePaneHeight}px ${PANE_DIVIDER_SIZE_PX}px minmax(0, 1fr)`

    return (
        <div
            className="h-full min-h-0 w-full max-w-full min-w-0 flex flex-col overflow-hidden"
            data-layout-mode={layoutMode}
            data-testid="analysis-layout"
        >
            <header className="flex min-w-0 shrink-0 items-center justify-between gap-3 px-3 py-2">
                {renderBackLink()}
                <div className="min-w-0 flex-1">
                    <h1 nve-text="heading">Workflow Analysis</h1>
                    <p
                        data-testid="workflow-identity"
                        className="truncate font-mono"
                        nve-text="body sm muted"
                        title={`${workflowID}${activeRunID ? `/${activeRunID}` : ''}`}
                    >
                        {workflowID}
                        {activeRunID ? `/${activeRunID}` : ''}
                    </p>
                </div>
                <nav
                    aria-label="Workflow analysis views"
                    className="flex min-w-0 flex-wrap items-center justify-end gap-density-sm"
                >
                    {workflowID && !isUploadedData && (
                        <temporal-button
                            data-testid="analysis-workflow-actions"
                            workflow-id={workflowID}
                            run-id={activeRunID}
                            grafana-base-path={grafanaBasePath}
                            temporal-ui-base-path={temporalUIBaseURL}
                        />
                    )}
                    {workflowStatusLabel && (
                        <nve-badge
                            data-testid="analysis-workflow-status"
                            prominence="emphasis"
                            status={getWorkflowBadgeStatus(
                                analysisData.workflow_status
                            )}
                        >
                            {workflowStatusLabel}
                        </nve-badge>
                    )}
                    {workflowTimeRange && (
                        <nve-badge
                            color="gray-slate"
                            data-testid="analysis-workflow-duration"
                        >
                            <nve-icon
                                slot="prefix-icon"
                                name="clock"
                                size="sm"
                                aria-hidden="true"
                            ></nve-icon>
                            Duration:{' '}
                            {formatWorkflowDuration(
                                workflowTimeRange.end - workflowTimeRange.start
                            )}
                        </nve-badge>
                    )}
                    {!isUploadedData && workflowStatusLabel === 'RUNNING' && (
                        <nve-button
                            size="sm"
                            container="flat"
                            data-testid="analysis-refresh"
                            disabled={isRefreshing}
                            onClick={handleRefreshAnalysis}
                            title="Refresh analysis; running workflows also refresh every 30 seconds"
                        >
                            <nve-icon
                                name="refresh"
                                size="sm"
                                aria-hidden="true"
                            />
                            {isRefreshing ? 'Refreshing…' : 'Refresh Analysis'}
                        </nve-button>
                    )}
                    {previousRunURL && (
                        <nve-button container="flat" size="sm">
                            <a
                                aria-label={`Open prior workflow run ${previousRunID}`}
                                data-testid="analysis-previous-run"
                                href={previousRunURL}
                                title={`Run ID: ${previousRunID}`}
                            >
                                Open Prior Workflow Run
                            </a>
                        </nve-button>
                    )}
                    <nve-button
                        ref={jsonMenuButtonRef}
                        size="sm"
                        container="flat"
                        popovertarget="analysis-json-menu"
                        data-testid="analysis-json-menu-toggle"
                    >
                        JSON
                        <nve-icon name="caret" direction="down" size="sm" />
                    </nve-button>
                    <nve-dropdown
                        id="analysis-json-menu"
                        data-testid="analysis-json-menu"
                        alignment="end"
                        onClick={function closeJSONMenu(event) {
                            event.currentTarget.hidePopover()
                        }}
                    >
                        <nve-menu>
                            {renderDownloadLink(true)}
                            <nve-menu-item
                                data-testid="analysis-copy-json"
                                onClick={handleCopyAnalysisJSON}
                            >
                                Copy JSON
                            </nve-menu-item>
                            <nve-menu-item
                                aria-controls="analysis-upload-panel"
                                aria-expanded={showUploadPanel}
                                data-testid="analysis-upload-toggle"
                                onClick={handleToggleUploadPanel}
                            >
                                {showUploadPanel
                                    ? 'Hide JSON upload'
                                    : 'Upload JSON'}
                            </nve-menu-item>
                        </nve-menu>
                    </nve-dropdown>
                </nav>
            </header>

            {showUploadPanel && (
                <div className="shrink-0 px-3 pt-2">
                    {renderUploadPanel(true)}
                </div>
            )}

            <div className="min-h-0 flex-1 px-3 pb-3 pt-2">
                <div
                    className="h-full min-h-0 w-full max-w-full min-w-0 grid overflow-hidden"
                    data-testid="analysis-pane-layout"
                    ref={paneLayoutRef}
                    style={{ gridTemplateRows: paneGridRows }}
                >
                    <section
                        aria-label="Workflow timeline"
                        className="row-start-1 min-h-0 w-full max-w-full min-w-0 flex flex-col"
                        data-testid="analysis-timeline"
                        hidden={layoutMode === 'debugger'}
                        id="analysis-timeline-panel"
                    >
                        <div className="min-h-0 flex-1">
                            <WorkflowTimelineApp
                                key={JSON.stringify([
                                    workflowID,
                                    activeRunID,
                                    uploadVersion,
                                ])}
                                analysisData={analysisData}
                                embedded={true}
                                headerTitle="Timeline"
                                onSelectSequenceID={handleTimelineSelection}
                                selectedSequenceID={selectedSequenceID}
                                showDetails={true}
                            />
                        </div>
                    </section>

                    <div
                        aria-label="Resize timeline and event viewer panes"
                        className="row-start-2 relative z-20 flex cursor-row-resize items-center justify-center"
                        data-testid="analysis-pane-divider"
                    >
                        <nve-resize-handle
                            aria-controls="analysis-timeline-panel analysis-debugger-panel"
                            aria-label="Resize timeline and event viewer panes"
                            className="pointer-events-none absolute inset-0 w-full [--line-width:0px]"
                            data-testid="analysis-pane-resize-handle"
                            max={paneResizeMaximum}
                            min="0"
                            orientation="horizontal"
                            ref={paneResizeHandleRef}
                            step="1"
                            style={{
                                '--target-size': `${PANE_DIVIDER_SIZE_PX}px`,
                            }}
                            value={timelinePaneHeight}
                        ></nve-resize-handle>
                        <div
                            aria-hidden="true"
                            className="absolute inset-0 z-10 cursor-row-resize"
                            data-testid="analysis-pane-drag-surface"
                            ref={paneDragSurfaceRef}
                        ></div>
                        <span
                            className="pointer-events-none absolute left-3 z-20 flex items-center"
                            aria-hidden="true"
                            nve-text="muted"
                        >
                            <nve-icon name="drag" size="sm"></nve-icon>
                        </span>
                        <div
                            aria-label="Workflow analysis pane layout"
                            className="relative z-20 flex cursor-default items-center"
                            role="group"
                        >
                            <nve-icon-button
                                aria-label="Show timeline only"
                                aria-pressed={layoutMode === 'timeline'}
                                container="flat"
                                data-pane-layout-action="true"
                                data-testid="analysis-show-timeline"
                                onClick={function showTimelineOnly() {
                                    setTimelinePaneRatio(1)
                                }}
                                size="sm"
                                title="Expand timeline"
                                type="button"
                                icon-name="chevron"
                                direction="down"
                            ></nve-icon-button>
                            <nve-icon-button
                                aria-label="Use equal timeline and event viewer panes"
                                aria-pressed={layoutMode === 'split'}
                                container="flat"
                                data-pane-layout-action="true"
                                data-testid="analysis-show-split"
                                onClick={function showEqualPanes() {
                                    setTimelinePaneRatio(0.5)
                                }}
                                size="sm"
                                title="Show both panes equally"
                                type="button"
                                icon-name="split-horizontal"
                            ></nve-icon-button>
                            <nve-icon-button
                                aria-label="Show event viewer only"
                                aria-pressed={layoutMode === 'debugger'}
                                container="flat"
                                data-pane-layout-action="true"
                                data-testid="analysis-show-debugger"
                                onClick={function showDebuggerOnly() {
                                    setTimelinePaneRatio(0)
                                }}
                                size="sm"
                                title="Expand event viewer"
                                type="button"
                                icon-name="chevron"
                                direction="up"
                            ></nve-icon-button>
                        </div>
                    </div>

                    <section
                        aria-label="Event viewer"
                        className="row-start-3 min-h-0 w-full max-w-full min-w-0 flex flex-col"
                        data-testid="analysis-debugger"
                        hidden={layoutMode === 'timeline'}
                        id="analysis-debugger-panel"
                    >
                        <nve-card className="min-h-0 flex-1">
                            <nve-card-header className="shrink-0 [--padding:0.5rem_0.75rem]">
                                <h2 nve-text="body semibold">Event viewer</h2>
                            </nve-card-header>

                            <div className="h-full min-h-0 w-full max-w-full min-w-0 flex overflow-hidden">
                                <div className="w-2/3 min-w-0 flex flex-col px-3 pt-2 pb-3">
                                    <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 mb-2">
                                        <h3 nve-text="body semibold">
                                            Script source
                                        </h3>
                                        <div className="flex min-w-0 flex-wrap items-center gap-2">
                                            <nve-icon-button
                                                aria-label="Open Starlark docs"
                                                className="shrink-0"
                                                data-testid="analysis-source-documentation"
                                                icon-name="book"
                                                onClick={function openStarlarkDocs() {
                                                    window.location.assign(
                                                        '/docs'
                                                    )
                                                }}
                                                size="sm"
                                                title="Open Starlark docs"
                                                type="button"
                                            ></nve-icon-button>
                                            <nve-select
                                                layout="horizontal-inline"
                                                fit-content
                                            >
                                                <label
                                                    className="sr-only"
                                                    htmlFor="analysis-source-select"
                                                >
                                                    Source file
                                                </label>
                                                <select
                                                    data-testid="analysis-source-select"
                                                    id="analysis-source-select"
                                                    onChange={
                                                        handleSourceChange
                                                    }
                                                    value={selectedSourceName}
                                                >
                                                    {[
                                                        ...sourceCatalog.values(),
                                                    ].map(
                                                        function renderSourceOption(
                                                            source
                                                        ) {
                                                            return (
                                                                <option
                                                                    key={
                                                                        source.name
                                                                    }
                                                                    value={
                                                                        source.name
                                                                    }
                                                                >
                                                                    {
                                                                        source.name
                                                                    }
                                                                    {source.role ===
                                                                    'root'
                                                                        ? ' (root)'
                                                                        : ''}
                                                                </option>
                                                            )
                                                        }
                                                    )}
                                                </select>
                                            </nve-select>
                                            <span
                                                data-testid="analysis-source-line"
                                                nve-text="body sm"
                                                style={{
                                                    fontFamily: 'monospace',
                                                }}
                                                title={
                                                    selectedSourceLine === null
                                                        ? 'The selected event has no source line.'
                                                        : `Selected source line ${selectedSourceLine}`
                                                }
                                            >
                                                Line{' '}
                                                {selectedSourceLine ?? '\u2014'}
                                            </span>
                                        </div>
                                    </div>
                                    {sourceUnavailable && (
                                        <nve-alert-group status="warning">
                                            <nve-alert role="status">
                                                Source unavailable:{' '}
                                                {sourceLocation.filename}
                                            </nve-alert>
                                        </nve-alert-group>
                                    )}
                                    <div
                                        className="min-h-0 flex-1"
                                        data-testid="analysis-source-editor"
                                    >
                                        <ReadOnlyStarlarkEditor
                                            content={
                                                selectedSource?.contents || ''
                                            }
                                            lineNumber={selectedSourceLine}
                                            testId="analysis-source-monaco"
                                        />
                                    </div>
                                </div>

                                <aside
                                    className="w-1/3 min-w-0 overflow-y-auto border-l border-[var(--nve-ref-border-color)] px-3 pt-2 pb-3"
                                    aria-label="Selected event details"
                                >
                                    <RawWorkflowEventDetails
                                        event={selectedEvent}
                                    />
                                </aside>
                            </div>
                        </nve-card>
                    </section>
                </div>
            </div>
            <section
                aria-label="Workflow event navigation"
                data-testid="analysis-event-navigation"
                className="flex shrink-0 items-center gap-3 border-t border-[var(--nve-ref-border-color)] bg-[var(--nve-sys-layer-container-background)] px-3 py-2"
            >
                <span
                    className="shrink-0 tabular-nums"
                    nve-text="body sm medium"
                >
                    Event {selectedEventIndex + 1} of {events.length}
                </span>
                <div
                    aria-label="Previous event navigation"
                    className="flex items-center gap-density-xs"
                    role="group"
                >
                    <nve-icon-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            selectedEventIndex === 0 ? 'true' : 'false'
                        }
                        aria-label="Select previous event"
                        container="flat"
                        data-testid="analysis-previous-event"
                        direction="left"
                        disabled={selectedEventIndex === 0}
                        icon-name="chevron"
                        onClick={handlePreviousEvent}
                        size="sm"
                        title="Previous event"
                        type="button"
                    ></nve-icon-button>
                    <nve-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            previousNodeHistoryEventIndex < 0 ? 'true' : 'false'
                        }
                        aria-label="Select previous node history event"
                        container="flat"
                        data-testid="analysis-previous-history-event"
                        disabled={previousNodeHistoryEventIndex < 0}
                        onClick={handlePreviousNodeHistoryEvent}
                        size="sm"
                        title="Previous node history event (Alt+Left Arrow)"
                        type="button"
                    >
                        <span aria-hidden="true">⌥</span>
                        <nve-icon
                            aria-hidden="true"
                            direction="left"
                            name="chevron"
                            size="sm"
                        ></nve-icon>
                    </nve-button>
                </div>
                <div className="relative min-w-0 flex-1">
                    <nve-range
                        className="block w-full"
                        layout="vertical-inline"
                        status={selectedEventIsError ? 'error' : undefined}
                        style={{ '--control-width': '100%' }}
                    >
                        <input
                            aria-label="Selected workflow event"
                            aria-describedby="analysis-error-event-summary"
                            data-testid="analysis-event-slider"
                            id="analysis-event-slider"
                            max={events.length - 1}
                            min="0"
                            onChange={handleSliderChange}
                            onKeyDown={handleSliderKeyDown}
                            type="range"
                            value={selectedEventIndex}
                        />
                    </nve-range>
                    <div
                        className="pointer-events-none absolute inset-x-2 top-1/2 z-10 h-6 -translate-y-1/2"
                        data-testid="analysis-slider-markers"
                        ref={sliderMarkerTrackRef}
                    >
                        {errorEventIndexes.map(
                            function renderErrorMarker(eventIndex) {
                                const position =
                                    events.length > 1
                                        ? (eventIndex / (events.length - 1)) *
                                          100
                                        : 0
                                return (
                                    <button
                                        aria-label={`Jump to error event ${eventIndex + 1}`}
                                        className="group pointer-events-auto absolute top-0 h-full w-3 -translate-x-1/2 cursor-pointer rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-red-600"
                                        data-event-index={eventIndex}
                                        data-testid="analysis-error-marker"
                                        key={
                                            events[eventIndex]?.sequence_id ??
                                            eventIndex
                                        }
                                        onClick={function jumpToErrorEvent() {
                                            selectEventIndex(eventIndex)
                                        }}
                                        style={{ left: `${position}%` }}
                                        title={`Error event ${eventIndex + 1}`}
                                        type="button"
                                    >
                                        <span
                                            aria-hidden="true"
                                            className="absolute left-1/2 top-0 h-full w-1 -translate-x-1/2 rounded-sm bg-red-600 transition-all group-hover:w-2 group-focus-visible:w-2 dark:bg-red-500"
                                        />
                                    </button>
                                )
                            }
                        )}
                        {nodeHistoryMarkers.map(
                            function renderNodeHistoryMarker(
                                marker,
                                markerIndex
                            ) {
                                const position =
                                    nodeHistoryMarkerPositions[markerIndex]
                                const nodeLabel = marker.hostname
                                    ? ` for ${marker.hostname}`
                                    : ''
                                const markerTimestamp =
                                    marker.occurredAt ||
                                    events[marker.eventIndex]?.timing
                                        ?.timestamp ||
                                    ''
                                return (
                                    <nve-button
                                        aria-label={`Jump to node history ${marker.eventType}${nodeLabel}, event ${marker.eventIndex + 1}`}
                                        className="group pointer-events-auto absolute top-1/2 flex h-6 w-6 -translate-x-1/2 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2"
                                        container="flat"
                                        data-event-index={marker.eventIndex}
                                        data-event-type={marker.eventType}
                                        data-testid="analysis-node-history-marker"
                                        key={marker.sequenceID}
                                        onClick={function jumpToNodeHistoryEvent() {
                                            selectEventIndex(marker.eventIndex)
                                        }}
                                        size="sm"
                                        style={{
                                            '--height': '24px',
                                            '--min-width': '24px',
                                            '--padding': '0',
                                            '--width': '24px',
                                            left: `${position}%`,
                                        }}
                                        type="button"
                                    >
                                        <timeline-event
                                            data-testid="analysis-node-history-marker-renderer"
                                            event-type={marker.eventType}
                                            popover-trigger="hover"
                                            renderer="dot"
                                            timestamp={markerTimestamp}
                                        >
                                            {marker.hostname ? (
                                                <div>
                                                    Hostname: {marker.hostname}
                                                </div>
                                            ) : null}
                                            <div>
                                                Workflow event:{' '}
                                                {marker.eventIndex + 1}
                                            </div>
                                            {Object.entries(
                                                marker.tags || {}
                                            ).map(function renderHistoryTag([
                                                key,
                                                value,
                                            ]) {
                                                return (
                                                    <div key={key}>
                                                        {key}: {String(value)}
                                                    </div>
                                                )
                                            })}
                                        </timeline-event>
                                    </nve-button>
                                )
                            }
                        )}
                    </div>
                </div>
                <div
                    aria-label="Next event navigation"
                    className="flex items-center gap-density-xs"
                    role="group"
                >
                    <nve-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            nextNodeHistoryEventIndex < 0 ? 'true' : 'false'
                        }
                        aria-label="Select next node history event"
                        container="flat"
                        data-testid="analysis-next-history-event"
                        disabled={nextNodeHistoryEventIndex < 0}
                        onClick={handleNextNodeHistoryEvent}
                        size="sm"
                        title="Next node history event (Alt+Right Arrow)"
                        type="button"
                    >
                        <span aria-hidden="true">⌥</span>
                        <nve-icon
                            aria-hidden="true"
                            direction="right"
                            name="chevron"
                            size="sm"
                        ></nve-icon>
                    </nve-button>
                    <nve-icon-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            selectedEventIndex === events.length - 1
                                ? 'true'
                                : 'false'
                        }
                        aria-label="Select next event"
                        container="flat"
                        data-testid="analysis-next-event"
                        direction="right"
                        disabled={selectedEventIndex === events.length - 1}
                        icon-name="chevron"
                        onClick={handleNextEvent}
                        size="sm"
                        title="Next event"
                        type="button"
                    ></nve-icon-button>
                </div>
                <span className="sr-only" id="analysis-error-event-summary">
                    {errorEventIndexes.length} error events on this slider.
                    {nodeHistoryMarkers.length} node history events on this
                    slider.
                </span>
            </section>
        </div>
    )
}

const rootElement = document.getElementById('workflow-analysis-root')
if (!rootElement) {
    throw new Error('workflow-analysis-root element is missing')
}
const root = ReactDOM.createRoot(rootElement)
root.render(<WorkflowAnalysisApp />)
