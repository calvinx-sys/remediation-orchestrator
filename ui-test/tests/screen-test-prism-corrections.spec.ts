// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Locator, Page } from '@playwright/test'
import {
    test as base,
    expect,
    takeScreenshot,
    withUserEmail,
} from '@/utils/fixtures'
import {
    expectDialog,
    expectNotification,
    expectPageHeader,
} from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

const CORRECTIONS_PATH = '/api/v1/screen-test/classification-corrections'
const CORRECTIONS_ROUTE = `**${CORRECTIONS_PATH}`

const test = base.extend<{ correctionData: Record<string, string> }>({
    async correctionData({ page }, use) {
        const response = await page.request.post(
            '/test/screen-test/prism-corrections/fixture?tenant=default'
        )
        await expect(response).toBeOK()
        await use(await response.json())
    },
})

async function openReport(page: Page, workflowId: string): Promise<void> {
    await page.goto(`/screen-test/report/${workflowId}`)
    await expectPageHeader(page)
}

function categorySlot(page: Page, surface: string, failureId: string) {
    return page.getByTestId(`prism-category-${surface}-${failureId}`)
}

async function expectCategoryCount(
    page: Page,
    summaryId: string,
    category: string,
    count: number
): Promise<void> {
    const item = page.getByTestId(
        `prism-category-count-${summaryId}-${category}`
    )
    if (count === 0) {
        await expect(item).toBeHidden()
    } else {
        await expect(item).toBeVisible()
        await expect(
            page.getByTestId(
                `prism-category-count-value-${summaryId}-${category}`
            )
        ).toHaveText(String(count))
    }
}

async function expectCategory(
    page: Page,
    failureId: string,
    surface: string,
    category: string,
    recorded = true
) {
    await expect(
        page.getByTestId(`prism-category-label-${surface}-${failureId}`)
    ).toHaveText(category)
    const icon = page.getByTestId(
        `prism-category-provenance-${surface}-${failureId}`
    )
    await expect(icon).toBeVisible()
    await expect(icon).toHaveAttribute(
        'name',
        recorded ? 'person' : 'information-circle-stroke'
    )
}

async function expectReview(
    page: Page,
    failureId: string,
    surface: string,
    category: string,
    recorded = true
) {
    await expectCategory(page, failureId, surface, category, recorded)
    const indicator = page.getByTestId(`prism-recorded-${failureId}`)
    if (recorded) {
        await expect(indicator).toBeVisible()
    } else {
        await expect(indicator).toBeHidden()
    }
    await expect(page.getByTestId(`prism-edit-${failureId}`)).toHaveText('Edit')
}

async function expectSNSTDetails(
    page: Page,
    failureId: string,
    diagnosis: string,
    source: string
) {
    const cells = page.getByTestId(`prism-snst-analysis-cell-${failureId}`)
    await expect(cells).toHaveCount(5)
    await expect(cells.nth(0)).toHaveText(diagnosis)
    await expect(cells.nth(2)).toHaveText('memory_health')
    await expect(cells.nth(3)).toHaveText(source)
}

function correctionRequest(page: Page) {
    return page.waitForRequest(function isCorrectionRequest(req) {
        return (
            new URL(req.url()).pathname === CORRECTIONS_PATH &&
            req.method() === 'POST'
        )
    })
}

async function chooseEditedCategory(
    page: Page,
    failureId: string,
    category: string
) {
    await page.getByTestId(`prism-edit-${failureId}`).click()
    const modal = await expectDialog(page, { header: 'Edit failure category' })
    await modal.getByTestId('prism-edit-select').selectOption(category)
    return modal
}

async function submitCategory(
    page: Page,
    modal: Locator,
    failureId: string,
    category: string
) {
    const request = correctionRequest(page)
    await modal.getByText('Save category', { exact: true }).click()
    expect((await request).postDataJSON()).toEqual({
        failure_ids: [Number(failureId)],
        operator_category: category,
    })
}

async function saveCategory(page: Page, failureId: string, category: string) {
    const modal = await chooseEditedCategory(page, failureId, category)
    await submitCategory(page, modal, failureId, category)
    await expectNotification(page, { title: `Recorded as ${category}` })
}

function holdRequest() {
    let release!: () => void
    const pending = new Promise<void>(function waitForRelease(resolve) {
        release = resolve
    })
    return { pending, release, handled: Promise.resolve() }
}

