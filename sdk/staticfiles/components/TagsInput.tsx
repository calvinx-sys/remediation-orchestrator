// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import React, {
    useState,
    useCallback,
    useEffect,
    useLayoutEffect,
    useRef,
} from 'react'
import { createPortal } from 'react-dom'

// Tag validation utilities
export const TAG_MAX_LENGTH = 128
export const tagFormatRegex = /^[A-Za-z0-9._-]+(:[A-Za-z0-9._-]+)?$/

const codeSnippetStyle: React.CSSProperties = {
    padding: '0 var(--nve-ref-space-xs)',
    borderRadius: 'var(--nve-ref-border-radius-sm)',
    background: 'var(--nve-sys-layer-floating-background)',
    fontFamily: 'monospace',
}

const invalidTagTooltip = (
    <>
        Format: single word (e.g. testing) or key:value (e.g. provider:aws). Use
        only letters, numbers, and <code style={codeSnippetStyle}>_</code>{' '}
        <code style={codeSnippetStyle}>.</code>{' '}
        <code style={codeSnippetStyle}>-</code> without spaces. Key and value
        cannot be empty or only dots. Max {TAG_MAX_LENGTH} characters allowed.
    </>
)

export function getTagError(tag: string): string | null {
    const t = tag.trim()
    if (t.length === 0) return `Tag must not be empty`
    if (t.length > TAG_MAX_LENGTH)
        return `Tag must be ${TAG_MAX_LENGTH} characters or fewer`

    // Check for whitespace
    if (/\s/.test(t)) return `Tag must not contain spaces`

    // Check for multiple colons
    const colonCount = (t.match(/:/g) || []).length
    if (colonCount > 1) return `Tag must have at most one ":" separator`

    // Check for invalid characters
    for (const ch of t) {
        if (ch !== ':' && !/[A-Za-z0-9_.-]/.test(ch)) {
            return `Tag contains invalid character "${ch}" -- only letters, numbers, _ . - are allowed`
        }
    }

    // Check empty key/value around colon
    if (t.startsWith(':')) return `Tag key must not be empty`
    if (t.endsWith(':')) return `Tag value must not be empty`

    // Check dots-only key or value
    const parts = t.split(':')
    for (const part of parts) {
        if (/^\.+$/.test(part))
            return `Tag segments must not be composed of only "." characters`
    }

    // Final catch-all: must match the canonical format regex
    if (!tagFormatRegex.test(t)) return `Tag must match ${tagFormatRegex}`

    return null
}

export function isTagValid(tag: string): boolean {
    return getTagError(tag) === null
}

/** Closable nve-tag; listens for NVE `close` when onRemove is set. */
function ClosableTagPill({
    tag,
    onRemove,
}: {
    tag: string
    onRemove?: () => void
}) {
    const ref = useRef<HTMLElement>(null)

    useEffect(() => {
        const el = ref.current
        if (!el || !onRemove) {
            return
        }
        const handler = () => onRemove()
        el.addEventListener('close', handler)
        return () => el.removeEventListener('close', handler)
    }, [onRemove])

    return (
        <nve-tag ref={ref} color="blue-cobalt" closable={Boolean(onRemove)}>
            <span nve-text="body sm" style={{ fontFamily: 'monospace' }}>
                {tag}
            </span>
        </nve-tag>
    )
}

const dangerTextStyle: React.CSSProperties = {
    color: 'var(--nve-ref-color-red-tomato-800)',
}

const tooltipPanelStyle: React.CSSProperties = {
    borderRadius: 'var(--nve-ref-border-radius-md)',
    padding: 'var(--nve-ref-space-sm) var(--nve-ref-space-md)',
    textAlign: 'left',
    fontSize: 'var(--nve-ref-font-size-100)',
    maxWidth: 'min(20rem, calc(100vw - 2rem))',
    width: 'max-content',
    maxHeight: 'calc(100vh - 2rem)',
    overflowY: 'auto',
    // Opaque surface (floating token is often translucent over content)
    background: 'var(--nve-sys-layer-container-background)',
    color: 'var(--nve-sys-color-on-surface)',
    border: '1px solid var(--nve-ref-border-color)',
    boxShadow: 'var(--nve-sys-shadow-popover, 0 4px 24px rgba(0, 0, 0, 0.12))',
}

