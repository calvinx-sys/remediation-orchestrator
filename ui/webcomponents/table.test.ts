// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import {
    Table,
    accordionURLSearchSignature,
    parseExpandSubrowFromURLSearch,
    refreshPageSizePreferenceExpiry,
    savePageSizePreference,
} from './table'

describe('accordionURLSearchSignature', () => {
    test('empty search', () => {
        expect(accordionURLSearchSignature('')).toBe('0|')
    })

    test('toggle_all true', () => {
        expect(accordionURLSearchSignature('?toggle_all=true')).toBe('1|')
        expect(accordionURLSearchSignature('?toggle_all=TRUE')).toBe('1|')
    })

    test('expand_subrow JSON array sorted in fingerprint', () => {
        const encoded = encodeURIComponent(JSON.stringify(['z', 'a', 'm']))
        expect(accordionURLSearchSignature(`?expand_subrow=${encoded}`)).toBe(
            '0|a,m,z'
        )
    })

    test('repeated expand_subrow params yield empty fingerprint', () => {
        expect(
            accordionURLSearchSignature(
                '?expand_subrow=z&expand_subrow=a&expand_subrow=m'
            )
        ).toBe('0|')
    })

    test('toggle_all with other params ignored for fingerprint', () => {
        expect(
            accordionURLSearchSignature('?page=2&toggle_all=true&sort=name')
        ).toBe('1|')
    })

    test('accepts search without leading ?', () => {
        const encoded = encodeURIComponent(JSON.stringify(['x']))
        expect(accordionURLSearchSignature(`expand_subrow=${encoded}`)).toBe(
            '0|x'
        )
    })
})

describe('parseExpandSubrowFromURLSearch', () => {
    test('json array', () => {
        const q = `?expand_subrow=${encodeURIComponent(JSON.stringify(['x', 'y']))}`
        expect(parseExpandSubrowFromURLSearch(q)).toEqual(['x', 'y'])
    })

    test('repeated expand_subrow params return empty', () => {
        expect(
            parseExpandSubrowFromURLSearch('?expand_subrow=a&expand_subrow=b')
        ).toEqual([])
    })

    test('plain string expand_subrow value returns empty', () => {
        expect(
            parseExpandSubrowFromURLSearch('?expand_subrow=plain-id')
        ).toEqual([])
    })
})

function clearPageSizeCookie(): void {
    document.cookie =
        'maestroTablePageSize=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/'
}

describe('savePageSizePreference', () => {
    beforeEach(clearPageSizeCookie)

    test('writes the global page size cookie', () => {
        savePageSizePreference('100')
        expect(document.cookie).toContain('maestroTablePageSize=100')
    })

    test('rejects a non-numeric selection', () => {
        expect(() => {
            savePageSizePreference('abc')
        }).toThrow(/Invalid page size/)
    })

    test('rejects a non-positive selection', () => {
        expect(() => {
            savePageSizePreference('0')
        }).toThrow(/Invalid page size/)
    })
})

describe('refreshPageSizePreferenceExpiry', () => {
    beforeEach(clearPageSizeCookie)

    test('preserves an existing preference', () => {
        savePageSizePreference('100')
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).toContain('maestroTablePageSize=100')
    })

    test('does not create a cookie when none is set', () => {
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).not.toContain('maestroTablePageSize')
    })

    test('leaves an unparseable value to expire rather than renewing it', () => {
        document.cookie = 'maestroTablePageSize=abc;path=/'
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).toContain('maestroTablePageSize=abc')
    })
})

