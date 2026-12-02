// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import '@nvidia/remediation-orchestrator-frontend/register'
import { mountFixture } from './consumer'
import { mountCharts } from './charts'

const errors: string[] = []
window.addEventListener('error', function record(event) {
    // Chromium defers resize observations during layout without throwing an
    // exception. Keep those notices separate from component runtime failures.
    if (
        !event.error &&
        event.message ===
            'ResizeObserver loop completed with undelivered notifications.'
    )
        return
    errors.push(event.message)
})
window.addEventListener('unhandledrejection', function record(event) {
    errors.push(String(event.reason))
})
function check(value: unknown, message: string): asserts value {
    if (!value) throw new Error(message)
}
function wait() {
    return new Promise(function pause(resolve) {
        setTimeout(resolve, 350)
    })
}

async function verify() {
    check(!('maestro' in window), 'the consumer must not load Maestro globals')
    mountFixture(document.getElementById('components')!)
    mountCharts(document.getElementById('charts')!)
    await wait()
    check(
        document.querySelectorAll('canvas').length === 2,
        'both charts must render'
    )
    check(
        customElements.get('time-range-picker'),
        'the time picker must be registered'
    )
    check(
        customElements.get('nve-button'),
        'required Elements must be registered'
    )
    const light = [...document.querySelectorAll('nve-menu-item')].find(
        function light(item) {
            return item.textContent?.trim() === 'Light'
        }
    ) as HTMLElement
    light.click()
    await wait()
    let changes = 0
    function changed() {
        changes++
    }
    window.addEventListener('theme-changed', changed)
    const dark = [...document.querySelectorAll('nve-menu-item')].find(
        function dark(item) {
            return item.textContent?.trim() === 'Dark'
        }
    ) as HTMLElement
    dark.click()
    await wait()
    check(
        changes === 1 &&
            document.documentElement
                .getAttribute('nve-theme')
                ?.startsWith('dark'),
        'theme changes must be published'
    )
    window.removeEventListener('theme-changed', changed)
    const input = document.querySelector('input')!
    Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        'value'
    )!.set!.call(input, 'data')
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await wait()
    await wait()
    check(
        document
            .getElementById('request')!
            .textContent!.includes('/suggestions?search=data'),
        'tag suggestions must use the supplied client'
    )
    const picker = document.querySelector('time-range-picker')!
    const quick = picker.querySelector<HTMLElement>(
        'nve-button[data-value="7d"]'
    )!
    check(quick, 'the registered picker must render quick filters')
    quick.click()
    await wait()
    check(
        document.getElementById('range')!.textContent === '7d',
        'the picker must notify its React wrapper'
    )
    document.getElementById('fetch-hook')!.click()
    await wait()
    check(
        document.getElementById('fetch-hook')!.textContent === 'loaded',
        'exported hooks must run'
    )
    check(errors.length === 0, errors.join('\n'))
}
function report(result: string) {
    document.getElementById('result')!.textContent = result
    navigator.sendBeacon('/__test_result', result)
}
verify()
    .then(function passed() {
        report('PASS')
    })
    .catch(function failed(error: unknown) {
        report(`FAIL: ${String(error)}; ${errors.join('; ')}`)
    })
