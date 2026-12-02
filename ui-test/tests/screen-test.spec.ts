// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'
import { expectPageHeader } from '@/utils/assertions'
import { expectTable } from '@/utils/assertions'
import type { Page, Locator } from '@playwright/test'

const nodeRegex = /node-[A-Z]-\d+/
const numTopologyBlocks = 2

function startScreenTestButton(page: Page): Locator {
    return page
        .locator('nve-button[type="submit"]')
        .filter({ hasText: /Start Screen Test/i })
}

/** Select a validator entrypoint on /screen-test/new by its (unique) script name. */
async function selectScreenTestValidator(
    page: Page,
    scriptName: string
): Promise<void> {
    const entrypointSelect = page
        .getByText(/select screen test validation workflow/i)
        .locator('..')
        .locator('select')
        .first()
    await expect(entrypointSelect).toBeVisible()
    const value = await entrypointSelect
        .locator('option', { hasText: scriptName })
        .getAttribute('value')
    expect(value).toBeTruthy()
    await entrypointSelect.selectOption(value)
}

function tagsAddButton(tagsSection: Locator): Locator {
    return tagsSection.locator('nve-button').filter({ hasText: /^Add$/ })
}

/** `nve-button` reflects `disabled` on the host; Playwright's toBeDisabled() targets native controls / aria-disabled. */
async function expectTagsAddDisabled(
    addButton: Locator,
    disabled: boolean
): Promise<void> {
    if (disabled) {
        await expect(addButton).toHaveAttribute('disabled')
    } else {
        await expect(addButton).not.toHaveAttribute('disabled')
    }
}

/** TagsInput portals the Add-button tooltip to `document.body`. */
function tagsAddFormatTooltip(page: Page): Locator {
    return page.locator('[role="tooltip"]').filter({ hasText: /Format:/ })
}

function tagsAddLimitTooltip(page: Page, maxTags: number): Locator {
    return page.locator('[role="tooltip"]').filter({
        hasText: new RegExp(`Maximum of ${maxTags} tags reached`, 'i'),
    })
}

// Helper to verify waffle cell tooltip behavior
async function expectWaffleCellTooltip(
    page: Page,
    tooltipSelector: string
): Promise<void> {
    const waffleCell = page.locator('waffle-chart .waffle-cell').first()
    await expect.soft(waffleCell).toBeVisible()

    await waffleCell.hover()

    const tooltip = page.locator(tooltipSelector)
    await expect.soft(tooltip).toBeVisible()
    await expect.soft(tooltip).toContainText(nodeRegex)

    const badge = tooltip.locator('nve-badge')
    await expect.soft(badge).toBeVisible()
}

// Helper to verify waffle cell highlight on hover
async function expectWaffleCellHighlight(page: Page): Promise<void> {
    const waffleCell = page.locator('waffle-chart .waffle-cell').first()
    await expect.soft(waffleCell).toBeVisible()

    await waffleCell.hover()

    const outline = await waffleCell.evaluate((el) => {
        const style = window.getComputedStyle(el)
        return {
            outlineWidth: style.outlineWidth,
            outlineStyle: style.outlineStyle,
        }
    })

    expect.soft(outline.outlineWidth).toBe('2px')
    expect.soft(outline.outlineStyle).toBe('solid')
}

// Helper to verify waffle cell click navigates to node view page
async function expectWaffleCellLink(
    page: Page,
    cell: Locator,
    urlPattern: RegExp
): Promise<void> {
    await expect.soft(cell).toBeVisible()

    const originalUrl = page.url()
    await cell.click()
    await page.waitForURL(urlPattern)
    expect.soft(page.url()).toMatch(urlPattern)

    // Navigate back so subsequent assertions are unaffected
    await page.goto(originalUrl)
    await page.waitForLoadState('networkidle')
}

async function expectExactlyOneWaffleStyleElement(page: Page): Promise<void> {
    // only one of these should exist in the DOM
    const styleElements = await page.locator('style#waffle-style').all()
    expect.soft(styleElements.length).toBe(1)
}

