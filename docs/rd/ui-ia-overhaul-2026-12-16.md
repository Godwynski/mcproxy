# World Launcher UX / IA overhaul — plan for review (2026-12-16)

You are reviewing a UX + information-architecture plan for the mcproxy World Launcher: a local web UI
(`internal/launcher/web/`: index.html, ui.js, core.js, play.js, mods.js, map.js, autobuild.js, more.js, binds.js)
served at 127.0.0.1:8787 by a Go Minecraft Bedrock MITM proxy. One user, a Realm player, uses it beside the
game (MuMu emulator) to toggle ~55 hack modules + 7 proxy "world tools", run automation jobs, view a map, chat.
There are NO installable mods, versions, instances or downloads — "Mods" = toggleable proxy modules.

Read the real code before judging (index.html is the full DOM; play.js / mods.js / more.js the views; core.js
holds pure helpers incl. the 1–3 pane split-workspace layout). Code is the source of truth.

## Current state (verified in code)
Views (any view in any of 1–3 side-by-side panes): Play · Mods · Map · Build · More.
- **Play**: not in game → Join (Realms, Play, Open Minecraft, connection checks, local worlds fold).
  In game → vitals, hotbar, X-ray bar (mode/preset/block search/HUD), quick-toggle chips (on + pinned),
  preset buttons, **7 job rows** (Miner, Area Mine, Auto Place, Tunnel, Go to, Nudge, Packet Cut — ~60 controls),
  minimap, "Proxy messages" feed, alerts, inventory fold.
- **Mods**: search, chips (All/On/Pinned/categories/World tools), presets row, module list; ⚙ expands settings,
  key, pin, quick actions. "World tools" group = X-ray, Daylight, Weather, Night Vision, Coords, HUD, Waypoints,
  3 non-toggleable Realm add-on rows, plus "Save/Apply profile" on its header.
- **Map**: canvas, coord frame, Chunkbase, add-by-coords, waypoints (beacons/import/export), End Cities, Chest Search.
- **Build**: AutoBuild workbench (library/upload, 3D preview, construction controls, materials, verification,
  ~50 settings, player+inventory, activity).
- **More** (sub-tabs): Chat (players, friends/mutes, last seen), Logs, Keys, Macros (list + JSON editor),
  Connection, Help (hardcoded command guide + module reference + a Settings section with one button).
- Shell: connection pill + popover (full checks + Repair), Quick Play, "N on", `.command` box, pane picker, Panic
  (with Undo), Ctrl+K palette, Alt+1–5.

## Problems found
1. Play overloaded: status + toggles + 7 job forms at once.
2. Jobs scattered: AutoBuild own tab, others cramped rows, Macros in More, new Surface module has no UI.
3. Duplicate settings: Miner/Tunnel/Place settings editable in Play rows AND Mods detail.
4. Connection in 3 places, 4 Repair buttons (popover and More→Connection render the same list).
5. More is a junk drawer; Settings hidden under Help.
6. Terminology: Mods / modules / Hacks / World mods / World tools; Preset (module set) vs Profile (per-world visibility).
7. Visibility split: X-ray mode in Play, its row in Mods, its profile buttons on a group header.
8. Three different coordinate/area pickers; AutoBuild asks for typed XYZ for anchor/region/gather/furnace/table/storage.
9. Map and jobs disconnected (no "Go here", no "use as corner/anchor").
10. Build internals: mode chosen twice (cards + Advanced select w/ hidden 4th "full"), rotation/mirror as buttons AND
    selects, duplicate inventory, own activity feed, explicit Apply while the rest of the app saves on change.
11. Help guide hardcoded though `COMMANDS` in core.js drives autocomplete; module reference duplicates Mods; presets
    fetched by two scripts.
12. Five feedback channels: toasts, alerts, proxy messages, build activity, logs.

## Proposed IA (user decisions applied: Chat is NOT top-level; categories change in Go too)
Top bar: logo · connection pill (popover = the single diagnostics home) · Quick Play · "N on · M running" ·
.command · panes · Panic.

