// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'

test('MNST ready count excludes a node that left its slurm reservation', async ({
    page,
    testData,
}, testInfo) => {
    const liveHost = testData['RECONCILE_LIVE_HOST'] ?? ''
    const staleHost = testData['RECONCILE_STALE_HOST'] ?? ''
    expect(
        liveHost,
        'RECONCILE_LIVE_HOST must be seeded by test setup'
    ).toBeTruthy()
    expect(
        staleHost,
        'RECONCILE_STALE_HOST must be seeded by test setup'
    ).toBeTruthy()

    await test.step('navigate to page without mocking the backend', async () => {
        await page.goto('/screen-test/pipeline/touchless?tenant=default')
    })

    await test.step('MNST shows exactly the reservation-placed node as ready', async () => {
        await expect(
            page.getByLabel('phase MNST').getByText('1 Ready')
        ).toBeVisible()
    })

    await test.step('the live node is clickable in the MNST waffle', async () => {
        await expect(page.getByRole('link', { name: liveHost })).toHaveCount(1)
    })

    await test.step('the stale node -- reconciled away -- never renders', async () => {
        await expect(page.getByRole('link', { name: staleHost })).toHaveCount(0)
    })

    await test.step('overview bar MISSING tile counts the stale node and links to the filtered log', async () => {
        const bar = page.getByRole('region', { name: 'Pipeline overview' })
        await expect
            .soft(bar.getByText('MISSING', { exact: true }))
            .toBeVisible()
        // only MISSING is 1 here -- IN PIPELINE is 3 (live/snst/mrst), breakfix/unhealthy are 0
        await expect.soft(bar.getByText('1 nodes')).toBeVisible()

        const missingLink = bar.getByRole('link', {
            name: 'View missing nodes in log',
        })
        await expect(missingLink).toBeVisible()
        const href = await missingLink.getAttribute('href')
        expect(href).not.toBeNull()
        const url = new URL(href!, page.url())
        expect(url.pathname).toBe('/screen-test/pipeline/touchless/log')
        expect.soft(url.searchParams.get('filter_is_missing')).toBe('true')
        expect.soft(url.searchParams.get('filter_domain_status')).toBe('active')
        expect.soft(url.searchParams.get('latest_only')).toBe('true')
    })

    await expect(page.getByRole('img', { name: /pipeline/i })).toBeVisible()
    await page.waitForLoadState('networkidle')
    await takeScreenshot(page, testInfo)
})

function hostnames(phaseId: string, status: string, count: number): string[] {
    return Array.from({ length: count }, function makeId(_, i) {
        return `host-${phaseId.toLowerCase()}-${status}-${String(i + 1).padStart(3, '0')}`
    })
}

const mockMetrics = {
    phaseMetrics: [
        {
            phaseId: 'SNST',
            avgRunningSeconds: 300,
            readyNodeIds: hostnames('SNST', 'ready', 220),
            runningNodeIds: hostnames('SNST', 'running', 24),
            failedNodeIds: [],
            erroredNodeIds: [],
            skippedNodeIds: [],
        },
        {
            phaseId: 'MNST',
            avgRunningSeconds: 1800,
            readyNodeIds: hostnames('MNST', 'ready', 22),
            runningNodeIds: hostnames('MNST', 'running', 10),
            failedNodeIds: hostnames('MNST', 'failed', 3),
            erroredNodeIds: [],
            skippedNodeIds: hostnames('MNST', 'skipped', 3),
        },
        {
            phaseId: 'MRST',
            avgRunningSeconds: 60,
            readyNodeIds: hostnames('MRST', 'ready', 12),
            runningNodeIds: hostnames('MRST', 'running', 8),
            failedNodeIds: [],
            erroredNodeIds: hostnames('MRST', 'errored', 2),
            skippedNodeIds: [],
        },
        {
            phaseId: 'WLST',
            avgRunningSeconds: 900,
            readyNodeIds: hostnames('WLST', 'ready', 14),
            runningNodeIds: hostnames('WLST', 'running', 6),
            failedNodeIds: [],
            erroredNodeIds: [],
            skippedNodeIds: [],
        },
    ],
    handoffMetrics: [
        {
            handoffId: 'breakfix',
            count: 32,
            nodeIds: hostnames('breakfix', 'handoff', 32),
        },
        {
            handoffId: 'unhealthy',
            count: 18,
            nodeIds: hostnames('unhealthy', 'handoff', 18),
        },
        {
            handoffId: 'healthy',
            count: 98,
            nodeIds: hostnames('healthy', 'handoff', 98),
        },
    ],
    updatedAt: '2026-05-17T17:24:53.000Z',
}

