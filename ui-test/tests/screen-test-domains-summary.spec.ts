// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import { expectPageHeader, expectTable } from '@/utils/assertions'

const DOMAINS_SUMMARY_URL = '/screen-test/domains-summary'
const TABLE_SELECTOR = '#table-screentest-domains-summary-table'

// These scenarios share one server and each load the full module graph.
test.describe.configure({ mode: 'default' })

test.beforeEach(async ({ page }) => {
    await withRole(page, 'operator')
})

test('Domain Summary indicators preserve notification and override navigation context', async ({
    page,
    testData,
}, testInfo) => {
    test.slow()
    const domain = testData['DOMAIN']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()
    await page.goto(
        `${DOMAINS_SUMMARY_URL}?tenant=default&pipeline=e2e_touchless_pipeline&show_pre_reset_runs=true`
    )
    const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
    const row = table.locator('nve-grid-row').filter({ hasText: domain })
    const indicators = row.locator('[data-col-id="notifications"]')
    await expect(indicators).toHaveCount(1)
    await expect(indicators.getByRole('link')).toHaveCount(0)
    await expect(indicators.getByRole('button')).toHaveCount(3)
    for (const [label, color] of [
        ['Domain actions: 1', 'yellow-amber'],
        ['Rack actions: 1', 'blue-cobalt'],
    ]) {
        await expect(
            indicators
                .getByRole('button', { name: label, exact: true })
                .getByText(label, { exact: true })
        ).toHaveAttribute('color', color)
    }
    await expect(indicators).toContainText('MRST · 1')
    await expect(
        indicators.locator('nve-icon[name="exclamation-triangle"]')
    ).toHaveCount(2)
    await expect(indicators).not.toContainText('Affected nodes')
    await expect(
        row.locator(
            '[data-col-id="domain_actions"], [data-col-id="rack_actions"], [data-col-id="overrides"]'
        )
    ).toHaveCount(0)
    await takeScreenshot(page, testInfo, 'indicator-actions', true, {
        region: indicators,
    })
    await page
        .getByRole('combobox', { name: 'ScreenTest results view' })
        .selectOption('e2e_touchless_spec_pipeline')
    await expect(
        indicators.getByRole('button', {
            name: 'Domain actions: 1',
            exact: true,
        })
    ).toHaveAttribute(
        'data-topology-indicator-url',
        /pipeline=e2e_touchless_spec_pipeline&/
    )
    await indicators
        .getByRole('button', { name: 'Domain actions: 1', exact: true })
        .click()
    await expect(page).toHaveURL(/pipeline=e2e_touchless_spec_pipeline/)
    await expect(page).toHaveURL(/tab=action-notifications/)
    await page.goBack()
    await page
        .getByRole('combobox', { name: 'ScreenTest results view' })
        .selectOption('e2e_touchless_pipeline')
    await expect(
        indicators.getByRole('button', { name: 'Rack actions: 1', exact: true })
    ).toHaveAttribute(
        'data-topology-indicator-url',
        /pipeline=e2e_touchless_pipeline&/
    )
    await page.getByRole('checkbox', { name: 'Show pre-reset runs' }).check()
    await expect(
        indicators.getByRole('button', { name: 'Rack actions: 1', exact: true })
    ).toHaveAttribute('data-topology-indicator-url', /show_pre_reset_runs=true/)
    await indicators
        .getByRole('button', { name: 'Rack actions: 1', exact: true })
        .click()
    await expect(page).toHaveURL(new RegExp(`/screen-test/domain/${domain}\\?`))
    await expect(page).toHaveURL(/tab=topology-status/)
    await expectTable(page, {
        tableSelector: '#table-screentest-domain-racks-table',
    })
    await page.goBack()
    await indicators
        .getByRole('button', { name: 'MRST · 1', exact: true })
        .click()
    await expect(page).toHaveURL(/tab=threshold-overrides/)
    await expect(
        page.getByText('Summary navigation preview', { exact: true })
    ).toBeVisible()
    await page.goBack()
    await indicators
        .getByRole('button', { name: 'Domain actions: 1', exact: true })
        .press('Enter')
    await expect(page).toHaveURL(/tab=action-notifications/)
    await expect(page).toHaveURL(/tenant=default/)
    await expect(page).toHaveURL(/pipeline=e2e_touchless_pipeline\b/)
    await expect(page).toHaveURL(/show_pre_reset_runs=true/)
    const notificationsPanel = page.getByRole('tabpanel', {
        name: /Action notifications/,
    })
    await expect(notificationsPanel).toBeVisible()
    await expect(page.locator('body')).toHaveCSS('opacity', '1')
})

