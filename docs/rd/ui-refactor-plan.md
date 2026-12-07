# World Launcher UI refactor: usefulness first (2026-11-26)

Goal from the user: "I don't need the best look, I need the best usefulness." Inputs: my research (below), Codex (gpt-6.1-sol) and Gemini 4 Neon read-only briefs (`ui-refactor-brief.md`), screenshots of every current view, live API payloads.

## What the research says (and what we take)
| Source | Finding | Applied as |
|---|---|---|
| NN/g, *Accelerators* | Experts need shortcuts for frequent actions; show shortcuts inline, keep them ignorable | Bind keys shown on rows, Ctrl+K, `/` search, Alt+1-4 tabs |
| NN/g, *Toggle switch guidelines*; Shopify/Primer | Switches apply immediately, never need Save; show pending + roll back on failure | Optimistic toggles with pending state, revert + inline error on failure |
| A List Apart, *Never use a warning when you mean undo* | Confirmations get habituated; undo is safer | Panic becomes one click + Undo (hold-to-confirm removed) |
| Tamara Milakovic, *Why your dashboard might be making things harder* | Expertise reversal: hiding data slows experts; medium-high density (~32px rows) scanned fastest | 32-34px module rows, no truncated prose, no card chrome |
| Marcel Stuliglowa, *Density is a material* | Order > reduce; tabular numerals; persist the view the user built; empty states say why; motion only for state change | `tabular-nums`, persisted tab/filter/expanded, explicit empty states, no decorative animation |
| Nuzair Ibrahim, *What trading UIs need* | Full-opacity primary data, 50-60% secondary; a change is an event | Muted secondary text, flash on HP drop / new alert |
| Xol client menu docs; Lunar patch notes; Meteor wiki | Row = name + on/off + gear; enabled row tinted; search focused on open; Enter toggles the single match; Esc steps back; search matches option names; compact mode; red conflicting keys | Exactly this for the Mods list |
| Aviation "dark cockpit" (Neon) | Healthy systems stay silent; only problems take color/space | Connection: one line when healthy, failing checks expand themselves |
| Linear, Raycast, Superhuman command palette writeups | Same shortcut everywhere, recents first, never the only route | Palette kept, but every frequent action also has a button |
| Instagram engineering (accessible feed) | Fewer focus stops per item: 30 swipes -> 2 | One focus stop per module row (row toggles), details button second |
| TikTok/IG UX creators (radnolan, zander_whitehurst, form-tips posts) | Emphasis only on the primary action; inline validation; action-word labels | One green primary per surface, verbs on buttons, inline errors |
| Game HUD guides (Unity, York FPS study) | Vital info at fixed edges, consistent position | Status/vitals always in the same top-bar spot |

## Decisions
1. **4 tabs, no sidebar:** Play, Mods, Map, More. 40px top bar + 34px tab row (was ~130px header + 224px sidebar).
2. **Top bar (every view):** connection dot + one-line state (`In game · 11 ms · 21:28` or the failing step), `N on` counter (click = Mods filtered to On), always-visible command input (Enter runs, history, Tab completes), one-click **Panic** at the far right with Undo toast.
3. **Play = the in-game cockpit** (one view, nothing mid-game needs another tab):
   alerts (proxy feed warnings like "AutoLeave: health is low", only when present) · vitals line (HP, food, XYZ, dimension, facing) · On/pinned strip (click chip = toggle) · X-ray Off/Ores/Storage + HUD + presets · task rows: Miner, AutoTunnel, Go-to/nudge (Stop always visible when running) · minimap + waypoint select · feed/console.
   When not in game, Play shows the Connect card instead: realm(s) with Play, failing checks only, Repair bridge, local worlds.
4. **Mods:** one fixed-order list grouped by category, 34px rows: switch · name · bind key · risk dot · pin · details. Row click toggles. Details expand inline: full description, risk text, settings with default + reset, bind capture, command. Sticky filter row: search (autofocus, Enter toggles single match, Esc clears), All / On / Pinned / categories with counts. World mods (X-ray, daylight…) listed with their state + Run button.
5. **Map:** full map + waypoints (map.js kept, ids preserved).
6. **More:** Chat & players, Logs, Keybinds, Macros, Connection details, Settings (theme), Help (commands + shortcuts, searchable).
7. **Wide windows (>= 1180px):** Play and Mods side by side so nothing needs a tab switch.
8. **Delete:** page titles/subtitles, duplicate pipeline strips, Starter Pins, three repeated Pinned Cheats blocks, density toggle, Map Dock toggle, hold-to-panic, category pixel icons on every row, truncated descriptions, the 7-row "all Ready" doctor list, Configured targets card (merged into Connect).
9. **Behaviour rules:** never reorder rows on toggle; persist tab/filter/expanded/pins; mark stale data when polling fails; no confirm dialogs for reversible actions; motion <= 120ms and off under reduced-motion.

## Constraints kept
Plain HTML/CSS/vanilla JS embedded in Go, offline, existing APIs unchanged, legacy URLs (/hacks, /control, /map.html, /social.html, /macros.html, /settings) still open the right tab, dark + light themes, keyboard + focus rings, phone width works.

## Verification plan
`go vet`, `go test ./...`, node tests (core helpers + connection doctor), headless Edge screenshots at 480/720/1440 px against a dev server that forwards read-only GETs to the live launcher and stubs every POST (no effect on the running game), JS error check, POST payload check.

## Result (2026-11-26)
Shipped in `internal/launcher/web/`: new `index.html`, `style.css`, `ui.js` (shell, top bar, command box, Panic+Undo, palette, shortcuts), `play.js`, `mods.js`, `more.js`, rewritten `binds.js`; `core.js` gained `connSummary`, `failingChecks`, `riskLevel`, `xrayMode`, `compass`, `feedLevel`, `vitalLevel`, `singleMatch`, `quickChips`, `itemLabel`; `map.js` kept (minimap now lives in Play); `connection-doctor.js` tags rows by state. Removed `app.js`, `shell.js`, `panel.js`, `control.js`, `social.js`, `macros.js`. Server routes `/mods`, `/more`, `/play` added. Pre-change backup: `.backup/pre-ui-refactor-2026-11-26.tar`.

Verification: `go vet`, `go test ./...` all green; node tests 27/27; headless Edge interaction suite 32/32 against live read-only data with every POST stubbed (routes, toggle, search+Enter, settings write, pin -> Play strip, X-ray, tunnel/goto/nudge, command box + history + autocomplete, Panic + Undo, palette, Alt+N, `/`, connection popover, logs, keys, chat send, zero JS errors). Screenshots at 380/560/720/1280/1440 px, dark + light, idle (fake failing bridge) and offline states; no horizontal scroll at 380 px.

Not verified: the real `proxy.exe` serving the new embed (needs a restart, which drops the live session), real toggles/Panic against the game.
