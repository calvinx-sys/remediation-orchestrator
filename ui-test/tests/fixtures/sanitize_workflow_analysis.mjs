// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { readFileSync, writeFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const [, , inputPath, outputPath] = process.argv
if (!inputPath || !outputPath) {
    throw new Error('usage: sanitize_workflow_analysis.mjs INPUT OUTPUT')
}

const analysis = JSON.parse(readFileSync(inputPath, 'utf8'))
if (!Array.isArray(analysis.events) || analysis.events.length === 0) {
    throw new Error('analysis input must contain events')
}

const sourceNames = new Map()
const functionNames = new Map()
const activityNames = new Map()
const maximumSourceLines = new Map()

function stableName(names, original, prefix, extension = '') {
    if (!original) return `${prefix}_unknown${extension}`
    if (!names.has(original)) {
        names.set(
            original,
            `${prefix}_${String(names.size + 1).padStart(3, '0')}${extension}`
        )
    }
    return names.get(original)
}

function registerSource(original, role) {
    if (!original) return null
    if (!sourceNames.has(original)) {
        const name =
            role === 'root'
                ? 'root.star'
                : stableName(sourceNames, original, role, '.star')
        sourceNames.set(original, name)
    }
    const sanitizedName = sourceNames.get(original)
    return sanitizedName
}

const rootSourceName = registerSource(analysis.script_name, 'root')

function getDependencyScripts(event) {
    if (
        event.type !== 'ActivityComplete' ||
        !event.details?.activityType?.endsWith('/resolve_dependency_scripts')
    ) {
        return null
    }
    return (
        event.details?.result?.DependencyScripts ||
        event.details?.result?.dependency_scripts ||
        null
    )
}

for (const event of analysis.events) {
    for (const [key, script] of Object.entries(
        getDependencyScripts(event) || {}
    )) {
        registerSource(script?.name || key, 'dependency')
    }
}

function parsePosition(position) {
    if (typeof position !== 'string') return null
    const match = position.match(/^(.*):(\d+):(\d+)$/)
    if (!match) return null
    return {
        filename: match[1],
        line: Number.parseInt(match[2], 10),
        column: Number.parseInt(match[3], 10),
    }
}

function sanitizePosition(position) {
    const parsed = parsePosition(position)
    if (!parsed) return undefined
    const filename =
        registerSource(parsed.filename, 'external') || 'external_unknown.star'
    maximumSourceLines.set(
        filename,
        Math.max(maximumSourceLines.get(filename) || 0, parsed.line)
    )
    return `${filename}:${parsed.line}:${parsed.column}`
}

for (const event of analysis.events) {
    sanitizePosition(event.details?.position)
}

const firstTimestamp = Math.min(
    ...analysis.events
        .map(function getTimestamp(event) {
            return Date.parse(
                event.timing?.timestamp || event.details?.timestamp || ''
            )
        })
        .filter(Number.isFinite)
)
const fixtureStartTimestamp = Date.parse('2024-01-01T00:00:00.000Z')

function sanitizeTimestamp(timestamp) {
    const milliseconds = Date.parse(timestamp || '')
    if (!Number.isFinite(milliseconds) || !Number.isFinite(firstTimestamp)) {
        return undefined
    }
    return new Date(
        fixtureStartTimestamp + milliseconds - firstTimestamp
    ).toISOString()
}

function sanitizeValue(value, depth = 0) {
    if (value === null || value === undefined) return value
    if (typeof value === 'boolean') return value
    if (typeof value === 'number') return 1
    if (typeof value === 'string') return 'value'
    if (depth >= 2) return 'value'
    if (Array.isArray(value)) {
        return value.slice(0, 3).map(function sanitizeArrayValue(child) {
            return sanitizeValue(child, depth + 1)
        })
    }

    const sanitized = {}
    Object.values(value)
        .slice(0, 3)
        .forEach(function sanitizeObjectValue(child, index) {
            sanitized[`field_${String(index + 1).padStart(3, '0')}`] =
                sanitizeValue(child, depth + 1)
        })
    return sanitized
}

const preservedActivitySuffixes = [
    'get-script',
    'get-latest-script',
    'select_script_version',
    'resolve_dependency_scripts',
]

