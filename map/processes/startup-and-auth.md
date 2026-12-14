---
type: process
status: verified
verified_date: 2026-12-14
description: Boot sequence from CLI flags and config.json through OAuth, listener, stores, keybinds, and World Launcher
consumes: [../objects/relay/config.md, ../objects/relay/target.md]
produces: [../objects/relay/proxy.md, ../objects/surfaces/world-launcher.md, ../objects/relay/mumu-bridge.md]
---

# startup-and-auth

Boots `proxy.exe` from `config.json` and CLI flags into a live Bedrock listener, authenticated upstream target, persistent stores, Windows hotkey loop, MuMu walker/watchdog, and optional World Launcher HTTP server.

## Input → Movement → Output

Reads `config.json` and `token.json` (or triggers Microsoft device-code sign-in). Validates ports and transport, resolves the upstream target/Realm directory, opens the NetherNet or RakNet listener, wires stores (`%APPDATA%/mcproxy/*`), and starts background loops. Leaves a running `Proxy` serving Bedrock connections and an HTTP server at `127.0.0.1:8787` when `-launcher` is passed.

## Why this shape

Signing in and checking port availability before starting background goroutines surfaces auth or duplicate-instance failures immediately. `Launcher` requires `listen_transport: "nethernet"` because MuMu Realm play depends on loopback TCP signaling + UDP relay.

## Steps

1. Parse CLI flags (`-config`, `-target`, `-launcher`, `-control`, `-mumu-*`, `-keybinds`, `-autoreconnect`) and initialize rotating `slog` + `LogBuffer` tee, and route fatal runtime crashes to `crash.log` beside the log file via `logging.CaptureCrashes` (`cmd/proxy/main.go:32-75`, `internal/logging/crash.go:18-34`).
2. Load and validate `config.json` and select the active target (`cmd/proxy/main.go:77-90`, `internal/config/config.go:37-120`).
3. Probe UDP4 listen port and TCP4 launcher port to fail fast on duplicate instances (`cmd/proxy/main.go:91-94`, `cmd/proxy/main.go:317-335`).
4. Load or refresh Microsoft OAuth token from `token.json` (`cmd/proxy/main.go:96-105`, `internal/auth/token.go:20-38`).
5. Resolve upstream `Target` or open `RealmDirectory` when `-launcher` is enabled (`cmd/proxy/main.go:107-128`).
6. Open NetherNet (`nethernet.pem`) or RakNet listener (`cmd/proxy/main.go:137-150`) and attach `ProfileStore`, `WaypointStore`, `hacks.json`, `binds.json`, aliases, and auto-presets (`cmd/proxy/main.go:152-173`).
7. Start optional `config.Watch` hot-reloader (`cmd/proxy/main.go:179-194`), Windows hotkey listener (`cmd/proxy/main.go:195-208`), `MuMu` walker (`cmd/proxy/main.go:209`), World Launcher + `BridgeWatchdog` (`cmd/proxy/main.go:211-258`), and `-control` endpoint (`cmd/proxy/main.go:259-272`).
8. Block in `p.Serve()` until `SIGINT`/`SIGTERM` or `/api/shutdown`, log `shutdown signal received`, then run 5s graceful `Shutdown` (`cmd/proxy/main.go:273-295`). `scripts/start.ps1` launches the exe with `CREATE_BREAKAWAY_FROM_JOB` so closing the launching terminal/agent job does not kill it.

## If you change this

- **Hits:** `scripts/start.ps1` (passes CLI flags), `internal/config/config.go` & `reload.go`, `internal/proxy/relay.go`, `internal/launcher/server.go`
- **Does not hit:** packet-level hack modules (`internal/hack/mod_*.go`), `internal/xray/`

## Surfaces

| Surface | Role |
|---|---|
| `scripts/start.ps1` | launches `proxy.exe` hidden with `-launcher 127.0.0.1:8787` |
| Terminal (first run) | displays Microsoft device-code sign-in prompt |
| `%APPDATA%/mcproxy/` | stores `nethernet.pem`, `profiles.json`, `waypoints.json`, `hacks.json`, `binds.json` |

## See

- Objects: [../objects/relay/config.md](../objects/relay/config.md), [../objects/relay/proxy.md](../objects/relay/proxy.md), [../objects/relay/target.md](../objects/relay/target.md), [../objects/surfaces/world-launcher.md](../objects/surfaces/world-launcher.md)
- Source: `cmd/proxy/main.go`, `internal/logging/logging.go`
