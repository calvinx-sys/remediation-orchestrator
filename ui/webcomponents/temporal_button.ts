// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// temporal-button component
// Uses nve-elements: nve-button-group, nve-icon-button, nve-tooltip

import { escapeHtml } from './html-utils'

const SHARED_TOOLTIP_ID = 'temporal-button-shared-tooltip'

// Custom SVG icons for temporal-related tools
// Using width="1em" height="1em" to match nve-icon sizing behavior
const TEMPORAL_ICONS = {
    temporal: `<svg width="1em" height="1em" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg" fill="currentColor">
        <path d="M16.206 7.794C15.64 3.546 14.204 0 12 0 9.796 0 8.361 3.546 7.794 7.794 3.546 8.36 0 9.796 0 12c0 2.204 3.546 3.639 7.794 4.206C8.36 20.453 9.796 24 12 24c2.204 0 3.639-3.546 4.206-7.794C20.454 15.64 24 14.204 24 12c0-2.204-3.547-3.64-7.794-4.206Zm-8.55 7.174c-4.069-.587-6.44-1.932-6.44-2.969 0-1.036 2.372-2.381 6.44-2.969-.09.98-.137 1.98-.137 2.97 0 .99.047 1.99.137 2.968zM12 1.215c1.036 0 2.381 2.372 2.969 6.44a32.718 32.718 0 0 0-5.938 0c.587-4.068 1.932-6.44 2.969-6.44Zm4.344 13.753c-.2.03-1.022.126-1.23.146-.02.209-.117 1.03-.145 1.23-.588 4.068-1.933 6.44-2.97 6.44-1.036 0-2.38-2.372-2.968-6.44-.03-.2-.126-1.022-.147-1.23a31.833 31.833 0 0 1 0-6.23 31.813 31.813 0 0 1 7.46.146c4.068.587 6.442 1.933 6.442 2.969-.001 1.036-2.374 2.382-6.442 2.97z"/>
    </svg>`,
    timeline: `<svg width="1em" height="1em" viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg" fill="currentColor">
        <path d="M2,2h5v5h-2v2.05c0.98,0.199 1.751,0.97 1.95,1.95h2.343l2.707,-2.707l3.207,3.207l-3.207,3.207l-2.707,-2.707h-2.343c-0.25057,1.22589 -1.36884,2.07774 -2.61725,1.99371c-1.24841,-0.08403 -2.24244,-1.07805 -2.32647,-2.32647c-0.08403,-1.24841 0.76782,-2.36668 1.99371,-2.61725v-2.05h-2zM10.207,11.5l1.793,1.793l1.793,-1.793l-1.793,-1.793zM3,3v3h3v-3zM4.5,10c-0.82843,0 -1.5,0.67157 -1.5,1.5c0,0.82843 0.67157,1.5 1.5,1.5c0.82843,0 1.5,-0.67157 1.5,-1.5c0,-0.82843 -0.67157,-1.5 -1.5,-1.5"/>
    </svg>`,
    debug: `<svg width="1em" height="1em" viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg" fill="currentColor">
        <path d="M14,9.5h-1.67l-1,-1h2.67zM11,7v1.172l-1,-1v-1.172c0.00197,-0.70272 -0.36555,-1.35476 -0.96775,-1.71694c-0.6022,-0.36218 -1.35044,-0.38119 -1.97025,-0.05006l-1.304,-1.303l-0.349,-1.3l0.966,-0.258l0.496,1.849c0.72394,-0.29406 1.53406,-0.29406 2.258,0l0.496,-1.85l0.966,0.26l-0.576,2.148c0.605,0.547 0.985,1.339 0.985,2.221h1.616l0.548,-2.044l0.966,0.259l-0.747,2.785zM10.829,12c-0.42331,1.19948 -1.55702,2.00162 -2.829,2.00162c-1.27198,0 -2.40569,-0.80214 -2.829,-2.00162h-1.788l-0.547,2.045l-0.966,-0.26l0.746,-2.785h2.384v-1.5h-3v-1h3v-1.5h-2.384l-0.746,-2.785l0.966,-0.259l0.548,2.044h1.616c0,-0.09333 0.00433,-0.18667 0.013,-0.28l-3.367,-3.366l0.708,-0.708l12,12l-0.707,0.708l-2.354,-2.354zM7.5,8.207l-1.5,-1.5v4.293c0,0.13867 0.01333,0.272 0.04,0.4c0.20447,1.00696 1.13869,1.69515 2.161,1.59188c1.0223,-0.10326 1.80003,-0.96438 1.799,-1.99188v-0.293l-1.5,-1.5v2.293h-1z"/>
    </svg>`,
    grafana: `<svg width="1em" height="1em" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg" fill="currentColor">
        <path d="M23.02 10.59a8.578 8.578 0 0 0-.862-3.034 8.911 8.911 0 0 0-1.789-2.445c.337-1.342-.413-2.505-.413-2.505-1.292-.08-2.113.4-2.416.62-.052-.02-.102-.044-.154-.064-.22-.089-.446-.172-.677-.247-.231-.073-.47-.14-.711-.197a9.867 9.867 0 0 0-.875-.161C14.557.753 12.94 0 12.94 0c-1.804 1.145-2.147 2.744-2.147 2.744l-.018.093c-.098.029-.2.057-.298.088-.138.042-.275.094-.413.143-.138.055-.275.107-.41.166a8.869 8.869 0 0 0-1.557.87l-.063-.029c-2.497-.955-4.716.195-4.716.195-.203 2.658.996 4.33 1.235 4.636a11.608 11.608 0 0 0-.607 2.635C1.636 12.677.953 15.014.953 15.014c1.926 2.214 4.171 2.351 4.171 2.351.003-.002.006-.002.006-.005.285.509.615.994.986 1.446.156.19.32.371.488.548-.704 2.009.099 3.68.099 3.68 2.144.08 3.553-.937 3.849-1.173a9.784 9.784 0 0 0 3.164.501h.08l.055-.003.107-.002.103-.005.003.002c1.01 1.44 2.788 1.646 2.788 1.646 1.264-1.332 1.337-2.653 1.337-2.94v-.058c0-.02-.003-.039-.003-.06.265-.187.52-.387.758-.6a7.875 7.875 0 0 0 1.415-1.7c1.43.083 2.437-.885 2.437-.885-.236-1.49-1.085-2.216-1.264-2.354l-.018-.013-.016-.013a.217.217 0 0 1-.031-.02c.008-.092.016-.18.02-.27.011-.162.016-.323.016-.48v-.253l-.005-.098-.008-.135a1.891 1.891 0 0 0-.01-.13c-.003-.042-.008-.083-.013-.125l-.016-.124-.018-.122a6.215 6.215 0 0 0-2.032-3.73 6.015 6.015 0 0 0-3.222-1.46 6.292 6.292 0 0 0-.85-.048l-.107.002h-.063l-.044.003-.104.008a4.777 4.777 0 0 0-3.335 1.695c-.332.4-.592.84-.768 1.297a4.594 4.594 0 0 0-.312 1.817l.003.091c.005.055.007.11.013.164a3.615 3.615 0 0 0 .698 1.82 3.53 3.53 0 0 0 1.827 1.282c.33.098.66.14.971.137.039 0 .078 0 .114-.002l.063-.003c.02 0 .041-.003.062-.003.034-.002.065-.007.099-.01.007 0 .018-.003.028-.003l.031-.005.06-.008a1.18 1.18 0 0 0 .112-.02c.036-.008.072-.013.109-.024a2.634 2.634 0 0 0 .914-.415c.028-.02.056-.041.085-.065a.248.248 0 0 0 .039-.35.244.244 0 0 0-.309-.06l-.078.042c-.09.044-.184.083-.283.116a2.476 2.476 0 0 1-.475.096c-.028.003-.054.006-.083.006l-.083.002c-.026 0-.054 0-.08-.002l-.102-.006h-.012l-.024.006c-.016-.003-.031-.003-.044-.006-.031-.002-.06-.007-.091-.01a2.59 2.59 0 0 1-.724-.213 2.557 2.557 0 0 1-.667-.438 2.52 2.52 0 0 1-.805-1.475 2.306 2.306 0 0 1-.029-.444l.006-.122v-.023l.002-.031c.003-.021.003-.04.005-.06a3.163 3.163 0 0 1 1.352-2.29 3.12 3.12 0 0 1 .937-.43 2.946 2.946 0 0 1 .776-.101h.06l.07.002.045.003h.026l.07.005a4.041 4.041 0 0 1 1.635.49 3.94 3.94 0 0 1 1.602 1.662 3.77 3.77 0 0 1 .397 1.414l.005.076.003.075c.002.026.002.05.002.075 0 .024.003.052 0 .07v.065l-.002.073-.008.174a6.195 6.195 0 0 1-.08.639 5.1 5.1 0 0 1-.267.927 5.31 5.31 0 0 1-.624 1.13 5.052 5.052 0 0 1-3.237 2.014 4.82 4.82 0 0 1-.649.066l-.039.003h-.287a6.607 6.607 0 0 1-1.716-.265 6.776 6.776 0 0 1-3.4-2.274 6.75 6.75 0 0 1-.746-1.15 6.616 6.616 0 0 1-.714-2.596l-.005-.083-.002-.02v-.056l-.003-.073v-.096l-.003-.104v-.07l.003-.163c.008-.22.026-.45.054-.678a8.707 8.707 0 0 1 .28-1.355c.128-.444.286-.872.473-1.277a7.04 7.04 0 0 1 1.456-2.1 5.925 5.925 0 0 1 .953-.763c.169-.111.343-.213.524-.306.089-.05.182-.091.273-.135.047-.02.093-.042.138-.062a7.177 7.177 0 0 1 .714-.267l.145-.045c.049-.015.098-.026.148-.041.098-.029.197-.052.296-.076.049-.013.1-.02.15-.033l.15-.032.151-.028.076-.013.075-.01.153-.024c.057-.01.114-.013.171-.023l.169-.021c.036-.003.073-.008.106-.01l.073-.008.036-.003.042-.002c.057-.003.114-.008.171-.01l.086-.006h.023l.037-.003.145-.007a7.999 7.999 0 0 1 1.708.125 7.917 7.917 0 0 1 2.048.68 8.253 8.253 0 0 1 1.672 1.09l.09.077.089.078c.06.052.114.107.171.159.057.052.112.106.166.16.052.055.107.107.159.164a8.671 8.671 0 0 1 1.41 1.978c.012.026.028.052.04.078l.04.078.075.156c.023.051.05.1.07.153l.065.15a8.848 8.848 0 0 1 .45 1.34.19.19 0 0 0 .201.142.186.186 0 0 0 .172-.184c.01-.246.002-.532-.024-.856z"/>
    </svg>`,
}

