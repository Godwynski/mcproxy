---
type: object
cluster: surfaces
universe: live
status: current
verified_date: 2026-12-21
entity: internal/proxy/access.go
description: Unified ModuleInfo catalog for .mods and /mods, plus private-module access gating
---

# Module Catalog & Access Gate (`proxy.ModuleInfo`, `evaluatePrivateAccess`)

`internal/proxy/access.go` defines the unified `ModuleInfo` schema shared by the in-game `.mods` Bedrock form and the World Launcher `/mods` tab, and enforces `evaluatePrivateAccess` to gate private/world-scoped features.

## Why this shape

Players interact with both built-in proxy features (X-ray, HUD, Waypoints, Cut) and Wurst-style cheat modules (`internal/hack`) through one `/mods` list and one `.mods` form. Merging them into `ModuleInfo` (prefixing hack modules with `ID: "hack_" + h.ID` and setting `HackID: h.ID` + `Controls`) keeps both UIs in lockstep without duplicating metadata, while `evaluatePrivateAccess` fails closed to plain passthrough if target binding or player identity is missing/mismatched.

## Shape

- `ModuleInfo`: `ID`, `Name`, `Category`, `Description`, `State`, `Available`, `Reason`, `Favorite`, `ProxyControlled`, `Command`, `Settings`, `HackID`, `Transient`, `Service`, `Controls`.
- Built-in Render tools (`xray`, `daylight`, `clear_weather`, `coordinates`, `hud`) are exposed alongside hack modules; `xray` publishes its preset, search, and per-ore controls (`xrayControls`) so `Modules → X-ray` configures every ore and `/api/hack/set` + Presets handle built-in tools uniformly. Redundant `night_vision`, `waypoints`, and hardcoded `addon_*` entries were removed.
- `hackModuleInfos`: converts `hack.Info` snapshots into `ModuleInfo` (`Category: "Hacks · " + h.Category`, `Command: ".t " + h.ID`, `Service: h.Service`, `State: "Join to use"` when neither live session nor `hacks.json` is configurable).
- `DefaultModuleCatalog` / `moduleCatalogWithHacks`: builds the catalog offline or live.
- `evaluatePrivateAccess`: verifies `authenticated`, `clientID`/`serverID` (`login.IdentityData`), and non-empty `target.ID`.

Citations: `internal/proxy/access.go:17-61`, `internal/proxy/access.go:103-107`, `internal/launcher/server.go:364-410`.

## Connected to

- **owns:** `ModuleInfo` JSON/UI contract, private-access policy
- **owned-by:** [../relay/proxy.md](../relay/proxy.md) & [../relay/session.md](../relay/session.md)
- **joins:** [../modules/hack-manager.md](../modules/hack-manager.md) (`hack.Info`, `hack.Control`), [world-launcher.md](world-launcher.md) (`/api/modules`), [../relay/config.md](../relay/config.md) (`WorldProfile` favorites)
- **looks-like-but-is-not:** `hack.Module` in [../modules/hack-manager.md](../modules/hack-manager.md) (`ModuleInfo` is a read-only UI/API projection covering both proxy features and hack modules)

## If you change this

- **Hits:** `internal/proxy/mods.go` (`.mods` form), `internal/launcher/server.go` (`listModules`), `internal/launcher/web/mods.js` & `home.js`, `moduleKind`/`onCount` in `core.js` (world tools in category Render), `internal/proxy/catalog_hacks_test.go`
- **Does not hit:** `internal/miner/`, `internal/mcstructure/`, `internal/worldmap/`

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (`/api/modules`, `/mods`) | renders searchable, filterable module list with settings controls |
| In-game `.mods` Bedrock form (`internal/proxy/mods.go`) | renders native Bedrock UI for built-in and hack modules |

## See

- Source: `internal/proxy/access.go`, `internal/proxy/mods.go`
