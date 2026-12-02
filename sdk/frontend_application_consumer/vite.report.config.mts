// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig } from 'vite'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createFrontendConfig } from '@nvidia/remediation-orchestrator-frontend-app/vite'

const consumerRoot = resolve(
    dirname(fileURLToPath(import.meta.url)),
    'report-output'
)
export default defineConfig(function report(env) {
    return createFrontendConfig(env, { consumerRoot })
})
