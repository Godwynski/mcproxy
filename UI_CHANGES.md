# Launcher UI audit

The starting assessment compares the interrupted implementation with `UI_TASK.md` and the source in `.backup/pre-neon-ui-2026-11-24.tar`. The archive was unpacked into Windows Temp. The file column lists the implementation relative to that snapshot, including work present at handoff. Web filenames refer to `internal/launcher/web/`.

| # | At handoff | Final | Files | Result |
|---:|---|---|---|---|
| 1 | done | done | `index.html`, `shell.js`, `style.css` | One sidebar and shell provide all six views. |
| 2 | done | done | `index.html`, `shell.js`, `map.js`, `social.js`, `macros.js`, `internal/launcher/server.go` | In-app navigation keeps the shell and polling alive. Direct legacy URLs still open their original views. |
| 3 | done | done | `shell.js`, `style.css` | Visible selection and `aria-current` follow navigation and browser history. |
| 4 | done | done | `index.html`, `shell.js`, `style.css` | The sticky header compacts on scroll. |
| 5 | done | done | `index.html`, `app.js`, `style.css` | The home dashboard exposes the active Realm, available Realms, local saves, and configured targets. |
| 6 | done | done | `index.html`, `shell.js`, `app.js`, `panel.js` | Launcher handles joining. Hacks has live modules, the HUD control, commands, and logs. |
| 7 | done | done | `index.html`, `shell.js`, `style.css` | Every view uses the same header, spacing, navigation, and session strip. |
| 8 | done | done | `index.html`, `core.js`, `shell.js`, `style.css` | MuMu, Bridge, Proxy, and Realm display ready, pending, problem, or disabled status. |
| 9 | partial | done | `shell.js`, `core.js`, `index.html` | Each step opens the relevant checks. Bridge details include their observation time. Polling preserves focus on the step. |
| 10 | partial | done | `app.js`, `core.js`, `index.html` | Play reflects bridge repair, the MuMu startup phase, joining, and active gameplay. If ADB cannot reach MuMu, the launcher gives the existing manual startup instructions. |
| 11 | partial | done | `app.js`, `shell.js`, `core.js`, `internal/launcher/health.go`, `internal/proxy/session_info.go`, `internal/proxy/session.go`, `internal/proxy/relay.go` | Shows the player, measured ping, and play-session duration. Available zero values display correctly. |
| 12 | partial | done | `app.js`, `shell.js`, `internal/launcher/health.go` | All repair entry points use `POST /api/bridge/recover` and the same label. The active-session safeguard still applies. |
| 13 | partial | done | `core.js`, `shell.js`, `internal/launcher/health.go`, `internal/proxy/session_info.go` | Shows the observed reconnect attempt count and configured limit over the existing reconnect window. |
| 14 | partial | done | `index.html`, `app.js`, `shell.js`, `style.css` | When the loaded shell loses the proxy, it shows startup instructions, a copy action, and manual and automatic retries. Initial loads require a running local HTTP server. |
| 15 | done | done | `panel.js`, `index.html`, `style.css` | Cards show an accessible switch, category icon, description, and settings disclosure when settings exist. |
| 16 | done | done | `core.js`, `panel.js`, `style.css` | Module badges reflect the experimental, unit-tested, and movement risks described in `PLAN.md`. |
| 17 | done | done | `panel.js`, `style.css` | Active-only filter shows currently enabled modules. |
| 18 | done | done | `panel.js`, `core.js`, `style.css` | Category chips display local pixel icons and support keyboard navigation. |
| 19 | partial | done | `panel.js`, `style.css` | Pinned modules appear first. Storage exceptions and malformed stored preferences are handled. |
| 20 | done | done | `panel.js`, `core.js`, `style.css` | Category chips and headings display active/total counts. |
| 21 | partial | done | `panel.js`, `core.js`, `internal/launcher/server.go` | Reset uses server-provided defaults and supersedes pending slider edits. |
| 22 | done | done | `panel.js`, `style.css`, `internal/launcher/server.go` | Each setting shows its factory default alongside its field. |
| 23 | partial | done | `panel.js`, `core.js`, `style.css` | Sliders debounce requests. Settings serialize writes and display their own validation, save, and error feedback. |
| 24 | partial | done | `index.html`, `panel.js`, `style.css` | Both Panic buttons require a hold. The result lists disabled modules and offers Undo for those toggles. Session overrides and stopped macros require their own controls to restore them. |
| 25 | done | done | `binds.js`, `panel.js`, `style.css` | Module chips show each configured hotkey and open the capture overlay. |
| 26 | done | done | `core.js`, `panel.js` | Search includes command text and setting names. Searching `range` finds KillAura. |
| 27 | partial | done | `panel.js`, `index.html`, `style.css`, `internal/launcher/presets_api.go`, `internal/hack/presets.go`, `internal/proxy/config_wiring.go` | Cards list enabled modules and expose a one-click Apply. The API keeps the existing preset-name list. |
| 28 | partial | done | `core.js`, `panel.js`, `style.css`, `internal/launcher/presets_api.go` | Each live preset card previews the module names and on/off counts before Apply. |
| 29 | partial | done | `binds.js`, `core.js`, `shell.js`, `index.html` | Capture warns before overwriting a conflict. Escape cancels, and Clear is explicit. |
| 30 | done | done | `binds.js`, `core.js`, `style.css` | Keybinds are grouped by action, with module names and per-key removal. |
| 31 | done | done | `core.js`, `app.js`, `index.html`, `style.css` | Autocomplete supports commands, modules, settings, `.set`, and argument hints. Command history remains available. |
| 32 | partial | done | `shell.js`, `core.js`, `app.js`, `panel.js`, `index.html` | Ctrl+K switches views, reveals filtered-out modules, and accepts complete dot commands with arguments. |
| 33 | partial | done | `app.js`, `index.html`, `style.css` | Command examples have keyboard-operable Copy controls and show Run during a session. The Panic example leads to the hold action. |
| 34 | partial | partial | `app.js`, `index.html`, `style.css` | The card shows HTTP dispatch success, server errors, and re-run and copy actions. Command replies still go to Minecraft chat. Displaying those replies inline would require tracing the proxy's game-chat output back to each HTTP request. |
| 35 | done | done | `core.js`, `app.js`, `style.css` | Log levels have distinct colors and timestamps are muted. |
| 36 | done | done | `core.js`, `app.js`, `index.html` | Logs filter by text and level and support jumping to the latest line. |
| 37 | done | done | `shell.js`, `index.html`, `style.css` | The full-height drawer uses the same log buffer and controls as the docked view. |
| 38 | done | done | `app.js`, `core.js`, `index.html` | Copies at most 200 recent lines and reports clipboard failures. |
| 39 | partial | done | `map.js`, `core.js`, `index.html`, `style.css` | Drag, arrow-key pan, cursor-centered zoom, and hover coordinates share consistent map transforms. |
| 40 | partial | done | `map.js`, `internal/launcher/world_api.go`, `internal/proxy/world_bridge.go` | Saved waypoints and the death marker can select the existing in-game HUD target. The death target is temporary. |
| 41 | partial | done | `map.js`, `index.html`, `internal/launcher/world_api.go`, `internal/proxy/world_bridge.go`, `internal/nav/waypoints.go` | Map clicks can add a waypoint. Rename and delete are inline. Rename preserves identity and position and works at the storage limit. |
| 42 | partial | done | `map.js`, `core.js`, `index.html` | The coordinate selector displays native, Overworld, or Nether coordinates. End coordinates stay native. |
| 43 | partial | done | `map.js`, `core.js`, `internal/launcher/world_api.go` | Player yaw drives the arrow. The map draws a bounded trail from live player positions sampled while the tab is open. The hack's private point history is outside the launcher API. |
| 44 | done | done | `style.css`, `index.html` | Bundled Pixelify is used for headings and the launcher wordmark. Controls and body copy use the shared type scale. |
| 45 | partial | done | `style.css`, `theme.js` | Dark and light themes use more opaque glass over the background and retain distinct text and status colors. |
| 46 | partial | done | `style.css` | Layout spacing uses shared variables based on 4 px and 8 px steps. |
| 47 | partial | done | `style.css`, `shell.js`, `panel.js` | Switches animate and connection dots pulse during checks or repairs. Reduced-motion preferences disable the effects. |
| 48 | partial | done | `style.css`, `index.html` | Phone layouts use fixed bottom navigation and responsive content grids. |
| 49 | partial | done | `style.css`, `shell.js`, `panel.js`, `binds.js`, `app.js`, `map.js`, `index.html` | Focus rings, switch names/states, shortcuts, modal focus handling, and keyboard alternatives cover the new flows. |
| 50 | partial | done | `internal/launcher/server.go`, `internal/launcher/server_test.go`, launcher web sources | Text assets decode as UTF-8. HTML, CSS, JS, SVG, and JSON use UTF-8 response headers. Binary assets retain their media types. |

The shell uses embedded local assets and vanilla JavaScript. The old `/map.html`, `/social.html`, and `/macros.html` documents were replaced by routes to the shared shell. Existing API paths and payloads remain supported. Waypoint operations add actions to the existing endpoint, and status and preset information extend the existing response objects.

## Verification

- `go build ./...` and `go vet ./internal/launcher/...` passed.
- `go test ./...` passed. The JSON test run recorded 649 passing tests and subtests, zero failures, and 17 passing packages. Three packages contain no test files.
- `node internal/launcher/connection_doctor_test.mjs` passed 3 tests. `node internal/launcher/ui_core_test.mjs` passed 13 tests. Both had zero failures.
- Brave loaded all six views and the three direct legacy URLs with zero JavaScript errors. The production launcher HTTP handler ran on a spare loopback port with fixture data for sessions, modules, presets, binds, worlds, waypoints, and logs. Browser checks exercised key workflows, including offline retry and both themes at a 320 px frame width. Worst-case text on the base glass surface measured at least 5.36:1 across the checked color tokens.
- Browser checks used fixture data. Actual Realm sign-in, MuMu startup, and live game traffic were outside this verification. The existing `proxy.exe` was left untouched.
