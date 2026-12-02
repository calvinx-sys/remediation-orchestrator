// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import process from 'node:process'

export async function loadChart(entry) {
    const directory = resolve(process.env.CONSUMER_DIST)
    const manifest = JSON.parse(
        await readFile(resolve(directory, '.vite/manifest.json'), 'utf8')
    )
    return import(pathToFileURL(resolve(directory, manifest[entry].file)).href)
}

export function installCanvas() {
    window.matchMedia = function matchMedia() {
        return {
            matches: false,
            addEventListener() {},
            removeEventListener() {},
        }
    }
    globalThis.ResizeObserver = class ResizeObserver {
        observe() {}
        unobserve() {}
        disconnect() {}
    }
    HTMLCanvasElement.prototype.getContext = function getContext() {
        return new Proxy(
            {
                canvas: this,
                measureText() {
                    return { width: 10 }
                },
                getLineDash() {
                    return []
                },
            },
            {
                get(target, key) {
                    return key in target ? target[key] : function noop() {}
                },
            }
        )
    }
}
