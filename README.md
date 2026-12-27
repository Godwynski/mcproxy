# mcproxy

A local man-in-the-middle proxy for **Minecraft Bedrock Edition 1.26.70 (protocol 2259)** built on a `gophertunnel` fork. It relays a MuMu Android emulator (or local Bedrock client) to a Realm or direct server, adding a local web **World Launcher**, frame-based **X-ray**, **waypoints/navigation**, and toggleable in-game **hack modules**.

## Requirements

- Windows 10/11 with PowerShell 5.1+
- Go 1.27+ (`winget install GoLang.Go`)
- MuMu Player (Android) with ADB enabled on `127.0.0.1:16416` for Realm play

## First-Time Setup

### 1. Create `config.json`

Copy `config.example.json` to `config.json` and configure either a Realm or a direct server:

```json
{
  "listen_addr": "127.0.0.1:19135",
  "listen_transport": "nethernet",
  "realm": "Example Realm",
  "token_cache": "token.json"
}
```

| Field | Default | Notes |
| --- | --- | --- |
| `listen_addr` | `127.0.0.1:19132` | Local bind address. Must be `127.0.0.1:<port>` for `nethernet` and a loopback address for `raknet` (the proxy joins as your account, so it must not be reachable from the network). |
| `listen_transport` | `nethernet` (for `realm`) / `raknet` (for `remote_addr`) | `nethernet` for Bedrock 1.26.66 Realms; `raknet` for legacy direct servers. |
| `realm` | — | Realm name. Set `realm` **or** `remote_addr`, not both. |
| `remote_addr` | — | Direct server `host:port`. |
| `token_cache` | `token.json` | Microsoft OAuth refresh token cache (kept private to your Windows user). |

### 2. Sign in to Microsoft (once)

Run `.\proxy.exe -config config.json` once in a foreground terminal after building. Follow the device-code prompt to sign in with the same Microsoft/Xbox account as Minecraft. The refresh token is saved to `token.json`; subsequent background starts reuse it automatically.

### 3. Allow `proxy.exe` in Windows Firewall (once)

Run `.\scripts\firewall-setup.ps1` once (prompts for UAC admin once). It adds an inbound rule for the stable `proxy.exe` path and cleans up stale `go-build` rules so rebuilding in place with `build.ps1` never triggers the Firewall prompt again.

### 4. MuMu Bridge

The World Launcher restores the MuMu bridge automatically when you click **Play** (or **Start MuMu** / **Reconnect MuMu**, which replace it when MuMu is not connected). To set it up manually after an emulator restart:

```powershell
adb connect 127.0.0.1:16416
adb -s 127.0.0.1:16416 reverse tcp:19135 tcp:19135
adb -s 127.0.0.1:16416 push mumu-relay /data/local/tmp/mumu-relay
adb -s 127.0.0.1:16416 shell 'chmod 755 /data/local/tmp/mumu-relay'
adb -s 127.0.0.1:16416 shell 'setsid nohup /data/local/tmp/mumu-relay -listen 127.0.0.1:19135 -to 10.0.2.2:19135 >> /data/local/tmp/mumu-relay.log 2>&1 < /dev/null &'
```

In Minecraft → **Servers**, add `127.0.0.1` on port `19135` (matching `listen_addr`).

## Build

```powershell
.\build.ps1              # runs go vet, go test, builds proxy.exe atomically (saves proxy.prev.exe)
.\build.ps1 -SkipTests   # skip vet/tests for a fast rebuild
.\build.ps1 -Restart     # stop running proxy.exe, swap in the new build, and start it again
```

`build.ps1` embeds the version, git commit, and UTC build date into `proxy.exe` (check with `.\proxy.exe -version`), uses `-trimpath`, and cross-builds `./cmd/mumu-relay` for both `linux/amd64` (`mumu-relay`) and `linux/arm64` (`mumu-relay-arm64`) with `CGO_ENABLED=0` and `-trimpath -ldflags "-s -w"` when present. At runtime the launcher probes `ro.product.cpu.abi` and automatically pushes `mumu-relay-arm64` on `arm64-v8a`/`aarch64` devices. If `proxy.exe` is running and `-Restart` is omitted, the build stops cleanly without overwriting the binary.

## Run

```powershell
.\scripts\start.ps1      # starts proxy.exe hidden with -launcher 127.0.0.1:8787 and rotating logs
.\scripts\stop.ps1       # stops this folder's running proxy.exe
```

Optional auto-start on Windows sign-in (uses your user Startup folder, no admin or Task Scheduler):

```powershell
.\scripts\install-startup.ps1
.\scripts\uninstall-startup.ps1
```

### World Launcher

Open **`http://127.0.0.1:8787/`** in your browser while the proxy is running. It is laid out like the game's own screen, and up to three views fit side by side.

- **Top:** connection status (click for every check and **Reconnect MuMu**), **Find anything** (also `Ctrl+K`) and the pane picker. The finder searches every view, job, module and action, and shows what you used last. Type or paste coordinates there to walk, fly or save a waypoint.
- **Bottom:** hearts, food and one line of news, like in the game. The XP bar is the progress of the running job. The hotbar opens the views (`1` to `5`) and flips your first four pinned modules (`6` to `9`). **Cut** (drops the connection now) is in the left corner and a one-click **Panic** with Undo in the right one (jobs and macros stay stopped).
- **Background:** where you are. Sky, stone, Nether or End, and the blocks under your feet. Turn it off in **System → Settings**.

Green means on, running or go, red means stop or a problem. The green counts on Modules and Jobs say how many are on. When a job ends, a message says how long it took and how much it did, and **Jobs → Recent runs** keeps it, also when the page was closed.

