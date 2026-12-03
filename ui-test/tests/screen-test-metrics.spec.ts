// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader, waitForApiResponse } from '@/utils/assertions'

test('metric explorer page loads and populates dropdowns', async ({
    page,
    testData,
}, testInfo) => {
    await test.step('navigate to page and verify header', async () => {
        await page.goto('/screen-test/metrics/explore')
        await expectPageHeader(page)
    })

    const testNameWithHost =
        testData['TEST_NAME_WITH_HOST_METRICS'] || 'bandwidth_test'
    const metricWithHost = testData['METRIC_WITH_HOST'] || 'busbw'
    const hwConfig = testData['HW_CONFIG'] || 'gb200'
    const swConfig = testData['SW_CONFIG'] || 'cuda-13.0'

    await test.step('test name dropdown has seeded options', async () => {
        const testSelect = page
            .getByTestId('test-name-select')
            .getByRole('combobox')
        await expect(testSelect).toBeEnabled()
        const options = testSelect.locator('option:not([value=""])')
        await expect(options).not.toHaveCount(0)
    })

    await test.step('selecting test populates metric dropdown', async () => {
        const testSelect = page
            .getByTestId('test-name-select')
            .getByRole('combobox')
        await testSelect.selectOption(testNameWithHost)

        const metricSelect = page
            .getByTestId('metric-name-select')
            .getByRole('combobox')
        await expect(metricSelect).toBeEnabled()
        const metricOptions = metricSelect.locator('option:not([value=""])')
        await expect(metricOptions).not.toHaveCount(0)
    })

    await test.step('selecting metric fetches data and populates stats', async () => {
        const metricSelect = page
            .getByTestId('metric-name-select')
            .getByRole('combobox')
        await metricSelect.selectOption(metricWithHost)

        const countCell = page.getByTestId('stat-count')
        await expect(countCell).not.toHaveText('-')

        await expect.soft(countCell).not.toHaveText('0')
        await expect.soft(page.getByTestId('stat-mean')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-stddev')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-p10')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-p90')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-min')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-max')).not.toHaveText('-')
        await expect.soft(page.getByTestId('stat-outliers')).not.toHaveText('-')
    })

    await test.step('URL reflects selected filters', async () => {
        const url = page.url()
        expect.soft(url).toContain(`test_name=${testNameWithHost}`)
        expect.soft(url).toContain(`metric_name=${metricWithHost}`)
    })

    await test.step('charts section appears after data loads', async () => {
        await expect
            .soft(page.getByTestId('scatter-chart').locator('canvas'))
            .toBeVisible()
        await expect
            .soft(page.getByTestId('trend-chart').locator('canvas'))
            .toBeVisible()
        await expect
            .soft(page.getByTestId('dist-chart').locator('canvas'))
            .toBeVisible()
        await expect
            .soft(page.getByTestId('box-chart').locator('canvas'))
            .toBeVisible()
    })

    await test.step('trend tooltip shows threshold band caption', async () => {
        // The band renders only when the threshold fetch resolved — it shares
        // the Promise.all with the trend fetch, so charts-visible implies the
        // band state is already set.
        await page.getByTestId('trend-chart').locator('canvas').hover()
        await expect.soft(page.getByText(/UCL: .* \/ LCL: .*/)).toBeVisible()
        await expect.soft(page.getByText(/Threshold generated /)).toBeVisible()
        await takeScreenshot(page, testInfo)
    })

    await test.step('no band caption for a metric without a threshold', async () => {
        // Absence is a 200 with an empty object; both joined responses are
        // awaited so the hover cannot read the previous metric's tooltip.
        const thresholdEmpty = waitForApiResponse(
            page,
            '/api/v1/screen-test/thresholds',
            200
        )
        const trendData = waitForApiResponse(
            page,
            '/api/v1/screen-test/metrics/data',
            200
        )
        const testSelect = page
            .getByTestId('test-name-select')
            .getByRole('combobox')
        await testSelect.selectOption(
            testData['TEST_NAME_WITHOUT_HOST_METRICS'] || 'nccl_health'
        )
        const metricSelect = page
            .getByTestId('metric-name-select')
            .getByRole('combobox')
        await metricSelect.selectOption(
            testData['METRIC_WITHOUT_HOST'] || 'allreduce_busbw'
        )
        await thresholdEmpty
        await trendData

        await page.getByTestId('trend-chart').locator('canvas').hover()
        await expect.soft(page.getByText('Median:')).toBeVisible()
        await expect.soft(page.getByText(/UCL:/)).toHaveCount(0)
        await takeScreenshot(page, testInfo)
    })

    await test.step('URL uses time_range for relative and from+to for absolute (mutually exclusive)', async () => {
        // Default relative range (30d quick filter) → time_range present, from/to absent.
        let url = new URL(page.url())
        expect.soft(url.searchParams.get('time_range')).toBe('30d')
        expect.soft(url.searchParams.has('from')).toBe(false)
        expect.soft(url.searchParams.has('to')).toBe(false)

        // Switch to a custom absolute range via the picker's inner date inputs and
        // confirm both URL update + refetch on timeRange change. The range itself
        // contains no seeded data; the assertion is on URL shape, not chart contents.
        const refetchPromise = page.waitForResponse((resp) =>
            resp.url().includes('/api/v1/screen-test/metrics/data')
        )
        const picker = page.getByTestId('time-range-picker')
        await picker.getByLabel('From').fill('2026-04-01')
        await picker.getByLabel('To').fill('2026-04-15')

        await expect
            .poll(() => new URL(page.url()).searchParams.has('from'))
            .toBe(true)
        url = new URL(page.url())
        expect.soft(url.searchParams.get('from')).toBe('2026-04-01')
        expect.soft(url.searchParams.get('to')).toBe('2026-04-15')
        expect.soft(url.searchParams.has('time_range')).toBe(false)
        await refetchPromise
    })

    await test.step('selecting hardware config threads hw_config into the band request and URL', async () => {
        // Non-vacuous: the predicate requires the threshold request URL to carry
        // hw_config; if the config weren't threaded, no matching request fires
        // and this times out.
        const bandWithConfig = page.waitForResponse(
            (resp) =>
                resp.url().includes('/api/v1/screen-test/thresholds') &&
                resp.url().includes(`hw_config=${hwConfig}`)
        )
        const hwSelect = page
            .getByTestId('hw-config-select')
            .getByRole('combobox')
        await hwSelect.selectOption(hwConfig)
        await bandWithConfig

        await expect
            .poll(() => new URL(page.url()).searchParams.get('hw_config'))
            .toBe(hwConfig)
    })

    await test.step('reload restores the hardware config selection', async () => {
        await page.reload()
        await expect(
            page.getByTestId('hw-config-select').getByRole('combobox')
        ).toHaveValue(hwConfig)
    })

    await test.step('selecting software config threads sw_config into the band request and URL', async () => {
        const bandWithConfig = page.waitForResponse(
            (resp) =>
                resp.url().includes('/api/v1/screen-test/thresholds') &&
                resp.url().includes(`sw_config=${swConfig}`)
        )
        const swSelect = page
            .getByTestId('sw-config-select')
            .getByRole('combobox')
        await swSelect.selectOption(swConfig)
        await bandWithConfig

        await expect
            .poll(() => new URL(page.url()).searchParams.get('sw_config'))
            .toBe(swConfig)
    })

    await test.step('reload restores the software config selection', async () => {
        await page.reload()
        await expect(
            page.getByTestId('sw-config-select').getByRole('combobox')
        ).toHaveValue(swConfig)
    })

    await takeScreenshot(page, testInfo)
})
