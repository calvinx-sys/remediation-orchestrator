// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

// A module that registers itself reaches the loader only through a list, so
// the UI test binary links the public one.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