| View | Purpose |
| --- | --- |
| `/` Home | State, not configuration. In game: position (click to copy), facing, what you hold and wear with its wear, and a depth gauge with the levels that matter (ores, the lava sea, debris). **Jobs** lists your pinned jobs in a fixed order, then anything else that is running (including VeinMiner and TreeChop), each with what it is doing and one Start or Stop (Start uses the last settings; the name opens its panel). Move has nudge arrows while you stand still and Packet Cut its cut buttons in their row. **Switches** holds pinned modules as tiles that keep their place when toggled, plus presets (which include built-in render tools). **X-ray** is one bar: Off, All ores, Overworld, Nether, Storage, or **Pick ores…** (opens Modules → X-ray), plus a search for one kind of block. **Activity** shows proxy messages, job events, Realm chat, and an inline chat reply box (urgent alerts pinned on top), then the minimap and inventory. Not in game: a Play button with the steps to a world, Realms, the connection checks that need attention, your last session, local worlds |
| `/modules` Modules | Switches only, one fixed-order list grouped by category (background services like ChatLog, Social, ChestIndex, and Friends stay active automatically and are hidden from the grid). Hack modules and built-in world tools (X-ray with per-ore toggles, Daylight, Clear Weather, Coordinates, HUD in **Render**) share the same settings tray, keybind capture, and presets with load diff, rename, export, import and Undo. Keys and macros that load a preset follow its new name. **Reset changes** in a module's tray puts its settings back to the defaults, with Undo. All of them are saved at once, world tools per world, and can be changed before you join. Job-backed modules light up while they run and open their panel in Jobs |
| `/jobs` Jobs | Every long-running task grouped into **Mining**, **Building**, and **Travel & Tools**, one panel at a time: Diamond Miner, Area Mine, Auto Mine, Tunnel (Ancient Debris / 1×2 / 3×3 modes in one panel), Surface, Auto Place, AutoBuild, Move (Go to + Nudge), Elytra flight, Macros, Packet Cut. A panel reads top to bottom: what, options, Start. It opens on the job that is running. Options are saved at once and can be changed before you join. **More settings** shows only extra settings not already promoted into the panel |
| `/map` Map | One dimension at a time. The **Overworld / Nether / End** tabs follow you through portals. Click a waypoint or found chest for a tray at the bottom with **Walk there**, **Fly there** (Overworld/End), Copy, and Edit (name, coordinates, dimension) and Delete, or Save as waypoint. Your last five deaths are listed, and a fresh one counts down how long the dropped items last at least. **Slime chunks** tints the chunks where slimes spawn (Overworld). **Find an item** searches the chests you have opened, **Everything you own** adds them up with your inventory, and a chest can be forgotten on its own. The world seed comes from the server you join, so **Open in Chunkbase** and the predicted End Cities (with **Walk there** and **Fly there**) need no setup; a Chunkbase link pasted behind the gear overrides it |
| `/system` System | Chat and players (with ChatLog/Social alert settings, and **Past chat** to search the saved days), Keys (pick an action from the list, press a key), Logs, Settings (presets that load on join, the servers and Realms in `config.json`, which the proxy reads when it starts, copying X-ray and HUD choices from another world, text size, desktop notifications, sounds, backup and restore, Reset layout, Stop proxy), and Help with the keyboard shortcuts. Only the open sub-tab polls |

Pick 1, 2 or 3 panes at the top right (default: Home | Modules). With more than one, a pane's title is a list to change its view, and the hotbar changes the pane you used last. Picking a view that another pane already shows swaps the two panes. Drag a divider to resize it, or double-click it to reset. The layout is remembered, and layouts saved before the Home/Modules/Jobs/System rename migrate by themselves. Below 900 px only one pane is shown. While the Map is open in a pane, the Home mini-map is hidden. Use `Ctrl+K` for the palette (views, jobs, modules, actions), `1-5` for Home, Modules, Jobs, Map, System in the focused pane (with `Alt` also while you type), `6-9` for your pinned modules, `Alt+Shift+1-3` to set the pane count, and `/` to search modules. The UI is light only. The old `/play`, `/mods`, `/more`, `/autobuild`, `/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html` and `/settings` URLs still open the view that now holds the feature.

## Features

### Config Keys (`config.json`)

See [`config.example.json`](config.example.json) for a full multi-target example:

| Key | Purpose |
| --- | --- |
| `targets` | Array of named targets (`{ "name", "realm" \| "remote_addr", "default": true }`). Select at startup with `-target <name>` (backward compatible with top-level `realm` / `remote_addr`). Can be edited in **System → Settings**, which turns the top-level form into this list. |
| `auto_presets` | Map of target ID (`realm:<id>`, `server:<host:port>`, or `<host:port>`) to a hack preset name loaded automatically on join. Tasks in it (miner, tunnel, AutoWalk, ...) get their settings but are not started. |
| `hot_reload` | When `true`, polls `config.json` and hot-reloads `auto_presets` live (restart-only keys are logged). |

### CLI & Logging Flags

Logs are written to both `stderr` and a size-rotating file (default `logs/proxy.log`, 10 MiB per file, 5 files kept).

On each join the log gets one `server settings` line: the world seed, the rewind ticks, whether block breaking is server-authoritative, and the resource packs the server sends. This shows what a Realm allows without testing anything on it (see `docs/rd/packet-experiments-2026-12-18.md`).

Flags:

