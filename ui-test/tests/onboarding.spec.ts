// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'
import type { Locator, Page } from '@playwright/test'

// ssh declares command + noderegistry as dependencies, so selecting ssh
// auto-locks both and surfaces their config steps. Neither registers smoke
// tests, so each shows a Save action that persists config and marks the step
// "Saved" rather than "Checks Passed". The submit gate requires every visible
// step to be done, so onboarding flows that Complete Onboarding must save
// these dep steps too. command has required fields (default_timeout,
// execution_method) with no valid empty default, so it must be filled before
// saving; noderegistry has no required fields and saves blank.
async function runSshDependencyChecks(configureStage: Locator): Promise<void> {
    const command = configureStage.locator(
        '.onboarding-step[data-step="command"]'
    )
    await command.locator('.step-header').click()
    await command.getByLabel('Default Timeout').fill('30s')
    await command.getByLabel('Execution Method').fill('ssh')
    await command.locator('.step-done-btn').click()
    await expect(command.getByText('Saved')).toBeVisible()

    const noderegistry = configureStage.locator(
        '.onboarding-step[data-step="noderegistry"]'
    )
    await noderegistry.locator('.step-header').click()
    await noderegistry.locator('.step-done-btn').click()
    await expect(noderegistry.getByText('Saved')).toBeVisible()
}

// createResumableTenant creates a configuring tenant through the API with the
// given modules selected, so a test can seed a draft and then resume it.
async function createResumableTenant(
    page: Page,
    tenantID: string,
    selectedModules: string[]
): Promise<string> {
    const createResponse = await page.request.post('/api/v1/tenant', {
        data: {
            id: tenantID,
            display_name: `${tenantID} display name`,
            cluster_name: `${tenantID}-cluster`,
            csp: 'aws',
            cluster_type: 'ssh',
            created_by: 'test@nvidia.com',
        },
    })
    await expect(createResponse).toBeOK()
    const created = (await createResponse.json()) as { uuid: string }
    const selectionResponse = await page.request.patch(
        `/api/v1/tenant/${created.uuid}`,
        { data: { selected_modules: selectedModules } }
    )
    await expect(selectionResponse).toBeOK()
    return created.uuid
}

// loadResumeHTML returns the resume page, which embeds the tenant's newest saved
// draft, so a test can check what a wizard save stored.
async function loadResumeHTML(page: Page, tenantUUID: string): Promise<string> {
    const resumePage = await page.request.get(
        `/onboarding?resume=${tenantUUID}`
    )
    await expect(resumePage).toBeOK()
    return resumePage.text()
}

test('onboarding page loads without error', async ({ page }) => {
    await page.goto('/onboarding')
    await expectPageHeader(page)

    const main = page.locator('main')
    await expect(
        main.getByRole('heading', { name: 'Tenant Onboarding' })
    ).toBeVisible()
    await expect(
        main.getByRole('heading', { name: 'Tenant Information' })
    ).toBeVisible()
    const tenantIDGroup = main.getByRole('group', { name: 'Tenant ID' })
    await expect
        .soft(tenantIDGroup.getByRole('textbox', { name: 'Tenant ID' }))
        .toHaveAttribute(
            'placeholder',
            'e.g. example-tenant or test-example-tenant'
        )
    await expect
        .soft(
            tenantIDGroup.getByText(
                'Enter the tenant ID assigned to your deployment. For a test tenant, start the tenant ID with test-, for example test-example-tenant.'
            )
        )
        .toBeVisible()
    await expect(page.locator('#step-indicator')).toHaveText('Step 1 of 4')
    await expect(
        main.getByRole('textbox', { name: 'Cluster Name' })
    ).toHaveCount(0)
    const createdBy = main.getByRole('textbox', { name: 'Created By' })
    await expect.soft(createdBy).toHaveAttribute('autocomplete', 'email')
    await expect.soft(createdBy).toBeDisabled()
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')

    await expect(generalStage).toBeVisible()
    await expect(selectStage).toBeHidden()
    await expect(configureStage).toBeHidden()
})

test('supports known and custom CSP values', async ({ page }) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const cspInput = main.getByRole('combobox', {
        name: 'Cloud Service Provider (optional)',
    })
    await expect(cspInput).toHaveAttribute(
        'placeholder',
        'Select or enter a provider'
    )
    await expect(
        main.locator('#field-csp-options option[value="aws"]')
    ).toHaveAttribute('label', 'AWS')

    await cspInput.click()
    const awsSuggestion = main.getByRole('option', { name: 'AWS' })
    await expect(awsSuggestion).toBeVisible()
    await awsSuggestion.click()
    await expect(cspInput).toHaveValue('AWS')

    await cspInput.fill('new-provider')
    await expect(cspInput).toHaveValue('new-provider')
    await expect(
        main.getByText('Select a known provider or enter a custom value.')
    ).toBeVisible()
})

