---
type: object
cluster: relay
universe: live
status: current
verified_date: 2026-12-21
entity: internal/proxy/session.go
description: Per-player bidirectional packet relay, dot-command router, X-ray filter, and hack.Manager host
---

# Session (`proxy.session`)

`proxy.session` represents one connected player's bidirectional relay between the local Bedrock client and the upstream server/Realm, hosting packet interception, dot-commands, X-ray, HUD, beacons, and `hack.Manager`.

## Why this shape

Two goroutines (`clientToServer` and `serverToClient`) pump packets independently while sharing `s.mu` to serialize server-to-client writes with local HUD/outline/form injections. `hackCtx` writes directly to `gophertunnel` connections without taking `s.mu` to prevent deadlocks between the 20 Hz hack tick loop and packet reads.

## Shape

- Bidirectional loops: `clientToServer` (handles `ResourcePackClientResponse`, `ServerBoundLoadingScreen`, `ModalFormResponse`, `SubChunkRequest` cache replay, `CommandRequest` version tracking, dot-commands, sneak double-tap, `hacks.HandleClient`) and `serverToClient` (feeds `nav`, `entities`, `worldMap`, `chunks`, `hacks.HandleServer`, X-ray outlines/beacons; `xrayStyle` is always `xray.StyleOutline`). Actionbar HUD ticks check `hacks.World().ActionbarBusy(hack.ActionbarHUD)` so passive HUD never clobbers urgent alerts.
- Dot-command router: `.xray`, `.mods`, `.panic`, `.hud`, `.daylight`, `.weather`, `.nightvision`, `.coords`, `.profile`, `.pos`, `.ping`, `.death`, `.wp`, `.cut` (incl. `.cut idle [1-60]`: abort upstream N s after the last ItemStackRequest), `.dropcut`, `.help`, plus delegation to `hack.Manager` commands and alias expansion.
- Access gate: `privateAllowed` / `privateReason` disables private modules and falls back to plain passthrough on target/identity mismatch.

Citations: `internal/proxy/session.go:25-88`, `internal/proxy/session.go:100-110`, `internal/proxy/session.go:115-164`, `internal/proxy/session.go:235-333`, `internal/proxy/session.go:426-499`.

## Connected to

- **owns:** [../modules/hack-manager.md](../modules/hack-manager.md), [../world-view/xray.md](../world-view/xray.md) (`ChunkCache`, `Filter`, `OutlineTracker`, `Visuals`), [../world-view/worldmap.md](../world-view/worldmap.md), [../world-view/navigation.md](../world-view/navigation.md) (`Tracker`, `EntityIndex`, `beaconTracker`)
- **owned-by:** [proxy.md](proxy.md) (`p.handle` at `internal/proxy/relay.go:658`)
- **joins:** [../surfaces/module-catalog.md](../surfaces/module-catalog.md), [../modules/input-automation.md](../modules/input-automation.md) (`macro_bridge.go`, `keybinds.go`), [../world-view/social.md](../world-view/social.md) (`social.go`)
- **looks-like-but-is-not:** [../modules/hack-world.md](../modules/hack-world.md) (`hack.World` is the game state mirror inside `hack.Manager`, not the packet relay)

## If you change this

- **Hits:** `internal/proxy/relay.go` (session creation/teardown), `internal/proxy/mods.go` (`.mods` form), `internal/proxy/access.go` (`ModuleInfo` evaluation), `internal/proxy/beacons.go`, `internal/proxy/cut.go`
- **Does not hit:** `internal/launcher/web/` directly (web UI talks through `Proxy` methods), `internal/config/config.go`

## Surfaces

| Surface | Role |
|---|---|
| Bedrock client | sends client packets, `.commands`, form responses; receives relayed + injected packets |
| Upstream Realm / server | receives relayed/rewritten client packets; sends world/entity/chat packets |
| `proxy.Proxy` | forwards web commands (`RunCommand`), hotkeys (`RunBind`), and AutoBuild actions into active session |

## See

- Source: `internal/proxy/session.go`, `internal/proxy/mods.go`, `internal/proxy/session_info.go`, `internal/proxy/macro_bridge.go`, `internal/proxy/keybinds.go`, `internal/proxy/social.go`
