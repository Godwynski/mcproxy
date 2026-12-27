---
type: object
cluster: surfaces
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/launcher/server.go
description: Local HTTP API and embedded vanilla-JS World Launcher SPA at 127.0.0.1:8787
---

# World Launcher (`internal/launcher`, `internal/launcher/web/`)

The **World Launcher** (`internal/launcher`) is the loopback-only HTTP server and embedded vanilla-JS single-page app (`//go:embed web`) served at `http://127.0.0.1:8787/` when `proxy.exe` is started with `-launcher`.

## Why this shape

`launcher` depends only on narrow Go interfaces (`realmDirectory`, `device`, `RuntimeProvider`, `hackController`, `liveProvider`, `autoBuildProvider`, `healthProvider`, `backupController`, `profileCopier`) rather than importing `proxy.Proxy` concrete internals, making every endpoint unit-testable with fakes. All frontend assets (`index.html`, `style.css` for tokens, controls and frame, `icons.css` for the pixel icons, `views.css` for the views, `core.js`, `parts.js` for shared DOM pieces, `ui.js`, `strata.js`, `prefs.js`, `hud.js`, `home.js`, `jobs.js`, `mods.js`, `map.js`, `places.js`, `system.js`, `automine.js`, `macros.js`, `autobuild-core.js`, `autobuild.js`, `binds.js`, `end-cities.js`, `slime.js`, plus `fonts/` and `img/`) are compiled into `proxy.exe` via `embed.FS` with no build step, and tested with Node/Vitest `.mjs` tests.

## Shape

- Five views (plan: `docs/plans/2026-12-16-launcher-ux-overhaul.md`): **Home** (`home.js`: Join card or in-game state, one Jobs list of pinned and running jobs from `homeJobs`, Switches, compact X-ray quick bar with link to Modules → X-ray ore settings, Activity with inline Realm chat reply, and the depth gauge), **Modules** (`mods.js`: switches only — background `service` modules hidden; built-in world tools support settings + keybinds + Presets; job-backed tiles link to Jobs; a gear opens `#mod-sheet`), **Jobs** (`jobs.js`: grouped into Mining / Building / Travel & Tools; Auto Mine `#job-automine` in `automine.js`; Macros `#job-macros` form editor in `macros.js`; unified Tunnel `#job-tunnel` with Ancient Debris / 1×2 / 3×3 modes; filtered `More settings` without duplicating promoted controls; streamlined AutoBuild `#job-build`; Elytra flight `#job-elytra`; Macros), **Map** (`map.js`, `places.js`, `end-cities.js`: waypoints have **Edit** (name, coordinates, dimension), chests **Forget chest**, earlier deaths a fold; End Cities tray has Fly there + Walk there; chest search results open in `#place-sheet` with optional Save as waypoint), **System** (`system.js`: Chat with embedded ChatLog/Social settings, Keys with an action picker, Logs, Settings hub with Stop proxy / Targets / Auto-presets / instant Reset layout, Help; `system.js` also copies another world's tools, and `prefs.js` owns text size, notifications, sounds, scenery and backup save/restore/undo, stored under localStorage `launcher.prefs`).
- Split workspace: `ui.js` moves the `#view-*` sections into 1 to 3 panes. The layout rules (`normalizeLayout`, `placeView`, `openView`, `dragSizes`, `VIEW_ALIASES` migration of old names) live in `internal/launcher/web/core.js` and are tested in `ui_core_test.mjs`. Visibility is checked per view with `isViewVisible(name)`; a Jobs panel with `isJobVisible(id)`. The layout is saved under localStorage `ui.layout`.
- `ui.js` owns the shared polls: `/api/health` (2 s; `running_jobs`, `feed_seq`, `chat_seq` drive the nav badges and the Home Jobs list), `/api/modules` (2.5 s), `/api/live` (1 s in game while the page is visible, in every view, because the HUD always shows), and `/api/feed` / `/api/chat` fetched only when their counter moves (`onFeed`, `onChat`, `onLive`).
- Frame: a top bar (`header.top`: connection, Find anything, pane picker) and a bottom HUD shared by every view (`footer#hud`, `hud.js`): hearts and food, one news line (fresh warning, else the running job), the XP bar as job progress, a hotbar (1–5 views, 6–9 the first four pinned modules, keys 1–9 via `pressHotbar`), Cut in the left corner, Panic in the right, and the `#ground` canvas. `hud.js` also toasts finished jobs and records the last session; the proxy keeps the job history. `strata.js` holds the `STRATA` geometry (`depthFraction`/`heightAt`/`groundBlock`, tested in `strata_ui_test.mjs`) and draws the depth gauge in Home.
- Design rules: [docs/rd/ux-laws.md](../../../docs/rd/ux-laws.md) and the UI rules in `docs/CONVENTIONS.md` (one home per feature; no second navigation, hearts, progress or Panic).
- Shell routes: `/`, `/modules`, `/jobs`, `/map`, `/system` (plus legacy aliases `/play`, `/mods`, `/more`, `/autobuild`, `/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html`, `/settings`).
- `/api/health` (`internal/launcher/health.go:57`) adds `target_name`, `running_jobs` (from `hack.LiveState.Jobs`, plus `cut` from the proxy), `feed_seq` and `chat_seq` (`activityProvider`).
- Core APIs (`internal/launcher/server.go:219-247`): `/api/realms`, `/api/worlds`, `/api/status`, `/api/health`, `/api/modules`, `/api/logs`, `/api/realm/play`, `/api/world/play`, `/api/minecraft/open`, `/api/bridge/recover`, `/api/hack/toggle`, `/api/hack/set`, `/api/command`, `/api/feed`, `/api/live`, `/api/automine`, `/api/presets`, `/api/world-profiles`, `/api/targets`, `/api/config/settings`, `/api/backup`, `/api/players`, `/api/chat*`, `/api/macros*`, `/api/binds`, `/api/shutdown`.
- Sub-routers: `autobuild_api.go` (`/api/autobuild/*`), `world_api.go` (`/api/waypoints` incl. `update`, `/api/chests` search and `forget`, `/api/map*` with `deaths` in `/api/map/meta`), `backup_api.go` (`GET` downloads; `POST` restores parts or `{"action":"undo"}`, own 8 MiB cap), `world_profiles_api.go` (list, `copy`), `presets_api.go` (`save` with `if_new`, `load`, `rename`, `delete`), `end_cities.go` (End City seed finder).
- Also: `history_api.go` (`GET`/`POST /api/history`: finished jobs, clear or add; shown in `jobs.js`), `presets_share_api.go` (`GET /api/presets/export`, `POST /api/presets/import`, where 409 only means the name is taken; `mods.js`), `targets_api.go` (`GET`/`POST /api/config/targets`: edit the server list, `system.js`), `chat_history_api.go` (`GET /api/chat/days`, `/api/chat/history`; `system.js`), `gamelook_api.go` (`GET /api/gamelook/pack` download; button in `mods.js`), `builder_api.go` (`GET /api/builder`, `POST /api/builder/action`; `builder.js`), `organizer_api.go` (`GET /api/organizer`, `POST /api/organizer/action`; `organizer.js`).
- Map slime chunks (`slime.js`): computed in the browser from chunk coordinates alone (Bedrock ignores the seed), Overworld only, toggled by `#map-slime`.
- Strict JSON decoding (`decode` at `internal/launcher/server.go:655-665`): requires `application/json`, `DisallowUnknownFields()`, 64 KiB body cap (`maxJSONBodyBytes`), and rejects trailing JSON values (`io.EOF` check).
- `/api/live` (`internal/hack/livestate.go`): items carry `durability`/`max_durability`; `armor` (head to feet) and `offhand` are separate.

Citations: `internal/launcher/server.go:30-73`, `internal/launcher/server.go:201-260`, `internal/launcher/server.go:655-665`, `internal/launcher/health.go:14-54`, `internal/launcher/autobuild_api.go:26-32`, `internal/hack/livestate.go:5-69`, `internal/launcher/backup_api.go:20-121`, `internal/launcher/world_profiles_api.go:12-69`, `internal/launcher/presets_api.go:76-160`, `internal/launcher/web/hud.js:1-170`, `internal/launcher/history_api.go:23-73`, `internal/launcher/presets_share_api.go:12-58`, `internal/launcher/targets_api.go:28-59`, `internal/launcher/chat_history_api.go:20-63`, `internal/launcher/gamelook_api.go:19-37`, `internal/launcher/web/slime.js:1-49`, `internal/launcher/web/prefs.js:1-94`, `internal/launcher/web/index.html:39-51`, `internal/launcher/web/index.html:1264-1287`.

## Connected to

- **owns:** `internal/launcher/web/*` SPA, HTTP handlers, `LogBuffer` (`logs.go`), `EndCities` calculator (`end_cities.go`)
- **owned-by:** `cmd/proxy/main.go:225-273` (requires `listen_transport: "nethernet"`)
- **joins:** [../relay/proxy.md](../relay/proxy.md), [../relay/target.md](../relay/target.md) (`RealmDirectory`), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`MuMu`), [module-catalog.md](module-catalog.md), [../modules/autobuilder.md](../modules/autobuilder.md), [../world-view/worldmap.md](../world-view/worldmap.md), [../world-view/social.md](../world-view/social.md)
- **looks-like-but-is-not:** `cmd/proxy/control.go` (minimal `-control` `POST /api/command` server used only by scripted non-Realm tests)

