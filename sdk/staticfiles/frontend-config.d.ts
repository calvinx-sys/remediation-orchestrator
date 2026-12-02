// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { ConfigEnv, UserConfig } from 'vite'

export type FrontendOptions = {
    /** Extra JavaScript/TypeScript entries: stable template name to absolute source path. */
    entries?: Record<string, string>
    /** Absolute paths or globs to scan for additional Tailwind classes. */
    tailwindSources?: string[]
    /** Absolute application root for output and development assets; defaults to cwd. */
    consumerRoot?: string
    /** Override the shared source directory for development in its own workspace. */
    sourceDir?: string
}

/** Build or serve the shared application together with additional frontend entries. */
export function createFrontendConfig(
    env: ConfigEnv,
    options?: FrontendOptions
): UserConfig
