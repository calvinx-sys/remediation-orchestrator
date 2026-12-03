// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/* global URL */
/** @type {import('eslint').Rule.RuleModule} */
export default {
    meta: {
        type: 'problem',
        docs: {
            description:
                'Require takeScreenshot() calls to cover each unique page.goto() destination in Playwright spec files',
        },
        messages: {
            noScreenshots:
                'No screenshot tests detected. You must have a `test` that calls `takeScreenshot` so that we have an up-to-date screenshot gallery in pull requests.',
            insufficientScreenshots:
                'Not enough screenshot coverage: found {{ gotoCount }} unique page.goto() destinations but only {{ screenshotCount }} takeScreenshot() call(s). Each distinct page should have a screenshot test. Pages visited: {{ urls }}',
        },
        schema: [],
    },
    create(context) {
        const uniqueGotos = new Set()
        let screenshotCount = 0

        return {
            CallExpression(node) {
                if (
                    node.callee.type === 'Identifier' &&
                    node.callee.name === 'takeScreenshot'
                ) {
                    screenshotCount++
                    return
                }

                if (!isPageGoto(node) || node.arguments.length === 0) {
                    return
                }

                const url = resolveStaticString(node.arguments[0])
                if (url != null) {
                    uniqueGotos.add(normalizeUrl(url))
                }
            },
            'Program:exit'(node) {
                if (screenshotCount === 0) {
                    context.report({ node, messageId: 'noScreenshots' })
                } else if (screenshotCount < uniqueGotos.size) {
                    context.report({
                        node,
                        messageId: 'insufficientScreenshots',
                        data: {
                            gotoCount: String(uniqueGotos.size),
                            screenshotCount: String(screenshotCount),
                            urls: [...uniqueGotos]
                                .map((u) => `'${u}'`)
                                .join(', '),
                        },
                    })
                }
            },
        }
    },
}

function isPageGoto(node) {
    return (
        node.callee.type === 'MemberExpression' &&
        node.callee.object.type === 'Identifier' &&
        node.callee.object.name === 'page' &&
        node.callee.property.type === 'Identifier' &&
        node.callee.property.name === 'goto'
    )
}

/** Strip query params and hash fragments so `/page?a=1` and `/page?b=2` dedupe to `/page`. */
function normalizeUrl(url) {
    try {
        return new URL(url, 'http://localhost').pathname
    } catch {
        return url
    }
}

/** Return the string value if the node is a static string, otherwise null. */
function resolveStaticString(node) {
    if (node.type === 'Literal' && typeof node.value === 'string') {
        return node.value
    }
    if (
        node.type === 'TemplateLiteral' &&
        node.expressions.length === 0 &&
        node.quasis.length === 1
    ) {
        return node.quasis[0].value.cooked
    }
    return null
}
