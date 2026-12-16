# Custom Minecraft Bedrock Proxy — Implementation Plan

## World Launcher

Run `go run ./cmd/proxy -launcher 127.0.0.1:8787` and open `http://127.0.0.1:8787/` on this PC. The launcher uses the Microsoft account already signed into the proxy. Choose Play in MuMu on a Realm and follow Minecraft's Continue or Proceed prompts. It restores the MuMu bridge when the emulator is running.

Local worlds in MuMu's shared Minecraft folders appear in the launcher. For application-private saves, select Open Minecraft and then Play → Worlds in the game. A Realm selection affects new joins and resets to the configured Realm when the proxy restarts.

## In-game World Mods

After joining through the proxy, send `.mods` in chat and close chat to open **World Mods**. Tap X-ray or Coordinates to toggle it for your connection. Choose **Coordinates · Use world default** to restore the Realm's coordinate setting on your screen. You can also toggle X-ray directly with `.xray`.

X-ray is frames only (glass X-ray was removed 2026-11-22). `.xray` / `.xray outline` turns it on instantly with no reconnect and normal textures: every nearby ore and chest gets a coloured frame that shows through walls (nearest 256 blocks). `.xray storage` frames only chests, barrels and shulkers. `.xray glass` now just says it was removed.

## Hacks (Hydrogen client)

The hack modules run inside the proxy, so nothing on the phone or emulator changes. Chat commands:

- `.gui`: opens the ClickGUI after you close chat.
- `.hacks`: lists modules and their state.
- `.t <id>`: toggles a module.
- `.<id> <setting> <value>` or `.set <id> <setting> <value>`: changes a setting.
- `.info <id>`: shows a module's settings.
- `.panic`: turns everything off.

State is saved in `%APPDATA%\mcproxy\hacks.json` (your user config folder).

| Category | Modules |
|---|---|
| Combat | killaura, triggerbot, velocity, autototem, autoweapon, autopotion |
| Movement | autosprint, fly, safewalk |
| Render | esp, tracers, nametags, fullbright, freecam, antiblind, dangeralert, breadcrumbs |
| Player | autorespawn, autoeat, antiafk, nofall, autoarmor, autofish, autoleave, durability, replenish, cheststealer |
| World | fastmine, autotool, autofarm, veinminer (`.vein`, `.tunnel <n>`), autotorch, treechop (natural trees only: needs natural leaves, dirt/grass base, no planks/stripped logs nearby; `.chop stop`) |
| Other | radar, chestindex (`.find <item>`) |

Limits:

