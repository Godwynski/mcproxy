---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-24
entity: internal/keybind/store.go
description: Windows PC hotkeys, in-game double-tap-sneak gesture, and deterministic tick-driven macro engine
---

# Input Automation (`internal/keybind`, `internal/macro`)

`internal/keybind` maps Windows global hotkeys (active only while the MuMu window is focused) and in-game double-tap-sneak gestures to module toggles or actions, while `internal/macro` executes declarative multi-step macros deterministically on the 20 Hz hack tick.

## Why this shape

Windows hotkeys (`hook_windows.go`) only fire when `keybind.MuMuInFront()` is true so `F6`–`F12` never hijack other desktop apps. Macros (`macro.Engine`) are stepped purely by `Tick` calls with an injectable clock and rate limits (`maxControlStepsPerTick = 32`, action/chat throttles) rather than spawning sleep goroutines, preventing race conditions and making them deterministically testable.

## Shape

- `keybind.Store`: atomic JSON (`%APPDATA%/mcproxy/binds.json`) storing `Keys map[string]string` (defaults: `F12` `.panic`, `F6` `killaura`, `F7` `.xray`, `F8` `treechop`, `F9` `autowalk`) and `SneakDoubleTap` (default `autowalk`). A file that fails to parse is moved to `binds.json.bad`; one that cannot be read or moved is never written this run.
- `keybind.Matcher` + `SneakDoubleTap`: matches key combos via Windows low-level hook (`cmd/proxy/main.go:210-223`) and observes Bedrock sneak flags in `proxy.session`.
- `macro.Engine`: stack-based stepper supporting repeats, waits, health-threshold latches, and interval triggers in deterministic round-robin order (`order`/`rr`); edited with the form in `internal/launcher/web/macros.js`, bridged via `internal/proxy/macro_bridge.go` and `internal/hack/mod_macro.go`.

Citations: `internal/keybind/store.go:16-68`, `internal/keybind/matcher.go:5`, `internal/keybind/gesture.go:6`, `internal/macro/engine.go:11-60`, `internal/macro/types.go:62-67`, `cmd/proxy/main.go:210-223`.

## Connected to

- **owns:** `binds.json` schema/index, macro execution stacks
- **owned-by:** [../relay/proxy.md](../relay/proxy.md) (`keybind.Store`), [../relay/session.md](../relay/session.md) (`SneakDoubleTap`, `macro_bridge.go`), [hack-manager.md](hack-manager.md) (`mod_macro.go`)
- **joins:** [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`binds_api.go`, `macro_api.go`, `/more` tab)
- **looks-like-but-is-not:** `launcher.MuMu` input walker in [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`keybind` listens to PC keys; `MuMu` injects keys into Android)

## If you change this

- **Hits:** `internal/proxy/keybinds.go`, `internal/proxy/macro_bridge.go`, `internal/launcher/binds_api.go`, `internal/launcher/macro_api.go`, `internal/launcher/web/binds.js` & `jobs.js` (Jobs → Macros), `macros.example.json`
- **Does not hit:** `internal/xray/`, `internal/mcstructure/`, `internal/miner/`

## Surfaces

| Surface | Role |
|---|---|
| Windows low-level keyboard hook (`hook_windows.go`) | triggers `Proxy.RunBind` while MuMu is foreground |
| `%APPDATA%/mcproxy/binds.json` | persisted hotkey + sneak-double-tap bindings |
| World Launcher (`/more` -> Keys & Macros, `/api/binds`, `/api/macros`) | reads/edits keybinds and macro files |

## See

- Source: `internal/keybind/store.go`, `internal/keybind/matcher.go`, `internal/keybind/gesture.go`, `internal/keybind/hook_windows.go`, `internal/macro/engine.go`, `internal/macro/parse.go`, `internal/proxy/macro_bridge.go`
