// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// @ts-check
import { defineConfig, devices, type Project } from '@playwright/test'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

type TestFileMapping = {
    testFiles: Record<
        string,
        { port: number; baseURL: string; testData?: Record<string, string> }
    >
}

const CHROME_DEVICE = {
    ...devices['Desktop Chrome'],
    channel: 'chromium',
    viewport: { width: 1200, height: 1200 },
}

function loadTestFileMapping(): TestFileMapping | null {
    const mappingPath =
        process.env.MAESTRO_TEST_MAPPING_FILE ||
        join(__dirname, 'test-file-mapping.json')

    if (!existsSync(mappingPath)) {
        return null
    }

    try {
        return JSON.parse(readFileSync(mappingPath, 'utf-8')) as TestFileMapping
    } catch (error) {
        console.error(
            `Failed to load test file mapping from ${mappingPath}:`,
            error
        )
        return null
    }
}

const WEB_SERVER_DEFAULTS = {
    timeout: 60_000,
    stdout: 'pipe' as const,
    stderr: 'pipe' as const,
    reuseExistingServer: true,
}

// Load mapping once and derive both projects and webServer config from it
const mapping = loadTestFileMapping()
const fallbackPort = process.env.MAESTRO_LISTEN_PORT || '6787'
const fallbackBaseURL = `http://localhost:${fallbackPort}`

const projects: Project[] = mapping
    ? Object.entries(mapping.testFiles).map(([testFile, config]) => ({
          name: testFile.replace('.spec.ts', ''),
          testMatch: testFile,
          use: {
              ...CHROME_DEVICE,
              baseURL: config.baseURL,
              testData: config.testData ?? {},
          },
      }))
    : [
          {
              name: 'chromium',
              use: { ...CHROME_DEVICE, baseURL: fallbackBaseURL },
          },
      ]

const webServerConfig = mapping
    ? Object.entries(mapping.testFiles).map(([testFile, config]) => ({
          ...WEB_SERVER_DEFAULTS,
          command: `echo "Waiting for the Remediation Orchestrator server for ${testFile} on port ${config.port}..." && sleep 9999`,
          url: config.baseURL,
      }))
    : {
          ...WEB_SERVER_DEFAULTS,
          command: `echo "Waiting for the Remediation Orchestrator server on port ${fallbackPort}...${!process.env.CI ? "\\n(if running locally, run 'bazel run @nv_maestro//cmd/maestro' in another shell!)" : ''}" && sleep 9999`,
          url: fallbackBaseURL,
      }

/**
 * @see https://playwright.dev/docs/test-configuration
 */
export default defineConfig({
    testDir: './tests',

    snapshotDir:
        process.env.SNAPSHOT_DIR ||
        (process.env.UPDATE_SNAPSHOTS
            ? join(process.env.BUILD_WORKSPACE_DIRECTORY || '', 'tests')
            : 'tests'),

    snapshotPathTemplate:
        '{snapshotDir}/{testFilePath}-snapshots/{testName}/{arg}{-projectName}{-platform}{ext}',

    expect: {
        toHaveScreenshot: {
            animations: 'disabled',
            caret: 'hide',
            threshold: 0.02,
        },
    },

    /*
     * fullyParallel enables parallel execution of tests within a single file.
     * Our Go harness spins up one Remediation Orchestrator environment per test FILE (not per test),
     * so Playwright can run tests in parallel within each file against that file's
     * dedicated Remediation Orchestrator instance.
     */
    fullyParallel: true,
    // Bazel already runs spec targets in parallel and budgets one CPU per target.
    // Avoid multiplying that concurrency by Playwright's host-wide worker count.
    workers: process.env.UI_TEST_SPEC_FILE ? 1 : undefined,
    /* Shorter timeout locally for faster feedback */
    timeout: process.env.CI ? 30_000 : 15_000,
    /* Fail the build on CI if you accidentally left test.only in the source code. */
    forbidOnly: !!process.env.CI,
    /* Retry on CI only */
    retries: process.env.CI ? 2 : 0,
    /* Reporter to use. See https://playwright.dev/docs/test-reporters */
    reporter: [
        ['list', { printSteps: true }],
        ['html', { open: 'never' }],
        ['junit'],
        ['./screenshot-reporter.ts'],
        // Blob reporter for merge-reports: outputs serialized results that can be
        // combined across per-spec Bazel targets into a single unified report.
        // Auto-enabled under Bazel (TEST_UNDECLARED_OUTPUTS_DIR is always set),
        // or explicitly via PLAYWRIGHT_BLOB_OUTPUT_DIR.
        ...(process.env.TEST_UNDECLARED_OUTPUTS_DIR ||
        process.env.PLAYWRIGHT_BLOB_OUTPUT_DIR
            ? [
                  [
                      'blob',
                      {
                          outputDir:
                              process.env.PLAYWRIGHT_BLOB_OUTPUT_DIR ??
                              `${process.env.TEST_UNDECLARED_OUTPUTS_DIR}/blob-report`,
                      },
                  ] as const,
              ]
            : []),
    ],
    // globalSetup: "./global-setup",
    webServer: webServerConfig,
    /* Shared settings for all tests. See https://playwright.dev/docs/api/class-testoptions. */
    use: {
        colorScheme: 'dark',
        timezoneId: 'UTC',
        trace: {
            // because we can't run in `playwright test --ui` mode right now, we will need to retain these always when running locally so that we can see what the UIs look like
            mode: process.env.CI ? 'retain-on-failure' : 'on',
            screenshots: true,
            snapshots: true,
            attachments: true,
            sources: true,
        },
    },
    /* Configure projects dynamically based on test file mapping */
    projects,
})
