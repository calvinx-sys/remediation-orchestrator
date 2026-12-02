// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import React, {
    useCallback,
    useEffect,
    useMemo,
    useRef,
    useState,
    useImperativeHandle,
} from 'react'
import ReactDOM from 'react-dom/client'
import registerTemporalButton from '../../ui/webcomponents/temporal_button'
import {
    buildWorkflowAnalysisDebugURL,
    parseUploadedWorkflowAnalysis,
    readWorkflowAnalysisResponse,
    validateWorkflowAnalysis,
} from './workflow_analysis_client.js'
import { buildTimelineTree } from './workflow_timeline_model.js'
import {
    parseLineNumberFromHash,
    findItemAndParents,
    findItemBySequenceID,
    expandParentItems,
    getPatternHandlerContext,
    collectTimelineErrorTargets,
    filterTimelineTree,
    formatWorkflowDuration,
    normalizeWorkflowStatus,
} from './timeline_utils.js'

// Same key as tz_controls.ts so timeline respects timezone selector
const USER_TIMEZONE_KEY = 'user-timezone'

const getUserTimezone = () => {
    if (typeof localStorage === 'undefined')
        return Intl.DateTimeFormat().resolvedOptions().timeZone
    return (
        localStorage.getItem(USER_TIMEZONE_KEY) ||
        Intl.DateTimeFormat().resolvedOptions().timeZone
    )
}

// Helper Functions
const formatTimestamp = (isoString) => {
    if (!isoString) return ''
    try {
        const date = new Date(isoString)
        const tz = getUserTimezone()
        // Format with millisecond precision in user's selected timezone
        const dateStr = date.toLocaleDateString(undefined, { timeZone: tz })
        const timeStr = date.toLocaleTimeString(undefined, { timeZone: tz })
        const ms = date.getMilliseconds().toString().padStart(3, '0')

        // Insert milliseconds before AM/PM if present, or append to end
        const ampmMatch = timeStr.match(/(\d{2}:\d{2}:\d{2})(\s*(AM|PM))?/i)
        if (ampmMatch) {
            const timePart = ampmMatch[1]
            const ampmPart = ampmMatch[2] || ''
            return `${dateStr}, ${timePart}.${ms}${ampmPart}`
        } else {
            return `${dateStr}, ${timeStr}.${ms}`
        }
    } catch (e) {
        return ''
    }
}

const formatDuration = (durationNs) => {
    if (!durationNs) return ''
    const seconds = durationNs / 1e9
    if (seconds < 1) return `${(seconds * 1000).toFixed(1)}ms`
    if (seconds < 60) return `${seconds.toFixed(2)}s`
    return `${(seconds / 60).toFixed(1)}m`
}

const formatTime = (timestamp) => {
    if (!timestamp) return ''
    const date = new Date(timestamp)
    const tz = getUserTimezone()
    const formatter = new Intl.DateTimeFormat('en-CA', {
        timeZone: tz,
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
    })
    const ms = date.getMilliseconds().toString().padStart(3, '0')
    return `${formatter.format(date)}.${ms}`
}

const TimelineErrorNavigation = React.memo(function TimelineErrorNavigation({
    errorNavigation,
}) {
    return (
        <div
            className="flex shrink-0 items-center gap-1 whitespace-nowrap"
            data-testid="timeline-error-navigation"
        >
            <nve-icon-button
                aria-label="Navigate to first timeline error"
                className="[--height:var(--nve-ref-size-800)] [--width:var(--nve-ref-size-800)] [--border-radius:var(--nve-ref-border-radius-sm)] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                icon-name="double-chevron"
                direction="left"
                disabled={errorNavigation.firstDisabled}
                onClick={errorNavigation.onFirst}
                title="First error"
                type="button"
            ></nve-icon-button>
            <nve-icon-button
                aria-label="Navigate to previous timeline error"
                className="[--height:var(--nve-ref-size-800)] [--width:var(--nve-ref-size-800)] [--border-radius:var(--nve-ref-border-radius-sm)] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                icon-name="chevron"
                direction="left"
                disabled={errorNavigation.previousDisabled}
                onClick={errorNavigation.onPrevious}
                title="Previous error"
                type="button"
            ></nve-icon-button>
            <span
                aria-live="polite"
                className="mx-1 text-xs font-medium text-red-600 dark:text-red-400"
                data-testid="timeline-error-navigation-status"
            >
                {errorNavigation.statusText}
            </span>
            <nve-icon-button
                aria-label="Navigate to next timeline error"
                className="[--height:var(--nve-ref-size-800)] [--width:var(--nve-ref-size-800)] [--border-radius:var(--nve-ref-border-radius-sm)] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                icon-name="chevron"
                direction="right"
                disabled={errorNavigation.nextDisabled}
                onClick={errorNavigation.onNext}
                title="Next error"
                type="button"
            ></nve-icon-button>
            <nve-icon-button
                aria-label="Navigate to last timeline error"
                className="[--height:var(--nve-ref-size-800)] [--width:var(--nve-ref-size-800)] [--border-radius:var(--nve-ref-border-radius-sm)] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                icon-name="double-chevron"
                direction="right"
                disabled={errorNavigation.lastDisabled}
                onClick={errorNavigation.onLast}
                title="Last error"
                type="button"
            ></nve-icon-button>
        </div>
    )
})

const EmbeddedTimelineFilters = React.memo(function EmbeddedTimelineFilters({
    searchTerm,
    setSearchTerm,
    eventTypeFilter,
    setEventTypeFilter,
    eventTypes,
    totalEventCount,
    showEventCount = true,
    collapseExpandAllLabel,
    collapseExpandAllDirection,
    onCollapseExpandAll,
    errorNavigation,
}) {
    function handleSearchChange(event) {
        setSearchTerm(event.target.value)
    }

    function handleEventTypeChange(event) {
        setEventTypeFilter(event.target.value)
    }

    function clearFilters() {
        setSearchTerm('')
        setEventTypeFilter('')
    }

    return (
        <div
            className="flex flex-wrap items-center gap-2 border-b border-gray-200 bg-transparent px-3 py-2 dark:border-gray-700"
            data-testid="timeline-filters"
        >
            <nve-search
                className="flex-1 min-w-[300px] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                layout="vertical-inline"
            >
                <input
                    aria-label="Search timeline"
                    id="embedded-timeline-search"
                    onChange={handleSearchChange}
                    placeholder="Search functions, activities, or events..."
                    type="search"
                    value={searchTerm}
                />
            </nve-search>
            <nve-select
                className="[--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                fit-content
                layout="vertical-inline"
            >
                <select
                    aria-label="Timeline event type"
                    id="embedded-timeline-event-type"
                    onChange={handleEventTypeChange}
                    value={eventTypeFilter}
                >
                    <option value="">All Event Types</option>
                    {eventTypes.map(function renderEventType(type) {
                        return (
                            <option key={type} value={type}>
                                {type}
                            </option>
                        )
                    })}
                </select>
            </nve-select>
            {(searchTerm || eventTypeFilter) && (
                <nve-button
                    aria-label="Clear timeline filters"
                    container="flat"
                    data-testid="timeline-filter-clear"
                    onClick={clearFilters}
                >
                    Clear
                </nve-button>
            )}
            {showEventCount && (
                <span
                    aria-live="polite"
                    className="whitespace-nowrap text-sm text-gray-600 dark:text-gray-400"
                    data-testid="timeline-filter-count"
                >
                    {totalEventCount} events
                </span>
            )}
            <nve-button
                className="[--height:var(--nve-ref-size-800)] [--border-radius:var(--nve-ref-border-radius-sm)] [--background:transparent] [--border:1px_solid_var(--nve-ref-border-color)]"
                data-testid="timeline-collapse-expand-all"
                onClick={onCollapseExpandAll}
                type="button"
            >
                <nve-icon
                    name="caret"
                    direction={collapseExpandAllDirection}
                    size="sm"
                    aria-hidden="true"
                ></nve-icon>
                {collapseExpandAllLabel}
            </nve-button>
            <TimelineErrorNavigation errorNavigation={errorNavigation} />
        </div>
    )
})

function getAllCollapsibleIDs(items) {
    const ids = []
    for (const item of items) {
        if (item.children && item.children.length > 0) {
            ids.push(item.id)
            ids.push(...getAllCollapsibleIDs(item.children))
        }
    }
    return ids
}

// Format function arguments in Starlark syntax
const formatStarlarkArgs = (args, kwargs, maxLength = 80) => {
    // Increased default length
    const parts = []

    // Add positional arguments
    if (args && Array.isArray(args)) {
        args.forEach((arg) => {
            if (typeof arg === 'string') {
                parts.push(`"${arg}"`)
            } else if (typeof arg === 'number') {
                parts.push(arg.toString())
            } else if (typeof arg === 'boolean') {
                parts.push(arg ? 'True' : 'False')
            } else if (arg === null || arg === undefined) {
                parts.push('None')
            } else {
                parts.push(JSON.stringify(arg))
            }
        })
    }

    // Add keyword arguments
    if (kwargs && typeof kwargs === 'object') {
        Object.entries(kwargs).forEach(([key, value]) => {
            let valueStr
            if (typeof value === 'string') {
                valueStr = `"${value}"`
            } else if (typeof value === 'number') {
                valueStr = value.toString()
            } else if (typeof value === 'boolean') {
                valueStr = value ? 'True' : 'False'
            } else if (value === null || value === undefined) {
                valueStr = 'None'
            } else {
                valueStr = JSON.stringify(value)
            }
            parts.push(`${key}=${valueStr}`)
        })
    }

    let result = parts.join(', ')

    // Truncate if too long
    if (result.length > maxLength) {
        // Try to truncate at a reasonable boundary (comma + space)
        const truncated = result.substring(0, maxLength - 3)
        const lastComma = truncated.lastIndexOf(', ')
        if (lastComma > maxLength * 0.6) {
            // If we can cut at a comma and keep most of the content
            result = `${result.substring(0, lastComma)}, ...`
        } else {
            result = `${truncated}...`
        }
    }

    return result
}

// Format function name with Starlark syntax
const formatFunctionDisplay = (item, maxLength = 40) => {
    if (item.type !== 'Function') {
        return item.name
    }

    const functionName = item.name
    const argsStr = formatStarlarkArgs(
        item.args,
        item.kwargs,
        maxLength - functionName.length - 2
    ) // -2 for parentheses

    return `${functionName}(${argsStr})`
}

// Format full function call for hover/details
const formatFullFunctionCall = (item) => {
    if (item.type !== 'Function') {
        return item.name
    }

    const functionName = item.name
    const argsStr = formatStarlarkArgs(item.args, item.kwargs, 500) // Very long limit - let CSS handle truncation

    return `${functionName}(${argsStr})`
}

const cleanExecuteOpCommand = (command) => {
    // Handle undefined or null command
    if (!command) {
        return 'execute_op (no command)'
    }
    let cleanCommand = ''
    // Split command into multiple statements separated by ;
    const statements = command.split(';')
    for (const statement of statements) {
        if (statement.trim().startsWith('export')) {
            continue
        }
        if (statement.trim().startsWith('set')) {
            continue
        }
        if (statement.trim() === '') {
            continue
        }
        if (statement.includes('wfrun exec')) {
            // Remove everything before /opt/bin/wfrun
            cleanCommand += `wfrun exec:${statement.split('wfrun exec')[1]}`
            continue
        }
        cleanCommand += `${statement};`
    }
    return cleanCommand
}

