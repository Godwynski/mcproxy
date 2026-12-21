---
type: process
status: verified
verified_date: 2026-12-21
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

1. Parse CLI flags (`-config`, `-target`, `-debug`, `-version`, `-doctor` read-only preflight checks, `-log-file`, `-log-level`, `-log-json`, `-launcher`, `-control`, `-mumu-*`, `-keybinds`, `-autoreconnect`), initialize rotating `slog` + `LogBuffer` tee, and route fatal runtime crashes to `crash.log` beside the log file via `logging.CaptureCrashes` (`cmd/proxy/main.go:32-88`, `internal/logging/crash.go:18-34`).
2. Load and validate `config.json` (including `remote_transport`) and select the active target (`cmd/proxy/main.go:93-106`, `internal/config/config.go:38-133`).
3. Probe UDP4 listen port and TCP4 launcher port to fail fast on duplicate instances (`cmd/proxy/main.go:107-110`, `cmd/proxy/main.go:375-393`).
4. Load or refresh Microsoft OAuth token from `token.json` (`cmd/proxy/main.go:112-121`, `internal/auth/token.go:21-39`).
5. Resolve upstream `Target` or open `RealmDirectory` when `-launcher` is enabled (`cmd/proxy/main.go:123-144`).
6. Open NetherNet (`nethernet.pem`) or RakNet listener (`cmd/proxy/main.go:153-166`) and attach `ProfileStore`, `WaypointStore`, `hacks.json`, `binds.json`, aliases, and auto-presets (`cmd/proxy/main.go:168-189`).
7. Start optional `config.Watch` hot-reloader (`cmd/proxy/main.go:195-210`), Windows hotkey listener (`cmd/proxy/main.go:211-224`), `MuMu` walker (`cmd/proxy/main.go:225`), World Launcher + `BridgeWatchdog` (`cmd/proxy/main.go:227-274`), `-control` endpoint bound via `listenControl` (`cmd/proxy/main.go:275-302`), and emergency shutdown hook (`cmd/proxy/main.go:303-306`).
8. Run graceful shutdown goroutine (`ctl`, `launcherServer`, `device`, 5s `p.Shutdown`) while blocking in `p.Serve()` until `SIGINT`/`SIGTERM` or `/api/shutdown` (`cmd/proxy/main.go:300-329`). `scripts/start.ps1` launches the exe with `CREATE_BREAKAWAY_FROM_JOB` so closing the launching terminal/agent job does not kill it.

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