test('Restores saved run-analysis column preferences from before the upgrade', async ({
    page,
}, testInfo) => {
    await withUserEmail(
        page,
        `prism-preferences-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    )
    const fixture = await page.request.post(
        '/test/screen-test/prism-corrections/fixture?tenant=default'
    )
    await expect(fixture).toBeOK()
    await page.goto('/screen-test')
    await page.evaluate(() => {
        localStorage.setItem(
            'table-columns-prism-runs-table',
            JSON.stringify(['run_id'])
        )
        localStorage.setItem('table-columns-prism-runs-table_init', '1')
    })
    await page.goto('/screen-test/prism-runs')
    const table = page.getByTestId('table-component')
    const runIDColumn = table.getByTestId('table-column').filter({
        has: page.getByText('Run ID', { exact: true }),
    })
    const workflowColumn = table.getByTestId('table-column').filter({
        has: page.getByText('Workflow', { exact: true }),
    })
    await expect(table).toBeVisible()
    await expect(table).toHaveAttribute('data-preference-exists', '')
    await expect.soft(runIDColumn).toHaveCount(0)
    await expect.soft(workflowColumn).toBeVisible()
    expect
        .soft(
            await page.evaluate(() => {
                return [
                    localStorage.getItem('table-columns-prism-runs-table'),
                    localStorage.getItem('table-columns-prism-runs-table_init'),
                ]
            })
        )
        .toEqual([null, null])
    await page.reload()
    await expect(table).toBeVisible()
    await expect.soft(runIDColumn).toHaveCount(0)
    await expect.soft(workflowColumn).toBeVisible()
})

test.describe('PRISM category review', () => {
    test('Confirm records the classifier category without toggling its accordion', async ({
        page,
        correctionData: data,
    }, testInfo) => {
        const failureId = data['PRISM_CONFIRM_FAILURE_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        const confirm = page.getByTestId(`prism-confirm-${failureId}`)
        const edit = page.getByTestId(`prism-edit-${failureId}`)
        const accordion = page.getByTestId(
            `prism-failure-accordion-${failureId}`
        )
        const expandedBefore = await accordion.getAttribute('expanded')
        const held = holdRequest()
        let requests = 0
        await page.route(
            CORRECTIONS_ROUTE,
            async function holdCorrection(route) {
                requests++
                held.handled = held.pending.then(function continueCorrection() {
                    return route.continue()
                })
                await held.handled
            }
        )
        try {
            const request = correctionRequest(page)
            await confirm.click()
            expect((await request).postDataJSON()).toEqual({
                failure_ids: [Number(failureId)],
                operator_category: 'NETWORK',
                expect_operator_category: '',
            })
            await expect(confirm).toHaveAttribute('disabled', '')
            await expect(edit).toHaveAttribute('disabled', '')
            expect(requests).toBe(1)
            held.release()
            await expectNotification(page, { title: 'Recorded as NETWORK' })
            await expectReview(page, failureId, 'accordion', 'NETWORK')
            await expect(confirm).toBeHidden()
            expect(await accordion.getAttribute('expanded')).toBe(
                expandedBefore
            )
            await takeScreenshot(page, testInfo)
        } finally {
            held.release()
            await held.handled
            await page.unroute(CORRECTIONS_ROUTE)
        }
        await page.reload()
        await expectReview(page, failureId, 'accordion', 'NETWORK')
        await expect(confirm).toHaveCount(0)
    })

    test('Dismissing the picker leaves the category unchanged and Edit usable', async ({
        page,
        correctionData: data,
    }) => {
        const failureId = data['PRISM_ERROR_FAILURE_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        let requests = 0
        page.on('request', function countCorrections(request) {
            if (new URL(request.url()).pathname === CORRECTIONS_PATH) requests++
        })
        for (const action of ['close', 'Cancel']) {
            const modal = await chooseEditedCategory(page, failureId, 'MEMORY')
            if (action === 'close') {
                await modal.getByLabel('close', { exact: true }).click()
            } else {
                await modal.getByText('Cancel', { exact: true }).click()
            }
            await expect(modal).toHaveCount(0)
            await expectReview(page, failureId, 'accordion', 'GPU', false)
        }
        await chooseEditedCategory(page, failureId, 'MEMORY')
        expect(requests).toBe(0)
        await page.reload()
        await expectReview(page, failureId, 'accordion', 'GPU', false)
    })

    test('Rejected saves preserve the category and allow retry without reload', async ({
        page,
        correctionData: data,
    }) => {
        const failureId = data['PRISM_ERROR_FAILURE_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        for (const error of [
            {
                status: 409,
                body: '{"error":"stale_correction"}',
                title: 'Already recorded',
            },
            {
                status: 409,
                body: 'disabled',
                title: 'Correction capture is turned off',
            },
            {
                status: 409,
                body: 'null',
                title: 'Correction capture is turned off',
            },
            {
                status: 500,
                body: 'server failure',
                title: 'Could not record category',
            },
        ]) {
            // An earlier response's toast must not satisfy this attempt.
            await expect(
                page.getByRole('heading', { name: error.title, exact: true })
            ).toHaveCount(0)
            await page.route(
                CORRECTIONS_ROUTE,
                async function rejectCorrection(route) {
                    await route.fulfill({
                        status: error.status,
                        contentType: 'application/json',
                        body: error.body,
                    })
                }
            )
            try {
                await withExpectedConsoleErrors(
                    page,
                    async function checkRejectedSave() {
                        const modal = await chooseEditedCategory(
                            page,
                            failureId,
                            'MEMORY'
                        )
                        await submitCategory(page, modal, failureId, 'MEMORY')
                        await expectNotification(page, { title: error.title })
                        await expectReview(
                            page,
                            failureId,
                            'accordion',
                            'GPU',
                            false
                        )
                    },
                    {
                        expectedErrors: [
                            new RegExp(
                                `Failed to load resource: the server responded with a status of ${error.status}`
                            ),
                        ],
                    }
                )
            } finally {
                await page.unroute(CORRECTIONS_ROUTE)
            }
        }
        await saveCategory(page, failureId, 'MEMORY')
        await expectReview(page, failureId, 'accordion', 'MEMORY')
        await page.reload()
        await expectReview(page, failureId, 'accordion', 'MEMORY')
    })

    test('Editing twice moves summary counts once per failure and survives reload', async ({
        page,
        correctionData: data,
    }, testInfo) => {
        const failureId = data['PRISM_EDIT_FAILURE_ID']
        const summaryId = data['PRISM_MNST_SUMMARY_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        await expectCategoryCount(page, summaryId, 'GPU', 2)
        await saveCategory(page, failureId, 'SOFTWARE')
        await expectReview(page, failureId, 'accordion', 'SW')
        await expectCategoryCount(page, summaryId, 'GPU', 1)
        await expectCategoryCount(page, summaryId, 'SOFTWARE', 1)

        await saveCategory(page, failureId, 'MEMORY')
        await expectReview(page, failureId, 'accordion', 'MEMORY')
        await expectCategoryCount(page, summaryId, 'GPU', 1)
        await expectCategoryCount(page, summaryId, 'SOFTWARE', 0)
        await expectCategoryCount(page, summaryId, 'MEMORY', 1)
        await takeScreenshot(page, testInfo)
        await page.reload()
        await expectReview(page, failureId, 'accordion', 'MEMORY')
        await expectCategoryCount(page, summaryId, 'GPU', 1)
        await expectCategoryCount(page, summaryId, 'SOFTWARE', 0)
        await expectCategoryCount(page, summaryId, 'MEMORY', 1)
    })

    test('SNST saves existing and first categories with the same layout after reload', async ({
        page,
        correctionData: data,
    }, testInfo) => {
        const failureId = data['PRISM_SNST_FAILURE_ID']
        const unclassifiedId = data['PRISM_SNST_UNCLASSIFIED_FAILURE_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        await expectCategory(page, failureId, 'snst-matrix', 'NETWORK', false)
        await page.getByLabel('Expand row details').click()
        await expectReview(page, failureId, 'snst-analysis', 'NETWORK', false)
        await expectSNSTDetails(
            page,
            failureId,
            'test failed · requires review',
            'REGEX'
        )
        await saveCategory(page, failureId, 'MEMORY')
        for (const state of ['saved', 'reloaded']) {
            if (state === 'reloaded') await page.reload()
            await expectReview(page, failureId, 'snst-analysis', 'MEMORY')
            await expectCategory(page, failureId, 'snst-matrix', 'MEMORY')
            await expectSNSTDetails(
                page,
                failureId,
                'test failed · requires review',
                'REGEX'
            )
        }

        const slot = categorySlot(page, 'snst-analysis', unclassifiedId)
        await expect(
            slot.getByText('Unclassified', { exact: true })
        ).toBeVisible()
        await expectSNSTDetails(page, unclassifiedId, '—', '—')
        await saveCategory(page, unclassifiedId, 'GPU')
        for (const state of ['saved', 'reloaded']) {
            if (state === 'reloaded') await page.reload()
            await expectReview(page, failureId, 'snst-analysis', 'MEMORY')
            await expectReview(page, unclassifiedId, 'snst-analysis', 'GPU')
            await expectCategory(page, unclassifiedId, 'snst-matrix', 'GPU')
            await expectSNSTDetails(page, unclassifiedId, '—', '—')
            await expect(
                slot.getByText('Unclassified', { exact: true })
            ).toBeHidden()
        }
        await takeScreenshot(page, testInfo)
    })

    test('SNST refresh waits for both saves when filtering removes their rows', async ({
        page,
        correctionData: data,
    }) => {
        const failureId = data['PRISM_SNST_FAILURE_ID']
        const newerId = data['PRISM_SNST_UNCLASSIFIED_FAILURE_ID']
        await openReport(page, data['PRISM_WORKFLOW_ID'])
        await page.getByLabel('Expand row details').click()
        const held = new Map([
            [Number(failureId), holdRequest()],
            [Number(newerId), holdRequest()],
        ])
        const matrixPath = `/screen-test/report/snst-matrix/${data['PRISM_WORKFLOW_ID']}`
        let olderSavePending = true
        const refreshes: { olderSavePending: boolean }[] = []
        page.on('request', function recordMatrixRefresh(request) {
            const url = new URL(request.url())
            if (
                url.pathname === matrixPath &&
                !url.searchParams.has('filter_hostname')
            ) {
                refreshes.push({ olderSavePending })
            }
        })
        await page.route(
            CORRECTIONS_ROUTE,
            async function holdCorrection(route) {
                const request = held.get(
                    route.request().postDataJSON().failure_ids[0]
                )!
                request.handled = request.pending.then(
                    function continueCorrection() {
                        return route.continue()
                    }
                )
                await request.handled
            }
        )
        let navigations = 0
        page.on('framenavigated', function countNavigations(frame) {
            if (frame === page.mainFrame()) navigations++
        })
        try {
            await submitCategory(
                page,
                await chooseEditedCategory(page, failureId, 'SOFTWARE'),
                failureId,
                'SOFTWARE'
            )
            await submitCategory(
                page,
                await chooseEditedCategory(page, newerId, 'MEMORY'),
                newerId,
                'MEMORY'
            )
            await page.getByLabel('Filter Node', { exact: true }).click()
            const dropdown = page.getByLabel('Node filter options', {
                exact: true,
            })
            await expect(dropdown).toHaveCSS('opacity', '1')
            const filter = dropdown.getByPlaceholder('Filter Node...')
            await filter.fill('no-matching-node')
            await filter.press('Enter')
            await expect(
                categorySlot(page, 'snst-analysis', failureId)
            ).toHaveCount(0)
            await expect(
                page.getByTestId(`prism-edit-${failureId}`)
            ).toHaveCount(0)

            held.get(Number(newerId))!.release()
            await expectNotification(page, { title: 'Recorded as MEMORY' })
            await expect(
                page.getByText('Node: no-matching-node', { exact: true })
            ).toBeVisible()
            await expect(
                categorySlot(page, 'snst-analysis', newerId)
            ).toHaveCount(0)
            expect(refreshes).toEqual([])

            const refresh = page.waitForResponse(
                function isMatrixRefresh(response) {
                    const url = new URL(response.url())
                    return (
                        url.pathname === matrixPath &&
                        !url.searchParams.has('filter_hostname')
                    )
                }
            )
            olderSavePending = false
            held.get(Number(failureId))!.release()
            expect((await refresh).status()).toBe(200)
            await expectReview(page, failureId, 'snst-analysis', 'SW')
            await expectReview(page, newerId, 'snst-analysis', 'MEMORY')
            await expectCategory(page, newerId, 'snst-matrix', 'MEMORY')
            expect(refreshes).toEqual([{ olderSavePending: false }])
            expect(navigations).toBe(0)
        } finally {
            for (const request of held.values()) request.release()
            await Promise.all(
                [...held.values()].map(function handledRequest(request) {
                    return request.handled
                })
            )
            await page.unroute(CORRECTIONS_ROUTE)
        }
        await page.reload()
        await expectCategory(page, newerId, 'snst-matrix', 'MEMORY')
    })
})