/** Suggestions use the caller's authenticated, routed client. Changing the
 * client's identity does not refresh suggestions. Remount the control when
 * switching authentication or tenant context to reset suggestion state. */
export type TagsSuggestionsProps =
    | { suggestionsEndpoint: string; fetcher: typeof fetch }
    | { suggestionsEndpoint?: undefined; fetcher?: undefined }

// Tags Input Component - reusable across modules
export type TagsInputProps = {
    /** Called after clearing duplicate input; omitted callbacks leave duplicates silent. */
    onDuplicateTag?: () => void
    tags: string[]
    setTags: (tags: string[]) => void
    focusInput?: boolean // set true to focus the text input when the component is mounted
    // Optional customization props for reuse across modules
    showCard?: boolean // whether to wrap in a card with header (default: true)
    /** When true and showCard=false, show the "Tags" label above the input. */
    showLabel?: boolean
    helpText?: string // custom help text below the input
    onTagsChange?: (tags: string[]) => void // callback when tags change (for form integration)
    required?: boolean // whether the field is required (shows red asterisk)
    error?: boolean // whether to show error state (red border)
    validateTag?: (tag: string) => string | null // custom tag validation function; returns error message or null (defaults to getTagError)
    invalidTagTooltip?: React.ReactNode // custom tooltip content when tag is invalid
    maxTags?: number // maximum number of tags allowed
    /** When true, hide the input row (autocomplete + Add button). Existing
     * tag pills stay closable so the consumer can clear filters. */
    filterOnly?: boolean
} & TagsSuggestionsProps

