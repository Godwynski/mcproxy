---
type: object
cluster: surfaces
universe: live
status: current
verified_date: 2026-12-24
entity: internal/launcher/server.go
description: Local HTTP API and embedded vanilla-JS World Launcher SPA at 127.0.0.1:8787
---

# World Launcher (`internal/launcher`, `internal/launcher/web/`)

The **World Launcher** (`internal/launcher`) is the loopback-only HTTP server and embedded vanilla-JS single-page app (`//go:embed web`) served at `http://127.0.0.1:8787/` when `proxy.exe` is started with `-launcher`.

## Why this shape

`launcher` depends only on narrow Go interfaces (`realmDirectory`, `device`, `RuntimeProvider`, `hackController`, `liveProvider`, `autoBuildProvider`, `healthProvider`) rather than importing `proxy.Proxy` concrete internals, making every endpoint unit-testable with fakes. All frontend assets (`index.html`, `style.css` for tokens, controls and frame, `icons.css` for the pixel icons, `views.css` for the views, `core.js`, `parts.js` for shared DOM pieces, `ui.js`, `strata.js`, `home.js`, `jobs.js`, `mods.js`, `map.js`, `places.js`, `system.js`, `autobuild.js`, `binds.js`, `end-cities.js`) are compiled into `proxy.exe` via `embed.FS` with no build step, and tested with Node/Vitest `.mjs` tests.

## Shape

- Five views (plan: `docs/plans/2026-12-16-launcher-ux-overhaul.md`): **Home** (`home.js`: Join card or in-game state, one Jobs list of pinned and running jobs from `homeJobs`, Switches, compact X-ray quick bar with link to Modules → X-ray ore settings, Activity with inline Realm chat reply), **Modules** (`mods.js`: switches only — background `service` modules hidden; built-in world tools support settings + keybinds + Presets; job-backed tiles link to Jobs; a gear opens `#mod-sheet`), **Jobs** (`jobs.js`: grouped into Mining / Building / Travel & Tools; Auto Mine `#job-automine` in `automine.js`; Macros `#job-macros` form editor in `macros.js`; unified Tunnel `#job-tunnel` with Ancient Debris / 1×2 / 3×3 modes; filtered `More settings` without duplicating promoted controls; streamlined AutoBuild `#job-build`; Elytra flight `#job-elytra`; Macros), **Map** (`map.js`, `places.js`, `end-cities.js`: End Cities tray has Fly there + Walk there; chest search results open in `#place-sheet` with optional Save as waypoint), **System** (`system.js`: Chat with embedded ChatLog/Social settings, Keys with an action picker, Logs, Settings hub with Stop proxy / Targets / Auto-presets / instant Reset layout, Help).
- Split workspace: `ui.js` moves the `#view-*` sections into 1 to 3 panes. The layout rules (`normalizeLayout`, `placeView`, `openView`, `dragSizes`, `VIEW_ALIASES` migration of old names) live in `internal/launcher/web/core.js` and are tested in `ui_core_test.mjs`. Visibility is checked per view with `isViewVisible(name)`; a Jobs panel with `isJobVisible(id)`. The layout is saved under localStorage `ui.layout`.
- `ui.js` owns the shared polls: `/api/health` (2 s; `running_jobs`, `feed_seq`, `chat_seq` drive the nav badges and the Home Jobs list), `/api/modules` (2.5 s), `/api/live` (1 s in game while the page is visible, in every view, because the depth rail always shows), and `/api/feed` / `/api/chat` fetched only when their counter moves (`onFeed`, `onChat`, `onLive`).
- Frame: `strata.js` draws the left depth rail (`STRATA` levels per dimension, `depthFraction`/`heightAt`, tested in `strata_ui_test.mjs`); the bottom deck holds connection, Find anything, pane picker and Panic.
- Shell routes: `/`, `/modules`, `/jobs`, `/map`, `/system` (plus legacy aliases `/play`, `/mods`, `/more`, `/autobuild`, `/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html`, `/settings`).
- `/api/health` (`internal/launcher/health.go:29-55`) adds `target_name`, `running_jobs` (from `hack.LiveState.Jobs`, plus `cut` from the proxy), `feed_seq` and `chat_seq` (`activityProvider`).
- Core APIs (`internal/launcher/server.go:219-247`): `/api/realms`, `/api/worlds`, `/api/status`, `/api/health`, `/api/modules`, `/api/logs`, `/api/realm/play`, `/api/world/play`, `/api/minecraft/open`, `/api/bridge/recover`, `/api/hack/toggle`, `/api/hack/set`, `/api/command`, `/api/feed`, `/api/live`, `/api/automine`, `/api/presets`, `/api/targets`, `/api/config/settings`, `/api/players`, `/api/chat*`, `/api/macros*`, `/api/binds`, `/api/shutdown`.
- Sub-routers: `autobuild_api.go` (`/api/autobuild/*`), `world_api.go` (`/api/map*`, `/api/world/waypoints*`), `end_cities.go` (End City seed finder).
- Strict JSON decoding (`decode` at `internal/launcher/server.go:642-652`): requires `application/json`, `DisallowUnknownFields()`, 64 KiB body cap (`maxJSONBodyBytes`), and rejects trailing JSON values (`io.EOF` check).

Citations: `internal/launcher/server.go:30-73`, `internal/launcher/server.go:201-247`, `internal/launcher/server.go:642-652`, `internal/launcher/health.go:14-54`, `internal/launcher/autobuild_api.go:26-32`, `internal/hack/livestate.go:10-42`.

## Connected to

- **owns:** `internal/launcher/web/*` SPA, HTTP handlers, `LogBuffer` (`logs.go`), `EndCities` calculator (`end_cities.go`)
- **owned-by:** `cmd/proxy/main.go:225-273` (requires `listen_transport: "nethernet"`)
- **joins:** [../relay/proxy.md](../relay/proxy.md), [../relay/target.md](../relay/target.md) (`RealmDirectory`), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`MuMu`), [module-catalog.md](module-catalog.md), [../modules/autobuilder.md](../modules/autobuilder.md), [../world-view/worldmap.md](../world-view/worldmap.md), [../world-view/social.md](../world-view/social.md)
- **looks-like-but-is-not:** `cmd/proxy/control.go` (minimal `-control` `POST /api/command` server used only by scripted non-Realm tests)

## If you change this

- **Hits:** `internal/launcher/*_test.go`, view pollers that call `isViewVisible` / `isJobVisible` (`map.js`, `autobuild.js`, `system.js`, `home.js`, `jobs.js`), `internal/launcher/*_test.mjs` (UI tests), `README.md` (World Launcher view table), `JOBS` in `core.js` (must match the `running_jobs` ids from `hack.Manager.runningJobsLocked`), `scripts/start.ps1` (polls `http://$Launcher/` for readiness)
- **Does not hit:** `internal/xray/` or `internal/miner/` directly (UI sends action lines or calls `Proxy` bridges)

## Surfaces

| Surface | Role |
|---|---|
| Local browser (`http://127.0.0.1:8787/`) | user control panel designed to sit beside MuMu |
| `scripts/start.ps1` | polls `http://127.0.0.1:8787/` to verify startup readiness |
| `POST /api/shutdown` | triggers graceful `Proxy.Shutdown` |

## See

- Source: `internal/launcher/server.go`, `internal/launcher/health.go`, `internal/launcher/world_api.go`, `internal/launcher/autobuild_api.go`, `internal/launcher/presets_api.go`, `internal/launcher/binds_api.go`, `internal/launcher/macro_api.go`, `internal/launcher/social_api.go`
