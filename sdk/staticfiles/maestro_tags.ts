// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type {
    TagsInputProps,
    TagsSuggestionsProps,
} from './components/TagsInput'

// Tenant-aware behavior belongs to the application, not the shared control.
export const maestroTagsInputProps = {
    suggestionsEndpoint: '/screen-test/tags',
    fetcher(input, init) {
        return window.maestro.fetch(input, init)
    },
    onDuplicateTag() {
        window.maestro.displayNotification({
            title: 'Tag is already added',
            type: 'warning',
        })
    },
} satisfies TagsSuggestionsProps & Pick<TagsInputProps, 'onDuplicateTag'>