- `-config <path>` — path to `config.json` (default `config.json`)
- `-target <name>` — named target from `targets` in `config.json`
- `-log-file <path>` — rotating log path (default `logs/proxy.log`; pass `""` for stderr only)
- `-log-level <level>` — `debug`, `info` (default), `warn`, or `error`
- `-log-json` — emit structured JSON log lines
- `-mumu-watchdog <duration>` — periodic MuMu bridge health-check and auto-recovery interval (default `15s`; `0` disables)
- `-autoreconnect` — transfer player back through the proxy with exponential backoff on upstream transport drops (default `true`)
- `-doctor` — run read-only preflight checks (version, config, listen port, token cache, `adb`, relay binaries, keybinds) and exit (`0` if no fatal errors, `1` otherwise)
- `-version` — print version/commit/build time and exit

### Auto Mine (`automine`)

Choose blocks, walk near them, and they are mined as soon as they are in reach. Nothing is walked to for you and your view is never turned. Open **Jobs → Auto Mine**, or give its actions a key.

- **Choose in the game:** look at a block and press the key for **Mark the block I look at**, **Mark the vein I look at** or **Mark ore behind walls**; or turn on **Tap to mark** and tap blocks to choose or unchoose them. **Mine every block like the one I look at** chooses a kind of block instead of single ones.
- **Choose on the website:** click cells on the layer around you, type a position, or add a block type.
- **It is checked:** a block leaves the list only when the server says it is gone. A refused break is tried again, and one that keeps failing stays on the list with the reason.
- Chosen blocks are outlined in the game and saved for each world.

### Organizer (`organizer`)

Sorts your inventory, the chest you have open, or a whole storage room. Open **Jobs → Organizer**. **It moves your items for real**, so for a first try use one chest or a small area.

- **My inventory:** **Sort** it, or **Save hotbar** and later **Restore hotbar**. Click a slot in the picture to lock it; what is in it stays put.
- **The chest I have open:** open a chest in the game, then **Sort**, **Put matching**, **Put everything** or **Take everything**. **Sort chests when I open them** does the first by itself.
- **Around me:** **Unload** puts things into nearby chests that already hold them. Add items and numbers under **My kit**, then **Restock my kit** fetches what is missing.
- **Whole storage:**
  1. Choose the area: **Around me**, or two corners (**Here** or **Pick on map**).
  2. Press **Scan**. It looks into every chest and takes nothing.
  3. Read the plan. **Storage options** holds the rarer switches. Under **Containers**, a chest's **Rule** button says what belongs in it, or that it is to be emptied or left alone.
  4. Press **Start**. Nothing moves before that. **Pause**, **Resume** and **Stop** are at the top of the panel.
- **Junk:** nothing is thrown away unless you allow it, list the item and press **Throw away junk** twice. Enchanted, named or worn items stay.

The common actions can have a key or be a macro step (group **Organizer**).

### Game Look (`gamelook`)

Our own client-side mod. The proxy hands your game a small resource pack when you join, so nothing is installed by hand and nobody else sees it. It is off by default: **Modules → Game Look**, then leave and rejoin.

- **Info panel:** position, heading, speed, ping, waypoint and nearby hostiles in a steady panel, at the left, right or top and in three text sizes. It also shows the running job with its progress, and warns about low food and gear that is almost worn out. The line above the hotbar is then left to warnings.
- **Low fire**, **Clear water**, **Clear glass**, **No dark edges** and **No pumpkin blur:** less in front of your eyes.
- **Quiet sounds** (off by default): rain, portals, furnaces, minecarts, elytra, beacons and conduits at a quarter of their volume.
- **See-through building preview** (off by default, not yet seen on a real screen): AutoBuild shows the plan as see-through blocks next to its outlines. Blue is to place; from 12 blocks away also red for a wrong block and yellow for one to clear.
- **Download the pack** gives the same pack as an `.mcpack` for playing without the proxy. It has no info panel and no building preview, because only the proxy can fill those.
- **If a join fails while it is on**, the next join leaves it out and the module's row says so. Turn it off and on to try again.

How it works, and what has not been seen on a real screen yet: [docs/rd/client-mod.md](docs/rd/client-mod.md).

### Dark Spots (`darkspots`)

Marks the floor nearby where hostile mobs can spawn, so you can light it up. Red is any time; yellow is only at night, or in the Nether only zombified piglins. The light is worked out from the blocks around you, because the server does not send it. It does not look at the biome, so mushroom fields are marked too, and it marks nothing in the End.

### Trajectory (`trajectory`)

Hold an ender pearl, potion, snowball, egg, XP bottle, wind charge, trident, bow or crossbow and see its path and landing spot before you let go. Switch it on in **Modules → Trajectory**.

- **Green square** = the block it lands on, **red box** = the player or mob it would hit, **orange** = it lands in lava. The label shows the distance.
- An ender pearl puts you where it was one tick before it hit: up to 1.5 blocks short of the square.
- A bow shows the full shot until you draw it, then the shot at the current draw.
- Paths match the server's own flight numbers. Tridents and arrows have a small random spread that nobody can predict, and the crossbow's speed is the documented one, not measured.
- **Bows and tridents too** off leaves only things you throw.

### Survival Modules, Targeting & Automation

- **New survival modules:** `itemesp` (labelled/filtered dropped items), `storageesp` (chests, barrels, shulkers, ender chests), `vitalshud` (low health / low armour actionbar + sound alert).
- **Shared targeting settings:** `range`, `fov`, `priority` (`closest`, `lowest_health`, `crosshair`), `ignore_friends`, and `blacklist` across `killaura`, `triggerbot`, `esp`, `tracers`, `nametags`, and `radar`.
- **Macros:** Build them with a form in **Jobs → Macros**; they are saved in `macros.json` (see [`macros.example.json`](macros.example.json)). A macro has triggers (`manual`, `on_join`, `on_health_below`, `interval`, `on_chat_match`), conditions (`health_below`, `hunger_below`, `has_item`, `module_on`, `module_off`, `within_radius`), and steps (`toggle`, `enable`, `disable`, `cmd`, `chat`, `wait`, `repeat`, `if`).