// Custom cell renderers configuration
// To add a new custom renderer:
// 1. Add a new key to this object
// 2. Define a 'matches' function that returns true for items that should use this renderer
// 3. Provide custom style with bg, border, and text colors
// 4. Optionally add icon and/or badge text
const customCellRenderers = {
    // patterns.sequence generates a function named "handler" whose first
    // argument contains the sequence and current state.
    pattern_handler: {
        matches: function matchesPatternHandler(item) {
            return getPatternHandlerContext(item) !== null
        },
        style: {
            bg: '#8B5CF6',
            border: '#7C3AED',
            text: '#FFFFFF',
        },
        icon: null,
        badge: {
            text: 'STATE',
            color: '#7C3AED',
        },
        getDisplayName: function getPatternHandlerDisplayName(item) {
            const context = getPatternHandlerContext(item)
            return `${context.scenario} · ${context.state}`
        },
        getFullName: function getPatternHandlerFullName(item) {
            const context = getPatternHandlerContext(item)
            return `handler(scenario=${JSON.stringify(context.scenario)}, state=${JSON.stringify(context.state)})`
        },
        getDetailsTitle: function getPatternHandlerDetailsTitle(item) {
            const context = getPatternHandlerContext(item)
            return `${context.scenario} · ${context.state}`
        },
    },
    // Shoreline runbook functions (execute_runbook and runbooks.*) - only the function itself, not activities
    execute_runbook: {
        matches: (item) => {
            // Match Function type with execute_runbook name or runbooks.* prefix
            const isFunctionType =
                item.type === 'Function' ||
                item.type === 'FunctionOngoing' ||
                item.type === 'FunctionEnded' ||
                item.type === 'FunctionError'
            return (
                isFunctionType &&
                item.name &&
                (item.name.includes('execute_runbook') ||
                    item.name.startsWith('runbooks.'))
            )
        },
        getStyle: (item) => {
            // Check if RUNBOOK_RESULT is not PASS
            const runbookResult = item.returnValue?.params?.RUNBOOK_RESULT
            const isFailure = runbookResult && runbookResult !== 'PASS'

            if (isFailure) {
                return {
                    bg: '#7F1D1D', // Dark red background (red-900)
                    border: '#991B1B', // Darker red border (red-800)
                    text: '#FFFFFF', // White text for contrast
                }
            }

            // Default: dark blue for success/unknown
            return {
                bg: '#1E40AF', // Dark blue background
                border: '#1E3A8A', // Darker blue border
                text: '#FFFFFF', // White text for contrast
            }
        },
        icon: null, // No icon
        badge: null, // No badge
        getDisplayName: (item) => {
            // Handle different types of runbook functions
            let runbookName
            if (item.name && item.name.startsWith('runbooks.')) {
                // For runbooks.* functions, use the function name itself
                runbookName = item.name
            } else {
                // For execute_runbook, extract the runbook name from first argument
                runbookName = item.args?.[0] || 'Runbook'
            }

            // The parameters are in kwargs.args (or sometimes kwargs["args"] with quotes)
            let argsObj = {}

            if (item.kwargs) {
                // Check for args with different key formats (sometimes the key has quotes)
                const kwargsArgs =
                    item.kwargs.args ||
                    item.kwargs['"args"'] ||
                    item.kwargs["'args'"]

                if (kwargsArgs) {
                    // If it's a string, try to parse it as JSON
                    if (typeof kwargsArgs === 'string') {
                        try {
                            argsObj = JSON.parse(kwargsArgs)
                        } catch (e) {
                            // If parsing fails, show error
                            return `${runbookName}(error parsing args)`
                        }
                    } else if (
                        typeof kwargsArgs === 'object' &&
                        kwargsArgs !== null
                    ) {
                        // It's already an object, use it directly
                        argsObj = kwargsArgs
                    }
                }
            }

            // Format the parameters
            const paramStrings = []
            for (const [key, value] of Object.entries(argsObj)) {
                // Format value - add quotes for strings
                const formattedValue =
                    typeof value === 'string' ? `"${value}"` : value
                paramStrings.push(`${key}=${formattedValue}`)
            }

            // Create the display name
            if (paramStrings.length === 0) {
                return runbookName // No parameters
            }
            return `${runbookName}(${paramStrings.join(', ')})`
        },
    },
    // Shoreline execute_op - command execution operations
    execute_op: {
        matches: (item) => {
            // Match Activity or ActivityFailed type with execute_op name
            const ret =
                (item.type === 'Activity' || item.type === 'ActivityFailed') &&
                item.activityType &&
                (item.activityType.includes('shoreline/execute_op') ||
                    item.activityType.includes('shoreline/check_op_status'))
            return ret
        },
        getStyle: (item) => {
            // Check if the command execution was successful
            const result = item.result
            const output = result?.output
            const errorStyle = {
                bg: '#DC2626', // Red background (red-600)
                border: '#B91C1C', // Darker red border (red-700)
                text: '#FFFFFF', // White text for contrast
            }
            if (item.type === 'ActivityFailed') {
                return errorStyle
            }
            if (output && output.linux_cmd && output.linux_cmd.length > 0) {
                const cmdResult = output.linux_cmd[0]
                // eslint-disable-next-line eqeqeq
                const isSuccess = cmdResult.exit_status == 0

                if (isSuccess) {
                    return {
                        bg: '#0891B2', // Teal background (cyan-600)
                        border: '#0E7490', // Darker teal border (cyan-700)
                        text: '#FFFFFF', // White text for contrast
                    }
                } else {
                    return errorStyle
                }
            }

            // Default: gray for unknown status
            return {
                bg: '#6B7280', // Gray background (gray-500)
                border: '#4B5563', // Darker gray border (gray-600)
                text: '#FFFFFF', // White text for contrast
            }
        },
        icon: null,
        badge: null,
        getDisplayName: (item) => {
            // Extract command information from the result
            const output = item.result?.output
            const isBackgrounded = item.result?.poll_ctx
            if (isBackgrounded) {
                const opStatement =
                    item.startEvent?.details?.args?.[0]?.op_statement
                if (opStatement) {
                    return `⏳ ${cleanExecuteOpCommand(opStatement)}`
                }
                return '⏳ execute_op (backgrounded - no command info)'
            }
            if (output && output.linux_cmd && output.linux_cmd.length > 0) {
                const cmdResult = output.linux_cmd[0]
                const command = cmdResult.cmd || 'Unknown Command'

                // Extract host information if available
                let hostInfo = ''
                if (output.resources && output.resources.length > 0) {
                    const resource = output.resources[0]
                    const hostname = resource.tags?.find((tag) => {
                        return tag.key === 'HOSTNAME'
                    })?.value
                    if (hostname) {
                        hostInfo = ` on ${hostname}`
                    }
                }

                // Show exit status (without symbols)
                const exitStatus = cmdResult.exit_status
                const statusText = exitStatus === 0 ? '' : ` (${exitStatus})`

                return `${cleanExecuteOpCommand(command)}${hostInfo}${statusText}`
            }
            if (item.type === 'ActivityFailed') {
                // Safely access nested properties
                const opStatement =
                    item.startEvent?.details?.args?.[0]?.op_statement
                if (opStatement) {
                    return cleanExecuteOpCommand(opStatement)
                }
                return 'execute_op (failed - no command info)'
            }

            // Fallback if no command info available
            return 'execute_op (no command info)'
        },
    },
    // SSH/Bash command execution operations (includes wfrun detection)
    ssh_bash: {
        matches: (item) => {
            // Match Activity or ActivityFailed type with ssh/bash activityType
            return (
                (item.type === 'Activity' || item.type === 'ActivityFailed') &&
                item.activityType === 'ssh/bash'
            )
        },
        getStyle: (item) => {
            const result = item.result
            const isWfrun = item.args?.[0]?.script?.includes('wfrun')

            const errorStyle = {
                bg: isWfrun ? '#991B1B' : '#DC2626', // Darker red for wfrun
                border: isWfrun ? '#7F1D1D' : '#B91C1C',
                text: '#FFFFFF',
            }

            if (item.type === 'ActivityFailed') {
                return errorStyle
            }

            if (result && typeof result.exit_code === 'number') {
                const isSuccess = result.exit_code === 0

                if (isSuccess) {
                    return {
                        bg: isWfrun ? '#0891B2' : '#059669', // Cyan for wfrun, green for bash
                        border: isWfrun ? '#0E7490' : '#047857',
                        text: '#FFFFFF',
                    }
                } else {
                    return errorStyle
                }
            }

            return {
                bg: isWfrun ? '#475569' : '#6B7280', // Slate for wfrun, gray for bash
                border: isWfrun ? '#334155' : '#4B5563',
                text: '#FFFFFF',
            }
        },
        icon: null,
        badge: (item) => {
            const isWfrun = item.args?.[0]?.script?.includes('wfrun')
            return isWfrun ? { text: 'WFRUN', color: '#0EA5E9' } : null
        },
        getDisplayName: (item) => {
            const args = item.args?.[0]
            const result = item.result

            if (args) {
                const host = args.host || 'unknown-host'
                const script = args.script || 'unknown-command'
                const isWfrun = script.includes('wfrun')

                let displayCommand = script

                // Extract wfrun command cleanly
                if (isWfrun) {
                    if (script.includes('wfrun exec')) {
                        const wfrunPart = script.split('wfrun exec')[1]
                        if (wfrunPart) {
                            displayCommand = `wfrun exec ${wfrunPart
                                .trim()
                                .split('\n')[0]
                                .trim()}`
                        }
                    } else if (script.includes('/opt/bin/wfrun')) {
                        const wfrunPart = script.split('/opt/bin/wfrun')[1]
                        if (wfrunPart) {
                            displayCommand = `wfrun${wfrunPart.trim().split('\n')[0].trim()}`
                        }
                    }
                }

                // Truncate long commands
                const maxLen = isWfrun ? 80 : 60
                if (displayCommand.length > maxLen) {
                    displayCommand = `${displayCommand.substring(0, maxLen - 3)}...`
                }

                // Show exit status if available and not successful
                let statusText = ''
                if (
                    result &&
                    typeof result.exit_code === 'number' &&
                    result.exit_code !== 0
                ) {
                    statusText = isWfrun
                        ? ` [exit: ${result.exit_code}]`
                        : ` (${result.exit_code})`
                }

                return `${displayCommand} @ ${host}${statusText}`
            }

            if (item.type === 'ActivityFailed') {
                return 'ssh/bash (failed - no command info)'
            }

            return 'ssh/bash (no command info)'
        },
    },
}

// Event type styling
const eventTypeStyles = {
    Function: {
        bg: '#8B5CF6',
        border: '#7C3AED',
        text: '#FFFFFF',
    },
    FunctionGroup: {
        bg: '#A78BFA', // purple-400 (lighter than regular function)
        border: '#8B5CF6', // purple-500
        text: '#FFFFFF',
    },
    FunctionEnded: {
        bg: '#6B7280', // gray-500
        border: '#4B5563', // gray-600
        text: '#FFFFFF',
    },
    FunctionOngoing: {
        bg: '#3B82F6', // blue-500
        border: '#2563EB', // blue-600
        text: '#FFFFFF',
    },
    FunctionError: {
        bg: '#EF4444', // red-500
        border: '#DC2626', // red-600
        text: '#FFFFFF',
    },
    Activity: {
        bg: '#10B981',
        border: '#059669',
        text: '#FFFFFF',
    },
    ActivityFailed: {
        bg: '#EF4444',
        border: '#DC2626',
        text: '#FFFFFF',
    },
    ActivityIncomplete: {
        bg: '#F59E0B',
        border: '#D97706',
        text: '#FFFFFF',
    },
    ChildWorkflow: {
        bg: '#6366F1', // indigo-500
        border: '#4F46E5', // indigo-600
        text: '#FFFFFF',
    },
    ChildWorkflowFailed: {
        bg: '#DC2626', // red-600
        border: '#B91C1C', // red-700
        text: '#FFFFFF',
    },
    ChildWorkflowIncomplete: {
        bg: '#F59E0B', // amber-500
        border: '#D97706', // amber-600
        text: '#FFFFFF',
    },
    OnFailureHandlerStarted: {
        bg: '#F59E0B', // amber-500
        border: '#D97706', // amber-600
        text: '#FFFFFF',
    },
}

// Flatten tree for virtual scrolling
const flattenTree = (items, level = 0) => {
    const flat = []
    for (const item of items) {
        const flatItem = { ...item, level }
        flat.push(flatItem)

        if (!item.collapsed && item.children.length > 0) {
            flat.push(...flattenTree(item.children, level + 1))
        }
    }
    return flat
}

