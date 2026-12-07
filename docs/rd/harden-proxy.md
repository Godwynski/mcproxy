# K1: Hardening, proxy/launcher side (`harden-proxy`)

## Current state & verification of claims

1. **Auto-reconnect hang (`internal/proxy/relay.go`):** Confirmed. After `Transfer` + `Flush`, `handle` closes `server` and calls `drain()` before closing `conn`. Because `clientToServer` remains blocked in `conn.ReadPacket()`, `drain()` hangs indefinitely if the client does not close first. The cancelled-backoff branch also calls `drain()` without closing `conn`.
2. **Shutdown hangs mid-dial/spawn (`internal/proxy/relay.go`):** Confirmed. `handle` derives dial context only from `conn.Context()` and calls `conn.StartGame` / `server.DoSpawn` without context. Sessions not yet in `p.sessions` are untouched by `Shutdown`, stalling `p.wg.Wait()` until the shutdown deadline.
3. **Data race at session start (`internal/proxy/relay.go`):** Confirmed. After inserting `s` into `p.sessions`, `handle` reads `s.xray && s.usesGlassLocked()` outside `s.mu`, racing with concurrent readers/mutators.
4. **Chat send safety (`internal/proxy/social.go`, `internal/launcher/social_api.go`):** Partially confirmed.
   - Control characters (`\r`, `\n`, `\x00`, etc.) are not rejected.
   - No 2 s rate limit / HTTP 429 exists.
   - `XUID` and `SourceName` are **already** populated from `active.client.IdentityData()` in `social.go` (matching normal client chat forwarding in `session.go`). We add an explicit regression test for `XUID`.
5. **Launcher middleware (`internal/launcher/server.go`, `macro_api.go`):** Partially confirmed.
   - `macro_api.go` `putMacrosFile` **already** has no separate `h.addr` check and works over `localhost:<port>`.
   - `server.go` checks `Origin == "http://"+r.Host` and `Content-Type: application/json` only for `POST`, `PUT`, `DELETE`, omitting `PATCH` and other non-GET/HEAD methods.
   - All `internal/launcher/web/*.js` mutation `fetch()` calls already send `Content-Type: application/json`.
6. **Macro controller (`internal/proxy/macro_bridge.go`, `internal/launcher/macro_api.go`):** **Already implemented.** `*proxy.Proxy` already implements `MacroStatus`, `MacroRun`, `MacroStop`, `MacroReload`, and `MacrosFilePath` via `s.hacks.Module("macro")` (`*hack.MacroMod`), and `postMacros` returns 409 on errors. We add a compile-time interface check and a real `*proxy.Proxy` regression test.
7. **Graceful stop (`internal/launcher/server.go`, `cmd/proxy/main.go`, `scripts/stop.ps1`):** Confirmed. `scripts/stop.ps1` calls `Stop-Process` directly, skipping graceful shutdown and map tile flushes. No `POST /api/shutdown` endpoint exists. `build.ps1 -Restart` already invokes `scripts/stop.ps1`.
8. **Launcher Play cold start (`internal/launcher/mumu.go`, `server.go`):** Confirmed. `MuMu.Open` never runs `am force-stop com.mojang.minecraftpe` when idle.

## Chosen design

- **1 (Auto-reconnect):** Wait up to `transferCloseGrace` (50 ms) for `conn.Context().Done()`, then close `conn` and `server`, then `drain()`. On cancelled backoff, send shutdown disconnect if shutting down, then close `conn` and `server` before `drain()`.
- **2 (Mid-dial/spawn shutdown):** Add a proxy lifecycle context (`lifeCtx`/`lifeCancel`) cancelled in `markShuttingDown()`. Derive `handle`'s dial and spawn context from both `conn.Context()` and `lifeCtx` via `context.AfterFunc`, and use `conn.StartGameContext` / `server.DoSpawnContext`.
- **3 (Session start race):** Lock `s.mu` before checking `s.xray && s.usesGlassLocked()`.
- **4 (Chat safety):** Reject any `unicode.IsControl(r)` rune in `Proxy.SendChat` (`ErrInvalidChat`) and `socialChatSend` (400). Enforce a 2 s cooldown (`ChatSendCooldown`) in `Proxy.SendChat` under `p.mu`, returning `ErrChatRateLimited`, mapped to HTTP 429 in `social_api.go`.
- **5 (Middleware):** Guard all non-GET/HEAD methods (`r.Method != http.MethodGet && r.Method != http.MethodHead`) with Origin + `application/json` checks.
- **6 (Macro controller):** Keep existing `macro_bridge.go`; add compile-time `var _ macroController = (*proxy.Proxy)(nil)` and live proxy test.
- **7 (Graceful stop):** Add `NewWithShutdown` and `POST /api/shutdown` (same middleware, triggers `stop()` once asynchronously after writing 200). Wire in `cmd/proxy/main.go`. Update `scripts/stop.ps1` to POST `/api/shutdown` first, wait up to 8 s, then fall back to `Stop-Process -Force`.
- **8 (Cold start):** Add `MuMu.OpenCold(ctx, link)` (runs `am force-stop com.mojang.minecraftpe` before `am start`) and an optional `coldOpener` interface in `server.go`. Use `OpenCold` for `minecraft://connect` links when `ActiveSessions() == 0`; keep `Open` when a session is active.

## Unverified live

- MuMu Android `am force-stop com.mojang.minecraftpe` followed by `minecraft://connect` warm/cold reconnect behaviour on a live emulator.
- Live Realm acceptance of proxy-injected `packet.Text` chat with `XUID` and 2 s pacing.
- End-to-end Windows `scripts/stop.ps1` against a live `proxy.exe` process.
