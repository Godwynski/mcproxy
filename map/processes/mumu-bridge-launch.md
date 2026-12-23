---
type: process
status: verified
verified_date: 2026-12-21
description: World Launcher Play flow, ADB TCP reverse + mumu-relay UDP bridge setup, deep-link launch, and watchdog recovery
consumes: [../objects/surfaces/world-launcher.md, ../objects/relay/target.md]
produces: [../objects/relay/mumu-bridge.md]
---

# mumu-bridge-launch

Prepares the MuMu Android emulator bridge (ADB connection, TCP signaling reverse, and in-guest `mumu-relay` UDP forwarder), selects the target Realm, and opens Minecraft via deep link—plus background recovery when idle.

## Input → Movement → Output

Takes a **Play in MuMu** (`POST /api/realm/play`), **Play local world** (`POST /api/world/play`), **Start MuMu** / **Reconnect MuMu** (`POST /api/bridge/recover`), or periodic `BridgeWatchdog` tick. Verifies ADB connectivity, ensures `adb reverse tcp:<port> tcp:<port>` and `/data/local/tmp/mumu-relay` are live, and launches `minecraft://connect/...` (cold-opening when no session is active). Leaves MuMu bridged to `127.0.0.1:<port>` on the Windows host.

## Why this shape

Serializing bridge probes and repairs under `MuMu.bridgeMu`/`bridgeOp` prevents concurrent clicks or watchdog ticks from racing `adb` commands. Gating `BridgeWatchdog` with `CanRecover: ActiveSessions() == 0` avoids disrupting an active player's UDP relay mid-game.

## Steps

1. User clicks **Play in MuMu** (`POST /api/realm/play` at `internal/launcher/server.go:225`), which calls `RealmDirectory.Select(ctx, id)` (`internal/proxy/directory.go:57`, `internal/launcher/server.go:560-568`).
2. Handler calls `device.PrepareRealm(ctx, port)` (`internal/launcher/server.go:569`, `internal/launcher/bridge_health.go:39`).
3. `MuMu.checkBridge` connects ADB (checking `adb` in `PATH`, cached active serial, configured serial, `adb connect`, online `adb devices` via `parseOnlineADBDevices`, and MuMu default ports `16384/16416/16448/16480`), checks/restores `adb reverse tcp:<port>`, pushes `mumu-relay` if missing/stale, and starts `/data/local/tmp/mumu-relay` forwarding UDP to `10.0.2.2:<port>` (`internal/launcher/mumu.go:124-176`, `internal/launcher/bridge_health.go:55-95`).
4. Handler opens `minecraft://connect/?serverUrl=127.0.0.1&serverPort=<port>` via `openLink` (guarding `h.device == nil`, using `OpenCold` when `ActiveSessions() == 0`) (`internal/launcher/server.go:571-572`, `internal/launcher/server.go:617-628`).
5. In the background, `BridgeWatchdog.Run` probes health every `-mumu-watchdog` (`15s`) and repairs only while `ActiveSessions() == 0` (`cmd/proxy/main.go:265-273`, `internal/launcher/mumu.go:428`).

## If you change this

- **Hits:** `internal/launcher/mumu.go`, `internal/launcher/bridge_health.go`, `internal/launcher/server.go`, `internal/launcher/web/core.js` (`checkRows`, `playButtonState`), `cmd/mumu-relay/main.go`
- **Does not hit:** `internal/hack/`, `internal/xray/`, `internal/worldmap/`

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (`/` Play, `/api/realm/play`, `/api/bridge/recover`, `/api/health`) | user trigger and health indicator |
| MuMu Player ADB (`127.0.0.1:16416`) | executes `adb connect`, `adb reverse`, `adb push`, `adb shell` |
| `/data/local/tmp/mumu-relay` (Android guest) | forwards Minecraft UDP gameplay to `10.0.2.2:<port>` |

## See

- Objects: [../objects/relay/mumu-bridge.md](../objects/relay/mumu-bridge.md), [../objects/surfaces/world-launcher.md](../objects/surfaces/world-launcher.md), [../objects/relay/target.md](../objects/relay/target.md)
- Source: `internal/launcher/server.go`, `internal/launcher/mumu.go`, `internal/launcher/bridge_health.go`, `cmd/mumu-relay/main.go`
