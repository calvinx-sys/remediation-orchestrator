// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { readFile, stat } from 'node:fs/promises'
import { gunzipSync, brotliDecompressSync } from 'node:zlib'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import process from 'node:process'
import { createServer, mergeConfig, normalizePath } from 'vite'

// Importing the helper must not run the standalone application's pnpm setup.
process.env.BUILD_WORKSPACE_DIRECTORY = '/unused-consumer-workspace'
delete process.env.PNPM_BIN
const { createFrontendConfig } =
    await import('@nvidia/remediation-orchestrator-frontend-app/vite')
delete process.env.BUILD_WORKSPACE_DIRECTORY

const directory = resolve(process.argv[2])
const packageDirectory = resolve(process.argv[3])
const manifest = JSON.parse(
    await readFile(resolve(directory, '.vite/manifest.json'), 'utf8')
)
for (const key of [
    'bundle.js',
    'global_web_components.ts',
    'charts/index.ts',
    'tailwind.css',
]) {
    assert.ok(
        manifest[key],
        `shared application entry must retain its key: ${key}`
    )
}
const entry = manifest['extensions/panel.tsx']
assert.ok(entry?.isEntry, 'the extension must have its configured manifest key')
const javascript = await readFile(resolve(directory, entry.file), 'utf8')
assert.match(javascript, /export\{[^}]*\bas Extension\b/)
assert.ok(manifest['extensions/status.mts']?.isEntry, '.mts entries must build')

async function stylesFor(key, seen = new Set()) {
    if (seen.has(key)) return ''
    seen.add(key)
    const chunk = manifest[key]
    assert.ok(chunk, `manifest import must exist: ${key}`)
    const imports = await Promise.all(
        (chunk.imports || []).map(function importedStyles(name) {
            return stylesFor(name, seen)
        })
    )
    const styles = await Promise.all(
        (chunk.css || []).map(function readStyles(path) {
            return readFile(resolve(directory, path), 'utf8')
        })
    )
    return [...imports, ...styles].join('\n')
}
assert.match(await stylesFor('extensions/panel.tsx'), /chart-legend/)
const tailwind = await readFile(
    resolve(directory, manifest['tailwind.css'].file),
    'utf8'
)
assert.match(
    tailwind,
    /z-index:\s*127/,
    'explicit consumer templates must be scanned'
)
assert.match(
    tailwind,
    /z-index:\s*129/,
    'extension TSX must be scanned automatically'
)
for (const selector of [
    '.ml-auto',
    '.space-y-1',
    '.select-none',
    '.text-orange-600',
    '.mb-density-lg',
    '.font-sans',
]) {
    assert.ok(
        tailwind.includes(selector),
        `shared markup style must be included: ${selector}`
    )
}
for (const license of ['themes/LICENSE.txt', 'third_party/clsx.LICENSE.txt']) {
    assert.ok(
        await readFile(
            resolve(packageDirectory, 'sdk/staticfiles', license),
            'utf8'
        )
    )
}

for (const template of [
    'modules/monitor/templates/node.html',
    'sdk/auth/templates/login.html',
    'sdk/onboarding/templates/tenant_detail.html',
    'modules/providerrecidivism/templates/provider_recidivism.html',
]) {
    assert.ok(
        await readFile(resolve(packageDirectory, template), 'utf8'),
        `shared template must be packaged: ${template}`
    )
}
for (const suffix of ['.gz', '.br']) {
    await assert.rejects(
        stat(resolve(directory, '.vite/manifest.json' + suffix)),
        { code: 'ENOENT' }
    )
}
const sharedAsset = resolve(directory, manifest['bundle.js'].file)
const bytes = await readFile(sharedAsset)
assert.deepEqual(gunzipSync(await readFile(sharedAsset + '.gz')), bytes)
assert.deepEqual(
    brotliDecompressSync(await readFile(sharedAsset + '.br')),
    bytes
)

