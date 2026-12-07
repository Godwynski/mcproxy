---
type: process
status: verified
verified_date: 2026-12-07
description: Vetting, testing, building proxy.exe and linux/amd64 mumu-relay atomically, and managing background startup
consumes: [../objects/relay/proxy.md, ../objects/relay/mumu-bridge.md, ../objects/surfaces/world-launcher.md]
produces: [../objects/relay/proxy.md, ../objects/relay/mumu-bridge.md]
---

# build-and-deploy

Runs `go vet` and `go test`, compiles `proxy.exe` with embedded version metadata and web SPA assets, swaps it atomically (keeping `proxy.prev.exe`), cross-builds `mumu-relay` for `linux/amd64`, and optionally restarts the background process via `scripts/start.ps1`.

## Input → Movement → Output

Invoked via `.\build.ps1` (optional `-SkipTests`, `-Restart`, `-Version`). Verifies code, builds temp binaries, refuses to overwrite a locked `proxy.exe` unless `-Restart` stops it first, swaps `proxy.exe` in place (preserving the Windows Firewall rule bound to that exact path), cross-builds `mumu-relay`, and restarts hidden with readiness polling on `http://127.0.0.1:8787/`.

## Why this shape

Windows Firewall rules added by `firewall-setup.ps1` and Startup shortcuts created by `scripts/install-startup.ps1` bind to the exact `proxy.exe` path. Swapping `proxy.exe` in place (with `proxy.prev.exe` rollback on error) avoids re-triggering UAC firewall prompts on every rebuild.

## Steps

1. Unless `-SkipTests`, run `go vet ./...` and `go test ./... -count=1` (`build.ps1:44-56`).
1b. Run `map/_tools/heal.py` (System map self-heal); a non-zero exit only warns, never fails the build (`build.ps1:58-71`).
2. Stamp `mcproxy/internal/version` (`Version`, `Commit`, `BuildDate`) via `-ldflags` and build `proxy.exe.tmp` from `./cmd/proxy` (`build.ps1:73-109`).
3. Detect running/locked `proxy.exe`; fail cleanly unless `-Restart` is set, in which case run `scripts\stop.ps1` and wait up to 10s for unlock (`build.ps1:111-135`).
4. Move `proxy.exe` -> `proxy.prev.exe` and `proxy.exe.tmp` -> `proxy.exe`, rolling back on failure (`build.ps1:137-155`).
5. Cross-build `./cmd/mumu-relay` with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0` and move into `mumu-relay` (`build.ps1:157-184`).
6. If `-Restart`, invoke `scripts\start.ps1`, which refuses duplicate instances, starts `proxy.exe` in a hidden console with `CREATE_BREAKAWAY_FROM_JOB` (so it outlives the terminal/agent job that launched it) and `-launcher 127.0.0.1:8787`, and polls `http://127.0.0.1:8787/` until ready (`build.ps1:186-193`, `scripts/start.ps1:16-149`).

## If you change this

- **Hits:** `build.ps1`, `scripts/start.ps1`, `scripts/stop.ps1`, `scripts/install-startup.ps1`, `firewall-setup.ps1`, `internal/version/version.go`, `map/_tools/heal.py` (healer step)
- **Does not hit:** runtime Go packages (`internal/proxy/`, `internal/hack/`, etc.)

## Surfaces

| Surface | Role |
|---|---|
| `proxy.exe` & `proxy.prev.exe` (repo root) | stable binary path referenced by Windows Firewall and Startup shortcut |
| `mumu-relay` (repo root) | Linux/amd64 static binary pushed to MuMu by `PrepareRealm` |
| Windows Startup folder (optional) | created by `scripts/install-startup.ps1` pointing to `scripts/start.ps1` |
| Windows Firewall inbound rule | created by `firewall-setup.ps1` for `<repo>\proxy.exe` |

## See

- Objects: [../objects/relay/proxy.md](../objects/relay/proxy.md), [../objects/relay/mumu-bridge.md](../objects/relay/mumu-bridge.md), [../objects/surfaces/world-launcher.md](../objects/surfaces/world-launcher.md)
- Source: `build.ps1`, `scripts/start.ps1`, `scripts/stop.ps1`, `firewall-setup.ps1`, `internal/version/version.go`, `map/_tools/heal.py` (healer step)
