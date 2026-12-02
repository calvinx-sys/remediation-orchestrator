#!/usr/bin/env node
// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Merges per-spec screenshot galleries into a single combined gallery.
// Reads screenshots.json manifests from per-spec test outputs and produces
// a unified screenshots.html + screenshots/ directory.
//
// When visual snapshot comparisons are enabled, also copies the diff/expected/actual
// images and renders the Actual/Diff/Expected toggle UI.
//
// Usage: node merge-screenshots.mjs --output-dir <dir> --testlogs-base <dir>

import {
    readFileSync,
    writeFileSync,
    copyFileSync,
    mkdirSync,
    readdirSync,
    existsSync,
} from 'fs'
import { join, dirname } from 'path'
import { generateHTML } from './screenshot-gallery.mjs'

function parseArgs(argv) {
    const args = {}
    for (let i = 2; i < argv.length; i++) {
        if (argv[i] === '--output-dir' && argv[i + 1])
            args.outputDir = argv[++i]
        else if (argv[i] === '--testlogs-base' && argv[i + 1])
            args.testlogsBase = argv[++i]
    }
    if (!args.outputDir || !args.testlogsBase) {
        console.error(
            'Usage: node merge-screenshots.mjs --output-dir <dir> --testlogs-base <dir>'
        )
        process.exit(1)
    }
    return args
}

function findManifests(testlogsBase) {
    const manifests = []
    if (!existsSync(testlogsBase)) return manifests

    function walk(dir) {
        for (const entry of readdirSync(dir, { withFileTypes: true })) {
            if (!entry.isDirectory()) continue
            const manifestPath = join(
                dir,
                entry.name,
                'test.outputs',
                'playwright-report',
                'screenshots.json'
            )
            if (existsSync(manifestPath)) {
                manifests.push(manifestPath)
            } else if (entry.name !== 'test.outputs') {
                walk(join(dir, entry.name))
            }
        }
    }

    walk(testlogsBase)
    return manifests
}

// --- Main ---

const args = parseArgs(process.argv)
const manifests = findManifests(args.testlogsBase)

if (manifests.length === 0) {
    console.log('No screenshot manifests found, skipping gallery merge.')
    process.exit(0)
}

const allScreenshots = []
let globalIndex = 0
const screenshotsDir = join(args.outputDir, 'screenshots')
mkdirSync(screenshotsDir, { recursive: true })

function copyVariant(manifestDir, src, destBase) {
    if (!src) return undefined
    const fullPath = join(manifestDir, src)
    if (!existsSync(fullPath)) {
        console.warn(`Warning: variant not found: ${fullPath}`)
        return undefined
    }
    copyFileSync(fullPath, join(screenshotsDir, destBase))
    return `screenshots/${destBase}`
}

for (const manifestPath of manifests) {
    const manifestDir = dirname(manifestPath)
    let entries
    try {
        entries = JSON.parse(readFileSync(manifestPath, 'utf-8'))
    } catch (err) {
        console.warn(`Warning: failed to read ${manifestPath}: ${err.message}`)
        continue
    }

    for (const entry of entries) {
        const srcPng = join(manifestDir, entry.imageSrc)
        if (!existsSync(srcPng)) {
            console.warn(`Warning: screenshot not found: ${srcPng}`)
            continue
        }
        const baseName = `screenshot-${globalIndex}`
        copyFileSync(srcPng, join(screenshotsDir, `${baseName}.png`))
        allScreenshots.push({
            testTitle: entry.testTitle,
            testFile: entry.testFile,
            imageSrc: `screenshots/${baseName}.png`,
            pageUrl: entry.pageUrl,
            diffSrc: copyVariant(
                manifestDir,
                entry.diffSrc,
                `${baseName}-diff.png`
            ),
            expectedSrc: copyVariant(
                manifestDir,
                entry.expectedSrc,
                `${baseName}-expected.png`
            ),
            actualSrc: copyVariant(
                manifestDir,
                entry.actualSrc,
                `${baseName}-actual.png`
            ),
        })
        globalIndex++
    }
}

if (allScreenshots.length === 0) {
    console.log('No screenshots found across manifests.')
    process.exit(0)
}

// Sort by test file then title for consistent ordering
allScreenshots.sort((a, b) => {
    const fileCompare = a.testFile.localeCompare(b.testFile)
    if (fileCompare !== 0) return fileCompare
    return a.testTitle.localeCompare(b.testTitle)
})

const html = generateHTML(allScreenshots)
writeFileSync(join(args.outputDir, 'screenshots.html'), html, 'utf-8')
console.log(
    `Merged screenshot gallery: ${allScreenshots.length} screenshots from ${manifests.length} spec(s)`
)
