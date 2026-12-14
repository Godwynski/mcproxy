---
type: object
cluster: surfaces
universe: live
status: verified
verified_date: 2026-12-14
entity: internal/launcher/server.go
description: Local HTTP API and embedded vanilla-JS World Launcher SPA at 127.0.0.1:8787
---

# World Launcher (`internal/launcher`, `internal/launcher/web/`)

The **World Launcher** (`internal/launcher`) is the loopback-only HTTP server and embedded vanilla-JS single-page app (`//go:embed web`) served at `http://127.0.0.1:8787/` when `proxy.exe` is started with `-launcher`.

## Why this shape

`launcher` depends only on narrow Go interfaces (`realmDirectory`, `device`, `RuntimeProvider`, `hackController`, `liveProvider`, `autoBuildProvider`, `healthProvider`) rather than importing `proxy.Proxy` concrete internals, making every endpoint unit-testable with fakes. All frontend assets (`index.html`, `core.js`, `play.js`, `mods.js`, `map.js`, `more.js`, `autobuild.js`, `binds.js`, `connection-doctor.js`, `end-cities.js`) are compiled into `proxy.exe` via `embed.FS` with no build step, and tested with Node/Vitest `.mjs` tests.

## Shape

- Split workspace: `ui.js` moves the `#view-*` sections into 1 to 3 panes. The layout rules (`normalizeLayout`, `placeView`, `openView`, `dragSizes`) live in `internal/launcher/web/core.js` and are tested in `ui_core_test.mjs`. Visibility is checked per view with `isViewVisible(name)`, not a single current tab. The layout is saved under localStorage `ui.layout`.
- Shell routes: `/`, `/mods`, `/map`, `/more`, `/autobuild` (plus legacy aliases `/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html`, `/settings`).
- Core APIs (`internal/launcher/server.go:203-229`): `/api/realms`, `/api/worlds`, `/api/status`, `/api/health`, `/api/modules`, `/api/logs`, `/api/realm/play`, `/api/world/play`, `/api/minecraft/open`, `/api/bridge/recover`, `/api/hack/toggle`, `/api/hack/set`, `/api/command`, `/api/feed`, `/api/live`, `/api/presets`, `/api/targets`, `/api/players`, `/api/chat*`, `/api/macros*`, `/api/binds`, `/api/shutdown`.
- Sub-routers: `autobuild_api.go` (`/api/autobuild/*`), `world_api.go` (`/api/map*`, `/api/world/waypoints*`), `end_cities.go` (End City seed finder).
- Strict JSON decoding (`decode` at `internal/launcher/server.go:612-620`): requires `application/json`, `DisallowUnknownFields()`, 1 KiB body cap on standard POSTs.

Citations: `internal/launcher/server.go:29-72`, `internal/launcher/server.go:185-229`, `internal/launcher/server.go:612-620`, `internal/launcher/health.go:12-45`, `internal/launcher/autobuild_api.go:25-31`.

## Connected to

- **owns:** `internal/launcher/web/*` SPA, HTTP handlers, `LogBuffer` (`logs.go`), `EndCities` calculator (`end_cities.go`)
- **owned-by:** `cmd/proxy/main.go:210-258` (requires `listen_transport: "nethernet"`)
- **joins:** [../relay/proxy.md](../relay/proxy.md), [../relay/target.md](../relay/target.md) (`RealmDirectory`), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`MuMu`), [module-catalog.md](module-catalog.md), [../modules/autobuilder.md](../modules/autobuilder.md), [../world-view/worldmap.md](../world-view/worldmap.md), [../world-view/social.md](../world-view/social.md)
- **looks-like-but-is-not:** `cmd/proxy/control.go` (minimal `-control` `POST /api/command` server used only by scripted non-Realm tests)

## If you change this

- **Hits:** `internal/launcher/*_test.go`, view pollers that call `isViewVisible` (`map.js`, `autobuild.js`, `more.js`, `play.js`), `internal/launcher/*_test.mjs` (UI tests), `README.md` (World Launcher tab table), `scripts/start.ps1` (polls `http://$Launcher/` for readiness)
- **Does not hit:** `internal/xray/` or `internal/miner/` directly (UI sends dot-commands or calls `Proxy` bridges)

## Surfaces

| Surface | Role |
|---|---|
| Local browser (`http://127.0.0.1:8787/`) | user control panel designed to sit beside MuMu |
| `scripts/start.ps1` | polls `http://127.0.0.1:8787/` to verify startup readiness |
| `POST /api/shutdown` | triggers graceful `Proxy.Shutdown` |

## See

- Source: `internal/launcher/server.go`, `internal/launcher/health.go`, `internal/launcher/world_api.go`, `internal/launcher/autobuild_api.go`, `internal/launcher/presets_api.go`, `internal/launcher/binds_api.go`, `internal/launcher/macro_api.go`, `internal/launcher/social_api.go`
