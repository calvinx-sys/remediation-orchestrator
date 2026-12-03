// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import { expectNodeActionsDropdown, expectPageHeader } from '@/utils/assertions'

const SEEDED_BROKEN_NODES = [
    'test-broken-node-001',
    'test-broken-node-002',
    'test-broken-node-003',
    'test-broken-node-004',
]

type MonitorFixtures = {
    page: Parameters<typeof withRole>[0]
    testData: Record<string, string>
}

test.describe('node actions with Teleport configured', () => {
    const nodeDetailsPath = (nodeId: string) => `/monitor/node?nodeId=${nodeId}`

    test('viewer still does not see node action controls', async ({
        page,
        testData,
    }: MonitorFixtures) => {
        const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
        await withRole(page, 'viewer')
        await page.goto(nodeDetailsPath(nodeId))
        await expectPageHeader(page)

        await expect(
            page.getByText('Node Actions', { exact: true })
        ).toHaveCount(0)
    })

    test('operator sees workflow REPL and Teleport actions', async ({
        page,
        testData,
    }: MonitorFixtures, testInfo: Parameters<typeof takeScreenshot>[1]) => {
        const nodeId = testData['MONITOR_NODE_ID'] ?? SEEDED_BROKEN_NODES[0]
        await withRole(page, 'operator')
        await page.goto(nodeDetailsPath(nodeId))
        await expectPageHeader(page)

        await page.getByText('Node Actions', { exact: true }).click()
        await expectNodeActionsDropdown(
            page.locator('#node-actions-dropdown'),
            {
                teleportConsole: true,
            }
        )
        await takeScreenshot(page, testInfo)
    })
})
