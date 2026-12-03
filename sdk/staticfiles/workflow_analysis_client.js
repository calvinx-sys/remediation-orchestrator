// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

const workflowAnalysisDebugPath = '/api/v1/script/debug'

export class WorkflowAnalysisEventsError extends Error {}

export class WorkflowAnalysisHTTPError extends Error {
    constructor(message, status) {
        super(message)
        this.status = status
    }
}

export function buildWorkflowAnalysisDebugURL(workflowID, runID = '') {
    if (!workflowID) {
        throw new Error('workflowID is required.')
    }

    let url = `${workflowAnalysisDebugPath}?workflow_id=${encodeURIComponent(workflowID)}`
    if (runID) {
        url += `&run_id=${encodeURIComponent(runID)}`
    }
    return url
}

export function buildWorkflowAnalysisDownloadURL(workflowID, runID = '') {
    if (!workflowID) {
        throw new Error('workflowID is required.')
    }
    const params = new URLSearchParams({ workflow_id: workflowID })
    if (runID) params.set('run_id', runID)
    return `${workflowAnalysisDebugPath}/download?${params}`
}

export async function readWorkflowAnalysisResponse(response) {
    const responseText = await response.text()
    let data

    try {
        data = JSON.parse(responseText)
    } catch (parseError) {
        if (response.ok) {
            throw new Error('Workflow analysis response is not valid JSON.', {
                cause: parseError,
            })
        }
    }

    if (!response.ok) {
        const jsonError =
            data && typeof data === 'object' && typeof data.error === 'string'
                ? data.error.trim()
                : ''
        throw new WorkflowAnalysisHTTPError(
            jsonError ||
                responseText.trim() ||
                `Workflow analysis request failed with status ${response.status}.`,
            response.status
        )
    }

    return data
}

export function validateWorkflowAnalysis(data) {
    if (data === null || typeof data !== 'object' || Array.isArray(data)) {
        throw new Error('Workflow analysis must be a JSON object.')
    }
    if (!Array.isArray(data.events)) {
        throw new WorkflowAnalysisEventsError(
            'Workflow analysis must contain an events array.'
        )
    }
    return data
}

export function assertWorkflowAnalysisHasEvents(data) {
    const analysis = validateWorkflowAnalysis(data)
    if (analysis.events.length === 0) {
        throw new WorkflowAnalysisEventsError(
            'The workflow analysis has no events.'
        )
    }
    return analysis
}

export function parseUploadedWorkflowAnalysis(rawJSON) {
    return validateWorkflowAnalysis(JSON.parse(rawJSON))
}
