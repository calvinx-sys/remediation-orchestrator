// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react'
import {
    TagsInput,
    type TagsInputProps,
    type TagsSuggestionsProps,
} from './TagsInput'

type TagsFormProps = {
    initialTags: string[]
    writeTagsFn: (tags: string[]) => Promise<void>
    maxTags?: number
} & Pick<TagsInputProps, 'onDuplicateTag'> &
    TagsSuggestionsProps

export const TagsForm = ({
    initialTags,
    writeTagsFn,
    maxTags,
    onDuplicateTag,
    ...suggestions
}: TagsFormProps) => {
    const [editMode, setEditMode] = useState<boolean>(false)
    const [tags, setTags] = useState<string[]>(initialTags)
    const [error, setError] = useState<string | null>(null)

    const handleSave = () => {
        writeTagsFn(tags)
            .then(() => {
                setEditMode(false)
                setError(null)
            })
            .catch((error) => {
                setError(error.message)
            })
    }

    const handleCancel = () => {
        setEditMode(false)
        setTags(initialTags)
    }

    return (
        <div>
            {error && (
                <div className="mb-3 p-3 bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-md">
                    <div className="flex items-start">
                        <svg
                            className="w-5 h-5 text-red-600 dark:text-red-400 mr-2 flex-shrink-0"
                            fill="currentColor"
                            viewBox="0 0 20 20"
                        >
                            <path
                                fillRule="evenodd"
                                d="M10 18a8 8 0 100-16 8 8 0 000 16zM8.707 7.293a1 1 0 00-1.414 1.414L8.586 10l-1.293 1.293a1 1 0 101.414 1.414L10 11.414l1.293 1.293a1 1 0 001.414-1.414L11.414 10l1.293-1.293a1 1 0 00-1.414-1.414L10 8.586 8.707 7.293z"
                                clipRule="evenodd"
                            />
                        </svg>
                        <span className="text-sm text-red-800 dark:text-red-200">
                            {error}
                        </span>
                    </div>
                </div>
            )}

            {editMode ? (
                <form>
                    <TagsInput
                        {...suggestions}
                        onDuplicateTag={onDuplicateTag}
                        tags={tags}
                        setTags={setTags}
                        focusInput={true}
                        maxTags={maxTags}
                    />
                    <div className="flex flex-wrap gap-2 mt-4">
                        <button
                            className="px-density-md py-density-sm text-sm font-medium text-gray-700 dark:text-gray-300 bg-white dark:bg-gray-700 border border-gray-300 dark:border-gray-600 rounded-md hover:bg-gray-50 dark:hover:bg-gray-600"
                            type="button"
                            onClick={handleCancel}
                        >
                            Cancel
                        </button>
                        <button
                            className="px-density-md py-density-sm text-sm font-medium text-white bg-blue-600 hover:bg-blue-700 disabled:bg-gray-400 disabled:cursor-not-allowed rounded-md"
                            type="button"
                            onClick={handleSave}
                        >
                            Save
                        </button>
                    </div>
                </form>
            ) : (
                <div className="flex flex-wrap gap-2 p-3">
                    {tags.map((tag) => {
                        return (
                            <nve-tag key={tag} color="blue-cobalt">
                                <span
                                    nve-text="body sm"
                                    style={{ fontFamily: 'monospace' }}
                                >
                                    {tag}
                                </span>
                            </nve-tag>
                        )
                    })}
                    <button
                        className="inline-flex items-center p-1 text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200 rounded hover:bg-gray-100 dark:hover:bg-gray-700"
                        type="button"
                        onClick={() => {
                            setEditMode(true)
                        }}
                        title="Edit tags"
                    >
                        <svg
                            className="w-4 h-4"
                            fill="none"
                            stroke="currentColor"
                            viewBox="0 0 24 24"
                            xmlns="http://www.w3.org/2000/svg"
                        >
                            <path
                                strokeLinecap="round"
                                strokeLinejoin="round"
                                strokeWidth={2}
                                d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"
                            />
                        </svg>
                    </button>
                </div>
            )}
        </div>
    )
}