// Timeline Bar Component - Integrated controls and labels
const TimelineBar = React.memo(
    ({
        item,
        timeRange,
        width,
        onToggle,
        isSelected,
        hasChildren,
        indentOffset,
    }) => {
        const { start: minTime, end: maxTime } = timeRange
        const timeSpan = maxTime - minTime

        // Handle missing timing - show as full width instead of skipping
        const timelinePadding = 5 // 5% on each side
        const hasTiming = item.startTime && timeSpan > 0
        let startPercent, durationPercent, effectiveEndTime

        if (hasTiming) {
            // Normal timing calculation
            effectiveEndTime = item.endTime || maxTime
            const usableTimelinePercent = 100 - timelinePadding * 2 // 90% usable area

            const rawStartPercent =
                ((item.startTime - minTime) / timeSpan) * usableTimelinePercent
            const rawDurationPercent =
                ((effectiveEndTime - item.startTime) / timeSpan) *
                usableTimelinePercent

            startPercent = timelinePadding + rawStartPercent
            durationPercent = rawDurationPercent

            // Safeguard against invalid duration calculations
            if (!isFinite(durationPercent) || durationPercent < 0) {
                durationPercent = Math.max(
                    0,
                    Math.min(100 - timelinePadding * 2, durationPercent)
                )
            }
        } else {
            // Missing timing - show as full width with special styling
            startPercent = timelinePadding
            durationPercent = 100 - timelinePadding * 2 // Full width within padding
            effectiveEndTime = maxTime
        }

        // Keep timeline true to life - don't artificially expand bars
        const actualWidthPixels = (durationPercent / 100) * width

        // Check for custom renderers
        let customRenderer = null
        let style = eventTypeStyles[item.type] || eventTypeStyles['Function']

        // Check each custom renderer to see if it matches
        for (const [key, renderer] of Object.entries(customCellRenderers)) {
            if (renderer.matches(item)) {
                customRenderer = renderer
                // Use getStyle if available, otherwise use static style
                style = renderer.getStyle
                    ? renderer.getStyle(item)
                    : renderer.style
                break
            }
        }

        // Get display name - use custom renderer if available, otherwise default formatting
        let displayName
        let fullName

        if (customRenderer && customRenderer.getDisplayName) {
            displayName = customRenderer.getDisplayName(item)
            fullName = customRenderer.getFullName
                ? customRenderer.getFullName(item)
                : displayName
        } else {
            // Check if this is any function type that should show arguments
            const isFunctionType =
                item.type === 'Function' ||
                item.type === 'FunctionOngoing' ||
                item.type === 'FunctionEnded' ||
                item.type === 'FunctionError'

            displayName = isFunctionType
                ? formatFunctionDisplay(item, 120) // Show even more characters for better context
                : item.name
            fullName = isFunctionType ? formatFullFunctionCall(item) : item.name
        }

        // Temporal-style approach: show true duration bar, position label separately
        // Minimum width for very small bars to ensure visibility and clickability
        const minBarWidthPixels = Math.max(actualWidthPixels, 2) // At least 2px visible
        const barWidthPercent = (minBarWidthPixels / width) * 100

        // Check if this is an instant function (zero duration)
        const effectiveDuration = effectiveEndTime - item.startTime
        const isInstantFunction =
            effectiveDuration === 0 && item.type === 'Function'

        // Simple background - true to the actual duration
        const backgroundStyle = {
            backgroundColor: style.bg,
        }

        return (
            <div
                className="relative h-9 flex items-center group"
                style={{
                    position: 'absolute',
                    top: '50%',
                    transform: 'translateY(-50%)',
                    left: 0,
                    right: 0,
                    zIndex: isSelected ? 10 : 1,
                }}
                title={`${item.type}: ${fullName}\nDuration: ${formatDuration(effectiveDuration * 1e6)}\nStart: ${formatTimestamp(new Date(item.startTime).toISOString())}\nEnd: ${formatTimestamp(new Date(effectiveEndTime).toISOString())}${!item.endTime ? (item.ongoing ? ' (ongoing)' : ' (estimated)') : ''}`}
            >
                {/* Timeline bar - full width for failures, normal for others */}
                {item.type === 'OnFailureHandlerStarted' ? (
                    // Full-width red bar for failure events
                    <div
                        className="absolute rounded-lg"
                        style={{
                            left: `${timelinePadding}%`,
                            width: `${100 - timelinePadding * 2}%`, // Full width within padding
                            top: '50%',
                            transform: 'translateY(-50%)',
                            height: '24px', // Taller for failure visibility
                            backgroundColor: style.bg, // Red color from eventTypeStyles
                            opacity: 0.25, // More opaque for failure visibility
                            zIndex: 0,
                        }}
                    />
                ) : !hasTiming ? (
                    // Missing timing - full width bar with dashed style
                    <div
                        className="absolute rounded-lg border-2 border-dashed"
                        style={{
                            left: `${timelinePadding}%`,
                            width: `${100 - timelinePadding * 2}%`, // Full width within padding
                            top: '50%',
                            transform: 'translateY(-50%)',
                            height: '20px',
                            backgroundColor: style.bg,
                            opacity: 0.1, // Very light for missing timing
                            borderColor: style.bg,
                            zIndex: 0,
                        }}
                    />
                ) : durationPercent > 0.01 ? (
                    // Normal timeline bar for timed events or ongoing functions
                    <div
                        className={`absolute rounded-lg ${item.type === 'FunctionOngoing' ? 'animate-pulse' : ''}`}
                        style={{
                            left: `${startPercent}%`,
                            width: `${durationPercent}%`,
                            top: '50%',
                            transform: 'translateY(-50%)',
                            height: '20px', // Normal height
                            backgroundColor: style.bg,
                            opacity:
                                item.type === 'FunctionOngoing' ? 0.25 : 0.15, // More visible for ongoing
                            zIndex: 0,
                            // Add a subtle gradient for ongoing functions
                            background:
                                item.type === 'FunctionOngoing'
                                    ? `linear-gradient(90deg, ${style.bg}88, ${style.bg}cc, ${style.bg}88)`
                                    : style.bg,
                        }}
                    />
                ) : null}

                {/* SVG anchor - different design for functions vs activities */}
                <div
                    className="absolute"
                    style={{
                        left: hasTiming
                            ? `${startPercent}%`
                            : `${timelinePadding + 2}%`, // Position at timeline start for missing timing
                        top: '50%',
                        transform: hasTiming
                            ? 'translate(-50%, -50%)'
                            : 'translateY(-50%)', // Don't center horizontally for missing timing
                        zIndex: 3,
                    }}
                >
                    {item.type === 'OnFailureHandlerStarted' ? (
                        // Failure anchor - warning triangle
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.2))',
                            }}
                        >
                            <polygon
                                points="8,2 14,12 2,12"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                                rx="1"
                            />
                            <polygon points="8,5 11,10 5,10" fill={style.bg} />
                            {/* Warning symbol */}
                            <line
                                x1="8"
                                y1="6"
                                x2="8"
                                y2="8.5"
                                stroke="white"
                                strokeWidth="1"
                                strokeLinecap="round"
                            />
                            <circle cx="8" cy="9.5" r="0.5" fill="white" />
                        </svg>
                    ) : item.type === 'FunctionGroup' ? (
                        // Function group anchor - stacked diamonds
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.1))',
                            }}
                        >
                            {/* Back diamond */}
                            <rect
                                x="5"
                                y="5"
                                width="6"
                                height="6"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="1.5"
                                rx="0.5"
                                transform="rotate(45 8 8)"
                                opacity="0.5"
                            />
                            {/* Front diamond */}
                            <rect
                                x="4"
                                y="4"
                                width="8"
                                height="8"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                                rx="1"
                                transform="rotate(45 8 8)"
                            />
                            <rect
                                x="6"
                                y="6"
                                width="4"
                                height="4"
                                fill={style.bg}
                                rx="0.5"
                                transform="rotate(45 8 8)"
                            />
                        </svg>
                    ) : item.type === 'Function' ||
                      item.type === 'FunctionError' ||
                      item.type === 'FunctionEnded' ||
                      item.type === 'FunctionOngoing' ? (
                        // Function anchor - diamond shape fitted to 8px radius
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.1))',
                            }}
                        >
                            <rect
                                x="4"
                                y="4"
                                width="8"
                                height="8"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                                rx="1"
                                transform="rotate(45 8 8)"
                            />
                            <rect
                                x="6"
                                y="6"
                                width="4"
                                height="4"
                                fill={style.bg}
                                rx="0.5"
                                transform="rotate(45 8 8)"
                            />
                            {/* Add a pulsing dot for ongoing functions */}
                            {item.type === 'FunctionOngoing' && (
                                <circle
                                    cx="8"
                                    cy="8"
                                    r="1.5"
                                    fill="white"
                                    className="animate-pulse"
                                />
                            )}
                        </svg>
                    ) : customRenderer &&
                      customRenderer === customCellRenderers.execute_op ? (
                        // execute_op anchor - distinctive square shape
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.15))',
                            }}
                        >
                            <rect
                                x="3"
                                y="3"
                                width="10"
                                height="10"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                                rx="1"
                            />
                            <rect
                                x="6"
                                y="6"
                                width="4"
                                height="4"
                                fill={style.bg}
                                rx="0.5"
                            />
                        </svg>
                    ) : customRenderer &&
                      customRenderer === customCellRenderers.ssh_bash ? (
                        // ssh/bash anchor - terminal/console shape
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.15))',
                            }}
                        >
                            <rect
                                x="2"
                                y="3"
                                width="12"
                                height="10"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                                rx="2"
                            />
                            <rect
                                x="4"
                                y="5"
                                width="8"
                                height="6"
                                fill={style.bg}
                                rx="1"
                            />
                            {/* Terminal cursor/prompt indicator */}
                            <rect
                                x="5"
                                y="7"
                                width="2"
                                height="1"
                                fill="white"
                            />
                            <rect
                                x="8"
                                y="9"
                                width="1"
                                height="1"
                                fill="white"
                            />
                        </svg>
                    ) : (
                        // Activity anchor - perfectly concentric circles fitted to 8px radius
                        <svg
                            width="16"
                            height="16"
                            viewBox="0 0 16 16"
                            style={{
                                filter: 'drop-shadow(0 1px 2px rgba(0, 0, 0, 0.1))',
                            }}
                        >
                            <circle
                                cx="8"
                                cy="8"
                                r="6"
                                fill="white"
                                stroke={style.bg}
                                strokeWidth="2"
                            />
                            <circle cx="8" cy="8" r="3" fill={style.bg} />
                        </svg>
                    )}
                </div>

                {/* Smart text positioning for maximum space */}
                {(() => {
                    // Calculate available space on left and right of handle/bar
                    const leftSpace = Math.max(
                        0,
                        startPercent - timelinePadding
                    )
                    const rightSpace = Math.max(
                        0,
                        100 - timelinePadding - (startPercent + durationPercent)
                    )

                    // Improved logic for text positioning:
                    const positionStyle = {}
                    let overlayOnBar = false
                    let isLeftPositioned = false

                    if (durationPercent > 60) {
                        // Very long function - put text over the timeline bar itself
                        positionStyle.left = `${startPercent + 1}%`
                        overlayOnBar = true
                    } else if (rightSpace < 25 && leftSpace > 8) {
                        // Right side getting cramped, left side has reasonable space - position text to the left
                        positionStyle.right = `${100 - startPercent + 1}%`
                        isLeftPositioned = true
                    } else if (rightSpace < 8) {
                        // Very little right space - overlay on bar even if left space is limited
                        positionStyle.left = `${startPercent + 1}%`
                        overlayOnBar = true
                    } else {
                        // Default: start text right after handle, closer to anchor
                        positionStyle.left = `${startPercent + 2}%` // Closer to handle for more space
                    }

                    return (
                        <div
                            className={`absolute flex items-center min-w-0 pointer-events-none overflow-hidden ${
                                isLeftPositioned ? 'flex-row-reverse' : ''
                            }`}
                            style={{
                                ...positionStyle,
                                top: '50%',
                                transform: 'translateY(-50%)',
                                maxWidth: overlayOnBar
                                    ? `${Math.min(durationPercent - 2, 70)}%` // Use more bar width, higher max
                                    : isLeftPositioned
                                      ? `${Math.max(Math.min(leftSpace - 1, 80), 12)}%` // Use more left space, lower min
                                      : `${Math.max(Math.min(rightSpace - 1, 80), 12)}%`, // Use more right space, lower min
                                zIndex: 4,
                                paddingLeft: overlayOnBar
                                    ? '8px'
                                    : isLeftPositioned
                                      ? '0px' // No left padding when left-positioned
                                      : `${indentOffset}px`,
                                paddingRight: isLeftPositioned
                                    ? `${indentOffset}px` // Right padding when left-positioned
                                    : '0px',
                                backgroundColor: (() => {
                                    if (overlayOnBar) {
                                        return 'rgba(255, 255, 255, 0.9)'
                                    }
                                    // Background for execute_op activities based on success/failure
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.execute_op
                                    ) {
                                        // Check if it's a failed execute_op
                                        const isFailed =
                                            item.type === 'ActivityFailed' ||
                                            (item.result?.output?.linux_cmd?.[0]
                                                ?.exit_status !== 0 &&
                                                item.result?.output
                                                    ?.linux_cmd?.[0]
                                                    ?.exit_status !== undefined)
                                        return isFailed
                                            ? 'rgba(239, 68, 68, 0.1)' // Light red for failures
                                            : 'rgba(8, 145, 178, 0.1)' // Light teal for success
                                    }
                                    // Background for ssh/bash activities based on success/failure
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.ssh_bash
                                    ) {
                                        const isWfrun =
                                            item.args?.[0]?.script?.includes(
                                                'wfrun'
                                            )
                                        const isFailed =
                                            item.type === 'ActivityFailed' ||
                                            (item.result?.exit_code !== 0 &&
                                                item.result?.exit_code !==
                                                    undefined)

                                        if (isWfrun) {
                                            return isFailed
                                                ? 'rgba(153, 27, 27, 0.1)' // Light dark red for wfrun failures
                                                : 'rgba(8, 145, 178, 0.1)' // Light cyan for wfrun success
                                        }
                                        return isFailed
                                            ? 'rgba(220, 38, 38, 0.1)' // Light red for failures
                                            : 'rgba(5, 150, 105, 0.1)' // Light green for success
                                    }
                                    // Background for execute_runbook functions
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.execute_runbook
                                    ) {
                                        // Check if runbook failed
                                        const runbookResult =
                                            item.returnValue?.params
                                                ?.RUNBOOK_RESULT
                                        const isFailure =
                                            runbookResult &&
                                            runbookResult !== 'PASS'
                                        return isFailure
                                            ? 'rgba(127, 29, 29, 0.1)' // Light dark red for failures
                                            : 'rgba(30, 64, 175, 0.1)' // Light dark blue for success
                                    }
                                    return 'transparent'
                                })(),
                                backdropFilter: overlayOnBar
                                    ? 'blur(2px)'
                                    : 'none',
                                borderRadius:
                                    overlayOnBar ||
                                    (customRenderer &&
                                        (customRenderer ===
                                            customCellRenderers.execute_op ||
                                            customRenderer ===
                                                customCellRenderers.execute_runbook ||
                                            customRenderer ===
                                                customCellRenderers.ssh_bash))
                                        ? '4px'
                                        : '0',
                                padding: overlayOnBar
                                    ? '2px 6px'
                                    : customRenderer &&
                                        (customRenderer ===
                                            customCellRenderers.execute_op ||
                                            customRenderer ===
                                                customCellRenderers.execute_runbook ||
                                            customRenderer ===
                                                customCellRenderers.ssh_bash)
                                      ? '2px 4px'
                                      : '0',
                                border: (() => {
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.execute_op &&
                                        !overlayOnBar
                                    ) {
                                        // Check if it's a failed execute_op for border color
                                        const isFailed =
                                            item.type === 'ActivityFailed' ||
                                            (item.result?.output?.linux_cmd?.[0]
                                                ?.exit_status !== 0 &&
                                                item.result?.output
                                                    ?.linux_cmd?.[0]
                                                    ?.exit_status !== undefined)
                                        return isFailed
                                            ? '1px solid rgba(239, 68, 68, 0.2)' // Light red border for failures
                                            : '1px solid rgba(8, 145, 178, 0.2)' // Light teal border for success
                                    }
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.ssh_bash &&
                                        !overlayOnBar
                                    ) {
                                        const isWfrun =
                                            item.args?.[0]?.script?.includes(
                                                'wfrun'
                                            )
                                        const isFailed =
                                            item.type === 'ActivityFailed' ||
                                            (item.result?.exit_code !== 0 &&
                                                item.result?.exit_code !==
                                                    undefined)

                                        if (isWfrun) {
                                            return isFailed
                                                ? '1px solid rgba(153, 27, 27, 0.2)' // Light dark red border for wfrun failures
                                                : '1px solid rgba(8, 145, 178, 0.2)' // Light cyan border for wfrun success
                                        }
                                        return isFailed
                                            ? '1px solid rgba(220, 38, 38, 0.2)' // Light red border for failures
                                            : '1px solid rgba(5, 150, 105, 0.2)' // Light green border for success
                                    }
                                    if (
                                        customRenderer &&
                                        customRenderer ===
                                            customCellRenderers.execute_runbook &&
                                        !overlayOnBar
                                    ) {
                                        // Check if runbook failed for border color
                                        const runbookResult =
                                            item.returnValue?.params
                                                ?.RUNBOOK_RESULT
                                        const isFailure =
                                            runbookResult &&
                                            runbookResult !== 'PASS'
                                        return isFailure
                                            ? '1px solid rgba(127, 29, 29, 0.2)' // Light dark red border for failures
                                            : '1px solid rgba(30, 64, 175, 0.2)' // Light dark blue border for success
                                    }
                                    return 'none'
                                })(),
                            }}
                        >
                            {/* Leaf node indicator - em-dash line for functions with no children */}
                            {!hasChildren && item.level > 0 && (
                                <div
                                    className="flex-shrink-0 flex items-center"
                                    style={{
                                        marginRight: isLeftPositioned
                                            ? '0'
                                            : '6px',
                                        marginLeft: isLeftPositioned
                                            ? '6px'
                                            : '0',
                                    }}
                                >
                                    <div
                                        className="bg-gray-400 dark:bg-gray-500"
                                        style={{
                                            width: '6px',
                                            height: '1px',
                                        }}
                                    />
                                </div>
                            )}

                            {/* Collapse toggle */}
                            {hasChildren && (
                                <button
                                    onClick={(e) => {
                                        e.stopPropagation()
                                        onToggle(item.id)
                                    }}
                                    className={`flex-shrink-0 w-3 h-3 flex items-center justify-center rounded-sm hover:bg-gray-100 dark:hover:bg-gray-700 pointer-events-auto transition-colors cursor-pointer ${
                                        isLeftPositioned ? 'ml-2' : 'mr-2'
                                    }`}
                                    style={{
                                        color: 'rgb(107, 114, 128)', // gray-500
                                    }}
                                >
                                    <span style={{ fontSize: '9px' }}>
                                        {item.collapsed ? '▶' : '▼'}
                                    </span>
                                </button>
                            )}

                            {/* Function name - monospace */}
                            <span
                                className={`font-mono truncate ${overlayOnBar ? 'text-gray-800 dark:text-gray-200' : 'text-gray-700 dark:text-gray-300'}`}
                                style={{
                                    fontSize: '0.75rem', // Slightly smaller for more text
                                    fontWeight: overlayOnBar ? 600 : 500, // Bolder when over bar
                                    whiteSpace: 'nowrap',
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                }}
                                title={fullName}
                            >
                                {displayName}
                            </span>

                            {/* Badge - if provided by custom renderer */}
                            {customRenderer &&
                                customRenderer.badge &&
                                (() => {
                                    const badge =
                                        typeof customRenderer.badge ===
                                        'function'
                                            ? customRenderer.badge(item)
                                            : customRenderer.badge

                                    if (badge && badge.text) {
                                        return (
                                            <span
                                                className="ml-1 px-1.5 py-0.5 text-xs font-semibold rounded flex-shrink-0"
                                                style={{
                                                    backgroundColor:
                                                        badge.color || style.bg,
                                                    color:
                                                        badge.textColor ||
                                                        '#FFFFFF',
                                                    fontSize: '0.65rem',
                                                }}
                                            >
                                                {badge.text}
                                            </span>
                                        )
                                    }
                                    return null
                                })()}
                        </div>
                    )
                })()}
            </div>
        )
    }
)

