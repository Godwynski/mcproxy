# Hack Module Upgrades (`hackmods`)

## Current State
- `Friends` is a bare in-memory `map[string]bool` in `mod_killaura.go` with no chat command, no persistence, and no visual distinction in render modules.
- `targetFilter` in `targets.go` only holds three boolean checkboxes (`players`, `hostile`, `passive`). Each module hardcodes its own range/sorting (always closest via `w.Nearby`), with no FOV cone, no priority selection, no entity blacklist, and no `ignore_friends` toggle.
- `Manager` already supports `Commander` (chat commands even when disabled), `setConfigDir(dir string)` (called in `NewManager` with `filepath.Dir(path)`), and custom `Setting` implementations (rendered as `"input"` in ClickGUI).
- Existing survival modules include `ESP` (basic entity boxes with a blunt `items` toggle), `ChestIndex` (chat search of opened containers), `Durability` (one-shot chat warnings + tool swap), and `DangerAlert` (creeper/warden/player proximity).

## Gaps Found
1. No way to manage or persist friends from chat, and render modules (`ESP`, `Tracers`, `Nametags`) cannot highlight friends in a distinct colour or optionally hide them.
2. No shared targeting controls (`range`, `fov`, `priority`, `ignore_friends`, `blacklist`) across `KillAura`, `TriggerBot`, `ESP`, `Tracers`, `Nametags`, and `Radar`.
3. Missing high-value survival modules that fit server-authoritative Realms:
   - No filtered/labelled dropped-item finder (`ItemESP`).
   - No 3D visual highlighter for seen storage containers (`StorageESP`).
   - No persistent actionbar HUD warning for low health and near-breaking armour (`VitalsHUD`).

## Design Chosen
### 1. Friends List (`internal/hack/friends.go`)
- Keeps exported `Friends` map and `IsFriend(name)` for backward compatibility, protected by `friendsMu`.
- `FriendsModule` (`id: "friends"`, `CatOther`) implements `Commander` for `.friend add|remove|list <name>` and `setConfigDir(dir)` to persist `friends.json` next to the hack settings file via atomic write (`friends.json.tmp` -> `os.Rename`). Zero changes to `manager.go`.
- Combat/alert targeting modules (`KillAura`, `TriggerBot`, `Radar`) default `ignore_friends=true` (skip friends). Render modules (`ESP`, `Tracers`, `Nametags`) default `ignore_friends=false` so friends appear in a distinct cyan colour (`RGBA{60, 220, 255, 255}` / `§b` prefix in Nametags) and can still be hidden by setting `ignore_friends=true`.

### 2. Shared Richer Targeting (`internal/hack/targets.go`)
- Adds `StringSetting` (implements `Setting`, attached to `Base.settings` in package `hack` without touching `module.go`).
- Extends `targetFilter` with:
  - `range` (`FloatSetting`, module-specific default/bounds preserved)
  - `fov` (`FloatSetting`, default `360` = off, range `10..360`; filters entities within `fov/2` degrees of `LookVector`)
  - `priority` (`EnumSetting`: `closest`, `lowest_health`, `crosshair`, default `closest`)
  - `ignore_friends` (`BoolSetting`)
  - `blacklist` (`StringSetting`, comma-separated display names or entity identifiers, case-insensitive, matches with or without `minecraft:` prefix)
- Shared by `KillAura`, `TriggerBot`, `ESP`, `Tracers`, `Nametags`, and `Radar`, preserving every module's existing defaults.

### 3. Three New Survival Modules
All three are purely client-side visual/HUD modules (`PrimitiveShapes`, `SetTitle`, `PlaySound`) that never forge movement, reach, or block-break packets, so they are 100% safe under Realm server authority:
- **ItemESP (`mod_itemesp.go`)**: Highlights dropped items (`e.IsItem()`) with 3D boxes, optional through-wall frames, optional name+distance text labels, and a comma-separated substring `filter` (e.g. `diamond,netherite,totem`). Uses namespaces `0x4945`/`0x4957`/`0x494C`.
- **StorageESP (`mod_storageesp.go`)**: Highlights chests, trapped chests, barrels, shulker boxes, and ender chests observed via `w.Block` scans, `BlockActorData`, and `ContainerOpen`, with per-type toggles and distinct colours. Cleared on `ChangeDimension` and `OnDisable`. Uses namespaces `0x5345`/`0x5357`.
- **VitalsHUD (`mod_vitalshud.go`)**: Persistent actionbar warning (`SetTitle`) + optional cooldown-throttled sound cue (`PlaySound`) when `Self.Health <= health` or any worn armour piece drops below `armour_pct`% durability (reusing `itemMaxDurability`/`itemDamage`). Clears cleanly on recovery, death, or disable.

## Unverified Live
- Live Bedrock 1.26.66 visual rendering of `ItemESP` labels, `StorageESP` boxes/frames, `VitalsHUD` actionbar clearing (`TitleActionClear`), and cyan friend colours in `ESP`/`Tracers`/`Nametags` (all wire packets and state transitions are verified by unit tests).
