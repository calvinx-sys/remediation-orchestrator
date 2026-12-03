# Frontend Architecture

Statics are built with [Vite](https://vite.dev/guide/) — configuration lives in [`vite.config.ts`](vite.config.ts).

Client-side JS is a mix: some pages use **vanilla JS/TS** (e.g. [`bundle.js`](bundle.js), [`charts/`](charts/)), while others use **React** (e.g. [`maestro_repl.jsx`](maestro_repl.jsx)). Prefer using HTML/CSS/vanilla JS/TS over React unless requiring highly interactive components.

Pages are server-rendered via Go's `html/template`, served by the backend binary ([`//cmd/maestro`](../../cmd/maestro/)). The shared layout and template helpers live in [`htmlutil/`](../../sdk/htmlutil/) ([`layout.html`](../../sdk/htmlutil/layout/layout.html)). Individual page templates live alongside their module (e.g. `modules/*/templates/`).

### NVIDIA Elements

UI components use [NVIDIA Elements](https://github.com/NVIDIA/elements) (`nve-*` web components). These are registered globally in [`global_web_components.ts`](global_web_components.ts) and available in any template without additional imports. Consult the installed component definitions and types when writing frontend code.

## Development

Start the Vite dev server:

```sh
bazel run //sdk/staticfiles:dev
```

**Docker Compose (maestro-vite service)**  
When Remediation Orchestrator runs on the host, you can use the **maestro-vite** service in [`docker-compose.yml`](../../docker-compose.yml) so you don't run the dev server manually. It is **optional** (profile `frontend`): it does not start with a plain `up`. Run from repo root:

```sh
# Start dependencies only (no Vite)
docker compose -f docker-compose.yml up

# Start dependencies and maestro-vite
docker compose -f docker-compose.yml --profile frontend up
```

- The container mounts the workspace and your `~/.npmrc` (for private registry auth). It runs `pnpm install` then Vite.
- **Env vars** are passed through from the host; defaults apply when unset:
  - `MAESTRO_FRONTEND_DEV_SERVER_HOST` (default: `localhost`) — host for the Vite server (CORS and Remediation Orchestrator's dev server URL).
  - `MAESTRO_FRONTEND_DEV_SERVER_PORT` (default: `5173`) — port for the Vite server.
  - `VITE_CORS_ORIGIN` (optional) — origin(s) to allow for CORS, e.g. `http://myhost:6787` or comma-separated list. If unset, `localhost` and `127.0.0.1` with any port are allowed.
- Set the same `MAESTRO_FRONTEND_DEV_SERVER_*` (or rely on defaults) where you run Remediation Orchestrator so the backend points at the Vite container.
- To apply changed env vars to the container, recreate only the Vite service:  
  `docker compose -f docker-compose.yml up -d --force-recreate maestro-vite`

The Remediation Orchestrator Go backend must be running simultaneously (e.g. via `ibazel`). The backend detects the dev server via `MAESTRO_FRONTEND_DEV_SERVER_PORT` (see [`config.go`](../../config/config.go)) and injects the Vite client into [`layout.html`](../../sdk/htmlutil/layout/layout.html). If the dev server isn't running, a red error banner appears in the browser.

In dev mode, Vite provides **HMR** (Hot Module Replacement) — CSS and React component changes reflect instantly without a full page reload. Non-HMR-eligible changes (e.g. vanilla JS/TS) trigger a full reload automatically. Source maps are enabled by default for in-browser debugging.

## Production Build

```sh
bazel build //sdk/staticfiles:frontend
```

The prod build differs from dev in several ways:

- **Output**: hashed filenames under `dist/assets/` resolved at runtime via Vite's [manifest](https://vite.dev/guide/backend-integration) (see [`manifest.go`](manifest.go), [`static.go`](static.go))
- **Compression**: gzip + brotli pre-compressed variants via `vite-plugin-compression2`
- **OCI layer**: the `dist/` tree is packaged into a separate OCI layer at `/var/static` (see [`static_layer` in `BUILD.bazel`](../../cmd/maestro/BUILD.bazel)), keeping it independent of the Go binary layer
- **Bundle analysis**: the regular build skips it because calculating per-module gzip and Brotli sizes adds substantial build time. `show-bundle-report` builds a separate analyzed bundle and opens the report:

  ```sh
  bazel run //sdk/staticfiles:show-bundle-report
  ```

### Testing the prod bundle locally

Use `docker-compose-maestro.yml` to run the full OCI image against local dependencies:

```sh
bazel run //cmd/maestro:maestro.image.local_load
docker compose -f docker-compose.yml -f docker-compose-maestro.yml up maestro
# Visit http://localhost:6887
```

See [`docker-compose-maestro.yml`](../../docker-compose-maestro.yml) for details.

## UI Tests

UI tests (Playwright) always run against the **production build**, not the dev server. The test harness sets `staticfiles.StaticDir` to the built `dist/` artifact. Tests and config live in [`ui-test/`](../../ui-test/):

```sh
bazel test //ui-test/tests:ui-test
```

## Reusing frontend components

`//sdk/staticfiles:package` builds the source package
`@nvidia/remediation-orchestrator-frontend` from the consuming workspace's pinned
Remediation Orchestrator revision. No npm publication is needed. The package
contains reusable components, their styles and types, and the custom time picker.
Application entry points, analytics, editor themes, and Vite build tooling stay
outside this package.

Link it from the consuming Bazel package:

```starlark
load("@aspect_rules_js//npm:defs.bzl", "npm_link_package")

npm_link_package(
    name = "node_modules/@nvidia/remediation-orchestrator-frontend",
    root_package = "path/to/application",
    src = "@nv_maestro//sdk/staticfiles:package",
)
```

Replace `@nv_maestro` with the dependency's module name. Include the link in the
consumer's Vite and TypeScript inputs. The package supplies internal component
dependencies. The consumer supplies its build tools and its own `react`,
`react-dom`, and `chart.js` instances. These shared dependencies must be available
at the consumer's root when using the deduplication configuration below.

Vite skips dependency tsconfigs, so explicitly select the automatic JSX transform:

```ts
import { defineConfig, type PluginOption } from 'vite'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
    esbuild: { jsx: 'automatic' },
    plugins: [tailwindcss() as PluginOption],
    resolve: { dedupe: ['react', 'react-dom', 'chart.js'] },
})
```

Use named package exports:

```tsx
import '@nvidia/remediation-orchestrator-frontend/register'
import '@nvidia/remediation-orchestrator-frontend/styles.css'
import { TagsInput } from '@nvidia/remediation-orchestrator-frontend/components/TagsInput'
import ThemeSwitcher from '@nvidia/remediation-orchestrator-frontend/components/ThemeSwitcher'
import { ChartLegend } from '@nvidia/remediation-orchestrator-frontend/components/charts/ChartLegend'
import { BarChart, ScatterChart } from '@nvidia/remediation-orchestrator-frontend/charts'
import { formatBound } from '@nvidia/remediation-orchestrator-frontend/chart-utils'
import type { LegendDataset } from '@nvidia/remediation-orchestrator-frontend/chart-types'
import { useAbortableFetch, useUrlSyncedState } from '@nvidia/remediation-orchestrator-frontend/hooks'
```

`components/*` exposes JSX controls, including individual chart components.
`charts` is the React chart barrel; `chart-utils` and `chart-types` provide its
helpers and types. These exports refer to `components/charts`, independently of
the application's older non-React `charts/` implementation. `hooks` exposes the
shared fetch and URL-state hooks.

These components run in a browser with a DOM. Import `register` once before
mounting controls to register the required NVIDIA Elements and `time-range-picker`
custom elements. It does not initialize Maestro globals or load its application
bundle. Each chart registers its required Chart.js scales and elements, including
the date adapter for time axes. `ThemeSwitcher` publishes `theme-changed` so chart
colors update when the theme changes.

Include `@nvidia/remediation-orchestrator-frontend/types` in TypeScript's
`compilerOptions.types` for the custom-element JSX declarations. Declaration
imports do not perform runtime registration.

`TagsInput` enables suggestions only when both `suggestionsEndpoint` and `fetcher`
are supplied. TypeScript requires them as a pair; JavaScript callers missing
either get no suggestion requests. Supply the application client with its
authentication and tenant routing. Client identity changes do not refresh
suggestions; each request uses the latest committed client. When authentication
or tenant context changes, remount the control (for example, with a React `key`)
to clear its input and suggestions. `onDuplicateTag` is an optional notification
callback; without it, duplicate input is cleared silently. The main application's
adapter retains its existing tenant-aware client, suggestions endpoint, and
duplicate notifications.

`styles.css` includes the shared design-system styles and scans only component
sources for Tailwind utilities. Add explicit Tailwind `@source` directives for
your application's templates. The package does not include application-wide
styles or the third-party editor themes and their assets.

`//sdk/frontend_consumer` is an isolated consumer example. Its bundle test checks
component CSS, generated Tailwind utilities, and package contents; the typecheck
covers the chart barrel and hooks. The runtime test mounts compiled components
and checks theme and suggestion interactions without Maestro globals. Separate
chart entries and Jest files verify registration without another chart sharing
the registry. A dependency test checks bare imports against the package store,
without relying on Vite's fallback to root dependencies. A manual
Chromium test also renders categorical and time-axis charts and exercises custom
component registration:

```sh
bazel test //sdk/frontend_consumer:browser_test --test_env=CHROME_BIN=/path/to/chromium
```


## Extending the shared application

Use `//sdk/staticfiles:application_package` when building the complete shared
application with additional frontend entries. It provides a separate source
package, `@nvidia/remediation-orchestrator-frontend-app`. The component package
above remains independent of application entries, templates, and build tools.
Both packages come from the same pinned Remediation Orchestrator revision.

```starlark
npm_link_package(
    name = "node_modules/@nvidia/remediation-orchestrator-frontend-app",
    root_package = "path/to/application",
    src = "@nv_maestro//sdk/staticfiles:application_package",
)
```

The application package supplies sources and templates. Consumers provide the
full application's npm dependencies by adding `FRONTEND_NPM_DEPS` from
`@nv_maestro//sdk/staticfiles:frontend_deps.bzl` to their Vite and development
server inputs. Use the versions from the same pinned revision. Explicit consumer
links also work in Bazel runfiles across repository boundaries. Link the component
package separately when importing shared controls.

```ts
import { defineConfig } from 'vite'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createFrontendConfig } from '@nvidia/remediation-orchestrator-frontend-app/vite'

const directory = dirname(fileURLToPath(import.meta.url))

export default defineConfig(function applicationConfig(env) {
    return createFrontendConfig(env, {
        consumerRoot: directory,
        entries: {
            'extensions/status.tsx': resolve(directory, 'src/status.tsx'),
        },
        tailwindSources: [resolve(directory, 'templates/**/*.html')],
    })
})
```

`consumerRoot` is an absolute application directory, defaulting to the process's
working directory. Output goes to its `dist/` directory (`bundle-report-dist/`
in bundle-report mode), and its development assets are allowed by the server.
The shared application remains Vite's source root to preserve existing manifest
keys. The standalone configuration supplies its own source directory as both
roots, preserving its output locations and development setup.

Entry values and Tailwind source paths must be absolute. Entry names are relative
JavaScript or TypeScript filenames, including `.mts` and `.cts`. They cannot
shadow existing shared files or reuse another entry's source. Entry directories
are scanned automatically for Tailwind classes; use `tailwindSources` for other
templates or source directories, including globs.

Shared manifest keys such as `bundle.js` and `charts/index.ts` remain unchanged.
Additional entries receive their configured names as manifest keys and dev-server
URLs, such as `/extensions/status.tsx`. The original manifest graph is retained
for stylesheet traversal. Use `staticEntry` for an entry that imports CSS.
Additional Vite settings can be supplied with `mergeConfig`.

Component, chart, and hook imports from the component package resolve to the
application's own sources, so extensions share the same component instances.

Include the package links, consumer sources, CSS assets, and every template
matched by `tailwindSources` in the consumer's Bazel inputs. Package metadata is
generated during the build; no dependency manifest edits or npm publication are
needed. Importing the helper does not run standalone pnpm setup.

`//sdk/frontend_application_consumer:extension_test` checks the combined production
manifest, extension and shared styles, validation failures, development entries,
and theme/consumer asset serving. Its build uses the default output directory;
`typecheck_test` checks the exported helper declarations and `.mts` entries.
The consumer build also checks that shared components and hooks are bundled once.
The expensive bundle-report build and its output-location check run explicitly:

```sh
bazel test //sdk/frontend_application_consumer:bundle_report_test
```
