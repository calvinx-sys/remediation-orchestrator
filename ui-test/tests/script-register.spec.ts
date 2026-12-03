// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectDialog, expectPageHeader } from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'

test('registers a workflow script after validation errors without removing existing scripts', async function registerWorkflowAfterValidationErrors({
    page,
    testData,
}, testInfo) {
    const registeredScriptBaseName = testData['REGISTERED_SCRIPT_NAME']
    const retainedScriptName = testData['RETAINED_SCRIPT_NAME']
    expect
        .soft(registeredScriptBaseName, 'REGISTERED_SCRIPT_NAME must be seeded')
        .toBeTruthy()
    expect
        .soft(retainedScriptName, 'RETAINED_SCRIPT_NAME must be seeded')
        .toBeTruthy()
    const registeredScriptName = registeredScriptBaseName.replace(
        /\.star$/,
        `-${testInfo.repeatEachIndex}-${testInfo.retry}.star`
    )

    await page.goto('/script?tenant=default')
    await expectPageHeader(page)
    await page.getByRole('button', { name: 'New Script' }).click()
    const dialog = await expectDialog(page, { header: 'Register script' })
    const scriptNameInput = dialog.getByRole('textbox', { name: 'Script name' })
    const scriptContentsInput = dialog.getByRole('textbox', {
        name: 'Script contents',
    })
    const registerButton = dialog.getByText('Register', { exact: true })
    const duplicateWarning = dialog.getByText(
        'A script with this name already exists. Choose a different name.'
    )

    const invalidContents = 'def broken(\n'
    await scriptContentsInput.fill(invalidContents)
    await scriptNameInput.fill(retainedScriptName)
    await expect.soft(duplicateWarning).toBeVisible()
    await expect.soft(registerButton).toHaveAttribute('disabled', '')

    await scriptNameInput.fill(registeredScriptName)
    await expect.soft(duplicateWarning).toBeHidden()
    await expect.soft(registerButton).not.toHaveAttribute('disabled', '')

    await withExpectedConsoleErrors(
        page,
        async function submitInvalidScript() {
            await registerButton.click()
            const submitError = dialog.getByRole('alert')
            await expect(submitError).toBeVisible()
            await expect
                .soft(submitError)
                .toContainText(
                    `invalid script bundle: script "${registeredScriptName}" is invalid`
                )
            await expect.soft(submitError).not.toContainText('"error"')
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 422/,
            ],
        }
    )

    await expect.soft(scriptNameInput).toHaveValue(registeredScriptName)
    await expect.soft(scriptContentsInput).toHaveValue(invalidContents)
    await expect.soft(registerButton).not.toHaveAttribute('disabled', '')

    const workflowName = `registered_workflow_${testInfo.repeatEachIndex}_${testInfo.retry}`
    await scriptContentsInput.fill(
        `def ${workflowName}():\n    """Create a workflow.\n\n    Returns:\n        string: creation result.\n    """\n    return "created through the bundle API"\n\nregister_workflow(${workflowName})\n`
    )
    await registerButton.click()

    await expect
        .soft(page.getByRole('heading', { name: 'Script registered' }))
        .toBeVisible()
    await expect
        .soft(
            page
                .getByTestId('script-item')
                .filter({ hasText: registeredScriptName })
        )
        .toBeVisible()
    await expect
        .soft(
            page
                .getByTestId('script-item')
                .filter({ hasText: retainedScriptName })
        )
        .toBeVisible()
    await takeScreenshot(page, testInfo)
})
