// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Locator, Page } from '@playwright/test'
import { test, expect, takeScreenshot, withUserEmail } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

const PAGE_TITLE = 'Single Node Test Report'

const INFINITE_SCROLL_POLL_TIMEOUT_MS = 120_000

const TEST_STATUS_FILTER_ARIA = 'Filter Test Status'

/** Wrapper from table.html (`id="table-{{.ID}}"`, `.ID` is `metrics-table-…`). */
const METRICS_REPORT_TABLE_SHELL =
    '#screentest-metrics-report-page-root div.table-component[id^="table-metrics-table-"]'

/**
 * Column display names / ids
 */
const SCREEN_TEST_REPORT_TABLES = {
    mainReport: {
        columnHeaders: [
            'Test Name',
            'Test Status',
            'Duration',
            'Start Time',
            'End Time',
        ] as const,
        testNameColumnId: 'test_name',
    },
    subrowFailures: {
        columnHeaders: [
            'Test step',
            'Failure category',
            'Failure severity',
            'Normalized reason',
            'Likely root cause',
            'Error message',
        ] as const,
    },
    subrowMetrics: {
        columnHeaders: [
            'Metric name',
            'Passed',
            'Value',
            'Expected value',
            'Delta',
            'Threshold min',
            'Threshold max',
        ] as const,
    },
    /** Main grid on /screen-test/report/{wf}/{testType}/{testName} (flat metric rows). */
    metricsReportPerTest: {
        columnHeaders: [
            'Metric Name',
            'Metric Value',
            'Metric Unit',
            'Metric Passed',
            'Metric Expected Value',
            'Metric Threshold Min',
            'Metric Threshold Max',
            'Metric Value Delta',
        ] as const,
    },
    /** Main grid on per-host metrics report (host rows + expandable metric sub-rows). */
    metricsReportPerHost: {
        columnHeaders: ['Hostname', 'Status'] as const,
    },
} as const

async function scrollRowsUntilAtLeast(
    page: Page,
    dataRows: Locator,
    targetCount: number
): Promise<void> {
    const sentinel = page.locator('[data-infinite-scroll-sentinel]').first()
    await expect
        .poll(
            async () => {
                const n = await dataRows.count()
                if (n >= targetCount) {
                    return n
                }
                const nextUrl = await sentinel.getAttribute('data-next-url')
                if (nextUrl) {
                    await sentinel.scrollIntoViewIfNeeded()
                }
                return dataRows.count()
            },
            { timeout: INFINITE_SCROLL_POLL_TIMEOUT_MS }
        )
        .toBeGreaterThanOrEqual(targetCount)
}

