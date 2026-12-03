// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import type { Page } from '@playwright/test'

function pageSizeSelect(page: Page) {
    return page.getByRole('combobox', { name: 'Rows per page' })
}

async function open(page: Page, path: string) {
    await page.goto(path)
    await expectPageHeader(page)
}

test('screenshot test', async ({ page }, testInfo) => {
    await open(page, '/slurm/nodes')
    await takeScreenshot(page, testInfo)
})

test('page size preference is shared by every table', async ({ page }) => {
    await open(page, '/slurm/nodes')
    await expect(pageSizeSelect(page)).toHaveValue('25')

    await test.step('changing it takes effect', async () => {
        await pageSizeSelect(page).selectOption('50')
        await expect(pageSizeSelect(page)).toHaveValue('50')
    })

    await test.step('the preference cookie is written with the expected attributes', async () => {
        const cookies = await page.context().cookies()
        const preference = cookies.find(
            (cookie) => cookie.name === 'maestroTablePageSize'
        )
        expect.soft(preference?.value).toBe('50')
        expect.soft(preference?.sameSite).toBe('Lax')
        expect.soft(preference?.secure).toBe(page.url().startsWith('https:'))
        expect.soft(preference?.expires).toBeGreaterThan(Date.now() / 1000)
    })

    await test.step('a different table picks up the same preference', async () => {
        await open(page, '/history')
        await expect(pageSizeSelect(page)).toHaveValue('50')
    })

    await test.step('it survives returning to the original table', async () => {
        await open(page, '/slurm/nodes')
        await expect(pageSizeSelect(page)).toHaveValue('50')
    })

    await test.step('an explicit page_size param wins without clearing the preference', async () => {
        await open(page, '/history?page_size=25')
        await expect(pageSizeSelect(page)).toHaveValue('25')

        await open(page, '/history')
        await expect(pageSizeSelect(page)).toHaveValue('50')
    })
})

test('a preference larger than a table offers is clamped, not overwritten', async ({
    page,
}) => {
    await open(page, '/slurm/nodes')
    await pageSizeSelect(page).selectOption('250')
    await expect(pageSizeSelect(page)).toHaveValue('250')

    await test.step('a table that caps at 100 shows the clamped value as selected', async () => {
        await open(page, '/system/feature-flags')
        await expect(pageSizeSelect(page)).toHaveValue('100')
    })

    await test.step('clamping did not rewrite the stored preference', async () => {
        await open(page, '/slurm/nodes')
        await expect(pageSizeSelect(page)).toHaveValue('250')
    })
})

test('history row menus toggle and work after pagination', async ({ page }) => {
    await open(page, '/history?page_size=25&page=1')
    const rows = page.getByTestId('table-grid').getByTestId('table-row')
    const dropdown = page.getByTestId(
        'shared-dropdown-shared-row-actions-node-history'
    )
    const trigger = rows.first().getByLabel('More actions', { exact: true })

    await test.step('the menu opens beside its row and dismisses on a second click', async () => {
        await trigger.click()
        await expect(dropdown).toHaveCSS('opacity', '1')
        await expect
            .soft(dropdown.getByRole('link', { name: 'Debug', exact: true }))
            .toBeVisible()
        const triggerBox = (await trigger.boundingBox())!
        const menuBox = (await dropdown.boundingBox())!
        expect.soft(Math.abs(menuBox.x - triggerBox.x)).toBeLessThan(300)
        expect.soft(Math.abs(menuBox.y - triggerBox.y)).toBeLessThan(300)
        // Elements' modal backdrop receives clicks outside the menu.
        await page.mouse.click(
            triggerBox.x + triggerBox.width / 2,
            triggerBox.y + triggerBox.height / 2
        )
        await expect(dropdown).toHaveCSS('opacity', '0')
        await expect.soft(dropdown).toHaveJSProperty('anchor', '')
    })

    await test.step('Enter and Space toggle the same trigger without Escape', async () => {
        for (const key of ['Enter', 'Space']) {
            await trigger.press(key)
            await expect(dropdown).toHaveCSS('opacity', '1')
            await trigger.press(key)
            await expect(dropdown).toHaveCSS('opacity', '0')
            await expect.soft(dropdown).toHaveJSProperty('anchor', '')
        }
    })

    await test.step('another row opens the shared menu and Escape dismisses it', async () => {
        await rows.nth(1).getByLabel('More actions', { exact: true }).click()
        await expect(dropdown).toHaveCSS('opacity', '1')
        await page.keyboard.press('Escape')
        await expect(dropdown).toHaveCSS('opacity', '0')
        await expect.soft(dropdown).toHaveJSProperty('anchor', '')
    })

    await test.step('pagination replaces rows without losing their menu behavior', async () => {
        await page.getByLabel('next page', { exact: true }).click()
        await expect(page).toHaveURL(/page=2/)
        await trigger.click()
        await expect(dropdown).toHaveCSS('opacity', '1')
        await expect
            .soft(dropdown.getByRole('link', { name: 'Debug', exact: true }))
            .toBeVisible()
        await page.keyboard.press('Escape')
        await expect.soft(dropdown).toHaveCSS('opacity', '0')
        await expect.soft(dropdown).toHaveJSProperty('anchor', '')
    })
})