test.describe('Cluster Status', () => {
    test('page renders as expected', async ({ page }) => {
        await page.goto('/screen-test/cluster-status')
        await expectPageHeader(page)

        // page loads and shows title
        await expect.soft(page.locator('h1')).toContainText('Cluster Status')

        // waffle style element is present
        await expectExactlyOneWaffleStyleElement(page)

        // displays legend with status colors
        const legend = page.locator('nve-card-header:has-text("Legend")')
        await expect.soft(legend).toBeVisible()

        const colorSquares = page.locator('.legend-color-square')
        const colorSquareCount = await colorSquares.count()
        // Should have at least 5 status types (passed, failed, running, skipped, canceled, unknown)
        expect.soft(colorSquareCount).toBeGreaterThanOrEqual(5)

        async function examineSquare(square: Locator) {
            await expect.soft(square).toBeVisible()
            const bbox = await square.boundingBox()
            expect.soft(bbox).toBeDefined()
            expect(bbox).not.toBeNull()
            expect.soft(bbox!.width).toBeGreaterThanOrEqual(10)
            expect.soft(bbox!.height).toBeGreaterThanOrEqual(10)
        }

        const promises: Promise<void>[] = []
        for (let i = 0; i < colorSquareCount; i++) {
            const square = colorSquares.nth(i)
            const result = examineSquare(square)
            promises.push(result)
        }
        void Promise.all(promises)

        const waffleCharts = page.locator('waffle-chart')
        const chartCount = await waffleCharts.count()
        // Should have 1 chart (test-cluster-1 only)
        expect.soft(chartCount).toBe(1)

        // displays cluster data when seeded
        const waffleSection = page.locator('#waffle')
        const waffleCells = page.locator('waffle-chart .waffle-cell')
        // Cells render after waffle-chart's requestAnimationFrame pass
        await expect.soft(waffleCells).toHaveCount(8, { timeout: 15_000 })
        await expect.soft(waffleSection).toBeVisible()

        const cards = page.locator('nve-card')
        await expect.soft(cards.first()).toBeVisible()

        // waffle cell shows tooltip on hover
        await expectWaffleCellTooltip(page, '#waffle-tooltip')

        // waffle cell highlights on hover
        await expectWaffleCellHighlight(page)

        // waffle cell navigates to node view on click
        await expectWaffleCellLink(
            page,
            waffleCells.first(),
            new RegExp(/\/screen-test\/node\//.source + nodeRegex.source)
        )
    })

    test('stuck-RUNNING event is shown as unknown, not running', async ({
        page,
    }) => {
        await page.goto('/screen-test/cluster-status')
        await expectPageHeader(page)

        const clusterCard = page
            .locator('nve-card')
            .filter({ has: page.locator('waffle-chart') })
        const cardHeader = clusterCard.locator('nve-card-header')
        await expect.soft(cardHeader).not.toContainText('running')
        await expect.soft(cardHeader).toContainText('unknown')
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/screen-test/cluster-status')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })
})

test.describe('Topology Table', () => {
    test('page renders as expected', async ({ page }) => {
        await page.goto('/screen-test/cluster-topology')
        await expectPageHeader(page)

        // page loads and shows title
        await expect
            .soft(page.locator('h1'))
            .toContainText('Latest Screen Test State by Topology Block')

        // waffle style element is present
        await expectExactlyOneWaffleStyleElement(page)

        // displays table with column headers
        const header = page.locator('nve-grid-header')
        await expect
            .soft(header.getByText('Block', { exact: true }))
            .toBeVisible()
        await expect
            .soft(
                page
                    .locator('#table-content-screentest-topology-table')
                    .locator('nve-grid-header')
                    .getByText('Nodes', { exact: true })
            )
            .toBeVisible()

        // table and rows are present
        await expectTable(page)

        const rows = page.locator('nve-grid > nve-grid-row')
        const rowCount = await rows.count()
        expect.soft(rowCount).toBe(numTopologyBlocks)
        for (let i = 0; i < rowCount; i++) {
            const row = rows.nth(i)
            await expect.soft(row).toBeVisible()
        }

        const blockColumnCells = rows.locator(
            'nve-grid-cell[data-col-id="block"]'
        )
        // Display name is the DomainName extracted by regex. Seed inserts
        // node-B at Index 0 and node-A at Index 1, so this positional
        // assertion confirms blocks are sorted by DisplayName, not Index.
        await expect.soft(blockColumnCells).toHaveText([/node-A\b/, /node-B\b/])

        // waffle cell shows tooltip on hover
        await expectWaffleCellTooltip(page, '#nodes-tooltip')

        // waffle cell highlights on hover
        await expectWaffleCellHighlight(page)

        // waffle cell navigates to node view on click
        const firstCell = page.locator('waffle-chart .waffle-cell').first()
        await expectWaffleCellLink(
            page,
            firstCell,
            new RegExp(/\/screen-test\/node\//.source + nodeRegex.source)
        )

        // each topology block has waffle cells for its nodes
        const waffleCharts = page.locator('waffle-chart')
        const chartCount = await waffleCharts.count()
        // Should have 2 charts (one per topology block: block-a, block-b)
        expect.soft(chartCount).toBe(numTopologyBlocks)

        for (let i = 0; i < chartCount; i++) {
            const chart = waffleCharts.nth(i)
            const cells = chart.locator('.waffle-cell')
            const cellCount = await cells.count()
            expect.soft(cellCount).toBeGreaterThan(0)
        }
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/screen-test/cluster-topology')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })
})

test.describe('Screen Test URL Redirects', () => {
    test('cluster-overview redirects to cluster-status', async ({ page }) => {
        await page.goto('/screen-test/cluster-overview')
        await page.waitForURL('**/screen-test/cluster-status**')
        await expectPageHeader(page)
    })

    test('topology-table redirects to cluster-topology', async ({ page }) => {
        await page.goto('/screen-test/topology-table')
        await page.waitForURL('**/screen-test/cluster-topology**')
        await expectPageHeader(page)
    })
})

test.describe('Screen Test Form', () => {
    test('form loads with available options', async ({ page }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        // Wait for the form to be fully loaded
        await page.waitForSelector('select', { state: 'visible' })

        await test.step('entrypoint dropdown populated and validation workflow modes are present', async () => {
            // Check that validation workflow tabs are present
            const latestScriptTab = page.getByText('Latest Script', {
                exact: true,
            })
            await expect(latestScriptTab).toBeVisible()

            const explicitScriptIdTab = page.getByText(
                'Explicit Script Version (Script ID)',
                { exact: true }
            )
            await expect(explicitScriptIdTab).toBeVisible()

            // Find the entrypoint select by looking for the label text and then the select in the same container
            const entrypointLabel = page.getByText(
                /select screen test validation workflow/i
            )
            await expect(entrypointLabel).toBeVisible()

            // Get the select that's in the same parent container as the label
            const entrypointSelect = entrypointLabel
                .locator('..')
                .locator('select')
                .first()
            await expect(entrypointSelect).toBeVisible()

            // Wait for the second option to exist (first is default, second is actual entrypoint)
            await expect(
                entrypointSelect.locator('option').nth(1)
            ).toBeAttached()
            const optionCount = await entrypointSelect.locator('option').count()
            expect(optionCount).toBeGreaterThanOrEqual(2)

            // Click start screen test button and expect error message for missing validation workflow
            const startButton = startScreenTestButton(page)
            await startButton.click()
            await expect(
                page.getByText(/please select a validation workflow/i)
            ).toBeVisible()

            // Select a validation and assert error message disappears
            await entrypointSelect.selectOption({ index: 1 })
            const validationError = page.getByText(
                /please select a validation workflow/i
            )
            await expect(validationError).toBeHidden()

            // Switch to explicit script id tab
            await explicitScriptIdTab.click()
            const scriptIdInput = page.getByLabel(/script id/i)
            await expect(scriptIdInput).toBeVisible()

            // Expect info hint to be visible
            const infoHint = page.getByText(/script explorer/i)
            await expect(infoHint).toBeVisible()

            await withExpectedConsoleErrors(
                page,
                async () => {
                    // Fill in a dummy script id and expect error message
                    await scriptIdInput.fill('dummy-script-id')
                    const scriptIdError = page.getByText(
                        /no entrypoints found for the given script id/i
                    )
                    await expect(scriptIdError).toBeVisible()

                    // Click start screen test button and expect error message still remains
                    await startButton.click()
                    await expect(scriptIdError).toBeVisible()

                    // remove the script id and assert error message disappears
                    await scriptIdInput.fill('')
                    await expect(scriptIdError).toBeHidden()

                    // Click start screen test button and expect another error message to appear
                    await startButton.click()
                    await expect(
                        page.getByText(
                            /please enter a script id to load available entrypoints/i
                        )
                    ).toBeVisible()

                    // Fill in the script id and assert the error message above disappears
                    await scriptIdInput.fill('dummy-script-id')
                    await expect(scriptIdError).toBeHidden()
                },
                { expectedHttpStatuses: [400] }
            )

            const scriptInfoSection = page
                .getByText(/script information/i)
                .locator('..')
                .locator('..')

            // expect script info to be populated with the expected values
            const expectScriptInfo = async (expected: {
                scriptId: string
                createdBy: string
                tags: RegExp
            }) => {
                await expect
                    .soft(scriptInfoSection)
                    .toContainText(
                        new RegExp(`script id: ${expected.scriptId}`, 'i')
                    )
                await expect
                    .soft(scriptInfoSection)
                    .toContainText(/script name: ui_test.star/i)
                await expect
                    .soft(scriptInfoSection)
                    .toContainText(/created at: 2026-02-27T12:00:00Z/i)
                await expect
                    .soft(scriptInfoSection)
                    .toContainText(new RegExp(expected.createdBy, 'i'))
                await expect
                    .soft(scriptInfoSection)
                    .toContainText(expected.tags)
            }

            const availableEntrypoints = page.getByLabel(
                /available entrypoints/i
            )
            const selectEntrypointError = page.getByText(
                /please select an entrypoint/i
            )

            await scriptIdInput.fill('11111111-1111-1111-1111-111111111111')
            await expectScriptInfo({
                scriptId: '11111111-1111-1111-1111-111111111111',
                createdBy: 'valid-user-1',
                tags: /tag1/,
            })
            await expect(availableEntrypoints).toBeVisible()
            const options1 = availableEntrypoints
                .locator('..')
                .getByRole('option')
            await expect(options1.first()).toContainText(
                /screen_test_simple_test/i
            )

            // Not selecting a script id should show an error message
            await startButton.click()
            await expect(selectEntrypointError).toBeVisible()

            await scriptIdInput.fill('22222222-2222-2222-2222-222222222222')
            await expectScriptInfo({
                scriptId: '22222222-2222-2222-2222-222222222222',
                createdBy: 'valid-user-2',
                tags: /tag2tag3tag4/,
            })
            await expect(availableEntrypoints).toBeVisible()
            const options2 = availableEntrypoints
                .locator('..')
                .getByRole('option')
            await expect(options2).toHaveCount(2)
            const [name1, name2] = await Promise.all([
                options2.nth(0).textContent(),
                options2.nth(1).textContent(),
            ])
            const expectedNames = ['screen_test_test1', 'screen_test_test2']
            expect.soft(expectedNames).toContain(name1)
            expect.soft(expectedNames).toContain(name2)
            expect.soft(name1).not.toBe(name2)

            // Not selecting an entrypoint should show an error message
            await startButton.click()
            await expect(selectEntrypointError).toBeVisible()

            // select the first entrypoint and click start
            await options2.nth(0).click()
            await startButton.click()
            await expect(selectEntrypointError).toBeHidden()
        })

        await test.step('reservation dropdown shows active reservations', async () => {
            // Node selection uses nve-tabs-item (not a native button / role may vary).
            const slurmQueryTab = page
                .locator('nve-tabs-item')
                .filter({ hasText: /^SLURM Query$/ })
            await expect(slurmQueryTab).toBeVisible()
            await slurmQueryTab.click()

            // Check if the reservation dropdown exists and is visible
            // It may not always be present depending on data availability
            const reservationSelect = page.getByLabel('SLURM Reservation')
            const count = await reservationSelect.count()

            if (count > 0) {
                const isVisible = await reservationSelect.isVisible()
                if (isVisible) {
                    // If visible, verify it has at least the default option
                    const optionCount = await reservationSelect
                        .locator('option')
                        .count()
                    expect(optionCount).toBeGreaterThanOrEqual(1)
                }
            }
            // If the dropdown doesn't exist, that's okay - it might not be rendered
            // if there are no reservations available for the selected cluster
        })
    })

    test('launch args config renders grouped, per-type controls', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)
        await selectScreenTestValidator(page, 'launch_args.star')

        await expect(
            page.getByRole('heading', { name: 'Launch Arguments' })
        ).toBeVisible()

        const launchArgsCard = page.locator('nve-card').filter({
            has: page.getByRole('heading', { name: 'Launch Arguments' }),
        })

        await test.step('sections render in order-hint order (Tuning=5 < SNST=10 < FAST, Other last)', async () => {
            // Each group is a collapsible <details><summary>; scope to the summary so
            // we don't collide with arg labels that share text (e.g. the "FAST" group
            // vs the "fast link mode" arg label). nth() asserts the rendered order.
            await expect(
                launchArgsCard.locator('summary').nth(0)
            ).toContainText('Tuning')
            await expect(
                launchArgsCard.locator('summary').nth(1)
            ).toContainText('SNST tests')
            await expect(
                launchArgsCard.locator('summary').nth(2)
            ).toContainText('FAST')
            await expect(
                launchArgsCard.locator('summary').nth(3)
            ).toContainText('Other')
        })

        await test.step('per-type controls', async () => {
            // boolean -> checkbox (arg-name label: underscores become spaces in the DOM;
            // capitalization is CSS-only, so match the lowercase DOM text)
            await expect(page.getByText(/^enable eud$/i)).toBeVisible()

            // choices + multi -> checkbox set with VALUES rendered verbatim
            await expect(page.getByText('dgemm', { exact: true })).toBeVisible()
            await expect(page.getByText('nccl', { exact: true })).toBeVisible()

            // choices -> a <select> exposing the choice options
            await expect(
                page.getByRole('option', { name: 'in-rack' })
            ).toBeAttached()

            // empty default not in choices -> leading (unset) option
            await expect(
                page.getByRole('option', { name: '(unset)' })
            ).toBeAttached()
        })

        await test.step('multiline + placeholder hints', async () => {
            // multiline forces a textarea even with an EMPTY default (the flag,
            // not the long-default heuristic, selects the branch) and carries
            // its placeholder
            await expect(
                launchArgsCard.getByPlaceholder(
                    '# paste the contract document (TOML)'
                )
            ).toBeVisible()

            // a plain input renders its placeholder attribute
            await expect(
                launchArgsCard.getByPlaceholder(
                    'inherited from the cluster stamp'
                )
            ).toBeVisible()
        })
    })

    test('launch args without groups render as a flat grid', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)
        await selectScreenTestValidator(page, 'flat_args.star')

        await expect(
            page.getByRole('heading', { name: 'Launch Arguments' })
        ).toBeVisible()

        const launchArgsCard = page.locator('nve-card').filter({
            has: page.getByRole('heading', { name: 'Launch Arguments' }),
        })

        // No metadata declares groups, so the form falls back to one flat grid with
        // no collapsible <details> sections...
        await expect(launchArgsCard.locator('summary')).toHaveCount(0)
        // ...while the args themselves still render.
        await expect(page.getByText(/^iterations$/i)).toBeVisible()
        await expect(page.getByText(/^verbose$/i)).toBeVisible()
    })

    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })
})

