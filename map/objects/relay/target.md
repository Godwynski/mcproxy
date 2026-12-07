---
type: object
cluster: relay
universe: live
status: verified
verified_date: 2026-12-06
entity: internal/proxy/target.go
description: Resolved runtime upstream (Realm, RakNet, or NetherNet server) and live Realm picker directory
---

# Target & RealmDirectory (`proxy.Target`, `proxy.RealmDirectory`)

`proxy.Target` encapsulates how a player join resolves to an upstream network and address, while `proxy.RealmDirectory` lets the World Launcher list and switch active Realms without restarting the proxy.

## Why this shape

Bedrock Realms hand out ephemeral addresses and wake on demand, so `Target.Resolve(ctx)` is called once per join rather than cached at startup. `Target.ID` (`"realm:<id>"` or `"server:<host:port>"`) provides the stable scope key used by profiles, waypoints, auto-presets, and AutoBuild authorization.

## Shape

- Constructors: `RakNetTarget` (mirrors foreign server status), `NetherNetTarget` (`http://` signaling + WebRTC UDP, BDS 1.26+ default), and `RealmTarget` (NetherNet + JSON-RPC signaling via `dialSignaling`).
- `RealmDirectory`: holds an `atomic.Pointer[realms.Realm]` so `Select(ctx, id)` swaps the active Realm atomically for subsequent joins; `Target.snapshot()` reads `current()`.
- Sentinel errors: `ErrRealmNotFound`, `ErrRealmClosed`.

Citations: `internal/proxy/target.go:21-36`, `internal/proxy/target.go:39-104`, `internal/proxy/directory.go:15-60`.

## Connected to

- **owns:** upstream `Resolve` closure and `minecraft.ServerStatusProvider`
- **owned-by:** [proxy.md](proxy.md)
- **joins:** [config.md](config.md) (built from selected `Config` + OAuth `TokenSource`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`realmDirectory` interface), [../surfaces/module-catalog.md](../surfaces/module-catalog.md) (`evaluatePrivateAccess` scopes by `Target.ID`)
- **looks-like-but-is-not:** `config.TargetConfig` in [config.md](config.md) (static JSON entry in `config.json`, not a resolved runtime target)

## If you change this

- **Hits:** `cmd/proxy/main.go` (target selection), `internal/launcher/server.go` (`realmDirectory` interface & `/api/realms/*`), `internal/proxy/access.go` (`Target.ID` format), `internal/nav/waypoints.go` & `internal/config/profiles.go` (keyed by `Target.ID`)
- **Does not hit:** `internal/hack/` modules (they never resolve upstreams), `internal/xray/`

## Surfaces

| Surface | Role |
|---|---|
| `cmd/proxy/main.go` | resolves initial target or opens `RealmDirectory` when `-launcher` is set |
| `internal/launcher/server.go` | lists Realms and calls `Select()` on **Play in MuMu** |
| Realms API / JSON-RPC signaling | external Microsoft/Mojang endpoints called per list/join |

## See

- Source: `internal/proxy/target.go`, `internal/proxy/directory.go`
