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
