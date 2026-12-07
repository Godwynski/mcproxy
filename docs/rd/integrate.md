# Cross-Feature Integration (`integrate`)

## Current State
Eight parallel R&D branches (`reliability`, `config`, `launcher`, `ops`, `hackmods`, `world`, `social`, `macros`) were merged into the worktree. Each feature works in isolation and passes its own unit tests, but several cross-feature seams remain incomplete.

## Gaps Found
1. **Friends in social/chat:** `internal/hack/mod_social.go` already uses `hack.IsFriend` for join/leave alerts and `/api/players`, but `proxy.SocialPlayers()` reads persisted `social_seen.json` without loading `friends.json` when no session is active, and `ChatLog`/`social.ChatEntry` does not tag friend senders for `/api/chat` and `web/social.js`.
2. **Launcher navigation & middleware:**
   - `web/index.html` has no links to `/map.html`, `/social.html`, or `/macros.html`.
   - `map.html`, `social.html`, and `macros.html` load `/style.css` but do not read `localStorage["launcher.theme"]` or expose a theme toggle.
   - `internal/launcher/server.go` middleware only enforces `Origin` and `Content-Type: application/json` on `POST`, not `PUT` or `DELETE`, while `putMacrosFile` hardcodes `Origin != "http://"+h.addr` (rejecting `localhost:<port>`).
3. **Macros and presets:** `MacroMod`'s `execManagerCommandLocked` does not handle `.preset`, because `.preset` is dispatched directly in `Manager.Command` and `LoadPreset`/`SavePreset` lock `m.mu` (which `tickLoop` already holds).
4. **One data dir:** `cmd/proxy/main.go` passes `appDir` (`<UserConfigDir>/mcproxy`) to profiles, waypoints, hacks, and `p.SetDataDir(appDir)`, but `*proxy.Proxy` does not implement `MacrosFilePath()` / `macroController`, causing `/api/macros` to fall back to `defaultMacrosPath()` instead of the proxy's `appDir`.
5. **Panic:** `Manager.Panic()` disables enabled modules (stopping macros via `MacroMod.OnDisable`), but should also unconditionally stop any running macros on `*MacroMod` and in macro-invoked `.panic`.
6. **Docs & examples:** `README.md` lacks a Features section covering new commands, launcher pages, config keys (`targets`, `aliases`, `auto_presets`, `hot_reload`), log flags, and the unified data directory layout; `config.example.json` and `macros.example.json` have no loader test.

## Chosen Design
1. **Friends:** Reuse `internal/hack/friends.go` exclusively (no duplicate store). Add `Friend bool` (`json:"friend,omitempty"`) to `social.ChatEntry`, populate via `IsFriend(p.SourceName)` in `ChatLog`, load `friends.json` from the shared data dir in `proxy.SocialPlayers()` when idle, and mark friend senders in `web/social.js`.
2. **Launcher navigation & middleware:**
   - Extend `server.go` middleware to enforce `Origin == "http://"+r.Host` and `Content-Type: application/json` on `POST`, `PUT`, and `DELETE`; remove the narrower `h.addr` origin check in `putMacrosFile`.
   - Add a small shared `web/theme.js` loaded by `index.html`, `map.html`, `social.html`, and `macros.html` so all four pages share the persisted dark/light theme and toggle.
   - Add header navigation links between `/`, `/map.html`, `/social.html`, and `/macros.html`.
3. **Macros and presets:** Add lock-held helpers (`loadPresetLocked`, `savePresetLocked`, `listPresetsLocked`, `deletePresetLocked`, `handlePresetCommandLocked`) in `internal/hack/presets.go` (preserving lock order `m.mu` -> `presetFileMu`) and dispatch `.preset` in `MacroMod.execManagerCommandLocked`.
4. **One data dir:** Add `Proxy.resolvedDataDir()` (`dataDir` or `filepath.Dir(hacksPath)`), use it in `social.go` and `world_bridge.go`, and add `internal/proxy/macro_bridge.go` implementing `MacrosFilePath()` and live `macroController` methods on `*Proxy`.
5. **Panic:** Unconditionally call `mm.engine.StopAll()` for any `*MacroMod` inside `Manager.Panic()` and in `MacroMod.execManagerCommandLocked` for `.panic`.
6. **Docs & examples:** Document all features, config keys, log flags, launcher pages, chat commands, and the unified `<appDir>` layout in `README.md`; add a test loading `config.example.json` and `macros.example.json` via `config.Load` and `macro.LoadFile`.

## Unverified Live
- Visual appearance of dark/light theme switching and navigation across `index.html`, `map.html`, `social.html`, and `macros.html` in a real browser (verified via HTTP serving and middleware tests).
- Live Bedrock Realm execution of `.preset load`, `.panic`, and friend alerts (verified via end-to-end Go tests on `hack.Manager`, `proxy`, and `launcher`).