// Timeline Row Component - Pure timeline view with integrated controls
const TimelineRow = React.memo(
    ({
        item,
        timeRange,
        width,
        onToggle,
        onClick,
        isSelected,
        rowNumber,
        highlightedLineNumber,
    }) => {
        const hasChildren = item.children && item.children.length > 0
        const indentOffset = item.level * 16 // Cleaner nesting with tighter spacing

        // Check if this row is highlighted
        const isHighlighted = highlightedLineNumber === rowNumber

        const handleLineNumberClick = (e) => {
            // Allow Cmd+Click (Mac) or Ctrl+Click (Windows/Linux) to open in new tab
            if (e.metaKey || e.ctrlKey) {
                return // Let the browser handle it naturally
            }

            e.preventDefault()
            e.stopPropagation()

            // Update URL hash
            const hash = `#L${rowNumber}`
            window.history.pushState(null, '', hash)

            // Trigger hashchange event so the parent component updates
            window.dispatchEvent(new HashChangeEvent('hashchange'))
        }

        const handleRowClick = (e) => {
            // Update URL hash when clicking anywhere on the row
            const hash = `#L${rowNumber}`
            window.history.pushState(null, '', hash)

            // Trigger hashchange event so the parent component updates
            window.dispatchEvent(new HashChangeEvent('hashchange'))

            // Also trigger the detail panel open
            onClick(item)
        }

        const rowId = `row-${rowNumber}`

        return (
            <div
                data-selected={isSelected ? 'true' : 'false'}
                data-testid="timeline-row"
                id={rowId}
                onClick={handleRowClick}
                className={`timeline-row flex h-9 border-b border-gray-100 dark:border-gray-800 hover:bg-gray-50 dark:hover:bg-gray-800 transition-colors duration-150 overflow-visible cursor-pointer ${
                    isHighlighted
                        ? 'bg-blue-100 dark:bg-blue-900/30'
                        : rowNumber % 2 === 0
                          ? 'bg-white dark:bg-gray-900'
                          : 'bg-gray-50 dark:bg-gray-900'
                }`}
            >
                {/* Row number - clickable for deep linking */}
                <a
                    href={`#L${rowNumber}`}
                    onClick={handleLineNumberClick}
                    className="flex-shrink-0 w-10 flex items-center justify-center text-xs text-gray-400 dark:text-gray-600 font-mono border-r border-gray-50 dark:border-gray-800 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-blue-50 dark:hover:bg-blue-900/20 cursor-pointer no-underline transition-colors"
                    title="Click to link to this line"
                >
                    {rowNumber}
                </a>
                {/* Timeline content */}
                <div
                    className="relative flex-1 flex items-center"
                    style={{
                        width: `calc(100% - 2.5rem)`,
                        overflow: 'visible',
                    }}
                >
                    <TimelineBar
                        item={item}
                        timeRange={timeRange}
                        width={width}
                        onToggle={onToggle}
                        isSelected={isSelected}
                        hasChildren={hasChildren}
                        indentOffset={indentOffset}
                    />
                </div>
            </div>
        )
    }
)

// Time Axis Component - Full width timeline with row number column
const TimeAxis = React.memo(({ timeRange, width, tz }) => {
    const { start: minTime, end: maxTime } = timeRange
    const timeSpan = maxTime - minTime
    // Simple padding - no need to adjust for details panel
    const paddingRight = 40
    const timelineWidth = width - 40 - paddingRight // Subtract row number column width and padding

    // Determine appropriate time format based on total duration
    const durationMs = timeSpan
    const durationSec = durationMs / 1000
    const durationMin = durationSec / 60
    const durationHour = durationMin / 60
    const durationDay = durationHour / 24

    let formatLabel
    if (durationDay > 1) {
        // For multi-day workflows, show month/day and time in user timezone
        formatLabel = (time) => {
            const date = new Date(time)
            return date
                .toLocaleString(undefined, {
                    timeZone: tz,
                    month: '2-digit',
                    day: '2-digit',
                    hour: '2-digit',
                    minute: '2-digit',
                    hour12: false,
                })
                .replace(', ', ' ')
        }
    } else if (durationHour > 2) {
        // For multi-hour workflows, show time with AM/PM in user timezone
        formatLabel = (time) => {
            const date = new Date(time)
            return date.toLocaleTimeString(undefined, {
                timeZone: tz,
                hour: 'numeric',
                minute: '2-digit',
                hour12: true,
            })
        }
    } else if (durationMin > 5) {
        // For longer workflows, show hour:minute:second in user timezone
        formatLabel = (time) => {
            const date = new Date(time)
            const formatter = new Intl.DateTimeFormat('en-CA', {
                timeZone: tz,
                hour: '2-digit',
                minute: '2-digit',
                second: '2-digit',
                hour12: false,
            })
            return formatter.format(date)
        }
    } else if (durationSec > 10) {
        // For medium workflows, show minute:second with subseconds in user timezone
        formatLabel = (time) => {
            const date = new Date(time)
            const formatter = new Intl.DateTimeFormat('en-CA', {
                timeZone: tz,
                minute: '2-digit',
                second: '2-digit',
                hour12: false,
            })
            const ms = Math.floor(date.getMilliseconds() / 100)
            return `${formatter.format(date)}.${ms}`
        }
    } else {
        // For very short workflows, show full precision timestamps in user timezone
        formatLabel = (time) => {
            const date = new Date(time)
            const formatter = new Intl.DateTimeFormat('en-CA', {
                timeZone: tz,
                hour: '2-digit',
                minute: '2-digit',
                second: '2-digit',
                hour12: false,
            })
            const parts = formatter.formatToParts(date)
            const secs = parts.find((p) => p.type === 'second')?.value ?? '00'
            const ms = date.getMilliseconds().toString().padStart(3, '0')
            return `${secs}.${ms}`
        }
    }

    // Generate time markers
    const markers = []
    const numMarkers = Math.min(6, Math.max(3, Math.floor(timelineWidth / 180))) // Reduced count and increased spacing for better visibility

    for (let i = 0; i <= numMarkers; i++) {
        const time = minTime + (timeSpan * i) / numMarkers
        // Add padding to prevent first/last labels from being cut off
        const percent = 5 + (i / numMarkers) * 90 // 5% padding on each side
        markers.push({
            time,
            percent,
            label: formatLabel(time),
        })
    }

    return (
        <div className="time-axis flex h-8 shrink-0 border-b border-gray-200 dark:border-gray-700 bg-white dark:bg-gray-800">
            {/* Row number column header */}
            <div className="flex-shrink-0 w-12 border-r border-gray-100 dark:border-gray-800 flex items-center justify-center">
                <span className="text-xs text-gray-400 dark:text-gray-600">
                    #
                </span>
            </div>
            {/* Timeline header */}
            <div
                className="relative flex-1 flex items-end"
                style={{
                    paddingRight: `${paddingRight}px`,
                    paddingBottom: '2px',
                }}
            >
                {/* Time markers */}
                <div className="relative w-full h-6">
                    {markers.map((marker, i) => {
                        return (
                            <div
                                key={i}
                                className="absolute bottom-0 h-6 flex flex-col items-center"
                                style={{
                                    left: `${marker.percent}%`,
                                    transform: (() => {
                                        // Adjust transform for edge markers to prevent cutoff
                                        if (i === 0) return 'translateX(0%)' // First marker: left-align
                                        if (i === markers.length - 1)
                                            return 'translateX(-100%)' // Last marker: right-align
                                        return 'translateX(-50%)' // Middle markers: center-align
                                    })(),
                                }}
                            >
                                <div
                                    className="text-xs text-gray-500 dark:text-gray-400 mb-1 font-mono"
                                    style={{
                                        whiteSpace: 'nowrap',
                                        minWidth: 'max-content',
                                    }}
                                >
                                    {marker.label}
                                </div>
                                <div className="w-px h-2 bg-gray-300 dark:bg-gray-600" />
                            </div>
                        )
                    })}
                </div>
            </div>
        </div>
    )
})