1. **Home** (was Play). Not in game → Join with failing checks only; primary button becomes "Fix bridge first"
   when needed (remove separate Repair). In game → "Now": vitals+hotbar · Running jobs (status + Stop) ·
   Quick row (pins + presets) · Visibility bar (X-ray, HUD) · compact minimap (click → Map) · Activity feed
   (proxy messages + job events, level filter, urgent alerts pinned on top) · inventory fold. No config forms.
2. **Modules** (was Mods). Search · chips · presets. World tools folded into real categories in Go
   (`internal/proxy/mods.go` Category strings): X-ray/Daylight/Weather/NightVision → Render; Coords/HUD/Waypoints →
   Navigation; Realm add-on rows → one info line. Drawer: description, risk, settings, key, pin, X-ray gets
   "Remember for this world" (= .profile save/apply). Job-specific settings removed from drawers → "Configure in Jobs →".
3. **Jobs** (new; absorbs Build tab, Play job rows, Macros). Left list with ● running: Diamond Miner · Area Mine ·
   Auto Place · Tunnel · Surface · AutoBuild · Go to & Nudge · Macros · Utilities→Packet Cut. Right panel, one job
   at a time, same skeleton: Target/Area → Options → Start/Stop + status + job log → Advanced fold.
   Shared Area picker (Tap 2 corners · Corner 1/2 here · This chunk · Wall W×H · Floor W×L · Pick on map).
   Every XYZ field gets "Here". AutoBuild panel = step strip Structure → Place → Mode → Materials → Start;
   duplicate selects removed; Apply keeps (live vs paused rule) with unsaved dot.
4. **Map**: unchanged + click popover [Add waypoint] [Go here] [Use as corner/anchor]; waypoint rows get "Go".
5. **System** (was More minus Connection/Macros): Chat · Keys · Logs · Settings · Help (generated from COMMANDS).

Removed: More→Connection (dup of popover), World mods reference (dup of Modules), Build Advanced mode select,
rotation/mirror selects, `.mods` "Menu" row, extra Repair buttons, Build's own inventory.

## Phases
1 Shell/IA (view ids, Alt+1–5, layout migration play→home, mods→modules, autobuild→jobs, more→system, legacy URLs).
2 Jobs view + shared job skeleton + Area picker; move tasks, macros, AutoBuild DOM; Surface panel.
3 Home "Now" dashboard (running strip from /api/live fields, merged activity, single presets fetch).
4 Modules cleanup (Go category change, profile into X-ray drawer, add-on line, drawer links to Jobs).
5 Map↔Jobs links (Go here, pick corner/anchor, Here buttons).
6 AutoBuild polish.  7 Consistency pass (generated help, empty/disabled copy, two-step confirms).

## Principles
One home per feature (others link, never re-implement) · Modules = switches, Jobs = tasks · Home shows state, not
config · same pattern everywhere (XYZ+Here+Pick on map; Start primary/Stop danger; switch+Undo) · every disabled
control says why, every empty state says what next · no confirmation modals (Undo or two-step) · feedback:
toast=your click, alert=urgent, Activity/Logs=history · plain names, command as secondary text · full keyboard
reach · no new deps, hidden views don't poll, each phase shippable alone.

## What I want from you
Be a hard-nosed UX reviewer, not a cheerleader. Read the code first. Then, in ≤ 900 words:
1. Where is this plan WRONG or worse for a single power user playing mid-game? Argue concretely
   (clicks, glance cost, pane usage). Consider especially: is moving job controls off Home a regression for
   mid-game use (one more click to start a tunnel)? Is Chat buried in System bad? Is a 5-view nav right?
   Is the pane workspace still pulling its weight?
2. What did I miss (features, duplications, workflows) that the code shows?
3. Concrete alternatives for each objection.
4. A verdict list: AGREE / CHANGE (with your change) for each of the 5 views and each removal.
Do not edit any files.