test('walks through the 4-stage onboarding wizard', async ({
    page,
}, testInfo) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const settingsStage = main.locator('[data-stage="settings"]')
    const stageHeading = main.locator('#stage-heading')
    const stepIndicator = page.locator('#step-indicator')
    const btnBack = page.locator('#btn-back')
    const btnNext = page.locator('#btn-next')

    // General Next now creates the configuring tenant immediately, so the
    // tenant ID has to be unique per run or the second attempt collides on
    // the tenants_id_key constraint.
    const tenantID = `walkthrough-${Date.now()}`

    await test.step('fill General fields and continue to module selection', async () => {
        await expect(generalStage).toBeVisible()
        await expect(btnBack).toHaveAttribute('disabled', '')
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Test Display Name')
        const cspInput = generalStage.getByRole('combobox', {
            name: 'Cloud Service Provider',
        })
        await cspInput.click()
        await generalStage.getByRole('option', { name: 'AWS' }).click()
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        const createRequest = page.waitForRequest(
            function isTenantCreate(request) {
                return (
                    request.method() === 'POST' &&
                    new URL(request.url()).pathname === '/api/v1/tenant'
                )
            }
        )
        await btnNext.click()
        const createPayload = (await createRequest).postDataJSON() as {
            id: string
            cluster_name: string
            csp: string
            created_by?: string
        }
        expect(createPayload.cluster_name).toBe(createPayload.id)
        expect(createPayload.csp).toBe('aws')
        expect(createPayload.created_by).toBeUndefined()

        await expect(generalStage).toBeHidden()
        await expect(selectStage).toBeVisible()
        await expect(configureStage).toBeHidden()
        await expect(stageHeading).toHaveText('Select Modules')
        await expect(stepIndicator).toHaveText('Step 2 of 4')
        await expect(btnBack).not.toHaveAttribute('disabled', '')
    })

    await test.step('select ssh and continue to module configuration', async () => {
        await expect(selectStage.locator('#module-option-slurm')).toBeAttached()
        await expect(
            selectStage.locator('#module-option-slurm')
        ).not.toBeChecked()

        // ssh auto-locks its declared dependencies (command, noderegistry),
        // so the configure stage surfaces those two steps alongside ssh.
        // Multi-module selection is covered by the slurm-deps test below.
        await selectStage.locator('#module-option-ssh').check()

        await btnNext.click()

        await expect(selectStage).toBeHidden()
        await expect(configureStage).toBeVisible()
        await expect(stageHeading).toHaveText('Configure Modules')
        await expect(stepIndicator).toHaveText('Step 3 of 4')
    })

    await test.step('ssh and its dependency cards are visible in configure stage', async () => {
        await expect(
            configureStage.locator('.onboarding-step[data-step="ssh"]')
        ).toBeVisible()
        // ssh's declared dependencies are auto-locked and shown.
        await expect(
            configureStage.locator('.onboarding-step[data-step="command"]')
        ).toBeVisible()
        await expect(
            configureStage.locator('.onboarding-step[data-step="noderegistry"]')
        ).toBeVisible()
        // Modules unrelated to ssh stay hidden.
        await expect(
            configureStage.locator('.onboarding-step[data-step="kubernetes"]')
        ).toBeHidden()
        await expect(
            configureStage.locator('.onboarding-step[data-step="history"]')
        ).toBeHidden()
        await expect(
            configureStage.locator('.onboarding-step[data-step="featureflags"]')
        ).toBeHidden()
        await expect(
            configureStage.locator(
                '.onboarding-step[data-step="syncnoderegistry"]'
            )
        ).toBeHidden()
        await expect(
            configureStage.locator(
                '.onboarding-step[data-step="scriptnoderegistrypopulator"]'
            )
        ).toBeHidden()
    })

    await test.step('configure modules continues to tenant settings', async () => {
        await expect(page.locator('#btn-next-label')).toHaveText('Next')
    })

    await test.step('fill SSH config and run module checks', async () => {
        const sshStep = configureStage.locator(
            '.onboarding-step[data-step="ssh"]'
        )
        await sshStep.locator('.step-header').click()
        await expect(sshStep.locator('.step-body')).toBeVisible()

        await expect
            .soft(sshStep.getByText('Required', { exact: true }))
            .toHaveCount(2)
        await expect
            .soft(sshStep.getByText('Optional', { exact: true }))
            .toHaveCount(17)

        const groupName = sshStep.getByRole('textbox', {
            name: 'Group Name',
        })
        await expect.soft(groupName).toHaveValue('')
        await expect
            .soft(groupName)
            .toHaveAttribute('placeholder', 'maestro-svc-users')

        await sshStep
            .getByRole('textbox', { name: /^Private Key Path\b/ })
            .scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'onboarding-ssh-key-help')
        await sshStep
            .getByRole('textbox', {
                name: /^Execution Management Directory\b/,
            })
            .scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'onboarding-ssh-directory-help')
        await sshStep.locator('#ssh-user').fill('svc-maestro')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()

        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
        await expect(
            sshStep.getByRole('link', { name: 'Open full run' })
        ).toHaveAttribute(
            'href',
            /^http:\/\/localhost:8080\/namespaces\/default\/workflows\/smoke_\d+_ssh\.connectivity_1\/stub-run-smoke_\d+_ssh\.connectivity_1\/history$/
        )
    })

    await test.step('tenant settings contains access controls and completes onboarding', async () => {
        await runSshDependencyChecks(configureStage)
        await btnNext.click()
        await expect(settingsStage).toBeVisible()
        await expect(stageHeading).toHaveText('Tenant Settings')
        await expect(stepIndicator).toHaveText('Step 4 of 4')
        await expect(settingsStage.locator('#rbac-config-card')).toBeVisible()
        const secretsCard = settingsStage.locator('#secrets-config-card')
        await expect(secretsCard).toBeVisible()
        await secretsCard
            .getByRole('button', { name: 'Edit Secrets configuration' })
            .click()
        await secretsCard.getByText('Add secret mapping').click()
        await secretsCard
            .getByRole('textbox', { name: 'Secret name' })
            .fill('file_secret')
        await secretsCard
            .getByRole('combobox', { name: 'Source type' })
            .selectOption('file')
        await secretsCard
            .getByRole('textbox', { name: 'Source value' })
            .fill('/workspace/secret.txt')
        await expect(page.locator('#btn-next-label')).toHaveText(
            'Complete Onboarding'
        )
        await takeScreenshot(page, testInfo, 'onboarding-secrets')
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(page, testInfo, 'onboarding-secrets-narrow')
        await page.setViewportSize({ width: 1280, height: 720 })
        await btnBack.click()
        await expect(configureStage).toBeVisible()
    })

    await test.step('Back button returns to module selection without clearing state', async () => {
        await btnBack.click()

        await expect(selectStage).toBeVisible()
        await expect(configureStage).toBeHidden()
        await expect(stageHeading).toHaveText('Select Modules')
        await expect(stepIndicator).toHaveText('Step 2 of 4')
        await expect(selectStage.locator('#module-option-ssh')).toBeChecked()
        await expect(
            selectStage.locator('#module-option-history')
        ).not.toBeChecked()
        await page.getByText('Discard Wizard', { exact: true }).click()
        await expect(
            page.getByText('Discard onboarding wizard', { exact: true })
        ).toBeVisible()
        await takeScreenshot(page, testInfo, 'onboarding-discard-dialog')
        await page.getByText('Keep editing', { exact: true }).click()
    })
})

test('skipping module checks allows continuing to tenant settings', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const settingsStage = main.locator('[data-stage="settings"]')
    const btnNext = page.locator('#btn-next')

    await generalStage.locator('#field-id').fill(`skip-checks-${Date.now()}`)
    await generalStage
        .getByRole('textbox', { name: 'Display Name' })
        .fill('Skip Checks Tenant')
    await generalStage.locator('#field-csp').fill('aws')
    await generalStage.locator('#field-cluster-type').selectOption('ssh')
    const createdBy = generalStage.getByRole('textbox', {
        name: 'Created By',
    })
    await expect(createdBy).toBeDisabled()
    await btnNext.click()

    await selectStage.locator('#module-option-ssh').check()
    await btnNext.click()

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    await sshStep.getByRole('button', { name: 'Edit' }).click()
    await sshStep.locator('#ssh-user').fill('svc-maestro')
    await sshStep.locator('#ssh-smoke-test-host').fill('login-01.example.com')
    await sshStep.getByRole('button', { name: 'Skip Checks' }).click()
    await expect(
        page.getByText(
            'Skipping checks can activate an incorrect configuration in this environment. Continue only when you understand the operational risk.'
        )
    ).toBeVisible()
    await page
        .locator('nve-dialog:popover-open')
        .getByText('Skip Checks', { exact: true })
        .click()
    await expect(
        sshStep.getByText('Checks Skipped', { exact: true })
    ).toBeVisible()
    await expect(
        sshStep
            .locator('.step-smoke-results')
            .getByText('Passed', { exact: true })
    ).toHaveCount(0)

    await sshStep.getByRole('button', { name: 'Edit' }).click()
    await expect(sshStep.locator('.step-body')).toBeHidden()
    await sshStep.getByRole('button', { name: 'Edit' }).click()
    await expect(sshStep.locator('.step-body')).toBeVisible()
    await sshStep.getByRole('button', { name: 'Run Checks' }).click()
    await expect(
        sshStep.getByText('Checks Passed', { exact: true })
    ).toBeVisible()

    await runSshDependencyChecks(configureStage)
    await btnNext.click()
    await expect(settingsStage).toBeVisible()
})

test('resumes skipped module checks without marking them passed', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const tenantID = `skip-checks-resume-${Date.now()}`
    const generalStage = page.locator('[data-stage="general"]')
    const selectStage = page.locator('[data-stage="select"]')
    const configureStage = page.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await generalStage.locator('#field-id').fill(tenantID)
    await generalStage
        .getByRole('textbox', { name: 'Display Name' })
        .fill('Skip Checks Resume Tenant')
    await generalStage.locator('#field-csp').fill('aws')
    await generalStage.locator('#field-cluster-type').selectOption('ssh')
    await btnNext.click()

    await selectStage.locator('#module-option-ssh').check()
    await btnNext.click()

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    await sshStep.getByRole('button', { name: 'Edit' }).click()
    await sshStep.locator('#ssh-user').fill('svc-maestro')
    await sshStep.locator('#ssh-smoke-test-host').fill('login-01.example.com')
    await sshStep.getByRole('button', { name: 'Skip Checks' }).click()
    await page
        .locator('nve-dialog:popover-open')
        .getByText('Skip Checks', { exact: true })
        .click()
    await expect(
        sshStep.getByText('Checks Skipped', { exact: true })
    ).toBeVisible()

    await page.getByRole('link', { name: 'View Tenants' }).click()
    await page.getByRole('link', { name: tenantID, exact: true }).click()
    await expect(page).toHaveURL(
        /\/onboarding\?resume=[0-9a-f-]+(?:&tenant=[^&]+)?$/
    )

    const resumedSshStep = configureStage.locator(
        '.onboarding-step[data-step="ssh"]'
    )
    await expect(
        resumedSshStep.getByText('Checks Skipped', { exact: true })
    ).toBeVisible()
    await resumedSshStep.getByRole('button', { name: 'Edit' }).click()
    const smokeResults = resumedSshStep.locator('.step-smoke-results')
    await expect(smokeResults.getByText('Aggregate')).toBeVisible()
    await expect(
        smokeResults.getByText('Skipped', { exact: true }).first()
    ).toBeVisible()
    await expect(smokeResults.getByText('Passed', { exact: true })).toHaveCount(
        0
    )
})