test('Domain and Rack detail pages keep notification scopes separate', async ({
    page,
    testData,
}, testInfo) => {
    test.slow()
    const domain = testData['DOMAIN']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()
    await page.goto(
        `/screen-test/domain/${domain}?tenant=default&pipeline=e2e_touchless_pipeline&show_pre_reset_runs=true&tab=action-notifications`
    )
    const detailTabs = page.getByLabel(/^(Domain|Rack) detail sections$/)
    const notificationsTab = detailTabs.getByText('Action notifications', {
        exact: true,
    })
    const notificationsPanel = page.getByRole('tabpanel', {
        name: /Action notifications/,
    })
    const openNotifications = notificationsPanel.getByRole('region', {
        name: 'Open notifications',
        exact: true,
    })
    await expect(
        openNotifications.getByTestId('open-notification')
    ).toHaveCount(1)
    await expect(
        openNotifications.getByText('Dismiss', { exact: true })
    ).toHaveAttribute('data-notification-key', 'domain-action')
    await expect(openNotifications).toContainText(
        `Domain ${domain} has insufficient nodes for MNST: 1/12 viable nodes (0 running, 1 waiting)`
    )
    await expect(openNotifications).toContainText(
        'Restore the domain to at least 12 viable nodes before E2E can continue'
    )
    await expect(
        openNotifications.getByText('Affected nodes: 1', { exact: true })
    ).toBeVisible()
    await expect(
        notificationsPanel.getByText(`Domain ${domain}`, { exact: true })
    ).toHaveCount(0)
    await expect(
        notificationsPanel.getByText(`Rack ${domain}`, { exact: true })
    ).toHaveCount(0)
    await expect(page.locator('[data-open-notifications-count]')).toHaveText(
        '1 open'
    )

    await expect(
        notificationsPanel.getByRole('heading', {
            name: 'Action notifications',
            exact: true,
        })
    ).toHaveCount(0)
    await expect(notificationsPanel).not.toContainText('Needs action')
    await expect(notificationsPanel).not.toContainText('Domain actions:')
    await expect(
        notificationsPanel.getByText('e2e_touchless_pipeline', { exact: true })
    ).toBeVisible()
    const historyAccordion = notificationsPanel.getByTestId(
        'notification-history'
    )
    await expect(historyAccordion).not.toHaveAttribute('expanded', '')
    const cleared = historyAccordion.getByTestId('notification-history-item')
    await expect(cleared).toHaveCount(1)
    await historyAccordion.locator('nve-accordion-header').click()
    await expect(historyAccordion).toHaveAttribute('expanded', '')
    await expect(cleared).toBeVisible()
    await expect(cleared).toContainText('Cleared')
    await expect(cleared).toContainText('Cleared automatically')
    await expect(
        cleared.getByText('Previously affected nodes: 1', { exact: true })
    ).toBeVisible()
    await expect(cleared).toContainText(
        'MRST passed after the fabric link was restored; no nodes require operator action'
    )
    await expect(cleared.getByText('Reopen', { exact: true })).toHaveCount(0)
    await historyAccordion.locator('nve-accordion-header').click()
    await expect(historyAccordion).not.toHaveAttribute('expanded', '')

    await test.step('switching pipelines filters both open notifications and history', async () => {
        const selector = page.getByRole('combobox', {
            name: 'ScreenTest results view',
        })
        for (const [value, label] of [
            ['e2e_touchless_spec_pipeline', 'e2e_touchless_spec_pipeline'],
        ]) {
            await selector.selectOption(value)
            await notificationsTab.click()
            await expect(
                notificationsPanel.getByText(label, { exact: true })
            ).toBeVisible()
            await expect(
                openNotifications.getByTestId('open-notification')
            ).toHaveCount(1)
            await expect(openNotifications).toContainText(`${label}: Domain`)
            await expect(cleared).toHaveCount(1)
            await expect(cleared).toContainText(`${label}: MRST passed`)
            await expect(
                page.locator('[data-open-notifications-count]')
            ).toHaveText('1 open')
        }
        await selector.selectOption({ label: 'Manual / Other' })
        await notificationsTab.click()
        await expect(notificationsPanel).toContainText(
            'Notifications are only available for registered pipelines.'
        )
        await expect(
            openNotifications.getByTestId('open-notification')
        ).toHaveCount(0)
        await expect(historyAccordion).toHaveCount(0)
        await expect(
            page.locator('[data-open-notifications-count]')
        ).toHaveText('0 open')

        await selector.selectOption('e2e_touchless_pipeline')
        await notificationsTab.click()
        await expect(openNotifications).toContainText(
            'e2e_touchless_pipeline: Domain'
        )
    })
    await test.step('rack notifications stay on the rack detail page', async () => {
        await detailTabs.getByText('Domain status', { exact: true }).click()
        const rackTable = await expectTable(page, {
            tableSelector: '#table-screentest-domain-racks-table',
        })
        const rackRow = rackTable
            .locator('nve-grid-row')
            .filter({ hasText: domain })
        await expect(
            rackTable
                .locator('nve-grid-header')
                .getByText('Indicators', { exact: true })
        ).toBeVisible()
        const rackIndicators = rackRow.locator('[data-col-id="notifications"]')
        await expect(
            rackIndicators.getByText('Rack actions: 1', { exact: true })
        ).toHaveAttribute('color', 'blue-cobalt')
        await expect(
            rackIndicators.locator('nve-icon[name="exclamation-triangle"]')
        ).toHaveCount(1)
        await expect(rackIndicators).not.toContainText('Domain actions')
        await expect(rackIndicators).not.toContainText('MRST')
        await rackIndicators
            .getByRole('button', { name: 'Rack actions: 1', exact: true })
            .click()
        await expect(page).toHaveURL(
            new RegExp(`/screen-test/domain/${domain}/rack/${domain}\\?`)
        )
        await expect(page).toHaveURL(/tab=action-notifications/)
        await expect(
            openNotifications.getByTestId('open-notification')
        ).toHaveCount(1)
        await expect(
            openNotifications.getByText('Dismiss', { exact: true })
        ).toHaveAttribute('data-notification-key', 'rack-action')
        await expect(openNotifications).toContainText(
            'reported an uncorrectable GPU memory error'
        )
        await expect(
            openNotifications.getByText('Affected nodes: 1', { exact: true })
        ).toBeVisible()
        await expect(openNotifications).toContainText(
            'rerun SNST before returning the node to screening'
        )
        await expect(
            notificationsPanel.getByText(`Rack ${domain}`, { exact: true })
        ).toHaveCount(0)
        await expect(
            notificationsPanel.getByText(`Domain ${domain}`, { exact: true })
        ).toHaveCount(0)
        await expect(
            page.locator('[data-open-notifications-count]')
        ).toHaveText('1 open')
    })
    await expect(page.locator('body')).toHaveCSS('opacity', '1')
    await takeScreenshot(page, testInfo)
})