describe('Table', () => {
    const tableId = 'jest-table'
    const testWindow = window as unknown as {
        htmx?: { process: (element: Element) => void }
        maestro?: {
            refreshSharedTooltips: () => void
            fetch: typeof fetch
            displayNotification: ReturnType<typeof jest.fn>
        }
    }
    let processHTMX: ReturnType<typeof jest.fn>

    beforeEach(() => {
        sessionStorage.clear()
        localStorage.clear()
        document.body.innerHTML = ''
        delete (window as unknown as { maestroTables?: unknown }).maestroTables
        window.history.replaceState({}, '', 'http://localhost/')
        processHTMX = jest.fn()
        testWindow.htmx = { process: processHTMX }
        testWindow.maestro = {
            refreshSharedTooltips:
                jest.fn<typeof window.maestro.refreshSharedTooltips>(),
            fetch: jest.fn<typeof fetch>(),
            displayNotification: jest.fn(),
        }
    })

    afterEach(() => {
        try {
            Table.get(tableId).destroy()
        } catch {
            // not constructed or already destroyed
        }
        jest.restoreAllMocks()
        delete testWindow.htmx
        delete testWindow.maestro
    })

    test('registers on construct and removes on destroy', () => {
        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        const t = new Table(tableId)
        expect(Table.get(tableId)).toBe(t)
        t.destroy()
        expect(() => {
            Table.get(tableId)
        }).toThrow(/not found/)
    })

    test('keeps the loading state through nested component updates and painted layout', async () => {
        jest.useFakeTimers()
        document.body.innerHTML = `<div id="table-${tableId}"><div id="table-content-${tableId}"><render-parent></render-parent></div></div>`
        const root = document.getElementById(`table-${tableId}`)!
        const target = document.getElementById(`table-content-${tableId}`)!
        const parent = target.querySelector('render-parent')!
        const shadow = parent.attachShadow({ mode: 'open' })
        shadow.innerHTML = '<render-child></render-child>'
        let finishChild!: (value: boolean) => void
        Object.defineProperty(shadow.firstElementChild, 'updateComplete', {
            value: new Promise<boolean>((resolve) => {
                finishChild = resolve
            }),
        })
        const xhr = new XMLHttpRequest()
        new Table(tableId)
        try {
            document.dispatchEvent(
                new CustomEvent('htmx:afterSwap', { detail: { target, xhr } })
            )
            document.dispatchEvent(
                new CustomEvent('htmx:afterRequest', {
                    detail: { target, xhr },
                })
            )
            expect(root.getAttribute('aria-busy')).toBe('true')
            document.dispatchEvent(
                new CustomEvent('htmx:afterSettle', { detail: { target, xhr } })
            )
            await jest.advanceTimersByTimeAsync(100)
            expect(root.hasAttribute('data-rendering')).toBe(true)

            finishChild(true)
            await jest.advanceTimersByTimeAsync(100)
            expect(root.hasAttribute('data-rendering')).toBe(false)
            expect(root.hasAttribute('aria-busy')).toBe(false)
        } finally {
            jest.useRealTimers()
        }
    })

    test('an older render cannot clear a newer swap and errors release the loading state', async () => {
        jest.useFakeTimers()
        document.body.innerHTML = `<div id="table-${tableId}"><div id="table-content-${tableId}"></div></div>`
        const root = document.getElementById(`table-${tableId}`)!
        const target = document.getElementById(`table-content-${tableId}`)!
        const first = new XMLHttpRequest()
        const second = new XMLHttpRequest()
        new Table(tableId)
        try {
            document.dispatchEvent(
                new CustomEvent('htmx:afterSwap', {
                    detail: { target, xhr: first },
                })
            )
            document.dispatchEvent(
                new CustomEvent('htmx:afterSettle', {
                    detail: { target, xhr: first },
                })
            )
            document.dispatchEvent(
                new CustomEvent('htmx:afterSwap', {
                    detail: { target, xhr: second },
                })
            )
            await jest.advanceTimersByTimeAsync(100)
            expect(root.hasAttribute('data-rendering')).toBe(true)
            document.dispatchEvent(
                new CustomEvent('htmx:onLoadError', {
                    detail: { target, xhr: second },
                })
            )
            expect(root.hasAttribute('data-rendering')).toBe(false)
        } finally {
            jest.useRealTimers()
        }
    })

    test('a changing layout releases loading feedback and reports the render failure', async () => {
        jest.useFakeTimers()
        document.body.innerHTML = `<div id="table-${tableId}"><div id="table-content-${tableId}"></div></div>`
        const root = document.getElementById(`table-${tableId}`)!
        const target = document.getElementById(`table-content-${tableId}`)!
        let width = 0
        jest.spyOn(root, 'getBoundingClientRect').mockImplementation(() => {
            return { x: 0, y: 0, width: ++width, height: 100 } as DOMRect
        })
        const queries = jest.spyOn(root, 'querySelectorAll')
        const xhr = new XMLHttpRequest()
        new Table(tableId)
        try {
            document.dispatchEvent(
                new CustomEvent('htmx:afterSwap', { detail: { target, xhr } })
            )
            document.dispatchEvent(
                new CustomEvent('htmx:afterSettle', { detail: { target, xhr } })
            )
            await jest.advanceTimersByTimeAsync(1100)
            expect(root.hasAttribute('data-rendering')).toBe(false)
            expect(root.hasAttribute('aria-busy')).toBe(false)
            expect(
                testWindow.maestro!.displayNotification
            ).toHaveBeenCalledWith({
                title: 'Could not finish rendering table',
                description: 'Error: Table layout did not settle',
                type: 'error',
            })
            expect(
                queries.mock.calls.filter(([selector]) => {
                    return selector === '*'
                })
            ).toHaveLength(1)
        } finally {
            jest.useRealTimers()
        }
    })

    // The select lives inside the htmx swap target, so this covers the listener being bound to
    // the surrounding element and still reaching a select that was swapped in.
    test('page size select persists the preference on change', () => {
        clearPageSizeCookie()
        document.body.innerHTML = `<div id="table-${tableId}"><select name="page_size"><option value="50">50</option></select></div>`
        const t = new Table(tableId)

        const select = document.querySelector('select')
        if (!select) {
            throw new Error('page size select was not rendered')
        }
        select.value = '50'
        select.dispatchEvent(new Event('change', { bubbles: true }))

        expect(document.cookie).toContain('maestroTablePageSize=50')
        t.destroy()
    })

    test('column choices survive tags disappearing and returning', () => {
        const storageKey = `table-columns-${tableId}`
        const tagIds = ['tag_domain_switch', 'tag_reason', 'tag_note']

        function loadTable(availableTags: string[]): Table {
            const columns = ['hostname', ...availableTags]
            document.body.innerHTML = `
                <div id="table-${tableId}">
                    <style id="table-col-style-${tableId}"></style>
                    <button id="columns-button-${tableId}"></button>
                    <span id="columns-label-${tableId}"></span>
                    ${columns
                        .map((id) => {
                            return `
                            <nve-grid-column data-col-id="${id}" width="160px" data-col-base-width="160px"></nve-grid-column>
                            <button data-col-toggle="${id}" ${availableTags.includes(id) ? 'data-col-default-hidden' : ''}></button>
                        `
                        })
                        .join('')}
                </div>
            `
            return new Table(tableId)
        }

        function toggleColumn(id: string): void {
            document
                .querySelector<HTMLButtonElement>(`[data-col-toggle="${id}"]`)!
                .click()
        }

        function columnWidth(id: string): string | null {
            return document
                .querySelector(`[data-col-id="${id}"]`)!
                .getAttribute('width')
        }

        const initial = loadTable(tagIds)
        toggleColumn('tag_domain_switch')
        toggleColumn('tag_reason')
        expect(JSON.parse(localStorage.getItem(storageKey)!)).toEqual([
            'tag_note',
        ])
        initial.destroy()

        const withoutTags = loadTable([])
        expect(JSON.parse(localStorage.getItem(storageKey)!)).toEqual([
            'tag_note',
        ])
        expect(
            document.getElementById(`columns-button-${tableId}`)!.dataset
                .hiddenCount
        ).toBe('0')
        expect(
            document.getElementById(`table-col-style-${tableId}`)!.textContent
        ).toBe('')
        toggleColumn('hostname')
        withoutTags.destroy()

        loadTable(tagIds)
        expect(columnWidth('tag_domain_switch')).toBe('160px')
        expect(columnWidth('tag_reason')).toBe('160px')
        expect(columnWidth('tag_note')).toBe('0')
        expect(columnWidth('hostname')).toBe('0')
        expect(
            document.getElementById(`columns-button-${tableId}`)!.dataset
                .hiddenCount
        ).toBe('2')
    })

    test('refresh initializes HTMX behavior on replaced table controls', async () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <div id="table-content-${tableId}"></div>
            </div>
        `
        const table = new Table(tableId)
        testWindow.maestro!.fetch = jest.fn(async () => {
            return {
                ok: true,
                text: async () => '<button hx-get="/?page=2">Next</button>',
            } as Response
        })

        await table.refresh()
        const content = document.getElementById(`table-content-${tableId}`)
        expect(content?.querySelector('[hx-get="/?page=2"]')).not.toBeNull()
        expect(processHTMX).toHaveBeenCalledTimes(1)
        expect(processHTMX).toHaveBeenCalledWith(content)
    })

    test('pagination scrolls the table to the top before requesting another page', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <div data-role="table-pagination">
                    <button hx-get="/table?page=2"><span>Next</span></button>
                </div>
            </div>
        `
        const tableElement = document.getElementById(`table-${tableId}`)!
        let scrollOptions: ScrollIntoViewOptions | undefined
        tableElement.scrollIntoView = function recordScroll(
            options?: boolean | ScrollIntoViewOptions
        ) {
            if (typeof options !== 'boolean') {
                scrollOptions = options
            }
        }
        new Table(tableId)

        document.querySelector<HTMLElement>('button span')!.click()

        expect(scrollOptions).toEqual({ behavior: 'auto', block: 'start' })
    })

    test.each(['pagination', 'page-size', 'filter'])(
        'settled viewport renders reset scrolling for page changes: %s',
        async (sourceType) => {
            jest.useFakeTimers()
            document.body.innerHTML = `
                <div id="table-${tableId}" data-fit-viewport>
                    <div id="table-content-${tableId}"><nve-grid></nve-grid></div>
                    <div ${sourceType === 'pagination' ? 'data-role="table-pagination"' : ''}>
                        ${sourceType === 'page-size' ? '<select name="page_size"></select>' : '<button>Update</button>'}
                    </div>
                </div>
            `
            const target = document.getElementById(`table-content-${tableId}`)!
            const grid = target.querySelector('nve-grid')!
            const scrollTo = jest.fn()
            grid.scrollTo = scrollTo
            const source = document.querySelector('button, select')!
            const xhr = new XMLHttpRequest()
            new Table(tableId)
            try {
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSwap', {
                        detail: { target, xhr },
                    })
                )
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSettle', {
                        detail: { target, xhr, requestConfig: { elt: source } },
                    })
                )
                expect(scrollTo).not.toHaveBeenCalled()
                await jest.advanceTimersByTimeAsync(100)
                if (sourceType !== 'filter') {
                    expect(scrollTo).toHaveBeenCalledWith({
                        top: 0,
                        behavior: 'instant',
                    })
                } else {
                    expect(scrollTo).not.toHaveBeenCalled()
                }
            } finally {
                jest.useRealTimers()
            }
        }
    )
    test('client-rendered column toggle persists in localStorage', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <nve-grid-column data-col-id="name" width="120px" data-col-base-width="120px"></nve-grid-column>
                <nve-grid-column data-col-id="details" width="120px" data-col-base-width="120px"></nve-grid-column>
                <button data-col-toggle="name"><span data-col-check="name"></span></button>
                <button data-col-toggle="details"><span data-col-check="details"></span></button>
            </div>
        `
        new Table(tableId)

        document
            .querySelector<HTMLElement>('[data-col-toggle="details"]')!
            .click()

        expect(localStorage.getItem(`table-columns-${tableId}`)).toBe(
            '["details"]'
        )
        expect(
            document
                .querySelector('nve-grid-column[data-col-id="details"]')
                ?.getAttribute('width')
        ).toBe('0')
    })

    test('keeps hidden IDs for columns absent from the current render', () => {
        localStorage.setItem(`table-columns-${tableId}`, '["details"]')
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <nve-grid-column data-col-id="name" width="120px" data-col-base-width="120px"></nve-grid-column>
            </div>
        `
        const first = new Table(tableId)
        expect(localStorage.getItem(`table-columns-${tableId}`)).toBe(
            '["details"]'
        )

        first.destroy()
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <nve-grid-column data-col-id="details" width="120px" data-col-base-width="120px"></nve-grid-column>
            </div>
        `
        new Table(tableId)
        expect(
            document
                .querySelector('nve-grid-column[data-col-id="details"]')
                ?.getAttribute('width')
        ).toBe('0')
    })

    test('getSelectedRows reflects checkbox change', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <input type="checkbox"
                    data-role="multiselect-checkbox"
                    data-row-id="row-1"
                    data-secondary-id="sec-a" />
            </div>
        `
        const table = new Table(tableId)
        expect(table.getSelectedRows()).toEqual([])

        const cb = document.querySelector<HTMLInputElement>(
            `[data-role="multiselect-checkbox"]`
        )!
        cb.checked = true
        cb.dispatchEvent(new Event('change', { bubbles: true }))

        expect(table.getSelectedRows()).toEqual([
            { id: 'row-1', secondary: 'sec-a', status: '' },
        ])
    })

    test('clearSelections empties stored selection', () => {
        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        const table = new Table(tableId)
        sessionStorage.setItem(
            `table-multiselect-${tableId}`,
            JSON.stringify([{ id: 'x', secondary: '' }])
        )
        table.clearSelections()
        expect(table.getSelectedRows()).toEqual([])
    })

    test('updates bulk action bar rendered outside the table container', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <input type="checkbox"
                    data-role="multiselect-checkbox"
                    data-row-id="row-1"
                    data-secondary-id="sec-a" />
            </div>
            <div id="bulk-actions-wrapper-${tableId}" class="fade-hidden">
                <strong id="selected-count-${tableId}">0</strong>
                <span id="hidden-count-${tableId}"></span>
                <button data-label="Cancel Workflow">Cancel Workflow</button>
            </div>
        `
        new Table(tableId)

        const cb = document.querySelector<HTMLInputElement>(
            `[data-role="multiselect-checkbox"]`
        )!
        cb.checked = true
        cb.dispatchEvent(new Event('change', { bubbles: true }))

        expect(
            document
                .getElementById(`bulk-actions-wrapper-${tableId}`)
                ?.classList.contains('fade-visible')
        ).toBe(true)
        expect(
            document.getElementById(`selected-count-${tableId}`)?.textContent
        ).toBe('1')
        expect(document.querySelector('[data-label]')?.textContent).toBe(
            'Cancel Workflow'
        )
    })

    function deferredRow(id: string): string {
        return `<nve-grid-row>
            <button data-role="subrow-toggle" data-row-id="${id}">Expand</button>
            <nve-grid-cell class="subrow-content">
                <template data-role="subrow-template"><input aria-label="Detail ${id}" value="original"></template>
            </nve-grid-cell>
        </nve-grid-row>`
    }

    function deferredTable(): void {
        document.body.innerHTML = `<div id="table-${tableId}">
            <div id="table-container-${tableId}">
                <input name="toggle_all" class="filter-input" disabled>
                <button data-role="subrow-expand-collapse-all">Expand all</button>
                <div id="table-content-${tableId}">${deferredRow('row-1')}</div>
            </div>
        </div>`
    }

    test.each([false, true])(
        'render settlement waits only for active deferred details (restored=%s)',
        async (restored) => {
            jest.useFakeTimers()
            deferredTable()
            const root = document.getElementById(`table-${tableId}`)!
            root.setAttribute('data-fit-viewport', '')
            const target = document.getElementById(`table-content-${tableId}`)!
            new Table(tableId)
            target.innerHTML = deferredRow('row-1')
            const template = target.querySelector('template')!
            const component = document.createElement('render-detail')
            let finishDetail!: (value: boolean) => void
            Object.defineProperty(component, 'updateComplete', {
                value: new Promise<boolean>((resolve) => {
                    finishDetail = resolve
                }),
            })
            template.content.append(component)
            if (restored) {
                window.history.replaceState(
                    {},
                    '',
                    '/?expand_subrow=%5B%22row-1%22%5D'
                )
            }
            const xhr = new XMLHttpRequest()
            try {
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSwap', {
                        detail: { target, xhr },
                    })
                )
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSettle', {
                        detail: { target, xhr },
                    })
                )
                await jest.advanceTimersByTimeAsync(100)
                expect(root.hasAttribute('data-rendering')).toBe(restored)
                expect(component.isConnected).toBe(restored)
                expect(processHTMX).toHaveBeenCalledTimes(restored ? 1 : 0)
                finishDetail(true)
                await jest.advanceTimersByTimeAsync(100)
                expect(root.hasAttribute('data-rendering')).toBe(false)
                expect(root.hasAttribute('aria-busy')).toBe(false)
            } finally {
                jest.useRealTimers()
            }
        }
    )

    test('deferred details initialize once and retain edited content on reopen', () => {
        deferredTable()
        new Table(tableId)
        const toggle = document.querySelector<HTMLButtonElement>(
            '[data-role="subrow-toggle"]'
        )!
        expect(document.querySelector('[aria-label="Detail row-1"]')).toBeNull()
        expect(processHTMX).not.toHaveBeenCalled()
        toggle.click()
        const input = document.querySelector<HTMLInputElement>(
            '[aria-label="Detail row-1"]'
        )!
        expect(input).not.toBeNull()
        input.value = 'edited'
        expect(processHTMX).toHaveBeenCalledTimes(1)
        expect(processHTMX).toHaveBeenCalledWith(input.parentElement)
        expect(window.location.search).toContain('expand_subrow=')
        expect(
            document.querySelector<HTMLInputElement>(
                'input[name="expand_subrow"]'
            )?.value
        ).toBe('["row-1"]')
        toggle.click()
        expect(input.parentElement?.hasAttribute('data-expanded')).toBe(false)
        toggle.click()
        expect(document.querySelector('[aria-label="Detail row-1"]')).toBe(
            input
        )
        expect(input.value).toBe('edited')
        expect(input.parentElement?.hasAttribute('data-expanded')).toBe(true)
        expect(processHTMX).toHaveBeenCalledTimes(1)
    })

    test.each(['url', 'session', 'all'])(
        'deferred details materialize during %s restoration',
        (source) => {
            deferredTable()
            if (source === 'url') {
                window.history.replaceState(
                    {},
                    '',
                    '/?expand_subrow=%5B%22row-1%22%5D'
                )
            } else {
                sessionStorage.setItem(
                    `table-accordion-${tableId}`,
                    JSON.stringify({
                        isToggleAll: source === 'all',
                        toggledIDs: source === 'all' ? [] : ['row-1'],
                        urlSig: '0|',
                    })
                )
            }
            new Table(tableId)
            const input = document.querySelector<HTMLInputElement>(
                '[aria-label="Detail row-1"]'
            )!
            expect(input).not.toBeNull()
            expect(input.parentElement?.hasAttribute('data-expanded')).toBe(
                true
            )
            expect(processHTMX).toHaveBeenCalledTimes(1)
        }
    )

    test('expand all materializes appended details and preserves a collapsed exception', () => {
        deferredTable()
        new Table(tableId)
        const all = document.querySelector<HTMLButtonElement>(
            '[data-role="subrow-expand-collapse-all"]'
        )!
        all.click()
        document
            .querySelector<HTMLButtonElement>('[data-role="subrow-toggle"]')!
            .click()
        const content = document.getElementById(`table-content-${tableId}`)!
        content.insertAdjacentHTML('beforeend', deferredRow('row-2'))
        document.dispatchEvent(
            new CustomEvent('htmx:afterSettle', { detail: { target: content } })
        )
        expect(
            document
                .querySelector('[aria-label="Detail row-1"]')
                ?.parentElement?.hasAttribute('data-expanded')
        ).toBe(false)
        expect(
            document
                .querySelector('[aria-label="Detail row-2"]')
                ?.parentElement?.hasAttribute('data-expanded')
        ).toBe(true)
        expect(processHTMX).toHaveBeenCalledTimes(2)
        all.click()
        all.click()
        expect(processHTMX).toHaveBeenCalledTimes(2)
    })

    test('expand_subrow in URL on page load overwrites existing accordion session', () => {
        const key = `table-accordion-${tableId}`
        sessionStorage.setItem(
            key,
            JSON.stringify({
                isToggleAll: false,
                toggledIDs: ['old-row'],
                urlSig: '0|old-row',
            })
        )

        const enc = encodeURIComponent(JSON.stringify(['new-row']))
        window.history.replaceState(
            {},
            '',
            `http://localhost/?expand_subrow=${enc}`
        )

        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        new Table(tableId)

        const raw = sessionStorage.getItem(key)
        expect(raw).toBeTruthy()
        const parsed = JSON.parse(raw!) as {
            toggledIDs: string[]
            isToggleAll?: boolean
        }
        expect(parsed.isToggleAll).toBe(false)
        expect(parsed.toggledIDs).toEqual(['new-row'])
    })
})

