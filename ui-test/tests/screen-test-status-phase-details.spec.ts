// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import type { Page, Locator } from '@playwright/test'
import {
    expectPageHeader,
    expectTable,
    expectTableRow,
} from '@/utils/assertions'

//  Constant values for expected passed nodes (phase - nodes mapping)
const EXPECTED_PASSED_NODES = new Set([
    'nvl72001-T[01-10]',
    'nvl72004-T[01-04]',
])
const EXPECTED_PHASES = 2
const TOTAL_NODES = 14
const COMPLETED_WORKFLOW_STATUS = 'Completed'
const SCREEN_TEST_WORKFLOW_NAME = 'screen_test'
const PHASES_SECTION_HEADING = 'Phases'
const PASSED_NODES_SECTION_HEADING = 'Passed Nodes'
const PHASE_LINK_TEXT_PREFIX = 'Phase '

// helper function to validate passed nodes section
function validatePassedNodesSection(passedNodes: string) {
    const nodeNames = passedNodes.split(',')
    for (const nodeName of nodeNames) {
        expect(EXPECTED_PASSED_NODES.has(nodeName)).toBe(true)
    }
}

// Helper function to check passed nodes section for a given phase link
async function checkPassedNodesForPhase(
    page: Page,
    phaseLinkLocator: Locator,
    workflowID: string
) {
    const phaseText = await phaseLinkLocator.innerText()
    // parseInt handles "2 (MNST)" → 2, whereas Number("2 (MNST)") → NaN
    const phaseNumber = parseInt(
        phaseText.replace(PHASE_LINK_TEXT_PREFIX, '').trim(),
        10
    )
    await phaseLinkLocator.click()
    await expect(page).toHaveURL(
        new RegExp(
            `/screen-test/status/${workflowID}/phase/${phaseNumber}(\\?|$)`
        )
    )
    await expectPageHeader(page)

    const heading = page.getByRole('heading', { level: 1 })
    await expect.soft(heading).toContainText(
        // assert that _some_ phase name is displayed after the number
        new RegExp(`Screen Test Phase ${phaseNumber}: .+`)
    )

    const passedNodesSection = page
        .getByRole('heading', { name: PASSED_NODES_SECTION_HEADING })
        .locator('..')
        .locator('..')
        .locator('..')
        .locator('..')
    await expect(passedNodesSection).toBeVisible()

    const passedNodesCodeBlock = passedNodesSection.getByRole('code')
    await expect(passedNodesCodeBlock).toBeVisible()
    const passedNodes = await passedNodesCodeBlock.innerText()
    validatePassedNodesSection(passedNodes)

    await page.goBack()
    await expect(page).toHaveURL(
        new RegExp(`/screen-test/status/${workflowID}(\\?|$)`)
    )
    await expectPageHeader(page)
}

test.describe('Screen Test Status Phase Details - Passed Nodes', () => {
    test('page loads without error', async ({ page }) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)

        await expectTable(page)

        const row = await expectTableRow(page, {
            hasText: SCREEN_TEST_WORKFLOW_NAME,
            ignoreStep: true,
        })

        // Check it has Completed status
        await expectTableRow(page, {
            hasText: COMPLETED_WORKFLOW_STATUS,
            ignoreStep: true,
        })

        const workflowIDLink = row
            .locator('a[href^="/screen-test/status/"]')
            .first()
        await expect(workflowIDLink).toBeVisible()
        const href = await workflowIDLink.getAttribute('href')
        const workflowID = href!.split('/screen-test/status/')[1].split('?')[0]
        await page.goto(href!)
        await expect(page).toHaveURL(
            new RegExp(`/screen-test/status/${workflowID}(\\?|$)`)
        )
        await expectPageHeader(page)

        const grafanaBadge = page.locator(
            'temporal-button nve-badge[data-tooltip-content="Grafana"]'
        )
        await expect(grafanaBadge).toBeVisible()
        const grafanaUrl = await grafanaBadge.getAttribute('data-url')
        expect(grafanaUrl).toContain('var-WorkflowID=')
        expect(grafanaUrl).toContain('var-RunID=')

        // Check Phases section is visible
        const phasesSection = page.getByRole('heading', {
            name: PHASES_SECTION_HEADING,
        })
        await expect(phasesSection).toBeVisible()

        // Find all hrefs with 'Phase' text
        const phaseLinks = page.getByRole('link', {
            exact: true,
            name: /Phase \d+/,
        })
        await expect(phaseLinks).toHaveCount(EXPECTED_PHASES)

        const phaseCount = await phaseLinks.count()
        for (let i = 0; i < phaseCount; i++) {
            const phaseLink = phaseLinks.nth(i)
            await checkPassedNodesForPhase(page, phaseLink, workflowID)
        }
    })

    test('screenshot test phase detail', async ({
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

        const heading = page.getByRole('heading', { level: 1 })
        await expect
            .soft(heading)
            .toContainText(`Screen Test Phase ${phaseNum}: phase_one`)

        const workflowActions = page
            .locator('.phase-detail-group-toolbar temporal-button')
            .first()
        await expect
            .soft(
                workflowActions.locator(
                    'nve-badge[data-tooltip-content="Timeline"]'
                )
            )
            .toBeVisible()
        await expect
            .soft(
                workflowActions.locator(
                    'nve-badge[data-tooltip-content="Debug"]'
                )
            )
            .toBeVisible()

        await takeScreenshot(page, testInfo)
    })

    // TODO: this test belongs in screen-test.spec.ts but lives here because screen-test.spec.ts
    // does not run a real Temporal workflow, so the list page renders no table there.
    // Move it once the list page no longer requires Temporal to populate.
    test('nodes column shows correct counts for completed workflow', async ({
        page,
    }) => {
        await page.goto('/screen-test')
        await expectPageHeader(page)

        const workflowRow = await expectTableRow(page, {
            hasText: SCREEN_TEST_WORKFLOW_NAME,
            ignoreStep: true,
        })

        await expect
            .soft(workflowRow.getByText(`${TOTAL_NODES} total`))
            .toBeVisible()
        await expect
            .soft(workflowRow.getByText(`${TOTAL_NODES} passed`))
            .toBeVisible()
        await expect.soft(workflowRow.getByText('0 failed')).toBeVisible()
        await expect.soft(workflowRow.getByText('0 unknown')).toBeVisible()
    })
})