test('automatically saves selected modules with nothing to configure', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await generalStage
        .locator('#field-id')
        .fill(`fieldless-module-${Date.now()}`)
    await generalStage
        .getByRole('textbox', { name: 'Display Name' })
        .fill('Fieldless Module Display Name')
    await generalStage.locator('#field-csp').fill('aws')
    await generalStage.locator('#field-cluster-type').selectOption('ssh')
    await btnNext.click()

    await selectStage.locator('#module-option-metrics').check()
    await btnNext.click()

    const metricsStep = configureStage.locator(
        '.onboarding-step[data-step="metrics"]'
    )
    await expect(configureStage).toBeVisible()
    await expect(metricsStep.locator('[data-json-path]')).toHaveCount(0)
    await expect(metricsStep.getByText('Saved', { exact: true })).toBeVisible()

    await btnNext.click()
    await btnNext.click()
    await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
})

test('surfaces Remediation Orchestrator errors and ignores polls for superseded configs', async ({
    page,
}, testInfo) => {
    await page.route('**/smoketest/*/poll', async function failPoll(route) {
        await route.fulfill({
            status: 500,
            contentType: 'text/plain',
            body: 'injected Remediation Orchestrator failure',
        })
    })
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await generalStage
        .locator('#field-id')
        .fill(`onboarding-maestro-error-${Date.now()}`)
    await generalStage
        .getByRole('textbox', { name: 'Display Name' })
        .fill('Remediation Orchestrator Error Display Name')
    await generalStage.locator('#field-csp').fill('aws')
    await generalStage.locator('#field-cluster-type').selectOption('ssh')
    await btnNext.click()

    await selectStage.locator('#module-option-ssh').check()
    await btnNext.click()

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    await sshStep.locator('.step-header').click()
    await sshStep.locator('#ssh-user').fill('svc-maestro')
    await sshStep.locator('#ssh-smoke-test-host').fill('login-01.example.com')
    await withExpectedConsoleErrors(
        page,
        async function verifyMaestroError() {
            await sshStep.locator('.step-done-btn').click()

            const results = sshStep.locator('.step-smoke-results')
            await expect(results).toContainText(
                'Remediation Orchestrator smoke-test poll failed with HTTP 500: injected Remediation Orchestrator failure'
            )
            await expect(results).not.toContainText('Pending')
            await expect(sshStep.getByText('Checks Failed')).toBeVisible()
            const errorPosition = await results
                .getByText(/Remediation Orchestrator smoke-test poll/)
                .evaluate(function positionErrorResult(element) {
                    element.scrollIntoView({
                        block: 'center',
                        behavior: 'instant',
                    })
                    let parent: Element | null = element.parentElement
                    while (parent) {
                        if (
                            parent.scrollHeight > parent.clientHeight &&
                            /auto|scroll/.test(
                                getComputedStyle(parent).overflowY
                            )
                        ) {
                            const before = parent.scrollTop
                            const expectedTop = window.innerHeight - 160
                            parent.scrollTo({
                                top:
                                    parent.scrollTop +
                                    element.getBoundingClientRect().top -
                                    expectedTop,
                                behavior: 'instant',
                            })
                            return {
                                before,
                                after: parent.scrollTop,
                                errorTop: element.getBoundingClientRect().top,
                                expectedTop,
                                devicePixelRatio: window.devicePixelRatio,
                            }
                        }
                        const root = parent.getRootNode()
                        parent =
                            parent.assignedSlot ??
                            parent.parentElement ??
                            (root instanceof ShadowRoot ? root.host : null)
                    }
                    throw new Error(
                        'Expected a scroll container for the onboarding error'
                    )
                })
            expect(
                Math.abs(errorPosition.errorTop - errorPosition.expectedTop)
            ).toBeLessThan(1)
            await testInfo.attach('error-scroll-geometry', {
                body: Buffer.from(JSON.stringify(errorPosition)),
                contentType: 'application/json',
            })
            await takeScreenshot(
                page,
                testInfo,
                'onboarding-request-error',
                true,
                { region: results }
            )

            await page.unroute('**/smoketest/*/poll')
            await page.route('**/smoketest/run', async function failRun(route) {
                await route.fulfill({
                    status: 500,
                    contentType: 'text/plain',
                    body: 'injected request failure',
                })
            })
            await sshStep
                .getByRole('textbox', { name: /^SSH User\b/ })
                .fill('svc-maestro-request-error')
            await sshStep
                .getByRole('button', { name: 'Run Checks', exact: true })
                .click()
            await expect(results).toContainText(
                'Remediation Orchestrator request'
            )
            await results
                .getByText('Remediation Orchestrator request', { exact: true })
                .scrollIntoViewIfNeeded()
            await takeScreenshot(page, testInfo, 'onboarding-request-label')
            await page.unroute('**/smoketest/run')
            let signalPollStarted!: () => void
            let releasePollResponse!: () => void
            let pollCount = 0
            const pollStarted = new Promise<void>(function capturePollStarted(
                resolve
            ) {
                signalPollStarted = resolve
            })
            const pollResponseReleased = new Promise<void>(
                function capturePollRelease(resolve) {
                    releasePollResponse = resolve
                }
            )
            await page.route(
                '**/smoketest/*/poll',
                async function failDelayedPoll(route) {
                    pollCount++
                    if (pollCount > 1) {
                        await route.continue()
                        return
                    }
                    signalPollStarted()
                    await pollResponseReleased
                    await route.fulfill({
                        status: 500,
                        contentType: 'text/plain',
                        body: 'delayed Remediation Orchestrator failure',
                    })
                }
            )

            await sshStep.locator('#ssh-user').fill('svc-maestro-retry')
            const runChecks = sshStep.locator('.step-done-btn')
            await runChecks.click()
            await pollStarted

            const commandStep = configureStage.locator(
                '.onboarding-step[data-step="command"]'
            )
            await commandStep.locator('.step-header').click()
            await commandStep.getByLabel('Default Timeout').fill('30s')
            await commandStep.getByLabel('Execution Method').fill('ssh')
            await commandStep.locator('.step-done-btn').click()
            await expect(commandStep.getByText('Saved')).toBeVisible()
            await expect(sshStep.getByText('Checks Passed')).toBeVisible()

            releasePollResponse()

            await expect(runChecks).not.toHaveAttribute('disabled', '')
            await expect(results).not.toContainText(
                'delayed Remediation Orchestrator failure'
            )
            await expect(sshStep.getByText('Checks Passed')).toBeVisible()
            await expect(
                page.getByText('Smoke tests failed to run')
            ).toHaveCount(0)
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 500/,
            ],
        }
    )
})

