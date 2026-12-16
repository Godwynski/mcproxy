---
type: object
cluster: surfaces
universe: live
status: verified
verified_date: 2026-12-16
entity: internal/launcher/server.go
description: Local HTTP API and embedded vanilla-JS World Launcher SPA at 127.0.0.1:8787
---

# World Launcher (`internal/launcher`, `internal/launcher/web/`)

The **World Launcher** (`internal/launcher`) is the loopback-only HTTP server and embedded vanilla-JS single-page app (`//go:embed web`) served at `http://127.0.0.1:8787/` when `proxy.exe` is started with `-launcher`.

## Why this shape

`launcher` depends only on narrow Go interfaces (`realmDirectory`, `device`, `RuntimeProvider`, `hackController`, `liveProvider`, `autoBuildProvider`, `healthProvider`) rather than importing `proxy.Proxy` concrete internals, making every endpoint unit-testable with fakes. All frontend assets (`index.html`, `core.js`, `ui.js`, `home.js`, `jobs.js`, `mods.js`, `map.js`, `system.js`, `autobuild.js`, `binds.js`, `connection-doctor.js`, `end-cities.js`) are compiled into `proxy.exe` via `embed.FS` with no build step, and tested with Node/Vitest `.mjs` tests.

## Shape

- Five views (plan: `docs/plans/2026-12-16-launcher-ux-overhaul.md`): **Home** (`home.js`: Join card or in-game state, Running strip, Quick row of pinned modules/jobs, Activity), **Modules** (`mods.js`: switches only; job-backed rows link to Jobs), **Jobs** (`jobs.js`: one panel per task incl. AutoBuild `#job-build` and Macros), **Map** (`map.js`), **System** (`system.js`: Chat, Keys, Logs, Settings, generated Help).
- Split workspace: `ui.js` moves the `#view-*` sections into 1 to 3 panes. The layout rules (`normalizeLayout`, `placeView`, `openView`, `dragSizes`, `VIEW_ALIASES` migration of old names) live in `internal/launcher/web/core.js` and are tested in `ui_core_test.mjs`. Visibility is checked per view with `isViewVisible(name)`; a Jobs panel with `isJobVisible(id)`. The layout is saved under localStorage `ui.layout`.
- `ui.js` owns the shared polls: `/api/health` (2 s; `running_jobs`, `feed_seq`, `chat_seq` drive the pill, badges and Running strip), `/api/modules` (2.5 s), `/api/live` (1 s, only while Home or Jobs is visible), and `/api/feed` / `/api/chat` fetched only when their counter moves (`onFeed`, `onChat`, `onLive`).
- Shell routes: `/`, `/modules`, `/jobs`, `/map`, `/system` (plus legacy aliases `/play`, `/mods`, `/more`, `/autobuild`, `/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html`, `/settings`).
- `/api/health` (`internal/launcher/health.go:27-52`) adds `running_jobs` (from `hack.LiveState.Jobs`, plus `cut` from the proxy), `feed_seq` and `chat_seq` (`activityProvider`).
- Core APIs (`internal/launcher/server.go:203-229`): `/api/realms`, `/api/worlds`, `/api/status`, `/api/health`, `/api/modules`, `/api/logs`, `/api/realm/play`, `/api/world/play`, `/api/minecraft/open`, `/api/bridge/recover`, `/api/hack/toggle`, `/api/hack/set`, `/api/command`, `/api/feed`, `/api/live`, `/api/presets`, `/api/targets`, `/api/players`, `/api/chat*`, `/api/macros*`, `/api/binds`, `/api/shutdown`.
- Sub-routers: `autobuild_api.go` (`/api/autobuild/*`), `world_api.go` (`/api/map*`, `/api/world/waypoints*`), `end_cities.go` (End City seed finder).
- Strict JSON decoding (`decode` at `internal/launcher/server.go:612-620`): requires `application/json`, `DisallowUnknownFields()`, 1 KiB body cap on standard POSTs.

Citations: `internal/launcher/server.go:29-72`, `internal/launcher/server.go:185-231`, `internal/launcher/server.go:612-620`, `internal/launcher/health.go:12-52`, `internal/launcher/autobuild_api.go:25-31`, `internal/hack/livestate.go:10-40`.

## Connected to

- **owns:** `internal/launcher/web/*` SPA, HTTP handlers, `LogBuffer` (`logs.go`), `EndCities` calculator (`end_cities.go`)
- **owned-by:** `cmd/proxy/main.go:210-258` (requires `listen_transport: "nethernet"`)
- **joins:** [../relay/proxy.md](../relay/proxy.md), [../relay/target.md](../relay/target.md) (`RealmDirectory`), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`MuMu`), [module-catalog.md](module-catalog.md), [../modules/autobuilder.md](../modules/autobuilder.md), [../world-view/worldmap.md](../world-view/worldmap.md), [../world-view/social.md](../world-view/social.md)
- **looks-like-but-is-not:** `cmd/proxy/control.go` (minimal `-control` `POST /api/command` server used only by scripted non-Realm tests)

## If you change this

- **Hits:** `internal/launcher/*_test.go`, view pollers that call `isViewVisible` / `isJobVisible` (`map.js`, `autobuild.js`, `system.js`, `home.js`, `jobs.js`), `internal/launcher/*_test.mjs` (UI tests), `README.md` (World Launcher view table), `JOBS` in `core.js` (must match the `running_jobs` ids from `hack.Manager.runningJobsLocked`), `scripts/start.ps1` (polls `http://$Launcher/` for readiness)
- **Does not hit:** `internal/xray/` or `internal/miner/` directly (UI sends dot-commands or calls `Proxy` bridges)

## Surfaces

| Surface | Role |
|---|---|
| Local browser (`http://127.0.0.1:8787/`) | user control panel designed to sit beside MuMu |
| `scripts/start.ps1` | polls `http://127.0.0.1:8787/` to verify startup readiness |
| `POST /api/shutdown` | triggers graceful `Proxy.Shutdown` |

## See

- Source: `internal/launcher/server.go`, `internal/launcher/health.go`, `internal/launcher/world_api.go`, `internal/launcher/autobuild_api.go`, `internal/launcher/presets_api.go`, `internal/launcher/binds_api.go`, `internal/launcher/macro_api.go`, `internal/launcher/social_api.go`
