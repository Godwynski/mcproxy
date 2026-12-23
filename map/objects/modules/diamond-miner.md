---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-23
entity: internal/hack/mod_diamondminer.go
description: Autonomous diamond/ore mining state machine backed by the internal/miner A* pathfinder and chunk grid
---

# Diamond Miner (`hack.DiamondMiner`, `internal/miner`)

`hack.DiamondMiner` (module ID `miner`, commands `.miner ...`) is an autonomous survival mining state machine backed by `internal/miner`'s pure A* pathfinder (`PlanToOres`, `PlanTo`, `PlanToAny`) and block-grid abstraction.

## Why this shape

Keeping `internal/miner` a pure, protocol-free A* planner over a `Grid` interface makes pathfinding fast, deterministic, and benchmarkable offline (`cmd/minerbench`) without spinning up a Bedrock session. `DiamondMiner` wraps it with live survival mechanics: threat retreat, lava/water avoidance, tool durability/supplies checks, yaw steering, MuMu key-walk or packet-walk driving, and watchdog replanning.

## Shape

- Pure planner (`internal/miner`): `Grid` interface, `Pos`, `Options` (default `MaxExpansions: 20000`, `HeuristicWeight: 1.5`, optional `Unsafe` hazard bypass, `CoveredTunnel` + `Walked` enclosed 1×2 tunnel-only mode avoiding caves and overhead lava, `ReachBelow` reach-under ceiling goals, and `Blocked` feet cells never entered or used as goals), `Plan` -> `[]Step{Feet, Kind, Dig, Dir}`, `CheckStep` (re-checks one planned step against live blocks and returns the digs still needed), plus `index.go` ore index (`MaxY`, `MinY`, `ForEach`, `Nearest`) and `planner_recovery.go`.
- Strategy simulator (`internal/miner/sim`, **leftover**: only `cmd/minerbench` imports it): seeded synthetic block worlds that benchmark mining strategies offline via `sim.RunWithConfig` (`internal/miner/sim/world.go:1`, `internal/miner/sim/sim.go:153`). Not on the live mining path.
- `cannotStart` refuses `.miner start`, `.miner area start` and `area down` with the reason (food, armour, pickaxe) instead of starting a run that ends at its first tick.
- Live state machine (`mod_diamondminer*.go`): states `halted`, `paused`, `retreat`, `return`, `mining`, `explore`, `probing`; watchdog replans after `80` ticks (`4s`) without progress (`5` consecutive fails halt diamond mining, `20` for area mining); skips failed targets for `1200` ticks (`60s`); optional `tunnelOnly` (covered 1×2 tunnels, no caves, lateral/vertical cave bypass), `confirmOre` (server-confirmed ore breaks with retry + pickup window), `keepRunning` (auto-recover on watchdog/plan failures instead of halting), `foodReserve`, `quitOnStop` (disconnect on low food, low pick/armour durability, or safety halt), `leaveOnTotem` (disconnect on `ActorEventTalismanActivate`), `ignoreFullInv`, and `unsafe` settings.
- Area mining (`mod_diamondminer_area.go`, `.miner area ...`): two tapped corners (captured read-only through the Manager's `passiveClientObserver` hook while the miner is off), typed or here-based `pos1`/`pos2`, or `.miner area chunk` define a box of up to `100,000` cells; `.miner area start [mode]` supports five methods (`top`, `side`, `nearest`, `bottom`, `perimeter`, persisted via `areaMode`) plus `.miner area unsafe [on|off]`, always ignores full inventory, equips hotbar shovels/axes for non-stone blocks, uses `ReachBelow: 4` and a clean retry sweep pass before halting. `side`, `bottom` and `perimeter` finish `minerAreaStepHeight` (4) layers from the top before going lower, or a tall box leaves blocks floating out of reach. What still hangs too high is reached by climbing (`mod_diamondminer_area_climb.go`, packet movement and `areaFillFloor` only): jump, place filler underfoot, mine the reach, dig the pillar away going down; at most `24` high, `8` tries in a row without progress. Waits `200` ticks for unloaded chunks, rescans every `600`; halts with a count and the nearest position of what it left, and how many chests, beds and the like it spared. Live status is surfaced via `LiveState.Area`/`AreaActive` and the World Launcher Play cockpit's Area Mine row.
- Block facts come from the server's own data (helix-data): `blockrules.go` (hardness, tools, tiers) and `blockshape.go` (heights for the packet walk; `noFooting`, `tooSteep` and `standCell` let every packet walker cross slabs and carpets and keep it off beds and fences, where the server would reject the next step; `footCell` finds the block that holds a player who stands on its very edge, for `.goto`, AutoBuild and the elytra tower). `miner.Classify` counts what has no collision (leaf litter, flowers, saplings, rails, buttons) as `Passable`, so walkers go through it.
- Movement: the `move` setting (`packet`, `keys`, `touch`) is never rewritten by the module. When packets fail, the supervisor sets `keysFallback` for that run only. After `minerMaxWalkFails` (3) refused key presses in a row the miner halts and says so.
- An ore the server breaks before the miner's own break finishes still counts and its drop is collected (`breakOre`, `oreConfirm`).
- Sub-files: `keys.go` (MuMu walker), `yaw.go` (steering), `threat.go` (hostiles/hazards), `tools.go` & `supplies.go` (pickaxe/torches/food), `supervisor.go` (multi-phase orchestration), `probe.go` & `selftest.go` (diagnostics).

Citations: `internal/miner/planner.go:5-78`, `internal/miner/grid.go:6`, `internal/miner/grid.go:105`, `internal/hack/mod_diamondminer.go:19-74`, `internal/hack/mod_diamondminer.go:156`.

## Connected to

- **owns:** `internal/miner` (`Plan`, `Grid`, ore index), miner state machine & supervisor
- **owned-by:** [hack-manager.md](hack-manager.md)
- **joins:** [hack-world.md](hack-world.md) (block reads, inventory, `slotBorrowMiner`/`breakOwnerMiner`/`toolJobMiner`), [../world-view/xray.md](../world-view/xray.md) (`ResolveBlockHashes` & `ChunkCache` block lookups), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`hack.Walker`)
- **looks-like-but-is-not:** `internal/hack/mod_autotunnel.go` (straight-line / debris tunnel digger; Debris mode plans a covered 3D route to the nearest safe debris within 64 blocks off the tick in `mod_autotunnel_route.go`, re-checks each step with `miner.CheckStep`, plugs small lava next to a dig, drops Nether junk, saves its way out in `mod_autotunnel_trail.go`, and can quit on any stop) and `internal/hack/mod_veinminer.go` (local vein clear)

## If you change this

- **Hits:** `internal/miner/*_test.go`, `internal/miner/sim/` (strategy benchmark), `cmd/minerbench/main.go`, `internal/hack/mod_diamondminer*_test.go`, `internal/hack/livestate.go` (miner status in `/api/live`), `internal/launcher/web/jobs.js` (Jobs → Diamond Miner / Area Mine panels)
- **Does not hit:** `internal/mcstructure/`, `internal/worldmap/`, `internal/proxy/target.go`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat (`.miner ...`) | start/stop/pause/probe/target configuration |
| World Launcher (`/` Play tab Miner row, `/api/live`) | reads live miner state; triggers commands |
| `cmd/minerbench` & `scripts/minertest-*.sh` | offline A* benchmark and local BDS integration test harness |

## See

- Source: `internal/miner/planner.go`, `internal/miner/grid.go`, `internal/miner/index.go`, `internal/hack/mod_diamondminer.go`, `internal/hack/mod_diamondminer_supervisor.go`