test('switches Domain Summary results between Touchless, Touchless spec, and Manual runs', async ({
    page,
    testData,
}, testInfo) => {
    const domain = testData['DOMAIN']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()

    await page.goto(DOMAINS_SUMMARY_URL)
    await expectPageHeader(page)
    await expect(
        page.getByRole('heading', { name: 'Results view', exact: true })
    ).toBeVisible()

    const resultsView = page.getByTestId('screen-test-results-view')
    const resultsViewSelect = resultsView.getByRole('combobox', {
        name: 'ScreenTest results view',
    })
    let documentRequests = 0
    page.on('request', function countDocumentRequests(request) {
        if (request.resourceType() === 'document') {
            documentRequests++
        }
    })

    await test.step('Touchless is the default pipeline context', async () => {
        const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
        const header = table.locator('nve-grid-header')

        await expect(resultsViewSelect.locator('option:checked')).toHaveText(
            'e2e_touchless_pipeline'
        )
        await expect(
            header.getByText('Pipeline Status', { exact: true })
        ).toBeVisible()

        await page
            .locator('nve-icon-button[aria-label="About results views"]')
            .click()
        await expect(page.locator('#results-view-help')).toContainText(
            'Pipeline resets do not apply'
        )
        await page.keyboard.press('Escape')
    })

    await test.step('Touchless spec changes the phase set and drill-down context', async () => {
        await resultsViewSelect.selectOption({
            label: 'e2e_touchless_spec_pipeline',
        })
        await expect(page).toHaveURL(/\bpipeline=e2e_touchless_spec_pipeline\b/)

        const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
        const header = table.locator('nve-grid-header')
        const row = table.locator('nve-grid-row').filter({ hasText: domain })

        await expect(row.locator('[data-col-id="phase:SNST"]')).toContainText(
            'fail'
        )
        await expect(
            header.getByText('FAST_IN_DOMAIN', { exact: true })
        ).toBeVisible()
        await expect(
            header.getByText('Indicators', { exact: true })
        ).toBeVisible()
        await expect(row).toContainText('Domain actions: 1')
        await expect(row).toContainText('Rack actions: 1')
        const domainLink = row.getByRole('link', { name: domain })
        await expect(domainLink).toHaveAttribute(
            'href',
            /pipeline=e2e_touchless_spec_pipeline/
        )
        await expect(domainLink).toHaveAttribute('href', /tenant=default/)
    })

    for (const selected of [
        { id: 'e2e_touchless_spec_pipeline', phase: 'MNST' },
    ]) {
        await test.step(`${selected.id} preserves override and notification scope on table refresh`, async () => {
            // Reselecting the current view starts a redundant page swap that can overwrite the sort response.
            const current = await resultsViewSelect
                .locator('option:checked')
                .textContent()
            if (current?.trim() !== selected.id) {
                await resultsViewSelect.selectOption(selected.id)
            }
            const table = await expectTable(page, {
                tableSelector: TABLE_SELECTOR,
            })
            const row = table
                .getByTestId('table-row')
                .filter({ hasText: domain })
            const indicator = row.getByRole('button', {
                name: `${selected.phase} · 1`,
                exact: true,
            })
            await expect(indicator).toBeVisible()
            await expect(
                row.getByRole('button', { name: 'MRST · 1', exact: true })
            ).toHaveCount(0)
            const sortResponse = page.waitForResponse(
                function isSummarySort(response) {
                    const url = new URL(response.url())
                    return (
                        url.pathname === DOMAINS_SUMMARY_URL &&
                        url.searchParams.get('sort') === 'domain'
                    )
                }
            )
            await table
                .getByTestId('table-column')
                .filter({ has: page.getByText('Domain', { exact: true }) })
                .getByTestId('column-sort')
                .click()
            expect((await sortResponse).status()).toBe(200)
            expect(
                new URL((await sortResponse).url()).searchParams.get('pipeline')
            ).toBe(selected.id)
            await expect(page).toHaveURL(/sort=domain/)
            await expect(page).toHaveURL(new RegExp(`pipeline=${selected.id}`))
            await expect(indicator).toBeVisible()
            const pageSizeResponse = page.waitForResponse(
                function isSummaryPageSize(response) {
                    const url = new URL(response.url())
                    return (
                        url.pathname === DOMAINS_SUMMARY_URL &&
                        url.searchParams.get('page_size') === '50'
                    )
                }
            )
            await table
                .getByRole('combobox', { name: 'Rows per page' })
                .selectOption('50')
            expect((await pageSizeResponse).status()).toBe(200)
            expect(
                new URL((await pageSizeResponse).url()).searchParams.get(
                    'pipeline'
                )
            ).toBe(selected.id)
            await expect(page).toHaveURL(/page_size=50/)
            await expect(page).toHaveURL(new RegExp(`pipeline=${selected.id}`))
            await expect(indicator).toBeVisible()
            await expect(row).toContainText('Domain actions: 1')
            await expect(row).toContainText('Rack actions: 1')
            await expect(
                row.getByRole('button', { name: 'MRST · 1', exact: true })
            ).toHaveCount(0)
            await expect(indicator).toHaveAttribute(
                'data-topology-indicator-url',
                new RegExp(`pipeline=${selected.id}.*tab=threshold-overrides`)
            )
            await expect(
                row.getByRole('link', { name: domain, exact: true })
            ).toHaveAttribute('href', new RegExp(`pipeline=${selected.id}`))
        })
    }

    await test.step('Manual / Other excludes pipeline runs and has no reset control', async () => {
        await resultsViewSelect.selectOption({ label: 'Manual / Other' })
        await expect(page).toHaveURL(/\bview=others\b/)
        await expect(page).not.toHaveURL(/show_pre_reset_runs=true/)
        await expect(
            page.getByRole('checkbox', { name: 'Show pre-reset runs' })
        ).toHaveCount(0)

        const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
        const header = table.locator('nve-grid-header')
        const row = table.locator('nve-grid-row').filter({ hasText: domain })
        await expect(row.locator('[data-col-id="phase:SNST"]')).toContainText(
            'cxl'
        )
        await expect(
            header.getByText('Pipeline Status', { exact: true })
        ).toHaveCount(0)
        await expect(row).not.toContainText('Domain actions:')
        await expect(row).not.toContainText('Rack actions:')
        await expect(
            row.getByRole('button', { name: /^(MRST|MNST|FAST_IN_DOMAIN) · / })
        ).toHaveCount(0)
    })

    await test.step('table filters preserve the Manual results context', async () => {
        await page.getByLabel('Filter In Cluster', { exact: true }).click()
        await page
            .getByLabel('In Cluster filter options', { exact: true })
            .locator('nve-menu')
            .getByRole('option', { name: 'yes', exact: true })
            .click()

        await expect(page).toHaveURL(/filter_in_cluster=yes/)
        await expect(page).toHaveURL(/\bview=others\b/)
        await expect(resultsViewSelect).toHaveValue(/[?&]view=others\b/)
        const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
        const row = table.locator('nve-grid-row').filter({ hasText: domain })
        await expect(row.locator('[data-col-id="phase:SNST"]')).toContainText(
            'cxl'
        )
        await expect(row.getByRole('link', { name: domain })).toHaveAttribute(
            'href',
            /view=others/
        )
        await expect(
            table
                .locator('nve-grid-header')
                .getByText('Pipeline Status', { exact: true })
        ).toHaveCount(0)
    })

    expect(
        documentRequests,
        'results view switches must not reload the page'
    ).toBe(0)

    await takeScreenshot(page, testInfo)
})