export const TagsInput = ({
    tags,
    setTags,
    focusInput = false,
    suggestionsEndpoint = '',
    fetcher,
    onDuplicateTag,
    showCard = true,
    showLabel = false,
    helpText = suggestionsEndpoint
        ? 'Add tags to organize and filter. Start typing to see suggestions.'
        : 'Add tags to organize and filter.',
    onTagsChange,
    required = false,
    error = false,
    validateTag = getTagError,
    invalidTagTooltip: tooltipContent = invalidTagTooltip,
    maxTags,
    filterOnly = false,
}: TagsInputProps) => {
    const fetcherRef = useRef(fetcher)
    useLayoutEffect(
        function publishClient() {
            fetcherRef.current = fetcher
        },
        [fetcher]
    )
    const [newTag, setNewTag] = useState<string>('')
    const [addButtonHovered, setAddButtonHovered] = useState(false)
    const addButtonAnchorRef = useRef<HTMLSpanElement>(null)
    const [addTooltipPlacement, setAddTooltipPlacement] = useState<{
        bottom: number
        right: number
    } | null>(null)

    const atLimit = maxTags !== undefined && tags.length >= maxTags
    const currentTagError = validateTag(newTag.trim())
    const isCurrentTagValid =
        !atLimit && newTag.trim().length > 0 && currentTagError === null
    const showErrorBorder =
        error && tags.length === 0 && newTag.trim().length === 0
    const showAddDisabledTooltip = !isCurrentTagValid && addButtonHovered

    useLayoutEffect(() => {
        if (!showAddDisabledTooltip) {
            setAddTooltipPlacement(null)
            return
        }
        const el = addButtonAnchorRef.current
        if (!el) {
            return
        }
        const margin = 8
        const update = () => {
            const r = el.getBoundingClientRect()
            setAddTooltipPlacement({
                bottom: window.innerHeight - r.top + margin,
                right: window.innerWidth - r.right,
            })
        }
        update()
        window.addEventListener('scroll', update, true)
        window.addEventListener('resize', update)
        return () => {
            window.removeEventListener('scroll', update, true)
            window.removeEventListener('resize', update)
        }
    }, [showAddDisabledTooltip])

    const nveInputStyle: Record<string, string | number> =
        atLimit || showErrorBorder
            ? {
                  width: '100%',
                  flex: '1 1 auto',
                  minWidth: 0,
                  ...(atLimit ? { opacity: 0.65 } : {}),
                  ...(showErrorBorder
                      ? {
                            '--nve-input-border-color':
                                'var(--nve-ref-color-red-tomato-800)',
                        }
                      : {}),
              }
            : { width: '100%', flex: '1 1 auto', minWidth: 0 }

    // Notify parent when tags change (for form integration)
    useEffect(() => {
        if (onTagsChange) {
            onTagsChange(tags)
        }
    }, [tags, onTagsChange])

    // Fetch tag suggestions from the backend
    const getSuggestions = useCallback(
        async (prefix: string, signal: AbortSignal | null) => {
            // JavaScript callers can omit a required prop at runtime.
            const client = fetcherRef.current
            if (!suggestionsEndpoint || !client) {
                return []
            }

            if (!prefix || prefix.length === 0) {
                return []
            }

            try {
                const response = await client(
                    `${suggestionsEndpoint}?search=${encodeURIComponent(prefix)}&limit=10`,
                    { signal }
                )

                if (response.ok) {
                    const data = await response.json()
                    // don't include tags that are already added
                    return (data.tags || []).filter((tag: string) => {
                        return !tags.includes(tag)
                    })
                }
            } catch (err: any) {
                // Ignore abort errors
                if (err.name !== 'AbortError') {
                    console.error('Failed to fetch tag suggestions:', err)
                }
            }
            return []
        },
        [tags, suggestionsEndpoint]
    )

    const addTag = useCallback(
        (tag: string) => {
            const trimmedTag = tag.trim()
            if (trimmedTag.length === 0) return
            if (atLimit) return
            if (validateTag(trimmedTag) !== null) return
            if (tags.includes(trimmedTag)) {
                setNewTag('')
                onDuplicateTag?.()
                return
            }
            setTags([...tags, trimmedTag])
            setNewTag('')
        },
        [atLimit, tags, setTags, validateTag, onDuplicateTag]
    )

    const removeTag = (idx: number) => {
        return setTags(
            tags.filter((_, i) => {
                return i !== idx
            })
        )
    }

    const cardBorderStyle: React.CSSProperties | undefined = showErrorBorder
        ? {
              borderColor: 'var(--nve-ref-color-red-tomato-800)',
              borderWidth: '1px',
              borderStyle: 'solid',
          }
        : undefined

    // Help belongs inside nve-input as nve-control-message (slot messages); standalone it may not render.
    // In inline mode the help text adds vertical height that breaks row alignment
    // with TextFilter/SelectFilter — suppress it.
    const tagFieldHelpText =
        !showLabel &&
        helpText &&
        !(error && tags.length === 0 && newTag.trim().length === 0) &&
        !(newTag.trim().length > 0 && currentTagError !== null)
            ? helpText
            : undefined

    // Core input content (shared between card and non-card modes)
    const inputContent = (
        <>
            {/* Existing tags */}
            {tags.length > 0 && (
                <div
                    nve-layout="row gap:sm align:wrap"
                    style={{ marginBottom: 'var(--nve-ref-space-sm)' }}
                >
                    {tags.map((tag, index) => {
                        return (
                            <ClosableTagPill
                                key={`${tag}-${index}`}
                                tag={tag}
                                onRemove={() => {
                                    removeTag(index)
                                }}
                            />
                        )
                    })}
                </div>
            )}

            {/* Add new tag */}
            {!filterOnly && (
                <div nve-layout="row gap:sm align:vertical-stretch">
                    <AutocompleteInput
                        value={newTag}
                        onChange={(e: React.ChangeEvent<HTMLInputElement>) => {
                            return setNewTag(e.target.value)
                        }}
                        onSelect={addTag}
                        getSuggestions={getSuggestions}
                        data-testid="tags-input"
                        placeholder={
                            atLimit
                                ? `Maximum of ${maxTags} tags reached`
                                : 'Enter tag name'
                        }
                        nveInputStyle={nveInputStyle}
                        startFocused={focusInput && !atLimit}
                        disableSuggestions={
                            !suggestionsEndpoint || !fetcher || atLimit
                        }
                        disabled={atLimit}
                        controlHelpText={tagFieldHelpText}
                    />
                    <span
                        ref={addButtonAnchorRef}
                        style={{
                            position: 'relative',
                            display: 'inline-block',
                        }}
                        data-testid="tags-add-button-wrapper"
                        onMouseEnter={() => setAddButtonHovered(true)}
                        onMouseLeave={() => setAddButtonHovered(false)}
                    >
                        <nve-button
                            type="button"
                            onClick={() => {
                                return addTag(newTag)
                            }}
                            disabled={!isCurrentTagValid}
                            {...(isCurrentTagValid
                                ? { interaction: 'emphasis' as const }
                                : { container: 'flat' as const })}
                        >
                            Add
                        </nve-button>
                    </span>
                    {typeof document !== 'undefined' &&
                        showAddDisabledTooltip &&
                        addTooltipPlacement &&
                        createPortal(
                            <div
                                role="tooltip"
                                style={{
                                    position: 'fixed',
                                    zIndex: 100000,
                                    bottom: addTooltipPlacement.bottom,
                                    right: addTooltipPlacement.right,
                                    pointerEvents: 'none',
                                }}
                            >
                                <div style={tooltipPanelStyle}>
                                    {atLimit
                                        ? `Maximum of ${maxTags} tags reached. Remove a tag to add a new one.`
                                        : tooltipContent}
                                </div>
                            </div>,
                            document.body
                        )}
                </div>
            )}
            {error && tags.length === 0 && newTag.trim().length === 0 && (
                <nve-alert
                    status="danger"
                    style={{
                        marginTop: 'var(--nve-ref-space-sm)',
                        width: '100%',
                    }}
                >
                    <span nve-text="body sm">Please add one or more tags</span>
                </nve-alert>
            )}
            {newTag.trim().length > 0 && currentTagError !== null && (
                <p
                    nve-text="body sm"
                    style={{
                        ...dangerTextStyle,
                        marginTop: 'var(--nve-ref-space-sm)',
                    }}
                >
                    {currentTagError}
                </p>
            )}
        </>
    )

    // Return with or without card wrapper
    if (!showCard) {
        if (showLabel) {
            // Conflicting JSX intrinsic declarations from module-specific entrypoints
            // shadow @nvidia-elements/core's nve-input type and drop the layout prop. Use
            // createElement to bypass that JSX type check.
            return React.createElement(
                'nve-input',
                {
                    layout: 'vertical',
                    style: {
                        flex: '1 1 240px',
                        minWidth: 0,
                        maxWidth: '400px',
                    },
                },
                <label key="label">
                    Tags
                    {required && (
                        <span
                            style={{
                                color: 'var(--nve-ref-color-red-tomato-800)',
                                marginLeft: 'var(--nve-ref-space-xs)',
                            }}
                        >
                            *
                        </span>
                    )}
                </label>,
                inputContent
            )
        }
        return (
            <div nve-layout="column gap:sm" style={{ width: '100%' }}>
                {inputContent}
            </div>
        )
    }

    return (
        <nve-card
            data-testid="tags-section"
            style={{ width: '100%', ...cardBorderStyle }}
        >
            <nve-card-header>
                <div nve-layout="row gap:sm align:vertical-center">
                    <nve-icon name="tag" size="sm" />
                    <h2 nve-text="label lg emphasis">
                        Tags
                        {required && (
                            <span
                                style={{
                                    color: 'var(--nve-ref-color-red-tomato-800)',
                                    marginLeft: 'var(--nve-ref-space-xs)',
                                }}
                            >
                                *
                            </span>
                        )}
                    </h2>
                </div>
            </nve-card-header>
            <nve-card-content>{inputContent}</nve-card-content>
        </nve-card>
    )
}

