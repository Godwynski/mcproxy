# World Launcher: split workspace (2026-12-06)

Request: a white, clean UI where you can see and do everything at once. Map on one side, full cheat control on the other, and you choose what goes where. A logo. Nothing extra.
Method: unslop-anything (`treat`, web app, monochrome rules): content first, quiet chrome, color only where it means something.

## Direction

- **Product:** a local control panel for a Minecraft Bedrock proxy: join, toggle mods, run tasks, read the map, run AutoBuild.
- **Use:** at a desk, in a browser window beside the game, clicked mid-fight, for hours. Dense is fine, misclicks are not.
- **Character:** exact, quick, quiet.
- **Bright spot:** what is ON. The brand green appears only on running modules, the primary action and the selection. Everything else is black on white.
- **Signature:** the pixel logo. Its pixel font appears only in the wordmark.

## Layout

```
[logo mcproxy] [● connection] [5 on] [ .command ............ ] [▣ ▣▣ ▣▣▣] [Panic]
┌ Map Play Mods Build More ───────┐┃┌ Map Play Mods Build More ───────┐
│                                 │┃│                                 │
│  (any view)                     │┃│  (any view)                     │
└─────────────────────────────────┘┃└─────────────────────────────────┘
                     drag the divider to resize
```

- 1, 2 or 3 panes, picked in the top bar. Default: 2 panes, Map | Mods.
- Each pane has its own row of view links (real `<a href>`). Picking a view that is already open in another pane swaps the two panes, so a view is never shown twice.
- The divider can be dragged. Layout, sizes and views are kept in localStorage.
- Below 900px wide there is one pane and its view links act as tabs.
- URLs keep working (`/map`, `/mods`, `/autobuild`...). A URL opens its view in the focused pane.
- When the full Map is open in a pane, the mini-map inside Play is hidden (no duplicate).

## Visual

- Light by default (white page, #e5e5e5 hairlines, #0a0a0a text, #525252 secondary). Dark stays only as an explicit toggle in Settings.
- Section labels in sentence case: no tracked capitals.
- Fewer boxes. Pane bodies are plain white. Mods is a list with hairlines.
- Panes adapt to their own width with container queries, so AutoBuild and Map work at half width.

## Code

- `core.js`: pure layout helpers (`normalizeLayout`, `placeView`, `effectiveLayout`, `viewForPath`), tested in `ui_core_test.mjs`.
- `ui.js`: panes replace tabs. `isViewVisible(name)` stays the visibility check. `launcher:view` fires for each view that becomes visible.
- `map.js`, `autobuild.js`, `more.js`: poll based on visibility, not "the one current tab".
- No new dependencies, no API changes.