test('history controls wait for table initialization on Summary, Domain, and Rack pages', async ({
    page,
    testData,
}) => {
    test.slow()
    const domain = testData['DOMAIN']
    const node = testData['NODE']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()
    expect(node, 'NODE must be seeded').toBeTruthy()
    const pageErrors: string[] = []
    page.on('pageerror', function recordPageError(error) {
        pageErrors.push(error.message)
    })

    for (const { path, rowName, result } of [
        { path: DOMAINS_SUMMARY_URL, rowName: domain, result: 'pass' },
        {
            path: `/screen-test/domain/${domain}`,
            rowName: domain,
            result: 'pass',
        },
        {
            path: `/screen-test/domain/${domain}/rack/${domain}`,
            rowName: node,
            result: 'passed',
        },
    ]) {
        await test.step(`history control waits for scripts on ${path}`, async () => {
            let releaseScripts!: () => void
            const scriptsReady = new Promise<void>(function waitForRelease(
                resolve
            ) {
                releaseScripts = resolve
            })
            await page.route('**/*.js', async function holdScripts(route) {
                await scriptsReady
                await route.fallback()
            })
            const toggle = page.getByRole('checkbox', {
                name: 'Show pre-reset runs',
            })
            try {
                await page.goto(
                    `${path}?pipeline=e2e_touchless_pipeline&show_pre_reset_runs=true`,
                    {
                        waitUntil: 'commit',
                    }
                )
                await expect(toggle).toBeChecked()
                await expect(toggle).toBeDisabled()
            } finally {
                releaseScripts()
                await page.unroute('**/*.js')
            }
            await page.waitForLoadState('domcontentloaded')
            await expect(toggle).toBeEnabled()
            const row = page
                .getByTestId('table-row')
                .filter({ hasText: rowName })
            const phaseResult =
                result === 'passed'
                    ? row.getByText(/^passed\s*×1$/)
                    : row.getByText(result, { exact: true })
            await expect(phaseResult).toBeVisible()
            const refresh = page.waitForResponse(
                function isHistoryRefresh(response) {
                    const url = new URL(response.url())
                    return (
                        url.pathname === path &&
                        !url.searchParams.has('show_pre_reset_runs') &&
                        response.request().headers()['hx-request'] === 'true'
                    )
                }
            )
            await toggle.uncheck()
            expect((await refresh).status()).toBe(200)
            await expect(phaseResult).toHaveCount(0)

            const selector = page.getByRole('combobox', {
                name: 'ScreenTest results view',
            })
            await selector.selectOption({ label: 'Manual / Other' })
            await expect(toggle).toHaveCount(0)
            await selector.selectOption('e2e_touchless_pipeline')
            await toggle.check()
            await expect(phaseResult).toBeVisible()
        })
    }
    expect(pageErrors).toEqual([])
})

