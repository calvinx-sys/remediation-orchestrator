// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withRole } from '@/utils/fixtures'
import { expectTable } from '@/utils/assertions'

const DOMAINS_SUMMARY_URL = '/screen-test/domains-summary'
const TABLE_SELECTOR = '#table-screentest-domains-summary-table'

test.beforeEach(async ({ page, testData }) => {
    await withRole(page, 'operator')
    const domain = testData['DOMAIN']
    expect(domain, 'DOMAIN must be seeded').toBeTruthy()
    await page.goto(
        `/screen-test/domain/${domain}/rack/${domain}?pipeline=e2e_touchless_pipeline&tab=action-notifications&tenant=default`
    )
    const panel = page.getByRole('tabpanel', { name: /Action notifications/ })
    const history = panel.getByTestId('notification-history')
    const dismissed = history
        .getByTestId('notification-history-item')
        .filter({ hasText: 'Dismissed' })
    await expect(
        history
            .getByTestId('notification-history-item')
            .filter({ hasText: 'Cleared' })
    ).toHaveCount(1)
    // A failed attempt can leave the shared Go environment's notification dismissed.
    if (await dismissed.count()) {
        await history.locator('nve-accordion-header').click()
        await dismissed.getByText('Reopen', { exact: true }).click()
    }
    await expect(panel.getByTestId('open-notification')).toHaveCount(1)
})

test('rack actions reuse dismiss and reopen without touching the Domain', async ({
    page,
    testData,
}, testInfo) => {
    test.slow()
    const domain = testData['DOMAIN']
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
    const historyAccordion = notificationsPanel.getByTestId(
        'notification-history'
    )
    const cleared = historyAccordion.getByTestId('notification-history-item')
    await test.step('rack actions reuse dismiss and reopen without touching the Domain', async () => {
        const rackURL = page.url()
        const dismissButton = notificationsPanel.getByText('Dismiss', {
            exact: true,
        })
        await expect(dismissButton).toBeVisible()
        const dismissRight = await dismissButton.evaluate(
            function actionRight(button) {
                return button.getBoundingClientRect().right
            }
        )
        const contentRight = await openNotifications
            .getByTestId('open-notification')
            .evaluate(function contentRight(card) {
                const content = card.querySelector('nve-card-content > div')!
                return content.getBoundingClientRect().right
            })
        expect(Math.abs(dismissRight - contentRight)).toBeLessThanOrEqual(1)
        await dismissButton.click()
        await expect(
            page.locator('[data-open-notifications-count]')
        ).toHaveText('0 open')
        await expect(notificationsPanel).toContainText(
            'No open actions for this rack.'
        )

        const selector = page.getByRole('combobox', {
            name: 'ScreenTest results view',
        })
        await selector.selectOption('e2e_touchless_spec_pipeline')
        await notificationsTab.click()
        await expect(
            openNotifications.getByTestId('open-notification')
        ).toHaveCount(1)
        await expect(openNotifications).toContainText(
            'e2e_touchless_spec_pipeline: Rack'
        )
        await expect(cleared).toHaveCount(1)
        await expect(cleared).toContainText(
            'e2e_touchless_spec_pipeline: MRST passed'
        )
        await page.reload()
        await notificationsTab.click()
        await expect(openNotifications).toContainText(
            'e2e_touchless_spec_pipeline: Rack'
        )

        await page.goto(DOMAINS_SUMMARY_URL)
        const refreshedTable = await expectTable(page, {
            tableSelector: TABLE_SELECTOR,
        })
        const refreshedRow = refreshedTable
            .locator('nve-grid-row')
            .filter({ hasText: domain })
        await expect(refreshedRow).toContainText('Domain actions: 1')
        await expect(refreshedRow).not.toContainText('Rack actions:')

        await selector.selectOption('e2e_touchless_spec_pipeline')
        await expect(refreshedRow).toContainText('Domain actions: 1')
        await expect(refreshedRow).toContainText('Rack actions: 1')

        await page.goto(rackURL)
        await notificationsTab.click()
        const history = notificationsPanel.getByRole('region', {
            name: 'Notification history',
            exact: true,
        })
        const dismissed = history
            .getByTestId('notification-history-item')
            .filter({ hasText: 'Dismissed' })
        await expect(historyAccordion).not.toHaveAttribute('expanded', '')
        await expect(history.locator('nve-accordion-header')).toHaveCount(1)
        await expect(
            history.getByTestId('notification-history-item')
        ).toHaveCount(2)
        await historyAccordion.locator('nve-accordion-header').click()
        for (const item of await history
            .getByTestId('notification-history-item')
            .all()) {
            await expect(item).toBeVisible()
            await expect(item.locator('nve-accordion')).toHaveCount(0)
        }
        await expect(dismissed).toContainText('Dismissed by')
        const reopenButton = dismissed.getByText('Reopen', { exact: true })
        await expect(reopenButton).toBeVisible()
        const reopenRight = await reopenButton.evaluate(
            function actionRight(button) {
                return button.getBoundingClientRect().right
            }
        )
        expect(Math.abs(reopenRight - dismissRight)).toBeLessThanOrEqual(1)
        await reopenButton.click()
        await expect(
            page.locator('[data-open-notifications-count]')
        ).toHaveText('1 open')
    })
    await expect(page.locator('body')).toHaveCSS('opacity', '1')
    await takeScreenshot(page, testInfo)
})
