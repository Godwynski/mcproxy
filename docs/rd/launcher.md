# Launcher / Dashboard UX (`launcher`)

## Current State
- `internal/launcher/server.go` embeds `internal/launcher/web/*` via `embed.FS` and serves static assets plus JSON APIs: `GET /api/realms`, `/api/worlds`, `/api/status`, `/api/modules`, and `POST /api/realm/play`, `/api/world/play`, `/api/minecraft/open`, `/api/bridge/recover`, `/api/hack/toggle`, `/api/hack/set`, `/api/command`.
- Security in `server.go` checks `r.Host == addr` and `Origin == "http://"+addr` on POSTs, and `decode()` checks `Content-Type: application/json` per handler rather than in middleware.
- `web/index.html`, `app.js`, `panel.js`, and `style.css` render a dark-only dashboard with a Realm hero card, a basic Control panel for hacks (switches + range/checkbox/select controls), Realms/Local worlds lists, a command cheat sheet, and an "All modules" search list.
- `cmd/proxy/main.go` writes `slog` text logs only to `os.Stdout`; there is no in-memory log capture or log API.

## Gaps Found
1. **Module panel:** No search/filter box on the Control panel; numeric settings (`int`/`float`) only have a range slider without direct numeric entry or min/max visibility; errors only show in the top notice banner instead of inline per module; phone-width layout needs tighter stacking for controls and headers.
2. **Live status bar:** `/api/status` is fetched only on page load/actions (not polled every 2 s), does not show proxy state, connected player, or target together, and does not probe `/api/health` or `/api/targets`.
3. **Live log viewer:** Missing `slog.Handler` tee, 500-entry ring buffer, `GET /api/logs?since=N` endpoint, and UI viewer with level filter and auto-scroll.
4. **Actions:** Bridge recovery button is hidden unless degraded; no interactive command input with history.
5. **Presets UI:** No UI for `/api/presets` list/save/load/delete with 404 graceful hide.
6. **Security:** Host check rejects `localhost:<port>` (only accepts exact `addr`); `Content-Type: application/json` is not enforced uniformly in HTTP middleware (returning 415 before handlers run).
7. **Theming:** Dark theme only; no light theme or theme switcher.

## Design Choices
- **`internal/launcher/logs.go`:** `LogBuffer` (mutex-protected fixed-size ring buffer, default 500 entries, monotonic `uint64` sequence numbers) with `TeeHandler(next slog.Handler) slog.Handler` supporting `Enabled`, `Handle`, `WithAttrs`, and `WithGroup`. Wired in `cmd/proxy/main.go` via `launcher.NewWithLogs` while keeping `New` and `NewWithRuntime` backwards-compatible.
- **`GET /api/logs?since=N`:** Returns `{"entries":[...],"last_seq":N}` (400 on invalid `since`). When no `LogBuffer` is attached, returns empty list cleanly.
- **Security middleware (`server.go`):** Explicit middleware validates `Host` is `127.0.0.1:<port>` or `localhost:<port>` (DNS-rebinding defense), validates POST `Origin` matches `http://<Host>`, and enforces `Content-Type: application/json` (415 Unsupported Media Type otherwise) on all POST requests before routing.
- **Zero-build embedded UI (`web/*`):**
  - Top bar + live status strip polling `/api/health` (falling back to `/api/status` on 404) every 2 s for proxy state, player, target, and bridge state; optional `/api/targets` probe hidden on 404.
  - Control panel with live search/category filter, inline bool/int/float (range + number input with min/max)/enum editors, and per-module inline error display.
  - Actions bar with Recover Bridge, Panic (`.panic`), and a command box with `ArrowUp`/`ArrowDown` history.
  - Presets section probing `GET /api/presets` and staying hidden on 404, supporting save/load/delete via `POST /api/presets`.
  - Live log viewer polling `/api/logs?since=N` every 2 s with level filter and auto-scroll.
  - CSS custom properties supporting dark and light themes (`prefers-color-scheme` + manual toggle saved in `localStorage`) and phone-width responsive layout.

## Unverified Live
- End-to-end browser rendering on a physical phone and MuMu emulator bridge recovery against a live Bedrock Realm (not run per sandbox rules; verified via Go HTTP/unit tests and static checks).
- Integration with `/api/health`, `/api/presets`, and `/api/targets` once parallel tasks are merged (verified against mock endpoints and 404 fallback paths).
