// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig } from 'vite'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createFrontendConfig } from '@nvidia/remediation-orchestrator-frontend-app/vite'

const directory = dirname(fileURLToPath(import.meta.url))

export default defineConfig(function applicationConfig(env) {
    return createFrontendConfig(env, {
        consumerRoot: directory,
        entries: {
            'extensions/panel.tsx': resolve(directory, 'entries/extension.tsx'),
            'extensions/status.mts': resolve(directory, 'entries/status.mts'),
        },
        tailwindSources: [resolve(directory, 'extension-template.html')],
    })
})
