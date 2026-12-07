# Task H: Automation / Macros (`macros`)

## Current state
- **Command dispatch:** `proxy.session.command` (`internal/proxy/session.go`) intercepts client `packet.Text` messages starting with `.`, first calling `hack.Manager.Command` (`internal/hack/manager.go`), then handling proxy-level commands (`.xray`, `.hud`, `.wp`, `.panic`, etc.). `hack.Manager` supports modules implementing the optional `Commander` interface (`Commands() []string`, `HandleCommand(ctx, w, cmd, args)`), which works regardless of whether the module is enabled.
- **Ticks & world state:** `hack.Manager.tickLoop` runs every `TickInterval` (50 ms) under `m.mu`, calling `OnTick(ctx, w)` on enabled modules. `hack.World` tracks `Self.Health`, `Self.Hunger`, `Self.Pos` (eye position, `Feet()` subtracts 1.62), `Self.Dimension`, `Self.Dead`, and `Inventory` (`FindItem(substr)`).
- **Chat injection:** `hack.Ctx.SendToServer` writes upstream packets directly to the server connection. Bedrock client chat uses `packet.Text{TextType: packet.TextTypeChat, SourceName: ..., Message: ...}`.
- **Persistence & config dir:** `hack.Manager.NewManager` passes `filepath.Dir(hacksPath)` (the `mcproxy` data dir, alongside `hacks.json` and `waypoints.json`) to modules implementing `setConfigDir(string)` (pattern used by `ChestIndex`).
- **Launcher:** `internal/launcher/server.go` serves embedded `web/` assets with strict CSP (`default-src 'self'`), host/origin checks on loopback, and JSON APIs backed by `RuntimeProvider` and optional `hackController`.

## Gaps found
- No automation/macro engine or `macros.json` schema/validator exists.
- Modules inside `internal/hack` have no handle to `hack.Manager` to toggle/enable/disable other modules or run manager commands without deadlocking `m.mu` (which `tickLoop` holds during `OnTick`).
- Launcher has no endpoints to inspect/control macros or validate and atomically save `macros.json`, and no `PUT` origin check.

## Design choices
- **`internal/macro` engine:** Pure-Go, deterministic, goroutine-free execution model using an explicit frame stack per running macro and an injected `func() time.Time` clock. Avoids per-macro goroutines, race conditions, and flaky sleeps in tests.
- **Validation & safety limits:** Strict `DisallowUnknownFields` JSON parsing in `Parse`. Caps each macro at 200 total steps (counting nested `repeat`/`if`), nesting depth at 10, `on_chat_match` regexes at 128 bytes (compiled once on load), at most 1 action per 50 ms tick globally, and at most 1 `chat` step per 2 s (`MinChatInterval`). Only one active instance per macro name is allowed.
- **Conditions:** `health_below`, `hunger_below`, `has_item`, `module_on`, `module_off`, and `within_radius` (by waypoint name or explicit `x`/`y`/`z` coordinates).
- **Triggers:** `manual`, `on_join`, `on_health_below` (edge-triggered while alive), `interval` (seconds), and `on_chat_match` (precompiled regex on incoming `packet.Text`).
- **`internal/hack/mod_macro.go` (`macro` module):** Registered via `init()`, receives `configDir` (`macros.json` and `waypoints.json`) and `*Manager` (3-line `setManager` hook in `NewManager`). Executes `toggle`/`enable`/`disable` and `cmd` steps without re-locking `m.mu` when called from `tickLoop`. `OnDisable` calls `StopAll()`, so both disconnect (`Manager.Stop`) and `.panic` (`Manager.Panic`) automatically stop all running macros.
- **Launcher API (`internal/launcher/macro_api.go`):** Adds `GET /api/macros`, `POST /api/macros`, and `PUT /api/macros/file` (with Origin check, 256 KiB limit, validate-before-atomic-save). Uses an optional `macroController` interface on `RuntimeProvider` with fallback to `hackController.RunCommand` for `POST /api/macros`. Self-contained `web/macros.html` + `web/macros.js` reuse `/style.css` with no inline scripts.

## Unverified live
- Upstream Bedrock Realm acceptance of proxy-injected `packet.Text{TextType: TextTypeChat}` when `XUID`/`PlatformChatID` are empty (gophertunnel docs note `TextTypeChat` is standard for client->server chat, but live Realm profanity/XUID checks were not tested).
- Exact `.preset` command syntax if added by another parallel task (example macro uses `.preset load night` as described in the task brief).