### Recorder (`recorder`)

Turn on **Recorder** (Modules → Other) and play normally. Each session writes one file to `%APPDATA%\mcproxy\recordings\<date>_<time>.jsonl` (the chat line says where). It records:

- **What you did:** inputs that act on the world (glide, jump, use, block actions, item requests), attacks and other transactions, container closes, equipment changes.
- **What the server answered:** each movement correction (the snap-back you feel as lag) with your last 8 inputs before it, teleports, knockback, hurt and death events, containers opened and closed, item request results, and your health, food and absorption.

Chunks, mob movement and plain walking are left out and a background thread does the writing, so it does not slow the game; a file stops growing at 64 MB. It only listens: nothing is sent to the server. Files are for studying what a Realm allows and where lag comes from (see `docs/rd/packet-experiments-2026-12-18.md`).

### Void rescue (`voidrescue`)

Turn on **VoidRescue** (Modules → Movement) and keep an elytra on and firework rockets anywhere in your inventory. When you fall with nothing solid below you, it opens the elytra, takes the rockets in hand (moving a stack to the hotbar if needed), looks up and fires rockets until your feet reach **Climb to Y** (`safe_y`, default 100). Then it hands control back while you glide: steer to land.

- **Rejoining mid-air:** for **After join** seconds (`join_window`, default 20) after you join or switch it on, any fall over the void triggers it. This covers quitting while falling into the void.
- **Any other time:** it triggers once you fall within **Void margin** (`margin`, default 24) blocks above the world floor (Y 0 in the End and Nether, Y -64 in the Overworld). Falls onto known ground are ignored.
- **Rescue me now** in its settings starts a rescue right away; **Stop rescue** ends one. Both can have a key. **Max rockets** (`max_rockets`, default 16) caps one rescue.
- It uses only real inputs (the glide flag and normal rocket use), which server-side movement accepts: on a local 1.26.71 server it climbed about 180 blocks in 6 seconds on 6 rockets (`go run ./cmd/elytrabench -mode rescue`). If you rejoin while already gliding, it skips opening the elytra, because that would close it. Not yet tried on a Realm.

### Elytra (`elytra`)

Turn on **Elytra** (Modules → Movement). While you fly yourself it never changes where you look: a Realm re-simulates your movement from your inputs, so a changed look makes the server fly you somewhere your screen did not predict, and its corrections make the game stutter. `/api/live` counts those corrections (`corrections`); a fast-rising count is that stutter. Its settings, grouped the same way in the settings sheet:

- **Flying for you:** **Stay above Y** (`fly_above`, default 100) is how low flights to a place may dip; land ahead always counts too.
- **While you fly yourself:** the actionbar shows speed, height, where your nose points (green at 0-6° down, the angle that glides furthest: about 10 blocks forward per block down at roughly 30 blocks/s), rockets left and elytra durability (`hud`). **Warn before walls and hard landings** (`warn`) puts a red warning and a sound up when your path hits a wall within a second at speed, or the ground while you sink fast; a shallow touchdown says nothing. **Open the elytra when you fall** (`open_on_fall`, off, after **After falling**, `fall_blocks`, default 8) asks once per fall, and not at all once you pressed jump yourself, because a second open closes the glide.
- **Elytra swap:** **Wear a chestplate when not flying** (`swap_chest`) keeps your best chestplate on until you fly. To take off, hold firework rockets and jump: the elytra goes on as you jump, so pressing jump again in the air opens it as usual. Without rockets in hand, plain jumps keep the chestplate on; pressing jump in the air while falling (off a cliff, say) puts the elytra on and opens it once the server has the swap, and a fall of **After falling** blocks puts it on too. One second after you land, the chestplate goes back on. Letting it fly puts the elytra on by itself. **Swap in a spare elytra** (`spare`) changes a nearly broken elytra (under 10 uses left) for a fresher one from your inventory. AutoArmor never takes an elytra off while you are gliding.

**Let it fly** (**Jobs → Elytra flight**, or a key): **Fly where I look** flies until you press it again: look up to climb, down to sink. **Fly there**, also on the Map, flies to a place and lands. **Land here** comes down on dry, level ground near you, and **Stop** hands the glide back to you.

- **Rockets:** one, to get up from the ground, or none at all (see the tower below). After that none, for any distance: it dives and pulls up in the angles where the game gives back more height than the dive cost, at 20-30 blocks/s. If you start from about 40 blocks up (already gliding) it needs none at all. With rockets left it uses one to climb over mountains; without, it gains height over the lowest land around first.
- **No rocket: a tower.** Standing on the ground without rockets, it pillars up on stone, cobblestone, dirt or netherrack from your inventory to 48 blocks above the highest land ahead, jumps off and flies on. On flat land that is 48 blocks and about half a minute. It says so in chat first, and **Stop** ends it; start again on the same spot to go on. The tower stays behind. If you ask for it in the middle of a jump or a short fall, it starts the tower once you have landed.
- **Mountains and cliffs:** it takes off away from walls, turns before land it can't clear, and lands on level ground away from cliffs, usually within 10 blocks of the destination. In simulation, 2,000 flights of 1,500 blocks over hills, steep mountains, peaks and cliffs all arrived unhurt, half of them without a rocket.
- **How long:** as long as the elytra lasts, one use a second: about 7 minutes, about 28 with Unbreaking III, and longer with spares in your inventory. When it is nearly worn out and there is no spare, it lands by itself.
- **Nothing to correct:** the proxy flies on the server's own formulas instead of changing your input (`docs/rd/elytra-flight.md`). In local tests a whole flight had 0 or 1 server corrections in the air. You can look around while it flies.
- **Over the void:** if there is no ground at the destination, it says so and goes on where you look.
- It does not fly in the Nether, under a roof or with Slow Falling, and it gives way to VoidRescue and other jobs that move you.