test.describe('Screen Test - Dynamic page screenshots', () => {
    test('screenshot test status page', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/status/${workflowId}`)
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)

        // Click on the Workflow Arguments section
        const workflowArgumentsSection = page.getByText(/workflow arguments/i)
        await workflowArgumentsSection.click()

        // Verify Script ID is present
        const scriptId = page.getByText(/script id/i)
        await expect(scriptId).toBeVisible()

        // Verify Script Created At is present
        const scriptCreatedAt = page.getByText(/script created at/i)
        await expect(scriptCreatedAt).toBeVisible()

        // Verify Script Created By is present
        const scriptCreatedBy = page.getByText(/script created by/i)
        await expect(scriptCreatedBy).toBeVisible()
    })

    test('screenshot test status phase detail', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        const phaseNum = testData['SCREEN_TEST_PHASE_NUM'] ?? '1'
        await page.goto(`/screen-test/status/${workflowId}/phase/${phaseNum}`)
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })

    test('screenshot test report page', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/report/${workflowId}`)
        // The report page may render multiple nve-page-header elements (nested view);
        // use .first() to avoid strict-mode violation.
        await expect(page.locator('nve-page-header').first()).toBeVisible()

        await test.step('artifact UI links to view + download endpoints', async () => {
            const artifactId = testData['SCREEN_TEST_ARTIFACT_ID']
            const artifactName = testData['SCREEN_TEST_ARTIFACT_NAME']
            expect(
                artifactId,
                'SCREEN_TEST_ARTIFACT_ID must be seeded by test setup'
            ).toBeTruthy()
            expect(
                artifactName,
                'SCREEN_TEST_ARTIFACT_NAME must be seeded by test setup'
            ).toBeTruthy()

            const viewLink = page.getByLabel(`View ${artifactName}`)
            await viewLink.scrollIntoViewIfNeeded()
            await expect(viewLink).toBeVisible()
            await expect(viewLink).toHaveAttribute(
                'href',
                `/screen-test/run-artifacts/${artifactId}/view`
            )

            // Download icon is a button, not a link, so just assert it's
            // present and labeled — the actual download flow is covered by
            // Go unit tests, and asserting the inline onclick string would
            // couple the test to the implementation.
            const downloadIcon = page.getByLabel(`Download ${artifactName}`)
            await expect(downloadIcon).toBeVisible()
        })

        await takeScreenshot(page, testInfo)
    })

    test('clicking artifact badge renders inline JSON', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        const artifactId = testData['SCREEN_TEST_ARTIFACT_ID']
        const artifactName = testData['SCREEN_TEST_ARTIFACT_NAME']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        expect(
            artifactId,
            'SCREEN_TEST_ARTIFACT_ID must be seeded by test setup'
        ).toBeTruthy()
        expect(
            artifactName,
            'SCREEN_TEST_ARTIFACT_NAME must be seeded by test setup'
        ).toBeTruthy()

        const fakeJson = JSON.stringify(
            {
                summary: { passed: 12, failed: 1, skipped: 0 },
                first_failure: 'nccl_all_reduce timed out on rank 2',
            },
            null,
            2
        )
        await page
            .context()
            .route(
                new RegExp(
                    `/screen-test/run-artifacts/${artifactId}/view(?:\\?|$)`
                ),
                async (route) => {
                    await route.fulfill({
                        status: 200,
                        headers: {
                            'Content-Type': 'application/json',
                            'Content-Disposition': `inline; filename="${artifactName}"`,
                            'X-Content-Type-Options': 'nosniff',
                            'Content-Security-Policy': "default-src 'none'",
                            'Cache-Control': 'private, no-cache',
                        },
                        body: fakeJson,
                    })
                }
            )

        await page.goto(`/screen-test/report/${workflowId}`)
        await expect(page.locator('nve-page-header').first()).toBeVisible()

        const viewLink = page.getByLabel(`View ${artifactName}`)
        await viewLink.scrollIntoViewIfNeeded()

        // The view link is a same-origin anchor with no target="_blank", so it
        // navigates in place rather than opening a new tab.
        await viewLink.click()
        await page.waitForLoadState('domcontentloaded')

        await expect(page).toHaveURL(
            new RegExp(`/screen-test/run-artifacts/${artifactId}/view(?:\\?|$)`)
        )
        await expect(page.locator('body')).toContainText(
            'nccl_all_reduce timed out on rank 2'
        )

        await takeScreenshot(page, testInfo)
    })

    test('no truncation banner on report page in normal operation', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/report/${workflowId}`)
        await expect(page.locator('nve-page-header').first()).toBeVisible()
        // Truncation banner should NOT appear when all summaries are fetched successfully.
        await expect
            .soft(
                page.locator('nve-alert').filter({ hasText: 'Partial Results' })
            )
            .not.toBeVisible()
    })

    test('report filter bar is visible when results exist', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/report/${workflowId}`)
        await expect(page.locator('nve-page-header').first()).toBeVisible()

        // The filter bar form should be visible when results data exists.
        const filterForm = page.locator('form[method="get"]')
        await expect(filterForm).toBeVisible()

        // "All" and seeded test-type links should be present in the filter bar.
        const allButton = filterForm.locator('nve-button', {
            hasText: 'All',
        })
        await expect.soft(allButton).toBeVisible()
        const allLink = filterForm.locator('a').filter({ hasText: 'All' })
        await expect.soft(allLink).toHaveAttribute('href', '?')

        const snstLink = filterForm.locator('a').filter({ hasText: 'SNST' })
        await expect.soft(snstLink).toHaveAttribute('href', '?testType=SNST')

        // The default state should not round-trip an active testType filter.
        await expect
            .soft(filterForm.locator('input[name="testType"]'))
            .toHaveCount(0)

        // The test name input should be present.
        const testNameInput = filterForm.locator('input[name="testName"]')
        await expect.soft(testNameInput).toBeVisible()

        // The Apply button should be present.
        const applyButton = filterForm.locator('nve-button[type="submit"]', {
            hasText: 'Apply',
        })
        await expect.soft(applyButton).toBeVisible()
    })

    test('report filter by testType preserves filter state and shows the target section', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()

        // Load with testType=SNST filter.
        await page.goto(`/screen-test/report/${workflowId}?testType=SNST`)
        await expect(page.locator('nve-page-header').first()).toBeVisible()

        // The filter bar should still be visible.
        const filterForm = page.locator('form[method="get"]')
        await expect.soft(filterForm).toBeVisible()

        expect
            .soft(page.url())
            .toContain(`/screen-test/report/${workflowId}?testType=SNST`)

        // The active testType should round-trip through the form and target section.
        await expect
            .soft(filterForm.locator('input[name="testType"]'))
            .toHaveValue('SNST')
        await expect.soft(page.locator('#section-SNST')).toBeVisible()

        // The "All" link should clear the testType filter instead of preserving it.
        const allLink = filterForm.locator('a').filter({ hasText: 'All' })
        await expect.soft(allLink).toHaveAttribute('href', '?')
    })

    test('report filter bar stays visible with no-match testName', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()

        // Load with a testName that should match nothing.
        await page.goto(
            `/screen-test/report/${workflowId}?testName=zzzzz_no_match`
        )
        await expect(page.locator('nve-page-header').first()).toBeVisible()

        // The filter bar should still be visible so the user can clear or
        // change the filter. This validates the HasResultsData fix.
        const filterForm = page.locator('form[method="get"]')
        await expect.soft(filterForm).toBeVisible()

        // The Clear button should be present when a testName is active.
        const clearButton = filterForm.locator('nve-button', {
            hasText: 'Clear',
        })
        await expect.soft(clearButton).toBeVisible()
    })

    test('report screenshot with testType filter', async ({
        page,
        testData,
    }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/report/${workflowId}?testType=SNST`)
        await expect(page.locator('nve-page-header').first()).toBeVisible()
        await takeScreenshot(page, testInfo)
    })

    test('no truncation banner on status page in normal operation', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/status/${workflowId}`)
        await expectPageHeader(page)
        // Truncation banner should NOT appear when all summaries are fetched successfully.
        await expect
            .soft(
                page.locator('nve-alert').filter({ hasText: 'Partial Results' })
            )
            .not.toBeVisible()
    })

    test('clone action on the status page opens the clone form', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(`/screen-test/status/${workflowId}`)
        await expectPageHeader(page)

        const withNodesLink = `/screen-test/new/clone/${workflowId}?includeNodes=true`

        // nve-button does not expose the button role, so getByRole finds
        // nothing for it; the rest of the suite targets it the same way. The
        // menu items are real anchors, so those do use getByRole.
        //
        // A self-closing <temporal-button/> previously swallowed every sibling
        // action, so assert the whole row survives parsing.
        await expect(
            page.locator('nve-button').filter({ hasText: 'Copy Summary' })
        ).toBeVisible()

        await test.step('open the clone menu', async () => {
            await page.locator('nve-button#clone-run-button').click()
            const dropdown = page.locator(
                'nve-dropdown#clone-run-dropdown:popover-open'
            )
            await expect
                .soft(
                    dropdown.getByRole('link', {
                        name: 'Clone with node configuration',
                    })
                )
                .toHaveAttribute('href', withNodesLink)
            await expect
                .soft(
                    dropdown.getByRole('link', {
                        name: 'Clone without node configuration',
                    })
                )
                .toHaveAttribute(
                    'href',
                    `/screen-test/new/clone/${workflowId}?includeNodes=false`
                )
        })

        await test.step('follow it to the prefilled form', async () => {
            await page
                .getByRole('link', { name: 'Clone with node configuration' })
                .click()
            await expect(page).toHaveURL(
                (url) =>
                    url.pathname === `/screen-test/new/clone/${workflowId}` &&
                    url.searchParams.get('includeNodes') === 'true'
            )
            await expect(
                page.getByText('SLURM Reservation', { exact: true })
            ).toBeVisible()
        })
    })

    test('screenshot test clone form', async ({ page, testData }, testInfo) => {
        const workflowId = testData['SCREEN_TEST_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()
        await page.goto(
            `/screen-test/new/clone/${workflowId}?includeNodes=true`
        )

        // Wait for form to load and clone config to apply
        await expect(
            page.getByText('SLURM Reservation', { exact: true })
        ).toBeVisible()
        const reservationSelect = page
            .locator('select')
            .filter({
                has: page.locator('option[value="ui-test-reservation"]'),
            })
            .first()

        // Verify the reservation dropdown is pre-populated with the expected value
        await expect(reservationSelect).toHaveValue('ui-test-reservation')

        // Verify only test-cluster-1 reservation exists
        await reservationSelect.click()
        await expect(
            reservationSelect.locator('option[value="ui-test-reservation"]')
        ).toHaveCount(1)

        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })
})

