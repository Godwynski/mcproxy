# World Launcher UX / IA overhaul — FINAL agreed plan (2026-12-16)

Agreed between Claude (Opus 5.5) and Gemini 4 Neon after two review rounds
(brief: `ui-ia-overhaul-2026-12-16.md`, round 2: `ui-ia-overhaul-round2.md`).
User decisions: Chat stays under System (not top-level); module categories change in Go, not just the UI.

**Status: implemented 2026-12-16** (Phases 0–7). Files: `internal/launcher/web/{home,jobs,system}.js` replace
`play.js`/`more.js`; `/api/health` carries `running_jobs`, `feed_seq`, `chat_seq`. Deviations: the Region min/max
fields of AutoBuild got no "Here" button because they are structure-local, not world coordinates; Packet Cut and
Move render as Home control pads instead of chips.

## Navigation (5 views, any view in any of 1–3 panes; Alt+1–5)
Top bar: logo · connection pill + popover (the only diagnostics home, only Repair button besides Join's primary) ·
Quick Play · "N on · M running" pill (stays visible <900px as "4·1") · .command · panes · Panic.

1. **Home** (was Play)
   - Not in game: Join — Realms, Play (becomes "Fix bridge first" when the bridge fails), Open Minecraft,
     failing checks only, Local worlds & targets fold.
   - In game: vitals + hotbar · Running strip (every entry of `running_jobs`, each with Stop; incl. Vein/Chop) ·
     Quick row: pinned module chips + pinned job chips (▶ Start with last-used settings / ■ Stop / ⚙ deep-links to
     that job) · pinned control pads under it as compact rows (Move arrow pad, Packet Cut Arm/Now/DropCut) ·
     Visibility bar (X-ray mode/preset/search, HUD, World profile Save·Apply) · compact minimap (click → Map) ·
     Activity feed (proxy messages + job events + Chat source chip, on by default; urgent alerts pinned on top) ·
     inventory fold. No configuration forms.
2. **Modules** (was Mods)
   - Search · chips (All / On / ★ Pinned / categories) · presets (load/save/delete).
   - World tools become real rows (switch, pin, key) in **Render**: X-ray, Daylight, Clear Weather, Night Vision,
     Coordinates, HUD, Waypoints. Changed in both `internal/proxy/mods.go` and `internal/proxy/access.go`.
     Count in "N on" and the On filter.
   - Realm add-on rows → one info line. `.mods` "Menu" row removed (palette/command still work).
   - Job-backed modules (diamondminer, autotunnel, autoplacer, surface, autobuilder): no blind switch — row shows
     Running/Idle + Stop (if running) + "Open in Jobs →". Their settings live only in the job panel.
   - VeinMiner, TreeChop stay normal module toggles (passive / need an in-game block break first).
   - Hardcoded quick-action buttons in mods.js deleted.
3. **Jobs** (new; absorbs Build tab, Play job rows, Macros)
   - Horizontal pill strip with ● running dots and ☆ pin: Diamond Miner · Area Mine · Auto Place · Tunnel ·
     Surface · AutoBuild · Move (Go to + Nudge) · Macros · Packet Cut.
   - One panel at a time, same skeleton: Target/Area → Options → Start (primary) / Stop (danger) + status line +
     job log → Advanced fold.
   - Shared Area picker (Tap 2 corners · Corner 1/2 here · This chunk · Wall W×H · Floor W×L · Pick on map).
     Every XYZ field gets "Here".
   - AutoBuild panel keeps full width; step strip Structure → Place → Mode → Materials → Start; 4 mode cards
     (Guide Me / Easy Place / Full Auto / Autonomous = `full`); Advanced mode select, rotation/mirror selects,
     #build-switch-mode and Build's own inventory removed; Apply stays with an unsaved-changes dot.
   - Packet Cut default unpinned (disconnects you; misclick hazard). When armed it always shows in Running.
4. **Map**: unchanged + click popover [Add waypoint] [Go here] [Use as corner/anchor]; "Go" on waypoint rows,
   Chest Search hits and End City rows.
5. **System** (was More): Chat (unread badge on the pane-nav tab) · Keys · Logs · Settings · Help (generated from
   `COMMANDS`, incl. .surface). Polls only the active sub-tab. More→Connection and the module reference removed.

Pane-nav labels collapse to icons + tooltips under ~420px pane width.

## Phases
0. **Backend**: `/api/health` gains `running_jobs` (miner, area, placer, tunnel, surface, autobuild, macros, goto,
   cut, vein, chop) plus `feed_seq` and `chat_seq` for zero-cost badges; world-tool categories → Render in
   mods.go + access.go; `COMMANDS` adds .surface; server.go SPA routes /home /modules /jobs /system.
1. **Shell/IA**: view ids home/modules/jobs/map/system, saved-layout migration (play→home, mods→modules,
   autobuild→jobs, more→system), legacy URLs kept, Chat into System, Connection + module reference removed,
   per-sub-tab polling, pill visible narrow.
2. **Jobs**: pill strip, job skeleton, Area picker, move Play job rows, Macros, AutoBuild DOM; Surface + Move panels.
3. **Home**: Running strip, unified Quick row with job pins + control pads, Visibility bar with world profile,
   Activity feed with Chat chip, single presets fetch, remove dead #mini-map-vitals and its poll.
4. **Modules**: world tools as real rows, job-backed rows → status/Stop/Open in Jobs, delete hardcoded actions,
   add-on info line.
5. **Map ↔ Jobs**: Go here / Use as corner-anchor, Go on waypoints / chest hits / End Cities, Here buttons.
6. **AutoBuild polish**: step strip, 4th card, removals, unsaved dot.
7. **Consistency**: generated Help, empty/disabled copy, two-step confirms, stray comments.

Each phase: behavioral tests (Node for core.js helpers, Go for APIs), `.\build.ps1`, `python -I map/_tools/heal.py`.
The uncommitted in-flight work is committed on its own first (after build.ps1 passes) so refactor diffs stay clean.

## Principles
One home per feature (others link, never re-implement) · Modules = switches, Jobs = tasks · Home shows state, not
config · one pin concept everywhere · same patterns (XYZ+Here+Pick on map; Start/Stop + status; switch + Undo) ·
every disabled control says why, every empty state says what next · no confirmation modals (Undo or two-step) ·
feedback: toast = your click, alert = urgent, Activity/Logs = history · plain names, command as secondary text ·
full keyboard reach · no new deps; hidden views don't poll (badges ride on /api/health).
