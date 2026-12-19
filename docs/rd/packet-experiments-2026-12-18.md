# Packet experiments: what the server really checks (2026-12-18)

The goal was to find packet tricks that change the game on the user's Realm. Every test ran on the local BDS only (never on the Realm), with `cmd/probebench`, a headless client. Each case is re-runnable with `go run ./cmd/probebench -only <case>`.

Realms do not publish their anti-cheat settings. So every result was measured twice:

- **Default:** BDS defaults, which a Realm most likely uses.
- **Strictest:** strict movement, dismount and entity interactions; attack request and range validation `enforce` with tolerance 0; block-break pick range scalar 1.0; server block breaking on.

A trick that passes on Strictest works on any Realm.

## Results

| Trick | Default | Strictest | Notes |
|---|---|---|---|
| **Container left open, used from afar** | works | works | Open a chest or crafting table once, never close it. Take and deposit still worked 22 blocks away, after 30 s, after mining, after opening the inventory screen, and after a 600-block teleport (chunk unloaded). Server never closed it. |
| Same, in another dimension | refused while away | — | Works again on return to the Overworld. Dying closes it. |
| Second container while one is held | won't open | — | The server keeps one container per player. |
| **3x3 crafting at a table left open** | works 22 blocks away | works | |
| 3x3 crafting with no table | refused | refused | Status 33 (`MismatchedCraftingSize`). |
| **Instant eating** | works | works | Released after 1 tick instead of 32: beef food 16→20; golden apple gives absorption 4. |
| Golden apples back to back | 3 apples in 3 ticks, all applied | same | Absorption read 12 after 3 apples. Possible stacking, verify in game. |
| Break reach | 10 blocks, not 14 | 7 blocks, not 8 | Depends on the pick-range scalar (1.5 default). |
| Break through walls | works | works | Drop lands in the sealed pocket. |
| Click reach (open chests, press things) | 7 blocks, not 8 | same | Works through walls. |
| Attack reach | ≤5.4 blocks hit, ≥6.3 miss | all refused | Under `enforce` even a 2-block hit was refused, with or without swing or aim, eye or feet position, or wall-clock ticks. Cause unknown: the bot differs from the real client somehow. |
| Attack through walls, behind you, 4 targets in one tick | all work | refused | As above. |
| Board a boat from afar | 6 blocks, not 8 | refused even at 2 | Same likely cause as attacks (strict interactions). |
| Boat fly (claim boat positions) | fails | — | Claimed 40 blocks and +20 up; the server moved the boat 3 blocks. Vehicles are simulated by the server. |
| Finish a break early | single breaks pass at 3–6 of 23 ticks, not 1–2 | same | Sustained over 20 blocks only about 1 in 4 pass (5/20 at 6 ticks, 4/20 at 4 ticks). Not a reliable speedup. |
| Break inputs in a burst | passes only while the tick bank lasts | — | With the bank drained, 1–2 of 20. See the elytra tick-bank notes. |
| Parallel breaking | 1–2 of N | — | Unreliable. |
| NoFall flags (glide toggle like `NoFall`, glide every tick, fly, swim) | full damage (9 hp of 9) | — | The `NoFall` module does nothing on a server-authoritative world. |
| Open elytra 3 ticks before landing | full damage | — | |
| Water bucket 3 ticks before landing | water placed, still full damage | — | The timing margin needs work. Unproven. |
| Ignore knockback (`Velocity`) | 8 corrections, moved 6.3 blocks anyway | — | It only adds rubber-banding. |
| Flight without the ability (`Fly`) | corrected, stayed on the ground | — | |
| Fast bow | arrow speed follows real charge | — | 1 tick: no arrow; 10: 1.25; 20+: 3.0 blocks/tick. |
| World seed | sent in StartGame (424242 = `level-seed`) | — | Whether a Realm sends it is now logged at join (see below). |

## Ranked: what to build

1. **Remote storage.** The proxy opens a base chest (or double chest) once and swallows the client's `ContainerClose`, so the window stays open server-side. After that it can deposit and withdraw anywhere in that dimension:
   - auto-dump junk while mining, so the inventory never fills
   - feed AutoBuild from base
   - restock food, totems, rockets and torches

   Limits: no other container opens while one is held (release it first). It is unusable in other dimensions, and death ends it. Needs a MuMu check of how the client behaves when its close is swallowed.
2. **Remote crafting table.** The same hold, kept on a crafting table, gives 3x3 crafting anywhere. Useful for AutoBuild. It competes with storage for the one container slot.
3. **Instant eat and instant golden apples.** Upgrade AutoEat so it never stops you, and add a combat key that eats a golden apple in one tick. Works on Strictest.
4. **Mining reach and through walls (7 blocks on any Realm).** The miners can break their next blocks from further away and without line of sight, so they stop less. Ores mined through a wall leave their drop in a sealed pocket.
5. **Container and button use through walls (7 blocks).** For example, ChestStealer through walls.
6. **Combat, only if the Realm leaves attack validation off.** If so: about 5 blocks of reach, through walls, behind you, several targets per tick. If KillAura already lands hits on the Realm, validation is off.
7. **Seed tools, if the Realm sends its seed.** Structure and slime-chunk finding.

## Drop or rework

`NoFall`, `Velocity` and `Fly` do nothing server-side on these worlds. `Velocity` and `Fly` only cause corrections, which feel like lag. None of the three is enabled in the user's `hacks.json`. `NoFall` could become an auto water-bucket landing once the timing is proven.

## Realm settings without testing on the Realm

The proxy now logs `server settings` once per join (`internal/proxy/server_settings.go`): the seed, rewind ticks, whether block breaking is server-authoritative, and the resource packs. The next normal join writes these to `logs/proxy.log`.

Attack validation and movement strictness are not sent to clients. KillAura's hits on the Realm are the only evidence for those.

### First Realm recording (2026-12-18, 23:18, 29 min of normal play)

- `server settings`: `rewind_ticks=40`, `server_block_breaking=true`, no resource packs. Mining checks therefore match the strict BDS column above.
- Elytra on: 42 glides, 136 s in the air, longest 28 s. Two corrections touched a glide, both at 1060 s: an ender pearl thrown mid-glide landed (server teleport), and the landing right after it. No glide drew a correction on its own.
- 10 corrections in total. Six came right after the player's own ender pearls landed (the server teleports, then re-syncs once); the other four were single small snaps while walking or jumping.
- No attacks on mobs or players were recorded, so attack validation on the Realm is still unknown.