// Autocomplete text input with optional suggestion dropdown (NVE field shell).
type AutocompleteInputProps = {
    value: string
    onChange: (e: React.ChangeEvent<HTMLInputElement>) => void
    onSelect: (value: string) => void
    getSuggestions: (prefix: string, signal: AbortSignal) => Promise<string[]>
    placeholder?: string
    nveInputStyle?: Record<string, string | number>
    autoComplete?: string
    startFocused?: boolean
    disableSuggestions?: boolean // when true, behaves as a simple input without autocomplete
    disabled?: boolean
    'data-testid'?: string
    /** Shown inside nve-input as nve-control-message (must be slotted there to display). */
    controlHelpText?: string
}

function AutocompleteInput({
    value,
    onChange,
    onSelect,
    getSuggestions,
    placeholder = '',
    nveInputStyle,
    autoComplete = 'off',
    startFocused = false,
    disableSuggestions = false,
    'data-testid': dataTestId,
    disabled = false,
    controlHelpText,
    ...inputProps
}: AutocompleteInputProps) {
    const [suggestions, setSuggestions] = useState<string[]>([])
    const [showSuggestions, setShowSuggestions] = useState(false)
    const [selectedIndex, setSelectedIndex] = useState(-1)
    const [isLoading, setIsLoading] = useState(false)
    const inputRef = useRef<HTMLInputElement>(null)
    const suggestionsRef = useRef<HTMLElement>(null)
    const abortControllerRef = useRef<AbortController>(null)

    // Fetch suggestions with abort controller
    const fetchSuggestions = useCallback(
        async (inputValue: string | null) => {
            // Skip if suggestions are disabled
            if (disableSuggestions) {
                return
            }

            // Cancel any pending request
            if (abortControllerRef.current) {
                abortControllerRef.current.abort()
            }

            if (!inputValue || inputValue.length === 0) {
                setSuggestions([])
                setShowSuggestions(false)
                return
            }

            // Create new abort controller for this request
            abortControllerRef.current = new AbortController()
            setIsLoading(true)

            try {
                const results = await getSuggestions(
                    inputValue,
                    abortControllerRef.current.signal
                )
                setSuggestions(results || [])
                setShowSuggestions((results || []).length > 0)
                setSelectedIndex(-1)
            } catch (err: any) {
                // Ignore abort errors
                if (err.name !== 'AbortError') {
                    console.error('Failed to fetch suggestions:', err)
                }
            } finally {
                setIsLoading(false)
            }
        },
        [getSuggestions, disableSuggestions]
    )

    // Debounced fetch suggestions
    useEffect(() => {
        const timer = setTimeout(() => {
            fetchSuggestions(value)
        }, 300)

        return () => {
            clearTimeout(timer)
        }
    }, [value, fetchSuggestions])

    // Close suggestions when clicking outside
    useEffect(() => {
        const handleClickOutside = (event: MouseEvent) => {
            const target = event.target as Node
            if (
                suggestionsRef.current &&
                !suggestionsRef.current.contains(target) &&
                inputRef.current &&
                !inputRef.current.contains(target)
            ) {
                setShowSuggestions(false)
            }
        }

        document.addEventListener('mousedown', handleClickOutside)
        return () => {
            document.removeEventListener('mousedown', handleClickOutside)
        }
    }, [])

    const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
        if (showSuggestions && suggestions.length > 0) {
            if (e.key === 'ArrowDown') {
                e.preventDefault()
                setSelectedIndex((prev) => {
                    return Math.min(prev + 1, suggestions.length - 1)
                })
            } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setSelectedIndex((prev) => {
                    return Math.max(prev - 1, -1)
                })
            } else if (e.key === 'Enter') {
                e.preventDefault()
                if (selectedIndex >= 0) {
                    onSelect(suggestions[selectedIndex])
                    setShowSuggestions(false)
                } else {
                    onSelect(value)
                }
            } else if (e.key === 'Escape') {
                setShowSuggestions(false)
                setSelectedIndex(-1)
            }
        } else if (e.key === 'Enter') {
            e.preventDefault()
            onSelect(value)
        }
    }

    const handleSuggestionClick = (suggestion: string) => {
        onSelect(suggestion)
        setShowSuggestions(false)
        inputRef.current?.focus()
    }

    useEffect(() => {
        if (startFocused) {
            inputRef.current?.focus()
        }
    }, [startFocused])

    // Portal-anchored dropdown rect, recomputed while open so scroll/resize
    // tracks the input. Portaling escapes ancestor overflow:hidden (nve-card)
    // and z-index stacking contexts that clip an absolute-positioned dropdown.
    const [dropdownRect, setDropdownRect] = useState<{
        top: number
        left: number
        width: number
    } | null>(null)
    const dropdownOpen = showSuggestions && suggestions.length > 0
    useLayoutEffect(() => {
        if (!dropdownOpen) {
            setDropdownRect(null)
            return
        }
        const el = inputRef.current
        if (!el) return
        const update = () => {
            const r = el.getBoundingClientRect()
            setDropdownRect({
                top: r.bottom + 4,
                left: r.left,
                width: r.width,
            })
        }
        update()
        window.addEventListener('scroll', update, true)
        window.addEventListener('resize', update)
        return () => {
            window.removeEventListener('scroll', update, true)
            window.removeEventListener('resize', update)
        }
    }, [dropdownOpen])

    const dropdownStyle: Record<string, string | number> = {
        position: 'fixed',
        zIndex: 1000,
        top: dropdownRect?.top ?? 0,
        left: dropdownRect?.left ?? 0,
        width: dropdownRect?.width ?? 0,
        background: 'var(--nve-sys-layer-container-background)',
        border: '1px solid var(--nve-ref-border-color)',
        borderRadius: 'var(--nve-ref-border-radius-sm)',
        maxHeight: '15rem',
        overflowY: 'auto',
        boxShadow:
            'var(--nve-sys-shadow-dropdown, 0 4px 16px rgba(0, 0, 0, 0.1))',
    }

    return (
        <div
            style={{
                position: 'relative',
                flex: 1,
                minWidth: 0,
            }}
        >
            <nve-input style={nveInputStyle}>
                <input
                    ref={inputRef}
                    type="text"
                    value={value}
                    onChange={onChange}
                    onKeyDown={handleKeyDown}
                    onFocus={() => {
                        if (suggestions.length > 0) {
                            setShowSuggestions(true)
                        }
                    }}
                    placeholder={placeholder}
                    autoComplete={autoComplete}
                    disabled={disabled}
                    data-testid={dataTestId}
                    {...inputProps}
                />
                {controlHelpText ? (
                    <nve-control-message nve-text="body sm muted">
                        {controlHelpText}
                    </nve-control-message>
                ) : null}
            </nve-input>
            {isLoading && (
                <div
                    style={{
                        position: 'absolute',
                        right: 'var(--nve-ref-space-md)',
                        top: '50%',
                        transform: 'translateY(-50%)',
                        pointerEvents: 'none',
                    }}
                >
                    <nve-progress-ring size="xs" status="accent" />
                </div>
            )}
            {dropdownOpen &&
                dropdownRect &&
                typeof document !== 'undefined' &&
                createPortal(
                    <nve-menu ref={suggestionsRef} style={dropdownStyle}>
                        {suggestions.map((suggestion, index) => {
                            return (
                                <nve-menu-item
                                    key={suggestion}
                                    selected={index === selectedIndex}
                                    onClick={() => {
                                        return handleSuggestionClick(suggestion)
                                    }}
                                    style={{ fontFamily: 'monospace' }}
                                >
                                    {suggestion}
                                </nve-menu-item>
                            )
                        })}
                    </nve-menu>,
                    document.body
                )}
        </div>
    )
}
