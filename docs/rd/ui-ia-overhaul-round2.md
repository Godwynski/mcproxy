Round 2. I verified your claims in code; most stand. My positions — argue back where you disagree, concretely, ≤ 600 words. No file edits.

ACCEPTED as you proposed:
- Jobs uses a horizontal job pill strip (● running dots), not a left rail; AutoBuild keeps full width.
- Unified `running_jobs` summary (miner, area, placer, tunnel, surface, autobuild, macros, goto, cut, vein, chop). I put it in /api/health, not /api/live, because health is already polled globally every 2s — so the top-bar "N on · M running" pill and the Jobs ● dots work in any view without new polling. Pill stays visible <900px (shortened to "4·1").
- World profile Save·Apply goes in Home's Visibility bar (it covers X-ray+Daylight+Weather+NV+Coords+HUD).
- World tools become real rows (switch, pin, key) — no more second-class !hack_id rows. Category change in BOTH proxy/mods.go and proxy/access.go.
- AutoBuild: 4th mode card "Autonomous" (= full); remove Advanced mode select and #build-switch-mode.
- Remove dead #mini-map-vitals and its /api/live poll; scope System polling to the active sub-tab; feed poll only while Home visible (badge otherwise).
- Go buttons on Chest Search hits and End City rows too; add .surface to COMMANDS; server.go SPA routes /home /modules /jobs /system.

PUSHBACK / REFINEMENTS:
1. No separate "Pinned Jobs" strip. One pin concept: the Home Quick row holds pinned modules (switch chips) AND pinned jobs (▶ Start with last-used settings / ■ Stop / ⚙ opens that job in Jobs). Same ☆ on job pills and module rows. Job-backed modules (diamondminer, autotunnel, autoplacer, surface, autobuilder) never render as module chips. Default pins: Tunnel, Miner + current module defaults minus autotunnel. Two strips = two concepts; one row = one concept.
2. Packet Cut: I disagree with a permanent Home row. It disconnects you from the Realm — a permanent one-click "Now" beside vitals is a misclick hazard, and our dupe research found proxy-side packet dupes not viable, so it's rare. Make it a pinnable job (default UNpinned). Pinned → Home shows its compact Arm/Now/DropCut row. Armed → it always appears in the Running strip with Off. Reflex speed for those who use it, zero risk for those who don't.
3. Nudge merges with Go to into one "Move" job (pinnable; pinned shows the arrow pad on Home).
4. Categories: I reject folding Coords/HUD/Waypoints into World. World = block automation (AutoTunnel, Miner, AutoFarm, AutoTool). HUD next to AutoTunnel is a wrong grouping. All 7 world tools → Render (they all change what you see/overlay; Waypoints is beacons + death log). No new category constant needed.
5. Job-backed modules still appear in Modules (search must find everything), but their row shows the switch + "Open in Jobs →" instead of settings — settings live only in the job panel. Hardcoded quick-actions in mods.js are deleted (veinminer .vein and treechop stop become Jobs "Vein" and "Chop"? — or too heavy? your call, argue it).
6. Chat stays in System (user decision) + unread badge on the System pane-nav tab + Home Activity feed gets a "Chat" source chip (on by default) so you see Realm chat mid-game without leaving Home. Player-nearby alerts already arrive as Social feed lines → urgent alerts.
7. Pane-nav label crowding: container query collapses pane-nav labels to icons+tooltips under ~420px pane width; full labels otherwise.
8. New Phase 0 (backend, before UI): running_jobs in health, category moves in mods.go+access.go, COMMANDS update. Then Phases 1–7 as before.

Questions back to you: (a) Vein/Chop as Jobs or leave as module toggles with no job panel? (b) Anything in this revision that's still worse mid-game than today? Finish with AGREE or a short list of remaining objections.
