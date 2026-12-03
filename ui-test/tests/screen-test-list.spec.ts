// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import {
    expectPageHeader,
    expectTable,
    expectTableRow,
    expectTableRowCount,
} from '@/utils/assertions'

test.describe('Screen Test Navigation', () => {
    test('nav dropdown renders all submenu items with Launch New styled as emphasis button', async ({
        page,
    }) => {
        await page.goto('/screen-test')

        const navButton = page.locator(
            'nve-button[popovertarget="nav-dropdown-screentest"]'
        )
        await expect(navButton).toBeVisible()
        await navButton.click()

        const dropdown = page.locator('nve-dropdown#nav-dropdown-screentest')
        await expect(dropdown).not.toHaveCSS('opacity', '0')

        const menu = dropdown.locator('nve-menu')

        await test.step('standard menu items render as plain links', async () => {
            for (const { label, path } of [
                {
                    label: 'Cluster Status',
                    path: '/screen-test/cluster-status',
                },
                { label: 'Search Runs', path: '/screen-test' },
                { label: 'Test Results', path: '/screen-test/test-results' },
                {
                    label: 'Metric Explorer',
                    path: '/screen-test/metrics/explore',
                },
            ]) {
                const link = menu.getByRole('link', {
                    name: label,
                    exact: true,
                })
                await expect.soft(link).toBeVisible()
                await expect
                    .soft(link)
                    .toHaveAttribute('href', `${path}?tenant=default`)
            }
        })

        await test.step('Status By Topology is hidden when topology is not enabled', async () => {
            const topologyItem = menu.getByRole('link', {
                name: 'Status By Topology',
                exact: true,
            })
            await expect(topologyItem).toHaveCount(0)
        })

        await test.step('Launch New renders with emphasis button via Formatter', async () => {
            const launchLink = menu.getByRole('link', {
                name: 'Launch New',
                exact: true,
            })
            await expect(launchLink).toBeVisible()
            await expect(launchLink).toHaveAttribute(
                'href',
                '/screen-test/new?tenant=default'
            )

            // Inside the link, this component provides styling, not a button role.
            const emphasisButton = launchLink.locator(
                'nve-button[interaction="emphasis"]'
            )
            await expect(emphasisButton).toBeVisible()

            await launchLink.click()
            await expect(page).toHaveURL(/\/screen-test\/new\?tenant=default$/)
        })
    })
})

