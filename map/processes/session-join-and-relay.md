---
type: process
status: verified
verified_date: 2026-12-23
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

1. `Proxy.Serve()` accepts a Bedrock client and spawns `p.handle(conn)` (`internal/proxy/relay.go:628`, `internal/proxy/relay.go:693`).
2. Resolve upstream target (`target.snapshot().Resolve(ctx)`), dial upstream within `dialTimeout` (`60s`; when the server still holds this player's last session, `dial` waits and tries again, `staleSessionWaits`), and synchronize `StartGameContext` (`internal/proxy/relay.go:33`, `internal/proxy/relay.go:726`).
3. Evaluate `evaluatePrivateAccess` against authentication, client/server `IdentityData`, and `target.ID`; if denied, leave `s.hacks = nil` and preserve plain passthrough (`internal/proxy/relay.go:764`, `internal/proxy/access.go:61`).
4. Initialize `session` stores (`ChunkCache`, `WorldMap`, `Visuals`, `nav.Tracker`, `EntityIndex`, `hack.Manager`), apply `StartGame` (`internal/proxy/relay.go:802-812`), restore any `xrayCarry`, and bind AutoBuild ownership (`internal/proxy/autobuild.go:43`).
5. Run `clientToServer` (`internal/proxy/session.go:119-168`) and `serverToClient` (`internal/proxy/session.go:228-311`; falling sand and gravel, `UpdateBlockSynced`, is handed on as a plain `UpdateBlock`, the game gets the original) concurrently with the 20 Hz `hack.Manager` tick loop and 1 Hz HUD loop (`internal/proxy/session.go:313`).
6. On exit, stop `hack.Manager`, unbind session from `Proxy.sessions` and `autoBuildOwners`, and if upstream dropped under `maxAutoReconnects` (`3` per 2 min), send a reconnect transfer (`internal/proxy/relay.go:89-121`).

## If you change this

- **Hits:** `internal/proxy/relay.go`, `internal/proxy/session.go`, `internal/proxy/session_test.go`, `internal/proxy/autoreconnect_test.go`, `internal/proxy/reliability_test.go`
- **Does not hit:** `internal/launcher/mumu.go`, `cmd/mumu-relay`

## Surfaces

| Surface | Role |
|---|---|
| Local Bedrock client (MuMu) | connects to `listen_addr` (`127.0.0.1:19135`) |
| Upstream Realm / BDS | dialed per join via NetherNet or RakNet |
| World Launcher (`/api/health`, `/api/live`, `/api/feed`) | observes active session count, upstream state, and live telemetry |

## See

- Objects: [../objects/relay/proxy.md](../objects/relay/proxy.md), [../objects/relay/session.md](../objects/relay/session.md), [../objects/modules/hack-manager.md](../objects/modules/hack-manager.md), [../objects/world-view/xray.md](../objects/world-view/xray.md)
- Source: `internal/proxy/relay.go`, `internal/proxy/session.go`, `internal/proxy/access.go`
