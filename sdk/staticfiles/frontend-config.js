// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { compression, defineAlgorithm } from 'vite-plugin-compression2'
import { visualizer } from 'rollup-plugin-visualizer'
import { normalizePath, searchForWorkspaceRoot } from 'vite'
import { existsSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, isAbsolute, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { constants as zlibConstants } from 'node:zlib'

/**
 * @param {import('vite').ConfigEnv} env
 * @param {import('./frontend-config.js').FrontendOptions} [options]
 * @returns {import('vite').UserConfig}
 */
export function createFrontendConfig(
    { command, mode },
    {
        entries = {},
        tailwindSources = [],
        sourceDir = fileURLToPath(new URL('.', import.meta.url)),
        consumerRoot = process.cwd(),
    } = {}
) {
    if (!isAbsolute(sourceDir) || !isAbsolute(consumerRoot)) {
        throw new Error('Frontend sourceDir and consumerRoot must be absolute')
    }
    const publicEntries = {
        bundle: resolve(sourceDir, 'bundle.js'),
        polyfills: resolve(sourceDir, 'polyfills.js'),
        global_web_components: resolve(sourceDir, 'global_web_components.ts'),
        charts: resolve(sourceDir, 'charts/index.ts'),
        maestro_repl: resolve(sourceDir, 'maestro_repl.jsx'),
        screen_test_form: resolve(sourceDir, 'screen_test_form.jsx'),
        screen_test_metrics: resolve(sourceDir, 'screen_test_metrics.tsx'),
        screen_test_metrics_compare: resolve(
            sourceDir,
            'screen_test_metrics_compare.tsx'
        ),
        screen_test_outliers: resolve(sourceDir, 'screen_test_outliers.tsx'),
        screen_test_touchless_pipeline: resolve(
            sourceDir,
            'screen_test_touchless_pipeline.tsx'
        ),
        screen_test_domains_burnup: resolve(
            sourceDir,
            'screen_test_domains_burnup.tsx'
        ),
        screen_test_nodes_burnup: resolve(
            sourceDir,
            'screen_test_nodes_burnup.tsx'
        ),
        screen_test_status: resolve(sourceDir, 'screen_test_status.tsx'),
        screen_test_v2_report: resolve(sourceDir, 'screen_test_v2_report.tsx'),
        operator_dashboard_gauges: resolve(
            sourceDir,
            'operator_dashboard_gauges.tsx'
        ),
        operator_dashboard_charts: resolve(
            sourceDir,
            'operator_dashboard_charts.tsx'
        ),
        script_workflow_analysis: resolve(
            sourceDir,
            'script_workflow_analysis.jsx'
        ),
        script_workflow_timeline: resolve(
            sourceDir,
            'script_workflow_timeline.jsx'
        ),
        script_explorer: resolve(sourceDir, 'script_explorer.ts'),
        fragment_target_page: resolve(sourceDir, 'fragment_target_page.ts'),
        webcomponents: resolve(sourceDir, 'webcomponents.ts'),
        tailwind: resolve(sourceDir, 'tailwind.css'),
    }

    const entrySourceNames = new Map(
        Object.entries(publicEntries).map(function sourceEntry([name, path]) {
            return [resolve(path), name]
        })
    )
    for (const [name, path] of Object.entries(entries)) {
        if (!/^(?:[\w-]+\/)*[\w.-]+\.(?:[cm]?[jt]s|[jt]sx)$/.test(name)) {
            throw new Error(
                `Frontend entry must be a relative JavaScript or TypeScript name: ${name}`
            )
        }
        if (existsSync(resolve(sourceDir, name))) {
            throw new Error(
                `Frontend entry conflicts with a shared application file: ${name}`
            )
        }
        if (!isAbsolute(path)) {
            throw new Error(`Frontend entry source must be absolute: ${path}`)
        }
        const source = resolve(path)
        if (entrySourceNames.has(source)) {
            throw new Error(
                `Frontend entries must use distinct sources: ${entrySourceNames.get(source)} and ${name}`
            )
        }
        entrySourceNames.set(source, name)
    }
    for (const source of tailwindSources) {
        if (!isAbsolute(source)) {
            throw new Error(`Tailwind source must be absolute: ${source}`)
        }
    }
    const themeFontsDir = dirname(
        createRequire(import.meta.url).resolve(
            '@nvidia-elements/themes/fonts/inter.css'
        )
    )

    return {
        root: sourceDir,
        base: command === 'serve' ? '/' : '/static/',
        esbuild: { jsx: 'automatic' },
        resolve: {
            // Prefer sources over JS emitted beside them by Bazel typechecking.
            extensions: ['.mjs', '.mts', '.ts', '.tsx', '.js', '.jsx', '.json'],
            dedupe: ['react', 'react-dom', 'chart.js', 'htmx.org'],
            alias: [
                // Extensions share the application's component instances.
                ...Object.entries({
                    components: 'components',
                    charts: 'components/charts/index.ts',
                    'chart-utils': 'components/charts/chart-utils.ts',
                    'chart-types': 'components/charts/chart-types.ts',
                    hooks: 'components/hooks.ts',
                }).map(function componentAlias([name, path]) {
                    return {
                        find: `@nvidia/remediation-orchestrator-frontend/${name}`,
                        replacement: resolve(sourceDir, path),
                    }
                }),
                // Match the package's exports while keeping font URLs on the
                // same resolved path as the development serving allow list.
                {
                    find: '@nvidia-elements/themes',
                    replacement: resolve(themeFontsDir, '..'),
                },
                ...Object.entries(entries).map(function entryAlias([
                    name,
                    path,
                ]) {
                    return { find: `/${name}`, replacement: path }
                }),
            ],
        },
        plugins: [
            {
                name: 'frontend-tailwind-sources',
                enforce: 'pre',
                transform(code, id) {
                    if (
                        id.split('?')[0] !==
                        normalizePath(resolve(sourceDir, 'tailwind.css'))
                    )
                        return
                    return (
                        code +
                        [
                            ...new Set([
                                sourceDir,
                                ...Object.values(entries).map(dirname),
                                ...tailwindSources,
                            ]),
                        ]
                            .map(function sourceDirective(source) {
                                return `\n@source ${JSON.stringify(normalizePath(source))};`
                            })
                            .join('')
                    )
                },
            },
            react(),
            tailwindcss(),
            compression({
                exclude: [/\.vite\/manifest\.json$/],
                algorithms: [
                    'gzip',
                    // Avoid Brotli's expensive default quality 11 on every rebuild.
                    defineAlgorithm('brotliCompress', {
                        params: { [zlibConstants.BROTLI_PARAM_QUALITY]: 6 },
                    }),
                ],
            }),
            {
                name: 'frontend-entry-manifest',
                apply: 'build',
                enforce: 'post',
                generateBundle: {
                    order: 'post',
                    handler(_options, bundle) {
                        if (Object.keys(entries).length === 0) return
                        const asset = bundle['.vite/manifest.json']
                        if (!asset || asset.type !== 'asset') {
                            this.error(
                                'Frontend entries require build.manifest to remain true'
                            )
                        }
                        const manifest = JSON.parse(String(asset.source))
                        for (const name of Object.keys(entries)) {
                            const entry = Object.values(manifest).find(
                                function namedEntry(chunk) {
                                    return chunk.isEntry && chunk.name === name
                                }
                            )
                            if (!entry)
                                this.error(
                                    `Frontend entry missing from manifest: ${name}`
                                )
                            // Keep original keys and graph references for CSS traversal.
                            manifest[name] = entry
                        }
                        asset.source = JSON.stringify(manifest, null, 2)
                    },
                },
            },
            ...(command === 'build' && mode === 'bundle-report'
                ? [
                      visualizer({
                          title: 'Remediation Orchestrator Frontend Bundle Visualizer',
                          filename: resolve(
                              consumerRoot,
                              'bundle-report-dist/stats.html'
                          ),
                          template: 'treemap',
                          gzipSize: true,
                          brotliSize: true,
                      }),
                  ]
                : []),
        ],
        build: {
            manifest: true,
            outDir: resolve(
                consumerRoot,
                mode === 'bundle-report' ? 'bundle-report-dist' : 'dist'
            ),
            rollupOptions: {
                preserveEntrySignatures: 'exports-only',
                input: { ...publicEntries, ...entries },
            },
        },
        server: {
            fs: {
                allow: [
                    searchForWorkspaceRoot(sourceDir),
                    consumerRoot,
                    // Linked theme assets can live outside both source trees.
                    themeFontsDir,
                    ...Object.values(entries).map(
                        function entryDirectory(path) {
                            return dirname(path)
                        }
                    ),
                ],
            },
        },
    }
}
