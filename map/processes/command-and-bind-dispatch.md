---
type: process
status: verified
verified_date: 2026-12-24
description: Routing launcher buttons, macros, PC hotkeys, and double-tap-sneak gestures into session and hack.Manager
consumes: [../objects/relay/config.md, ../objects/modules/input-automation.md, ../objects/surfaces/world-launcher.md]
produces: [../objects/relay/session.md, ../objects/modules/hack-manager.md]
---

# command-and-bind-dispatch

Routes actions from World Launcher buttons (`POST /api/command`), macros, Windows PC hotkeys (`keybind.Run`) and the in-game double-tap-sneak into `session.command` and `hack.Manager.Command`. An action is a private text line such as `.miner start`. Players never see or type one: game chat passes through to the server untouched, also when it starts with a dot.

## Input → Movement → Output

Accepts an action line or a bound module name from HTTP, a macro, or keyboard/sneak input. Delegates to `hack.Manager` if a module or its `Commander` knows it, or runs a built-in session action (`.xray`, `.mods`, `.panic`, `.hud`, `.wp`, `.cut`). Emits replies to both in-game chat and `Proxy.feed` for the web UI.

## Why this shape

Funneling every surface through `Proxy.RunCommand` / `Proxy.RunBind` -> `session.command` guarantees the same private-access checks and feedback in both Minecraft chat and the World Launcher feed.

## Steps

1. Entry triggers:
   - Web UI `POST /api/command` (`internal/launcher/server.go:120-149`, `internal/launcher/server.go:231`; the reply carries the lines the action printed) or `-control` server (`cmd/proxy/control.go`) -> `Proxy.RunCommand` (`internal/proxy/relay.go:444`).
   - Windows hotkey (`cmd/proxy/main.go:210-217`) -> `Proxy.RunBind` (`internal/proxy/keybinds.go:108`).
   - Double-tap-sneak in `PlayerAuthInput` -> `session.observeSneakGesture` (`internal/proxy/keybinds.go:127`).
2. `Proxy.RunCommand` runs the line in the live session (`internal/proxy/session.go:373`); without one only `.panic` works, on the saved files.
3. If `s.hacks != nil`, try `s.hacks.Command(line)` first (`.gui`, `.t`, `.set`, `.preset`, module `Commander` commands like `.miner`, direct `.<module>` toggle, `.<module> on/off`, or `.<module> <setting> <value>`). `on` and `off` work for every module, also one with actions of its own. Settings an action changes are saved at once, and a module that refuses to start is a chat reply, not an error (`internal/hack/manager.go:672-734`).
4. Otherwise dispatch built-in session actions (`.xray`, `.hud`, `.daylight`, `.weather`, `.nightvision`, `.coords`, `.pos`, `.ping`, `.death`, `.wp`, `.cut` incl. `.cut idle`, `.dropcut`) (`internal/proxy/session.go:404-470`). `.goto <name>` becomes `.goto X Y Z` for a saved waypoint first. The page picks actions from `ACTIONS` in `core.js`; one that no longer exists answers that the key or macro must be set again.
5. Append output lines to `Proxy.feed` and write local `packet.Text` to the client (`internal/proxy/session.go:106-112`).

## If you change this

- **Hits:** `internal/proxy/session.go`, `internal/proxy/keybinds.go`, `internal/hack/manager.go`, `internal/launcher/server.go`, `internal/launcher/web/core.js` (`ACTIONS`, `ACTION_FORMS`, `MODULE_ACTIONS`), `scripts/minertest-*.sh` (send action lines)
- **Does not hit:** `internal/xray/cache.go`, `internal/worldmap/`, `internal/mcstructure/`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat | receives replies as `[proxy] …` (`chatLine`), with characters the game font lacks replaced (`hack.GameText`) |
| World Launcher buttons and Find anything (`POST /api/command`, `GET /api/feed`) | send actions and poll replies |
| Windows keyboard hook (`F6`–`F12`, etc.) | fires `Proxy.RunBind` while MuMu is focused |

## See

- Objects: [../objects/relay/session.md](../objects/relay/session.md), [../objects/modules/hack-manager.md](../objects/modules/hack-manager.md), [../objects/modules/input-automation.md](../objects/modules/input-automation.md)
- Source: `internal/proxy/session.go`, `internal/proxy/keybinds.go`, `internal/hack/manager.go`, `internal/launcher/server.go`
