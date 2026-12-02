// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'

const NOTIFICATION_TITLE = 'Regression Notification'
const NOTIFICATION_DESCRIPTION = 'Notification lifecycle coverage'

type NotificationPayload = {
    title: string
    description?: string
}

function displayNotification(payload: NotificationPayload): void {
    ;(
        window as unknown as Window & {
            maestro: {
                displayNotification: (options: NotificationPayload) => void
            }
        }
    ).maestro.displayNotification(payload)
}

test('global notification group re-hides after the last notification closes', async ({
    page,
}, testInfo) => {
    await page.goto('/docs')
    await expectPageHeader(page)

    const notificationGroup = page.locator('#global-notifications')
    const notifications = notificationGroup.locator('nve-notification')

    await test.step('notification group starts hidden and empty', async () => {
        await expect(notificationGroup).toHaveAttribute('hidden', '')
        await expect(notifications).toHaveCount(0)
    })

    await test.step('displaying a notification reveals the group', async () => {
        await page.evaluate(displayNotification, {
            title: NOTIFICATION_TITLE,
            description: NOTIFICATION_DESCRIPTION,
        })

        await expect(notificationGroup).toBeVisible()
        await expect(notificationGroup).not.toHaveAttribute('hidden', '')
        await expect(
            notifications.filter({ hasText: NOTIFICATION_TITLE })
        ).toBeVisible()
        await expect(
            notifications.filter({ hasText: NOTIFICATION_DESCRIPTION })
        ).toBeVisible()
        await takeScreenshot(page, testInfo)
    })

    await test.step('closing the last notification hides the group again', async () => {
        await expect(
            notifications.filter({ hasText: NOTIFICATION_TITLE })
        ).toHaveCount(0)
        await expect(notificationGroup).toHaveAttribute('hidden', '')
    })
})
