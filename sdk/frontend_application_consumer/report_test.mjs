// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import process from 'node:process'

// This report was built with consumerRoot in a subdirectory of the action cwd.
assert.match(
    await readFile(resolve(process.argv[2], 'stats.html'), 'utf8'),
    /<html/
)
