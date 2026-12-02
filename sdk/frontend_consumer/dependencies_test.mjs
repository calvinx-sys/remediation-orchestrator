// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { lstat, readFile, readdir } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import process from 'node:process'
import ts from 'typescript'

const directory = resolve(process.argv[2])
const store = dirname(dirname(directory))
const peers = new Set(['react', 'react-dom', 'chart.js'])
const imports = new Map()

function record(specifier, file) {
    if (
        specifier.startsWith('.') ||
        specifier.startsWith('/') ||
        specifier.startsWith('node:')
    )
        return
    const name = specifier.startsWith('@')
        ? specifier.split('/').slice(0, 2).join('/')
        : specifier.split('/')[0]
    if (peers.has(name)) return
    const files = imports.get(name) || new Set()
    files.add(file)
    imports.set(name, files)
}

async function scan(relative = '') {
    for (const entry of await readdir(resolve(directory, relative), {
        withFileTypes: true,
    })) {
        const file = relative ? `${relative}/${entry.name}` : entry.name
        if (entry.isDirectory()) await scan(file)
        else if (/\.[cm]?[jt]sx?$/.test(file)) {
            const text = await readFile(resolve(directory, file), 'utf8')
            for (const imported of ts.preProcessFile(text, true, true)
                .importedFiles)
                record(imported.fileName, file)
        } else if (file.endsWith('.css')) {
            const text = await readFile(resolve(directory, file), 'utf8')
            for (const match of text.matchAll(
                /@(?:import|plugin)\s+['"]([^'"]+)['"]/g
            ))
                record(match[1], file)
        }
    }
}

await scan()
assert.ok(imports.size > 0, 'the packaged sources must be scanned')
const missing = []
for (const [name, files] of imports) {
    try {
        // Check this store entry directly: Node/Vite resolution can fall back
        // to unrelated root links. lstat also works for external runfiles links.
        await lstat(resolve(store, name))
    } catch (error) {
        if (error.code !== 'ENOENT') throw error
        missing.push(`${name}: ${[...files].sort().join(', ')}`)
    }
}
assert.deepEqual(
    missing,
    [],
    `Missing package dependencies:\n${missing.join('\n')}`
)