test.describe('Screen Test List', () => {
    test('screenshot test', async ({ page }, testInfo) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)
        await takeScreenshot(page, testInfo)
    })

    test('active filter chip: label is selectable to copy, X removes filter', async ({
        page,
    }) => {
        await page.goto('/screen-test?filter_workflow_status=COMPLETED')
        await expectPageHeader(page)

        const chip = page
            .getByLabel('Active filters')
            .locator('nve-tag')
            .first()
        const label = chip.locator('span').first()

        await test.step('label text can be highlighted and copied', async () => {
            // The chip carries no click-to-copy handler; users copy by
            // selecting the label text, so it must opt out of the tag's
            // default user-select: none.
            await expect(label).toHaveCSS('user-select', 'text')

            // Triple-click selects the label the way a user drag-selects it.
            await label.click({ clickCount: 3 })
            await expect
                .poll(function readSelection() {
                    return page.evaluate(function () {
                        return document.getSelection()?.toString() ?? ''
                    })
                })
                .toContain('COMPLETED')
        })

        await test.step('close button still removes the filter', async () => {
            await chip.locator('nve-icon').last().click()
            await expect(page).not.toHaveURL(/filter_workflow_status/)
            await expect(page.getByText('No filters applied')).toBeVisible()
        })
    })

    test('table columns are visible', async ({ page }) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)

        const table = await expectTable(page)
        const header = table.locator('nve-grid-header')

        const columns = [
            'Workflow',
            'Run ID',
            'Script / Entrypoint',
            'Workflow Status',
            'Hostname',
            'Tags',
            'Created At',
            'Progress',
            'Nodes',
            'Results',
            'Actions',
        ]
        for (const column of columns) {
            await expect
                .soft(header.getByText(column, { exact: true }))
                .toBeVisible()
        }
    })

    test('all seeded runs appear in table', async ({ page }) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)

        await test.step('completed run is visible', async () => {
            await expectTableRow(page, {
                hasText: 'list-ui-wf-completed',
                ignoreStep: true,
            })
        })
        await test.step('failed run is visible', async () => {
            await expectTableRow(page, {
                hasText: 'list-ui-wf-failed',
                ignoreStep: true,
            })
        })
        await test.step('running run is visible', async () => {
            await expectTableRow(page, {
                hasText: 'list-ui-wf-running',
                ignoreStep: true,
            })
        })
    })

    test('workflow status filter shows only matching runs', async ({
        page,
    }) => {
        await test.step('filter by Completed', async () => {
            await page.goto('/screen-test?filter_workflow_status=COMPLETED')
            await expectPageHeader(page)

            await expectTableRowCount(page, { count: 1, ignoreStep: true })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-completed',
                ignoreStep: true,
            })
        })

        await test.step('filter by Failed', async () => {
            await page.goto('/screen-test?filter_workflow_status=FAILED')
            await expectTableRowCount(page, { count: 1, ignoreStep: true })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-failed',
                ignoreStep: true,
            })
        })

        await test.step('filter by Running', async () => {
            await page.goto('/screen-test?filter_workflow_status=RUNNING')
            await expectTableRowCount(page, { count: 1, ignoreStep: true })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-running',
                ignoreStep: true,
            })
        })
    })

    test('tags filter shows only matching run', async ({ page }) => {
        for (const { tag, workflowID } of [
            { tag: 'tag-alpha', workflowID: 'list-ui-wf-completed' },
            { tag: 'tag-beta', workflowID: 'list-ui-wf-failed' },
            { tag: 'tag-gamma', workflowID: 'list-ui-wf-running' },
        ]) {
            await page.goto(`/screen-test?filter_tags=${tag}`)
            await expectTableRowCount(page, { count: 1 })
            await expectTableRow(page, { hasText: workflowID })
        }
    })

    test('requested_by filter shows only matching run', async ({ page }) => {
        await page.goto('/screen-test')

        await expect(
            page.locator('nve-grid-column[data-col-id="requested_by"]')
        ).toBeVisible()

        for (const { requester, workflowID } of [
            {
                requester: 'requester-alpha',
                workflowID: 'list-ui-wf-completed',
            },
            { requester: 'requester-beta', workflowID: 'list-ui-wf-failed' },
            { requester: 'requester-gamma', workflowID: 'list-ui-wf-running' },
        ]) {
            await page.goto(`/screen-test?filter_requested_by=${requester}`)
            await expectTableRowCount(page, { count: 1 })
            await expectTableRow(page, { hasText: workflowID })
        }
    })

    test('script/entrypoint filter shows only matching runs', async ({
        page,
    }) => {
        const alphaFilter = encodeURIComponent('script-alpha.star → alpha_test')

        await test.step('filter by alpha_test shows 2 runs', async () => {
            await page.goto(
                `/screen-test?filter_script_entrypoint=${alphaFilter}`
            )
            await expectPageHeader(page)

            await expectTableRowCount(page, { count: 2, ignoreStep: true })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-completed',
                ignoreStep: true,
            })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-running',
                ignoreStep: true,
            })
        })

        await test.step('filter by beta_test shows 1 run', async () => {
            const betaFilter = encodeURIComponent(
                'script-beta.star → beta_test'
            )
            await page.goto(
                `/screen-test?filter_script_entrypoint=${betaFilter}`
            )

            await expectTableRowCount(page, { count: 1, ignoreStep: true })
            await expectTableRow(page, {
                hasText: 'list-ui-wf-failed',
                ignoreStep: true,
            })
        })
    })

    test('created_at sort orders runs by date', async ({ page }) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)

        const table = await expectTable(page)
        const rows = table.locator('nve-grid-row')

        await test.step('default DESC sort shows newest run first', async () => {
            await expect(rows.first()).toContainText('list-ui-wf-running')
            await expect(rows.last()).toContainText('list-ui-wf-completed')
        })

        await test.step('toggle to ASC sort shows oldest run first', async () => {
            const sortButton = table
                .locator('nve-grid-header')
                .locator(
                    'nve-grid-column[data-col-id="created_at"] nve-sort-button'
                )
            await sortButton.click()
            await page.waitForLoadState('networkidle')

            await expect(rows.first()).toContainText('list-ui-wf-completed')
            await expect(rows.last()).toContainText('list-ui-wf-running')
        })
    })

    test('hostname column shows node hostnames for completed run', async ({
        page,
        testData,
    }) => {
        const workflowID = testData['COMPLETED_WORKFLOW_ID']
        const hostnames = testData['COMPLETED_RUN_HOSTNAMES'].split(',')

        await page.goto('/screen-test')
        await expectPageHeader(page)

        const table = await expectTable(page)
        const completedRow = table
            .locator('nve-grid-row')
            .filter({ hasText: workflowID })

        await test.step('each hostname appears in the completed run row', async () => {
            for (const hostname of hostnames) {
                await expect
                    .soft(completedRow.getByText(hostname, { exact: true }))
                    .toBeVisible()
            }
        })
    })

    test('hostname filter shows only matching run', async ({ page }) => {
        await page.goto('/screen-test?filter_hostname=host-one')
        await expectPageHeader(page)
        await expectTableRowCount(page, { count: 1 })
        await expectTableRow(page, { hasText: 'list-ui-wf-completed' })
    })
})
