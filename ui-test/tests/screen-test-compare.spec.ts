// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader, waitForApiResponse } from '@/utils/assertions'

const COMPARE_API = '/api/v1/screen-test/metrics/compare'

test('config comparison page: select pairs, table + forest plot, URL restore', async ({
    page,
    testData,
}, testInfo) => {
    const hw = testData['HW'] || 'gb200'
    const swA = testData['SW_A'] || 'fw-1.0'
    const swB = testData['SW_B'] || 'fw-2.0'
    const labelA = `${hw} / ${swA}`
    const labelB = `${hw} / ${swB}`
    const sharedMetric = testData['SHARED_METRIC'] || 'busbw'
    const sharedRow = `${testData['SHARED_TEST'] || 'nccl'} / ${sharedMetric}`
    const aOnlyRow = `${testData['A_ONLY_TEST'] || 'dcgm'} / ${testData['A_ONLY_METRIC'] || 'temp'}`

    await test.step('navigate and show empty state', async () => {
        await page.goto('/screen-test/metrics/compare')
        await expectPageHeader(page)
        await expect(
            page.getByRole('heading', {
                name: 'Config Comparison',
                exact: true,
                level: 1,
            })
        ).toHaveCount(1)
        await expect(page.getByTestId('compare-empty')).toContainText(
            'Select at least 2'
        )
    })

    await test.step('select two config pairs', async () => {
        const compareResp = waitForApiResponse(page, COMPARE_API, 200)
        // Drive the combobox like a user: click to open the dropdown, then click
        // each option. The popup options carry role="option" with the pair label
        // as their name; the hidden native <select multiple> is out of the a11y
        // tree, so it doesn't collide.
        const combobox = page.getByTestId('config-multiselect')
        await combobox.click()
        await combobox
            .getByRole('option', { name: labelA, exact: true })
            .click()
        await combobox
            .getByRole('option', { name: labelB, exact: true })
            .click()
        await page.keyboard.press('Escape')
        await compareResp
    })

    await test.step('table shows per-config cells with a dash for the missing pair', async () => {
        const table = page.getByTestId('compare-table-grid')
        await expect(table).toContainText(sharedRow)
        await expect(table).toContainText('100.00')
        await expect(table).toContainText('110.00')
        await expect(table).toContainText(aOnlyRow)
        await expect(table).toContainText('--')
    })

    await test.step('per-metric forest plot renders with a legend entry per pair', async () => {
        const forest = page.getByTestId(`forest-plot-${sharedMetric}`)
        await expect(forest.locator('canvas')).toBeVisible()
        await expect(forest).toContainText(labelA)
        await expect(forest).toContainText(labelB)
    })

    await test.step('reload restores selection from the URL', async () => {
        const compareResp = waitForApiResponse(page, COMPARE_API, 200)
        await page.reload()
        await compareResp
        await expect(page.getByTestId('compare-table-grid')).toContainText(
            '100.00'
        )
    })

    await takeScreenshot(page, testInfo)
})