const mockOverviewStats = {
    shortWindowLabel: '24h',
    longWindowLabel: '7d',
    rateUnit: 'day',
    inPipelineCount: 325,
    inPipelineRunning: 48,
    throughputCount: 96,
    throughputRate: 4.0,
    throughputAvg: 88.5,
    failureRate: 0.05,
    avgCycleSeconds: 10020,
    p95CycleSeconds: 21600,
    prevCycleSeconds: 9360,
    breakfixCount: 12,
    breakfixAvg: 10.3,
    unhealthyCount: 3,
    missingCount: 7,
}

const mockTopology = {
    pipeline: 'e2e_touchless_pipeline',
    phases: [
        {
            id: 'SNST',
            label: 'SNST',
            reservationName: 'oos_val_screentest_reservation',
            order: 1,
        },
        {
            id: 'MNST',
            label: 'MNST',
            reservationName: 'oos_val_screentest_reservation',
            order: 2,
        },
        {
            id: 'MRST',
            label: 'MRST',
            reservationName: 'MRST_WLST_RESERVATION',
            order: 3,
        },
        {
            id: 'WLST',
            label: 'WLST',
            reservationName: 'MRST_WLST_RESERVATION',
            order: 4,
        },
    ],
    edges: [
        {
            id: 'SNST-MNST',
            fromPhaseId: 'SNST',
            toPhaseId: 'MNST',
            relationship: 'SAME_RESERVATION',
        },
        {
            id: 'MNST-MRST',
            fromPhaseId: 'MNST',
            toPhaseId: 'MRST',
            relationship: 'PHYSICAL_MOVE',
        },
        {
            id: 'MRST-WLST',
            fromPhaseId: 'MRST',
            toPhaseId: 'WLST',
            relationship: 'SAME_RESERVATION',
        },
    ],
    handoffs: [
        {
            id: 'breakfix',
            label: 'Breakfix',
            kind: 'BREAKFIX',
            reservationName: 'oos_val_screentest_failed_reservation',
            sourceId: 'SNST-MNST',
            targetId: 'oos_val_screentest_reservation',
        },
        {
            id: 'unhealthy',
            label: 'Unhealthy',
            kind: 'UNHEALTHY',
            reservationName: 'oos_val_screentest_unhealthy_node_reservation',
        },
        {
            id: 'healthy',
            label: 'Healthy',
            kind: 'HEALTHY',
            reservationName: 'oos_val_screentest_healthy_node_reservation',
        },
    ],
}

