// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig, mergeConfig, type Plugin } from 'vite'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createFrontendConfig } from '@nvidia/remediation-orchestrator-frontend-app/vite'

const directory = dirname(fileURLToPath(import.meta.url))

const sharedModules: Plugin = {
    name: 'assert-shared-component-modules',
    generateBundle() {
        const modules = [...this.getModuleIds()]
        for (const file of [
            'charts/ChartLegend.tsx',
            'charts/useChartTheme.ts',
            'hooks.ts',
        ]) {
            const copies = modules.filter(function component(id) {
                return id.endsWith(`/components/${file}`)
            })
            if (copies.length !== 1)
                this.error(
                    `Expected one shared ${file}; found ${copies.length}`
                )
        }
    },
}

export default defineConfig(function applicationConfig(env) {
    const config = createFrontendConfig(env, {
        consumerRoot: directory,
        entries: {
            'extensions/panel.tsx': resolve(directory, 'entries/extension.tsx'),
            'extensions/status.mts': resolve(directory, 'entries/status.mts'),
        },
        tailwindSources: [resolve(directory, 'extension-template.html')],
    })
    return mergeConfig(config, { plugins: [sharedModules] })
})