function sanitizeActivityType(activityType) {
    const preservedSuffix = preservedActivitySuffixes.find(
        function findSuffix(suffix) {
            return activityType?.endsWith(`/${suffix}`)
        }
    )
    if (preservedSuffix) return `scriptserver/${preservedSuffix}`
    return stableName(activityNames, activityType, 'activity')
}

function generatedSource(filename) {
    const lineCount = Math.max(maximumSourceLines.get(filename) || 0, 5)
    return Array.from({ length: lineCount }, function createLine(_, index) {
        return `# ${filename} sanitized line ${index + 1}`
    }).join('\n')
}

function sanitizedScript(originalName, role) {
    const name = registerSource(originalName, role)
    return {
        id: `${name}-id`,
        name,
        contents: generatedSource(name),
        contents_sha256: 'sanitized',
    }
}

function sanitizeScriptResult(event) {
    const activityType = event.details?.activityType
    const result = event.details?.result
    if (
        preservedActivitySuffixes
            .slice(0, 3)
            .some(function isScriptSelection(suffix) {
                return activityType?.endsWith(`/${suffix}`)
            }) &&
        result?.Script
    ) {
        return {
            Script: sanitizedScript(
                result.Script.name || analysis.script_name,
                'root'
            ),
        }
    }

    const dependencies = getDependencyScripts(event)
    if (!dependencies) return sanitizeValue(result)

    const DependencyScripts = {}
    for (const [key, script] of Object.entries(dependencies)) {
        const sanitized = sanitizedScript(script?.name || key, 'dependency')
        DependencyScripts[sanitized.name] = sanitized
    }
    return { DependencyScripts }
}

function sanitizeEvent(event) {
    const details = {}
    if (event.details?.functionName !== undefined) {
        details.functionName = stableName(
            functionNames,
            event.details.functionName,
            'function'
        )
    }
    if (event.details?.functionCallSequenceID !== undefined) {
        details.functionCallSequenceID = event.details.functionCallSequenceID
    }
    if (event.details?.activityStartSequenceID !== undefined) {
        details.activityStartSequenceID = event.details.activityStartSequenceID
    }
    if (event.details?.activityType !== undefined) {
        details.activityType = sanitizeActivityType(event.details.activityType)
    }
    if (event.details?.args !== undefined) {
        details.args = sanitizeValue(event.details.args)
    }
    if (event.details?.kwargs !== undefined) {
        details.kwargs = sanitizeValue(event.details.kwargs)
    }
    if (event.details?.result !== undefined) {
        details.result =
            event.type === 'ActivityComplete'
                ? sanitizeScriptResult(event)
                : sanitizeValue(event.details.result)
    }

    const position = sanitizePosition(event.details?.position)
    if (position) details.position = position
    const detailTimestamp = sanitizeTimestamp(event.details?.timestamp)
    if (detailTimestamp) details.timestamp = detailTimestamp

    const timingTimestamp = sanitizeTimestamp(event.timing?.timestamp)
    return {
        sequence_id: event.sequence_id,
        type: event.type,
        details,
        timing: timingTimestamp ? { timestamp: timingTimestamp } : {},
    }
}

const sanitizedAnalysis = {
    fixture_provenance:
        'Production-derived event structure with all identifiers and values replaced.',
    events: analysis.events.map(sanitizeEvent),
    script_body: generatedSource(rootSourceName),
    script_id: 'root.star-id',
    script_name: rootSourceName,
    workflow_close_time: sanitizeTimestamp(analysis.workflow_close_time),
    workflow_execution_info: {},
    workflow_name: 'sanitized_workflow',
    workflow_start_time: sanitizeTimestamp(analysis.workflow_start_time),
    workflow_status: analysis.workflow_status,
}

const compressedBase64 = gzipSync(`${JSON.stringify(sanitizedAnalysis)}\n`, {
    level: 9,
}).toString('base64')
const chunks = compressedBase64.match(/.{1,100}/g) || []
const moduleSource = [
    '// Generated by sanitize_workflow_analysis.mjs. Do not edit.',
    'export const workflowAnalysisProductionSanitizedBase64 = [',
    ...chunks.map(function quoteChunk(chunk) {
        return `    '${chunk}',`
    }),
    "].join('')",
    '',
].join('\n')

writeFileSync(outputPath, moduleSource)
