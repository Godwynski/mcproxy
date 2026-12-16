# Task D: Packaging and ops (`ops`)

## Current state
- `cmd/proxy/main.go` logs plain text to `os.Stdout` via `slog.NewTextHandler` with only a `-debug` boolean flag. Operators redirect stdout manually (`live.log`).
- No version metadata (`-version` or `-ldflags -X`) is embedded into binaries.
- Binaries are built ad hoc (`proxy.exe`, `proxy-next.exe`, `proxy.prev.exe`). Each new binary path triggers a Windows Firewall prompt unless `scripts/firewall-setup.ps1` has allowed the stable `proxy.exe` path.
- No build, start, stop, or user-login startup scripts exist.
- When a second proxy starts on an already-bound port, `proxy.Listen` / `proxy.ListenNetherNet` / `net.Listen` surfaces a raw OS bind error (`WSAEADDRINUSE` / `EADDRINUSE`) only after Microsoft sign-in and Realm resolution finish.
- `README.md` does not exist; operational notes are scattered in `docs/archive/plan-2026-11.md`.
- `internal/udprelay` exists and is tested, and `docs/archive/plan-2026-11.md` documents building `./cmd/mumu-relay` with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`, but `cmd/mumu-relay` is not present in this worktree.

## Gaps found
1. **Unstable build output & lock hazards:** ad hoc binary names break the `scripts/firewall-setup.ps1` rule, and overwriting a running `proxy.exe` fails mid-build.
2. **Unbounded logs & stdout-only output:** redirected `live.log` grows without bound, cannot be switched to JSON or fine-grained levels, and loses stderr visibility.
3. **No version identity:** impossible to tell which commit or build time a running `proxy.exe` came from.
4. **Slow, cryptic duplicate-instance failure:** a second instance runs OAuth/Realm lookup before failing with a raw socket bind error.
5. **Manual lifecycle & onboarding:** no hidden background start/stop scripts, no non-admin Startup shortcut installer, and no single-page `README.md`.

## Design chosen and why
- **`internal/version`:** small package exporting `Version`, `Commit`, and `BuildDate` vars (populated via `-ldflags -X`) plus `String()`. Wired into `cmd/proxy/main.go` via `-version`.
- **`internal/logging`:** stdlib-only, mutex-protected `RotatingWriter` defaulting to `logs/proxy.log`, 10 MB per file, keeping 5 files (`proxy.log` + `.1`..`.4`). Preserves existing file size on reopen, handles `MaxFiles == 1` by truncating without backups, and writes oversized single records without infinite rotation. `Setup(Options)` parses `-log-level` (`debug`/`info`/`warn`/`error`), chooses text or JSON (`-log-json`), and fans out to stderr + rotating file via `io.MultiWriter` (or stderr-only when `-log-file=""`).
- **Single-instance check (`cmd/proxy/main.go`):** probes `cfg.ListenAddr` (UDP) and `*launcherAddr` (TCP, when set) right after `config.Load` and also classifies `WSAEADDRINUSE`/`EADDRINUSE` on the real listeners, exiting immediately with a clear message before OAuth/Realm calls. Kept minimal to avoid merge conflicts with other tasks touching `main.go`.
- **`build.ps1` (PS 5.1):** runs `go vet ./...` and `go test ./... -count=1` unless `-SkipTests`, embeds version/commit/UTC build time via `-ldflags -X`, compiles `cmd/proxy` to `proxy.exe.tmp`, checks for a running/locked `proxy.exe` (stopping cleanly only with `-Restart`), swaps `proxy.exe` -> `proxy.prev.exe` and `proxy.exe.tmp` -> `proxy.exe` (rolling back on swap failure), and cross-builds `./cmd/mumu-relay` (`linux/amd64`, `CGO_ENABLED=0`) when that directory exists (warning clearly when absent rather than failing the proxy build).
- **`scripts/*.ps1` (PS 5.1):**
  - `start.ps1`: refuses a second instance (checks matching `proxy.exe` path and launcher port), launches `proxy.exe` hidden with `-launcher 127.0.0.1:8787` and file logging, and polls `http://127.0.0.1:8787/` (not `/api/status`, to avoid triggering ADB checks) until HTTP 200 or process exit.
  - `stop.ps1`: stops only `proxy.exe` processes matching this directory's binary path.
  - `install-startup.ps1` / `uninstall-startup.ps1`: manages a `.lnk` shortcut in `[Environment]::GetFolderPath('Startup')` via `WScript.Shell` — no Task Scheduler, no admin.
- **`README.md`:** concise operator guide covering setup, `config.json`, auth, firewall, MuMu bridge, build/run scripts, launcher URL, chat commands, and troubleshooting.

## Unverified live
- Running `proxy.exe` against a live Realm or MuMu emulator (prohibited by worktree rules).
- End-to-end execution of `scripts/start.ps1` / `stop.ps1` against a running `proxy.exe`, Windows Firewall prompt suppression via `scripts/firewall-setup.ps1`, and Windows login execution of the Startup `.lnk` shortcut.
- Cross-building and running `mumu-relay` inside MuMu (since `cmd/mumu-relay` is absent in this worktree).