test.describe('Screen Test - Clone Multi-Phase', () => {
    test('cloning a multi-phase workflow preserves all phases in the form', async ({
        page,
        testData,
    }) => {
        const workflowId = testData['SCREEN_TEST_MULTI_PHASE_WORKFLOW_ID']
        expect(
            workflowId,
            'SCREEN_TEST_MULTI_PHASE_WORKFLOW_ID must be seeded by test setup'
        ).toBeTruthy()

        await page.goto(
            `/screen-test/new/clone/${workflowId}?includeNodes=true`
        )
        await expectPageHeader(page)

        // Wait for the form to finish loading clone config
        await page.waitForSelector('select', { state: 'visible' })

        await expect(page.getByText('Phase 1: Phase One')).toBeVisible()
        await expect(page.getByText('Phase 2: Phase Two')).toBeVisible()

        // Confirm the default single phase was NOT substituted (only 2 phases present)
        const phaseItems = page.locator('text=/Phase \\d+:/')
        await expect(phaseItems).toHaveCount(2)
    })
})

test.describe('Screen Test Form - Basic UI', () => {
    test('form loads successfully', async ({ page }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        // Verify page title is present
        await expect(
            page.getByRole('heading', { name: /screen test/i }).first()
        ).toBeVisible()

        // Verify node selection section is visible
        await expect(
            page.getByRole('heading', { name: /node selection/i })
        ).toBeVisible()

        // Verify Single Group Phase is present
        await expect(
            page.getByText(/phase 1: single group phase/i)
        ).toBeVisible()

        // Verify start button is present
        await expect(startScreenTestButton(page)).toBeVisible()
    })
})

