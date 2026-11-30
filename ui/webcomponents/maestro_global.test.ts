// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, jest, test } from '@jest/globals'
import init from './maestro_global'

describe('displayModal', () => {
    beforeEach(() => {
        document.body.innerHTML = '<div id="global-dialogs"></div>'
        HTMLElement.prototype.showPopover = jest.fn()
        HTMLElement.prototype.hidePopover = function hidePopover() {
            this.dispatchEvent(new Event('close'))
        }
        globalThis.requestAnimationFrame = function runImmediately(callback) {
            callback(0)
            return 1
        }
        init()
    })

    test('requires form content for submit validation', () => {
        expect(() => {
            window.maestro.displayModal({
                title: 'Invalid modal',
                isSubmitEnabled: function enableSubmit() {
                    return true
                },
            })
        }).toThrow('isSubmitEnabled requires formContent')
    })

    test('rejects implicit submission while the action is disabled', () => {
        const onSubmit = jest.fn(async function submitModal() {
            return undefined
        })
        window.maestro.displayModal({
            title: 'Save changes',
            formContent:
                '<input name="confirmation" aria-label="Confirmation" />',
            isSubmitEnabled: function isConfirmed(form) {
                return form.confirmation === 'confirm'
            },
            buttons: [{ label: 'Save', value: 'save' }],
            onSubmit,
        })

        const dialog = document.querySelector<HTMLElement>('nve-dialog')!
        const form = dialog.querySelector('form')!
        const input = dialog.querySelector<HTMLInputElement>('input')!

        input.value = 'incorrect'
        input.dispatchEvent(new Event('input', { bubbles: true }))
        form.dispatchEvent(
            new Event('submit', { bubbles: true, cancelable: true })
        )

        expect(onSubmit).not.toHaveBeenCalled()
    })

    async function createPendingModal(withForm: boolean) {
        let finishSubmit!: () => void
        const submitFinished = new Promise<void>(function waitForFinish(
            resolve
        ) {
            finishSubmit = resolve
        })
        const onSubmit = jest.fn(function submitModal() {
            return submitFinished
        })
        const result = window.maestro.displayModal({
            title: 'Save changes',
            formContent: withForm ? '<input name="name" />' : undefined,
            buttons: [{ label: 'Save', value: 'save' }],
            onSubmit,
        })
        await Promise.resolve()
        const dialog = document.querySelector<HTMLElement>('nve-dialog')!
        const submit = function submit() {
            if (withForm) {
                dialog
                    .querySelector('form')!
                    .dispatchEvent(new Event('submit', { cancelable: true }))
            } else {
                dialog
                    .querySelector<HTMLElement>('[container="solid"]')!
                    .click()
            }
        }
        return { result, dialog, submit, onSubmit, finishSubmit }
    }

    test.each([true, false])(
        'ignores duplicate submission while a request is pending (form: %s)',
        async (withForm) => {
            const { result, submit, onSubmit, finishSubmit } =
                await createPendingModal(withForm)
            submit()
            submit()
            expect(onSubmit).toHaveBeenCalledTimes(1)
            finishSubmit()
            await expect(result).resolves.toMatchObject({ confirmed: true })
        }
    )

    test.each([true, false])(
        'ignores successful submission after dismissal (form: %s)',
        async (withForm) => {
            const { result, dialog, submit, finishSubmit } =
                await createPendingModal(withForm)
            submit()
            const settled = jest.fn()
            void result.then(settled)
            dialog.hidePopover()
            await Promise.resolve()
            expect(settled).not.toHaveBeenCalled()
            finishSubmit()
            await Promise.resolve()
            await Promise.resolve()
            expect(settled).not.toHaveBeenCalled()
            expect(dialog.isConnected).toBe(false)
        }
    )

    test('keeps failures inline for retry and resolves success', async () => {
        const onSubmit = jest
            .fn<() => Promise<void>>()
            .mockRejectedValueOnce(new Error('Save failed'))
            .mockResolvedValueOnce(undefined)
        const result = window.maestro.displayModal({
            title: 'Save changes',

            showSubmitErrors: true,
            buttons: [{ label: 'Save', value: 'save' }],
            onSubmit,
        })
        await Promise.resolve()
        const dialog = document.querySelector<HTMLElement>('nve-dialog')!
        const action = dialog.querySelector<HTMLElement>('[container="solid"]')!
        action.click()
        await Promise.resolve()
        expect(dialog.isConnected).toBe(true)
        expect(dialog.querySelector('nve-alert')!.textContent).toBe(
            'Save failed'
        )
        expect(action.hasAttribute('disabled')).toBe(false)
        action.click()
        await expect(result).resolves.toMatchObject({ confirmed: true })
        expect(dialog.isConnected).toBe(false)
    })

    test('places form submission errors after the fields and keeps input for retry', async function displaysSubmissionErrorAfterFormFields() {
        const onSubmit = jest
            .fn<() => Promise<void>>()
            .mockRejectedValueOnce(new Error('Save failed'))
            .mockResolvedValueOnce(undefined)
        const result = window.maestro.displayModal({
            title: 'Register script',
            formContent:
                '<input name="name" /><textarea name="content"></textarea>',
            showSubmitErrors: true,
            buttons: [{ label: 'Register', value: 'register' }],
            onSubmit,
        })
        await Promise.resolve()
        const dialog = document.querySelector<HTMLElement>('nve-dialog')!
        const form = dialog.querySelector('form')!
        const name = form.querySelector<HTMLInputElement>('input')!
        const content = form.querySelector<HTMLTextAreaElement>('textarea')!
        name.value = 'example.star'
        content.value = 'draft script'
        form.dispatchEvent(new Event('submit', { cancelable: true }))
        await Promise.resolve()
        await Promise.resolve()

        const alert = dialog.querySelector<HTMLElement>('nve-alert')!
        expect(form.nextElementSibling).toBe(alert)
        expect(alert.textContent).toBe('Save failed')
        expect(alert.hidden).toBe(false)
        expect(name.value).toBe('example.star')
        expect(content.value).toBe('draft script')

        form.dispatchEvent(new Event('submit', { cancelable: true }))
        await expect(result).resolves.toMatchObject({ confirmed: true })
    })

    test('resolves a successful submission with default options', async () => {
        const result = window.maestro.displayModal({
            title: 'Save changes',
            buttons: [{ label: 'Save', value: 'save' }],
            onSubmit: async function submitModal() {
                return 'Saved'
            },
        })
        const dialog = document.querySelector<HTMLElement>('nve-dialog')!
        dialog.querySelector<HTMLElement>('[container="solid"]')!.click()
        await expect(result).resolves.toEqual({
            confirmed: true,
            form: {},
            result: 'Saved',
        })
        expect(dialog.isConnected).toBe(false)
    })
})

describe('displayError', () => {
    beforeEach(() => {
        document.body.innerHTML = '<div id="global-notifications" hidden></div>'
        init()
    })

    test('keeps the line breaks of a multi-line error', () => {
        window.maestro.displayError({ title: 'Failed', error: new Error('first line\n  - second line') })
        const body = document.querySelector<HTMLElement>('#global-notifications nve-notification p')!
        expect(body.textContent).toBe('first line\n  - second line')
        expect(body.style.whiteSpace).toBe('pre-line')
    })
})
