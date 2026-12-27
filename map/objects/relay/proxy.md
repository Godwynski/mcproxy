---
type: object
cluster: relay
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/proxy/relay.go
description: Top-level Bedrock listener, session registry, reconnect policy, and World Launcher runtime provider
---

# Proxy (`proxy.Proxy`)

`proxy.Proxy` owns the local Bedrock listener (NetherNet or RakNet), active player sessions, shared persistent stores, X-ray reconnect carry-over, and auto-reconnect policy.

## Why this shape

`Proxy` separates process-lifetime state (listener, stores, reconnect counters, `feed`, `autoBuildOwners`) from per-connection state (`session`). That lets the World Launcher inspect health, edit offline presets/binds/waypoints, and trigger graceful shutdown even when zero players are connected.

## Shape

- `clientGameData` (`ghosts.go`) gives the game a copy of the server's `GameData`, with the see-through blocks of `clientpack.AddGhosts` when Game Look asks for them and the server's block numbering allows it. `builder_organizer.go` passes the Builder and the Organizer on to the launcher.
- Listeners: `Listen` (RakNet) and `ListenNetherNet` (loopback `127.0.0.1` HTTP signaling + ICE `UDPMux` on the same UDP4 port, plus the resource pack). The pack comes from `internal/clientpack` (`Build(Options)`: made in memory, same options give the same bytes, version from a content hash; only our own files and drawings). `listen` offers the fogs-only pack and sets `FetchResourcePacks` = `choosePack` (`internal/proxy/gamelook.go`), which hands out the Game Look pack per join from the saved module; after a join that fails with that pack, later joins get only the fogs until the module is turned off and on. The listener sets `DisableEducationPacks`, so the ResourcePackStack carries only that pack: gophertunnel's built-in entry `44244b83-…/0.0.1` (added for 1.26.70) makes the 1.26.70 Android client fail with "Resource pack failed to load" whenever a server pack is present (`internal/proxy/packstack_test.go`).
- Joining: `joinTimeout` (2 minutes, `joinContext`) replaces the library's 20 s, because the game shows "Trust this server?" on a first join while the connection waits.
- Session map: `sessions map[*session]struct{}` protected by `mu sync.RWMutex`.
- Auto-reconnect: bounded per XUID (`maxAutoReconnects = 3` per 2 min window) using `supervise.Backoff`.
- Backup and world copy: `internal/proxy/backup.go` exports and restores everything the player set up (checked first, refused while a job runs, previous state kept in `%APPDATA%/mcproxy/backup-undo.json`; a restore reaches every session, also an old one still leaving after a reconnect, via `liveSessions`/`liveHacks`); `world_profiles.go` copies world tools between targets.
- Launcher file access: `targets_edit.go` (server list in `config.json`), `chat_history.go` (past chat), `hackspath.go` (`HacksPath`, where history and presets live), `GameLookFile` (the pack as an `.mcpack` without the info panel).
- Runtime bridges: exposes `RunCommand`, `RunBind`, `HealthSnapshot`, `ActiveModuleCatalog`, `WorldWaypoints`, and `AutoBuildStatus`/`AutoBuildControl` to `internal/launcher`.

Citations: `internal/proxy/relay.go:47-91`, `internal/proxy/relay.go:295-341`, `internal/proxy/relay.go:429-446`, `internal/proxy/relay.go:596`, `internal/proxy/relay.go:662`, `internal/proxy/gamelook.go:22-106`, `internal/clientpack/pack.go:19-90`, `internal/proxy/backup.go:268-313`, `internal/proxy/nethernet.go:17-58`, `internal/proxy/world_bridge.go:18-54`, `internal/proxy/relay.go:404-419`, `internal/proxy/targets_edit.go:11-38`, `internal/proxy/chat_history.go:11-27`.

## Connected to

- **owns:** [session.md](session.md), [../world-view/navigation.md](../world-view/navigation.md) (`WaypointStore` ref), [../modules/input-automation.md](../modules/input-automation.md) (`keybind.Store` ref)
- **owned-by:** `cmd/proxy/main.go:153-189`
- **joins:** [target.md](target.md), [config.md](config.md), [../surfaces/world-launcher.md](../surfaces/world-launcher.md), [../surfaces/module-catalog.md](../surfaces/module-catalog.md), [../modules/autobuilder.md](../modules/autobuilder.md)
- **looks-like-but-is-not:** [session.md](session.md) (one player connection, not the process-wide listener)

## If you change this

- **Hits:** `cmd/proxy/main.go`, `internal/launcher/` provider interfaces (`RuntimeProvider`, `hackController`, `liveProvider`, `autoBuildProvider`, `healthProvider`), `internal/proxy/world_bridge.go`, `internal/proxy/autobuild.go`; `internal/clientpack` changes also hit `internal/hack/mod_gamelook.go`, `mod_lavaguard.go` (fog names) and `internal/proxy/gamelook.go`
- **Does not hit:** individual hack modules in `internal/hack/mod_*.go` (they only see `hack.Ctx` and `hack.World`), `cmd/mumu-relay`

## Surfaces

| Surface | Role |
|---|---|
| `cmd/proxy/main.go` | constructs, configures stores/walker, calls `Serve()` and `Shutdown()` |
| `internal/launcher/` | reads health/feed/live state/catalog; writes actions/hack toggles/AutoBuild actions |
| `cmd/proxy/control.go` | optional `-control` HTTP `POST /api/command` for scripted tests |
| `%APPDATA%/mcproxy/nethernet.pem` | persisted NetherNet server identity key |

## See

- Source: `internal/proxy/relay.go`, `internal/proxy/nethernet.go`, `internal/proxy/world_bridge.go`, `internal/proxy/feed.go`, `internal/proxy/gamelook.go`, `internal/clientpack/pack.go`, `internal/proxy/backup.go`, `internal/proxy/world_profiles.go`, `internal/proxy/targets_edit.go`, `internal/proxy/chat_history.go`, `internal/clientpack/hud.go`, `docs/rd/client-mod.md`, `internal/supervise/backoff.go`