test.describe('Screen Test - Tags Required', () => {
    test('attempting to launch without tags shows error message', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        await page.waitForSelector('select', { state: 'visible' })

        await test.step('select workflow and add phase without adding tags', async () => {
            const entrypointLabel = page.getByText(
                /select screen test validation workflow/i
            )
            const entrypointSelect = entrypointLabel
                .locator('..')
                .locator('select')
                .first()
            await entrypointSelect.selectOption({ index: 1 })
        })

        await test.step('click Start Screen Test without adding tags', async () => {
            await startScreenTestButton(page).click()
        })

        await expect(
            page.getByText(/please add one or more tags/i)
        ).toBeVisible()

        await test.step('add a tag and assert error message disappears', async () => {
            const tagsSection = page.getByTestId('tags-section')
            await tagsSection
                .getByPlaceholder('Enter tag name')
                .fill('test-tag')
            await tagsAddButton(tagsSection).click()

            const tagError = page.getByText(/please add one or more tags/i)
            await expect(tagError).toBeHidden()
        })
    })

    test('Add button is disabled for empty and invalid inputs, enabled for valid inputs', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await page.waitForSelector('select', { state: 'visible' })

        const tagsSection = page.getByTestId('tags-section')
        const addButton = tagsAddButton(tagsSection)
        const input = tagsSection.getByPlaceholder('Enter tag name')

        // Empty input should disable the button
        await expect(input).toHaveValue('')
        await expectTagsAddDisabled(addButton, true)

        // Invalid tags should keep it disabled
        const invalidTags = [
            'has space',
            '@invalid',
            ':value',
            'key:',
            '...',
            'key:...',
            'a:b:c',
        ]
        for (const tag of invalidTags) {
            await input.fill(tag)
            await expectTagsAddDisabled(addButton, true)
        }

        // Valid tags should enable it
        const validTags = ['testing', 'provider:aws', 'my_tag-1.0']
        for (const tag of validTags) {
            await input.fill(tag)
            await expectTagsAddDisabled(addButton, false)
        }
    })

    test('whitespace is trimmed from tag input', async ({ page }) => {
        await page.goto('/screen-test/new')
        await page.waitForSelector('select', { state: 'visible' })

        const tagsSection = page.getByTestId('tags-section')
        const addButton = tagsAddButton(tagsSection)
        const input = tagsSection.getByPlaceholder('Enter tag name')

        await input.fill('    tagging    ')
        await expectTagsAddDisabled(addButton, false)
        await addButton.click()

        const tagChip = tagsSection.getByText('tagging')
        await expect(tagChip).toBeVisible()
        await expect(input).toHaveValue('')
    })

    test('tooltip shows on hover over disabled Add button and hides when input becomes valid', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await page.waitForSelector('select', { state: 'visible' })

        const tagsSection = page.getByTestId('tags-section')
        const addButton = tagsAddButton(tagsSection)
        const addButtonWrapper = tagsSection.getByTestId(
            'tags-add-button-wrapper'
        )
        const input = tagsSection.getByPlaceholder('Enter tag name')
        const formatTooltip = tagsAddFormatTooltip(page)

        await expectTagsAddDisabled(addButton, true)
        await addButtonWrapper.hover()
        await expect(formatTooltip).toBeVisible()
        await expect(formatTooltip).toContainText('Format:')

        await input.fill('valid-tag')
        await expectTagsAddDisabled(addButton, false)
        await addButtonWrapper.hover()
        await expect(formatTooltip).not.toBeVisible()
    })
})

