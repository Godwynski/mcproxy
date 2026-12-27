---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/hack/manager.go
description: Cheat/survival module registry, 20 Hz tick loop, packet dispatch, in-game menus, and hacks.json presets
---

# Hack Manager (`hack.Manager`, `hack.Module`, `hack.Base`)

`hack.Manager` owns a session's registered `hack.Module` instances (50+ survival/combat/movement/render/world modules), runs the 20 Hz `OnTick` loop, dispatches packet hooks, handles `.t`/`.set`/`.preset` action lines and Bedrock in-game menus, and persists toggles/settings/presets to `%APPDATA%/mcproxy/hacks.json`.

## Why this shape

Modules self-register via `init()` calling `hack.Register`, so adding a new module requires zero wiring in `proxy` or `launcher`. `Manager` tracks `tickGID` + `postTick` queue so a module toggling another module inside `OnTick` never deadlocks on `m.mu`, and `FormIDBase = 0x7E000000` avoids colliding with session form IDs.

## Shape

- `Module` interface: `OnEnable`, `OnDisable`, `OnClientPacket`, `OnServerPacket`, `OnTick` (every `50ms`), plus optional `Commander` for a module's own actions and `Service` for always-on background services (`Friends`, `ChatLog`, `Social`, `ChestIndex` — auto-enabled on join, preserved across Panic, hidden from the in-game menu and the Modules toggle grid).
- Actionbar priority coordinator (`internal/hack/actionbar.go`): `World.ShowActionbar` / `ReleaseActionbar` / `ActionbarBusy` prioritize `ActionbarDanger > ActionbarWarn > ActionbarTask > ActionbarHUD` so urgent alerts never get overwritten by passive HUD ticks. Nothing removes a line early in the real client; it fades after about 3 seconds, so releasing sends no packet.
- `GameText` (`internal/hack/gametext.go`) replaces symbols the game's pixel font lacks: one of them makes the whole line small and plain. Chat, action bar, menus and name tags go through it.
- Passive hooks for disabled modules: `passiveServerObserver` (read-only server packets) and `passiveClientObserver` (read-only client packets; DiamondMiner's area corner taps, AutoMine's Tap to mark).
- `Base` struct: embeds boilerplate (`ID`, `Name`, `Category`, `Settings` via `Bool`/`Float`/`Int`/`Enum` helpers). Its enabled flag is atomic, because web handlers read `Enabled()` without the manager lock. `Base.Section(title)` puts the settings added after it under a heading; `infoOf` copies it into `Control.Group`, and the launcher's settings tray draws one heading per group (Elytra uses this).
- Modules' own item moves go through `w.Inv` (`internal/hack/invscreen.go`): `Send` (or `Expect` after a direct send) routes the server's answer to the module's callback and keeps it from the client, even when the module was turned off meanwhile.
- A module that overrides the look (pitch/yaw) of the player's own `PlayerAuthInput` while they fly makes the server simulate a path the client never predicted; its `CorrectPlayerMovePrediction`s stutter the game (live BDS with the real client 2026-12-18: about 1.4 a second, against 0 when the player flies, 0 for a server-opened glide and 0-1 for rockets). So `.efly` does not touch the player's input: `elytraPilot` (`mod_elytra_pilot.go`) flies the shared `puppet` with the server's own glide formula (`glide.go`, exact to 4 decimals; `docs/rd/elytra-flight.md`), and the player only turns the camera. Without a rocket it first pillars up 48 blocks above the highest land ahead and jumps off (`mod_elytra_tower.go`). `mod_elytra_land.go` reads the land below and picks and reaches the place to land. The tick-bank speed boost was removed for the same reason. `World.Self.Corrections` counts them for `/api/live`.
- `HandleClient` swallows the client's `MobEquipment` echo of a slot switch a module made (`equipHotbarSlot` queues it; `World.isOwnEquipEcho`, oldest first, 1 s TTL). Modules then only see real slot picks, and a late echo can't undo a newer switch on the server. It also sends the abort that a `digger` module owes when it was turned off in the middle of a block.
- Fog has one owner: modules call `World.SetFog(ctx, id, fogs...)` (`internal/hack/fog.go`), never `PlayerFog` directly. `HandleServer` runs `World.passFog` before the modules, which keeps the server's own fogs underneath and forgets the added ones on `ChangeDimension`. Users: LavaGuard and Game Look.
- Game Look (`gamelook`, `mod_gamelook.go`, Render, off by default): its settings pick the pack `internal/clientpack` builds for the next join (`SavedGameLook`, read by `internal/proxy/gamelook.go`); while playing it keeps the water fog on, switches the HUD info panel (`PanelOn`) and asks for a rejoin after a change. See `docs/rd/client-mod.md`.
- Dark Spots (`darkspots`, `mod_darkspots*.go`, Render): computes block and sky light over the loaded sub-chunks on its own goroutine and marks floor where hostile mobs can spawn (red any time, yellow at night or in the Nether only zombified piglins; nothing in the End).
- Game Look info panel (`mod_gamelook_panel.go`): `Panel` hands the session low-food and worn-gear warnings plus running-job progress lines under the HUD line.
- See-through blocks (`mod_autobuilder_ghost.go`): `HandleClient` runs `guardGhosts` before any module, so a block only this client knows never reaches the server; `tickGhosts` draws them after the modules ticked.
- Job history (`jobhistory.go`, `history.go`): `followJobsLocked` turns a job stopped for `macro.JobSettle` into a `JobRun` (status: the last one sampled while it ran; the last chat line said is its reason); runs of 2 s or more, newest 100, go to `history.json` beside `hacks.json`. A job cut off by a disconnect is not recorded.
- Preset files (`presets_share.go`): `ExportPreset` / `ImportPreset` (unknown modules, settings and refused values are skipped and named; an existing name is replaced only when asked).
- `safeCall` wraps module callbacks and `world.Inv`/`world.Observe*` packet hooks, turning panics into errors reported at most once every 5s via `m.report`; `SetEnabled`/`Toggle` return `errStopped` after the session ends.
- Categories (display order): `Combat`, `Movement`, `Render`, `Player`, `World`, `Other`.
- Persistence: atomic JSON (`fsutil`) at `%APPDATA%/mcproxy/hacks.json`; `prepareSaveLocked` snapshots settings under `m.mu` with a monotonic `saveSeq` and `writeSave` serializes disk writes under `saveMu` (tracking `writtenSeq`) outside `m.mu`. Presets (`presets.json`) also store built-in world tool states (`World map[string]bool`) via `SavePresetWithWorld`/`LoadPresetWithWorld`. Offline edits when no session is live go through `internal/hack/offline.go`. A file that fails to parse is moved to `hacks.json.bad`; one that cannot be read or moved sets `keepFile` and is never overwritten. `writeSave` returns the write error, so a backup restore can report it. `presets.go` also renames presets (`RenamePreset`/`RenamePresetFile`), and `internal/hack/backup.go` reads and replaces module settings, presets, friends and mutes for the proxy backup (a restore never switches a service or a `Transient` job).