test('pre-reset runs are hidden by default and can be shown', async ({
    page,
    testData,
}) => {
    const domain = testData['DOMAIN']
    const node = testData['NODE']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()
    expect(node, 'NODE must be seeded').toBeTruthy()

    await page.goto(DOMAINS_SUMMARY_URL)
    const table = await expectTable(page, { tableSelector: TABLE_SELECTOR })
    const row = table.locator('nve-grid-row').filter({ hasText: domain })
    await expect(row).toBeVisible()

    const showPreResetRuns = page.getByRole('checkbox', {
        name: 'Show pre-reset runs',
    })
    await expect(showPreResetRuns).not.toBeChecked()

    await test.step('the pre-reset explanation describes reset handling', async () => {
        const helpButton = page.locator(
            'nve-icon-button[aria-label="About pre-reset runs"]'
        )
        await helpButton.click()

        const help = page.locator('#pre-reset-runs-help')
        await expect(help).toHaveCSS('opacity', /^[1-9]/)
        await expect(help).toContainText('full or targeted reset')
        await page.keyboard.press('Escape')
    })

    await test.step('reset-aware state hides the seeded phase results', async () => {
        await expect(
            row.locator('[data-col-id="phase:SNST"]').getByText('-', {
                exact: true,
            })
        ).toBeVisible()
    })

    await test.step('the control restores pre-reset results without leaving the page', async () => {
        await showPreResetRuns.check()
        await expect(page).toHaveURL(/show_pre_reset_runs=true/)
        await expect(
            row.locator('[data-col-id="phase:SNST"]').getByText('pass')
        ).toBeVisible()
    })

    await test.step('the history view is inherited by the Domain and Rack pages', async () => {
        await row.getByRole('link', { name: domain, exact: true }).click()
        await expect(page).toHaveURL(/\bpipeline=e2e_touchless_pipeline\b/)
        await expect(page).toHaveURL(
            new RegExp(
                `/screen-test/domain/${domain}\\?.*show_pre_reset_runs=true`
            )
        )
        await expect(
            page.getByRole('checkbox', { name: 'Show pre-reset runs' })
        ).toBeChecked()

        const rackTable = await expectTable(page, {
            tableSelector: '#table-screentest-domain-racks-table',
        })
        const rackRow = rackTable
            .locator('nve-grid-row')
            .filter({ hasText: domain })
        await expect(
            rackRow.locator('[data-col-id="phase:SNST"]').getByText('pass')
        ).toBeVisible()

        const domainHistoryToggle = page.getByRole('checkbox', {
            name: 'Show pre-reset runs',
        })
        await domainHistoryToggle.uncheck()
        await expect(
            rackRow.locator('[data-col-id="phase:SNST"]').getByText('-', {
                exact: true,
            })
        ).toBeVisible()

        await domainHistoryToggle.check()
        await expect(
            rackRow.locator('[data-col-id="phase:SNST"]').getByText('pass')
        ).toBeVisible()

        await rackRow.getByRole('link', { name: domain, exact: true }).click()
        await expect(page).toHaveURL(/\bpipeline=e2e_touchless_pipeline\b/)
        await expect(page).toHaveURL(
            new RegExp(
                `/screen-test/domain/${domain}/rack/${domain}\\?.*show_pre_reset_runs=true`
            )
        )
        await expect(
            page.getByRole('checkbox', { name: 'Show pre-reset runs' })
        ).toBeChecked()

        const nodeTable = await expectTable(page, {
            tableSelector: '#table-screentest-rack-detail-table',
        })
        const nodeRow = nodeTable
            .locator('nve-grid-row')
            .filter({ hasText: node })
        const nodeSNSTBadge = nodeRow
            .locator('[data-col-id="phase:SNST"] nve-badge')
            .first()
        await expect(nodeSNSTBadge).toBeVisible()
        await expect(nodeSNSTBadge).toHaveText('passed')

        await page
            .getByRole('checkbox', { name: 'Show pre-reset runs' })
            .uncheck()
        await expect(page).not.toHaveURL(/show_pre_reset_runs=true/)
        await expect(
            nodeRow.locator('[data-col-id="phase:SNST"]').getByText('-', {
                exact: true,
            })
        ).toBeVisible()
    })
})
