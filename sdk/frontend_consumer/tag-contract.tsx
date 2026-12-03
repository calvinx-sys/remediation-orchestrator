// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { TagsInput } from '@nvidia/remediation-orchestrator-frontend/components/TagsInput'
import { TagsForm } from '@nvidia/remediation-orchestrator-frontend/components/TagsForm'

const base = {
    tags: [],
    setTags() {
        return undefined
    },
}
const form = {
    initialTags: [],
    async writeTagsFn() {
        return undefined
    },
}
declare const fetcher: typeof fetch

export const disabled = <TagsInput {...base} />
export const emptyEndpoint = <TagsInput {...base} suggestionsEndpoint="" />
export const emptyFormEndpoint = <TagsForm {...form} suggestionsEndpoint="" />
export const enabled = (
    <TagsInput {...base} suggestionsEndpoint="/tags" fetcher={fetcher} />
)
export const enabledForm = (
    <TagsForm {...form} suggestionsEndpoint="/tags" fetcher={fetcher} />
)
// @ts-expect-error Suggestions require the caller's client.
export const missingClient = <TagsInput {...base} suggestionsEndpoint="/tags" />
// @ts-expect-error A client alone does not configure suggestions.
export const missingEndpoint = <TagsInput {...base} fetcher={fetcher} />
export const missingFormClient = (
    // @ts-expect-error The form preserves the paired suggestion contract.
    <TagsForm {...form} suggestionsEndpoint="/tags" />
)
