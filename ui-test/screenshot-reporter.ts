// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/* eslint-disable no-console */
import type {
    Reporter,
    FullConfig,
    Suite,
    TestCase,
    TestResult,
    FullResult,
} from '@playwright/test/reporter'
import { writeFileSync, mkdirSync, copyFileSync } from 'fs'
import { join, relative, isAbsolute } from 'path'
import { generateHTML } from '@/screenshot-gallery.mjs'

interface Screenshot {
    testTitle: string
    testFile: string
    /** Resolved in onEnd: relative URL under report dir (e.g. screenshots/screenshot-0.png) */
    imageSrc: string
    /** Path to the PNG file on disk (set in onTestEnd) */
    attachmentPath: string
    timestamp: number
    /** Path + query (e.g. /monitor?hello=world) for how to access the page in the app */
    pageUrl: string
    /** Visual snapshot diff images (only present when VISUAL_SNAPSHOT is enabled and diff detected) */
    diffPath?: string
    diffSrc?: string
    expectedPath?: string
    expectedSrc?: string
    actualPath?: string
    actualSrc?: string
}

class ScreenshotReporter implements Reporter {
    private screenshots: Screenshot[] = []
    private outputDir: string

    constructor() {
        this.outputDir =
            process.env.PLAYWRIGHT_HTML_REPORT || 'playwright-report'
    }

    onBegin(_config: FullConfig, _suite: Suite) {
        console.log(`Starting screenshot collection...`)
    }

    onTestEnd(test: TestCase, result: TestResult) {
        let pageUrl = ''
        for (const a of result.attachments) {
            if (a.name === 'screenshot-page-url' && a.body) {
                pageUrl =
                    typeof a.body === 'string'
                        ? a.body
                        : Buffer.from(a.body).toString('utf8')
                break
            }
        }

        // Collect the main gallery screenshot and any visual snapshot diff artifacts separately.
        // The gallery screenshot is attached with name="screenshot"; toHaveScreenshot produces
        // attachments whose names end in -expected.png, -actual.png, -diff.png.
        let mainScreenshotPath: string | undefined
        let diffPath: string | undefined
        let expectedPath: string | undefined
        let actualPath: string | undefined

        for (const attachment of result.attachments) {
            if (attachment.contentType !== 'image/png') continue

            if (attachment.name === 'screenshot') {
                mainScreenshotPath = attachment.path ?? undefined
            } else if (
                attachment.name.endsWith('-diff.png') &&
                attachment.path
            ) {
                diffPath = attachment.path
            } else if (
                attachment.name.endsWith('-expected.png') &&
                attachment.path
            ) {
                expectedPath = attachment.path
            } else if (
                attachment.name.endsWith('-actual.png') &&
                attachment.path
            ) {
                actualPath = attachment.path
            }
        }

        if (!mainScreenshotPath) return

        this.screenshots.push({
            testTitle: test.title,
            testFile: relative(process.cwd(), test.location.file),
            imageSrc: '',
            attachmentPath: mainScreenshotPath,
            timestamp: Date.now(),
            pageUrl,
            diffPath,
            expectedPath,
            actualPath,
        })
    }

    onEnd(_result: FullResult) {
        if (this.screenshots.length === 0) {
            console.log('No screenshots collected')
            return
        }

        console.log(
            `Collected ${this.screenshots.length} screenshots, generating gallery...`
        )

        // Sort screenshots by test file and title for consistent ordering
        this.screenshots.sort((a, b) => {
            const fileCompare = a.testFile.localeCompare(b.testFile)
            if (fileCompare !== 0) return fileCompare
            return a.testTitle.localeCompare(b.testTitle)
        })

        const reportDir = isAbsolute(this.outputDir)
            ? this.outputDir
            : join(process.cwd(), this.outputDir)
        const screenshotsDir = join(reportDir, 'screenshots')
        mkdirSync(screenshotsDir, { recursive: true })
        this.screenshots.forEach((s, i) => {
            copyFileSync(
                s.attachmentPath,
                join(screenshotsDir, `screenshot-${i}.png`)
            )
            s.imageSrc = `screenshots/screenshot-${i}.png`

            if (s.diffPath) {
                copyFileSync(
                    s.diffPath,
                    join(screenshotsDir, `screenshot-${i}-diff.png`)
                )
                s.diffSrc = `screenshots/screenshot-${i}-diff.png`
            }
            if (s.expectedPath) {
                copyFileSync(
                    s.expectedPath,
                    join(screenshotsDir, `screenshot-${i}-expected.png`)
                )
                s.expectedSrc = `screenshots/screenshot-${i}-expected.png`
            }
            if (s.actualPath) {
                copyFileSync(
                    s.actualPath,
                    join(screenshotsDir, `screenshot-${i}-actual.png`)
                )
                s.actualSrc = `screenshots/screenshot-${i}-actual.png`
            }
        })

        const html = generateHTML(this.screenshots)
        const outputPath = join(reportDir, 'screenshots.html')

        try {
            writeFileSync(outputPath, html, 'utf-8')
            console.log(`Screenshot gallery created at: ${outputPath}`)
        } catch (error) {
            console.error('Failed to write screenshot gallery:', error)
        }

        // Write machine-readable manifest for merge-screenshots
        const manifest = this.screenshots.map((s) => ({
            testTitle: s.testTitle,
            testFile: s.testFile,
            imageSrc: s.imageSrc,
            pageUrl: s.pageUrl,
            diffSrc: s.diffSrc,
            expectedSrc: s.expectedSrc,
            actualSrc: s.actualSrc,
        }))
        const manifestPath = join(reportDir, 'screenshots.json')
        try {
            writeFileSync(
                manifestPath,
                JSON.stringify(manifest, null, 2),
                'utf-8'
            )
            console.log(`Screenshot manifest written to: ${manifestPath}`)
        } catch (error) {
            console.error('Failed to write screenshot manifest:', error)
        }
    }
}

export default ScreenshotReporter
