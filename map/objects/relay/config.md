---
type: object
cluster: relay
universe: live
status: verified
verified_date: 2026-12-21
entity: internal/config/config.go
description: Startup config.json, hot-reload watcher, per-target WorldProfile store, and Microsoft OAuth token cache
---

# Config, Profiles & Auth (`config.Config`, `config.ProfileStore`, `auth.TokenSource`)

Startup configuration lives in repo-root `config.json`, per-target X-ray/HUD preferences live in `%APPDATA%/mcproxy/profiles.json`, and Microsoft OAuth refresh tokens live in `token.json` (protected to the current Windows user).

## Why this shape

Splitting startup/static routing (`config.json`) from mutable per-world UI preferences (`profiles.json`) and credentials (`token.json`) keeps secrets and runtime edits out of the user's hand-edited config file. `config.Watch` polls `config.json` when `hot_reload: true`, applying safe keys (`aliases`, `auto_presets`) live and logging restart-only keys.

## Shape

- `config.Config`: `listen_addr` (default `127.0.0.1:19132`), `listen_transport` (`nethernet` for Realms, `raknet` otherwise), `realm` OR `remote_addr` OR `targets[]` (never combined), `remote_transport` (`raknet` default or `nethernet` for `remote_addr`, also per-target), `token_cache`, `aliases`, `auto_presets`, `hot_reload`.
- `config.ProfileStore`: atomic JSON store (`fsutil`) mapping `targetID` -> `WorldProfile` (X-ray preset/ores/style where legacy `both`/`glass` migrate to `outline`, `xray_through_walls` defaulting to `true`, `coordinates`, HUD, favorites).
- `auth.TokenSource`: loads/refreshes Microsoft Live OAuth token, prints device-code prompt on first run, enforces regular file + Windows ACL (`protectTokenFile`), saves atomically via `rand.Text()` temp file + `Sync` + rename.

Citations: `internal/config/config.go:14-35`, `internal/config/config.go:38-133`, `internal/config/profiles.go:24-54`, `internal/config/profiles.go:126-199`, `internal/config/reload.go:12-53`, `internal/auth/token.go:21-61`.

## Connected to

- **owns:** `config.json` validation, `profiles.json` persistence, `token.json` ACL + refresh
- **owned-by:** `cmd/proxy/main.go:93-121`, `cmd/proxy/main.go:170-209`
- **joins:** [proxy.md](proxy.md), [target.md](target.md), [../surfaces/module-catalog.md](../surfaces/module-catalog.md)
- **looks-like-but-is-not:** `%APPDATA%/mcproxy/hacks.json` (owned by [../modules/hack-manager.md](../modules/hack-manager.md), not `ProfileStore`)

## If you change this

- **Hits:** `cmd/proxy/main.go` (startup wiring & hot-reload callback), `internal/proxy/config_wiring.go`, `config.example.json`, `README.md`
- **Does not hit:** `internal/hack/presets.go` (`hacks.json` schema is independent), `internal/launcher/web/` (unless adding new config API fields)

## Surfaces

| Surface | Role |
|---|---|
| `config.json` (repo root) | user-edited startup config; polled by `config.Watch` |
| `token.json` (repo root) | local Microsoft OAuth refresh token (user-only ACL; never commit) |
| `%APPDATA%/mcproxy/profiles.json` | read/written by `ProfileStore` on X-ray/HUD/favorite changes |
| `scripts/start.ps1` | passes `-config config.json` to `proxy.exe` |

## See

- Source: `internal/config/config.go`, `internal/config/profiles.go`, `internal/config/reload.go`, `internal/config/aliases.go`, `internal/auth/token.go`, `internal/auth/token_windows.go`, `internal/fsutil/atomic.go`
