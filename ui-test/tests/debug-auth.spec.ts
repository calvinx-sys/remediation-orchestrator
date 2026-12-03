// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

type Page = Parameters<typeof expectPageHeader>[0]
type TestInfo = Parameters<typeof takeScreenshot>[1]

test('page loads without error', async ({ page }: { page: Page }) => {
    await page.goto('/auth/profile')
    await expectPageHeader(page)

    await expect
        .soft(page.getByText('ui-test@example.com').last())
        .toBeVisible()
    await expect.soft(page.getByText('Role: Admin')).toBeVisible()
    await expect
        .soft(
            page.getByText(
                'No valid token found. This page populates when accessed behind NVProxy.'
            )
        )
        .toBeVisible()
})

test('role badge shows grouped capabilities on hover', async ({
    page,
}: {
    page: Page
}) => {
    await page.goto('/auth/profile')
    await expectPageHeader(page)

    const roleBadge = page.getByText('Role: Admin')
    await expect(roleBadge).toBeVisible()
    const roleCapabilitiesTrigger = page.getByLabel('Show role capabilities')
    const tooltipId = await roleCapabilitiesTrigger.getAttribute('interestfor')
    expect(tooltipId).toBe('role-capabilities-tooltip')

    await roleCapabilitiesTrigger.hover()

    const tooltipContent = page.getByText('User Capabilities').last()
    await expect
        .poll(() =>
            tooltipContent.evaluate((element: HTMLElement) => {
                const tooltip = element.closest('nve-tooltip')
                return tooltip ? getComputedStyle(tooltip).opacity : '0'
            })
        )
        .not.toBe('0')

    const tooltipText = await tooltipContent.evaluate(
        (element: HTMLElement) =>
            element.closest('nve-tooltip')?.textContent ?? ''
    )
    expect.soft(tooltipText).toContain('Workflow:')
    expect.soft(tooltipText).toContain('list, view, operate, admin, terminate')
    expect.soft(tooltipText).toContain('Script:')
    expect.soft(tooltipText).toContain('read, write, admin')
})

test('screenshot test', async ({
    page,
}: { page: Page }, testInfo: TestInfo) => {
    await page.goto('/auth/profile')
    await expectPageHeader(page)
    await page.getByLabel('Show role capabilities').hover()
    await takeScreenshot(page, testInfo)
})