## If you change this

- **Hits:** `internal/launcher/*_test.go`, view pollers that call `isViewVisible` / `isJobVisible` (`map.js`, `autobuild.js`, `system.js`, `home.js`, `jobs.js`), `hud.js` (pins, `JOBS` labels and icons), `internal/launcher/*_test.mjs` (UI tests), `README.md` (World Launcher view table), `JOBS` in `core.js` (must match the `running_jobs` ids from `hack.Manager.runningJobsLocked`), `scripts/start.ps1` (polls `http://$Launcher/` for readiness)
- **Does not hit:** `internal/xray/` or `internal/miner/` directly (UI sends action lines or calls `Proxy` bridges)

## Surfaces

| Surface | Role |
|---|---|
| Local browser (`http://127.0.0.1:8787/`) | user control panel designed to sit beside MuMu |
| `scripts/start.ps1` | polls `http://127.0.0.1:8787/` to verify startup readiness |
| `GET`/`POST /api/backup` | downloads or restores everything the player set up |
| `POST /api/shutdown` | triggers graceful `Proxy.Shutdown` |

## See

- Source: `internal/launcher/server.go`, `internal/launcher/health.go`, `internal/launcher/world_api.go`, `internal/launcher/backup_api.go`, `internal/launcher/world_profiles_api.go`, `internal/launcher/web/hud.js`, `internal/launcher/web/prefs.js`, `internal/launcher/autobuild_api.go`, `internal/launcher/presets_api.go`, `internal/launcher/binds_api.go`, `internal/launcher/macro_api.go`, `internal/launcher/social_api.go`, `internal/launcher/history_api.go`, `internal/launcher/presets_share_api.go`, `internal/launcher/targets_api.go`, `internal/launcher/chat_history_api.go`, `internal/launcher/gamelook_api.go`, `internal/launcher/web/slime.js`