- Auto Mine (`mod_automine*.go`): marks (up to a save file per world, `automine_<target>.json`) are mined through `blockBreaker` when in reach and leave the list only when the server confirms. `_select` picks blocks (`walkRay`, taps, veins, types), `_save` persists, `_view` draws outlines and builds `AutoMineView` for `GET /api/automine`.

Citations: `internal/hack/module.go:18-154`, `internal/hack/manager.go:26-46`, `internal/hack/manager.go:80-121`, `internal/hack/manager.go:169-188`, `internal/hack/manager.go:366-491`, `internal/hack/fog.go:13-66`, `internal/hack/mod_gamelook.go:53-112`, `internal/hack/world.go:192-229`, `internal/hack/manager.go:620-631`, `internal/hack/manager.go:650-681`, `internal/hack/manager.go:866`, `internal/hack/presets.go:204-263`, `internal/hack/presets.go:416-462`, `internal/hack/mod_darkspots.go:54-132`, `internal/hack/mod_darkspots_light.go:152-226`, `internal/hack/mod_gamelook_panel.go:40-131`, `internal/hack/jobhistory.go:60-151`, `internal/hack/history.go:50-114`, `internal/hack/presets_share.go:24-101`.

## Connected to

- **owns:** [hack-world.md](hack-world.md), [diamond-miner.md](diamond-miner.md), [autobuilder.md](autobuilder.md), all `internal/hack/mod_*.go` instances
- **owned-by:** [../relay/session.md](../relay/session.md) (nil when private modules are disabled)
- **joins:** [../surfaces/module-catalog.md](../surfaces/module-catalog.md) (`DefaultInfos` / `Infos`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/api/hacks/*`, `/api/presets/*`), [input-automation.md](input-automation.md) (`mod_macro.go`)
- **looks-like-but-is-not:** `xray.Preset*` in [../world-view/xray.md](../world-view/xray.md) (ore filter presets, not `hack.Manager` module presets)

## If you change this

- **Hits:** `internal/proxy/session.go` (`HandleClient`/`HandleServer`/`HandleForm`), `internal/proxy/access.go` (`hackModuleInfos`), `internal/launcher/presets_api.go`, `internal/launcher/history_api.go`, `internal/launcher/presets_share_api.go`, `internal/launcher/server.go` (`toggleHack`/`setHack`/`moduleDefaults`), `internal/hack/offline.go`, `internal/proxy/gamelook.go` (`GameLookID`, `SavedGameLook`, `SetPack`), `internal/proxy/backup.go` (`hack/backup.go`)
- **Does not hit:** `internal/config/config.go` (except `auto_presets` target->preset name mapping), `cmd/mumu-relay`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat (`.t`, `.set`, `.preset`, `.hacks`, `.panic`) | reads/writes toggles, settings, presets |
| In-game menu (`ModalFormRequest` `>= 0x7E000000`) | toggles and configures modules in-game |
| World Launcher (`/mods`, `/api/hacks/*`, `/api/presets/*`) | reads catalog/defaults; writes toggles/settings/presets (live or offline) |
| `%APPDATA%/mcproxy/hacks.json` | persisted toggles, settings, and named presets |
| `%APPDATA%/mcproxy/history.json` | finished job runs, read and cleared by `/api/history` |

## See

- Source: `internal/hack/manager.go`, `internal/hack/module.go`, `internal/hack/presets.go`, `internal/hack/offline.go`, `internal/hack/livestate.go`, `internal/hack/fog.go`, `internal/hack/mod_gamelook.go`, `internal/hack/mod_gamelook_panel.go`, `internal/hack/mod_darkspots.go`, `internal/hack/jobhistory.go`, `internal/hack/history.go`, `internal/hack/presets_share.go`, `internal/hack/backup.go`