// Virtual Timeline Component
const VirtualTimeline = React.forwardRef(
    (
        {
            items,
            timeRange,
            onItemClick,
            onToggle,
            selectedItem,
            highlightedLineNumber,
        },
        ref
    ) => {
        const containerRef = useRef(null)
        const [containerHeight, setContainerHeight] = useState(600)
        const [containerWidth, setContainerWidth] = useState(800)
        const [scrollTop, setScrollTop] = useState(0)

        const ROW_HEIGHT = 36 // 9 * 4px = 36px to match h-9
        const BUFFER_SIZE = 10

        const filteredItems = useMemo(() => {
            return flattenTree(items)
        }, [items])

        useImperativeHandle(ref, () => {
            function scrollToIndex(actualIndex, behavior = 'smooth') {
                if (
                    !containerRef.current ||
                    actualIndex < 0 ||
                    actualIndex >= filteredItems.length
                ) {
                    return
                }

                const currentStart = Math.max(
                    0,
                    Math.floor(containerRef.current.scrollTop / ROW_HEIGHT)
                )
                const currentEnd = Math.min(
                    currentStart +
                        Math.ceil(
                            containerRef.current.clientHeight / ROW_HEIGHT
                        ),
                    filteredItems.length
                )

                if (actualIndex >= currentStart && actualIndex < currentEnd) {
                    return
                }

                const targetScrollTop = Math.max(
                    0,
                    actualIndex * ROW_HEIGHT -
                        containerRef.current.clientHeight / 2
                )

                containerRef.current.scrollTo({
                    top: targetScrollTop,
                    behavior,
                })
            }

            return {
                scrollToLine(lineNumber) {
                    const actualIndex = filteredItems.findIndex((item) => {
                        return item.originalIndex === lineNumber
                    })
                    scrollToIndex(actualIndex)
                },
                scrollToItem(itemId, behavior) {
                    const actualIndex = filteredItems.findIndex((item) => {
                        return item.id === itemId
                    })
                    scrollToIndex(actualIndex, behavior)
                },
            }
        }, [filteredItems])

        useEffect(() => {
            const handleScroll = () => {
                if (containerRef.current) {
                    setScrollTop(containerRef.current.scrollTop)
                }
            }
            const container = containerRef.current
            container?.addEventListener('scroll', handleScroll)

            return () => {
                container?.removeEventListener('scroll', handleScroll)
            }
        }, [])

        useEffect(() => {
            const container = containerRef.current
            if (!container) return

            function updateDimensions() {
                setContainerHeight(container.clientHeight)
                setContainerWidth(container.clientWidth)
            }

            updateDimensions()
            const observer = new ResizeObserver(updateDimensions)
            observer.observe(container)

            return () => {
                observer.disconnect()
            }
        }, [])

        const visibleStart = Math.floor(scrollTop / ROW_HEIGHT)
        const visibleEnd = Math.min(
            visibleStart +
                Math.ceil(containerHeight / ROW_HEIGHT) +
                BUFFER_SIZE,
            filteredItems.length
        )
        const visibleRange = { start: visibleStart, end: visibleEnd }
        const visibleItems = filteredItems.slice(
            visibleRange.start,
            visibleRange.end
        )
        // Ensure we don't create extra height for empty rows
        const totalHeight = Math.max(0, filteredItems.length * ROW_HEIGHT)
        const offsetY = visibleRange.start * ROW_HEIGHT

        return (
            <div className="flex flex-col h-full overflow-hidden">
                <TimeAxis
                    timeRange={timeRange}
                    width={containerWidth}
                    tz={getUserTimezone()}
                />

                <div
                    ref={containerRef}
                    className="flex-1 overflow-y-auto bg-gray-50 dark:bg-gray-900 relative"
                >
                    <div
                        style={{
                            height: totalHeight,
                            position: 'relative',
                            width: '100%',
                        }}
                    >
                        <div
                            style={{
                                transform: `translateY(${offsetY}px)`,
                            }}
                        >
                            {visibleItems.map((item, index) => {
                                return (
                                    <div
                                        key={`${item.id}-${visibleRange.start + index}`}
                                        style={{
                                            height: ROW_HEIGHT,
                                            width: '100%',
                                            overflow: 'visible',
                                        }}
                                    >
                                        <TimelineRow
                                            item={item}
                                            timeRange={timeRange}
                                            width={containerWidth}
                                            onToggle={onToggle}
                                            onClick={onItemClick}
                                            isSelected={
                                                selectedItem?.id === item.id
                                            }
                                            rowNumber={
                                                item.originalIndex ||
                                                visibleRange.start + index + 1
                                            }
                                            highlightedLineNumber={
                                                highlightedLineNumber
                                            }
                                        />
                                    </div>
                                )
                            })}
                        </div>
                    </div>
                </div>
            </div>
        )
    }
)

// Event Details Panel
const EventDetailsPanel = React.memo(({ item, onClose }) => {
    if (!item) return null

    // Check for custom renderer
    let customRenderer = null
    for (const [key, renderer] of Object.entries(customCellRenderers)) {
        if (renderer.matches(item)) {
            customRenderer = renderer
            break
        }
    }

    // Use dynamic getStyle if available, otherwise use static style
    const style = customRenderer
        ? customRenderer.getStyle
            ? customRenderer.getStyle(item)
            : customRenderer.style
        : eventTypeStyles[item.type] || eventTypeStyles['Function']
    const patternHandlerContext = getPatternHandlerContext(item)
    const patternHandlerMetadata = patternHandlerContext
        ? Object.fromEntries(
              Object.entries(patternHandlerContext.metadata).filter(
                  ([, value]) => {
                      return (
                          value !== '' && value !== null && value !== undefined
                      )
                  }
              )
          )
        : {}

    const renderJsonValue = (value, key = '') => {
        if (value === null || value === undefined) {
            return <span className="text-gray-500 italic">null</span>
        }

        if (typeof value === 'string') {
            // Try to parse as JSON first - if it's a stringified object, render it properly
            try {
                const parsed = JSON.parse(value)
                // If it parsed successfully and is an object/array, render it as such
                if (typeof parsed === 'object' && parsed !== null) {
                    return renderJsonValue(parsed, key)
                }
            } catch (e) {
                // Not valid JSON, treat as regular string
            }

            return (
                <span className="text-green-600 dark:text-green-400">
                    "{value}"
                </span>
            )
        }

        if (typeof value === 'number') {
            return (
                <span className="text-blue-600 dark:text-blue-400">
                    {value}
                </span>
            )
        }

        if (typeof value === 'boolean') {
            return (
                <span className="text-purple-600 dark:text-purple-400">
                    {value.toString()}
                </span>
            )
        }

        if (Array.isArray(value)) {
            return (
                <div className="ml-4">
                    <span className="text-gray-600 dark:text-gray-400">[</span>
                    {value.map((item, index) => {
                        return (
                            <div key={index} className="ml-4">
                                <span className="text-gray-500 mr-2">
                                    {index}:
                                </span>
                                {renderJsonValue(item)}
                                {index < value.length - 1 && (
                                    <span className="text-gray-600 dark:text-gray-400">
                                        ,
                                    </span>
                                )}
                            </div>
                        )
                    })}
                    <span className="text-gray-600 dark:text-gray-400">]</span>
                </div>
            )
        }

        if (typeof value === 'object') {
            return (
                <div className="ml-4">
                    <span className="text-gray-600 dark:text-gray-400">
                        {'{'}
                    </span>
                    {Object.entries(value).map(([k, v], index, arr) => {
                        return (
                            <div key={k} className="ml-4">
                                <span className="text-red-600 dark:text-red-400">
                                    "{k}"
                                </span>
                                <span className="text-gray-600 dark:text-gray-400">
                                    :{' '}
                                </span>
                                {renderJsonValue(v, k)}
                                {index < arr.length - 1 && (
                                    <span className="text-gray-600 dark:text-gray-400">
                                        ,
                                    </span>
                                )}
                            </div>
                        )
                    })}
                    <span className="text-gray-600 dark:text-gray-400">
                        {'}'}
                    </span>
                </div>
            )
        }

        return <span>{String(value)}</span>
    }

    return (
        <aside
            aria-label="Timeline item details"
            className="h-full w-full max-w-full min-w-0 overflow-y-auto overflow-x-hidden border-l border-gray-200 bg-white dark:border-gray-700 dark:bg-gray-800"
            data-testid="timeline-item-details"
        >
            {/* Header */}
            <div className="sticky top-0 z-10 flex h-8 shrink-0 items-center border-b border-gray-200 bg-white px-3 py-1 dark:border-gray-700 dark:bg-gray-800">
                <div className="flex w-full min-w-0 items-center justify-between gap-2">
                    <div className="flex min-w-0 flex-1 items-center gap-2">
                        <div
                            className="w-2 h-2 shrink-0 rounded-sm"
                            style={{ backgroundColor: style.bg }}
                        />
                        {customRenderer && customRenderer.icon && (
                            <span
                                className="shrink-0"
                                title={customRenderer.badge || ''}
                            >
                                {customRenderer.icon}
                            </span>
                        )}
                        <h3
                            nve-text="body sm semibold"
                            className="min-w-0 flex-1 truncate"
                            title={`${item.type}: ${item.name}`}
                        >
                            <span nve-text="muted regular">{item.type}: </span>
                            {customRenderer?.getDetailsTitle
                                ? customRenderer.getDetailsTitle(item)
                                : item.name}
                        </h3>
                        {customRenderer &&
                            customRenderer.badge &&
                            (() => {
                                const badge =
                                    typeof customRenderer.badge === 'function'
                                        ? customRenderer.badge(item)
                                        : customRenderer.badge

                                if (badge && badge.text) {
                                    return (
                                        <span
                                            className="ml-2 px-2 py-1 text-xs font-semibold rounded"
                                            style={{
                                                backgroundColor:
                                                    badge.color || '#6B7280',
                                                color:
                                                    badge.textColor ||
                                                    '#FFFFFF',
                                            }}
                                        >
                                            {badge.text}
                                        </span>
                                    )
                                } else if (typeof badge === 'string') {
                                    // Fallback for simple string badges
                                    return (
                                        <span className="ml-2 px-density-sm px-density-0.5 text-xs font-medium rounded bg-gray-100 dark:bg-gray-700 text-gray-700 dark:text-gray-300">
                                            {badge}
                                        </span>
                                    )
                                }
                                return null
                            })()}
                    </div>
                    <nve-icon-button
                        aria-label="Close timeline item details"
                        className="shrink-0"
                        container="flat"
                        size="sm"
                        icon-name="cancel"
                        onClick={onClose}
                        type="button"
                    ></nve-icon-button>
                </div>
            </div>

            {/* Content */}
            <div className="min-w-0 break-words p-3 space-y-3">
                {/* Timing Information */}
                <div className="bg-gray-50 dark:bg-gray-900 rounded-lg p-4">
                    <h4
                        nve-text="body semibold"
                        className="font-semibold text-gray-900 dark:text-gray-100 mb-3"
                    >
                        Timing Information
                    </h4>
                    <div className="grid grid-cols-2 gap-4 text-xs">
                        {(() => {
                            const isInProgress = item.ongoing || item.incomplete
                            const completionLabel = isInProgress
                                ? 'Status:'
                                : 'Completed:'
                            const completionValue = isInProgress ? (
                                <span className="text-blue-600 dark:text-blue-400">
                                    Running
                                </span>
                            ) : (
                                formatTimestamp(
                                    item.displayEndTime || item.endTime
                                )
                            )
                            const durationLabel = isInProgress
                                ? 'Elapsed:'
                                : 'Duration:'
                            const durationSuffix = isInProgress ? (
                                <span className="text-blue-600 dark:text-blue-400">
                                    {' '}
                                    (and counting)
                                </span>
                            ) : null

                            return (
                                <>
                                    <div>
                                        <span className="font-medium text-gray-700 dark:text-gray-300">
                                            Started:
                                        </span>
                                        <div className="text-gray-600 dark:text-gray-400 font-mono">
                                            {formatTimestamp(item.startTime)}
                                        </div>
                                    </div>
                                    <div>
                                        <span className="font-medium text-gray-700 dark:text-gray-300">
                                            {completionLabel}
                                        </span>
                                        <div className="text-gray-600 dark:text-gray-400 font-mono">
                                            {completionValue}
                                        </div>
                                    </div>
                                    <div className="col-span-2">
                                        <span className="font-medium text-gray-700 dark:text-gray-300">
                                            {durationLabel}
                                        </span>
                                        <div className="text-gray-600 dark:text-gray-400 font-mono">
                                            {formatDuration(
                                                item.duration * 1000000
                                            )}
                                            {durationSuffix}
                                        </div>
                                    </div>
                                </>
                            )
                        })()}
                        <div className="col-span-2">
                            <span className="font-medium text-gray-700 dark:text-gray-300">
                                Timeline Index:
                            </span>
                            <div className="text-gray-600 dark:text-gray-400 font-mono">
                                {item.originalIndex
                                    ? `#${item.originalIndex}`
                                    : 'N/A'}
                            </div>
                        </div>
                    </div>

                    {(item.error || item.endEvent?.timing?.failure_details) && (
                        <div className="mt-density-lg p-3 bg-red-50 dark:bg-red-900/20 rounded-md">
                            <h5
                                nve-text="body semibold"
                                className="font-medium text-red-800 dark:text-red-200 mb-2"
                            >
                                Error Details
                            </h5>
                            <div className="text-xs font-mono text-red-700 dark:text-red-300">
                                {renderJsonValue(
                                    item.error ||
                                        item.endEvent?.timing?.failure_details
                                )}
                            </div>
                        </div>
                    )}
                </div>

                {/* Function-specific details */}
                {(item.type === 'Function' ||
                    item.type === 'FunctionOngoing' ||
                    item.type === 'FunctionEnded' ||
                    item.type === 'FunctionError') && (
                    <div className="space-y-4">
                        {patternHandlerContext && (
                            <div className="bg-purple-50 dark:bg-purple-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-purple-900 dark:text-purple-100 mb-3"
                                >
                                    Sequence State
                                </h4>
                                <div className="grid grid-cols-2 gap-4 text-xs">
                                    <div>
                                        <span className="font-medium text-purple-800 dark:text-purple-200">
                                            Sequence
                                        </span>
                                        <div className="font-mono text-purple-700 dark:text-purple-300">
                                            {patternHandlerContext.scenario}
                                        </div>
                                    </div>
                                    <div>
                                        <span className="font-medium text-purple-800 dark:text-purple-200">
                                            State
                                        </span>
                                        <div className="font-mono text-purple-700 dark:text-purple-300">
                                            {String(
                                                patternHandlerContext.state
                                            )}
                                        </div>
                                    </div>
                                </div>
                                {Object.keys(patternHandlerMetadata).length >
                                    0 && (
                                    <div className="mt-4">
                                        <div className="text-xs font-medium uppercase tracking-wide text-purple-700 dark:text-purple-300 mb-2">
                                            Metadata
                                        </div>
                                        <div className="text-xs font-mono text-purple-800 dark:text-purple-200">
                                            {renderJsonValue(
                                                patternHandlerMetadata
                                            )}
                                        </div>
                                    </div>
                                )}
                            </div>
                        )}
                        {item.args && (
                            <div className="bg-blue-50 dark:bg-blue-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-blue-900 dark:text-blue-100 mb-2"
                                >
                                    Arguments
                                </h4>
                                <div className="text-xs font-mono text-blue-800 dark:text-blue-200">
                                    {renderJsonValue(item.args)}
                                </div>
                            </div>
                        )}

                        {item.kwargs && Object.keys(item.kwargs).length > 0 && (
                            <div className="bg-green-50 dark:bg-green-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-green-900 dark:text-green-100 mb-2"
                                >
                                    Keyword Arguments
                                </h4>
                                <div className="text-xs font-mono text-green-800 dark:text-green-200">
                                    {(() => {
                                        // Special handling for execute_runbook to show parameters directly
                                        if (
                                            item.name &&
                                            item.name.includes(
                                                'execute_runbook'
                                            ) &&
                                            item.kwargs &&
                                            item.kwargs.args
                                        ) {
                                            // Extract the actual parameters from kwargs.args
                                            let argsToDisplay = item.kwargs.args

                                            // If args is a string, try to parse it as JSON
                                            if (
                                                typeof argsToDisplay ===
                                                'string'
                                            ) {
                                                try {
                                                    argsToDisplay =
                                                        JSON.parse(
                                                            argsToDisplay
                                                        )
                                                } catch (e) {
                                                    // If parsing fails, show error message
                                                    return (
                                                        <span className="text-red-600">
                                                            Error parsing
                                                            arguments
                                                        </span>
                                                    )
                                                }
                                            }

                                            // Show a cleaner title and the parameters
                                            return (
                                                <div>
                                                    <div className="mb-2 text-xs text-gray-600 dark:text-gray-400">
                                                        Runbook Parameters:
                                                    </div>
                                                    {renderJsonValue(
                                                        argsToDisplay
                                                    )}
                                                </div>
                                            )
                                        }

                                        // Default: show kwargs as-is
                                        return renderJsonValue(item.kwargs)
                                    })()}
                                </div>
                            </div>
                        )}

                        {item.returnValue && (
                            <div className="bg-indigo-50 dark:bg-indigo-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-indigo-900 dark:text-indigo-100 mb-2"
                                >
                                    Return Value
                                </h4>
                                <div className="text-xs font-mono text-indigo-800 dark:text-indigo-200">
                                    {renderJsonValue(item.returnValue)}
                                </div>
                            </div>
                        )}

                        {item.position && (
                            <div className="bg-purple-50 dark:bg-purple-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-purple-900 dark:text-purple-100 mb-2"
                                >
                                    Source Position
                                </h4>
                                <div className="text-xs font-mono text-purple-800 dark:text-purple-200">
                                    {item.position}
                                </div>
                            </div>
                        )}
                    </div>
                )}

                {/* Activity-specific details */}
                {item.type.startsWith('Activity') && (
                    <div className="space-y-4">
                        {item.activityType && (
                            <div className="bg-blue-50 dark:bg-blue-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-blue-900 dark:text-blue-100 mb-2"
                                >
                                    Activity Type
                                </h4>
                                <div className="text-xs font-mono text-blue-800 dark:text-blue-200">
                                    {item.activityType}
                                </div>
                            </div>
                        )}

                        {item.args && (
                            <div className="bg-purple-50 dark:bg-purple-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-purple-900 dark:text-purple-100 mb-2"
                                >
                                    Arguments
                                </h4>
                                <div className="text-xs font-mono text-purple-800 dark:text-purple-200">
                                    {renderJsonValue(item.args)}
                                </div>
                            </div>
                        )}

                        {item.input && (
                            <div className="bg-green-50 dark:bg-green-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-green-900 dark:text-green-100 mb-2"
                                >
                                    Input
                                </h4>
                                <div className="text-xs font-mono text-green-800 dark:text-green-200">
                                    {renderJsonValue(item.input)}
                                </div>
                            </div>
                        )}

                        {item.result && (
                            <div className="bg-indigo-50 dark:bg-indigo-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-indigo-900 dark:text-indigo-100 mb-2"
                                >
                                    Result
                                </h4>
                                <div className="text-xs font-mono text-indigo-800 dark:text-indigo-200">
                                    {renderJsonValue(item.result)}
                                </div>
                            </div>
                        )}
                    </div>
                )}

                {(item.type === 'ChildWorkflow' ||
                    item.type === 'ChildWorkflowFailed' ||
                    item.type === 'ChildWorkflowIncomplete') && (
                    <div className="space-y-4">
                        <div className="bg-indigo-50 dark:bg-indigo-900/20 rounded-lg p-4">
                            <h4
                                nve-text="body semibold"
                                className="font-semibold text-indigo-900 dark:text-indigo-100 mb-3"
                            >
                                Child Workflow
                            </h4>
                            <div className="space-y-2 text-xs">
                                {item.workflowType && (
                                    <div>
                                        <span className="font-medium text-indigo-700 dark:text-indigo-300">
                                            Type:
                                        </span>
                                        <span className="ml-2 font-mono text-indigo-600 dark:text-indigo-400">
                                            {item.workflowType}
                                        </span>
                                    </div>
                                )}
                                {item.workflowID && (
                                    <div>
                                        <span className="font-medium text-indigo-700 dark:text-indigo-300">
                                            Workflow ID:
                                        </span>
                                        <span className="ml-2 font-mono text-indigo-600 dark:text-indigo-400 break-all">
                                            {item.workflowID}
                                        </span>
                                    </div>
                                )}
                                {item.runID && (
                                    <div>
                                        <span className="font-medium text-indigo-700 dark:text-indigo-300">
                                            Run ID:
                                        </span>
                                        <span className="ml-2 font-mono text-indigo-600 dark:text-indigo-400 break-all">
                                            {item.runID}
                                        </span>
                                    </div>
                                )}
                            </div>

                            {item.childWorkflowLink?.workflowID &&
                                item.workflowType === 'agent-workflow' && (
                                    <div className="mt-4 pt-4 border-t border-indigo-200 dark:border-indigo-800 flex flex-wrap gap-2">
                                        <a
                                            href={`/system/agents/${item.childWorkflowLink.workflowID}?run_id=${item.childWorkflowLink.runID || ''}`}
                                            target="_blank"
                                            rel="noopener noreferrer"
                                            className="inline-flex items-center px-3 py-1.5 text-xs font-medium text-white bg-purple-600 hover:bg-purple-700 rounded-md transition-colors"
                                        >
                                            View Agent Details
                                        </a>
                                    </div>
                                )}
                        </div>

                        {item.result && (
                            <div className="bg-green-50 dark:bg-green-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-green-900 dark:text-green-100 mb-2"
                                >
                                    Result
                                </h4>
                                <div className="text-xs font-mono text-green-800 dark:text-green-200">
                                    {renderJsonValue(item.result)}
                                </div>
                            </div>
                        )}

                        {item.error && (
                            <div className="bg-red-50 dark:bg-red-900/20 rounded-lg p-4">
                                <h4
                                    nve-text="body semibold"
                                    className="font-semibold text-red-900 dark:text-red-100 mb-2"
                                >
                                    Error
                                </h4>
                                <div className="text-xs font-mono text-red-800 dark:text-red-200">
                                    {item.error}
                                </div>
                            </div>
                        )}
                    </div>
                )}
            </div>
        </aside>
    )
})

