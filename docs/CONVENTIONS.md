# Workspace conventions

The rulebook for every agent (Claude, Codex, Gemini, Orca workers, subagents) and human working here.
`scripts/check.py` enforces the mechanical rules (see [Enforcement](#enforcement)). The rest is judgement, so read it.

## Where things go

| Thing | Home |
|---|---|
| Library Go code | `internal/<pkg>/`, tests beside it in the same package |
| Executables, diagnostic tools | `cmd/<tool>/` |
| Hack module | `internal/hack/mod_<id>.go`; aspects in `mod_<id>_<aspect>.go`; tests `mod_<id>[_<aspect>]_test.go` |
| Launcher API | `internal/launcher/<area>_api.go` + `<area>_api_test.go` |
| Launcher UI | `internal/launcher/web/`: one script per view, pure logic in `core.js` (or `<view>-core.js`) tested by `internal/launcher/*_test.mjs` |
| Realm add-on | `addons/<name>/` |
| Scripts | `scripts/` (ops: start, stop, startup, firewall; BDS and miner harnesses), `scripts/emulator/` (MuMu) |
| Plans (multi-step work) | `docs/plans/YYYY-MM-DD-topic.md` |
| Research, briefs, agent reviews | `docs/rd/topic.md` |
| Finished or superseded docs | `docs/archive/` |
| System map | `map/` (maintained by `map/_tools/heal.py`) |
| User-facing guide | `README.md` |
| Runtime output, downloads, scratch, screenshots | `logs/`, `bds/`, or the OS temp dir (all git-ignored) |

The repo root holds only the entries in `ROOT_ALLOW` in `scripts/check.py`. New things go in a folder above.

## Adding a feature

Done when every line that applies is true and `.\build.ps1` is green.

1. **Impact read**: [map/effects/CONTEXT.md](../map/effects/CONTEXT.md) checked before touching shared interfaces or `%APPDATA%/mcproxy` schemas.
2. **Code at home** (table above). A file nearing ~1200 lines splits by aspect into a new `_<aspect>.go` file.
3. **Tests**: behavioral tests beside the code for the happy path, errors and boundaries. Every test runs every run.
4. **No typed commands**: every feature is a button, switch or form. An action worth a key or a macro step is a line in `ACTIONS` in `internal/launcher/web/core.js` with a plain label. Its `.line` is the private format between page, keys, macros and proxy: never show it, and never tell the player to type something.
5. **UI placement**: pick the view by what the feature *is*, per the [launcher UX plan](plans/2026-12-16-launcher-ux-overhaul.md):
   - a switch with settings → **Modules** (today: Mods)
   - a task with a target, Start/Stop and progress → **Jobs** (today: Play task rows, Build)
   - live state → **Home** (today: Play), shown there, configured elsewhere
   - a place or coordinates → **Map**
   - setup, diagnostics, chat, keys, help → **System** (today: More)
6. **Docs**: user-facing behaviour in `README.md`; multi-phase work gets a plan in `docs/plans/`, moved to `docs/archive/` when finished.
7. **Map healed**: `python -I map/_tools/heal.py` exits 0.
8. **Build green**: `.\build.ps1` (vet, Go tests, UI tests, workspace rules).

## UI rules

- **One home per feature.** Other places link to it or trigger it; its controls exist once.
- **Switches** save immediately and toast with Undo. **Tasks** use Start (primary) and Stop (danger) plus a status line.
- **Coordinates** are X/Y/Z inputs with a **Here** button (and **Pick on map** where the map is useful).
- **Disabled controls** carry a `title` saying why. **Empty states** say what to do next.
- **Confirmation** is Undo, or a two-step button ("Click again to confirm"). Modals are only the palette and key capture.
- **Feedback**: toast answers your click; alert is urgent; Activity and Logs are history.
- **Names** are plain words. The action line behind a button (`.panic`) never appears on screen.
- Every `<button>` has a `type`. Every new `.js`/`.css` file is loaded by `index.html`.
- **Polling**: hidden views stay quiet; app-wide counters ride on `/api/health`. The exception is `/api/live`, polled in every view while in game because the HUD (hearts, food, job progress, the ground you stand on) is always visible.
- **Nothing moves under the pointer**: a poll rebuilds a list of buttons only when its content changed (`rebuild` in `home.js`), and toggling never reorders it. Details open in one docked tray (class `tray`: `#mod-sheet` in `mods.js`, `#place-sheet` and `#spot-sheet` in `places.js`), never inside the list. Otherwise clicks get lost mid-game.
- **Color means something** (tokens at the top of `style.css`): emerald = on, running or go; redstone = stop, danger or failed; amber = a warning; ink = selected. Nothing else uses them, and none stands alone: a check mark, a word or a shape says it too. The UI is light only.
- **The page is the game's screen** ([why, law by law](rd/ux-laws.md)): content sits in windows (`.win`, one per group), readouts and items in slots, and the HUD at the bottom is shared by every view (`hud.js`). Do not add a second navigation or a second place for hearts, progress or Panic.
- **Measured, not judged**: text contrast 4.5:1, nothing to click under 24 px, no text under 12 px, no cut-off labels at 420 px.
- **Every module and job has an icon** (`icons.css`, 12-pixel SVG masks in `web/img/ic-*.svg`): a new module gets a line in `MODULE_LOOK` (`core.js`) with an icon and a hint of at most 20 characters, a new job an `icon` in `JOBS`. The full description belongs in the tile's details. Tiles, rows and the palette draw it with `iconWell` (`parts.js`), and feeds use `addLine`.
- **Lightweight**: plain JS and CSS, no new frameworks or dependencies.

## Hygiene

- Git is the backup: commit instead of making tarballs or `*.prev` copies (build.ps1's `proxy.prev.exe` is the one exception).
- Secrets (`config.json`, `token.json`) and binaries stay git-ignored.
- Moving or deleting a file: grep for its name and update every reference in the same change.
- Single branch: commit to `master`, with the hooks on.

## Multi-agent rules

- `AGENTS.md` plus this file are the only rulebook. `CLAUDE.md` and `GEMINI.md` just import `AGENTS.md`, so new rules go here and every agent picks them up.
- **Delegating** (cli-orchestrator, Orca, subagents): the brief says "Follow AGENTS.md and docs/CONVENTIONS.md; finish with `.\build.ps1` green". Run `python -I scripts/check.py` on the returned work before accepting it.
- **Changing a rule**: edit this file. If the rule is mechanical, add it to `scripts/check.py` with a test in `scripts/test_check.py`.

## Enforcement

| Gate | Runs in | Fails on |
|---|---|---|
| `scripts/check.py` (root allowlist, secrets/binaries/big files, doc homes and names, focused/skipped tests, Go packages without tests, UI orphan assets, typeless buttons, blocking dialogs) | `build.ps1`, `.githooks/pre-commit`, Claude Stop hook | errors (oversized files only warn) |
| `map/_tools/heal.py` | `build.ps1` (warns), pre-commit (`--check`), Claude Stop hook | map drift |
| Launcher UI tests (`node --test internal/launcher/*.mjs`) | `build.ps1`, pre-commit | any failure |
| Go vet + tests | `build.ps1` | any failure |

`build.ps1` installs the hook (`git config core.hooksPath .githooks`). On a fresh clone, run that once.