test('touchless pipeline page renders mock graph structure', async ({
    page,
}, testInfo) => {
    await page.route(
        '**/screen-test/pipeline/touchless/state-summary**',
        async function (route) {
            await route.fulfill({ json: { ...mockTopology, ...mockMetrics } })
        }
    )
    await page.route(
        '**/screen-test/pipeline/touchless/overview**',
        async function (route) {
            await route.fulfill({ json: mockOverviewStats })
        }
    )

    await test.step('navigate to page', async () => {
        await page.goto('/screen-test/pipeline/touchless?tenant=default')
    })

    await test.step('breadcrumb shows current page', async () => {
        await expect(
            page.getByRole('link', { name: 'Screen Tests' })
        ).toBeVisible()
        await expect(
            page.getByRole('link', { name: 'Touchless Pipeline' })
        ).toBeVisible()
    })

    await test.step('canvas exposes pipeline as accessible image', async () => {
        await expect(page.getByRole('img', { name: /pipeline/i })).toBeVisible()
    })

    await test.step('every pipeline phase renders as a tank', async () => {
        for (const phase of ['SNST', 'MNST', 'MRST', 'WLST']) {
            await expect.soft(page.getByLabel(`phase ${phase}`)).toBeVisible()
        }
    })

    await test.step('every handoff drain is labeled', async () => {
        for (const handoff of ['Breakfix', 'Unhealthy', 'Healthy']) {
            await expect
                .soft(page.getByLabel(`handoff ${handoff}`))
                .toBeVisible()
        }
    })

    await test.step('handoff waffle cells link to touchless logs', async () => {
        const cell = page.getByRole('link', {
            name: 'host-breakfix-handoff-001',
        })
        await expect(cell).toHaveCount(1)
        await expect(cell).toHaveAttribute(
            'href',
            /\/screen-test\/pipeline\/touchless\/log\?.*filter_hostname=host-breakfix-handoff-001/
        )
    })

    await test.step('waffle annotation shows non-zero status counts per phase', async () => {
        // MNST: 3 failed (domain paused) + 3 skipped + 22 ready
        await expect
            .soft(page.getByLabel('phase MNST').getByText('3 Failed'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase MNST').getByText('3 Skipped'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase MNST').getByText('22 Ready'))
            .toBeVisible()
        // MRST: 2 errored + 12 ready
        await expect
            .soft(page.getByLabel('phase MRST').getByText('2 Errored'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase MRST').getByText('12 Ready'))
            .toBeVisible()
        // SNST and WLST: no failures, only ready counts
        await expect
            .soft(page.getByLabel('phase SNST').getByText('220 Ready'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase WLST').getByText('14 Ready'))
            .toBeVisible()
    })

    await test.step('Healthy handoff renders in tank row above Breakfix and Unhealthy', async () => {
        const healthyBox = await page
            .getByLabel('handoff Healthy')
            .boundingBox()
        const breakfixBox = await page
            .getByLabel('handoff Breakfix')
            .boundingBox()
        expect(healthyBox).not.toBeNull()
        expect(breakfixBox).not.toBeNull()
        // Healthy moved to the tank row — it must appear above the handoff row
        expect(healthyBox!.y).toBeLessThan(breakfixBox!.y)
    })

    await test.step('WLST to Healthy pipe edge renders', async () => {
        // horizontal SVG paths have zero geometric height — check presence not visibility
        await expect
            .soft(page.getByLabel('edge WLST-healthy', { exact: true }))
            .toHaveCount(1)
    })

    await test.step('hovering a waffle cell shows a tooltip with the node hostname', async () => {
        const cell = page.getByRole('link', {
            name: 'host-mnst-failed-001',
        })
        await expect(cell).toHaveCount(1)
        await cell.hover()

        const rect = cell.locator('rect')
        await expect.soft(rect).toHaveCSS('stroke-width', '2px')

        const tooltip = page
            .locator('body > nve-tooltip')
            .filter({ hasText: 'host-mnst-failed-001' })
        await expect(tooltip).toHaveCSS('opacity', '1')

        const cellBox = await rect.boundingBox()
        const tooltipBox = await tooltip.boundingBox()
        expect(cellBox).not.toBeNull()
        expect(tooltipBox).not.toBeNull()

        const cellCenterX = cellBox!.x + cellBox!.width / 2
        const tooltipCenterX = tooltipBox!.x + tooltipBox!.width / 2
        expect(Math.abs(tooltipCenterX - cellCenterX)).toBeLessThan(24)
        expect(tooltipBox!.y + tooltipBox!.height).toBeLessThanOrEqual(
            cellBox!.y + 8
        )
    })

    await test.step('MNST pipe is longer than MRST pipe reflecting latency difference', async () => {
        // mock: MNST avgRunningSeconds=1800, MRST avgRunningSeconds=60
        const mnstBox = await page
            .getByLabel('edge MNST-MRST', { exact: true })
            .boundingBox()
        const mrstWlstBox = await page
            .getByLabel('edge MRST-WLST', { exact: true })
            .boundingBox()
        expect(mnstBox).not.toBeNull()
        expect(mrstWlstBox).not.toBeNull()
        expect(mnstBox!.width).toBeGreaterThan(mrstWlstBox!.width)
    })

    await test.step('overview bar renders all stat labels', async () => {
        const bar = page.getByRole('region', { name: 'Pipeline overview' })
        await expect
            .soft(bar.getByText('IN PIPELINE', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('THROUGHPUT', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('AVG CYCLE TIME', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('P95 CYCLE TIME', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('SENT TO BREAKFIX', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('SENT TO UNHEALTHY', { exact: true }))
            .toBeVisible()
        await expect
            .soft(bar.getByText('MISSING', { exact: true }))
            .toBeVisible()
    })

    await test.step('overview bar shows correct primary values', async () => {
        const bar = page.getByRole('region', { name: 'Pipeline overview' })
        await expect.soft(bar.getByText('325 nodes')).toBeVisible()
        await expect.soft(bar.getByText('48 running')).toBeVisible()
        await expect
            .soft(bar.getByText('4 nodes / day @ 5% failure'))
            .toBeVisible()
        await expect
            .soft(bar.getByText('last 24h · 7d avg 88.5 / day'))
            .toBeVisible()
        await expect.soft(bar.getByText('2h 47m')).toBeVisible()
        await expect
            .soft(bar.getByText('last 7d · baseline 2h 36m'))
            .toBeVisible()
        await expect.soft(bar.getByText('6h 0m')).toBeVisible()
        await expect
            .soft(bar.getByText('last 7d', { exact: true }))
            .toBeVisible()
        await expect.soft(bar.getByText('12 nodes')).toBeVisible()
        await expect
            .soft(bar.getByText('last 24h · 7d avg 10.3 / day'))
            .toBeVisible()
        await expect
            .soft(bar.getByText('last 24h', { exact: true }))
            .toBeVisible()
        await expect.soft(bar.getByText('7 nodes')).toBeVisible()
    })

    await test.step('MISSING tile links to the log is_missing filter', async () => {
        const bar = page.getByRole('region', { name: 'Pipeline overview' })
        const missingLink = bar.getByRole('link', {
            name: 'View missing nodes in log',
        })
        await expect(missingLink).toBeVisible()
        const href = await missingLink.getAttribute('href')
        expect(href).not.toBeNull()
        const url = new URL(href!, page.url())
        expect(url.pathname).toBe('/screen-test/pipeline/touchless/log')
        // the log's is_missing filter is computed live server-side, so the link doesn't need
        // to enumerate a (capped) hostname sample the way this used to.
        expect.soft(url.searchParams.get('filter_is_missing')).toBe('true')
        expect.soft(url.searchParams.get('filter_domain_status')).toBe('active')
        expect.soft(url.searchParams.get('latest_only')).toBe('true')
    })

    await test.step('overview bar shows no badges — all counts are plain text', async () => {
        const bar = page.getByRole('region', { name: 'Pipeline overview' })
        await expect(bar.locator('nve-badge')).toHaveCount(0)
    })

    await test.step('info tooltip appears on hover for IN PIPELINE stat', async () => {
        const infoBtn = page.locator(
            'nve-icon-button[aria-label="About IN PIPELINE"]'
        )
        await expect(infoBtn).toBeVisible()
        await infoBtn.hover()
        const tooltip = page.locator('#overview-in-pipeline-tip')
        await expect(tooltip).toHaveCSS('opacity', '1')
    })

    await takeScreenshot(page, testInfo)

    await test.step('hovering a handoff waffle cell shows a tooltip with the node hostname', async () => {
        const cell = page.getByRole('link', {
            name: 'host-breakfix-handoff-001',
        })
        await expect(cell).toHaveCount(1)
        await cell.hover()

        const rect = cell.locator('rect')
        await expect.soft(rect).toHaveCSS('stroke-width', '2px')

        const tooltip = page
            .locator('body > nve-tooltip')
            .filter({ hasText: 'host-breakfix-handoff-001' })
        await expect(tooltip).toHaveCSS('opacity', '1')
    })

    await test.step('clicking a handoff waffle cell opens the touchless log filtered to that node', async () => {
        const cell = page.getByRole('link', {
            name: 'host-breakfix-handoff-001',
        })
        await cell.click()
        await expect(page).toHaveURL(/\/screen-test\/pipeline\/touchless\/log/)

        const url = new URL(page.url())
        expect
            .soft(url.searchParams.get('filter_hostname'))
            .toBe('host-breakfix-handoff-001')
        expect.soft(url.searchParams.get('group_by')).toBe('domain_name')
        expect.soft(url.searchParams.get('tenant')).toBe('default')

        await page.goto('/screen-test/pipeline/touchless?tenant=default')
    })

    await test.step('clicking a waffle cell opens the touchless log filtered to that node', async () => {
        const cell = page.getByRole('link', {
            name: 'host-mnst-failed-001',
        })
        await cell.click()
        await expect(page).toHaveURL(/\/screen-test\/pipeline\/touchless\/log/)

        const url = new URL(page.url())
        expect
            .soft(url.searchParams.get('filter_hostname'))
            .toBe('host-mnst-failed-001')
        expect.soft(url.searchParams.get('group_by')).toBe('domain_name')
        expect.soft(url.searchParams.get('tenant')).toBe('default')
    })
})

test('polling updates pipeline metrics after 30 minutes', async ({
    page,
}, testInfo) => {
    const state1Metrics = {
        phaseMetrics: [
            {
                phaseId: 'SNST',
                avgRunningSeconds: 900,
                readyNodeIds: hostnames('SNST', 'ready', 10),
                runningNodeIds: hostnames('SNST', 'running', 5),
                failedNodeIds: [],
                erroredNodeIds: [],
                skippedNodeIds: [],
            },
        ],
        handoffMetrics: [],
        updatedAt: new Date().toISOString(),
    }

    const state2Metrics = {
        phaseMetrics: [
            {
                phaseId: 'SNST',
                avgRunningSeconds: 1800,
                readyNodeIds: hostnames('SNST', 'ready', 6),
                runningNodeIds: hostnames('SNST', 'running', 2),
                failedNodeIds: hostnames('SNST', 'failed', 2),
                erroredNodeIds: [],
                skippedNodeIds: [],
            },
            {
                phaseId: 'MNST',
                avgRunningSeconds: 720,
                readyNodeIds: hostnames('MNST', 'ready', 4),
                runningNodeIds: hostnames('MNST', 'running', 3),
                failedNodeIds: hostnames('MNST', 'failed', 1),
                erroredNodeIds: [],
                skippedNodeIds: hostnames('MNST', 'skipped', 1),
            },
            {
                phaseId: 'MRST',
                avgRunningSeconds: 240,
                readyNodeIds: hostnames('MRST', 'ready', 4),
                runningNodeIds: hostnames('MRST', 'running', 2),
                failedNodeIds: [],
                erroredNodeIds: hostnames('MRST', 'errored', 1),
                skippedNodeIds: [],
            },
            {
                phaseId: 'WLST',
                avgRunningSeconds: 360,
                readyNodeIds: hostnames('WLST', 'ready', 3),
                runningNodeIds: hostnames('WLST', 'running', 2),
                failedNodeIds: [],
                erroredNodeIds: [],
                skippedNodeIds: [],
            },
        ],
        handoffMetrics: [
            {
                handoffId: 'breakfix',
                count: 3,
                nodeIds: hostnames('breakfix', 'handoff', 3),
            },
            {
                handoffId: 'unhealthy',
                count: 2,
                nodeIds: hostnames('unhealthy', 'handoff', 2),
            },
            {
                handoffId: 'healthy',
                count: 6,
                nodeIds: hostnames('healthy', 'handoff', 6),
            },
        ],
        updatedAt: new Date().toISOString(),
    }

    await page.clock.install()

    let callCount = 0
    await page.route(
        '**/screen-test/pipeline/touchless/state-summary**',
        async function (route) {
            callCount++
            await route.fulfill({
                json: {
                    ...mockTopology,
                    ...(callCount === 1 ? state1Metrics : state2Metrics),
                },
            })
        }
    )
    await page.route(
        '**/screen-test/pipeline/touchless/overview**',
        async function (route) {
            await route.fulfill({ json: mockOverviewStats })
        }
    )

    await test.step('navigate to page', async () => {
        await page.goto('/screen-test/pipeline/touchless')
    })

    await test.step('initial state shows only SNST', async () => {
        await expect
            .soft(page.getByLabel('phase SNST').getByText('10 Ready'))
            .toBeVisible()
        // MNST is always rendered as part of the topology; with no metric it shows '—'
        await expect
            .soft(page.getByLabel('phase MNST').getByText('—'))
            .toBeVisible()
    })

    await test.step('advance clock by 30 minutes to trigger next poll', async () => {
        await page.clock.fastForward(30 * 60 * 1_000)
    })

    await test.step('updated state shows all four phases', async () => {
        await expect
            .soft(page.getByLabel('phase SNST').getByText('6 Ready'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase MNST').getByText('4 Ready'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase MRST').getByText('4 Ready'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('phase WLST').getByText('3 Ready'))
            .toBeVisible()
    })

    await test.step('handoff counts update after poll', async () => {
        await expect
            .soft(page.getByLabel('handoff Breakfix').getByText('3'))
            .toBeVisible()
        await expect
            .soft(page.getByLabel('handoff Healthy').getByText('6'))
            .toBeVisible()
    })

    await takeScreenshot(page, testInfo)
})