// Main Timeline App Component
export function WorkflowTimelineApp({
    apiUrl: propApiUrl = null,
    analysisData: providedAnalysisData,
    embedded = false,
    headerTitle = '',
    selectedSequenceID = null,
    onSelectSequenceID = null,
    showDetails = true,
} = {}) {
    const [workflowID, setWorkflowID] = useState('')
    const [runID, setRunID] = useState('')
    const [customApiUrl, setCustomApiUrl] = useState(null)
    const [internalAnalysisData, setInternalAnalysisData] = useState(null)
    const isControlled = providedAnalysisData !== undefined
    const analysisData = isControlled
        ? providedAnalysisData
        : internalAnalysisData
    const [selectedItem, setSelectedItem] = useState(null)
    const [isLoading, setIsLoading] = useState(true)
    const [error, setError] = useState(null)
    const [searchTerm, setSearchTerm] = useState('')
    const [eventTypeFilter, setEventTypeFilter] = useState('')
    const [collapsedItems, setCollapsedItems] = useState(new Set())
    const [showUploadModal, setShowUploadModal] = useState(false)
    const [rawJsonInput, setRawJsonInput] = useState('')
    const [isUploadedData, setIsUploadedData] = useState(false)
    const [copySuccess, setCopySuccess] = useState(false)
    const [temporalUIBasePath, setTemporalUIBasePath] = useState('')
    const [grafanaBasePath, setGrafanaBasePath] = useState('')
    const [highlightedLineNumber, setHighlightedLineNumber] = useState(null)
    const [currentErrorId, setCurrentErrorId] = useState(null)
    const [pendingNavigationItemId, setPendingNavigationItemId] = useState(null)
    const timelineRef = useRef(null)
    const knownTimelineItemIDsRef = useRef(new Set())
    const lastSelectedSequenceIDRef = useRef(null)
    const lastAppliedHashRef = useRef(null)
    const onSelectSequenceIDRef = useRef(onSelectSequenceID)
    const [, setTzVersion] = useState(0)

    onSelectSequenceIDRef.current = onSelectSequenceID

    // Re-render when user changes timezone (e.g. via timezone-selector) so timestamps use new tz
    useEffect(() => {
        const onTz = () => setTzVersion((v) => v + 1)
        window.addEventListener('timezone-changed', onTz)
        return () => window.removeEventListener('timezone-changed', onTz)
    }, [])

    // Register temporal button component and get base path
    useEffect(() => {
        registerTemporalButton()

        const rootElement = document.getElementById('workflow-timeline-root')
        if (rootElement) {
            const basePath = rootElement.getAttribute(
                'data-temporal-ui-base-url'
            )
            if (basePath) {
                setTemporalUIBasePath(basePath)
            }

            const grafanaPath = rootElement.getAttribute(
                'data-grafana-base-path'
            )
            if (grafanaPath) {
                setGrafanaBasePath(grafanaPath)
            }
        }
    }, [])

    // Common Upload Modal Component
    const UploadModal = () => {
        return (
            showUploadModal && (
                <div className="bg-white dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700 p-6 animate-in slide-in-from-top duration-300 mb-6">
                    <div className="mx-auto">
                        <h3 className="text-lg font-semibold text-gray-900 dark:text-gray-100 mb-3">
                            Upload Raw JSON
                        </h3>
                        <p className="text-sm text-gray-600 dark:text-gray-400 mb-4">
                            Paste raw JSON from a production environment to
                            analyze. The JSON should contain an "events" array
                            and workflow timing information.
                        </p>

                        <div className="space-y-4">
                            <textarea
                                value={rawJsonInput}
                                onChange={(e) => {
                                    return setRawJsonInput(e.target.value)
                                }}
                                placeholder='{"events": [...], "workflow_status": "COMPLETED", ...}'
                                className="w-full h-48 p-4 border border-gray-300 dark:border-gray-600 rounded-md text-sm font-mono bg-white dark:bg-gray-900 text-gray-900 dark:text-gray-100 resize-y focus:ring-2 focus:ring-blue-500 focus:border-blue-500"
                                autoFocus
                            />

                            {error && error.includes('JSON') && (
                                <div className="p-3 bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-md">
                                    <p className="text-sm text-red-700 dark:text-red-300">
                                        <strong>JSON Error:</strong> {error}
                                    </p>
                                </div>
                            )}

                            <div className="flex items-center justify-end space-x-density-md">
                                <button
                                    onClick={handleCancelUpload}
                                    className="px-density-md py-density-sm text-sm font-medium text-gray-700 dark:text-gray-300 bg-white dark:bg-gray-700 border border-gray-300 dark:border-gray-600 rounded-md hover:bg-gray-50 dark:hover:bg-gray-600"
                                >
                                    Clear
                                </button>
                                <button
                                    onClick={handleUploadRawJson}
                                    disabled={!rawJsonInput.trim()}
                                    className="px-density-md py-density-sm text-sm font-medium text-white bg-blue-600 hover:bg-blue-700 disabled:bg-gray-400 disabled:cursor-not-allowed rounded-md"
                                >
                                    Load Timeline
                                </button>
                            </div>
                        </div>
                    </div>
                </div>
            )
        )
    }

    useEffect(() => {
        if (isControlled) return
        if (propApiUrl) {
            setCustomApiUrl(propApiUrl)
            setIsUploadedData(false)
            return
        }

        const params = new URLSearchParams(window.location.search)
        let wfID = params.get('workflow_id')
        let rID = params.get('run_id') || ''

        const rootElement = document.getElementById('workflow-timeline-root')
        const apiUrl = rootElement?.getAttribute('data-api-url') || null

        // If not in URL, check data attributes on root element
        if (!wfID && rootElement) {
            wfID = rootElement.getAttribute('data-workflow-id')
            rID = rootElement.getAttribute('data-run-id') || ''
        }

        if (!wfID && !apiUrl) {
            setError(
                'workflow_id query parameter or data attribute is missing.'
            )
            setIsLoading(false)
            return
        }
        // Reset uploaded data flag when loading from URL params
        setIsUploadedData(false)
        if (wfID) setWorkflowID(wfID)
        setRunID(rID)
        if (apiUrl) setCustomApiUrl(apiUrl)
    }, [isControlled, propApiUrl])

    // Fetch analysis data
    const fetchAnalysisData = useCallback(() => {
        if (isControlled) return
        if (!workflowID && !customApiUrl) return

        setIsLoading(true)
        setError(null)

        const dataUrl = customApiUrl
            ? customApiUrl
            : buildWorkflowAnalysisDebugURL(workflowID, runID)

        window.maestro
            .fetch(dataUrl)
            .then(readWorkflowAnalysisResponse)
            .then(validateWorkflowAnalysis)
            .then((data) => {
                setInternalAnalysisData(data)
                setError(null)
            })
            .catch((err) => {
                setError(`Failed to load workflow analysis: ${err.message}`)
                setInternalAnalysisData(null)
            })
            .finally(() => {
                setIsLoading(false)
            })
    }, [workflowID, runID, customApiUrl, isControlled])

    useEffect(() => {
        if (!isControlled && (workflowID || customApiUrl) && !isUploadedData) {
            fetchAnalysisData()
        }
    }, [
        workflowID,
        runID,
        customApiUrl,
        fetchAnalysisData,
        isControlled,
        isUploadedData,
    ])

    // Build timeline tree
    const { timelineTree, timeRange } = useMemo(() => {
        if (!analysisData?.events) {
            return {
                timelineTree: [],
                timeRange: { start: Date.now(), end: Date.now() + 1000 },
            }
        }

        const result = buildTimelineTree(
            analysisData.events,
            analysisData.workflow_start_time,
            analysisData.workflow_close_time || null // Ensure null is passed for running workflows
        )

        return {
            timelineTree: result.items,
            timeRange: result.timeRange,
        }
    }, [analysisData])
    const controlledTimelineSequenceID = useMemo(() => {
        if (selectedSequenceID === null || timelineTree.length === 0)
            return null
        const result = findItemBySequenceID(timelineTree, selectedSequenceID)
        return result?.item?.startEvent?.sequence_id ?? null
    }, [selectedSequenceID, timelineTree])

    useEffect(
        function reconcileCollapsedItems() {
            const currentIDs = new Set()
            const initiallyCollapsedIDs = new Set()
            function collectItems(items) {
                for (const item of items) {
                    currentIDs.add(item.id)
                    if (item.collapsed) initiallyCollapsedIDs.add(item.id)
                    collectItems(item.children || [])
                }
            }
            collectItems(timelineTree)
            const knownIDs = knownTimelineItemIDsRef.current
            knownTimelineItemIDsRef.current = currentIDs
            setCollapsedItems(function retainCollapsedItems(previous) {
                const next = new Set()
                for (const id of currentIDs) {
                    const wasCollapsed =
                        isControlled && knownIDs.has(id)
                            ? previous.has(id)
                            : initiallyCollapsedIDs.has(id)
                    if (wasCollapsed) next.add(id)
                }
                return next
            })
        },
        [isControlled, timelineTree]
    )

    // Apply collapsed state to tree
    const processedTree = useMemo(() => {
        const applyCollapsedState = (items) => {
            return items.map((item) => {
                return {
                    ...item,
                    collapsed: collapsedItems.has(item.id),
                    children: applyCollapsedState(item.children || []),
                }
            })
        }

        return applyCollapsedState(timelineTree)
    }, [timelineTree, collapsedItems])

    const filteredTree = useMemo(() => {
        return filterTimelineTree(processedTree, searchTerm, eventTypeFilter)
    }, [processedTree, searchTerm, eventTypeFilter])

    const allErrorTargets = useMemo(() => {
        return collectTimelineErrorTargets(timelineTree)
    }, [timelineTree])

    const visibleErrorTargets = useMemo(() => {
        return collectTimelineErrorTargets(filteredTree)
    }, [filteredTree])

    const currentErrorIndex = visibleErrorTargets.findIndex((target) => {
        return target.itemId === currentErrorId
    })
    const hasActiveFilters = Boolean(searchTerm.trim() || eventTypeFilter)

    useEffect(() => {
        if (
            currentErrorId &&
            !visibleErrorTargets.some((target) => {
                return target.itemId === currentErrorId
            })
        ) {
            setCurrentErrorId(null)
        }
    }, [currentErrorId, visibleErrorTargets])

    const navigateToTimelineTarget = useCallback(
        function navigateToTimelineTarget(target, notifySelection = false) {
            setSelectedItem(target.item)
            setHighlightedLineNumber(target.item.originalIndex)
            setCollapsedItems((previous) => {
                return expandParentItems(previous, target.parentIds)
            })
            setPendingNavigationItemId(target.itemId)
            if (
                notifySelection &&
                target.item.startEvent?.sequence_id !== undefined
            ) {
                onSelectSequenceIDRef.current?.(
                    target.item.startEvent.sequence_id
                )
            }
        },
        []
    )

    useEffect(
        function synchronizeSelectedEvent() {
            if (selectedSequenceID === null || timelineTree.length === 0) return
            const result = findItemBySequenceID(
                timelineTree,
                selectedSequenceID
            )
            if (!result) return

            if (lastSelectedSequenceIDRef.current === selectedSequenceID) {
                // Refresh details without reopening or scrolling rows the user collapsed.
                setSelectedItem(function refreshOpenDetails(current) {
                    return current ? result.item : null
                })
                return
            }
            lastSelectedSequenceIDRef.current = selectedSequenceID
            navigateToTimelineTarget({
                item: result.item,
                itemId: result.item.id,
                parentIds: result.parents,
            })
        },
        [navigateToTimelineTarget, selectedSequenceID, timelineTree]
    )

    useEffect(() => {
        if (!pendingNavigationItemId) return

        let secondFrame = null
        const firstFrame = requestAnimationFrame(() => {
            secondFrame = requestAnimationFrame(() => {
                timelineRef.current?.scrollToItem(
                    pendingNavigationItemId,
                    isControlled ? 'auto' : 'smooth'
                )
                setPendingNavigationItemId(null)
            })
        })

        return () => {
            cancelAnimationFrame(firstFrame)
            if (secondFrame !== null) cancelAnimationFrame(secondFrame)
        }
    }, [filteredTree, isControlled, pendingNavigationItemId, selectedItem])

    useEffect(
        function synchronizeHashNavigation() {
            function handleHashChange() {
                const hash = window.location.hash
                const lineNumber = parseLineNumberFromHash(hash)
                if (lineNumber === null) {
                    lastAppliedHashRef.current = hash
                    setHighlightedLineNumber(null)
                    return
                }
                const result = findItemAndParents(timelineTree, lineNumber, [])
                if (!result) return

                lastAppliedHashRef.current = hash
                navigateToTimelineTarget(
                    {
                        item: result.item,
                        itemId: result.item.id,
                        parentIds: result.parents,
                    },
                    true
                )
            }

            // Data refreshes must not replay an old hash over a newer scrubber selection.
            if (
                timelineTree.length > 0 &&
                (!isControlled ||
                    lastAppliedHashRef.current !== window.location.hash)
            ) {
                handleHashChange()
            }
            window.addEventListener('hashchange', handleHashChange)
            return function stopListeningForHashNavigation() {
                window.removeEventListener('hashchange', handleHashChange)
            }
        },
        [isControlled, navigateToTimelineTarget, timelineTree]
    )

    const handleFirstError = useCallback(
        function handleFirstError() {
            const target = visibleErrorTargets.at(0)
            if (!target) return

            setCurrentErrorId(target.itemId)
            navigateToTimelineTarget(target, true)
        },
        [navigateToTimelineTarget, visibleErrorTargets]
    )

    const handlePreviousError = useCallback(
        function handlePreviousError() {
            if (visibleErrorTargets.length === 0) return
            const targetIndex =
                currentErrorIndex === -1
                    ? visibleErrorTargets.length - 1
                    : currentErrorIndex - 1
            const target = visibleErrorTargets[targetIndex]
            if (!target) return

            setCurrentErrorId(target.itemId)
            navigateToTimelineTarget(target, true)
        },
        [currentErrorIndex, navigateToTimelineTarget, visibleErrorTargets]
    )

    const handleNextError = useCallback(
        function handleNextError() {
            if (visibleErrorTargets.length === 0) return
            const targetIndex =
                currentErrorIndex === -1 ? 0 : currentErrorIndex + 1
            const target = visibleErrorTargets[targetIndex]
            if (!target) return

            setCurrentErrorId(target.itemId)
            navigateToTimelineTarget(target, true)
        },
        [currentErrorIndex, navigateToTimelineTarget, visibleErrorTargets]
    )

    const handleLastError = useCallback(
        function handleLastError() {
            const target = visibleErrorTargets.at(-1)
            if (!target) return

            setCurrentErrorId(target.itemId)
            navigateToTimelineTarget(target, true)
        },
        [navigateToTimelineTarget, visibleErrorTargets]
    )

    const errorNavigation = useMemo(() => {
        const visibleCount = visibleErrorTargets.length
        const totalCount = allErrorTargets.length
        let statusText

        if (hasActiveFilters) {
            const position =
                currentErrorIndex >= 0 ? `${currentErrorIndex + 1} / ` : ''
            statusText = `${position}${visibleCount} visible · ${totalCount} total`
        } else if (currentErrorIndex >= 0) {
            statusText = `${currentErrorIndex + 1} / ${totalCount} errors`
        } else {
            statusText = `${totalCount} errors`
        }

        return {
            statusText,
            onFirst: handleFirstError,
            onPrevious: handlePreviousError,
            onNext: handleNextError,
            onLast: handleLastError,
            firstDisabled: visibleCount === 0 || currentErrorIndex === 0,
            previousDisabled: visibleCount === 0 || currentErrorIndex === 0,
            nextDisabled:
                visibleCount === 0 || currentErrorIndex === visibleCount - 1,
            lastDisabled:
                visibleCount === 0 || currentErrorIndex === visibleCount - 1,
        }
    }, [
        allErrorTargets.length,
        currentErrorIndex,
        handleFirstError,
        handleLastError,
        handleNextError,
        handlePreviousError,
        hasActiveFilters,
        visibleErrorTargets.length,
    ])

    // Get unique event types for filter
    const eventTypes = useMemo(() => {
        if (!timelineTree) return []
        const collectTypes = (items) => {
            const types = []
            for (const item of items) {
                types.push(item.type)
                types.push(...collectTypes(item.children || []))
            }
            return types
        }
        return [...new Set(collectTypes(timelineTree))].sort()
    }, [timelineTree])

    // Count total events in filtered tree
    const totalEventCount = useMemo(() => {
        const countEvents = (items) => {
            let count = 0
            for (const item of items) {
                count += 1
                count += countEvents(item.children || [])
            }
            return count
        }
        return countEvents(processedTree)
    }, [processedTree])
    const allCollapsibleIDs = useMemo(() => {
        return getAllCollapsibleIDs(timelineTree)
    }, [timelineTree])
    const collapsedItemCount = allCollapsibleIDs.filter(
        function isCollapsed(itemID) {
            return collapsedItems.has(itemID)
        }
    ).length
    const shouldCollapseAll = collapsedItemCount < allCollapsibleIDs.length / 2
    const collapseExpandAllLabel = shouldCollapseAll
        ? 'Collapse All'
        : 'Expand All'

    // Extract script information from timeline tree
    const scriptInfo = useMemo(() => {
        if (analysisData?.script_id && analysisData?.script_name) {
            return {
                scriptId: analysisData.script_id,
                scriptName: analysisData.script_name,
            }
        }
        const findScriptActivity = (items) => {
            for (const item of items) {
                // Check if this is a script activity
                if (
                    item.type.startsWith('Activity') &&
                    (item.activityType === 'scriptserver/get-latest-script' ||
                        item.activityType === 'scriptserver/get-script' ||
                        item.activityType ===
                            'scriptserver/select_script_version')
                ) {
                    // Extract script information from input
                    if (item.result && item.result.Script) {
                        const scriptId = item.result.Script.id
                        const scriptName = item.result.Script.name
                        if (scriptId && scriptName) {
                            return { scriptId, scriptName }
                        }
                    }
                }

                // Recursively search children
                if (item.children && item.children.length > 0) {
                    const result = findScriptActivity(item.children)
                    if (result) return result
                }
            }
            return null
        }

        return findScriptActivity(timelineTree)
        // TODO: this rule was ignored because it didn't exist when this code was written, but this code should be fixed and tested so we don't have to ignore the rule

        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [timelineTree])

    const handleItemClick = useCallback(
        function handleItemClick(item) {
            setSelectedItem(item)
            const matchingError = visibleErrorTargets.find((target) => {
                return target.itemId === item.id
            })
            setCurrentErrorId(matchingError?.itemId || null)
            if (item.startEvent?.sequence_id !== undefined) {
                onSelectSequenceIDRef.current?.(item.startEvent.sequence_id)
            }
        },
        [visibleErrorTargets]
    )

    const handleToggle = (itemId) => {
        setCollapsedItems((prev) => {
            const next = new Set(prev)
            if (next.has(itemId)) {
                next.delete(itemId)
            } else {
                next.add(itemId)
            }
            return next
        })
    }

    const handleCloseDetails = () => {
        setSelectedItem(null)
    }

    function handleCollapseExpandAll() {
        if (shouldCollapseAll) {
            setCollapsedItems(new Set(allCollapsibleIDs))
        } else {
            setCollapsedItems(new Set())
        }
    }

    const handleUploadRawJson = () => {
        try {
            const jsonData = parseUploadedWorkflowAnalysis(rawJsonInput)

            // Set uploaded data flag FIRST to prevent API calls
            setIsUploadedData(true)
            setInternalAnalysisData(jsonData)
            setShowUploadModal(false) // Close the section after successful load
            setRawJsonInput('')
            setError(null)
            setIsLoading(false) // Make sure loading state is cleared

            // Override workflow/run IDs from uploaded data (won't trigger API call now)
            setWorkflowID(jsonData.workflow_id || 'Uploaded Data')
            setRunID(jsonData.run_id || '')
        } catch (err) {
            setError(`Invalid JSON: ${err.message}`)
        }
    }

    const handleCancelUpload = () => {
        setRawJsonInput('')
        // Keep the section open, just clear the text
    }

    const handleDownloadJson = async () => {
        if (!analysisData) return

        try {
            // Format the JSON data with proper indentation
            const dataStr = JSON.stringify(analysisData, null, 2)

            // Copy to clipboard
            await navigator.clipboard.writeText(dataStr)

            // Show success feedback
            setCopySuccess(true)
            setTimeout(() => {
                return setCopySuccess(false)
            }, 2000) // Hide after 2 seconds
        } catch (err) {
            console.error('Failed to copy to clipboard:', err)
            // Fallback: show the data in an alert or handle the error
            window.maestro.displayNotification({
                title: 'Failed to copy to clipboard',
                description: 'Please try again.',
                type: 'error',
            })
        }
    }

    if (!isControlled && isLoading) {
        return (
            <div className="flex items-center justify-center h-screen">
                <div className="animate-spin rounded-full h-16 w-16 border-t-2 border-blue-500"></div>
                <span className="ml-4">Loading Timeline...</span>
            </div>
        )
    }

    if (error) {
        return (
            <div className="flex flex-col items-center justify-center h-screen p-8 gap-4">
                {/* Expanding Upload JSON Section */}
                <UploadModal />

                <div>
                    <nve-alert-group status="danger">
                        <nve-alert>
                            <strong>Error:</strong> {error}
                        </nve-alert>
                    </nve-alert-group>
                </div>
                {/* Upload JSON button - subtle */}
                <nve-button
                    container={showUploadModal ? 'default' : 'flat'}
                    onClick={() => {
                        return setShowUploadModal(!showUploadModal)
                    }}
                >
                    {showUploadModal ? '✕' : 'Upload JSON'}
                </nve-button>
                <a href="/indexer/workflow_runs" nve-text="link">
                    Back to Workflows
                </a>
            </div>
        )
    }

    if (!analysisData) {
        return (
            <div className="p-8">
                <div>No analysis data available.</div>
                {/* Expanding Upload JSON Section */}
                <UploadModal />
                {/* Upload JSON button - subtle */}
                <nve-button
                    container={showUploadModal ? 'default' : 'flat'}
                    onClick={() => {
                        return setShowUploadModal(!showUploadModal)
                    }}
                >
                    {showUploadModal ? '✕' : 'Upload JSON'}
                </nve-button>
            </div>
        )
    }

    const normalizedWorkflowStatus = normalizeWorkflowStatus(
        analysisData.workflow_status
    )

    const TimelineContainer = headerTitle ? 'nve-card' : 'div'

    return (
        <TimelineContainer
            className={`flex w-full max-w-full min-w-0 flex-col overflow-hidden ${embedded ? 'h-full' : 'h-screen'} ${headerTitle ? '' : 'bg-gray-50 dark:bg-gray-900'}`}
            data-selected-sequence-id={selectedSequenceID ?? ''}
            data-selected-timeline-sequence-id={
                controlledTimelineSequenceID ??
                selectedItem?.startEvent?.sequence_id ??
                ''
            }
            data-testid="workflow-timeline"
        >
            {headerTitle && (
                <nve-card-header className="shrink-0 [--padding:0.5rem_0.75rem]">
                    <div className="flex items-center gap-2">
                        <h2 nve-text="body semibold">{headerTitle}</h2>
                        <span
                            aria-live="polite"
                            data-testid="timeline-filter-count"
                            nve-text="body sm muted"
                        >
                            {totalEventCount}{' '}
                            {totalEventCount === 1 ? 'item' : 'items'}
                        </span>
                    </div>
                </nve-card-header>
            )}
            <div className="flex h-full min-h-0 flex-col overflow-hidden">
                {!embedded && (
                    <>
                        <header className="bg-white dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700 px-6 py-4 flex-shrink-0">
                            <div className="flex items-start justify-between">
                                {/* Left side - Title and workflow info */}
                                <div className="flex-1">
                                    <div className="flex items-center space-x-3 mb-2">
                                        <h1 className="text-xl font-bold text-gray-900 dark:text-gray-100">
                                            Workflow Timeline
                                        </h1>
                                        <a
                                            href="/indexer/workflow_runs"
                                            className="px-3 py-1.5 bg-gray-100 hover:bg-gray-200 dark:bg-gray-700 dark:hover:bg-gray-600 text-sm font-medium text-gray-700 dark:text-gray-200 rounded-md transition-colors"
                                        >
                                            ← Back to Workflows
                                        </a>
                                    </div>

                                    {/* Workflow details in a more organized layout */}
                                    <div className="flex flex-wrap items-center gap-2">
                                        {/* Workflow ID */}
                                        {isUploadedData ? (
                                            <span className="text-sm font-mono px-3 py-1.5 rounded-md border text-blue-700 dark:text-blue-300 bg-blue-50 dark:bg-blue-900/30 border-blue-200 dark:border-blue-700">
                                                📁 {workflowID}
                                                {runID ? `/${runID}` : ''}
                                            </span>
                                        ) : (
                                            <div className="inline-flex items-center gap-2">
                                                <temporal-button
                                                    workflow-id={workflowID}
                                                    run-id={runID}
                                                    temporal-ui-base-path={
                                                        temporalUIBasePath
                                                    }
                                                    grafana-base-path={
                                                        grafanaBasePath
                                                    }
                                                    small
                                                />
                                                <span className="text-sm font-mono px-3 py-1.5 rounded-md border text-gray-600 dark:text-gray-400 bg-gray-50 dark:bg-gray-800 border-gray-200 dark:border-gray-600">
                                                    {workflowID}
                                                    {runID ? `/${runID}` : ''}
                                                </span>
                                            </div>
                                        )}

                                        {/* Status */}
                                        {analysisData.workflow_status && (
                                            <span
                                                className={`text-sm px-3 py-1.5 rounded-md border font-medium ${
                                                    normalizedWorkflowStatus ===
                                                    'COMPLETED'
                                                        ? 'bg-green-50 text-green-700 dark:bg-green-900/30 dark:text-green-300 border-green-200 dark:border-green-700'
                                                        : normalizedWorkflowStatus ===
                                                            'RUNNING'
                                                          ? 'bg-blue-50 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300 border-blue-200 dark:border-blue-700'
                                                          : normalizedWorkflowStatus ===
                                                              'FAILED'
                                                            ? 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-300 border-red-200 dark:border-red-700'
                                                            : 'bg-gray-50 text-gray-700 dark:bg-gray-800 dark:text-gray-300 border-gray-200 dark:border-gray-600'
                                                }`}
                                            >
                                                {normalizedWorkflowStatus ===
                                                'COMPLETED'
                                                    ? '✅ '
                                                    : normalizedWorkflowStatus ===
                                                        'RUNNING'
                                                      ? '🔄 '
                                                      : normalizedWorkflowStatus ===
                                                          'FAILED'
                                                        ? '❌ '
                                                        : '📊 '}
                                                {normalizedWorkflowStatus}
                                            </span>
                                        )}

                                        {/* Duration */}
                                        {timeRange && (
                                            <span className="text-sm px-3 py-1.5 rounded-md bg-gray-50 dark:bg-gray-800 text-gray-700 dark:text-gray-300 border border-gray-200 dark:border-gray-600">
                                                ⏱️ Duration:{' '}
                                                {formatWorkflowDuration(
                                                    timeRange.end -
                                                        timeRange.start
                                                )}
                                            </span>
                                        )}

                                        {/* Script link */}
                                        {scriptInfo && (
                                            <a
                                                href={`/script/${encodeURIComponent(scriptInfo.scriptName)}/${scriptInfo.scriptId}`}
                                                target="_blank"
                                                rel="noopener noreferrer"
                                                className="text-sm px-3 py-1.5 rounded-md bg-blue-50 dark:bg-blue-900/30 text-blue-700 dark:text-blue-300 hover:bg-blue-100 dark:hover:bg-blue-900/50 transition-colors border border-blue-200 dark:border-blue-700"
                                                title={`View script: ${scriptInfo.scriptName}`}
                                            >
                                                📜 {scriptInfo.scriptName}
                                            </a>
                                        )}
                                    </div>
                                </div>
                            </div>
                        </header>
                        {/* Controls */}
                        <div className="bg-white dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700 px-density-lg py-density-md flex-shrink-0">
                            <div className="flex items-center space-x-density-md">
                                <input
                                    type="text"
                                    placeholder="Search functions, activities, or events..."
                                    value={searchTerm}
                                    onChange={(e) => {
                                        return setSearchTerm(e.target.value)
                                    }}
                                    className="flex-1 min-w-[300px] max-w-density-md px-density-md py-density-sm border border-gray-300 dark:border-gray-600 rounded-md text-sm bg-white dark:bg-gray-700 text-gray-900 dark:text-gray-100 placeholder-gray-400 dark:placeholder-gray-500 focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-blue-500"
                                />
                                <select
                                    value={eventTypeFilter}
                                    onChange={(e) => {
                                        return setEventTypeFilter(
                                            e.target.value
                                        )
                                    }}
                                    className="px-density-md py-density-sm border border-gray-300 dark:border-gray-600 rounded-md text-sm bg-white dark:bg-gray-700 text-gray-900 dark:text-gray-100"
                                >
                                    <option value="">All Event Types</option>
                                    {eventTypes.map((type) => {
                                        return (
                                            <option key={type} value={type}>
                                                {type}
                                            </option>
                                        )
                                    })}
                                </select>
                                {(searchTerm || eventTypeFilter) && (
                                    <button
                                        onClick={() => {
                                            setSearchTerm('')
                                            setEventTypeFilter('')
                                        }}
                                        className="px-density-md py-density-sm bg-gray-100 hover:bg-gray-200 dark:bg-gray-700 dark:hover:bg-gray-600 text-sm text-gray-700 dark:text-gray-200 rounded-md"
                                    >
                                        Clear
                                    </button>
                                )}
                                <span className="text-sm text-gray-600 dark:text-gray-400">
                                    {totalEventCount} events
                                </span>

                                {/* Collapse/Expand All button */}
                                <button
                                    onClick={handleCollapseExpandAll}
                                    className="px-density-md py-density-sm bg-blue-50 hover:bg-blue-100 dark:bg-blue-900/30 dark:hover:bg-blue-900/50 text-sm text-blue-700 dark:text-blue-300 rounded-md border border-blue-200 dark:border-blue-700 transition-colors"
                                    title="Toggle collapse/expand all groups"
                                >
                                    {collapseExpandAllLabel}
                                </button>

                                <TimelineErrorNavigation
                                    errorNavigation={errorNavigation}
                                />

                                {/* Spacer to push right-side controls */}
                                <div className="flex-1"></div>

                                {/* Copy JSON button */}
                                <button
                                    onClick={handleDownloadJson}
                                    disabled={!analysisData}
                                    className={`px-density-md py-density-sm text-sm rounded-md transition-all duration-200 ${
                                        copySuccess
                                            ? 'bg-green-100 dark:bg-green-800/50 text-green-800 dark:text-green-200 border border-green-300 dark:border-green-600'
                                            : 'bg-green-50 hover:bg-green-100 dark:bg-green-900/30 dark:hover:bg-green-900/50 text-green-700 dark:text-green-300 border border-green-200 dark:border-green-700'
                                    } disabled:opacity-50 disabled:cursor-not-allowed`}
                                    title="Copy raw JSON data from /api/v1/script/debug endpoint to clipboard"
                                >
                                    {copySuccess
                                        ? '✅ Copied!'
                                        : '📋 Copy JSON'}
                                </button>

                                {/* Upload JSON button - subtle */}
                                <button
                                    onClick={() => {
                                        return setShowUploadModal(
                                            !showUploadModal
                                        )
                                    }}
                                    className={`px-density-md py-density-sm text-sm rounded-md ${
                                        showUploadModal
                                            ? 'bg-gray-200 hover:bg-gray-300 dark:bg-gray-700 dark:hover:bg-gray-600 text-gray-700 dark:text-gray-300'
                                            : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200 hover:bg-gray-100 dark:hover:bg-gray-700'
                                    }`}
                                >
                                    {showUploadModal ? '✕' : 'Upload JSON'}
                                </button>
                            </div>
                        </div>
                        {/* Expanding Upload JSON Section */}
                        <UploadModal />
                    </>
                )}

                {embedded && (
                    <EmbeddedTimelineFilters
                        collapseExpandAllLabel={collapseExpandAllLabel}
                        collapseExpandAllDirection={
                            shouldCollapseAll ? 'up' : 'down'
                        }
                        errorNavigation={errorNavigation}
                        eventTypeFilter={eventTypeFilter}
                        eventTypes={eventTypes}
                        onCollapseExpandAll={handleCollapseExpandAll}
                        searchTerm={searchTerm}
                        setEventTypeFilter={setEventTypeFilter}
                        setSearchTerm={setSearchTerm}
                        totalEventCount={totalEventCount}
                        showEventCount={!headerTitle}
                    />
                )}

                {/* Main Content */}
                <div className="flex min-h-0 w-full max-w-full min-w-0 flex-1 overflow-hidden">
                    {/* Timeline */}
                    <div
                        className={`${selectedItem && showDetails ? 'w-2/3' : 'w-full'} min-w-0 max-w-full transition-all duration-300`}
                        style={{ overflow: 'hidden' }}
                    >
                        <VirtualTimeline
                            ref={timelineRef}
                            items={filteredTree}
                            timeRange={timeRange}
                            onItemClick={handleItemClick}
                            onToggle={handleToggle}
                            selectedItem={selectedItem}
                            highlightedLineNumber={highlightedLineNumber}
                        />
                    </div>

                    {/* Details Panel */}
                    {selectedItem && showDetails && (
                        <div className="w-1/3 min-w-0 max-w-full overflow-hidden transition-all duration-300">
                            <EventDetailsPanel
                                item={selectedItem}
                                onClose={handleCloseDetails}
                            />
                        </div>
                    )}
                </div>
            </div>
        </TimelineContainer>
    )
}

// When imported as a module (e.g. maestro_repl.js), the root element does not exist
// and the mount is intentionally skipped.
const rootElement = document.getElementById('workflow-timeline-root')
if (rootElement) {
    const root = ReactDOM.createRoot(rootElement)
    root.render(<WorkflowTimelineApp embedded={true} />)
}