test('resumes a configuring tenant from the tenant list', async ({ page }) => {
    await page.goto('/onboarding')

    const tenantID = `onboarding-resume-${Date.now()}`
    const generalStage = page.locator('[data-stage="general"]')
    const selectStage = page.locator('[data-stage="select"]')
    const configureStage = page.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await test.step('save onboarding progress', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Resumable Tenant')
        await generalStage.locator('#field-csp').fill('custom-provider')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()

        await selectStage.locator('#module-option-featureflags').check()
        await btnNext.click()

        const featureFlagsStep = configureStage.locator(
            '.onboarding-step[data-step="featureflags"]'
        )
        await featureFlagsStep.locator('.step-header').click()
        await featureFlagsStep
            .getByRole('checkbox', { name: 'Use Ambient Feature Flags' })
            .check()
        await featureFlagsStep.locator('.step-done-btn').click()
        await expect(featureFlagsStep.getByText('Saved')).toBeVisible()
    })

    await test.step('return through the tenant list and restore the draft', async () => {
        await page.getByRole('link', { name: 'View Tenants' }).click()
        await page.getByRole('link', { name: tenantID, exact: true }).click()

        await expect(page).toHaveURL(
            /\/onboarding\?resume=[0-9a-f-]+(?:&tenant=[^&]+)?$/
        )
        await expect(
            page.getByRole('heading', { name: 'Configure Modules' })
        ).toBeVisible()

        const featureFlagsStep = configureStage.locator(
            '.onboarding-step[data-step="featureflags"]'
        )
        await expect(featureFlagsStep).toBeVisible()
        await expect(
            featureFlagsStep.locator('#featureflags-use-ambient-featureflags')
        ).toBeChecked()
        await expect(featureFlagsStep.getByText('Saved')).toBeVisible()
    })

    await test.step('preserve general fields and finish onboarding', async () => {
        await page.locator('#btn-back').click()
        await expect(
            selectStage.locator('#module-option-featureflags')
        ).toBeChecked()
        await page.locator('#btn-back').click()

        await expect(generalStage.locator('#field-id')).toHaveValue(tenantID)
        await expect(generalStage.locator('#field-display-name')).toHaveValue(
            'Resumable Tenant'
        )
        await expect(generalStage.locator('#field-csp')).toHaveValue(
            'custom-provider'
        )

        await btnNext.click()
        await btnNext.click()
        await btnNext.click()
        await btnNext.click()
        await expect(page).toHaveURL(/\/tenants\/[0-9a-f-]+(?:\?.*)?$/)
    })
})

test('saves and resumes every nested Slurm rack naming field', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const tenantID = `slurm-rack-resume-${Date.now()}`
    const generalStage = page.locator('[data-stage="general"]')
    const selectStage = page.locator('[data-stage="select"]')
    const configureStage = page.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await test.step('save all rack naming fields', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Slurm Rack Resume Tenant')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('slurm')
        await btnNext.click()

        await selectStage.locator('#module-option-slurm').check()
        await btnNext.click()

        const slurmStep = configureStage.locator(
            '.onboarding-step[data-step="slurm"]'
        )
        await slurmStep.locator('.step-header').click()
        await slurmStep.locator('#slurm-cluster-id').fill('rack-test-cluster')
        await slurmStep.locator('#slurm-scontrol-node-tag').fill('scontrol')
        await slurmStep.locator('#slurm-sync-interval').fill('5m')
        await slurmStep.locator('#slurm-breakfix-batch-size').fill('25')
        await slurmStep
            .locator('#slurm-rack-node-id-pattern')
            .fill('(nvl72\\d+)-T(\\d+)')
        await slurmStep.locator('#slurm-rack-name-match-group').fill('1')
        await slurmStep.locator('#slurm-rack-domain-name-match-group').fill('0')
        await slurmStep.locator('#slurm-rack-node-index-match-group').fill('2')
        await slurmStep.locator('#slurm-rack-nodes-per-rack').fill('18')
        await slurmStep.locator('.step-done-btn').click()
        await expect(slurmStep.getByText('Saved')).toBeVisible()
    })

    await test.step('resume with every rack naming field restored', async () => {
        await page.getByRole('link', { name: 'View Tenants' }).click()
        await page.getByRole('link', { name: tenantID, exact: true }).click()
        await expect(page).toHaveURL(
            /\/onboarding\?resume=[0-9a-f-]+(?:&tenant=[^&]+)?$/
        )

        const slurmStep = configureStage.locator(
            '.onboarding-step[data-step="slurm"]'
        )
        await slurmStep.locator('.step-header').click()
        await expect(slurmStep.locator('.step-body')).toBeVisible()

        const rackFields = {
            '#slurm-rack-node-id-pattern': '(nvl72\\d+)-T(\\d+)',
            '#slurm-rack-name-match-group': '1',
            '#slurm-rack-domain-name-match-group': '0',
            '#slurm-rack-node-index-match-group': '2',
            '#slurm-rack-nodes-per-rack': '18',
        }
        for (const [selector, value] of Object.entries(rackFields)) {
            await expect.soft(slurmStep.locator(selector)).toHaveValue(value)
        }
    })
})

test('resumes explicit module selections before module config is saved', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const tenantID = `onboarding-selection-resume-${Date.now()}`
    const generalStage = page.locator('[data-stage="general"]')
    const selectStage = page.locator('[data-stage="select"]')
    const configureStage = page.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await test.step('select a dependency explicitly and enter configure', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Selection Resume Tenant')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()

        await selectStage.locator('#module-option-command').check()
        await selectStage.locator('#module-option-ssh').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    await test.step('leave without saving module config and resume from the list', async () => {
        await page.getByRole('link', { name: 'View Tenants' }).click()
        await page.getByRole('link', { name: tenantID, exact: true }).click()

        await expect(page).toHaveURL(
            /\/onboarding\?resume=[0-9a-f-]+(?:&tenant=[^&]+)?$/
        )
        await expect(configureStage).toBeVisible()
        await expect(
            configureStage.locator('.onboarding-step[data-step="command"]')
        ).toBeVisible()
        await expect(
            configureStage.locator('.onboarding-step[data-step="ssh"]')
        ).toBeVisible()
    })

    await test.step('retain explicit dependency intent', async () => {
        await page.locator('#btn-back').click()
        const command = selectStage.locator('#module-option-command')
        await expect(command).toBeChecked()
        await expect(command).toBeEnabled()
        await expect(selectStage.locator('#module-option-ssh')).toBeChecked()
        await expect(
            selectStage.locator('#module-option-noderegistry')
        ).toBeDisabled()
    })
})

test('preserves persisted module fields without form controls on resume', async ({
    page,
}) => {
    const tenantUUID = await createResumableTenant(
        page,
        `onboarding-lossless-resume-${Date.now()}`,
        ['ssh']
    )
    const configResponse = await page.request.post(
        `/api/v1/tenant/${tenantUUID}/config/step`,
        {
            data: {
                module_configs_toml: `[ssh]
user = "svc-maestro"
smoke_test_host = "login-01.example.com"
use_ssh_agent = true

[command]
default_timeout = "30s"
execution_method = "ssh"

[noderegistry]
`,
                secrets: {
                    private_key:
                        '{jsonfile_as_file:/workspace/secrets.json:private_key}',
                },
            },
        }
    )
    await expect(configResponse).toBeOK()

    await page.goto(`/onboarding?resume=${tenantUUID}`)
    const configureStage = page.locator('[data-stage="configure"]')
    await expect(configureStage).toBeVisible()

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    await sshStep.locator('.step-header').click()
    await sshStep.locator('.step-done-btn').click()
    await expect(sshStep.getByText('Checks Passed')).toBeVisible()

    await runSshDependencyChecks(configureStage)
    await page.locator('#btn-next').click()
    const settingsStage = page.locator('[data-stage="settings"]')
    await expect(settingsStage).toBeVisible()
    const secretsCard = settingsStage.locator('#secrets-config-card')
    await secretsCard
        .getByRole('button', { name: 'Edit Secrets configuration' })
        .click()
    await expect(
        secretsCard.getByRole('textbox', { name: 'Secret name' })
    ).toHaveValue('private_key')
    await expect(
        secretsCard.getByRole('combobox', { name: 'Source type' })
    ).toHaveValue('jsonfile_as_file')
    await expect(
        secretsCard.getByRole('textbox', { name: 'Source value' })
    ).toHaveValue('/workspace/secrets.json:private_key')
    await page.locator('#btn-next').click()
    await page.waitForURL(new RegExp(`/tenants/${tenantUUID}(?:[?#]|$)`))
    await expect(page.locator('#config-view nve-codeblock')).toContainText(
        'use_ssh_agent = true'
    )
})

