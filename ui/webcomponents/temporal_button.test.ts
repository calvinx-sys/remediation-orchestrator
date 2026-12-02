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
import registerTemporalButton from './temporal_button'
import { navigate } from './tenant_fetch'

beforeEach(() => {
    ;(window as any).maestro = { useSharedTooltip: jest.fn(), navigate }
    registerTemporalButton()
    document.body.innerHTML = ''
    sessionStorage.clear()
    window.history.replaceState({}, '', '/')
})

afterEach(() => {
    jest.restoreAllMocks()
})

function render(iconOnly = false): HTMLElement {
    const element = document.createElement('temporal-button')
    element.setAttribute('workflow-id', 'tenant:workflow/id')
    element.setAttribute('run-id', 'run?attempt=1')
    element.setAttribute(
        'temporal-ui-base-path',
        'https://temporal.example/namespaces/default/'
    )
    element.setAttribute(
        'grafana-base-path',
        'https://metrics.example/?orgId=1'
    )
    if (iconOnly) element.setAttribute('icon-only', '')
    document.body.appendChild(element)
    return element
}

function clickBadge(element: HTMLElement, tooltip: string): void {
    element
        .querySelector<HTMLElement>(
            `nve-badge[data-tooltip-content="${tooltip}"]`
        )!
        .click()
}

describe('temporal-button navigation', () => {
    for (const iconOnly of [false, true]) {
        test(`uses the page tenant and encoded identifiers (icon-only=${iconOnly})`, () => {
            sessionStorage.setItem('selectedTenantID', 'stale')
            window.history.replaceState({}, '', '/?tenant=page%2Ftenant')
            const element = render(iconOnly)
            const open = jest.spyOn(window, 'open').mockImplementation(() => {
                return null
            })
            clickBadge(element, 'Timeline')
            clickBadge(element, 'Debug')
            for (const [index, path] of [
                '/script/analysis?view=timeline',
                '/script/analysis?view=debugger',
            ].entries()) {
                expect(open).toHaveBeenNthCalledWith(
                    index + 1,
                    `${path}&workflow_id=tenant%3Aworkflow%2Fid&run_id=run%3Fattempt%3D1&tenant=page%2Ftenant`,
                    '_blank'
                )
            }
        })
    }

    test('resolves storage at click time, including a cleared selection', () => {
        sessionStorage.setItem('selectedTenantID', 'old')
        const element = render()
        const open = jest.spyOn(window, 'open').mockImplementation(() => {
            return null
        })
        sessionStorage.setItem('selectedTenantID', 'new tenant')
        clickBadge(element, 'Timeline')
        expect(open).toHaveBeenLastCalledWith(
            '/script/analysis?view=timeline&workflow_id=tenant%3Aworkflow%2Fid&run_id=run%3Fattempt%3D1&tenant=new+tenant',
            '_blank'
        )
        sessionStorage.clear()
        clickBadge(element, 'Debug')
        expect(open).toHaveBeenLastCalledWith(
            '/script/analysis?view=debugger&workflow_id=tenant%3Aworkflow%2Fid&run_id=run%3Fattempt%3D1',
            '_blank'
        )
    })

    test('does not add Remediation Orchestrator tenant parameters to Temporal or Grafana', () => {
        window.history.replaceState({}, '', '/?tenant=page')
        const element = render()
        const open = jest.spyOn(window, 'open').mockImplementation(() => {
            return null
        })
        clickBadge(element, 'Open in Temporal')
        expect(open).toHaveBeenLastCalledWith(
            'https://temporal.example/namespaces/default/workflows/tenant%3Aworkflow%2Fid/run%3Fattempt%3D1/history',
            '_blank'
        )
        clickBadge(element, 'Grafana')
        expect(open).toHaveBeenLastCalledWith(
            'https://metrics.example/?orgId=1&var-WorkflowID=tenant%3Aworkflow%2Fid&var-RunID=run%3Fattempt%3D1&from=now-7d&to=now',
            '_blank'
        )
    })

    for (const iconOnly of [false, true]) {
        test(`keeps quotes in the Grafana base path inside the attribute (icon-only=${iconOnly})`, () => {
            const basePath =
                'https://metrics.example/?orgId=1"><img id="injected">'
            const element = render(iconOnly)
            element.setAttribute('grafana-base-path', basePath)
            const open = jest.spyOn(window, 'open').mockImplementation(() => {
                return null
            })

            clickBadge(element, 'Grafana')

            expect(element.querySelector('#injected')).toBeNull()
            expect(open).toHaveBeenLastCalledWith(
                `${basePath}&var-WorkflowID=tenant%3Aworkflow%2Fid&var-RunID=run%3Fattempt%3D1&from=now-7d&to=now`,
                '_blank'
            )
        })
    }

    test.each([
        '',
        'workflows/base',
        '//temporal.example/base',
        'ftp://temporal.example/base',
    ])('omits the Temporal action for invalid base path %p', (basePath) => {
        const element = render()
        element.setAttribute('temporal-ui-base-path', basePath)

        expect(
            element.querySelector(
                'nve-badge[data-tooltip-content="Open in Temporal"]'
            )
        ).toBeNull()
        expect(
            element.querySelector('nve-badge[data-tooltip-content="Timeline"]')
        ).not.toBeNull()
        expect(
            element.querySelector('nve-badge[data-tooltip-content="Debug"]')
        ).not.toBeNull()
    })

    test('renders no action when a basic button has no valid destination', () => {
        const element = document.createElement('temporal-button')
        element.setAttribute('workflow-id', 'workflow')
        element.setAttribute('not-script-workflow', '')
        document.body.appendChild(element)

        expect(element.querySelector('nve-badge')).toBeNull()
    })

    test.each([
        [
            'https://temporal.example/namespaces/default',
            'https://temporal.example/namespaces/default/workflows/tenant%3Aworkflow%2Fid/run%3Fattempt%3D1/history',
        ],
        [
            '/temporal/namespaces/default',
            '/temporal/namespaces/default/workflows/tenant%3Aworkflow%2Fid/run%3Fattempt%3D1/history',
        ],
    ])('normalizes Temporal base path %p', (basePath, expectedURL) => {
        const element = render()
        element.setAttribute('temporal-ui-base-path', basePath)
        const open = jest.spyOn(window, 'open').mockImplementation(() => {
            return null
        })

        clickBadge(element, 'Open in Temporal')

        expect(open).toHaveBeenLastCalledWith(expectedURL, '_blank')
    })

    test('uses a valid base path when raw-url is invalid', () => {
        const element = render()
        element.setAttribute('raw-url', 'javascript:alert(1)')
        const open = jest.spyOn(window, 'open').mockImplementation(() => {
            return null
        })

        clickBadge(element, 'Open in Temporal')

        expect(open).toHaveBeenLastCalledWith(
            'https://temporal.example/namespaces/default/workflows/tenant%3Aworkflow%2Fid/run%3Fattempt%3D1/history',
            '_blank'
        )
    })
})