const consumerRoot = dirname(fileURLToPath(import.meta.url))
const extension = resolve(consumerRoot, 'entries/extension.tsx')
const env = { command: 'serve', mode: 'test' }
const config = createFrontendConfig(env, { consumerRoot })
assert.equal(config.build.outDir, resolve(consumerRoot, 'dist'))
assert.notEqual(config.build.outDir, resolve(config.root, 'dist'))
assert.equal(
    createFrontendConfig(
        { command: 'build', mode: 'bundle-report' },
        { consumerRoot }
    ).build.outDir,
    resolve(consumerRoot, 'bundle-report-dist')
)
assert.equal(
    createFrontendConfig(env).build.outDir,
    resolve(process.cwd(), 'dist')
)
for (const name of ['bundle.js', 'timeline_utils.js', 'charts/index.ts']) {
    assert.throws(function sharedFileCollision() {
        createFrontendConfig(env, { entries: { [name]: extension } })
    }, /conflicts with a shared application file/)
}
for (const name of ['../panel.tsx', '/panel.tsx', 'panel.json']) {
    assert.throws(function invalidEntryName() {
        createFrontendConfig(env, { entries: { [name]: extension } })
    }, /relative JavaScript or TypeScript name/)
}
assert.throws(function relativeSource() {
    createFrontendConfig(env, { entries: { 'panel.tsx': 'extension.tsx' } })
}, /source must be absolute/)
assert.throws(function relativeRoot() {
    createFrontendConfig(env, { consumerRoot: './application' })
}, /must be absolute/)
assert.throws(function relativeTailwindSource() {
    createFrontendConfig(env, { tailwindSources: ['templates/*.html'] })
}, /Tailwind source must be absolute/)
assert.throws(function duplicateSource() {
    createFrontendConfig(env, {
        entries: {
            'first.tsx': extension,
            'second.tsx': `${consumerRoot}/entries/../entries/extension.tsx`,
        },
    })
}, /distinct sources: first.tsx and second.tsx/)
assert.throws(function sharedSourceAlias() {
    createFrontendConfig(env, {
        entries: { 'alias.js': config.build.rollupOptions.input.bundle },
    })
}, /distinct sources: bundle and alias.js/)

const server = await createServer(
    mergeConfig(
        createFrontendConfig(env, {
            consumerRoot,
            entries: { 'extensions/panel.tsx': extension },
        }),
        {
            configFile: false,
            cacheDir: resolve(process.env.TEST_TMPDIR, 'vite-cache'),
            optimizeDeps: { noDiscovery: true, include: [] },
            server: { host: '127.0.0.1', port: 0 },
        }
    )
)
try {
    await server.listen()
    const address = server.httpServer.address()
    const origin = `http://127.0.0.1:${address.port}`
    const response = await globalThis.fetch(`${origin}/extensions/panel.tsx`)
    assert.equal(
        response.status,
        200,
        'stable extension names must work in development'
    )
    assert.match(await response.text(), /function Extension/)

    const stylesheet = await globalThis.fetch(`${origin}/tailwind.css?direct`)
    assert.equal(
        stylesheet.status,
        200,
        'shared stylesheets must work in development'
    )
    const font = (await stylesheet.text()).match(
        /url\(["']?(\/[^"')\s]+\.woff2)/
    )
    assert.ok(font, 'the shared stylesheet must reference its fonts')
    assert.equal((await globalThis.fetch(`${origin}${font[1]}`)).status, 200)

    const extensionStyles = await globalThis.fetch(
        `${origin}/@fs${normalizePath(resolve(consumerRoot, 'entries/extension.css'))}?direct`
    )
    assert.equal(extensionStyles.status, 200)
    const extensionCss = await extensionStyles.text()
    const asset = extensionCss.match(
        /url\(["']?([^"')\s]+marker\.svg[^"')\s]*)/
    )
    assert.ok(asset, 'the consumer stylesheet must reference its sibling asset')
    const assetResponse = await globalThis.fetch(new URL(asset[1], origin))
    assert.equal(
        assetResponse.status,
        200,
        'CSS assets outside the entry folder must be served'
    )
    assert.match(await assetResponse.text(), /<svg/)
} finally {
    await server.close()
}

// This report was built with consumerRoot in a subdirectory of the action cwd.
const reportDirectory = resolve(process.argv[4])
assert.match(
    await readFile(resolve(reportDirectory, 'stats.html'), 'utf8'),
    /<html/
)
