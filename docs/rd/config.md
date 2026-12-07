# R&D: Config Flexibility (`config`)

## Current State
- `internal/config/config.go` loads a flat `config.json` with `listen_addr`, `listen_transport`, `token_cache`, and a single target (`remote_addr` or `realm`).
- `internal/config/profiles.go` stores per-world X-ray/UI preferences (`WorldProfile`) keyed by target ID (`realm:<id>` or `server:<host:port>`) with atomic temp-file writes.
- `internal/hack/manager.go` persists live hack module states/settings to `hacks.json` via `load`/`saveLocked` and dispatches dot-commands in `Manager.Command`.
- `internal/proxy/session.go` handles dot-commands directly without alias expansion; `internal/proxy/relay.go` starts `hack.Manager` with `hacks.json` only.
- `internal/launcher/server.go` exposes `/api/modules`, `/api/hack/toggle`, `/api/hack/set`, `/api/command` via optional interface assertions on `RuntimeProvider`.

## Gaps Found
1. No named hack presets — switching between loadouts (e.g. mining vs. PvP) requires toggling modules one by one.
2. No per-target auto-preset loading when joining a specific Realm or server.
3. No command aliases — frequent commands (`.xray`, `.preset load ...`) cannot be shortened.
4. No hot-reload of `config.json` and limited field-level validation for structured config.
5. Only a single target can be configured at a time; switching servers/Realms requires editing `config.json`.
6. No launcher API for managing presets or inspecting configured targets.

## Chosen Design
1. **Hack Presets (`internal/hack/presets.go`, `internal/hack/manager.go`)**
   - Stored in `presets.json` next to `hacks.json` (in-memory when `hacksPath == ""`).
   - Atomic persistence via `os.CreateTemp` in the target directory + `Sync` + `Close` + `os.Rename`.
   - Preset names validated as `[A-Za-z0-9_-]{1,48}` (no whitespace, slashes, or dots).
   - `LoadPreset` disables modules absent from the snapshot, applies known module settings and enabled states, ignores unknown modules/settings or invalid values, and returns sorted warning strings.
   - Chat commands: `.preset save <name>`, `.preset load <name>`, `.preset list`, `.preset delete <name>`.
2. **Per-Target Auto Preset (`internal/config/config.go`, `internal/proxy/config_wiring.go`)**
   - Config field `auto_presets` maps target ID (`realm:<id>`, `server:<addr>`, or `<addr>`) to a preset name.
   - Applied right after `s.hacks.Start()` on join; missing presets or unknown entries log warnings without aborting the session.
3. **Command Aliases (`internal/config/aliases.go`, `internal/proxy/session.go`)**
   - Config field `aliases` maps short names (with or without leading `.`) to dot-commands (e.g. `"x": ".xray"`).
   - `ExpandAlias` performs a single-pass expansion (appending any trailing arguments) before dispatch, preventing recursion loops.
4. **Validation & Hot Reload (`internal/config/config.go`, `internal/config/reload.go`)**
   - `Load` validates all fields and returns clear field-prefixed errors while preserving existing error messages.
   - Optional `"hot_reload": true` polls `config.json` by mtime/size (stdlib only). On change, safe fields (`aliases`, `auto_presets`) are re-applied live; changed restart-only fields (`listen_addr`, `listen_transport`, `remote_addr`, `realm`, `token_cache`, `targets`, `hot_reload`) are logged.
5. **Multiple Targets (`internal/config/config.go`, `cmd/proxy/main.go`)**
   - Config supports `targets: [{name, realm|remote_addr, default}]` while remaining backward compatible with top-level `realm`/`remote_addr`.
   - `Config.SelectTarget(name)` resolves the `-target <name>` CLI flag (or default target) and computes effective transport.

## Launcher API (for Web UI)
All POST endpoints enforce the existing `Host` + `Origin` + `application/json` checks.

- **`GET /api/presets`**
  - `200 OK`: `{"items": ["mining", "night"]}`
  - `503 Service Unavailable` if the running proxy does not expose preset controls.
- **`POST /api/presets`**
  - Body: `{"action": "save"|"load"|"delete", "name": "<preset>"}`
  - `save`: `200 OK` `{"ok": true, "name": "<preset>"}` (requires live session; `409` if not in game)
  - `load`: `200 OK` `{"ok": true, "name": "<preset>", "warnings": [...]}` (requires live session; `409` if not in game, `404` if preset missing)
  - `delete`: `200 OK` `{"ok": true, "name": "<preset>"}` (`404` if preset missing)
  - `400 Bad Request` for invalid action or preset name.
- **`GET /api/targets`**
  - `200 OK`: `{"active": "<name>", "items": [{"name": "...", "realm": "...", "remote_addr": "...", "default": true}]}`

## Unverified Live
- End-to-end in-game chat `.preset` and alias invocation through a real Bedrock client/Realm session (verified via unit/behavioural tests on `hack.Manager`, `proxy`, and `launcher`).
- Live hot-reload while connected to a Realm (verified via filesystem mtime polling tests).