test('keeps a list of tables when a module step is saved', async ({ page }) => {
    // A script populator depends on scriptnoderegistrypopulator, so the tenant
    // selects it and every step carries its table.
    const tenantUUID = await createResumableTenant(
        page,
        `onboarding-table-list-${Date.now()}`,
        ['syncnoderegistry', 'scriptnoderegistrypopulator']
    )
    // hardcoded_nodes has no form control, so every save rebuilds it from the
    // stored table. The "bmc.serial" identifier key only survives if quoted.
    const configResponse = await page.request.post(
        `/api/v1/tenant/${tenantUUID}/config/step`,
        {
            data: {
                module_configs_toml: `[scriptnoderegistrypopulator]

[syncnoderegistry]
sync_interval = "5m"
populator = "script"

[[syncnoderegistry.hardcoded_nodes]]
datacenter_node_id = "node-a"
cluster_id = "table-list-cluster"
hostname = "node-a.example.com"

[syncnoderegistry.hardcoded_nodes.identifiers."bmc.serial"]
system_name = "bmc"
system_node_id = "SN-A"

[[syncnoderegistry.hardcoded_nodes]]
datacenter_node_id = "node-b"
cluster_id = "table-list-cluster"
hostname = "node-b.example.com"

[noderegistry]
`,
            },
        }
    )
    await expect(configResponse).toBeOK()

    await page.goto(`/onboarding?resume=${tenantUUID}`)
    const configureStage = page.locator('[data-stage="configure"]')
    await expect(configureStage).toBeVisible()
    const syncStep = configureStage.locator(
        '.onboarding-step[data-step="syncnoderegistry"]'
    )
    await syncStep.locator('.step-header').click()
    await syncStep.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(syncStep.getByText('Saved', { exact: true })).toBeVisible()

    const savedDraft = await loadResumeHTML(page, tenantUUID)
    expect.soft(savedDraft).toContain('"hostname":"node-a.example.com"')
    expect.soft(savedDraft).toContain('"hostname":"node-b.example.com"')
    expect.soft(savedDraft).toContain('"system_node_id":"SN-A"')
})

test('saves a module with nothing to configure when a tenant resumes', async ({
    page,
}) => {
    const tenantUUID = await createResumableTenant(
        page,
        `onboarding-fieldless-resume-${Date.now()}`,
        ['metrics']
    )

    await page.goto(`/onboarding?resume=${tenantUUID}`)
    const configureStage = page.locator('[data-stage="configure"]')
    await expect(configureStage).toBeVisible()
    const metricsStep = configureStage.locator(
        '.onboarding-step[data-step="metrics"]'
    )
    await expect(metricsStep.locator('[data-json-path]')).toHaveCount(0)
    await expect(metricsStep.getByText('Saved', { exact: true })).toBeVisible()
})

// nexus has a parser and no form, since no form field holds its list of
// services, so it stands in for any module whose table has no form card.
// TODO: switch to another module if nexus gets a form; today no other
// module has a parser and no form.
test('keeps a table without a form when a created tenant resumes', async ({
    page,
}) => {
    const tenantUUID = await createResumableTenant(
        page,
        `onboarding-formless-resume-${Date.now()}`,
        ['signalstore']
    )
    const configResponse = await page.request.post(
        `/api/v1/tenant/${tenantUUID}/config/step`,
        {
            data: {
                module_configs_toml: `[signalstore]

[nexus]
services = [{ endpoint = "formless-endpoint", name = "formless-service" }]
`,
            },
        }
    )
    await expect(configResponse).toBeOK()

    // A resume restores a table only into a form card or the Advanced TOML
    // box, and the next save sends only those.
    await page.goto(`/onboarding?resume=${tenantUUID}`)
    const configureStage = page.locator('[data-stage="configure"]')
    await expect(configureStage).toBeVisible()
    const signalstoreStep = configureStage.locator(
        '.onboarding-step[data-step="signalstore"]'
    )
    await expect(signalstoreStep.locator('[data-json-path]')).toHaveCount(0)
    await expect(
        signalstoreStep.getByText('Saved', { exact: true })
    ).toBeVisible()
    expect(await loadResumeHTML(page, tenantUUID)).toContain('formless-service')
})

test('redirects to the new tenant detail page on successful onboarding', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    // Use a per-run-unique ID so this test can be re-run within the same backend session.
    const tenantID = `onboarding-redirect-${Date.now()}`

    await test.step('fill General fields', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Onboarding Redirect Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
    })

    await test.step('select ssh and continue to configure', async () => {
        // /finalize refuses to flip the tenant out of 'configuring'
        // unless the latest tenant_configs row is validated. That means
        // every onboarding flow needs at least one Run Checks pass on a
        // module, which in turn requires a module to be selected here.
        await selectStage.locator('#module-option-ssh').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
        await expect(page.locator('#btn-next-label')).toHaveText('Next')
    })

    await test.step('fill SSH config and run module checks', async () => {
        const sshStep = configureStage.locator(
            '.onboarding-step[data-step="ssh"]'
        )
        await sshStep.locator('.step-header').click()
        await sshStep.locator('#ssh-user').fill('svc-maestro')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('run checks for ssh dependency steps', async () => {
        await runSshDependencyChecks(configureStage)
    })

    await test.step('Complete Onboarding redirects to /tenants/<uuid>', async () => {
        await btnNext.click()
        await btnNext.click()

        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        await expectPageHeader(page)
        await expect(
            page.getByRole('link', { name: 'Tenants', exact: true })
        ).toBeVisible()
        await expect(
            page.getByRole('heading', { name: tenantID })
        ).toBeVisible()
    })
})

test('selecting slurm auto-locks its declared dependencies', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const btnNext = page.locator('#btn-next')

    await test.step('advance to module selection', async () => {
        await generalStage.locator('#field-id').fill(`slurm-deps-${Date.now()}`)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Slurm Deps Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('slurm')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
    })

    const dependencyNames = [
        'history',
        'command',
        'noderegistry',
        'ssh',
        'metrics',
    ]

    await test.step('check slurm and assert each declared dep is auto-locked', async () => {
        await selectStage.locator('#module-option-slurm').check()
        for (const dep of dependencyNames) {
            const option = selectStage.locator(`#module-option-${dep}`)
            await expect(option).toBeChecked()
            await expect(option).toBeDisabled()
        }
    })

    await test.step('unchecking slurm releases the auto-lock on every dep', async () => {
        await selectStage.locator('#module-option-slurm').uncheck()
        for (const dep of dependencyNames) {
            const option = selectStage.locator(`#module-option-${dep}`)
            await expect(option).not.toBeChecked()
            await expect(option).toBeEnabled()
        }
    })
})

test('screenshot test', async ({ page }, testInfo) => {
    await page.goto('/onboarding')
    await expectPageHeader(page)
    await takeScreenshot(page, testInfo)
})

