# Reliability (`reliability`)

## Current State & Root Cause of Live Drop

The last live session ended with:
`disconnected ... reason="read packet ...: nethernet: ICE transport entered unrecoverable state: failed"`

Even though `-autoreconnect` defaults to `true`, `internal/proxy/relay.go` failed to keep the player connected for three reasons:
1. **Misattributed upstream errors:** `clientToServer()` writes to `s.server` at ~20 Hz (`PlayerAuthInput`). When the upstream NetherNet ICE transport fails, a write error in `clientToServer()` can win the `<-done` race over `serverToClient()`, arriving with `first.upstream == false` and skipping auto-reconnect entirely. Conversely, if the client-side NetherNet link (via MuMu's `mumu-relay`) died, `conn.Context().Err() != nil` prevents sending a `Transfer`.
2. **No backoff or dial retry:** When `serverToClient()` did win the race, `relay.go` sent `packet.Transfer` immediately with zero backoff and immediately closed `conn` once `server.Close()` unblocked `clientToServer()`. During a Realm/ICE hiccup, instant reconnects burn through `maxAutoReconnects` (3) in seconds, causing the 4th drop to fall through to a plain `disconnected` log line (without `autoReconnect=true`).
3. **Missing operational safeguards:**
   - No `recover()` around session goroutines (`handle`, `clientToServer`, `serverToClient`, `runHUDLoop`, `StartGame`/`DoSpawn`) — any panic kills the whole proxy.
   - `internal/launcher/mumu.go` has `Health` and `PrepareRealm`, but recovery is manual only; after a MuMu reboot, `adb reverse` and `/data/local/tmp/mumu-relay` stay missing until manually repaired.
   - No `/api/health` endpoint exposing uptime, upstream state, last error, bridge state, and reconnect count.
   - `cmd/proxy/main.go` only handles `os.Interrupt` (not `SIGTERM`), calls `p.Close()` without notifying connected clients, does not drain active sessions, and does not enforce a 5 s shutdown budget or flush logs.

## Design

### 1. Upstream Drop Handling (`internal/supervise/backoff.go`, `internal/proxy/relay.go`, `internal/proxy/session.go`)
- **Error classification:** Wrap upstream write errors in `clientToServer()` as `upstreamError` and client write errors in `serverToClient()` as `clientError`. Reconnect only on transport failures; never reconnect on `minecraft.DisconnectError` (deliberate server kick/disconnect), `.cut`/`.dropcut`, `context.Canceled`, `*supervise.PanicError`, or proxy shutdown.
- **Bounded exponential backoff with jitter:** `supervise.Backoff` computes `min(Initial * Factor^(attempt-1), Max)` with configurable symmetric jitter (`+/- Jitter`). On an upstream transport drop, the proxy notifies the player in chat with the attempt number and delay, waits for the backoff (cancellable by client disconnect or proxy shutdown), saves X-ray carry state, sends `packet.Transfer` to `127.0.0.1:<port>`, flushes, and gives the client a brief window to close before closing `conn`.
- **Max attempts:** Retains the per-player sliding-window cap (`maxAutoReconnects` in `autoReconnectWindow`, configurable for tests). Exceeding the cap sends a clear disconnect message and logs the exhaustion.

### 2. Panic Isolation (`internal/supervise/recover.go`, `internal/proxy/relay.go`)
- `supervise.Run(log, name, fn)` recovers panics, logs `goroutine`, `panic`, and `debug.Stack()`, and returns `*supervise.PanicError`.
- Wraps `handle`, `StartGame`, `DoSpawn`, `clientToServer`, `serverToClient`, and `runHUDLoop`.
- A panic in `runHUDLoop` signals `done` so the affected session tears down cleanly; the panicking client receives a clean disconnect while `Serve()` and all other sessions continue unaffected.

### 3. MuMu Bridge Watchdog (`internal/launcher/mumu.go`)
- `BridgeWatchdog` runs an optional periodic check (`Interval > 0` and non-empty `MuMu.Serial`; disabled otherwise).
- Each tick calls `MuMu.Health(ctx, port)` through the existing `MuMu.run` runner abstraction.
- When status is `"degraded"` (ADB connected, TCP reverse or UDP relay missing) and `CanRecover` allows it, it runs `MuMu.PrepareRealm(ctx, port)` to restore both `adb reverse` and `/data/local/tmp/mumu-relay`. Offline emulators are logged and retried on subsequent ticks.
- Wired in `cmd/proxy/main.go` via `-mumu-watchdog` (default `15s`, `0` disables).

### 4. Health Endpoint (`internal/launcher/health.go`, 1 route line in `internal/launcher/server.go`)
- `Proxy.HealthSnapshot()` returns `HealthStats`: `uptime_seconds`, `active_sessions`, `upstream_state`, `last_error`, `reconnect_count`.
- `GET /api/health` returns JSON with those fields plus `bridge` (`BridgeHealth`) and overall `status` (`"ok"` or `"degraded"`).

### 5. Graceful Shutdown (`internal/proxy/relay.go`, `cmd/proxy/main.go`)
- `Proxy.Shutdown(ctx)` marks the proxy shutting down (rejecting new sessions and suppressing auto-reconnect), sends `"Proxy is shutting down."` to all connected clients, closes the listener and upstream links, waits for active session goroutines via `sync.WaitGroup` until `ctx` expires, then closes ICE/status resources.
- `cmd/proxy/main.go` traps `os.Interrupt` and `syscall.SIGTERM`, runs `server.Shutdown` and `p.Shutdown` within a 5 s timeout, and flushes `os.Stdout`/`os.Stderr`.

## Unverified Live
- Live Realm NetherNet ICE drop + Bedrock client `Transfer` handling after backoff delay (verified via local RakNet fake upstream/client tests).
- Live MuMu emulator reboot detection and `adb reverse` / `mumu-relay` restoration (verified via fake `MuMu.run` runner tests; no live `adb` invoked).
- Live OS `SIGTERM` delivery on Windows/Linux (verified via `Proxy.Shutdown(ctx)` behavioural tests).
