// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig, type PluginOption } from 'vite'
import tailwindcss from '@tailwindcss/vite'
import { resolve } from 'node:path'

export default defineConfig({
    root: __dirname,
    esbuild: { jsx: 'automatic' },
    plugins: [tailwindcss() as PluginOption],
    resolve: {
        dedupe: ['react', 'react-dom', 'chart.js'],
    },
    build: {
        manifest: true,
        rollupOptions: {
            input: {
                consumer: resolve(__dirname, 'consumer.tsx'),
                charts: resolve(__dirname, 'charts.tsx'),
                bar: resolve(__dirname, 'bar.tsx'),
                scatter: resolve(__dirname, 'scatter.tsx'),
                browser: resolve(__dirname, 'index.html'),
            },
            preserveEntrySignatures: 'strict',
        },
    },
})