### Covered Ancient Debris mining (`autotunnel`)

Press **Mine Ancient Debris** in **Jobs → Tunnel** (Start for the Diamond Miner in the Nether starts this too; **Dig tunnel** is the plain straight tunnel). Start inside a covered 1×2 tunnel, ideally near Y 15 (it warns outside Y 8–22), with a diamond or netherite pickaxe and netherrack or cobblestone on the hotbar.

- **Debris targets:** every Ancient Debris in the loaded chunks within 64 blocks, in any direction and at any height, is a target. A route search (in the background, so the game never freezes) finds the cheapest safe way to the nearest ones and digs a covered path to it that steps up and down as needed, so debris far below or above is reached too. It looks again every 2 s, plans again at the next step when a nearer debris shows up, and mines debris it passes on the way. Debris it cannot reach right now is retried after 30 s. Debris up to 5 blocks over its head is dug out from below. With none in range it tunnels the way you faced at start (no direction to pick). **Blocks** limits how far ahead it may go.
- **Pickup:** after every break it waits for the server to confirm it, then walks onto the drop (one block down into a hole, which it fills back afterwards, or one block up), and does not move on until the debris is in the inventory. If it is not picked up within 1.5 s it circles around the spot. If it stays on the ground for 10 s it stops rather than leave it.
- **Tunnel only:** every step needs solid floor, ceiling and walls, so it never opens into caves or open ground. It never stands on soul sand (it slows the walk).
- **Quartz for Mending:** if the held pickaxe has Mending and is damaged, it also breaks quartz ore in the walls and ceiling around it. The XP repairs the pickaxe (one ore gives back 4-10 durability); the quartz itself counts as junk.
- **Lava:** no lava within 5 blocks above the head (never right under a lava pool), and a step with more than 6 lava blocks within 4 blocks is avoided. Debris with lava above it, flowing lava beside it, or more than 3 lava blocks around it is skipped with a chat note. Up to 3 still lava blocks right beside a debris are first blocked with netherrack, placed by clicking the block next to the lava so the lava is never opened; it never breaks a block that touches lava.
- **Full inventory:** with one free slot left it throws away netherrack, blackstone, basalt, soul soil/sand, gravel and quartz behind it (keeping one hotbar stack for blocking lava), and stops when only keepers are left. **Drop junk now** does the same at once, by hand.
- **Quit When Stopped** (`quit_on_stop`): for unattended runs, any stop (inventory full, lava, no safe way on, mob, low health) leaves the game instead of standing still.
- **Unattended run with shutdown:** `.\scripts\debris-watch.ps1` waits until you press Mine Ancient Debris, then keeps it going: it restarts it after small stops (agy judges each stop), rejoins the Realm if the game drops, and when the pickaxe gets low it waits for the walk home, stops the proxy and shuts the PC down. Any serious stop (low health, mob, death, 6 restarts in 30 min) also shuts down. `-NoShutdown` only stops the proxy. Log: `logs\debris-watch.log`.
- **Way out:** the tunnel path is saved to `%APPDATA%\mcproxy\autotunnel_trail_<world>.json` every 16 steps and on every stop, so it survives quitting, a proxy restart or a crash. Stand anywhere in that tunnel and press **Walk home** to walk back to its start, up and down its steps; it digs out only a block that fell into the way (never next to lava or water), fills a hole in the floor with a block from your hotbar, and stops at anything else. Low food does not stop it, low health does.
- **Pickaxe Reserve** (`pick_reserve`, default 30): when the pickaxe wears down to it, a debris run stops mining and walks home through its own tunnel by itself, spending the reserve only on blocks in the way (never below 2 durability); with **Quit When Stopped** it leaves the game once home. Starting a new run inside the saved tunnel continues it; starting elsewhere begins a new one.

**3×3 enclosed Nether tunneling:** press **Dig 3×3 tunnel** in **Jobs → Tunnel** to carve and enclose a 3×3 corridor or staircase (cardinals or 45° diagonals `ne`/`nw`/`se`/`sw` and `facing8`).
- **Open space & lava:** clears lava inside or bordering the 3×3 profile, breaks vine/fungus obstructions on the shell, and chains floor, walls, and ceiling fast across open caves or lava lakes using your filler block (up to `bore_reach` blocks ahead, `place_per_tick` blocks/tick; choose the block under **Fill with**, or toggle `dig_interior`, `build_floor`, `build_walls`, `build_ceiling`, `clear_lava`, and `slope` (`flat`, `up`, `down`) individually).
- **Walk mode & pace:** `walk_mode` chooses `auto` (proxy walks for you at `pace`: `walk`, `sprint`, or `sprint_jump`) or `manual` (you walk/sprint yourself—pair with direction `follow` to build the 3×3 tunnel wherever you go).

### Autonomous Diamond Miner (`diamondminer`)

`diamondminer` (transient — never auto-enabled on join) pairs a deterministic dig-aware A* planner (`internal/miner`) with server-authoritative breaking, Fortune/Efficiency pickaxe selection, lava/water/gravel safety guards, and MuMu forward-hold steering. Start, stop, set home and change every setting in **Jobs → Diamond Miner**. **Steering tests** there checks that it can turn and walk you.

