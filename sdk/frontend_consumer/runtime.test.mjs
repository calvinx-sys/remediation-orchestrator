// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    beforeAll,
    beforeEach,
    afterEach,
    test,
    expect,
    jest,
} from '@jest/globals'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import process from 'node:process'
import { setTimeout } from 'node:timers'

const { window, document, HTMLInputElement, Event } = globalThis

let mountFixture
let mountSuspendedClientFixture
let mountTagsFixture
let root
const cleanupListeners = []
beforeAll(async function loadBuiltConsumer() {
    window.matchMedia = function matchMedia() {
        return {
            matches: false,
            addEventListener() {},
            removeEventListener() {},
        }
    }
    const directory = resolve(process.env.CONSUMER_DIST)
    const manifest = JSON.parse(
        await readFile(resolve(directory, '.vite/manifest.json'), 'utf8')
    )
    const entry = manifest['consumer.tsx']
    const consumer = await import(
        pathToFileURL(resolve(directory, entry.file)).href
    )
    mountFixture = consumer.mountFixture
    mountTagsFixture = consumer.mountTagsFixture
    mountSuspendedClientFixture = consumer.mountSuspendedClientFixture
})
beforeEach(function resetTheme() {
    document.cookie = 'nveTheme=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/'
    document.documentElement.removeAttribute('nve-theme')
})
afterEach(function cleanup() {
    for (const cleanup of cleanupListeners.splice(0)) cleanup()
    root?.unmount()
    document.body.replaceChildren()
})
function mount() {
    const container = document.createElement('div')
    document.body.append(container)
    root = mountFixture(container)
}
function wait(milliseconds = 30) {
    return new Promise(function pause(resolve) {
        setTimeout(resolve, milliseconds)
    })
}

test('renders JSX components without Maestro globals and publishes theme changes', async function render() {
    expect(window.maestro).toBeUndefined()
    mount()
    expect(document.querySelector('.chart-legend')).not.toBeNull()
    let changes = 0
    function changed() {
        changes++
    }
    window.addEventListener('theme-changed', changed)
    cleanupListeners.push(function removeListener() {
        window.removeEventListener('theme-changed', changed)
    })
    const light = [...document.querySelectorAll('nve-menu-item')].find(
        function light(item) {
            return item.textContent.trim() === 'Light'
        }
    )
    light.click()
    await wait()
    expect(changes).toBe(0)
    const dark = [...document.querySelectorAll('nve-menu-item')].find(
        function dark(item) {
            return item.textContent.trim() === 'Dark'
        }
    )
    dark.click()
    await wait()
    expect(document.documentElement.getAttribute('nve-theme')).toMatch(/^dark/)
    expect(changes).toBe(1)
})

test('uses the supplied suggestion client and exported hooks', async function interactions() {
    mount()
    const input = document.querySelector('input')
    Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        'value'
    ).set.call(input, 'data')
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(650)
    expect(document.getElementById('request').textContent).toContain(
        '/suggestions?search=data'
    )
    expect(document.getElementById('request-count').textContent).toBe('1')
    document.getElementById('new-client').click()
    await wait(650)
    expect(document.getElementById('request-count').textContent).toBe('1')
    Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        'value'
    ).set.call(input, 'next')
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(650)
    expect(document.getElementById('request-count').textContent).toBe('2')
    expect(document.body.textContent).toContain('database-next')
    document.getElementById('fetch-hook').click()
    await wait()
    expect(document.getElementById('fetch-hook').textContent).toBe('loaded')
})

test('JavaScript callers missing either suggestion prop never use a default client', async function missingClient() {
    const fallback = jest.fn()
    const supplied = jest.fn()
    const original = globalThis.fetch
    globalThis.fetch = fallback
    try {
        const container = document.createElement('div')
        document.body.append(container)
        const base = { tags: [], setTags() {} }
        root = mountTagsFixture(container, {
            ...base,
            suggestionsEndpoint: '/unsafe',
        })
        const input = document.querySelector('input')
        Object.getOwnPropertyDescriptor(
            HTMLInputElement.prototype,
            'value'
        ).set.call(input, 'data')
        input.dispatchEvent(new Event('input', { bubbles: true }))
        await wait(400)
        expect(fallback).not.toHaveBeenCalled()
        root.update({ ...base, fetcher: supplied })
        await wait(400)
        expect(supplied).not.toHaveBeenCalled()
    } finally {
        globalThis.fetch = original
    }
})

test('discarded renders cannot publish a different suggestion client', async function committedClient() {
    const committed = jest.fn(async function suggestions() {
        return {
            ok: true,
            async json() {
                return { tags: [] }
            },
        }
    })
    const discarded = jest.fn(async function suggestions() {
        return {
            ok: true,
            async json() {
                return { tags: [] }
            },
        }
    })
    const suspended = jest.fn()
    const container = document.createElement('div')
    document.body.append(container)
    root = mountSuspendedClientFixture(
        container,
        committed,
        discarded,
        suspended
    )
    const input = document.querySelector('input')
    Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        'value'
    ).set.call(input, 'data')
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(30)
    document.getElementById('speculate').click()
    await wait(80)
    expect(suspended).toHaveBeenCalled()
    await wait(400)
    expect(committed).toHaveBeenCalledTimes(1)
    expect(discarded).not.toHaveBeenCalled()
})