- Realms use server-authoritative movement, so fly, nofall and velocity are experimental and can rubber-band you.
- ESP frames show through walls by default. Use `.esp walls off` to keep only the 3D boxes.
- Freecam (`.t freecam`) puts your camera in spectator while the server sees you standing still; turning it off snaps you back. It always starts off when you join.
- Fast Mine (`.t fastmine`, slider `.fastmine level 1-10`) gives client-side Haste, +20% dig speed per level. The server times breaks itself, so if blocks pop back, lower the level.
- The website (http://127.0.0.1:8787, All modules → Hacks) has a Turn on/off button and sliders, checkboxes or dropdowns for every hack setting while you are in game. Changes apply instantly and are saved like chat commands.
- Killaura, ESP, Tracers and Nametags pick targets with three independent checkboxes: `players`, `hostile`, `passive` (any combination works). Killaura defaults to hostile mobs only; `.killaura players true` adds players. The website Control panel has a switch for every hack, its settings under "Settings", and quick buttons for X-ray, HUD and Panic.
- Verified live: x-ray, esp, tracers, nametags, fullbright, radar and the GUI.
- AutoWeapon swaps to your best hotbar weapon before your own hits and before Killaura/TriggerBot hits (`.autoweapon switchback true` swaps back). AutoArmor equips better armour from your inventory. AutoFish recasts when a fish bites. AutoLeave disconnects you at low health. AntiBlind removes blindness, darkness and nausea.
- Auto-reconnect (on by default; `-autoreconnect=false` turns it off): if the Realm drops you, the proxy sends you straight back in (at most 3 times per 2 minutes).
- Killaura, triggerbot, fly, nofall, autototem, autoeat, autoweapon, autoarmor, autofish, autoleave, antiblind and auto-reconnect are covered by unit tests only.

## Hack roadmap (planned and BUILT 2026-11-22; unit-tested, not yet verified live)

Ranked by survival value ÷ (effort × Realm risk). Each module gets a `mod_*.go` with behavioural tests, website controls come for free from its settings.

**Phase A — safe, no new groundwork (S each)**
1. Waypoint beacons: existing `.wp` waypoints and the `.death` point now show as through-wall labels (name + distance, clamped to 64 blocks away). `.wp beacons on|off`.
2. Danger alert: creeper/player/warden within N blocks → actionbar line (SetTitle) + PlaySound. Settings: radius, which types.
3. ItemESP: `items` checkbox on ESP (dropped items are already tracked as entities; targetFilter currently excludes them).
4. Durability guard: when the held tool or worn armour drops below N% durability, warn and swap the tool out (MobEquipment). Damage is read from inventory NBT.
5. AutoReplenish: when a hotbar stack drops below N, refill it from the inventory (ItemStackRequest, same path AutoTotem uses).
6. Breadcrumbs: sample your position every few blocks, draw the trail back (PrimitiveShape lines). Toggle and clear.

**Phase B — groundwork: block lookup (M)**
The hack World only knows entities and inventory. Expose the X-ray chunk cache as `w.BlockAt(x,y,z) string` (block name, "" if not loaded). Unlocks:
7. AutoTool: on StartBreak in PlayerAuthInput, read the block, equip the best pickaxe/axe/shovel/shears/hoe from the hotbar. Pairs with Fast Mine.
8. Search: `.xray search <block>` frames any block type (reuses the X-ray frame pipeline with a custom filter).
9. SafeWalk: zero forward movement in PlayerAuthInput when the next block below is air/lava. Medium risk: may stutter.

**Phase C — inventory automation (M)**
10. ChestStealer: on ContainerOpen, move everything (or a filter) into the inventory with batched ItemStackRequests.
11. Chest index: remember the contents of every chest you open; `.find <item>` says which chest and draws a frame on it.
12. AutoPotion: at low health, switch to a healing/regen potion and drink or throw it.

**Phase D — world actions (M, medium risk)**
13. AutoFarm: harvest mature crops and replant within reach (break + UseItem), honouring break time.
14. Vein miner / Tunneller: queue block breaks at real break speed.
15. Auto-torch: place a torch on the floor every N blocks in caves.

**Not worth it on a Realm:** Reach, Blink, Speed, Step/Spider, Jesus, Scaffold, Criticals (server corrects movement/reach, rubber-banding or kicks); LightOverlay (Bedrock chunks carry no light data); Zoom (client rendering, no packet for it); villager auto-trade (fragile).

**Dupe tooling (built):** `.cut <ms>` abruptly drops the Realm link N ms after your last inventory action (like a crashed client, no clean close), and `.dropcut` drops the held stack and cuts in the same tick. For the crafting-grid rollback lead.

## Running the Realm proxy in MuMu

The current Realm configuration listens on Windows loopback `127.0.0.1:19135`. The Minecraft Servers entry uses `127.0.0.1` and port `19135`. Start `go run ./cmd/proxy` in this directory. The first join may ask you to trust the local proxy. Its NetherNet identity is saved under your user configuration directory.

After restarting MuMu, restore TCP signaling and the UDP gameplay relay. Run these in PowerShell with the emulator open. If the relay is still running, it can keep forwarding traffic while the Windows proxy restarts.

```powershell
adb connect 127.0.0.1:16416
adb -s 127.0.0.1:16416 reverse tcp:19135 tcp:19135
adb -s 127.0.0.1:16416 push mumu-relay /data/local/tmp/mumu-relay
adb -s 127.0.0.1:16416 shell 'chmod 755 /data/local/tmp/mumu-relay'
adb -s 127.0.0.1:16416 shell 'setsid nohup /data/local/tmp/mumu-relay -listen 127.0.0.1:19135 -to 10.0.2.2:19135 >> /data/local/tmp/mumu-relay.log 2>&1 < /dev/null &'
```

To rebuild the relay, run this from a separate PowerShell window.

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
go build -o mumu-relay ./cmd/mumu-relay
```

Once connected, type `.xray` in chat to enable it. Type `.xray` again to restore the regular view. Realm targets default to the NetherNet listener. Direct server targets keep the legacy RakNet default and can set `"listen_transport": "nethernet"` for newer Minecraft clients.

## 1. Overview & Target Environment

Build a lightweight, modular local proxy for **Minecraft Bedrock Edition** starting with a minimal passthrough relay and iterating into a local command system, QoL utility modules, and an optional local dashboard.

- **Minecraft Client:** Minecraft Bedrock Edition **`1.26.66.1`** (`com.mojang.minecraftpe`, Android)
- **Network Protocol:** **`2225`** (`1.26.60` protocol branch)
- **Emulator Environment:** MuMu Player (Android `15`, model `SM-S938U`)
  - ADB target: `127.0.0.1:16416`
  - Emulator guest IP: `10.0.2.15` (`wlan0`)
  - Windows host gateway from MuMu: **`10.0.2.2`**
- **Host PC Toolchain (Windows):**
  - `node` (`v26.7.0`), `npm`, `git`, `python` installed
  - `go` installed via `winget install GoLang.Go` (Option A selected)

> **Audit 2026-11-21 (verified, not assumed):**
> - `adb` → MuMu reports `versionName=1.26.66.1`, Android 15. ✅
> - `gophertunnel` latest = **`v1.63.0`** (2026-10-27): `CurrentProtocol = 2225`, `CurrentVersion = "1.26.60"`, `go 1.25`. ✅
> - UDP from MuMu guest → `10.0.2.2:19132` reaches the host and replies get back. The host sees the source as **`127.0.0.1`** (MuMu NATs to loopback), so the proxy can listen on `127.0.0.1` only and Windows Firewall never gets involved. ✅
> - gophertunnel's own `main.go` is a working reference proxy for exactly Phase 1. ✅
> - Fixes applied below: Realms moved out of Phase 1 (NetherNet transport), position tracking uses `PlayerAuthInput` not `MovePlayer`, `.ping` uses upstream RakNet latency, LAN discovery dropped, time override must drop server `SetTime`, X-ray pack example removed (contradicted scope).

---

## 2. Architecture

The Windows proxy uses TCP for NetherNet signaling and UDP for WebRTC gameplay on the same loopback port. MuMu forwards the TCP port with ADB reverse and the UDP port with `mumu-relay`. The proxy uses the Realm's JSON-RPC signaling for its separate upstream connection. The direct server target continues to use RakNet upstream.

- **Later Android Packaging (Optional):** If you eventually want the proxy running directly inside MuMu Player without a Windows process, Option A (Go) can cross-compile cleanly via `GOOS=android GOARCH=amd64`.

---

## 3. Tech Stack Options (Choose Before Phase 1)

| Criteria | Option A: **Go + `gophertunnel`** (Recommended) | Option B: **Node.js + `bedrock-protocol`** (Fastest Start) |
| --- | --- | --- |
| **Libraries** | `Sandertv/gophertunnel` (`CurrentVersion = "1.26.60"`, `CurrentProtocol = 2225`) + `df-mc/go-nethernet` | `PrismarineJS/bedrock-protocol` (`v3.61.0`, `1.26.60` support) + `prismarine-realms` |
| **Local Setup** | Requires one-time `winget install GoLang.Go` | Zero install (`node v26.7.0` & `npm` already installed) |
| **Strengths** | Single static binary, strongly typed packets, native NetherNet/LAN signaling, clean concurrency, easy Android cross-compile | Built-in `Relay` class, very fast MVP prototyping in JS/TS |
| **Caveats** | Needs Go SDK installed first | `raknet-native` native bindings can be finicky on Node `v26.7.0` (may require `jsp-raknet` JS fallback) |

---

## 4. Proposed Project Structure

Starting minimal in `D:\Documents\Projects\minecraft\`:

### Option A Layout (Go)

```text
minecraft/
├── PLAN.md
├── go.mod
├── config.example.json
├── cmd/
│   └── proxy/
│       └── main.go              # Entrypoint: load config, init auth, start relay
└── internal/
    ├── config/
    │   ├── config.go            # Config schema, validation, defaults
    │   └── config_test.go
    ├── auth/
    │   ├── token.go             # MS OAuth2 device-code flow + local token cache
    │   └── token_test.go
    ├── proxy/
    │   └── relay.go             # RakNet listener + upstream dialer + packet loop
    ├── state/
    │   ├── state.go             # Player pos, dimension, ping, online player list
    │   └── state_test.go
    ├── commands/
    │   ├── router.go            # Intercept '.' chat prefix, dispatch local commands
    │   └── router_test.go
    └── modules/
        ├── module.go            # Module interface & registry (.toggle <name>)
        ├── hud.go               # Actionbar XYZ / Nether coords / ping
        ├── waypoints.go         # Waypoints + death coord logger
        ├── visuals.go           # Client-side time/weather/night-vision packets
        └── packs.go             # Local .mcpack resource pack passthrough
```

*(If **Option B (Node.js / TypeScript)** is chosen instead, use an equivalent layout under `src/` with `package.json`, `src/config.js`, `src/relay.js`, `src/commands.js`, `src/state.js`, `src/modules/`, and `test/` using Node's built-in test runner or Vitest.)*

---

## 5. Phased Roadmap & Verification

### Phase 1 — Minimal Passthrough Proxy (MVP)

**Goal:** Connect from Minecraft on MuMu Player through your proxy to a live Server or Realm with clean packet forwarding.

- **Deliverables:**
  1. Config loader (`config.json` with `listen_addr` defaulting to `127.0.0.1:19132`, required `remote_addr` (direct server `host:port`), and `token_cache` path).
  2. Microsoft/Xbox Live OAuth2 device-code authentication with persistent local token refresh cache (sign in once, prompted at startup — not when the client first connects).
  3. Local RakNet server listener + upstream `minecraft.Dialer` (RakNet). Realms are **not** in Phase 1: the Realms API now returns `NETHERNET` / `NETHERNET_JSONRPC` transports, which need WebRTC + JSON-RPC signaling that gophertunnel does not wire up turnkey (see Phase 4).
  4. Bidirectional packet relay loop with clear lifecycle logging (`connected`, `spawned`, `disconnected`, error details). A failed upstream dial disconnects the client with the reason so it shows on screen.
- **Verification:**
  - Unit tests for config loading/validation and token cache save/load/refresh.
  - Automated end-to-end test: a real gophertunnel listener as a fake upstream (auth off), proxy in between, real gophertunnel client → spawn, chat both directions, upstream disconnect propagates.
  - Live test from MuMu Minecraft (`1.26.66.1`): join the loopback server described above, spawn, and check movement and local chat commands.
- The proxy allows up to 60 seconds for the upstream join. The automated end-to-end tests exercise both player-facing transports and check that initial loading and resource-pack acknowledgements are sent upstream only once.
- **Live verification, 2026-11-22:** Minecraft 26.66 in MuMu joined Example Realm through the NetherNet listener and stayed connected until Save & Quit. X-ray toggled on and off in-game, and the visible terrain returned after turning it off.

### Phase 2 — Local Command System & Client State Tracker

**Goal:** Handle private `.` commands inside Minecraft chat and track live player/world state.

- **Deliverables:**
  1. Intercept client-to-server `Text` packets whose message starts with `.` and **suppress** forwarding to the upstream server so commands stay private. *(Done, minimal: `internal/proxy/session.go` `command()` — grow it into the router here.)*
  2. Send formatted responses back to the local client via server-to-client `Text` / `ToastRequest` packets.
  3. Maintain a lightweight thread-safe `State` from relayed packets:
     - `StartGame` (dimension, spawn, runtime entity ID)
     - `PlayerAuthInput` client→server (XYZ, pitch/yaw — movement is server-authoritative in 2225, the client never sends `MovePlayer`; position is eye height, feet = y − 1.62)
     - `MovePlayer` / `CorrectPlayerMovePrediction` server→client (teleports, corrections)
     - `PlayerList` (online player roster)
     - Ping from upstream `Conn.Latency()` (RakNet RTT). `NetworkStackLatency` would only time the local proxy↔client hop.
  4. Starter commands:
     - `.help` — list available commands and module states
     - `.pos` — print current XYZ, dimension, and converted Overworld ↔ Nether coordinates
     - `.ping` — display live round-trip latency
     - `.players` — list online players
     - `.log <packet|off>` — selectively log packet names/fields for debugging
- **Verification:**
  - Unit tests for command tokenizer/router, `.` prefix suppression (normal chat still passes upstream), coordinate conversion (`÷8` / `×8`), and state packet updates.
  - Live test in MuMu confirming `.pos`, `.ping`, `.players`, `.help` render locally and are never broadcast to server chat.

### Phase 3 — Modular QoL Utility Plugins

**Goal:** Add toggleable client-side quality-of-life modules behind a clean `Module` interface (`.toggle <name>`, persisted in `config.json`).

- **Deliverables:**
  1. `Module` registry + enable/disable lifecycle + config persistence.
  2. **Actionbar HUD:** Periodic client-side `SetTitle` (`action_bar`) displaying live XYZ, Nether coords, facing cardinal direction, and ping.
  3. **Waypoints & Death Logger:** Automatically record death coordinates (`SetHealth` / `Respawn` / `DeathInfo`) and manage saved locations via `.wp add <name>`, `.wp list`, `.wp del <name>`.
  4. **Client-Side Visuals:** Local time/weather override (`SetTime` / `LevelEvent`) and optional local night-vision effect packet (`MobEffect`) for dark caves. While enabled the module must **drop** upstream `SetTime`/weather packets, or the server's periodic sync snaps it back.
  5. **Resource Pack Injector:** Append custom local `.mcpack` packs (UI, textures, HUD) by passing `serverConn.ResourcePacks()` + local packs to `ListenConfig.ResourcePacks` — the proxy serves them to the client itself.
  6. **X-ray (`.xray`) — DONE early (2026-11-21, user request):** `internal/xray` rewrites chunk palettes so stone/deepslate/dirt/netherrack/etc. become glass (still solid, so no falling through the floor or rubber-banding, and lets skylight reach ores). Handles `LevelChunk`, `SubChunk`, `UpdateBlock`, `UpdateSubChunkBlocks`. Toggles live: cached columns get re-sent. Needs servers that use block network ID hashes (the BDS default); otherwise it says it's unsupported. Hash algorithm checked against vanilla's known air ID. Known limits: mining a "glass" block uses client-side glass timing (turn it off before mining if the server complains); servers with anti-xray ore obfuscation will defeat it.
- **Verification:**
  - Unit tests for module toggling, waypoint JSON persistence, death-event detection, and packet synthesis.
  - Live verification toggling HUD, waypoints, and visual overrides cleanly in-game.

### Phase 4 (Optional) — Realms, Local Web Dashboard & Android Packaging

**Goal:** Join Realms, manage the proxy without typing chat commands, and optionally run directly on Android.

- **Deliverables:**
  0. **Realms — DONE early (2026-11-21):** the user's Realm returns `NETHERNET_JSONRPC`. Upstream gophertunnel can't dial that, so `go.mod` `replace`s it with `HashimTheArab/gophertunnel` branch `lunar` (commit `0329753`, protocol 2225, has `p2p.DialClientSignaling` + `realms.Networks`), plus that fork's `go-raknet`/`go-nethernet` replaces. Set `"realm": "<name>"` in `config.json`. Headless join test: `realms.exe -join "<name>"`. Re-check when upstream gophertunnel merges JSON-RPC signaling, then drop the replaces. *(Original note:)* resolve the realm via `minecraft/realms` (`Realm.Address()` returns address + `NetworkProtocol`), then dial `DEFAULT` over RakNet or `NETHERNET*` via `minecraft.NetherNet{Signaling: …}` with an authenticated JSON-RPC/WebSocket signaling client. Spike this first — it is the riskiest item in the plan.
  1. Local HTTP + WebSocket dashboard (`http://127.0.0.1:8080`) for switching target servers/Realms, toggling modules, inspecting packet logs, and viewing live coords/waypoints alongside MuMu Player.
  2. Optional Android binary packaging (`GOOS=android GOARCH=amd64`) if standalone on-device execution is desired.

---

## 6. Pitfalls, Compatibility & Scope Notes

- **Version String (`1.26.66.1` vs `1.26.60`):** `1.26.66.1` is a hotfix on the `1.26.60` (`protocol 2225`) branch. The gophertunnel listener rejects any other protocol number, so the first live connect confirms it — the proxy logs the client's protocol on login. If Mojang ships a protocol bump, update gophertunnel (`go get -u github.com/sandertv/gophertunnel`).
- **Bedrock transport:** Minecraft 26.66 reports `InitialConnection-149` when pointed at the old RakNet-only listener. Use the NetherNet setup above for the Realm. The MuMu bridge carries both signaling and gameplay.
- **Windows Firewall:** Not needed — MuMu traffic arrives on loopback (verified). Only matters if `listen_addr` is changed to `0.0.0.0` for other devices.
- **One player at a time:** the upstream connection uses the proxy's signed-in Xbox account, so sign in to the proxy with the same account as the Minecraft client.
- **Token cache (`token.json`)** contains a refresh token. The proxy restricts the cache to its Windows user and creates refreshed files with the same private permissions.
- **Scope Boundaries:** Designed for quality-of-life, HUD, debugging, and resource-pack workflows — **no** billing/DRM bypasses, server exploits, or PvP combat cheats. X-ray was added at the user's request; use it on your own worlds/servers/Realms or where the rules allow it (most public servers ban it).

---

## 7. Decisions (resolved 2026-11-21)

1. **Stack:** Go + `gophertunnel v1.63.0`.
2. **First Target:** direct server `host:port` (RakNet). Realms deferred to Phase 4 (NetherNet signaling).