class TemporalButton extends HTMLElement {
    private _workflowID: string | null = null
    private _runID: string | null = null
    private _temporalUIBasePath = ''
    private _grafanaBasePath = ''
    private _notScriptWorkflow = false
    private _rawUrl: string | null = null
    private _iconOnly = false
    private _startTime = ''
    private _endTime = ''
    private _wrap = false

    static get observedAttributes(): string[] {
        return [
            'workflow-id',
            'run-id',
            'temporal-ui-base-path',
            'grafana-base-path',
            'not-script-workflow',
            'raw-url',
            'icon-only',
            'start-time',
            'end-time',
            'wrap',
        ]
    }

    connectedCallback(): void {
        window.maestro.useSharedTooltip({ id: SHARED_TOOLTIP_ID })
        this.render()
        this.attachEventListeners()
    }

    disconnectedCallback(): void {
        this.removeEventListeners()
    }

    attributeChangedCallback(
        name: string,
        oldValue: string,
        newValue: string
    ): void {
        if (oldValue !== newValue) {
            switch (name) {
                case 'workflow-id':
                    this._workflowID = newValue
                    break
                case 'run-id':
                    this._runID = newValue
                    break
                case 'temporal-ui-base-path':
                    this._temporalUIBasePath = newValue || ''
                    break
                case 'grafana-base-path':
                    this._grafanaBasePath = newValue || ''
                    break
                case 'not-script-workflow':
                    this._notScriptWorkflow = newValue !== null
                    break
                case 'raw-url':
                    this._rawUrl = newValue
                    break
                case 'icon-only':
                    this._iconOnly = newValue !== null
                    break
                case 'wrap':
                    this._wrap = newValue !== null
                    break
                case 'start-time':
                    this._startTime = newValue || ''
                    break
                case 'end-time':
                    this._endTime = newValue || ''
                    break
            }
            this.render()
            this.attachEventListeners()
        }
    }