// Adds n sequentially-named tags (tag-01, tag-02, ...) to the tags section
async function addTagsToSection(tagsSection: Locator, n: number) {
    const input = tagsSection.getByTestId('tags-input')
    const addButton = tagsAddButton(tagsSection)
    for (let i = 1; i <= n; i++) {
        await input.fill(`tag-${i.toString().padStart(2, '0')}`)
        await addButton.click()
    }
}

test.describe('Screen Test - Tag Limit', () => {
    test('tag limit: disabled state, tooltip, and re-enable on removal', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await page.waitForSelector('select', { state: 'visible' })

        const tagsSection = page.getByTestId('tags-section')
        const input = tagsSection.getByTestId('tags-input')
        const addButton = tagsAddButton(tagsSection)
        const addButtonWrapper = tagsSection.getByTestId(
            'tags-add-button-wrapper'
        )

        await addTagsToSection(tagsSection, 16)

        await test.step('input and Add button are disabled at limit', async () => {
            await expect(input).toBeDisabled()
            await expect(input).toHaveAttribute(
                'placeholder',
                'Maximum of 16 tags reached'
            )
            await expectTagsAddDisabled(addButton, true)
        })

        await test.step('tooltip shows limit-reached message, not format instructions', async () => {
            await addButtonWrapper.hover()
            const limitTooltip = tagsAddLimitTooltip(page, 16)
            await expect(limitTooltip).toBeVisible()
            await expect(limitTooltip).toContainText(
                'Maximum of 16 tags reached'
            )
            await expect(limitTooltip).not.toContainText('Format:')
        })

        await test.step('removing a tag re-enables input', async () => {
            // First pill is tag-01 (insertion order); avoid [closable] / shadow text matching quirks.
            const firstTag = tagsSection.locator('nve-tag').first()
            await expect(firstTag).toContainText('tag-01')
            await firstTag.evaluate((el: HTMLElement) => {
                el.dispatchEvent(
                    new CustomEvent('close', { bubbles: true, composed: true })
                )
            })

            await expect(input).toBeEnabled()
            await expect(input).toHaveAttribute('placeholder', 'Enter tag name')
            await expectTagsAddDisabled(addButton, true) // disabled until valid text is entered
        })
    })
})