test.describe('Single Node Screen Test Report Page', () => {
    test('JSON download includes closed and opened details after infinite-scroll append', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const hostname = testData['SCREEN_TEST_HOSTNAME']
        expect(workflowId).toBeTruthy()
        expect(hostname).toBeTruthy()
        const totalRows = Number(testData['TOTAL_TESTS'])
        expect(totalRows).toBeGreaterThan(25)
        await page.goto(
            `/screen-test/report/${workflowId}/${hostname}?page_size=25`
        )
        const table = page.getByTestId('table-component')
        const rows = table.getByTestId('table-row')
        const details = rows.getByTestId('table-row-details')
        const deferred = details.locator(
            'template[data-role="subrow-template"]'
        )
        await expect(rows).toHaveCount(25)
        await expect(deferred).toHaveCount(25)
        for (let expected = 50; expected < totalRows + 25; expected += 25) {
            await table
                .getByLabel('Load more', { exact: true })
                .scrollIntoViewIfNeeded()
            await expect(rows).toHaveCount(Math.min(expected, totalRows))
        }
        await expect(deferred).toHaveCount(totalRows)

        async function downloadReport() {
            const downloading = page.waitForEvent('download')
            await page.getByText('Download JSON', { exact: true }).click()
            const download = await downloading
            const stream = await download.createReadStream()
            let text = ''
            for await (const chunk of stream) text += chunk.toString()
            return JSON.parse(text) as {
                hostname: string
                tests: {
                    testName: string
                }[]
            }
        }

        const closedReport = await downloadReport()
        expect.soft(closedReport.hostname).toBe(hostname)
        expect
            .soft(
                closedReport.tests.map(function testName(row) {
                    return row.testName
                })
            )
            .toEqual(
                await rows.getByTestId('table-cell').evaluateAll((cells) => {
                    return cells
                        .filter((cell) => {
                            return cell.dataset.colId === 'test_name'
                        })
                        .map((cell) => {
                            return cell.textContent?.trim() ?? ''
                        })
                })
            )
        await expect.soft(deferred).toHaveCount(totalRows)
        await expect.soft(details.locator('[data-panel-data]')).toHaveCount(0)

        const firstDetails = rows.first().getByTestId('table-row-details')
        await rows.first().getByLabel('Expand row details').click()
        await expect(firstDetails).toBeVisible()
        await expect(firstDetails.locator('[data-panel-data]')).toHaveCount(1)
        const mixedReport = await downloadReport()
        expect.soft(mixedReport).toEqual(closedReport)
        await expect.soft(deferred).toHaveCount(totalRows - 1)
        await expect.soft(details.locator('[data-panel-data]')).toHaveCount(1)
        await expect.soft(firstDetails).toHaveAttribute('data-expanded', '')
    })

    test('cross-tab column changes reload the infinite-scroll layout', async ({
        page,
        testData,
    }, testInfo) => {
        const email = `report-columns-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
        const otherPage = await page.context().newPage()
        let releaseAppend: () => void
        const appendAllowed = new Promise<void>((resolve) => {
            releaseAppend = resolve
        })
        const reportPath = `/screen-test/report/${testData['SCREEN_TEST_WORKFLOW_ID']}/${testData['SCREEN_TEST_HOSTNAME']}`
        await withUserEmail(page, email)
        await withUserEmail(otherPage, email)
        // Hold automatic pagination until the other tab has saved its change.
        await page.route(
            '**/screen-test/report/**',
            async function holdAppend(route) {
                if (
                    new URL(route.request().url()).searchParams.get(
                        'append'
                    ) === '1'
                ) {
                    await appendAllowed
                }
                await route.fallback()
            }
        )
        try {
            await page.goto(`${reportPath}?page_size=10`)
            const grid = page.getByTestId('table-grid').first()
            await expect(grid.getByTestId('table-row').first()).toBeVisible()
            await expect(
                grid
                    .getByTestId('table-header')
                    .getByText('Test Name', { exact: true })
            ).toBeVisible()
            const startTimeSort = grid
                .getByTestId('table-column')
                .filter({ hasText: 'Start Time' })
                .getByTestId('column-sort')
            await startTimeSort.click()
            await expect(startTimeSort).toHaveAttribute('sort', 'ascending')
            await expect(page).toHaveURL((url) => {
                return url.searchParams.has('cursor')
            })
            const firstRowToggle = grid.getByLabel('Expand row details').first()
            const firstRowID = await firstRowToggle.getAttribute('data-row-id')
            expect(firstRowID).toBeTruthy()
            await otherPage.goto(
                `${reportPath}?page_size=${testData['TOTAL_TESTS']}`
            )
            await otherPage.getByLabel('Hide columns', { exact: true }).click()
            const columnMenu = otherPage.getByLabel('Column visibility', {
                exact: true,
            })
            await expect(columnMenu).toHaveCSS('opacity', '1')
            await columnMenu.getByText('Test Name', { exact: true }).click()
            await expect(
                otherPage
                    .getByTestId('table-header')
                    .getByText('Test Name', { exact: true })
            ).toHaveCount(0)

            const refreshed = page.waitForResponse((response) => {
                const url = new URL(response.url())
                return (
                    url.pathname === reportPath &&
                    !url.searchParams.has('append') &&
                    response.request().headers()['hx-request'] === 'true' &&
                    response.ok()
                )
            })
            await page
                .getByLabel('Load more', { exact: true })
                .first()
                .scrollIntoViewIfNeeded()
            releaseAppend!()
            const refreshResponse = await refreshed
            const refreshURL = new URL(refreshResponse.url())
            expect.soft(refreshURL.searchParams.has('cursor')).toBe(false)
            expect.soft(refreshURL.searchParams.get('sort')).toBe('start_time')
            expect.soft(refreshURL.searchParams.get('dir')).toBe('asc')
            await expect
                .soft(firstRowToggle)
                .toHaveAttribute('data-row-id', firstRowID!)
            await expect
                .soft(
                    grid
                        .getByTestId('table-header')
                        .getByText('Test Name', { exact: true })
                )
                .toHaveCount(0)
            await expect
                .soft(
                    grid
                        .getByTestId('table-cell')
                        .and(page.locator('[data-col-id="test_name"]'))
                )
                .toHaveCount(0)
            await expect
                .soft(grid.getByTestId('table-row').first())
                .toBeVisible()
        } finally {
            releaseAppend!()
            await otherPage.close()
        }
    })

    test('page renders with expected structure', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const hostname = testData['SCREEN_TEST_HOSTNAME']
        const totalTests = parseInt(testData['TOTAL_TESTS'], 10)
        if (isNaN(totalTests)) {
            throw new Error('TOTAL_TESTS must be a number')
        }
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        expect(
            hostname,
            'SCREEN_TEST_HOSTNAME must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/report/${workflowId}/${hostname}`)
        await expectPageHeader(page)

        await expect(
            page.getByRole('heading', { name: PAGE_TITLE, level: 1 })
        ).toBeVisible()

        await expect(
            page.getByRole('heading', { name: hostname, level: 2 })
        ).toBeVisible()

        const tableHeader = page.locator('nve-grid-header')
        for (const header of SCREEN_TEST_REPORT_TABLES.mainReport
            .columnHeaders) {
            await expect(tableHeader.getByText(header)).toBeVisible()
        }

        const dataRows = page.locator('nve-grid-row[data-row-index]')
        await expect(dataRows.first()).toBeVisible()

        await expect(page.getByLabel(TEST_STATUS_FILTER_ARIA)).toBeVisible()

        await scrollRowsUntilAtLeast(page, dataRows, totalTests)
        await expect(dataRows).toHaveCount(totalTests)

        const downloadJSON = page.locator('nve-button[data-download-full-json]')
        await downloadJSON.scrollIntoViewIfNeeded()
        await expect(downloadJSON).toBeVisible()

        await page.evaluate(() => {
            window.scrollTo(0, 0)
        })
        await expect(dataRows.first()).toBeVisible()

        const expandRowsIcon = page.locator(
            'nve-icon-button[data-role="subrow-expand-collapse-all"]'
        )
        await expandRowsIcon.click()
        await expect(expandRowsIcon).toHaveAttribute('data-expanded', 'true')

        const { dataRowsInTable, rowsWithPanelData } = await page.evaluate(
            () => {
                const root = document.getElementById('single-node-report-root')
                const tableId = root?.getAttribute('data-table-id')
                const tc = tableId
                    ? document.getElementById(`table-content-${tableId}`)
                    : null
                if (!tc) {
                    return { dataRowsInTable: -1, rowsWithPanelData: -1 }
                }
                const rows = tc.querySelectorAll('nve-grid-row[data-row-index]')
                let n = 0
                rows.forEach((row) => {
                    if (row.querySelector('[data-panel-data]')) {
                        n++
                    }
                })
                return { dataRowsInTable: rows.length, rowsWithPanelData: n }
            }
        )
        expect(dataRowsInTable).toBe(totalTests)
        expect(rowsWithPanelData).toBe(totalTests)

        const { subrowCells, subrowsExpanded } = await page.evaluate(() => {
            const root = document.getElementById('single-node-report-root')
            const tableId = root?.getAttribute('data-table-id')
            const tc = tableId
                ? document.getElementById(`table-content-${tableId}`)
                : null
            if (!tc) {
                return { subrowCells: -1, subrowsExpanded: -1 }
            }
            let cells = 0
            let expanded = 0
            tc.querySelectorAll('nve-grid-row[data-row-index]').forEach(
                (row) => {
                    const sub = row.querySelector(
                        'nve-grid-cell.subrow-content'
                    )
                    if (!sub) {
                        return
                    }
                    cells++
                    if (sub.hasAttribute('data-expanded')) {
                        expanded++
                    }
                }
            )
            return { subrowCells: cells, subrowsExpanded: expanded }
        })
        expect(subrowCells).toBe(totalTests)
        expect(subrowsExpanded).toBe(totalTests)

        const failuresCols = [
            ...SCREEN_TEST_REPORT_TABLES.subrowFailures.columnHeaders,
        ]
        const metricsCols = [
            ...SCREEN_TEST_REPORT_TABLES.subrowMetrics.columnHeaders,
        ]
        const { subrowsWithFailureAndMetricGrids } = await page.evaluate(
            ({
                failuresColumns,
                metricsColumns,
            }: {
                failuresColumns: string[]
                metricsColumns: string[]
            }) => {
                const includesAll = (text: string, cols: string[]) =>
                    cols.every((c) => text.includes(c))
                const root = document.getElementById('single-node-report-root')
                const tableId = root?.getAttribute('data-table-id')
                const tc = tableId
                    ? document.getElementById(`table-content-${tableId}`)
                    : null
                if (!tc) {
                    return { subrowsWithFailureAndMetricGrids: -1 }
                }
                let n = 0
                tc.querySelectorAll('nve-grid-row[data-row-index]').forEach(
                    (row) => {
                        const sub = row.querySelector(
                            'nve-grid-cell.subrow-content'
                        )
                        if (!sub?.hasAttribute('data-expanded')) {
                            return
                        }
                        const scrolls = sub.querySelectorAll(
                            '.single-node-detail-table-scroll'
                        )
                        if (scrolls.length < 2) {
                            return
                        }
                        const t0 = scrolls[0].textContent ?? ''
                        const t1 = scrolls[1].textContent ?? ''
                        if (
                            includesAll(t0, failuresColumns) &&
                            includesAll(t1, metricsColumns)
                        ) {
                            n++
                        }
                    }
                )
                return { subrowsWithFailureAndMetricGrids: n }
            },
            { failuresColumns: failuresCols, metricsColumns: metricsCols }
        )
        expect(subrowsWithFailureAndMetricGrids).toBe(totalTests)

        const { panelDataErrors } = await page.evaluate(
            ({ testNameColumnId }: { testNameColumnId: string }) => {
                const errors: string[] = []
                const esc = (s: string) =>
                    s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
                const root = document.getElementById('single-node-report-root')
                const tableId = root?.getAttribute('data-table-id')
                const tc = tableId
                    ? document.getElementById(`table-content-${tableId}`)
                    : null
                if (!tc) {
                    return { panelDataErrors: ['table content not found'] }
                }
                tc.querySelectorAll('nve-grid-row[data-row-index]').forEach(
                    (row, idx) => {
                        const nameCell = row.querySelector(
                            `[data-col-id="${testNameColumnId}"]`
                        )
                        const nameFromCol = (nameCell?.textContent ?? '').trim()
                        const panelEl = row.querySelector('[data-panel-data]')
                        if (!panelEl) {
                            errors.push(`row ${idx}: missing [data-panel-data]`)
                            return
                        }
                        let data: {
                            testName?: string
                            metrics?: { name: string }[]
                            failures?: { testStep: string }[]
                        }
                        try {
                            data = JSON.parse(
                                panelEl.getAttribute('data-panel-data') || '{}'
                            )
                        } catch {
                            errors.push(
                                `row ${idx}: invalid JSON in data-panel-data`
                            )
                            return
                        }
                        const testName = data.testName ?? ''
                        if (nameFromCol && nameFromCol !== testName) {
                            errors.push(
                                `row ${idx}: column ${testNameColumnId} "${nameFromCol}" !== panel testName "${testName}"`
                            )
                        }
                        if (!testName) {
                            errors.push(`row ${idx}: empty panel testName`)
                            return
                        }

                        const metricRe = new RegExp(
                            `^${esc(testName)}-metric-\\d+$`
                        )
                        for (const m of data.metrics ?? []) {
                            if (!metricRe.test(m.name)) {
                                errors.push(
                                    `row ${idx} (${testName}): metric name "${m.name}" not ${testName}-metric-*`
                                )
                            }
                        }

                        const stepPrefix = `${testName}-`
                        for (const f of data.failures ?? []) {
                            const step = f.testStep ?? ''
                            if (
                                !step.startsWith(stepPrefix) ||
                                step === stepPrefix
                            ) {
                                errors.push(
                                    `row ${idx} (${testName}): failure testStep "${step}" not ${testName}-*`
                                )
                            }
                        }
                    }
                )
                return { panelDataErrors: errors }
            },
            {
                testNameColumnId:
                    SCREEN_TEST_REPORT_TABLES.mainReport.testNameColumnId,
            }
        )
        expect(panelDataErrors).toEqual([])

        await takeScreenshot(page, testInfo)
    })

    test('metrics report (per-test mode) shows metric columns and data rows', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const testName = testData['METRICS_REPORT_PER_TEST_NAME']
        expect(workflowId, 'workflow id from seed').toBeTruthy()
        expect(testName, 'per-test metric report name from seed').toBeTruthy()

        await page.goto(
            `/screen-test/report/${workflowId}/MNST/${encodeURIComponent(testName)}`
        )
        await expectPageHeader(page)
        await expect(
            page.getByRole('heading', {
                name: testName,
                level: 2,
                exact: true,
            })
        ).toBeVisible()

        await expect(page.locator('#multi-node-throughput-matrix')).toHaveCount(
            0
        )

        const tableRoot = page.locator(METRICS_REPORT_TABLE_SHELL).first()
        const header = tableRoot.locator('nve-grid-header').first()
        for (const h of SCREEN_TEST_REPORT_TABLES.metricsReportPerTest
            .columnHeaders) {
            await expect(header.getByText(h, { exact: true })).toBeVisible()
        }
        const dataRows = tableRoot.locator('nve-grid-row[data-row-index]')
        await expect(dataRows.first()).toBeVisible()
        await expect(dataRows).toHaveCount(3)
    })

    test('metrics report (per-host mode) shows host columns, data row, and throughput matrix', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const testName = testData['METRICS_REPORT_PER_HOST_NAME']
        expect(workflowId, 'workflow id from seed').toBeTruthy()
        expect(testName, 'per-host metric report name from seed').toBeTruthy()

        await page.goto(
            `/screen-test/report/${workflowId}/MNST/${encodeURIComponent(testName)}`
        )
        await expectPageHeader(page)
        await expect(
            page.getByRole('heading', {
                name: testName,
                level: 2,
                exact: true,
            })
        ).toBeVisible()

        const throughputMatrix = page.locator('#multi-node-throughput-matrix')
        await expect(throughputMatrix).toBeVisible()
        const matrixRows = throughputMatrix.locator('nve-grid-row')
        await expect(matrixRows.first()).toBeVisible()
        await expect(matrixRows).toHaveCount(2)
        await expect(
            throughputMatrix.locator('nve-grid-header').first()
        ).toBeVisible()

        const tableRoot = page.locator(METRICS_REPORT_TABLE_SHELL).first()
        const header = tableRoot.locator('nve-grid-header').first()
        for (const h of SCREEN_TEST_REPORT_TABLES.metricsReportPerHost
            .columnHeaders) {
            await expect(header.getByText(h, { exact: true })).toBeVisible()
        }
        const dataRows = tableRoot.getByTestId('table-row')
        await expect(dataRows).toHaveCount(1)
        const details = dataRows.first().getByTestId('table-row-details')
        await expect.soft(details.locator('[data-panel-data]')).toHaveCount(0)
        await dataRows.first().getByLabel('Expand row details').click()
        await expect(details).toBeVisible()
        await expect.soft(details.locator('[data-panel-data]')).toHaveCount(1)
        await expect
            .soft(details.getByText('Metric Name', { exact: true }))
            .toBeVisible()
    })

    test('metrics report (per-host): hash + expand_subrow deep link targets row and expands sub-row', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const testName = testData['METRICS_REPORT_PER_HOST_NAME']
        expect(workflowId).toBeTruthy()
        expect(testName).toBeTruthy()

        const basePath = `/screen-test/report/${workflowId}/MNST/${encodeURIComponent(testName)}`
        await page.goto(basePath)
        await expectPageHeader(page)

        const copyAnchor = page
            .locator('#screentest-metrics-report-page-root')
            .locator('[data-metrics-copy-row-link]')
            .first()
        await expect(copyAnchor).toBeVisible()
        const rowAnchorId = await copyAnchor.getAttribute(
            'data-metrics-row-anchor'
        )
        expect(rowAnchorId, 'permalink id on copy control').toBeTruthy()

        const pairHostname = 'nvl-a → nvl-b'
        const expand = encodeURIComponent(JSON.stringify([pairHostname]))
        const hash = encodeURIComponent(rowAnchorId!)
        await page.goto(`${basePath}?expand_subrow=${expand}#${hash}`)

        await expect(
            page
                .locator('#screentest-metrics-report-page-root')
                .locator(`[id="${rowAnchorId}"]`)
        ).toBeVisible()

        const dataRow = page
            .locator(METRICS_REPORT_TABLE_SHELL)
            .locator('nve-grid-row[data-row-index]')
            .first()
        await expect(
            dataRow.locator('nve-grid-cell.subrow-content[data-expanded]')
        ).toBeVisible()
    })

    test('buttons with links use semantic anchor tags (not onclick)', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const hostname = testData['SCREEN_TEST_HOSTNAME']
        await page.goto(`/screen-test/report/${workflowId}/${hostname}`)

        // Verify "View JSON" button uses <a> tag inside nve-button (if exists)
        const viewJSONButton = page.locator('nve-button:has(a[href*="/json"])')
        if ((await viewJSONButton.count()) > 0) {
            const anchor = viewJSONButton.first().locator('a')
            await expect(anchor).toHaveAttribute(
                'href',
                /\/screen-test\/results\/.*\/json/
            )
            // Ensure no onclick attribute (regression test)
            const hasOnclick = await anchor.evaluate((el) =>
                el.hasAttribute('onclick')
            )
            expect(hasOnclick).toBe(false)
        }
    })

    test('detailed report groups artifacts by linked test name and uses semantic download anchors', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const expectedLabel = testData['EXPECTED_ARTIFACT_GROUP_LABEL']
        expect(workflowId).toBeTruthy()
        expect(
            expectedLabel,
            'EXPECTED_ARTIFACT_GROUP_LABEL must be seeded by test setup'
        ).toBeTruthy()

        await page.goto(`/screen-test/report/${workflowId}`)

        // Per-node artifacts section is wrapped in an outer nve-accordion that
        // starts collapsed; expand it to expose the inner per-test accordions.
        const outerArtifacts = page.getByTestId('artifacts-section').first()
        await expect(outerArtifacts).toBeVisible()
        await outerArtifacts.locator('nve-accordion-header').first().click()

        const artifactsGroup = page
            .locator('[data-artifacts-accordion]')
            .first()
        await expect(artifactsGroup).toBeAttached()

        const allArtifactsDownload = outerArtifacts.locator(
            'nve-button[aria-label="Download all artifacts"]'
        )
        await expect
            .soft(allArtifactsDownload)
            .toContainText('Download all artifacts')
        await expect.soft(allArtifactsDownload).toBeEnabled()

        // Per-test accordion header equals the linked test name from
        // screentest_run_results — pins the result_id linkage plus the
        // template's $group.Label binding.
        const labeledAccordion = artifactsGroup
            .locator('nve-accordion')
            .filter({ hasText: expectedLabel })
            .first()
        await expect(
            labeledAccordion.locator('nve-accordion-header')
        ).toContainText(expectedLabel)
        const groupArtifactsDownload = labeledAccordion.locator(
            `nve-button[aria-label="Download ${expectedLabel} artifacts"]`
        )
        await expect
            .soft(groupArtifactsDownload)
            .toContainText(`Download ${expectedLabel} artifacts`)
        await expect.soft(groupArtifactsDownload).toBeEnabled()

        // Expand the labeled accordion and verify the download chip uses
        // a semantic <a> rather than onclick.
        await labeledAccordion.locator('nve-accordion-header').click()
        const downloadAnchor = labeledAccordion
            .locator(
                'a[href*="/run-artifacts/"][href*="/download"]:has(nve-icon-button[icon-name="download"])'
            )
            .first()
        await expect(downloadAnchor).toHaveAttribute(
            'href',
            /\/screen-test\/run-artifacts\/.*\/download/
        )
        const anchorHasOnclick = await downloadAnchor.evaluate((el) =>
            el.hasAttribute('onclick')
        )
        expect(anchorHasOnclick).toBe(false)
    })

    test('detailed report renders run extensions in an expandable JSON block', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const marker = testData['SCREEN_TEST_EXTENSIONS_MARKER']
        expect(workflowId, 'workflow id from seed').toBeTruthy()
        expect(
            marker,
            'SCREEN_TEST_EXTENSIONS_MARKER must be seeded by test setup'
        ).toBeTruthy()

        await page.goto(`/screen-test/report/${workflowId}`)

        // Only the one seeded summary carries extensions, so the section is
        // rendered for exactly one block and absent from the others.
        const extensionsSection = page.getByTestId('extensions-section')
        await expect(extensionsSection).toHaveCount(1)
        await expect(extensionsSection).toBeVisible()

        // Starts collapsed (behavior-expand); expand to reveal the JSON block.
        await extensionsSection.locator('nve-accordion-header').first().click()
        await expect(extensionsSection.locator('nve-codeblock')).toContainText(
            marker
        )
        await expect(
            extensionsSection.locator(
                'nve-copy-button[aria-label="Copy extensions JSON"]'
            )
        ).toBeVisible()

        await takeScreenshot(page, testInfo)
    })
})
