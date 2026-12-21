---
type: process
status: verified
verified_date: 2026-12-21
description: Routing dot-commands, web commands, PC hotkeys, and double-tap-sneak gestures into session and hack.Manager
consumes: [../objects/relay/config.md, ../objects/modules/input-automation.md, ../objects/surfaces/world-launcher.md]
produces: [../objects/relay/session.md, ../objects/modules/hack-manager.md]
---

# command-and-bind-dispatch

Routes player-initiated commands from four surfaces—in-game chat (`.cmd`), World Launcher (`POST /api/command`), Windows PC hotkeys (`keybind.Run`), and in-game double-tap-sneak—through alias expansion into `session.command` and `hack.Manager.Command`.

## Input → Movement → Output

Accepts a raw command string or bound action name from chat, HTTP, or keyboard/sneak input. Expands configured `aliases` once, delegates to `hack.Manager` if it matches a hack command or module `Commander`, or runs built-in session commands (`.xray`, `.mods`, `.panic`, `.hud`, `.wp`, `.cut`). Emits replies to both in-game chat and `Proxy.feed` for the web UI.

## Why this shape

Funneling all four input surfaces through `Proxy.RunCommand` / `Proxy.RunBind` -> `session.command` guarantees consistent alias expansion, private-access checks, and feedback in both Minecraft chat and the World Launcher feed.

## Steps

1. Entry triggers:
   - In-game chat `Text` packet starting with `.` in `session.clientToServer` -> `session.command` (`internal/proxy/session.go:356`).
   - Web UI `POST /api/command` (`internal/launcher/server.go:120-135`, `internal/launcher/server.go:217`) or `-control` server (`cmd/proxy/control.go`) -> `Proxy.RunCommand` (`internal/proxy/relay.go:432`).
   - Windows hotkey (`cmd/proxy/main.go:211-218`) -> `Proxy.RunBind` (`internal/proxy/keybinds.go:108`).
   - Double-tap-sneak in `PlayerAuthInput` -> `session.observeSneakGesture` (`internal/proxy/keybinds.go:127`).
2. Expand `config.json` `aliases` once via `s.expandAlias` (no recursive alias loops).
3. If `s.hacks != nil`, try `s.hacks.Command(line)` first (`.gui`, `.t`, `.set`, `.preset`, `.hacks`, `.info`, module `Commander` commands like `.miner`, and direct `.<module>` toggle or `.<module> <setting> <value>`) (`internal/hack/manager.go:600-668`).
4. Otherwise dispatch built-in session commands (`.xray`, `.hud`, `.daylight`, `.weather`, `.nightvision`, `.coords`, `.profile`, `.pos`, `.ping`, `.xstats`, `.death`, `.wp`, `.cut` incl. `.cut idle`, `.dropcut`, `.help`) (`internal/proxy/session.go:424-497`).
5. Append output lines to `Proxy.feed` and write local `packet.Text` to the client (`internal/proxy/session.go:104-110`).

## If you change this

- **Hits:** `internal/proxy/session.go`, `internal/proxy/keybinds.go`, `internal/hack/manager.go`, `internal/launcher/server.go`, `internal/launcher/web/core.js` (command box autocomplete)
- **Does not hit:** `internal/xray/cache.go`, `internal/worldmap/`, `internal/mcstructure/`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat | sends `.commands`; receives `§b[hacks]§r` / proxy replies |
| World Launcher command box (`POST /api/command`, `GET /api/feed`) | submits commands and polls replies |
| Windows keyboard hook (`F6`–`F12`, etc.) | fires `Proxy.RunBind` while MuMu is focused |

## See

- Objects: [../objects/relay/session.md](../objects/relay/session.md), [../objects/modules/hack-manager.md](../objects/modules/hack-manager.md), [../objects/modules/input-automation.md](../objects/modules/input-automation.md)
- Source: `internal/proxy/session.go`, `internal/proxy/keybinds.go`, `internal/hack/manager.go`, `internal/launcher/server.go`
