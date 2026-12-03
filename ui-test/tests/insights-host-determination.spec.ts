// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withUserEmail } from '@/utils/fixtures'
import type { Page } from '@playwright/test'
import {
    expectPageHeader,
    expectTable,
    expectActiveFilterTag,
} from '@/utils/assertions'

async function applyBrokenDeterminationFilter(page: Page): Promise<void> {
    const determinationDropdown = page.getByLabel(
        'Determination filter options',
        { exact: true }
    )
    await page.getByLabel('Filter Determination').click()
    await expect(determinationDropdown).toHaveCSS('opacity', '1')
    await determinationDropdown
        .locator('nve-menu-item')
        .getByText('BROKEN')
        .click()
    await page.keyboard.press('Escape')
}

async function expectFirstTableRowAligned(page: Page): Promise<void> {
    const table = await expectTable(page)
    await expect(table).not.toHaveAttribute('aria-busy', 'true')
    const columns = table.getByTestId('table-column')
    const cells = table.getByTestId('table-cell')
    await expect(cells.first()).toBeVisible()

    const columnRects = await columns.evaluateAll((elements) => {
        return elements.map((element) => {
            const rect = element.getBoundingClientRect()
            return { x: rect.x, width: rect.width }
        })
    })
    const cellRects = await cells.evaluateAll((elements, columnCount) => {
        return elements.slice(0, columnCount).map((element) => {
            const rect = element.getBoundingClientRect()
            return { x: rect.x, width: rect.width }
        })
    }, columnRects.length)

    expect(cellRects).toHaveLength(columnRects.length)
    for (let index = 0; index < columnRects.length; index++) {
        expect.soft(cellRects[index].x).toBeCloseTo(columnRects[index].x, 0)
        expect
            .soft(cellRects[index].width)
            .toBeCloseTo(columnRects[index].width, 0)
    }
}

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(
        page,
        `insights-host-determination-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
    )
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('provider ticket is shown in host determination', async ({
    page,
    testData,
}) => {
    const hostname = testData['HOST_DETERMINATION_TICKET_HOSTNAME']
    const ticketID = testData['HOST_DETERMINATION_TICKET_ID']
    await page.goto(
        `/insights/host-determination?filter_hostname=${encodeURIComponent(hostname)}`
    )
    const table = await expectTable(page)
    const row = table.getByTestId('table-row').filter({
        has: page.getByText(hostname, { exact: true }),
    })
    await expect(row).toBeVisible()

    const ticketLink = row.getByRole('link', {
        name: ticketID,
        exact: true,
    })
    await expect
        .soft(ticketLink)
        .toHaveAttribute('href', testData['HOST_DETERMINATION_TICKET_URL'])
    await expect.soft(ticketLink).toHaveAttribute('target', '_blank')
    await expect.soft(ticketLink).toHaveAttribute('rel', 'noopener noreferrer')
})

test('table filters can be applied and removed via active filter tags', async ({
    page,
}) => {
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)

    const activeFilters = page.getByLabel('Active filters')

    await expect(activeFilters.getByText('No filters applied')).toBeVisible()

    const determinationDropdown = page.getByLabel(
        'Determination filter options',
        {
            exact: true,
        }
    )
    await expect(determinationDropdown).toHaveCSS('opacity', '0')
    await applyBrokenDeterminationFilter(page)
    await expect(determinationDropdown).toHaveCSS('opacity', '0')

    await expect(activeFilters.getByText('Determination: BROKEN')).toBeVisible()

    await page.getByLabel('Filter Hostname').click()

    const hostnameDropdown = page.getByLabel('Hostname filter options', {
        exact: true,
    })
    await expect(hostnameDropdown).toBeVisible()
    await hostnameDropdown
        .getByPlaceholder('Filter Hostname...')
        .pressSequentially('test-host')

    await expect(activeFilters.getByText('Hostname: test-host')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(activeFilters.getByText('Determination: BROKEN')).toBeVisible()

    const determinationTag = activeFilters.locator('nve-tag', {
        hasText: 'Determination: BROKEN',
    })
    await determinationTag.getByLabel('close').click()

    await expect(activeFilters.getByText('Determination: BROKEN')).toBeHidden()
    await expect(activeFilters.getByText('Hostname: test-host')).toBeVisible()

    // Verify determination select input is reset to default
    await page.getByLabel('Filter Determination').click()
    await expect(determinationDropdown).toBeVisible()
    await expect(determinationDropdown.locator('select')).toHaveValue('')
    await page.keyboard.press('Escape')

    const hostnameTag = activeFilters.locator('nve-tag', {
        hasText: 'Hostname: test-host',
    })
    await hostnameTag.getByLabel('close').click()

    await expect(activeFilters.getByText('No filters applied')).toBeVisible()

    // Verify hostname text input is reset to empty
    await page.getByLabel('Filter Hostname').click()
    await expect(hostnameDropdown).toBeVisible()
    await expect(
        hostnameDropdown.getByPlaceholder('Filter Hostname...')
    ).toHaveValue('')
})

test('header badges apply determination filters', async ({ page }) => {
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)
    await expect(page.locator('#host-det-badge-tooltip')).toHaveAttribute(
        'position',
        'bottom'
    )

    for (const { label, value } of [
        { label: 'Broken', value: 'BROKEN' },
        { label: 'Healthy', value: 'HEALTHY' },
        { label: 'Unattended', value: 'UNATTENDED' },
        { label: 'Irregular', value: 'IRREGULAR' },
        { label: 'Recidivist', value: 'RECIDIVIST' },
    ]) {
        await page
            .getByRole('button', {
                name: `Filter table by ${label} determination`,
            })
            .click()
        await expectActiveFilterTag(page, {
            columnHeader: 'Determination',
            filterValue: value,
        })
        await expect(page).toHaveURL((url) => {
            return url.searchParams.get('filter_determination') === value
        })
        if (value === 'BROKEN') {
            await expectFirstTableRowAligned(page)
        }
    }
})

test('selected tenant persists through filters and table exports', async ({
    page,
}) => {
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)
    await expect(page).toHaveURL(/[?&]tenant=[^&]+/)

    const tenantID = new URL(page.url()).searchParams.get('tenant') ?? ''
    expect(tenantID).toBeTruthy()
    const table = await expectTable(page)
    const jsonActions = [
        {
            label: 'Host Determination',
            pathname: '/api/v1/insights/host_determination',
            searchParams: { download: 'true' },
            filename: 'host_determination.json',
        },
        {
            label: 'Irregular Hosts',
            pathname: '/api/v1/insights/irregular_hosts',
            searchParams: { download: 'true' },
            filename: 'irregular_hosts.json',
        },
        {
            label: 'Recidivists',
            pathname: '/api/v1/insights/recidivous_hosts',
            searchParams: { download: 'true' },
            filename: 'recidivous_hosts.json',
        },
    ]
    const actions = [
        {
            label: 'Full',
            pathname: '/insights/host-determination',
            searchParams: { format: 'csv' },
        },
        ...jsonActions,
    ]

    async function expectConfiguredExportHrefs(): Promise<void> {
        for (const action of actions) {
            const link = table.getByRole('link', {
                name: action.label,
                exact: true,
            })
            await expect(link).toHaveAttribute('href', /[?&]tenant=/)
            const destination = new URL(
                (await link.getAttribute('href')) ?? '',
                page.url()
            )
            expect.soft(destination.pathname).toBe(action.pathname)
            expect.soft(Object.fromEntries(destination.searchParams)).toEqual({
                ...action.searchParams,
                tenant: tenantID,
            })
        }
    }

    await expectConfiguredExportHrefs()

    const exportJSONButton = table.getByText('Export JSON', { exact: true })
    for (const action of jsonActions) {
        await exportJSONButton.click()
        const dropdown = table.locator('nve-dropdown').filter({
            hasText: action.label,
        })
        await expect(dropdown).toHaveCSS('opacity', '1')

        const requestPromise = page.waitForRequest(
            (request) => new URL(request.url()).pathname === action.pathname
        )
        const downloadPromise = page.waitForEvent('download')
        await dropdown
            .getByRole('link', { name: action.label, exact: true })
            .click()
        const [request, download] = await Promise.all([
            requestPromise,
            downloadPromise,
        ])

        const destination = new URL(request.url())
        expect.soft(destination.pathname).toBe(action.pathname)
        expect.soft(Object.fromEntries(destination.searchParams)).toEqual({
            ...action.searchParams,
            tenant: tenantID,
        })
        expect
            .soft(destination.searchParams.getAll('tenant'))
            .toEqual([tenantID])
        expect.soft(download.suggestedFilename()).toBe(action.filename)

        await page.keyboard.press('Escape')
        await expect(dropdown).toHaveCSS('opacity', '0')
    }

    await applyBrokenDeterminationFilter(page)
    await expectActiveFilterTag(page, {
        columnHeader: 'Determination',
        filterValue: 'BROKEN',
    })
    await expect(page).toHaveURL((url) => {
        const tenants = url.searchParams.getAll('tenant')
        return (
            url.searchParams.get('filter_determination') === 'BROKEN' &&
            tenants.length === 1 &&
            tenants[0] === tenantID
        )
    })

    await expectConfiguredExportHrefs()

    const filteredExportDownload = page.waitForEvent('download')
    await table.getByText('Export CSV', { exact: true }).click()
    const exportDropdown = table
        .locator('nve-dropdown')
        .filter({ hasText: 'Filtered' })
    await expect(exportDropdown).toHaveCSS('opacity', '1')
    await exportDropdown
        .locator('nve-menu-item')
        .getByText('Filtered', { exact: true })
        .click()

    const destination = new URL((await filteredExportDownload).url())
    expect.soft(destination.pathname).toBe('/insights/host-determination')
    expect.soft(destination.searchParams.get('format')).toBe('csv')
    expect
        .soft(destination.searchParams.get('filter_determination'))
        .toBe('BROKEN')
    expect.soft(destination.searchParams.getAll('tenant')).toEqual([tenantID])
})

test('table has seeded hosts with visible rows', async ({ page }) => {
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)
    const table = await expectTable(page)

    // Verify the table has rows from seeded data
    const rows = table.locator('nve-grid-row')
    await expect(rows.first()).toBeVisible()

    // Verify at least one BROKEN host appears (seeded data includes DOWN/DRAIN/ERROR nodes)
    await expect(rows.filter({ hasText: 'BROKEN' }).first()).toBeVisible()
})

test('drain reason column toggle, content, and filtering', async ({ page }) => {
    await page.setViewportSize({ width: 1600, height: 900 })
    await page.goto('/insights/host-determination')
    await expectPageHeader(page)
    const table = await expectTable(page)

    // Default-hidden columns are omitted from the server-rendered table.
    const drainReasonCol = page.locator(
        'nve-grid-column[data-col-id="drain_reason"]'
    )
    await expect.soft(drainReasonCol).toHaveCount(0)

    // Open column toggle and enable the drain_reason column
    const columnsButton = page.locator('nve-button', {
        hasText: /hidden/,
    })
    await columnsButton.click()
    await page.locator('[data-col-toggle="drain_reason"]').click()
    await page.keyboard.press('Escape')

    // Drain Reason column should now be visible (width > 0)
    await expect(drainReasonCol).toBeVisible()

    // Verify that at least one row shows drain reason text after enabling the column.
    // Seeded data includes "[T] Scheduled maintenance" for 40% of DOWN/DRAIN nodes.
    const rows = table.locator('nve-grid-row')
    await expect(rows.first()).toBeVisible()
    const rowsWithDrainReason = rows.filter({
        hasText: 'Scheduled maintenance',
    })
    await expect(rowsWithDrainReason.first()).toBeVisible()

    // Verify case-insensitive text filtering on the drain reason column.
    // Use lowercase "hardware" to exercise the case-insensitive path since
    // seeded reasons contain "Hardware issue" with uppercase H.
    const unfilteredCount = await rows.count()
    await page.getByLabel('Filter Drain Reason').click()
    const drainReasonDropdown = page.getByLabel('Drain Reason filter options', {
        exact: true,
    })
    await expect(drainReasonDropdown).toBeVisible()
    await drainReasonDropdown
        .getByPlaceholder('Filter Drain Reason...')
        .fill('hardware')
    await page.keyboard.press('Escape')

    await expectActiveFilterTag(page, {
        columnHeader: 'Drain Reason',
        filterValue: 'hardware',
    })

    // Assert filtered rows changed and all contain the search term
    const filteredRows = table.locator('nve-grid-row')
    await expect(filteredRows.first()).toBeVisible()
    const filteredCount = await filteredRows.count()
    expect(filteredCount).toBeLessThan(unfilteredCount)
    expect(filteredCount).toBeGreaterThan(0)
    for (let i = 0; i < filteredCount; i++) {
        await expect(filteredRows.nth(i)).toContainText(/[Hh]ardware/)
    }
})