test('history keeps headers and pagination visible while scrolling and changing pages', async ({
    page,
}) => {
    await open(page, '/history?page_size=25&page=1')
    const table = page.getByTestId('table-component')
    await expect(table.getByTestId('table-row')).toHaveCount(25)

    const firstRow = table.getByTestId('table-row').first()

    const grid = table.getByTestId('table-grid')
    const header = table.getByTestId('table-header')
    const footer = table.getByTestId('table-footer')
    await expect.soft(footer).toBeInViewport()
    const pageSizeControl = pageSizeSelect(page)
    const pageSizeBounds = (await pageSizeControl.boundingBox())!
    await expect(header).toBeVisible()
    const headerTop = (await header.boundingBox())!.y
    const scrollFeedback = await grid.evaluateHandle((element) => {
        const observed = { scrolls: 0, ends: 0 }
        element
            .shadowRoot!.querySelector('[part="_scrollbox"]')!
            .addEventListener('scroll', function recordScroll() {
                observed.scrolls++
            })
        element.addEventListener('scrollboxend', function recordScrollEnd() {
            observed.ends++
        })
        return observed
    })
    const outerScrollTop = await page.getByRole('main').evaluate((main) => {
        return main.scrollTop
    })
    await grid.hover()
    await page.mouse.wheel(0, 1200)
    await expect.soft(firstRow).not.toBeInViewport()
    await expect.soft(header).toBeInViewport()
    await expect.soft(footer).toBeInViewport()
    expect.soft((await header.boundingBox())!.y).toBeCloseTo(headerTop, 0)
    expect
        .soft(
            await page.getByRole('main').evaluate((main) => {
                return main.scrollTop
            })
        )
        .toBe(outerScrollTop)

    const shadowAlignment = await table.evaluate((element) => {
        const container = element.querySelector('[id^="table-container-"]')!
        const pinnedColumn = element.querySelector(
            'nve-grid-column[data-col-id="_subrow_accordion"]'
        )!
        const shadowRight =
            container.getBoundingClientRect().right -
            parseFloat(getComputedStyle(container, '::after').right)
        return Math.abs(shadowRight - pinnedColumn.getBoundingClientRect().left)
    })
    expect.soft(shadowAlignment).toBeLessThan(1)

    await page.mouse.wheel(0, 100000)
    await expect.soft(table.getByTestId('table-row').last()).toBeInViewport()
    await page.waitForFunction((observed) => {
        return observed.ends > 0
    }, scrollFeedback)
    const feedback = await scrollFeedback.jsonValue()
    expect.soft(feedback.scrolls).toBeGreaterThan(0)
    await scrollFeedback.dispose()

    let releasePageRequest: () => void
    const holdPageRequest = new Promise<void>((resolve) => {
        releasePageRequest = resolve
    })
    await page.route('**/history?**', async function holdPageTwo(route) {
        const requestURL = new URL(route.request().url())
        if (requestURL.searchParams.get('page') === '2') {
            await holdPageRequest
        }
        await route.continue()
    })

    const loadingIndicator = page.getByRole('status', {
        includeHidden: true,
        name: 'Loading table data',
    })
    const loadingPhases = await page.evaluateHandle(() => {
        const phases: { event: string; rendering: boolean; opacity: string }[] =
            []
        for (const event of ['htmx:afterRequest', 'htmx:afterSettle']) {
            document.addEventListener(
                event,
                function recordLoadingPhase(evt) {
                    const target = (evt as CustomEvent).detail
                        .target as HTMLElement
                    const table = target.closest('.table-component')
                    if (!table) return
                    const indicator = table.querySelector(
                        '[aria-label="Loading table data"]'
                    )!
                    phases.push({
                        event,
                        rendering: table.hasAttribute('data-rendering'),
                        opacity: getComputedStyle(indicator).opacity,
                    })
                },
                { once: true }
            )
        }
        return phases
    })
    await table.getByTestId('table-footer').getByLabel('next page').click()

    await expect(loadingIndicator).toHaveCSS('opacity', '1')
    await expect
        .soft(loadingIndicator.getByTestId('table-loading-ring'))
        .not.toHaveAttribute('value')
    await expect.soft(table.getByTestId('table-header')).toBeInViewport()
    releasePageRequest!()

    await expect(page).toHaveURL(/page=2/)
    await expect(table.getByTestId('table-row')).toHaveCount(25)
    await expect(loadingIndicator).toHaveCSS('opacity', '0')
    expect.soft(await loadingPhases.jsonValue()).toEqual([
        { event: 'htmx:afterRequest', rendering: true, opacity: '1' },
        { event: 'htmx:afterSettle', rendering: true, opacity: '1' },
    ])
    await loadingPhases.dispose()
    await expect.soft(table).not.toHaveAttribute('aria-busy', 'true')
    const pageSizeBoundsAfterPaging = (await pageSizeControl.boundingBox())!
    expect
        .soft(pageSizeBoundsAfterPaging.width)
        .toBeCloseTo(pageSizeBounds.width, 0)
    expect
        .soft(pageSizeBoundsAfterPaging.height)
        .toBeCloseTo(pageSizeBounds.height, 0)
    await expect.soft(firstRow).toBeInViewport()

    await expect
        .soft(table.getByTestId('table-column').last())
        .toHaveCSS('position', 'sticky')
    await expect
        .soft(
            table
                .getByTestId('table-row')
                .first()
                .getByTestId('table-cell')
                .last()
        )
        .toHaveCSS('position', 'sticky')

    await test.step('resizing preserves visible controls and page-size changes reset scrolling', async () => {
        await page.setViewportSize({ width: 1000, height: 700 })
        await expect.soft(header).toBeInViewport({ ratio: 1 })
        await expect.soft(footer).toBeInViewport({ ratio: 1 })
        await table
            .getByTestId('table-row')
            .last()
            .getByRole('link')
            .first()
            .hover()
        await pageSizeControl.selectOption('50')
        await expect(table.getByTestId('table-row')).toHaveCount(50)
        await expect(loadingIndicator).toHaveCSS('opacity', '0')
        await expect.soft(firstRow).toBeInViewport()
    })

    await test.step('empty results preserve the visible table controls', async () => {
        await open(page, '/history?filter_hostname=viewport-no-matching-host')
        await expect(table.getByTestId('table-row')).toHaveCount(0)
        await expect.soft(header).toBeInViewport({ ratio: 1 })
        await expect.soft(footer).toBeInViewport({ ratio: 1 })
    })
})

test('history keeps headers and pagination accessible at the end of a 250-row page', async ({
    page,
}) => {
    await open(page, '/history?page_size=250&page=1')
    const table = page.getByTestId('table-component')
    const lastRow = table.getByTestId('table-row').last()
    await expect(table.getByTestId('table-row')).toHaveCount(250)

    await lastRow.getByRole('link').first().hover()
    await expect.soft(lastRow).toBeInViewport()
    await expect
        .soft(table.getByTestId('table-header'))
        .toBeInViewport({ ratio: 1 })
    await expect
        .soft(table.getByTestId('table-footer'))
        .toBeInViewport({ ratio: 1 })
})
