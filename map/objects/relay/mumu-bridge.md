---
type: object
cluster: relay
universe: live
status: verified
verified_date: 2026-12-25
entity: internal/launcher/mumu.go
description: MuMu Android ADB bridge, TCP signaling reverse, UDP gameplay relay binary, watchdog, and input walker
---

# MuMu Bridge (`launcher.MuMu`, `BridgeWatchdog`, `cmd/mumu-relay`)

`launcher.MuMu` manages the ADB link to MuMu Player (configured serial, default `127.0.0.1:16416`, with auto-discovery fallback), sets up TCP signaling reverse + the in-guest `mumu-relay` UDP forwarder, launches Minecraft deep links, and implements `hack.Walker` for AutoWalk/Miner movement input.

## Why this shape

NetherNet requires both HTTP/TCP signaling and WebRTC/UDP gameplay on the same loopback port (`127.0.0.1:19135`). ADB `reverse` forwards TCP cleanly, but cannot forward UDP—so `cmd/mumu-relay` (cross-compiled `linux/amd64` static binary using `internal/udprelay`) runs inside Android at `/data/local/tmp/mumu-relay` and forwards UDP to the Windows host at `10.0.2.2:<port>`.

## Shape

- `MuMu.connect` / `serial()`: checks ADB in `PATH` (`checkADB`), tries the cached `activeSerial`, then the configured `Serial`, `adb connect` for loopback serials, online `adb devices` (`parseOnlineADBDevices`), then MuMu 12 default ports `16384/16416/16448/16480`; the first ready one becomes `activeSerial` (under `serialMu`) and every later `adb -s` call uses it.
- `MuMu`: serializes bridge checks/repairs via `bridgeMu`/`bridgeOp`; checks three probes (`ADBConnected`, `TCPReverse`, `UDPRelay`) returning `BridgeHealth`.
- `BridgeWatchdog`: polls bridge health on `-mumu-watchdog` (default `15s`) and auto-repairs only when `CanRecover()` is true (`ActiveSessions() == 0`).
- Input injection (`mumu_keys.go`): holds keyboard/touch input inside MuMu via persistent ADB shell (`keyShell`, closed by `MuMu.Close()`) for `AutoWalk` and `DiamondMiner` (`p.SetWalker(device)` even when `-launcher` is off).
- A held key or touch is forgotten only once it is let go, or a probe shows its keyboard or display is gone (emulator restart); a failed release is tried again.
- `cmd/mumu-relay` + `internal/udprelay`: minimal UDP forwarder cross-built for `linux/amd64` (`mumu-relay`) and `linux/arm64` (`mumu-relay-arm64`), deployed to `/data/local/tmp/mumu-relay`.

Citations: `internal/launcher/mumu.go:22-79`, `internal/launcher/mumu.go:90-178`, `internal/launcher/mumu.go:430`, `internal/launcher/bridge_health.go:18-95`, `cmd/mumu-relay/main.go:13-27`, `internal/udprelay/relay.go:19`, `cmd/proxy/main.go:263-271`, `cmd/proxy/main.go:354-364`.

## Connected to

- **owns:** `BridgeHealth` probe/repair state, MuMu input shell (`keyShell`), `/data/local/tmp/mumu-relay` deployment
- **owned-by:** `cmd/proxy/main.go:224` (wired to both `Proxy` as `hack.Walker` and `launcher` as `device`)
- **joins:** [../surfaces/world-launcher.md](../surfaces/world-launcher.md), [../modules/diamond-miner.md](../modules/diamond-miner.md) (via `hack.Walker`)
- **looks-like-but-is-not:** [proxy.md](proxy.md) (`mumu-relay` is a raw UDP byte forwarder, not a Bedrock protocol proxy)

## If you change this

- **Hits:** `build.ps1` (cross-builds `mumu-relay`), `internal/launcher/server.go` (`device` / `healthReporter` / `coldOpener` interfaces), `internal/launcher/web/core.js` (`checkRows`, `playButtonState`), `internal/hack/mod_autowalk.go` & `mod_diamondminer_keys.go` (`hack.Walker`)
- **Does not hit:** RakNet direct-server sessions without MuMu, `internal/xray/`

## Surfaces

| Surface | Role |
|---|---|
| MuMu Player ADB (`127.0.0.1:16416`) | external Android emulator controlled via `adb` |
| `/data/local/tmp/mumu-relay` (inside Android guest) | pushed and executed by `PrepareRealm` |
| World Launcher (`/api/status`, `/api/health`, `/api/bridge/recover`, `/api/play/*`) | reads `BridgeHealth`, triggers repair and deep links |
| `build.ps1` | cross-builds `./cmd/mumu-relay` (`GOOS=linux GOARCH=amd64/arm64 CGO_ENABLED=0`) |

## See

- Source: `internal/launcher/mumu.go`, `internal/launcher/mumu_keys.go`, `internal/launcher/bridge_health.go`, `cmd/mumu-relay/main.go`, `internal/udprelay/relay.go`