describe('backend table preferences', () => {
    const tableId = 'backend-table'
    const originalMaestro = window.maestro
    let requests: { url: string; init: RequestInit }[]
    let notifications: unknown[]

    function renderTable(
        options: {
            selected?: string[]
            preferences?: string
            revision?: number
            preferenceExists?: boolean
            resizable?: boolean
            fitWidth?: boolean
            extraColumns?: string[]
        } = {}
    ): void {
        document.body.innerHTML = `
            <div id="table-${tableId}" data-server-rendered-columns
                data-table-name="history" data-preference-revision="${options.revision ?? 0}"
                data-preference-columns='${options.preferences ?? '{}'}'
                ${options.preferenceExists ? 'data-preference-exists' : ''}
                ${options.resizable ? 'data-resizable-columns' : ''}
                ${options.fitWidth ? 'data-fit-width' : ''}>
                <div id="table-content-${tableId}">
                <input data-role="rendered-columns" value='${JSON.stringify(options.selected ?? ['name', 'status'])}'
                    data-preference-columns='${options.preferences ?? '{}'}' data-preference-revision="${options.revision ?? 0}">
                <nve-grid-column data-col-id="name" width="120px" data-col-base-width="120px"></nve-grid-column>
                <nve-grid-column data-col-id="status" width="140px" data-col-base-width="140px"></nve-grid-column>
                ${(options.extraColumns ?? [])
                    .map((id) => {
                        return `<nve-grid-column data-col-id="${id}" width="120px" data-col-base-width="120px"></nve-grid-column>`
                    })
                    .join('')}
                </div>
                <button data-col-toggle="name"><span data-col-check="name"></span></button>
                <button data-col-toggle="status"><span data-col-check="status"></span></button>
                <button data-col-toggle="details" data-col-default-hidden><span data-col-check="details"></span></button>
                <button data-role="reset-column-widths">Reset</button>
            </div>
        `
    }

    function mockInfiniteScrollObserver() {
        const originalObserver = window.IntersectionObserver
        let intersect: IntersectionObserverCallback
        const observe = jest.fn()
        window.IntersectionObserver = jest.fn(function mockObserver(
            callback: IntersectionObserverCallback
        ) {
            intersect = callback
            return {
                observe,
                disconnect: jest.fn(),
                unobserve: jest.fn(),
                takeRecords: function takeRecords() {
                    return []
                },
                root: null,
                rootMargin: '0px',
                thresholds: [0],
            }
        })
        return {
            observe,
            intersect: function intersectSentinel() {
                intersect(
                    [{ isIntersecting: true }] as IntersectionObserverEntry[],
                    {} as IntersectionObserver
                )
            },
            restore: function restoreObserver() {
                window.IntersectionObserver = originalObserver
            },
        }
    }

    beforeEach(() => {
        jest.useFakeTimers()
        localStorage.clear()
        requests = []
        notifications = []
        window.maestro = {
            ...originalMaestro,
            fetch: async function mockFetch(input, init) {
                requests.push({
                    url:
                        typeof input === 'string'
                            ? input
                            : input instanceof URL
                              ? input.href
                              : input.url,
                    init: init ?? {},
                })
                return { ok: true, status: 200 } as Response
            },
            displayNotification: function mockNotification(options) {
                notifications.push(options)
            },
            refreshSharedTooltips:
                jest.fn<typeof window.maestro.refreshSharedTooltips>(),
        }
    })

    afterEach(() => {
        try {
            Table.get(tableId).destroy()
        } catch {
            // not constructed or already destroyed
        }
        window.maestro = originalMaestro
        jest.useRealTimers()
        document.body.innerHTML = ''
    })

    test('coalesces rapid visibility changes into one saved snapshot and refresh', async () => {
        renderTable({ preferenceExists: true })
        new Table(tableId)
        const input = document.querySelector<HTMLInputElement>(
            '[data-role="rendered-columns"]'
        )!
        let refreshes = 0
        input.addEventListener('columns-change', () => {
            refreshes++
        })

        document.querySelector<HTMLElement>('[data-col-toggle="name"]')!.click()
        document
            .querySelector<HTMLElement>('[data-col-toggle="details"]')!
            .click()
        expect(requests).toHaveLength(0)
        expect(JSON.parse(input.value)).toEqual(['name', 'status'])
        expect(input.hasAttribute('name')).toBe(false)

        await jest.advanceTimersByTimeAsync(400)
        expect(requests).toHaveLength(1)
        expect(requests[0].url).toBe('/api/v1/preferences/table/history')
        expect(JSON.parse(requests[0].init.body as string)).toEqual({
            formatVersion: 1,
            columns: { name: { visible: false }, details: { visible: true } },
        })
        expect(refreshes).toBe(1)
        expect(notifications).toHaveLength(0)
    })

    test('rejects reads from before a save even after a matching response settles', async () => {
        renderTable({ preferenceExists: true })
        new Table(tableId)
        const content = document.getElementById(`table-content-${tableId}`)!
        function startRequest(): XMLHttpRequest {
            const xhr = { status: 200 } as XMLHttpRequest
            document.dispatchEvent(
                new CustomEvent('htmx:beforeRequest', {
                    detail: { target: content, xhr },
                })
            )
            return xhr
        }
        function finishRequest(
            xhr: XMLHttpRequest,
            selected: string[],
            preferences: string,
            revision = 1
        ): boolean {
            const event = new CustomEvent('htmx:beforeSwap', {
                cancelable: true,
                detail: { target: content, xhr },
            })
            if (!document.dispatchEvent(event)) return false
            content.innerHTML = `<input data-role="rendered-columns" value='${JSON.stringify(selected)}'
                data-preference-columns='${preferences}' data-preference-revision="${revision}" data-preference-exists>`
            document.dispatchEvent(
                new CustomEvent('htmx:afterSettle', {
                    detail: { target: content, xhr },
                })
            )
            return true
        }
        const oldBeforeRefresh = startRequest()
        const oldAfterRefresh = startRequest()
        document.querySelector<HTMLElement>('[data-col-toggle="name"]')!.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(finishRequest(oldBeforeRefresh, ['name', 'status'], '{}')).toBe(
            false
        )
        expect(
            finishRequest(
                startRequest(),
                ['status'],
                '{"name":{"visible":false}}'
            )
        ).toBe(true)
        await jest.advanceTimersByTimeAsync(11_000)
        expect(finishRequest(oldAfterRefresh, ['name', 'status'], '{}')).toBe(
            false
        )
        expect(content.querySelector('input')!.value).toBe('["status"]')

        document
            .querySelector<HTMLElement>('[data-col-toggle="details"]')!
            .click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[1].init.body as string).columns).toEqual({
            name: { visible: false },
            details: { visible: true },
        })
        // A new request can still adopt changes made in another tab.
        expect(finishRequest(startRequest(), ['name', 'status'], '{}', 3)).toBe(
            true
        )
        document
            .querySelector<HTMLElement>('[data-col-toggle="status"]')!
            .click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[2].init.body as string).columns).toEqual({
            status: { visible: false },
        })
    })

    test('restoring a column invalidates the pending refresh from hiding it', async () => {
        renderTable({ preferenceExists: true })
        new Table(tableId)
        const content = document.getElementById(`table-content-${tableId}`)!
        const toggle = document.querySelector<HTMLElement>(
            '[data-col-toggle="name"]'
        )!
        const xhr = { status: 200 } as XMLHttpRequest
        content.addEventListener('columns-change', () => {
            document.dispatchEvent(
                new CustomEvent('htmx:beforeRequest', {
                    detail: { target: content, xhr },
                })
            )
        })

        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({
            name: { visible: false },
        })

        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[1].init.body as string).columns).toEqual({})
        const staleResponse = new CustomEvent('htmx:beforeSwap', {
            cancelable: true,
            detail: { target: content, xhr },
        })
        expect(document.dispatchEvent(staleResponse)).toBe(false)
        expect(
            content.querySelector('nve-grid-column[data-col-id="name"]')
        ).not.toBeNull()
        expect(toggle.hasAttribute('selected')).toBe(true)
    })

    test('comma-containing column IDs remain selected and can be hidden', async () => {
        renderTable({ preferenceExists: true })
        const input = document.querySelector<HTMLInputElement>(
            '[data-role="rendered-columns"]'
        )!
        input.value = JSON.stringify(['bandwidth,latency', 'status'])
        const toggle = document.querySelector<HTMLElement>(
            '[data-col-toggle="name"]'
        )!
        toggle.dataset.colToggle = 'bandwidth,latency'
        document.querySelector<HTMLElement>(
            'nve-grid-column[data-col-id="name"]'
        )!.dataset.colId = 'bandwidth,latency'
        new Table(tableId)
        expect(toggle.hasAttribute('selected')).toBe(true)
        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({
            'bandwidth,latency': { visible: false },
        })
        expect(toggle.hasAttribute('selected')).toBe(false)
    })

    test('restoration saved between swap and settle refreshes the missing column', async () => {
        renderTable({ preferenceExists: true })
        const content = document.getElementById(`table-content-${tableId}`)!
        const toggle = document.querySelector<HTMLElement>(
            '[data-col-toggle="name"]'
        )!
        const reads: XMLHttpRequest[] = []
        content.addEventListener('columns-change', () => {
            const xhr = { status: 200 } as XMLHttpRequest
            reads.push(xhr)
            document.dispatchEvent(
                new CustomEvent('htmx:beforeRequest', {
                    detail: { target: content, xhr },
                })
            )
        })
        const saveFetch = window.maestro.fetch
        let finishRestore: (response: Response) => void
        window.maestro.fetch = function deferRestoration(input, init) {
            const response = saveFetch(input, init)
            if (requests.length === 1) return response
            return new Promise<Response>((resolve) => {
                finishRestore = resolve
            })
        }
        new Table(tableId)
        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(reads).toHaveLength(1)
        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(requests).toHaveLength(2)
        const hideXHR = reads[0]
        expect(
            document.dispatchEvent(
                new CustomEvent('htmx:beforeSwap', {
                    cancelable: true,
                    detail: { xhr: hideXHR },
                })
            )
        ).toBe(true)
        content.innerHTML = `<input data-role="rendered-columns" value='["status"]'
            data-preference-columns='{"name":{"visible":false}}' data-preference-revision="1" data-preference-exists>
            <nve-grid-column data-col-id="status"></nve-grid-column>`
        document.dispatchEvent(
            new CustomEvent('htmx:afterSwap', {
                detail: { target: content, xhr: hideXHR },
            })
        )
        document.dispatchEvent(
            new CustomEvent('htmx:afterRequest', { detail: { xhr: hideXHR } })
        )
        finishRestore!({ ok: true, status: 204 } as Response)
        await jest.advanceTimersByTimeAsync(0)
        document.dispatchEvent(
            new CustomEvent('htmx:afterSettle', {
                detail: { target: content, xhr: hideXHR },
            })
        )
        expect(JSON.parse(requests[1].init.body as string).columns).toEqual({})
        expect(toggle.hasAttribute('selected')).toBe(true)
        expect(reads).toHaveLength(2)
        expect(
            document.dispatchEvent(
                new CustomEvent('htmx:beforeSwap', {
                    cancelable: true,
                    detail: { xhr: reads[1] },
                })
            )
        ).toBe(true)
        content.innerHTML = `<input data-role="rendered-columns" value='["name","status"]'
            data-preference-columns='{}' data-preference-revision="2" data-preference-exists>
            <nve-grid-column data-col-id="name"></nve-grid-column><nve-grid-column data-col-id="status"></nve-grid-column>`
        document.dispatchEvent(
            new CustomEvent('htmx:afterSwap', {
                detail: { target: content, xhr: reads[1] },
            })
        )
        document.dispatchEvent(
            new CustomEvent('htmx:afterSettle', {
                detail: { target: content, xhr: reads[1] },
            })
        )
        expect(
            content.querySelector('nve-grid-column[data-col-id="name"]')
        ).not.toBeNull()
        expect(reads).toHaveLength(2)
    })

    test('manual refresh ignores an older response after a newer refresh renders', async () => {
        renderTable({ preferenceExists: true })
        const table = new Table(tableId)
        const originalHtmx = window.htmx
        window.htmx = { ...originalHtmx, process: jest.fn() }
        const pending: ((response: Response) => void)[] = []
        window.maestro.fetch = function deferredRefresh() {
            return new Promise<Response>((resolve) => {
                pending.push(resolve)
            })
        }
        function response(selected: string[], preferences: string): Response {
            return {
                ok: true,
                text: async function responseText() {
                    return `<input data-role="rendered-columns" value='${JSON.stringify(selected)}'
                    data-preference-columns='${preferences}' data-preference-exists>`
                },
            } as Response
        }
        try {
            const old = table.refresh()
            const latest = table.refresh()
            pending[1](response(['status'], '{"name":{"visible":false}}'))
            await latest
            pending[0](response(['name', 'status'], '{}'))
            await old
            expect(
                document.querySelector<HTMLInputElement>(
                    '[data-role="rendered-columns"]'
                )!.value
            ).toBe('["status"]')
            expect(window.htmx.process).toHaveBeenCalledTimes(1)
        } finally {
            window.htmx = originalHtmx
        }
    })

    test('discards infinite-scroll rows from before a save and resumes loading', async () => {
        renderTable({ preferenceExists: true })
        const content = document.getElementById(`table-content-${tableId}`)!
        content.insertAdjacentHTML(
            'beforeend',
            '<div data-infinite-scroll-sentinel data-next-url="/next-page"></div>'
        )
        const observer = mockInfiniteScrollObserver()
        let resolvePage: (response: Response) => void
        const saveFetch = window.maestro.fetch
        window.maestro.fetch = function fetchPageOrSave(input, init) {
            if (init?.method === 'PUT') return saveFetch(input, init)
            return new Promise<Response>((resolve) => {
                resolvePage = resolve
            })
        }
        function rowResponse(label: string): Response {
            return {
                ok: true,
                text: async function rowHTML() {
                    return `<nve-grid-row data-row-index="1">${label}</nve-grid-row>
                        <div id="infinite-scroll-sentinel-${tableId}" data-infinite-scroll-sentinel
                            data-next-url="/next-page" data-rendered-columns='["name","status"]' hx-swap-oob="true"></div>`
                },
            } as Response
        }
        try {
            new Table(tableId)
            observer.intersect()
            document
                .querySelector<HTMLElement>('[data-col-toggle="name"]')!
                .click()
            await jest.advanceTimersByTimeAsync(400)
            resolvePage!(rowResponse('stale row'))
            await jest.advanceTimersByTimeAsync(0)
            expect(content.textContent).not.toContain('stale row')
            expect(observer.observe).toHaveBeenCalledTimes(2)

            observer.intersect()
            resolvePage!(rowResponse('current row'))
            await jest.advanceTimersByTimeAsync(0)
            expect(content.textContent).toContain('current row')
            document
                .querySelector<HTMLElement>('[data-col-toggle="details"]')!
                .click()
            await jest.advanceTimersByTimeAsync(400)
            expect(JSON.parse(requests[1].init.body as string).columns).toEqual(
                {
                    name: { visible: false },
                    details: { visible: true },
                }
            )
        } finally {
            Table.get(tableId).destroy()
            observer.restore()
        }
    })

    test.each([
        { columns: ['status'] },
        { columns: ['status', 'name'] },
        { columns: [] },
        { columns: ['bandwidth,latency'] },
        { columns: ['name,status'] },
    ])(
        'reloads through the column control when appended columns change to %j',
        async ({ columns }) => {
            renderTable({ preferenceExists: true })
            const content = document.getElementById(`table-content-${tableId}`)!
            content.insertAdjacentHTML(
                'beforeend',
                `
                <nve-grid-row data-row-index="0">original row</nve-grid-row>
                <div data-infinite-scroll-sentinel data-next-url="/next-page"></div>`
            )
            const observer = mockInfiniteScrollObserver()
            const input = content.querySelector<HTMLInputElement>(
                '[data-role="rendered-columns"]'
            )!
            const reload = jest.fn()
            input.addEventListener('columns-change', reload)
            const fetched: string[] = []
            window.maestro.fetch = async function changedLayout(url) {
                fetched.push(
                    typeof url === 'string'
                        ? url
                        : url instanceof URL
                          ? url.href
                          : url.url
                )
                return {
                    ok: true,
                    text: async function responseHTML() {
                        return `<nve-grid-row data-row-index="1">appended row</nve-grid-row>
                            <div id="infinite-scroll-sentinel-${tableId}" data-infinite-scroll-sentinel
                                data-rendered-columns='${JSON.stringify(columns)}' hx-swap-oob="true"></div>`
                    },
                } as Response
            }
            try {
                new Table(tableId)
                observer.intersect()
                await jest.advanceTimersByTimeAsync(0)
                expect(fetched).toEqual(['/next-page?row_offset=1'])
                expect(reload).toHaveBeenCalledTimes(1)
                expect(content.textContent).not.toContain('appended row')
                expect(content.textContent).toContain('original row')

                // Complete the column control's normal HTMX replacement, then
                // verify the new layout can continue loading subsequent pages.
                const xhr = { status: 200 }
                document.dispatchEvent(
                    new CustomEvent('htmx:beforeRequest', {
                        detail: { target: content, xhr },
                    })
                )
                document.dispatchEvent(
                    new CustomEvent('htmx:beforeSwap', {
                        detail: { xhr },
                        cancelable: true,
                    })
                )
                input.value = JSON.stringify(columns)
                input.dataset.preferenceRevision = '1'
                content.querySelector('nve-grid-row')!.textContent =
                    'replacement row'
                document.dispatchEvent(
                    new CustomEvent('htmx:afterRequest', { detail: { xhr } })
                )
                document.dispatchEvent(
                    new CustomEvent('htmx:afterSettle', {
                        detail: { target: content, xhr },
                    })
                )
                observer.intersect()
                await jest.advanceTimersByTimeAsync(0)
                expect(content.textContent).toContain('replacement row')
                expect(content.textContent).toContain('appended row')
                expect(reload).toHaveBeenCalledTimes(1)
            } finally {
                Table.get(tableId).destroy()
                observer.restore()
            }
        }
    )

    test.each([true, false])(
        'append recovery yields to navigation already pending: %s',
        async (startNavigationFirst) => {
            renderTable({ preferenceExists: true })
            const content = document.getElementById(`table-content-${tableId}`)!
            content.insertAdjacentHTML(
                'beforeend',
                '<div data-infinite-scroll-sentinel data-next-url="/next-page"></div>'
            )
            const observer = mockInfiniteScrollObserver()
            const reload = jest.fn()
            content.addEventListener('columns-change', reload)
            let resolvePage: (response: Response) => void
            const fetchPage = jest.fn(function deferredPage() {
                return new Promise<Response>((resolve) => {
                    resolvePage = resolve
                })
            })
            window.maestro.fetch = fetchPage
            const xhr = { status: 200 }
            function startNavigation(): void {
                document.dispatchEvent(
                    new CustomEvent('htmx:beforeRequest', {
                        detail: { target: content, xhr },
                    })
                )
            }
            try {
                new Table(tableId)
                if (startNavigationFirst) startNavigation()
                observer.intersect()
                if (startNavigationFirst) {
                    expect(fetchPage).not.toHaveBeenCalled()
                } else {
                    startNavigation()
                    resolvePage!({
                        ok: true,
                        text: async function incompatibleHTML() {
                            return `<div id="infinite-scroll-sentinel-${tableId}" data-rendered-columns='["status"]' hx-swap-oob="true"></div>`
                        },
                    } as Response)
                    await jest.advanceTimersByTimeAsync(0)
                }
                expect(reload).not.toHaveBeenCalled()
                const swap = new CustomEvent('htmx:beforeSwap', {
                    detail: { xhr },
                    cancelable: true,
                })
                document.dispatchEvent(swap)
                expect(swap.defaultPrevented).toBe(false)
                document.dispatchEvent(
                    new CustomEvent('htmx:afterRequest', { detail: { xhr } })
                )
                observer.intersect()
                expect(fetchPage).toHaveBeenCalledTimes(
                    startNavigationFirst ? 1 : 2
                )
                resolvePage!({
                    ok: false,
                    text: async function emptyHTML() {
                        return ''
                    },
                } as Response)
                await jest.advanceTimersByTimeAsync(0)
            } finally {
                Table.get(tableId).destroy()
                observer.restore()
            }
        }
    )

    test.each([0, 500])(
        'pagination resumes after navigation ends with status %s',
        async (status) => {
            renderTable({ preferenceExists: true })
            const content = document.getElementById(`table-content-${tableId}`)!
            content.insertAdjacentHTML(
                'beforeend',
                '<div data-infinite-scroll-sentinel data-next-url="/next-page"></div>'
            )
            const observer = mockInfiniteScrollObserver()
            const fetchPage = jest.fn(async function failedPage() {
                return {
                    ok: false,
                    text: async function emptyHTML() {
                        return ''
                    },
                } as Response
            })
            window.maestro.fetch = fetchPage
            try {
                new Table(tableId)
                const xhr = { status }
                document.dispatchEvent(
                    new CustomEvent('htmx:beforeRequest', {
                        detail: { target: content, xhr },
                    })
                )
                observer.intersect()
                expect(fetchPage).not.toHaveBeenCalled()
                document.dispatchEvent(
                    new CustomEvent('htmx:afterRequest', { detail: { xhr } })
                )
                expect(observer.observe).toHaveBeenCalledTimes(2)
                observer.intersect()
                await jest.advanceTimersByTimeAsync(0)
                expect(fetchPage).toHaveBeenCalledTimes(1)
            } finally {
                Table.get(tableId).destroy()
                observer.restore()
            }
        }
    )

    test.each([200, 409])(
        'page exit sends the newest snapshot before an older save returns %s',
        async (olderStatus) => {
            let resolveFirst: ((response: Response) => void) | undefined
            window.maestro.fetch = async function deferredFetch(input, init) {
                requests.push({
                    url:
                        typeof input === 'string'
                            ? input
                            : input instanceof URL
                              ? input.href
                              : input.url,
                    init: init ?? {},
                })
                if (requests.length === 1) {
                    return new Promise<Response>((resolve) => {
                        resolveFirst = resolve
                    })
                }
                return { ok: true, status: 200 } as Response
            }
            renderTable({ preferenceExists: true })
            new Table(tableId)
            const input = document.querySelector<HTMLInputElement>(
                '[data-role="rendered-columns"]'
            )!
            let refreshes = 0
            input.addEventListener('columns-change', () => {
                refreshes++
            })

            document
                .querySelector<HTMLElement>('[data-col-toggle="name"]')!
                .click()
            await jest.advanceTimersByTimeAsync(400)
            expect(requests).toHaveLength(1)

            document
                .querySelector<HTMLElement>('[data-col-toggle="status"]')!
                .click()
            window.dispatchEvent(new Event('pagehide'))
            expect(requests).toHaveLength(2)
            expect(requests[0].init.headers).toHaveProperty(
                'X-Preference-Revision',
                '1'
            )
            expect(requests[1].init.headers).toHaveProperty(
                'X-Preference-Revision',
                '2'
            )
            expect(requests[1].init.keepalive).toBe(true)
            window.dispatchEvent(new Event('pagehide'))
            expect(requests).toHaveLength(2)
            await jest.advanceTimersByTimeAsync(0)
            resolveFirst!({
                ok: olderStatus === 200,
                status: olderStatus,
            } as Response)
            await jest.advanceTimersByTimeAsync(0)

            expect(requests).toHaveLength(2)
            expect(JSON.parse(requests[1].init.body as string).columns).toEqual(
                {
                    name: { visible: false },
                    status: { visible: false },
                }
            )
            expect(refreshes).toBe(1)
        }
    )

    test.each(['pagehide', 'visibilitychange'])(
        '%s flushes the pending save without waiting for the debounce',
        async (eventName) => {
            renderTable({ preferenceExists: true })
            new Table(tableId)
            document
                .querySelector<HTMLElement>('[data-col-toggle="name"]')!
                .click()
            await jest.advanceTimersByTimeAsync(100)
            expect(requests).toHaveLength(0)

            const visibility = jest.spyOn(document, 'visibilityState', 'get')
            try {
                visibility.mockReturnValue('visible')
                document.dispatchEvent(new Event('visibilitychange'))
                expect(requests).toHaveLength(0)

                visibility.mockReturnValue('hidden')
                const target = eventName === 'pagehide' ? window : document
                target.dispatchEvent(new Event(eventName))
                expect(requests).toHaveLength(1)
                expect(requests[0].init.keepalive).toBe(true)
                expect(
                    JSON.parse(requests[0].init.body as string).columns
                ).toEqual({
                    name: { visible: false },
                })
                await jest.advanceTimersByTimeAsync(400)
                expect(requests).toHaveLength(1)
            } finally {
                visibility.mockRestore()
            }
        }
    )

    test('page exit can retry a failed newest snapshot while an older save is pending', async () => {
        let resolveFirst: ((response: Response) => void) | undefined
        window.maestro.fetch = function retryingExitSave(input, init) {
            requests.push({
                url:
                    typeof input === 'string'
                        ? input
                        : input instanceof URL
                          ? input.href
                          : input.url,
                init: init ?? {},
            })
            if (requests.length === 1)
                return new Promise<Response>((resolve) => {
                    resolveFirst = resolve
                })
            const failed = requests.length === 2
            return Promise.resolve({
                ok: !failed,
                status: failed ? 500 : 204,
            } as Response)
        }
        renderTable({ preferenceExists: true })
        new Table(tableId)
        const toggle = document.querySelector<HTMLElement>(
            '[data-col-toggle="name"]'
        )!
        toggle.click()
        await jest.advanceTimersByTimeAsync(400)
        // Returning to the original defaults still needs a write: the first
        // request can persist its override after the page has gone away.
        toggle.click()
        window.dispatchEvent(new Event('pagehide'))
        await jest.advanceTimersByTimeAsync(0)
        expect(notifications).toHaveLength(1)
        window.dispatchEvent(new Event('pagehide'))
        expect(requests).toHaveLength(3)
        expect(requests[2].init.headers).toHaveProperty(
            'X-Preference-Revision',
            '3'
        )
        expect(JSON.parse(requests[2].init.body as string).columns).toEqual({})
        await jest.advanceTimersByTimeAsync(0)
        resolveFirst!({ ok: true, status: 200 } as Response)
        await jest.advanceTimersByTimeAsync(0)
        expect(requests).toHaveLength(3)
        expect(
            document.getElementById(`table-${tableId}`)!.dataset
                .preferenceColumns
        ).toBe('{}')
    })

    test('a stale tab retries its current selection using the stored revision', async () => {
        renderTable({ preferenceExists: true, revision: 4 })
        new Table(tableId)
        window.maestro.fetch = async function conflictingSave(input, init) {
            requests.push({
                url:
                    typeof input === 'string'
                        ? input
                        : input instanceof URL
                          ? input.href
                          : input.url,
                init: init ?? {},
            })
            if (requests.length === 1)
                return { ok: false, status: 409 } as Response
            if (requests.length === 2)
                return {
                    ok: true,
                    status: 200,
                    headers: {
                        get: function getRevision() {
                            return '8'
                        },
                    },
                } as unknown as Response
            return { ok: true, status: 204 } as Response
        }
        document.querySelector<HTMLElement>('[data-col-toggle="name"]')!.click()
        await jest.advanceTimersByTimeAsync(400)
        expect(requests).toHaveLength(3)
        expect(requests[0].init.headers).toHaveProperty(
            'X-Preference-Revision',
            '5'
        )
        expect(requests[2].init.headers).toHaveProperty(
            'X-Preference-Revision',
            '9'
        )
        expect(requests[2].init.body).toBe(requests[0].init.body)
    })

    test('width saves preserve pending pagination without restoring stale preferences', async () => {
        renderTable({
            preferenceExists: true,
            resizable: true,
            preferences: '{"name":{"widthPx":300}}',
        })
        new Table(tableId)
        const content = document.getElementById(`table-content-${tableId}`)!
        const xhr = { status: 200 } as XMLHttpRequest
        document.dispatchEvent(
            new CustomEvent('htmx:beforeRequest', {
                detail: { target: content, xhr },
            })
        )
        document
            .querySelector<HTMLElement>('[data-role="reset-column-widths"]')!
            .click()
        await jest.advanceTimersByTimeAsync(400)
        const response = new CustomEvent('htmx:beforeSwap', {
            cancelable: true,
            detail: { target: content, xhr },
        })
        expect(document.dispatchEvent(response)).toBe(true)
        content.innerHTML = `<input data-role="rendered-columns" value='["name","status"]' data-preference-columns='{"name":{"widthPx":300}}' data-preference-revision="0">
            <nve-grid-column data-col-id="name" width="300px" data-col-base-width="120px"></nve-grid-column>`
        document.dispatchEvent(
            new CustomEvent('htmx:afterSettle', {
                detail: { target: content, xhr },
            })
        )
        expect(
            content.querySelector('nve-grid-column')!.getAttribute('width')
        ).toBe('120px')
        document
            .querySelector<HTMLElement>('[data-col-toggle="status"]')!
            .click()
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[1].init.body as string).columns).toEqual({
            status: { visible: false },
        })
    })

    test('automatic fill preserves widths loaded from backend preferences', () => {
        renderTable({
            preferenceExists: true,
            resizable: true,
            preferences: '{"status":{"widthPx":300}}',
        })
        const viewport = document.createElement('nve-card-content')
        Object.defineProperty(viewport, 'clientWidth', { value: 800 })
        document.getElementById(`table-${tableId}`)!.appendChild(viewport)

        new Table(tableId)

        expect(
            document
                .querySelector('nve-grid-column[data-col-id="status"]')
                ?.getAttribute('width')
        ).toBe('300px')
    })

    // Renders a fit-width table whose columns have saved widths and a 100px
    // minimum. jsdom has no layout, so widths come from the width attributes.
    function prepareFitWidthTable(
        available: number,
        widths: Record<string, number> = { name: 300, status: 300 }
    ): { columns: HTMLElement[]; setAvailable: (width: number) => void } {
        const ids = Object.keys(widths)
        renderTable({
            preferenceExists: true,
            resizable: true,
            fitWidth: true,
            selected: ids,
            extraColumns: ids.slice(2),
            preferences: JSON.stringify(
                Object.fromEntries(
                    ids.map((id) => {
                        return [id, { widthPx: widths[id] }]
                    })
                )
            ),
        })
        let viewportWidth = available
        const viewport = document.createElement('nve-card-content')
        Object.defineProperty(viewport, 'clientWidth', {
            get: function viewportClientWidth() {
                return viewportWidth
            },
        })
        document.getElementById(`table-${tableId}`)!.appendChild(viewport)
        const columns = Array.from(
            document.querySelectorAll<HTMLElement>('nve-grid-column')
        )
        for (const col of columns) {
            col.style.minWidth = '100px'
            col.getBoundingClientRect = function columnBounds() {
                return {
                    width: parseFloat(col.getAttribute('width')!),
                } as DOMRect
            }
        }
        return {
            columns,
            setAvailable: function setAvailable(width: number) {
                viewportWidth = width
            },
        }
    }

    function columnWidths(columns: HTMLElement[]): number[] {
        return columns.map((col) => {
            return parseFloat(col.getAttribute('width')!)
        })
    }

    function addResizeHandle(col: HTMLElement): HTMLElement {
        const handle = document.createElement('span')
        handle.setAttribute('data-col-resize-handle', '')
        handle.setPointerCapture = jest.fn()
        col.appendChild(handle)
        return handle
    }

    async function dragHandle(handle: HTMLElement, x: number): Promise<void> {
        handle.dispatchEvent(
            new MouseEvent('pointerdown', { bubbles: true, clientX: 0 })
        )
        handle.dispatchEvent(new MouseEvent('pointermove', { clientX: x }))
        handle.dispatchEvent(new MouseEvent('pointerup'))
        await jest.advanceTimersByTimeAsync(0)
    }

    test.each([
        { available: 400, reserved: 0, hidden: false, expected: [200, 200] },
        { available: 440, reserved: 40, hidden: false, expected: [200, 200] },
        { available: 150, reserved: 0, hidden: false, expected: [100, 100] },
        { available: 400, reserved: 0, hidden: true, expected: [400, 0] },
    ])(
        'fits saved widths with $available pixels, $reserved reserved and hidden=$hidden',
        ({ available, reserved, hidden, expected }) => {
            const { columns } = prepareFitWidthTable(available)
            if (reserved) {
                document
                    .getElementById(`table-content-${tableId}`)!
                    .insertAdjacentHTML(
                        'beforeend',
                        `<nve-grid-column data-col-id="_row_actions" width="${reserved}px"></nve-grid-column>`
                    )
            }
            if (hidden) columns[1].setAttribute('width', '0px')

            new Table(tableId)

            expect(columnWidths(columns)).toEqual(expected)
            // The last visible column ends at the container edge, so its
            // handle is not a divider.
            expect(columns[0].hasAttribute('data-col-resize-disabled')).toBe(
                hidden
            )
            expect(columns[1].hasAttribute('data-col-resize-disabled')).toBe(
                !hidden
            )
        }
    )

    test('a divider drag starts from the widths at pointer down', () => {
        const { columns } = prepareFitWidthTable(600, {
            name: 200,
            status: 200,
            owner: 200,
        })
        const handle = addResizeHandle(columns[0])
        new Table(tableId)

        handle.dispatchEvent(
            new MouseEvent('pointerdown', { bubbles: true, clientX: 0 })
        )
        const move = function moveTo(x: number): number[] {
            handle.dispatchEvent(new MouseEvent('pointermove', { clientX: x }))
            return columnWidths(columns)
        }
        expect(move(50)).toEqual([250, 150, 200])
        expect(move(-50)).toEqual([150, 250, 200])
        expect(move(0)).toEqual([200, 200, 200])
        handle.dispatchEvent(new MouseEvent('pointerup'))
    })

    test.each([
        { divider: 0, delta: 150, expected: [350, 100, 150] },
        { divider: 1, delta: -150, expected: [150, 100, 350] },
        { divider: 0, delta: -150, expected: [100, 300, 200] },
        { divider: 1, delta: 400, expected: [200, 300, 100] },
    ])(
        'divider $divider moved by $delta grows the column behind it and shrinks the columns ahead, nearest first',
        async ({ divider, delta, expected }) => {
            const { columns } = prepareFitWidthTable(600, {
                name: 200,
                status: 200,
                owner: 200,
            })
            const handle = addResizeHandle(columns[divider])
            new Table(tableId)

            await dragHandle(handle, delta)

            expect(columnWidths(columns)).toEqual(expected)
        }
    )

    test('the last column has no divider to drag', async () => {
        const { columns } = prepareFitWidthTable(600, {
            name: 200,
            status: 200,
            owner: 200,
        })
        const handle = addResizeHandle(columns[2])
        new Table(tableId)

        await dragHandle(handle, -80)

        expect(columnWidths(columns)).toEqual([200, 200, 200])
        expect(handle.classList.contains('dragging')).toBe(false)
        expect(requests).toHaveLength(0)
    })

    test('dragged widths are restored after a reload', async () => {
        const widths = { name: 200, status: 200, owner: 200 }
        const { columns } = prepareFitWidthTable(600, widths)
        const handle = addResizeHandle(columns[0])
        new Table(tableId)
        await dragHandle(handle, 80)
        const saved = JSON.parse(
            requests[requests.length - 1].init.body as string
        ).columns
        expect(saved).toEqual({
            name: { widthPx: 280 },
            status: { widthPx: 120 },
            owner: { widthPx: 200 },
        })

        const reloaded = prepareFitWidthTable(600, {
            name: saved.name.widthPx,
            status: saved.status.widthPx,
            owner: saved.owner.widthPx,
        })
        new Table(tableId)

        expect(columnWidths(reloaded.columns)).toEqual([280, 120, 200])
    })

    test('fitted widths follow viewport changes and reset', async () => {
        const originalObserver = window.ResizeObserver
        const resizeCallbacks: ResizeObserverCallback[] = []
        window.ResizeObserver = jest.fn(function mockResizeObserver(
            callback: ResizeObserverCallback
        ) {
            resizeCallbacks.push(callback)
            return {
                observe: jest.fn(),
                unobserve: jest.fn(),
                disconnect: jest.fn(),
            }
        })
        const whenDefined = jest
            .spyOn(customElements, 'whenDefined')
            .mockResolvedValue(HTMLElement)
        try {
            const { columns, setAvailable } = prepareFitWidthTable(600, {
                name: 200,
                status: 200,
                owner: 200,
            })
            const container = document.createElement('div')
            container.id = `table-container-${tableId}`
            const grid = document.createElement('nve-grid')
            grid.attachShadow({ mode: 'open' }).innerHTML =
                '<div part="_scrollbox"></div>'
            container.appendChild(grid)
            document.getElementById(`table-${tableId}`)!.appendChild(container)
            new Table(tableId)
            await jest.advanceTimersByTimeAsync(0)
            expect(resizeCallbacks).toHaveLength(1)

            const resizeTo = async function resizeTo(width: number) {
                setAvailable(width)
                resizeCallbacks[0]([], {} as ResizeObserver)
                await jest.advanceTimersByTimeAsync(50)
                return columnWidths(columns)
            }
            const total = function totalWidth(widths: number[]): number {
                return widths.reduce((sum, width) => {
                    return sum + width
                }, 0)
            }

            expect(columnWidths(columns)).toEqual([200, 200, 200])
            expect(await resizeTo(450)).toEqual([150, 150, 150])
            // Minimums do not fit, so the table keeps them and scrolls.
            expect(await resizeTo(200)).toEqual([100, 100, 100])
            expect(total(await resizeTo(600))).toBe(600)

            document
                .querySelector<HTMLButtonElement>(
                    '[data-role="reset-column-widths"]'
                )!
                .click()
            await jest.advanceTimersByTimeAsync(50)
            expect(columnWidths(columns)).toEqual([120, 140, 340])
        } finally {
            window.ResizeObserver = originalObserver
            whenDefined.mockRestore()
        }
    })

    test.each([true, false])(
        'resizing keeps the table bounded and saves all affected widths, backend=%s',
        async (backend) => {
            const { columns } = prepareFitWidthTable(400)
            if (!backend) {
                document
                    .getElementById(`table-${tableId}`)!
                    .removeAttribute('data-table-name')
                localStorage.setItem(
                    `table-col-widths-${tableId}`,
                    JSON.stringify({ name: '300px', status: '300px' })
                )
            }
            const handle = addResizeHandle(columns[0])
            new Table(tableId)

            await dragHandle(handle, 1000)

            expect(
                columns.map((col) => {
                    return col.getAttribute('width')
                })
            ).toEqual(['300px', '100px'])
            if (backend) {
                expect(requests).toHaveLength(1)
                expect(
                    JSON.parse(requests[0].init.body as string).columns
                ).toEqual({ name: { widthPx: 300 }, status: { widthPx: 100 } })
            } else {
                expect(
                    JSON.parse(
                        localStorage.getItem(`table-col-widths-${tableId}`)!
                    )
                ).toEqual({ name: '300px', status: '100px' })
            }
        }
    )

    test('resetting widths preserves visibility overrides', async () => {
        renderTable({
            preferenceExists: true,
            resizable: true,
            preferences: '{"name":{"widthPx":300},"status":{"visible":false}}',
            selected: ['name'],
        })
        new Table(tableId)
        document
            .querySelector<HTMLElement>('[data-role="reset-column-widths"]')!
            .click()

        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({
            status: { visible: false },
        })
        expect(
            document
                .querySelector('nve-grid-column[data-col-id="name"]')
                ?.getAttribute('width')
        ).toBe('120px')
    })

    test('migrates localStorage visibility and widths only when no remote row exists', async () => {
        localStorage.setItem(
            `table-columns-${tableId}`,
            JSON.stringify(['status'])
        )
        localStorage.setItem(`table-columns-${tableId}_init`, '1')
        localStorage.setItem(
            `table-col-widths-${tableId}`,
            JSON.stringify({ name: '300px' })
        )
        renderTable()
        new Table(tableId)

        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({
            details: { visible: true },
            name: { widthPx: 300 },
            status: { visible: false },
        })
        expect(localStorage.getItem(`table-columns-${tableId}`)).toBeNull()
        expect(localStorage.getItem(`table-columns-${tableId}_init`)).toBeNull()
        expect(localStorage.getItem(`table-col-widths-${tableId}`)).toBeNull()
    })

    test('migrates widths for pinned and hidden columns without saving synthetic or unknown columns', async () => {
        localStorage.setItem(
            `table-col-widths-${tableId}`,
            JSON.stringify({
                hostname: '300px',
                details: '240px',
                _actions: '100px',
                removed: '200px',
                status: '5000px',
            })
        )
        renderTable()
        document.getElementById(`table-content-${tableId}`)!.insertAdjacentHTML(
            'beforeend',
            `
            <nve-grid-column data-col-id="hostname" pinned width="120px"></nve-grid-column>
            <nve-grid-column data-col-id="_actions" width="80px"></nve-grid-column>
        `
        )
        new Table(tableId)
        await jest.advanceTimersByTimeAsync(400)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({
            hostname: { widthPx: 300 },
            details: { widthPx: 240 },
        })
        expect(localStorage.getItem(`table-col-widths-${tableId}`)).toBeNull()
    })

    describe.each([200, 500])(
        'legacy recovery with save status %i',
        (status) => {
            test.each([
                {
                    label: 'invalid visibility JSON',
                    hidden: '{',
                    widths: '{"name":"300px"}',
                    columns: { name: { widthPx: 300 } },
                    selected: ['name', 'status'],
                },
                {
                    label: 'invalid visibility shape',
                    hidden: '{}',
                    widths: '{"name":"300px"}',
                    columns: { name: { widthPx: 300 } },
                    selected: ['name', 'status'],
                },
                {
                    label: 'invalid visibility entry',
                    hidden: '[false]',
                    widths: '{"name":"300px"}',
                    columns: {
                        name: { widthPx: 300 },
                        details: { visible: true },
                    },
                    selected: ['name', 'status', 'details'],
                },
                {
                    label: 'invalid visibility entries alongside a valid ID',
                    hidden: '["status",false,null,42,{},["name"]]',
                    widths: '{"name":"300px"}',
                    columns: {
                        name: { widthPx: 300 },
                        details: { visible: true },
                        status: { visible: false },
                    },
                    selected: ['name', 'details'],
                },
                {
                    label: 'invalid width JSON',
                    hidden: '["status"]',
                    widths: '{',
                    columns: {
                        details: { visible: true },
                        status: { visible: false },
                    },
                    selected: ['name', 'details'],
                },
                {
                    label: 'invalid width shape',
                    hidden: '["status"]',
                    widths: '[]',
                    columns: {
                        details: { visible: true },
                        status: { visible: false },
                    },
                    selected: ['name', 'details'],
                },
                {
                    label: 'invalid width entry alongside a valid width',
                    hidden: '["status"]',
                    widths: '{"name":["300px"],"status":"240px"}',
                    columns: {
                        details: { visible: true },
                        status: { visible: false, widthPx: 240 },
                    },
                    selected: ['name', 'details'],
                },
                {
                    label: 'both preferences malformed',
                    hidden: '{',
                    widths: 'null',
                    columns: {},
                    selected: ['name', 'status'],
                },
            ])('$label', async ({ hidden, widths, columns, selected }) => {
                const warning = jest
                    .spyOn(console, 'warn')
                    .mockImplementation(function ignoreWarning() {
                        return undefined
                    })
                try {
                    window.maestro.fetch = async function migrationFetch(
                        input,
                        init
                    ) {
                        requests.push({
                            url:
                                typeof input === 'string'
                                    ? input
                                    : input instanceof URL
                                      ? input.href
                                      : input.url,
                            init: init ?? {},
                        })
                        return { ok: status === 200, status } as Response
                    }
                    localStorage.setItem(`table-columns-${tableId}`, hidden)
                    localStorage.setItem(`table-columns-${tableId}_init`, '1')
                    localStorage.setItem(`table-col-widths-${tableId}`, widths)
                    renderTable()
                    new Table(tableId)

                    const selectedColumns = [
                        ...document.querySelectorAll<HTMLElement>(
                            '[data-col-toggle][selected]'
                        ),
                    ].map((item) => {
                        return item.dataset.colToggle
                    })
                    const hiddenBeforeSave = localStorage.getItem(
                        `table-columns-${tableId}`
                    )
                    const widthsBeforeSave = localStorage.getItem(
                        `table-col-widths-${tableId}`
                    )
                    await jest.advanceTimersByTimeAsync(400)

                    expect(selectedColumns).toEqual(selected)
                    expect(hiddenBeforeSave).toBe(hidden)
                    expect(widthsBeforeSave).toBe(widths)
                    expect(requests).toHaveLength(1)
                    expect(
                        JSON.parse(requests[0].init.body as string).columns
                    ).toEqual(columns)
                    expect(warning).toHaveBeenCalled()
                    expect(
                        localStorage.getItem(`table-columns-${tableId}`)
                    ).toBe(status === 200 ? null : hidden)
                    expect(
                        localStorage.getItem(`table-columns-${tableId}_init`)
                    ).toBe(status === 200 ? null : '1')
                    expect(
                        localStorage.getItem(`table-col-widths-${tableId}`)
                    ).toBe(status === 200 ? null : widths)
                    expect(notifications).toEqual(
                        status === 200
                            ? []
                            : [
                                  expect.objectContaining({
                                      title: 'Could not save table preferences',
                                      type: 'error',
                                  }),
                              ]
                    )
                } finally {
                    warning.mockRestore()
                }
            })
        }
    )

    test('retains legacy preferences when migration save fails', async () => {
        window.maestro.fetch = async function failingFetch() {
            return { ok: false, status: 500 } as Response
        }
        localStorage.setItem(
            `table-columns-${tableId}`,
            JSON.stringify(['status'])
        )
        localStorage.setItem(`table-columns-${tableId}_init`, '1')
        localStorage.setItem(
            `table-col-widths-${tableId}`,
            JSON.stringify({ name: '300px' })
        )
        renderTable()
        new Table(tableId)

        await jest.advanceTimersByTimeAsync(400)
        expect(localStorage.getItem(`table-columns-${tableId}`)).toBe(
            '["status"]'
        )
        expect(localStorage.getItem(`table-columns-${tableId}_init`)).toBe('1')
        expect(localStorage.getItem(`table-col-widths-${tableId}`)).toBe(
            '{"name":"300px"}'
        )
        expect(notifications).toHaveLength(1)
    })

    test('writes unchanged defaults before clearing legacy localStorage', async () => {
        localStorage.setItem(`table-columns-${tableId}`, '["details"]')
        localStorage.setItem(`table-columns-${tableId}_init`, '1')
        renderTable()
        new Table(tableId)

        await jest.advanceTimersByTimeAsync(400)
        expect(requests).toHaveLength(1)
        expect(JSON.parse(requests[0].init.body as string).columns).toEqual({})
        expect(localStorage.getItem(`table-columns-${tableId}`)).toBeNull()
        expect(localStorage.getItem(`table-columns-${tableId}_init`)).toBeNull()
    })

    test('existing backend preferences take precedence over legacy localStorage', async () => {
        localStorage.setItem(`table-columns-${tableId}`, '["name"]')
        localStorage.setItem(
            `table-col-widths-${tableId}`,
            '{"status":"300px"}'
        )
        renderTable({ preferenceExists: true })
        new Table(tableId)

        await jest.advanceTimersByTimeAsync(400)
        expect(requests).toHaveLength(0)
        expect(
            document.querySelector<HTMLInputElement>(
                '[data-role="rendered-columns"]'
            )?.value
        ).toBe('["name","status"]')
        expect(localStorage.getItem(`table-columns-${tableId}`)).toBe(
            '["name"]'
        )
        expect(localStorage.getItem(`table-col-widths-${tableId}`)).toBe(
            '{"status":"300px"}'
        )
    })
})
