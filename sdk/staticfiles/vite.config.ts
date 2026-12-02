// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    defineConfig,
    mergeConfig,
    searchForWorkspaceRoot,
    type PluginOption,
} from 'vite'
import { createFrontendConfig } from './frontend-config.js'
import { spawnSync } from 'child_process'
import { realpathSync } from 'fs'
import { resolve } from 'path'

const host = process.env.MAESTRO_FRONTEND_DEV_SERVER_HOST || 'localhost'
const port = parseInt(
    process.env.MAESTRO_FRONTEND_DEV_SERVER_PORT || '5173',
    10
)

// When running via `bazel run`, this module's own dev target sets
// MAESTRO_FRONTEND_SRC_PATH so Vite serves and watches the source tree instead
// of Bazel runfiles symlinks. A workspace that loads this config from a
// dependency leaves it unset and serves the copy beside this file.
const workspaceDir = process.env.BUILD_WORKSPACE_DIRECTORY
const srcPath = process.env.MAESTRO_FRONTEND_SRC_PATH
const srcDir =
    workspaceDir && srcPath
        ? resolve(workspaceDir, srcPath)
        : resolve(__dirname)

// PNPM_BIN is set via env = {"PNPM_BIN": "$(rootpath @pnpm)"} on the
// vite_binary target. rootpath returns a path relative to the workspace root
// inside the runfiles tree ($RUNFILES_DIR/_main/). We resolve against that
// base and then follow symlinks with realpathSync.
function resolvePnpmBin(): string {
    const pnpmBin = process.env.PNPM_BIN
    if (!pnpmBin) {
        throw new Error('PNPM_BIN env var is not set')
    }

    const runfilesDir =
        process.env.RUNFILES_DIR || process.env.JS_BINARY__RUNFILES
    if (!runfilesDir) {
        throw new Error(
            'Cannot resolve pnpm: neither RUNFILES_DIR nor JS_BINARY__RUNFILES is set'
        )
    }

    return realpathSync(resolve(runfilesDir, '_main', pnpmBin))
}

const pnpmEnv = { ...process.env, JS_BINARY__CHDIR: '' }

function runPnpmInstall(pnpmBin: string) {
    // eslint-disable-next-line no-console
    console.log('Running pnpm install...')
    const result = spawnSync(pnpmBin, ['--dir', workspaceDir!, 'install'], {
        stdio: 'inherit',
        env: pnpmEnv,
    })
    if (result.error) throw result.error
    if (result.status !== 0) {
        throw new Error(`pnpm install exited with code ${result.status}`)
    }
}

// Run pnpm install synchronously before Vite initializes.
if (workspaceDir) {
    const pnpmBin = resolvePnpmBin()
    runPnpmInstall(pnpmBin)
}

// Watches pnpm-lock.yaml for changes and re-runs pnpm install + restarts
// the dev server, so merges/rebases with updated deps don't leave it stale.
function pnpmLockWatcher(wsDir: string): PluginOption {
    const pnpmBin = resolvePnpmBin()
    return {
        name: 'pnpm-lock-watcher',
        apply: 'serve',
        configureServer(server) {
            const lockfilePath = resolve(wsDir, 'pnpm-lock.yaml')
            server.watcher.add(lockfilePath)

            let debounceTimer: ReturnType<typeof setTimeout> | null = null
            server.watcher.on('change', (changedPath) => {
                if (changedPath !== lockfilePath) return

                if (debounceTimer) clearTimeout(debounceTimer)
                debounceTimer = setTimeout(() => {
                    runPnpmInstall(pnpmBin)
                    server.restart()
                }, 500)
            })
        },
    }
}

export default defineConfig((env) => {
    return mergeConfig(
        createFrontendConfig(env, { sourceDir: srcDir, consumerRoot: srcDir }),
        {
            resolve: workspaceDir
                ? {
                      // Keep development fonts inside the workspace serving allow list.
                      alias: {
                          '@nvidia-elements/themes': resolve(
                              workspaceDir,
                              'node_modules/@nvidia-elements/themes/dist'
                          ),
                      },
                  }
                : {},
            plugins: workspaceDir ? [pnpmLockWatcher(workspaceDir)] : [],
            server: {
                port,
                host,
                strictPort: true,
                allowedHosts: true,
                fs: workspaceDir
                    ? { allow: [searchForWorkspaceRoot(srcDir), workspaceDir] }
                    : undefined,
                cors: {
                    origin: new RegExp(
                        `^https?://(${host}|localhost)(:\\d+)?$`
                    ),
                },
            },
        }
    )
})