- **Free look:** in packet movement (default) the proxy walks and digs for you, so you can look around while it mines. **Look At Mining (Camera)** (`lookAtMining`, off by default) turns your camera toward the block being mined instead.
- **Lava near diamonds:** **Plug Lava Near Diamonds** (`plugLava`, on by default, packet movement only) mines an ore with up to 3 still lava blocks around it: the lava right beside it is first filled with a stone-type block from your inventory (pulled into the hotbar if needed), placed by clicking the block next to the lava so the lava is never opened. Ores with lava above or under them, flowing lava beside them, more lava, or no block to place are skipped as before; if the server refuses the block, that ore is skipped with a chat note.
- **Stone junk:** a full stack (64) of stone, deepslate, tuff, cobblestone, gravel and similar blocks is thrown behind you straight away (at most once per 5 s), keeping one stack of filler blocks for lava and sealing. Other junk is still thrown only when 3 or fewer slots are free.

**Area mining** (**Jobs → Area Mine**): press **Tap 2 corners**, then tap (don't hold) two opposite corner blocks; or use **Corner 1 here** and **Corner 2 here**, type the corners, pick them on the map, or take **This chunk** as deep as you like. Then pick a mining method:
- `top` (**Top → Bottom**, default): clears the highest two layers left, stepping down layer by layer so it never undermines itself or strands overhead blocks.
- `side` (**Side → Side**): sweeps vertical 2-wide slices across the box's longer horizontal axis starting from the side nearest you, top-down inside each slice.
- `nearest` (**Nearest First**): always targets the closest reachable breakable block inside the box.
- `bottom` (**Bottom → Top**): clears the lowest two layers first to carve a flat floor, then reaches upward.
- `perimeter` (**Outside → In**): clears the outer walls ring-by-ring inward, top-down.

`side`, `bottom` and `perimeter` work through a tall box 4 layers at a time from the top, so little is left floating out of reach. For what still hangs too high (tree tops, roofs), Area Mine builds a pillar of your stone or dirt under itself, mines what it reaches and digs the pillar away again on the way down. If it ends up standing on a leftover high above the floor, it hangs blocks under itself and digs its way down, so it never falls more than 3 blocks. This needs **Movement: packets**, **Fill floor** on and filler blocks in the hotbar.

It mines up to 100,000 cells using the same pathfinding, safety, tool, food and danger handling as diamond mining, and needs any pickaxe. It leaves, and reports when done, blocks next to lava or water, under gravel or sand, containers and player builds (glass, wool, beds, doors…), and cells in unloaded chunks. Mined blocks drop where they break; the miner only picks up what it walks over. **Stop** pauses without losing your box; **Clear** forgets it.

## Builder

Plan a shape, a copy or a change in the game and let AutoBuild build it. Open **Builder** in World Launcher (first under **Building** in Jobs) while connected, and work from top to bottom:

1. **Tool.** A shape (line, wall, floor, box, circle, cylinder, sphere, dome, pyramid, stairs, roof), or **Extend**, **Copy**, **Paste**, **Replace** or **Level**.
2. **Points.** Tap a block in the game for the first corner and another for the second, or press **Where I look** or **My feet**. **Type coordinates** takes exact places. Extend and Paste need one point.
3. **Changes.** Only what the tool can use: the blocks (the one in your hand, a mix with a share each, or one above the other from bottom to top), full or hollow, height, and **Break what is in the way**. Turn, mirror, copies around the middle, repeat and nudge are under **Turn, copy, move**, which says when something in it is changed.
4. **Plan.** Size, how many blocks, what you carry and what is missing, and warnings. The plan is also drawn in the game.
5. **Build.** Choose **Place as I walk** or **Walk for me** and press **Build**. **Undo** and **Redo** name the build they take back or bring back. When something would be lost, press the same button again to go on. **Save to library** (folded below) keeps the plan under a name, to build again from AutoBuild.

A running build is shown at the top with **Stop** and a link to AutoBuild, where it can be resumed. You can put the Builder's actions on keys or in macros under **Builder**.

## Survival AutoBuild

Open **AutoBuild** in World Launcher. Import a `.mcstructure` file, or a Java `.litematic`, `.schem` (versions 2 and 3) or structure `.nbt` file (converted on import; chest contents, sign text, entities and banner or bed colours are not kept), and review its materials and layers. Connect a Survival player through the proxy, then place the hologram under **Place & orient**: **Here** and **5 blocks ahead** use your position, **Pick on map** and the X/Y/Z fields take any other spot. Choose a mode and press **Start build**. To build part of a structure, use **Build preview layer** or enter a region in rotated local coordinates.

| Mode | Behavior |
| --- | --- |
| Guide me | Displays the in-game hologram and checks the player's work against the blueprint. |
| Easy place | Places reachable blocks using supplied inventory while the player moves. |
| Full auto | Walks to the blocks by itself, with MuMu's keys or, when those do not move you, by packets. Climbs to high parts on temporary supports. Can take blocks from chests and gather in an area. |
| Autonomous | Full auto, and it also fetches, gathers, smelts and crafts supplies. |

**Supplies** (Full auto and Autonomous) says where the blocks come from:

- **What I carry:** your inventory, then the shulker boxes in it. AutoBuild puts a box down, takes what the next layers need, and picks it up again, so a build may need far more than one inventory holds.
- **What I carry, and chests:** also up to 64 chests, barrels and placed shulker boxes. **Use chests near me** lists those within 16 blocks. Shulker boxes inside a chest are used too: AutoBuild puts one down next to it, takes what it needs, and puts the box back in the same chest. **Put unused blocks back at the end** returns what was left over, and **Surplus to store** names blocks it may put into the chests when your inventory is full.
- **Gather in an area** and **Everything** add digging, smelting and crafting.

The material list counts what is in the shulker boxes you carry too. The note under **Temporary support** says how many support blocks you have.

Gathering covers common directly harvested materials such as logs, dirt, sand, cobblestone, and netherrack. Mark the gathering area in world coordinates. The terrain controls authorize breaking conflicting blocks or clearing only the selected cells marked as air. Containers and hazards remain protected. AutoBuild logs temporary supports before placing them and checks the live blocks before removing them.

**Temporary support** (under **Mode**) is dirt, cobblestone or netherrack that you carry. AutoBuild puts it next to blocks that have nothing to hold on to (upside-down stairs, top slabs, logs on their side), and in **Full auto** it stands on a pillar of it to reach walls and roofs, then takes the pillar away on the way down. With it off, those parts are left out. If a build stops half way, **Remove scaffolding** takes the rest away. A block that must face up or down (barrel, dispenser, piston, observer) only turns that way when you stand above or below it, so AutoBuild climbs for the first kind and asks you for the second. If a part is on a platform or cliff, it climbs up there once and walks to the rest. It walks on what it has built, so wide roofs and high floors work too, also those of slabs, stairs and carpet. For blocks it cannot reach otherwise, a **Reach** of 6 goes to 7 by itself.

**Water on the site:** in **Full auto**, AutoBuild gets past water that keeps it from the next blocks. With **Allow breaking conflicting blocks inside the build area** or **Clear terrain from cells marked as air** on, it closes the water sources inside the build area. All other water it crosses on temporary supports, takes them back at the end and leaves the water as it was. It never closes a pond or a river. If you stand in water, it closes the source or walks you out, as long as **Continue when conditions are safe** is on. When all supports are in use, it takes them back and lays them where they are needed next. Should it ever leave some behind, the job log says how many and where to stand for **Remove scaffolding**.

**Blocks made in steps:** double slabs, candles, petals and snow layers take several items. Candle cakes need a cake and a candle of that colour, and powder snow one bucket of it per block. Doors, gates, levers and repeaters are clicked into the planned position. Farmland and paths need a hoe or a shovel in your inventory. Files made on Java are read too: their block names are translated. What the game sets by itself, such as corners, connections and redstone power, is not counted as wrong.

**AirPlace module:** hold a block and punch/tap air (or right-click air) to place it in mid-air, `Distance` blocks along your look. `Trigger` picks `both` (default), `swing` or `use`; the game often sends nothing for right-clicking air with a block, so `swing` is the reliable one.

**Air place** (settings checkbox) lets AutoBuild place blocks that have nothing next to them by clicking the empty cell itself, the same packet as the AirPlace module. With **Easy place** you fly or walk past the build and every block in reach is placed, floating ones included. Torches, ladders, buttons, carpets, rails, doors, beds, flowers, sand, gravel, concrete powder, top slabs, upside-down stairs and logs on their side still need a real neighbour. Whether a server accepts air placement is up to the server; if it refuses, those cells use up their attempts and are reported like any other failed placement.

**Fast placement** is the default for new jobs: air place on, **Reach** 6 blocks (up to 7), **Blocks per Batch** 32, and **Require Line of Sight** off, so blocks behind walls are placed too. Vanilla BDS, and so Realms, accepts all of these (measured with `cmd/placebench`). The builder sends each batch with the stack count the server will expect, keeps enough batches in flight to cover the measured round trip, and moves to the next hotbar stack of the same block without waiting. For an elytra fly-by, use **Easy place** (Full auto waits for solid footing) and set the interval to 1 tick. Keep the blocks in the hotbar. In tests on local BDS, one glide past a 256-block wall placed 204–243 of its blocks, both with no lag and with 150–200 ms of Realm-like lag added, and 92–100% of the cells within 5 blocks of the flight. After the server corrects your position, the builder also keeps each click within reach of where the server has you, because one refused click spoils the counts of the clicks behind it. Mobs and the feet cell are not checked while airborne; night, health and hunger limits still are.

For crafting and smelting, choose **Autonomous** and set Supply to **Autonomous supplies**. Small recipes can use the inventory grid. Set a crafting table position for recipes that need a larger grid. The builder uses supported recipes advertised by the server and preserves ingredients required for the build. Configure an empty furnace for supported materials and supply coal or charcoal. The furnace and crafting table positions use world coordinates in the job's dimension.

**Fill with water and lava** (under Terrain and materials, off at first) pours still water and lava from buckets, and has waterlogged blocks stand in water. Every pool needs a floor and sides that hold the water in (slabs, stairs, fences and glass do), or it waits and the status says why. Where the structure has flowing water, such as a waterfall, the source is poured last and the water runs down by itself. Three water buckets are enough for almost any pool: water three blocks long refills itself, so empty buckets are filled from it again. A shaft one block wide takes a bucket per block, and so does lava. Nothing is poured where you stand, and no water in the Nether. A waterlogged block whose water would run out is built dry, and so are waterlogged doors and beds. Those, flowing water and lava, entities, block entity data and unreproduced states appear in verification. To approve a full-block substitution, enter the source and replacement IDs in the form, for example `minecraft:stone=minecraft:cobblestone`.

Press **Stop** to release movement and stop new actions; **Resume build** goes on from there, and **Apply settings** appears when a stopped build has settings it does not use yet. An interaction accepted by the server may still finish. A build that has to wait names the next block, where it goes and what it needs. **Full auto** and **Autonomous** pause when they cannot get to the next spot. Reconnection reloads the player's saved job for the target and verifies loaded blocks. Automatic resumption is opt-in. For unloaded blocks, move closer and verify again before downloading a report.

The library and jobs live under `%AppData%\mcproxy\autobuild`. Some enclosed work needs you to stand in the right place. Complex recipes with unsupported ingredient tags or multiple outputs, dynamic redstone behavior, and block entity contents can require manual work. Defense is optional. It uses a suitable hotbar sword on visible nearby mobs if the builder cannot retreat, and leaves creepers and players alone.

The live test uses a disposable official Bedrock server with NetherNet on loopback, a flat Survival world, member permissions and cheats disabled. It mines dirt, picks it up and places one block in that fixture.

```powershell
$env:MC_AUTOBUILD_BDS = '127.0.0.1:24932'
go test -tags bedrockintegration ./internal/proxy -run '^TestAutoBuildBedrockSurvival$' -count=1 -v
```

For the smelting and crafting integration test, point `MC_AUTOBUILD_CRAFT_BDS` at a fresh flat Survival server and use its console for the fixture setup printed by the test. The test player remains a Survival member and obtains the outputs through AutoBuild's regular transactions.

```powershell
$env:MC_AUTOBUILD_CRAFT_BDS = '127.0.0.1:24942'
go test -tags bedrockintegration ./internal/proxy -run '^TestAutoBuildBedrockMaterials$' -count=1 -v
```

## Data Directory Layout

All persisted runtime data resolves under a single app data directory (`os.UserConfigDir() + "/mcproxy"` — `%AppData%\mcproxy\` on Windows):

```text
<appDir>/
├── hacks.json                   # Live hack module enabled states and settings
├── presets.json                 # Named hack presets (Modules → Presets)
├── friends.json                 # Shared friend list (used by combat, render, social, chat)
├── profiles.json                # Per-world X-ray, Daylight, Weather, Coordinates and HUD
├── automine_<target>.json       # Auto Mine: blocks and block types you chose, per world
├── waypoints.json               # Per-target, per-dimension waypoints
├── chestindex_<target>.json     # Per-target opened container index (Map → Find an item)
├── map/<target>/                # Persisted explored map PNG tiles (dim_tx_tz.png)
├── social_seen.json             # Persisted player last-seen history (/api/players)
├── social_mutes.json            # Client-side muted players
├── logs/chat/YYYY-MM-DD.log     # Daily rotating chat/system logs (10 MiB/day cap)
├── macros.json                  # User automation macros (Jobs → Macros)
├── history.json                 # Finished job runs (Jobs → Recent runs)
├── backup-undo.json             # What a restored backup replaced, for its Undo
├── autobuild/                   # Imported structures and persisted Survival jobs
└── nethernet.pem                # Local NetherNet listener identity key
```

## Where to find each control

There are no typed commands: everything is a button, a switch or a form in the World Launcher, and most of it can have a key. Anything typed in the game chat goes to the server as normal chat, also when it starts with a dot. Replies and messages from the proxy still appear in the game chat as `[proxy]` lines, only for you.

| I want to | Where |
| --- | --- |
| Do something with one key, or with a double sneak | **System → Keys**, then pick the action |
| Find any view, job, module or action | **Find anything** at the top, or `Ctrl+K` |
| Do several things in a row | **Jobs → Macros** |
| Stop everything, or drop the connection | **Panic** and **Cut** in the bottom corners |
| Move my setup to another PC, or keep a copy | **System → Settings → Backup** (never holds your sign-in) |
| Do something when a job ends | **Jobs → Macros**, "When a job ends" |
| See where mobs can spawn | **Modules → Dark Spots** |
| Make the game look clearer | **Modules → Game Look** |
| Know what I own, and where | **Map → Everything you own** |
| Read or search old chat | **System → Chat → Past chat** |
| Give a preset to someone else | **Modules → Presets**, the export button on it |
| Add a server or Realm | **System → Settings → Servers and Realms** |
| Mine blocks I choose | **Jobs → Auto Mine** |
| Sort my inventory or my storage, put things away, fetch my kit | **Jobs → Organizer** |
| See where a throw or shot lands | **Modules → Trajectory** |
| Dig a vein or a short 1×2 tunnel, rescue me from the void | the gear of **VeinMiner** or **VoidRescue** in **Modules** |
| Save or load what is switched on | **Modules → Presets** |
| Walk or fly somewhere, save a place, search chests | **Map** |
| Mute a player, add a friend, see who is online | **System → Chat** |
| Open a menu inside the game | give **Main menu in the game** or **Modules menu in the game** a key |

## Troubleshooting

- **Realm join fails:** Click the connection status at the top left of the launcher to check the Windows proxy, MuMu device, TCP signaling, UDP gameplay, Microsoft sign-in, and Realm connection. The time below the list shows when MuMu was last checked. A Realm join verifies the upstream connection.
- **Windows Firewall admin prompt keeps appearing:** Run `.\scripts\firewall-setup.ps1` once and always rebuild via `.\build.ps1` so the binary stays at `proxy.exe`. Keep `listen_addr` on `127.0.0.1`.
- **MuMu relay dies after emulator reboot:** Android kills `/data/local/tmp/mumu-relay` and drops `adb reverse` when MuMu restarts. Click **Reconnect MuMu** in the connection popover (or just **Play**) in the World Launcher at `http://127.0.0.1:8787/`, or re-run the `adb` commands above.
- **Can't reconnect after restarting the proxy:** Cold-restart Minecraft inside MuMu (force-stop and reopen) whenever `proxy.exe` restarts so the client resets its NetherNet session cleanly.
- **"another proxy instance is already running":** Stop the existing instance with `.\scripts\stop.ps1` or rebuild with `.\build.ps1 -Restart`.
