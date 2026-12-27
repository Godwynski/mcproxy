---
type: process
status: verified
verified_date: 2026-12-26
description: Client accept, upstream dial, private-access check, bidirectional packet relay, and auto-reconnect
consumes: [../objects/relay/proxy.md, ../objects/relay/target.md, ../objects/surfaces/module-catalog.md]
produces: [../objects/relay/session.md, ../objects/modules/hack-manager.md, ../objects/world-view/xray.md, ../objects/world-view/worldmap.md]
---

# session-join-and-relay

Accepts a local Bedrock client connection, dials the resolved upstream server/Realm, initializes per-session state, pumps packets bidirectionally through nav/xray/worldmap/hack hooks, and auto-reconnects on upstream drops.

## Input → Movement → Output

Takes an incoming Bedrock client connection from `Proxy.Serve()`. Resolves the upstream target, runs `StartGame`, evaluates private-module access, attaches `hack.Manager`, `ChunkCache`, `WorldMap`, and `nav.Tracker`, and runs `clientToServer` + `serverToClient` loops. On upstream disconnect (when `-autoreconnect` is on), transfers the player back through the proxy with X-ray carry-over and exponential backoff.

## Why this shape

Resolving `Target.Resolve(ctx)` per join wakes sleeping Realms and handles changing Realm endpoints. Separating `clientToServer` and `serverToClient` goroutines keeps throughput high while `s.mu` serializes downstream injections without blocking `hackCtx` writes.

## Steps

1. During login `choosePack` picks the resource pack for this join (`internal/proxy/gamelook.go:30-48`; built by `internal/clientpack`). `Proxy.Serve()` accepts the client and spawns `p.handle(conn)` (`internal/proxy/relay.go:662`, `internal/proxy/relay.go:727`). If the spawn fails on the game's side after a Game Look offer, `lostGame` makes the next joins fogs-only.
2. Resolve upstream target (`target.snapshot().Resolve(ctx)`), dial upstream within `dialTimeout` (`60s`; when the server still holds this player's last session, `dial` waits and tries again, `staleSessionWaits`), and synchronize `StartGameContext` (with `clientGameData`: a copy that may hold the see-through blocks) (`internal/proxy/relay.go:36`, `internal/proxy/relay.go:762`).
3. Evaluate `evaluatePrivateAccess` against authentication, client/server `IdentityData`, and `target.ID`; if denied, leave `s.hacks = nil` and preserve plain passthrough (`internal/proxy/relay.go:805`, `internal/proxy/access.go:61`).
4. Initialize `session` stores (`ChunkCache`, `WorldMap`, `Visuals`, `nav.Tracker`, `EntityIndex`, `hack.Manager`), apply `StartGame` (`internal/proxy/relay.go:826-836`) and restore any `xrayCarry`. Then, with private modules: `bindGameLook`, `restoreTools` (before `Start`, so an `on_join` macro's tool change is not overwritten), `hacks.Start`, `bindAutoBuild`, `applyAutoPreset` (`internal/proxy/relay.go:997-1010`, `internal/proxy/autobuild.go:43`).
5. Run `clientToServer` (`internal/proxy/session.go:117-222`) and `serverToClient` (`internal/proxy/session.go:235-313`; after a death the dropped-items line is said once on respawn; falling sand and gravel, `UpdateBlockSynced`, is handed on as a plain `UpdateBlock`, the game gets the original) concurrently with the 20 Hz `hack.Manager` tick loop and 1 Hz HUD loop (`internal/proxy/session.go:315`; `showHUDLocked` sends the line to the Game Look info panel when this game has one, else to the action bar).
6. On exit, stop `hack.Manager`, unbind session from `Proxy.sessions` and `autoBuildOwners`, and if upstream dropped under `maxAutoReconnects` (`3` per 2 min), send a reconnect transfer (`internal/proxy/relay.go:94-126`).

## If you change this

- **Hits:** `internal/proxy/relay.go`, `internal/proxy/session.go`, `internal/proxy/session_test.go`, `internal/proxy/autoreconnect_test.go`, `internal/proxy/reliability_test.go`, `internal/proxy/gamelook.go`
- **Does not hit:** `internal/launcher/mumu.go`, `cmd/mumu-relay`

## Surfaces

| Surface | Role |
|---|---|
| Local Bedrock client (MuMu) | connects to `listen_addr` (`127.0.0.1:19135`) |
| Upstream Realm / BDS | dialed per join via NetherNet or RakNet |
| World Launcher (`/api/health`, `/api/live`, `/api/feed`) | observes active session count, upstream state, and live telemetry |

## See

- Objects: [../objects/relay/proxy.md](../objects/relay/proxy.md), [../objects/relay/session.md](../objects/relay/session.md), [../objects/modules/hack-manager.md](../objects/modules/hack-manager.md), [../objects/world-view/xray.md](../objects/world-view/xray.md)
- Source: `internal/proxy/relay.go`, `internal/proxy/session.go`, `internal/proxy/gamelook.go`, `internal/proxy/access.go`
