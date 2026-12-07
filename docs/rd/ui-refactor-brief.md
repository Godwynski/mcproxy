# Brief: usefulness-first UI refactor of the World Launcher (read-only brainstorm)

You are advising, not editing. Do NOT modify files. Answer in <= 1200 words.

## Product
`proxy.exe` is a Go MITM proxy for Minecraft Bedrock (played on the MuMu Android emulator on the same Windows PC). It serves a local web UI at http://127.0.0.1:8787 ("World Launcher"): plain HTML/CSS/vanilla JS embedded in the Go binary (`internal/launcher/web/`: index.html 767 lines, app.js, shell.js, panel.js, core.js, map.js, control.js, social.js, macros.js, binds.js, style.css 1379 lines). No CDN, no framework, no build step - must stay that way.

One user. They play on a Realm and keep the browser open NEXT TO the emulator window (likely half-screen or narrower), glancing at it and clicking mid-game. Their words: "I don't need the best look, I need the best usefulness."

## What the UI does today (7 views in a left sidebar)
- Launcher (home): Realm card with big Play/IN GAME button, pipeline strip MuMu->Bridge->Proxy->Realm (shown twice: header and card), Realms list, Local worlds, Configured targets, Connection doctor (7 checks listed long-form).
- Hacks: 48 modules in 7 categories as cards (switch, icon, risk badges "Unit-tested only"/"Experimental"/"May rubber-band", truncated description, Bind chip, pin star, expand arrow for settings). Search, category chips with counts, Active-only, Pinned, "Starter Pins" suggestions, X-ray quick buttons (Off/Ores/Storage), HUD/Pos, density toggle, hold-to-panic. Right column: Live minimap dock + tabs Command/Presets/Binds/Logs.
- Control: Player stats (pos, facing, health, hunger, inventory list), Move D-pad (packet nudge forward/left/right/back/N/E/S/W, step count, goto X Y Z), Diamond miner (Start/Stop/Status/Set home/Go home, movement mode select), AutoTunnel (direction, length, start/stop), Pinned cheats, Console.
- Map: canvas of explored chunks, waypoints (Locate/Select/Rename/Delete), Pinned cheats again, Add at map center.
- Social: online players, last seen, live chat + send.
- Macros: list + run/stop, raw macros.json editor.
- Settings: theme, shortcut list, long command guide (copy/Run), world mods reference.
- Global header on every view (~130px tall): title+subtitle, pipeline strip, Player/Ping/Session pill, "10 active", Map Dock, Ctrl+K, Logs, Theme, Panic. Ctrl+K palette exists. Phone width gets bottom nav.

APIs (keep them): /api/status, /api/health, /api/modules, /api/hack/toggle, /api/hack/set, /api/command, /api/live (player state), /api/feed, /api/logs, /api/presets, /api/binds, /api/players, /api/chat, /api/macros, /api/realms, /api/worlds, /api/realm/play, /api/bridge/recover.

## Problems I (Claude) see from screenshots
1. Header eats ~15% of the viewport and repeats on every view; pipeline strip duplicated on home.
2. Hack cards are tall and noisy: 2-3 badges each, truncated descriptions, Bind/star/expand on every row -> ~6 modules visible per column. 48 modules need scrolling.
3. "Pinned cheats" + "Starter Pins" repeated on Hacks, Control and Map.
4. Things used mid-game (miner, xray, panic, active modules, position, waypoints) are spread over 4 views.
5. Connection doctor shows 7 "Ready" rows when everything is fine - noise when healthy.
6. Settings holds a long reference guide nobody scans mid-game.
7. Layout is designed for a wide desktop window; the real use is a narrow side panel next to the game.

## Questions
1. Do your own research first: web + social (Reddit, X, TikTok/Instagram UX creators, YouTube) on usefulness-first UI: game companion / second-screen apps, mod-menu / click-GUI design (Meteor, Wurst, Lunar, etc.), control panels for experts, dense UIs, command palettes, glanceability. Cite 5-10 concrete sources/tips you actually found.
2. Propose the information architecture: which views exist, what goes on the always-visible "in-game" surface vs. behind a click. Design for a ~480-720px wide window beside the emulator first, wide desktop second.
3. Hacks list redesign: the most useful way to show 48 toggles with settings, binds and risk info.
4. The top 15 concrete changes ranked by usefulness gain per effort.
5. What to delete outright.
6. Any traps (things that look nicer but slow an expert down).