test('only one step body is open at a time within configure stage', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    // General Next creates a configuring tenant immediately; using a
    // per-run-unique id keeps the tenants_id_key constraint happy across
    // Playwright retries.
    await generalStage.locator('#field-id').fill(`step-bodies-${Date.now()}`)
    await generalStage
        .getByRole('textbox', { name: 'Display Name' })
        .fill('Test Display Name')
    await generalStage.locator('#field-csp').fill('aws')
    await generalStage.locator('#field-cluster-type').selectOption('ssh')
    await btnNext.click()

    // Listed in dependency-respecting order so that explicit user-selection
    // happens before any dep-closure auto-lock fires. ssh declares
    // command/noderegistry; slurm declares history/command/noderegistry/ssh/
    // metrics; syncnoderegistry declares noderegistry. Each dependent appears
    // strictly after every module it requires (otherwise checking the
    // dependent auto-locks + disables its deps before the loop reaches them).
    const moduleNames = [
        'kubernetes',
        'history',
        'noderegistry',
        'featureflags',
        'command',
        'ssh',
        'metrics',
        'scriptnoderegistrypopulator',
        'syncnoderegistry',
        'slurm',
    ] as const
    for (const name of moduleNames) {
        await selectStage.locator(`#module-option-${name}`).check()
    }
    await btnNext.click()

    const steps = Object.fromEntries(
        moduleNames.map(function locateStep(name) {
            return [
                name,
                configureStage.locator(`.onboarding-step[data-step="${name}"]`),
            ]
        })
    )

    for (const openName of moduleNames) {
        await steps[openName].locator('.step-header').click()
        await expect(steps[openName].locator('.step-body')).toBeVisible()
        for (const otherName of moduleNames) {
            if (otherName === openName) continue
            await expect(steps[otherName].locator('.step-body')).toBeHidden()
        }
    }
})