test.describe('Screen Test - Validation Workflow Required', () => {
    test('attempting to launch without selecting validation workflow shows error message', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        await page.waitForSelector('select', { state: 'visible' })

        await test.step('leave validation workflow unselected and click Start Screen Test', async () => {
            await startScreenTestButton(page).click()
        })

        await expect(
            page.getByText(/please select a validation workflow/i)
        ).toBeVisible()

        await test.step('select a workflow and assert error message disappears', async () => {
            const entrypointLabel = page.getByText(
                /select screen test validation workflow/i
            )
            const entrypointSelect = entrypointLabel
                .locator('..')
                .locator('select')
                .first()
            await entrypointSelect.selectOption({ index: 1 })

            const workflowError = page.getByText(
                /please select a validation workflow/i
            )
            await expect(workflowError).toBeHidden()
        })
    })
})

test.describe('Screen Test - Node Selection Required', () => {
    test('attempting to launch without selecting node selection shows error message', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        await expect(
            page.getByRole('heading', { name: /node selection/i })
        ).toBeVisible()

        const entrypointLabel = page.getByText(
            /select screen test validation workflow/i
        )
        const entrypointSelect = entrypointLabel
            .locator('..')
            .locator('select')
            .first()
        await entrypointSelect.selectOption({ index: 1 })

        const tagsSection = page.getByTestId('tags-section')
        await tagsSection.getByPlaceholder('Enter tag name').fill('test-tag')
        await tagsAddButton(tagsSection).click()

        async function clickStartScreenTestAndExpectError() {
            await startScreenTestButton(page).click()

            const formRoot = page.locator('#screen-test-form-root')
            await expect(
                formRoot.getByText('Please provide all the mandatory fields', {
                    exact: true,
                })
            ).toBeVisible()

            await expect(
                formRoot.getByText(/please provide 1 of the following/i)
            ).toBeVisible()
        }

        await test.step('leave node selection unselected and click Start Screen Test', async () => {
            await clickStartScreenTestAndExpectError()

            await expect(page.getByText(/a slurm reservation/i)).toBeVisible()

            await expect(page.getByText(/explicit node names/i)).toBeVisible()
        })

        await test.step('select a SLURM reservation and assert error message disappears', async () => {
            const slurmQueryTab = page
                .locator('nve-tabs-item')
                .filter({ hasText: /^SLURM Query$/ })
            await expect(slurmQueryTab).toBeVisible()
            await slurmQueryTab.click()

            const slurmReservationSelect = page
                .getByText(/slurm reservation/i)
                .locator('..')
                .locator('select')
            await slurmReservationSelect.selectOption({ index: 1 })

            const nodeSelectionError = page
                .locator('#screen-test-form-root')
                .getByText(/please provide 1 of the following/i)
            await expect(nodeSelectionError).toBeHidden()

            await slurmReservationSelect.selectOption({ index: 0 })

            await clickStartScreenTestAndExpectError()
        })

        await test.step('select explicit node names and assert error message disappears', async () => {
            await withExpectedConsoleErrors(
                page,
                async () => {
                    const explicitNodesTab = page
                        .locator('nve-tabs-item')
                        .filter({ hasText: /^Explicit Nodes$/ })
                    await expect(explicitNodesTab).toBeVisible()
                    await explicitNodesTab.click()

                    const explicitNodesInput = page
                        .getByText(/node names/i)
                        .locator('..')
                        .locator('textarea')
                    await explicitNodesInput.fill('dummy-node-1-does-not-exist')
                    await explicitNodesInput.press('Enter')

                    const nodeSelectionError = page
                        .locator('#screen-test-form-root')
                        .getByText(/please provide 1 of the following/i)
                    await expect(nodeSelectionError).toBeHidden()

                    await startScreenTestButton(page).click()

                    const button = page.getByText(/Proceed with Screen Test/i)
                    await expect(button).toBeVisible()

                    await button.click()

                    // Unregistered explicit nodes are rejected with the
                    // missing-node error from the node registry lookup
                    await expect(
                        page.getByText(
                            /Failed to start workflow: .*nodes not found in node registry.*dummy-node-1-does-not-exist/i
                        )
                    ).toBeVisible()
                },
                {
                    expectedHttpStatuses: [400],
                    // The pre-start conflict check hits the same registry
                    // lookup and logs its 400 to the console
                    expectedErrors: [
                        /\[Node Conflicts\] API Error: 400.*nodes not found in node registry/,
                    ],
                }
            )
        })
    })
})

