# UI_TASK: Launcher UI/UX overhaul (all 50 items)

Scope: the local launcher website in `internal/launcher/web/` (index.html, map.html, social.html, macros.html, *.js, style.css, theme.js) plus any small Go handler changes in `internal/launcher/` needed to support it. Do not change hack/proxy behaviour.

## Hard rules
- Everything must stay offline: no CDNs, no npm frameworks, no build step. Plain HTML/CSS/vanilla JS served by the Go launcher (embedded files).
- Keep every existing API endpoint and request format working. Add endpoints only if needed, with Go tests.
- Keep existing features: hack toggles/settings, presets, keybinds, command box + history, logs, connection doctor, realms/worlds, map, waypoints, social, macros, theme toggle, command guide.
- Save all files as UTF-8. Fix mojibake (e.g. "â€¦" for "…").
- Do NOT stop, overwrite or replace the running `proxy.exe`. Build to a new file name if you build at all.
- When finished: `go vet ./internal/launcher/...` and `go test ./...` must pass, and `node internal/launcher/connection_doctor_test.mjs` must pass (update tests that assert old markup only where the feature changed).
- Write `UI_CHANGES.md` in the project root: each item number, done / partial / skipped, and the files touched. Be honest about anything not done.

## The 50 items

### Layout & navigation
1. One app shell with a left sidebar (Launcher, Hacks, Map, Social, Macros, Settings) instead of separate pages repeating headers.
2. Map/Social/Macros become client-side tabs (no full reload) so live status stays connected. Keep the old .html URLs working (redirect or render the tab).
3. Clear active state in navigation.
4. Sticky top bar that compacts on scroll.
5. Realms & worlds promoted from the collapsed sidebar fold to a dashboard home.
6. Split into a Play view (pick Realm, bridge health, Play) and an In-game view (hacks, HUD, logs).
7. One consistent header/layout across all views.

### Status & connection
8. Connection pipeline strip: MuMu -> Bridge -> Proxy -> Realm, each step green/amber/red.
9. Connection doctor results surfaced in that pipeline (click a step for details), not hidden in a fold.
10. Play button states its next action: "Fix bridge first", "Starting MuMu…", "Joining…", "In game".
11. Live ping, player name and session uptime in the top bar.
12. Merge "Repair bridge" and "Recover bridge" into one action.
13. Show auto-reconnect count (e.g. "Reconnected 1/3 in 2 min") if the data is available; add it to an existing status endpoint if cheap.
14. Proxy-down full-page empty state with a clear Start/retry action instead of disabled controls everywhere.

### Hacks panel
15. Module cards: big on/off switch, pixel category icon, one-line description, expand arrow for settings.
16. Risk badges: "Experimental" (fly, nofall, velocity), "Unit-tested only" (per PLAN.md list), "May rubber-band".
17. "Active only" filter chip.
18. Category filter chips with the pixel icons instead of the dropdown.
19. Pin favourite modules to the top (localStorage, wrapped in try/catch).
20. Per-category active count in headers, e.g. "Render 3/8".
21. Per-setting "Reset to default".
22. Show default value faintly next to current value.
23. Debounce sliders; inline "saving…" / ✓ per setting instead of a toast per change.
24. Bigger red Panic with hold-to-confirm; after panic show what was turned off with an Undo.
25. Keybind chip on module cards, e.g. "Fly · F".
26. Panel search also matches commands and setting names ("range" finds Killaura).

### Presets & keybinds
27. Preset cards listing their modules, one-tap Apply.
28. Diff before applying a preset ("will turn on 4, off 2").
29. Press-to-bind key capture overlay with conflict warning.
30. Keybinds grouped by module.

### Command box
31. Autocomplete for commands, module ids and setting names with hints.
32. Ctrl+K command palette: run commands, jump to modules, switch views.
33. Command guide entries: click copies, plus a Run button when in game.
34. Command output as a small inline result card.

### Logs
35. Colour-coded levels, muted timestamps.
36. Text filter + "jump to latest".
37. Pop-out logs into a full-height drawer.
38. "Copy last 200 lines" button.

### Map & waypoints
39. Drag to pan, wheel zoom, hover shows coordinates.
40. Waypoints + death point as icons on the map; click selects it for the HUD.
41. "Add waypoint here" and inline rename/delete in the waypoint list (use existing commands/APIs).
42. Overworld/Nether coordinate toggle.
43. Draw facing direction and the breadcrumbs trail if the data is exposed.

### Visual design
44. Pixelify for headings only; one consistent type scale.
45. Raise glass opacity / contrast so text over the background image meets WCAG AA.
46. Consistent 4/8px spacing scale via CSS variables.
47. Subtle motion: animated switches, pulsing status dots while connecting; respect prefers-reduced-motion.

### Quality & accessibility
48. Responsive down to phone width (sidebar becomes bottom nav or drawer).
49. Visible focus rings, keyboard shortcuts for toggles, proper switch roles / aria.
50. UTF-8 everywhere (files and Content-Type charset header from the Go server).

## Process
Plan first, then work in small verified steps. Keep dark and light themes both working. Test in a browser against the running launcher at http://127.0.0.1:8787 if it is up; otherwise run the launcher on a different port.