test('editing a module field invalidates its prior Run Checks pass', async ({
    page,
}, testInfo) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const settingsStage = main.locator('[data-stage="settings"]')
    const btnNext = page.locator('#btn-next')

    await test.step('walk to the SSH configure step', async () => {
        await generalStage
            .locator('#field-id')
            .fill(`invalidate-checks-${Date.now()}`)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Invalidate Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
        await selectStage.locator('#module-option-ssh').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')

    await test.step('first Run Checks marks the step Checks Passed', async () => {
        await sshStep.locator('.step-header').click()
        await sshStep.locator('#ssh-user').fill('svc-maestro-original')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('editing Access Controls keeps the module check result', async () => {
        await runSshDependencyChecks(configureStage)
        await btnNext.click()
        await expect(settingsStage).toBeVisible()
        const rbacStep = settingsStage.locator('#rbac-config-card')
        await rbacStep.locator('.step-header').click()

        const defaultRole = rbacStep.getByLabel('Default role')
        await expect(
            defaultRole.getByRole('option', { name: 'No access', exact: true })
        ).toHaveAttribute('value', 'no-access')
        await defaultRole.selectOption('no-access')
        await expect(defaultRole).toHaveValue('no-access')
        await defaultRole.selectOption('operator')

        await rbacStep.getByText('Add client mapping').click()
        await rbacStep
            .getByRole('textbox', { name: 'Client ID' })
            .fill('script-manager-client-id')
        await expect(
            rbacStep
                .locator('#rbac-client-mappings')
                .getByRole('combobox', {
                    name: /^(?:Remediation )?Orchestrator role$/,
                })
                .first()
                .getByRole('option', { name: 'No access', exact: true })
        ).toHaveAttribute('value', 'no-access')
        await rbacStep
            .locator('#rbac-client-mappings')
            .getByRole('combobox', {
                name: /^(?:Remediation )?Orchestrator role$/,
            })
            .first()
            .selectOption('script-uploader')

        await rbacStep.getByText('Add group mapping').click()
        await rbacStep.getByRole('textbox', { name: 'Group' }).fill('operators')
        await rbacStep
            .locator('#rbac-group-mappings')
            .getByRole('combobox', {
                name: /^(?:Remediation )?Orchestrator role$/,
            })
            .first()
            .selectOption('operator')

        await rbacStep.getByText('Add role mapping').click()
        await rbacStep
            .getByRole('textbox', { name: 'Claim role' })
            .fill('workflow-maintainers')
        await rbacStep
            .locator('#rbac-role-mappings')
            .getByRole('combobox', {
                name: /^(?:Remediation )?Orchestrator role$/,
            })
            .first()
            .selectOption('maintainer')
        await takeScreenshot(page, testInfo, 'onboarding-access-controls')
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(
            page,
            testInfo,
            'onboarding-access-controls-narrow'
        )
        await page.setViewportSize({ width: 1280, height: 720 })
        await page.locator('#btn-back').click()
        await expect(configureStage).toBeVisible()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
        await sshStep.locator('.step-header').click()
    })

    await test.step('editing the field clears the badge', async () => {
        // The bug this guards against: an edit to a module's config field
        // after Run Checks passed would leave the green badge in place and
        // wizardState.moduleStatus.ssh.passed = true. Complete Onboarding
        // would then activate the pre-edit /config/step row and the
        // edited value would never reach the server.
        await sshStep.locator('#ssh-user').fill('svc-maestro-edited')
        await expect(sshStep.getByText('Checks Passed')).toBeHidden()
    })

    await test.step('re-running checks against the edited config passes again', async () => {
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })
})

test('multi-module onboarding finalizes without a stale-config 409', async ({
    page,
}, testInfo) => {
    // Regression: when SSH was Run Checks'd first against config A, then
    // K8s was filled and Run Checks'd second (creating config B), SSH's
    // tests stayed on A and B's per-config aggregate refused to validate.
    // Complete Onboarding's client gate happily POSTed /finalize and the
    // server returned 409. With the auto-refresh of prior-passed modules
    // against each new config_id, both modules end up on the latest row
    // and /finalize succeeds.
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    const tenantID = `multi-finalize-${Date.now()}`

    await test.step('General Next + select ssh and kubernetes', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Multi Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()
        await expect(selectStage).toBeVisible()

        await selectStage.locator('#module-option-ssh').check()
        await selectStage.locator('#module-option-kubernetes').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    const k8sStep = configureStage.locator(
        '.onboarding-step[data-step="kubernetes"]'
    )

    await test.step('Run Checks SSH first against an SSH-only config', async () => {
        await sshStep.locator('.step-header').click()
        await sshStep.locator('#ssh-user').fill('svc-maestro')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('fill K8s and Run Checks: cumulative TOML now differs', async () => {
        await k8sStep.locator('.step-header').click()
        await k8sStep
            .locator('#k8s-kube-config-path')
            .fill('/etc/maestro/kubeconfig')
        await k8sStep.locator('#k8s-sync-nodes-interval').fill('5m')
        await k8sStep.locator('#k8s-cluster-names').fill('test-context')
        await k8sStep
            .getByRole('checkbox', { name: /^Idle Blocker Enabled\b/ })
            .scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'onboarding-kubernetes-help')
        await k8sStep.locator('.step-done-btn').click()
        await expect(k8sStep.getByText('Checks Passed')).toBeVisible()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('run checks for ssh dependency steps', async () => {
        await runSshDependencyChecks(configureStage)
    })

    await test.step('Complete Onboarding finalizes without a 409', async () => {
        await btnNext.click()
        await btnNext.click()
        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        await expect(
            page.getByRole('heading', { name: tenantID })
        ).toBeVisible()
    })
})

test('unselecting a module after Run Checks drops it from the final config', async ({
    page,
}) => {
    // Regression: previously the wizard cached per-module passes that
    // pointed at older tenant_configs rows whose persisted TOML still
    // contained the now-unselected module. Submit's gate trusted those
    // cached passes and /finalize activated the stale row — the final
    // tenant ended up with the unselected module's config. The fix
    // clears moduleStatus when a module leaves the active selection
    // AND fires a fresh /config/step before /finalize so the latest
    // row matches the current visible set.
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnBack = page.locator('#btn-back')
    const btnNext = page.locator('#btn-next')

    const tenantID = `unselect-${Date.now()}`

    await test.step('General Next + select ssh and kubernetes', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Unselect Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
        await selectStage.locator('#module-option-ssh').check()
        await selectStage.locator('#module-option-kubernetes').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    const sshStep = configureStage.locator('.onboarding-step[data-step="ssh"]')
    const k8sStep = configureStage.locator(
        '.onboarding-step[data-step="kubernetes"]'
    )

    await test.step('fill and Run Checks for both modules', async () => {
        await sshStep.locator('.step-header').click()
        await sshStep.locator('#ssh-user').fill('svc-maestro')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()

        await k8sStep.locator('.step-header').click()
        await k8sStep
            .locator('#k8s-kube-config-path')
            .fill('/etc/maestro/kubeconfig')
        await k8sStep.locator('#k8s-sync-nodes-interval').fill('5m')
        await k8sStep.locator('#k8s-cluster-names').fill('test-context')
        await k8sStep.locator('.step-done-btn').click()
        await expect(k8sStep.getByText('Checks Passed')).toBeVisible()

        await runSshDependencyChecks(configureStage)
    })

    await test.step('go back and uncheck kubernetes', async () => {
        await btnBack.click()
        await expect(selectStage).toBeVisible()
        // applyModuleSelection should drop moduleStatus.kubernetes the
        // moment the box is unchecked, but the user can't see that
        // directly — the regression is what /finalize ends up doing.
        await selectStage.locator('#module-option-kubernetes').uncheck()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
        await expect(k8sStep).toBeHidden()
        // SSH's pass should have been auto-rerun during the pre-finalize
        // refresh, so its badge should still read Checks Passed (no
        // re-run by the user required).
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('Complete Onboarding lands on a tenant detail with no kubernetes config', async () => {
        await btnNext.click()
        await btnNext.click()
        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        await expect(
            page.getByRole('heading', { name: tenantID })
        ).toBeVisible()
        // The detail page renders the active config TOML inside an
        // nve-codeblock. A `[modules.kubernetes]` section would mean
        // the wizard let an unselected module's config slip through.
        // Use page-scoped locator because the page layout may stack
        // multiple <main> elements (layout + content).
        await expect(page.locator('body')).not.toContainText(
            '[modules.kubernetes]'
        )
    })
})

test('a selected module with a valid empty config is still persisted', async ({
    page,
}) => {
    // Regression: the membership rule keyed off "has the user set a value",
    // which dropped a selected module whose default config is valid but empty
    // (featureflags' only field is an optional checkbox → {}). Selecting it
    // should still persist [modules.featureflags]; the rule now includes any
    // module whose empty config passes Validate().
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    const tenantID = `valid-empty-${Date.now()}`

    await test.step('General Next + select ssh and featureflags', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Valid Empty Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('ssh')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
        await selectStage.locator('#module-option-ssh').check()
        await selectStage.locator('#module-option-featureflags').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    await test.step('configure ssh, save featureflags at its defaults, save deps', async () => {
        const sshStep = configureStage.locator(
            '.onboarding-step[data-step="ssh"]'
        )
        await sshStep.locator('.step-header').click()
        await sshStep.locator('#ssh-user').fill('svc-maestro')
        await sshStep
            .locator('#ssh-smoke-test-host')
            .fill('login-01.example.com')
        await sshStep.locator('.step-done-btn').click()
        await expect(sshStep.getByText('Checks Passed')).toBeVisible()

        const ffStep = configureStage.locator(
            '.onboarding-step[data-step="featureflags"]'
        )
        await ffStep.locator('.step-header').click()
        await ffStep.locator('.step-done-btn').click()
        await expect(ffStep.getByText('Saved')).toBeVisible()

        await runSshDependencyChecks(configureStage)
    })

    await test.step('Complete Onboarding persists [modules.featureflags]', async () => {
        await btnNext.click()
        await btnNext.click()
        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        await expect(
            page.getByRole('heading', { name: tenantID })
        ).toBeVisible()
        await expect(page.locator('body')).toContainText(
            '[modules.featureflags]'
        )
    })
})

test('advanced TOML is appended to the finalized tenant config', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const btnNext = page.getByRole('button', {
        name: /^(Next|Complete Onboarding)$/,
    })
    const tenantID = `advanced-toml-${Date.now()}`

    await test.step('create a configuring tenant with feature flags', async () => {
        await page.getByRole('textbox', { name: 'Tenant ID' }).fill(tenantID)
        await page
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Advanced TOML Display Name')
        await page
            .getByRole('combobox', {
                name: 'Cloud Service Provider',
            })
            .fill('aws')
        await page
            .getByRole('combobox', { name: 'Cluster Type (optional)' })
            .selectOption('ssh')
        await btnNext.click()

        await page.getByRole('checkbox', { name: 'Feature Flags' }).check()
        await btnNext.click()
        await expect(
            page.getByRole('heading', { name: 'Configure Modules' })
        ).toBeVisible()
    })

    await test.step('save the wizard module and add advanced TOML', async () => {
        await page
            .locator('.onboarding-step[data-step="featureflags"] .step-header')
            .click()
        await page.getByRole('button', { name: 'Save' }).click()
        await expect(page.getByText('Saved', { exact: true })).toBeVisible()

        const advancedToggle = page.getByRole('button', {
            name: /^(Show|Hide) Advanced Config$/,
        })
        await advancedToggle.click()
        await page
            .getByRole('textbox', { name: 'module_configs (TOML)' })
            .fill(
                '[history]\nprovider_issue_base_url = "https://provider.example.com/issues/"'
            )
        await expect(page.getByText(/Valid TOML/)).toBeVisible()
        await advancedToggle.click()
    })

    await test.step('finalize with the advanced module in the active config', async () => {
        await btnNext.click()
        await btnNext.click()
        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        await expect(
            page.getByRole('heading', { name: tenantID })
        ).toBeVisible()
        const activeConfig = page.getByRole('code')
        await expect.soft(activeConfig).toContainText('[modules.featureflags]')
        await expect.soft(activeConfig).toContainText('[modules.history]')
        await expect
            .soft(activeConfig)
            .toContainText(
                'provider_issue_base_url = "https://provider.example.com/issues/"'
            )
    })
})

test('saving a selected module left blank is refused, not silently dropped', async ({
    page,
}) => {
    // Regression: selecting Kubernetes, leaving it blank, and clicking Save
    // reported "Saved" while its invalid empty config was omitted from the
    // cumulative TOML — letting onboarding finalize without
    // [modules.kubernetes]. Saving a selected module whose default config is
    // invalid must be refused, and the finalize gate must stay closed.
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    const tenantID = `blank-module-${Date.now()}`

    await test.step('General Next + select featureflags and kubernetes', async () => {
        await generalStage.locator('#field-id').fill(tenantID)
        await generalStage
            .getByRole('textbox', { name: 'Display Name' })
            .fill('Blank Module Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage
            .locator('#field-cluster-type')
            .selectOption('kubernetes')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
        await selectStage.locator('#module-option-featureflags').check()
        await selectStage.locator('#module-option-kubernetes').check()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    const ffStep = configureStage.locator(
        '.onboarding-step[data-step="featureflags"]'
    )
    const k8sStep = configureStage.locator(
        '.onboarding-step[data-step="kubernetes"]'
    )

    await test.step('featureflags saves, blank kubernetes is refused', async () => {
        await ffStep.locator('.step-header').click()
        await ffStep.locator('.step-done-btn').click()
        await expect(ffStep.getByText('Saved')).toBeVisible()

        await k8sStep.locator('.step-header').click()
        await k8sStep.locator('.step-done-btn').click()
        // Synchronize on the refusal notification first: it fires
        // synchronously and only when the guard runs, so the test fails on the
        // old behavior instead of racing the async /config/step chain (where
        // "Saved" is transiently absent and the pending-module gate still
        // blocks, letting the later assertions pass without exercising the fix).
        await expect(
            page.getByText('Kubernetes Module needs configuration')
        ).toBeVisible()
        // A blank module whose default config is invalid must NOT report Saved.
        await expect(k8sStep.getByText('Saved')).toHaveCount(0)
    })

    await test.step('Next stays on Configure Modules until kubernetes is configured', async () => {
        await btnNext.click()
        await expect(configureStage).toBeVisible()
        await expect(
            page.getByText('Some module steps are not complete')
        ).toBeVisible()
        await expect(page).not.toHaveURL(/\/tenants\/[0-9a-f-]{36}/i)
    })
})

test('screentest onboarding step shows its config defaults as placeholders', async ({
    page,
}, testInfo) => {
    await page.goto('/onboarding')

    const main = page.locator('main')
    const generalStage = main.locator('[data-stage="general"]')
    const selectStage = main.locator('[data-stage="select"]')
    const configureStage = main.locator('[data-stage="configure"]')
    const btnNext = page.locator('#btn-next')

    await test.step('advance to module selection', async () => {
        await generalStage
            .locator('#field-id')
            .fill(`screentest-defaults-${Date.now()}`)
        await generalStage
            .locator('#field-display-name')
            .fill('Screentest Display Name')
        await generalStage.locator('#field-csp').fill('aws')
        await generalStage.locator('#field-cluster-type').selectOption('slurm')
        await btnNext.click()
        await expect(selectStage).toBeVisible()
    })

    await test.step('checking screentest auto-locks its full dependency closure', async () => {
        await selectStage.locator('#module-option-screentest').check()
        // screentest declares only noderegistry. Its topology requirement
        // (slurm OR nautobot.topology OR topology_provider = per_node) is
        // enforced at load time, so the wizard must not force slurm onto
        // nautobot-only or per-node tenants.
        const closure = ['noderegistry']
        for (const dep of closure) {
            const option = selectStage.locator(`#module-option-${dep}`)
            await expect(option).toBeChecked()
            await expect(option).toBeDisabled()
        }
        const slurmOption = selectStage.locator('#module-option-slurm')
        await expect(slurmOption).not.toBeChecked()
        await expect(slurmOption).toBeEnabled()
        await btnNext.click()
        await expect(configureStage).toBeVisible()
    })

    await test.step('the screentest step shows each config default as a placeholder', async () => {
        const screentestStep = configureStage.locator(
            '.onboarding-step[data-step="screentest"]'
        )
        await expect(screentestStep).toBeVisible()
        await screentestStep.locator('.step-header').click()
        // The value/placeholder assertions below pass even on a collapsed body,
        // so confirm the step actually expanded first.
        await expect(screentestStep.locator('.step-body')).toBeVisible()

        // Placeholders mirror screentest's ConfigDescriptor default hints, which
        // are tied to the runtime consts by TestConfigDescriptor_DefaultsMatchRuntime.
        // The inputs stay empty so an untouched field is omitted on submit and the
        // module supplies the default at load time.
        const defaults = {
            '#screentest-max-parallel-tests': '50',
            '#screentest-max-parallel-tests-cap': '5000',
            '#screentest-retry-attempts': '3',
            '#screentest-node-lock-cleanup-interval': '10m',
            '#screentest-sync-node-health-history-interval': '30m',
            '#screentest-min-samples-for-threshold': '50',
        }
        for (const [selector, placeholder] of Object.entries(defaults)) {
            const input = screentestStep.locator(selector)
            await expect.soft(input).toHaveValue('')
            await expect.soft(input).toHaveAttribute('placeholder', placeholder)
        }

        // Opt-in fields render empty so their features stay off until an operator
        // fills them: the sync toggle defaults unchecked, and the remaining text
        // fields (sync source URL, threshold cron, slack channel) are blank.
        await expect
            .soft(
                screentestStep.locator(
                    '#screentest-sync-node-health-history-enabled'
                )
            )
            .not.toBeChecked()
        for (const selector of [
            '#screentest-sync-node-health-history-base-url',
            '#screentest-threshold-generation-cron',
            '#screentest-notification-slack-channel-v2',
        ]) {
            await expect.soft(screentestStep.locator(selector)).toHaveValue('')
        }
    })

    await test.step('the screentest step saves with every field left at its default', async () => {
        const screentestStep = configureStage.locator(
            '.onboarding-step[data-step="screentest"]'
        )
        await screentestStep
            .getByRole('textbox', { name: /^Source Base URL\b/ })
            .scrollIntoViewIfNeeded()
        await takeScreenshot(page, testInfo, 'onboarding-screentest-help')
        await screentestStep.locator('.step-done-btn').click()
        await expect(screentestStep.getByText('Saved')).toBeVisible()
    })
})

test('ssh teleport tri-state fields persist explicit values and omit unset ones', async ({
    page,
}) => {
    await page.goto('/onboarding')

    const btnNext = page.getByRole('button', {
        name: /^(Next|Complete Onboarding)$/,
    })
    const tenantID = `ssh-tristate-${Date.now()}`

    await test.step('create a tenant and select ssh', async () => {
        await page.getByRole('textbox', { name: 'Tenant ID' }).fill(tenantID)
        await page
            .getByRole('textbox', { name: 'Display Name' })
            .fill('SSH Tri-state Display Name')
        await page
            .getByRole('combobox', { name: 'Cloud Service Provider' })
            .fill('aws')
        await page
            .getByRole('combobox', { name: 'Cluster Type (optional)' })
            .selectOption('ssh')
        await btnNext.click()
        await page.getByRole('checkbox', { name: 'SSH Module' }).check()
        await btnNext.click()
        await expect(
            page.getByRole('heading', { name: 'Configure Modules' })
        ).toBeVisible()
    })

    const useTeleport = page.getByRole('combobox', {
        name: /^Use Teleport Optional$/,
    })
    const skipJumpbox = page.getByRole('combobox', {
        name: /^Skip Teleport Jumpbox/,
    })

    await test.step('set two Teleport fields and leave two unset', async () => {
        await page
            .getByText('SSH Module', { exact: true })
            .filter({ visible: true })
            .click()
        await page
            .getByRole('textbox', { name: 'SSH User' })
            .fill('svc-maestro')
        await page
            .getByRole('textbox', { name: 'Smoke Test Host' })
            .fill('login-01.example.com')
        await expect(useTeleport).toHaveValue('')
        await useTeleport.selectOption('false')
        await skipJumpbox.selectOption('true')

        const configStep = page.waitForRequest(function isConfigStep(request) {
            return request.url().endsWith('/config/step')
        })
        await page.getByRole('button', { name: 'Run Checks' }).click()
        const submitted = (await configStep).postDataJSON() as {
            module_configs_toml: string
        }
        expect
            .soft(submitted.module_configs_toml)
            .toMatch(/^use_teleport = false$/m)
        expect
            .soft(submitted.module_configs_toml)
            .toMatch(/^teleport_skip_jumpbox = true$/m)
        expect
            .soft(submitted.module_configs_toml)
            .not.toContain('use_teleport_direct')
        expect
            .soft(submitted.module_configs_toml)
            .not.toContain('tunnel_use_teleport')
        await expect(page.getByText('Checks Passed')).toBeVisible()
    })

    await test.step('the finalized tenant config keeps only the explicit values', async () => {
        await runSshDependencyChecks(page.getByRole('main'))
        await btnNext.click()
        await btnNext.click()
        await page.waitForURL(/\/tenants\/[0-9a-f-]{36}(?:[?#]|$)/i)
        const activeConfig = page.getByRole('code')
        await expect.soft(activeConfig).toContainText('use_teleport = false')
        await expect
            .soft(activeConfig)
            .toContainText('teleport_skip_jumpbox = true')
        await expect.soft(activeConfig).not.toContainText('use_teleport_direct')
        await expect.soft(activeConfig).not.toContainText('tunnel_use_teleport')
    })
})