    private parseHTTPDestination(
        value: string
    ): { url: URL; rootRelative: boolean } | null {
        const trimmed = value.trim()
        const rootRelative =
            trimmed.startsWith('/') && !trimmed.startsWith('//')
        if (!rootRelative && !/^https?:\/\//i.test(trimmed)) return null

        try {
            const url = new URL(trimmed, window.location.origin)
            if (url.protocol !== 'http:' && url.protocol !== 'https:') {
                return null
            }
            return { url, rootRelative }
        } catch {
            return null
        }
    }

    private serializeDestination(url: URL, rootRelative: boolean): string {
        if (rootRelative && url.origin === window.location.origin) {
            return `${url.pathname}${url.search}${url.hash}`
        }
        return url.toString()
    }

    private getTemporalURL(): string | null {
        if (this._rawUrl) {
            const destination = this.parseHTTPDestination(this._rawUrl)
            if (destination) {
                return this.serializeDestination(
                    destination.url,
                    destination.rootRelative
                )
            }
        }
        if (!this._workflowID || !this._temporalUIBasePath) return null

        const destination = this.parseHTTPDestination(this._temporalUIBasePath)
        if (!destination) return null

        if (!destination.url.pathname.endsWith('/')) {
            destination.url.pathname += '/'
        }
        const workflowPath = this._runID
            ? `workflows/${encodeURIComponent(this._workflowID)}/${encodeURIComponent(this._runID)}/history`
            : `workflows/${encodeURIComponent(this._workflowID)}`
        const url = new URL(workflowPath, destination.url)
        return this.serializeDestination(url, destination.rootRelative)
    }

    private getMaestroURL(path: string): string {
        const destination = new URL(path, window.location.origin)
        destination.searchParams.set('workflow_id', this._workflowID || '')
        destination.searchParams.set('run_id', this._runID || '')
        return window.maestro.navigate(
            `${destination.pathname}${destination.search}${destination.hash}`
        )
    }

    private getGrafanaURL(): string {
        const FIVE_MIN_MS = 5 * 60 * 1000
        const THIRTY_MIN_MS = 30 * 60 * 1000

        const startMs = parseInt(this._startTime, 10)
        const from = isNaN(startMs) ? 'now-7d' : String(startMs - FIVE_MIN_MS)

        const endMs = parseInt(this._endTime, 10)
        const to = isNaN(endMs) ? 'now' : String(endMs + THIRTY_MIN_MS)

        return `${this._grafanaBasePath}&var-WorkflowID=${encodeURIComponent(this._workflowID || '')}&var-RunID=${encodeURIComponent(this._runID || '')}&from=${from}&to=${to}`
    }

    private attachEventListeners(): void {
        this.querySelectorAll(
            'nve-badge[data-url], nve-badge[data-maestro-path]'
        ).forEach((badge) => {
            badge.addEventListener('click', this.handleBadgeClick)
        })
    }

    private removeEventListeners(): void {
        this.querySelectorAll(
            'nve-badge[data-url], nve-badge[data-maestro-path]'
        ).forEach((badge) => {
            badge.removeEventListener('click', this.handleBadgeClick)
        })
    }

    private handleBadgeClick = (e: Event): void => {
        const badge = e.currentTarget as HTMLElement
        const path = badge.getAttribute('data-maestro-path')
        const url = path
            ? this.getMaestroURL(path)
            : badge.getAttribute('data-url')
        if (url) {
            window.open(url, '_blank')
        }
    }

    private renderBadge({
        url,
        tooltip,
        icon,
        color = 'purple-violet',
        label,
        tenantAware = false,
    }: {
        url: string
        tooltip: string
        icon: string
        color?: string
        label?: string
        tenantAware?: boolean
    }): string {
        const targetAttribute = tenantAware ? 'data-maestro-path' : 'data-url'
        if (label) {
            return `
                <nve-badge
                    color="${color}"
                    ${targetAttribute}="${escapeHtml(url)}"
                    data-tooltip-content="${tooltip}"
                    interestfor="${SHARED_TOOLTIP_ID}"
                    style="cursor: pointer;">
                    <span slot="prefix-icon">${icon}</span>
                    ${label}
                </nve-badge>`
        }
        return `
                <nve-badge
                    color="${color}"
                    ${targetAttribute}="${escapeHtml(url)}"
                    data-tooltip-content="${tooltip}"
                    interestfor="${SHARED_TOOLTIP_ID}"
                    style="cursor: pointer;">
                    ${icon}
                </nve-badge>`
    }

    private render(): void {
        this.className = 'inline-flex'

        // Use the basic badge set when the Remediation Orchestrator timeline and debug actions do not apply.
        if (this._notScriptWorkflow || !this._workflowID || !this._runID) {
            this.innerHTML = this.renderBasicBadge()
        } else {
            // Show full badge group with all actions
            this.innerHTML = this.renderFullBadges()
        }
    }

    private renderBasicBadge(): string {
        const hasGrafana =
            this._grafanaBasePath && this._workflowID && this._runID
        const showLabels = !this._iconOnly

        const badges: string[] = []
        if (hasGrafana) {
            badges.push(
                this.renderBadge({
                    url: this.getGrafanaURL(),
                    tooltip: 'Grafana',
                    icon: TEMPORAL_ICONS.grafana,
                    color: 'orange-pumpkin',
                    label: showLabels ? 'Grafana' : undefined,
                })
            )
        }
        const temporalURL = this.getTemporalURL()
        if (temporalURL) {
            badges.push(
                this.renderBadge({
                    url: temporalURL,
                    tooltip: 'Open in Temporal',
                    icon: TEMPORAL_ICONS.temporal,
                    label: showLabels ? 'Temporal' : undefined,
                })
            )
        }

        return `<span nve-layout="row gap:xs${this._wrap ? ' align:wrap' : ''}">${badges.join('')}</span>`
    }

    private renderFullBadges(): string {
        const hasGrafana =
            this._grafanaBasePath && this._workflowID && this._runID

        const badges: string[] = [
            this.renderBadge({
                url: '/script/analysis?view=timeline',
                tooltip: 'Timeline',
                icon: TEMPORAL_ICONS.timeline,
                tenantAware: true,
            }),
            this.renderBadge({
                url: '/script/analysis?view=debugger',
                tooltip: 'Debug',
                icon: TEMPORAL_ICONS.debug,
                tenantAware: true,
            }),
        ]
        if (hasGrafana) {
            badges.push(
                this.renderBadge({
                    url: this.getGrafanaURL(),
                    tooltip: 'Grafana',
                    icon: TEMPORAL_ICONS.grafana,
                    color: 'orange-pumpkin',
                })
            )
        }
        const temporalURL = this.getTemporalURL()
        if (temporalURL) {
            badges.push(
                this.renderBadge({
                    url: temporalURL,
                    tooltip: 'Open in Temporal',
                    icon: TEMPORAL_ICONS.temporal,
                })
            )
        }

        return `<span nve-layout="row gap:xs${this._wrap ? ' align:wrap' : ''}">${badges.join('')}</span>`
    }
}

// Register the custom element and export the registration function
export default function registerTemporalButton(): void {
    if (!customElements.get('temporal-button')) {
        customElements.define('temporal-button', TemporalButton)
    }
}