test.describe('Screen Test - Form Submission', () => {
    test('submitting the form redirects to the status page with workflow data', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await page.waitForSelector('select', { state: 'visible' })

        const entrypointLabel = page.getByText(
            /select screen test validation workflow/i
        )
        const entrypointSelect = entrypointLabel
            .locator('..')
            .locator('select')
            .first()
        await entrypointSelect.selectOption({ index: 1 })

        await page
            .locator('nve-tabs-item')
            .filter({ hasText: /^Explicit Nodes$/ })
            .click()
        await page
            .getByText(/node names/i)
            .locator('..')
            .locator('textarea')
            .fill('node-A-001\nnode-A-002')

        const tagsSection = page.getByTestId('tags-section')
        await tagsSection.getByPlaceholder('Enter tag name').fill('ui-test')
        await tagsAddButton(tagsSection).click()

        await startScreenTestButton(page).click()
        const proceedButton = page.getByText(/Proceed with Screen Test/i)
        await expect(proceedButton).toBeVisible()
        await proceedButton.click()

        await page.waitForURL(/\/screen-test\/status\//, { timeout: 30000 })
        const workflowID = page
            .url()
            .split('/screen-test/status/')[1]
            .split('?')[0]
        await expectPageHeader(page)
        await expect(
            page
                .locator('nve-breadcrumb')
                .getByText(workflowID, { exact: true })
        ).toBeVisible()
    })
})

test.describe('Screen Test - Category Selection', () => {
    test('selecting role categories satisfies node selection and reaches confirm step', async ({
        page,
    }) => {
        await page.goto('/screen-test/new')
        await expectPageHeader(page)

        // Pick a validation workflow (required to advance past the validation gate).
        const entrypointSelect = page
            .getByText(/select screen test validation workflow/i)
            .locator('..')
            .locator('select')
            .first()
        await entrypointSelect.selectOption({ index: 1 })

        // Add a required tag.
        const tagsSection = page.getByTestId('tags-section')
        await tagsSection.getByPlaceholder('Enter tag name').fill('test-tag')
        await tagsAddButton(tagsSection).click()

        // Switch to the Category tab. Gated on the
        // category_selection_enabled config flag (read from the serialized
        // module config in screen_test_form.jsx), enabled in this spec's
        // module config.
        const categoryTab = page
            .locator('nve-tabs-item')
            .filter({ hasText: /^Category$/ })
        await expect(categoryTab).toBeVisible()
        await categoryTab.click()

        // nve-combobox hides the native <select multiple>, so selectOption() can't
        // drive it; mutate <option>.selected and dispatch change instead.
        const categoriesCombobox = page
            .locator('nve-combobox')
            .filter({ has: page.getByText(/^Categories/) })
        await categoriesCombobox.locator('select[multiple]').evaluate(
            (el, values) => {
                const select = el as HTMLSelectElement
                for (const opt of Array.from(select.options)) {
                    opt.selected = values.includes(opt.value)
                }
                select.dispatchEvent(new Event('change', { bubbles: true }))
            },
            ['fact', 'login', 'head-node']
        )

        // Each selection should render as an inline tag inside the combobox.
        for (const cat of ['fact', 'login', 'head-node']) {
            await expect(
                categoriesCombobox.locator('nve-tag').filter({ hasText: cat })
            ).toBeVisible()
        }

        // Node-selection validation error must clear once categories are picked.
        const nodeSelectionError = page
            .locator('#screen-test-form-root')
            .getByText(/please provide 1 of the following/i)
        await expect(nodeSelectionError).toBeHidden()

        // Submitting now advances to the confirmation modal (no validation error).
        await startScreenTestButton(page).click()
        await expect(page.getByText(/Proceed with Screen Test/i)).toBeVisible()
    })
})
