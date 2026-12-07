---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-08
entity: internal/hack/mod_diamondminer.go
description: Autonomous diamond/ore mining state machine backed by the internal/miner A* pathfinder and chunk grid
---

# Diamond Miner (`hack.DiamondMiner`, `internal/miner`)

`hack.DiamondMiner` (module ID `miner`, commands `.miner ...`) is an autonomous survival mining state machine backed by `internal/miner`'s pure A* pathfinder (`PlanToOres`, `PlanTo`, `PlanToAny`) and block-grid abstraction.

## Why this shape

Keeping `internal/miner` a pure, protocol-free A* planner over a `Grid` interface makes pathfinding fast, deterministic, and benchmarkable offline (`cmd/minerbench`) without spinning up a Bedrock session. `DiamondMiner` wraps it with live survival mechanics: threat retreat, lava/water avoidance, tool durability/supplies checks, yaw steering, MuMu key-walk or packet-walk driving, and watchdog replanning.

## Shape

- Pure planner (`internal/miner`): `Grid` interface, `Pos`, `Options` (default `MaxExpansions: 20000`, `HeuristicWeight: 1.5`), `Plan` -> `[]Step{Feet, Kind, Dig, Dir}`, plus `index.go` ore index and `planner_recovery.go`.
- Strategy simulator (`internal/miner/sim`, **leftover**: only `cmd/minerbench` imports it): seeded synthetic block worlds that benchmark mining strategies offline via `sim.Run` / `sim.RunWithConfig` (`internal/miner/sim/world.go:1`, `internal/miner/sim/sim.go:153`). Not on the live mining path.
- Live state machine (`mod_diamondminer*.go`): states `halted`, `paused`, `retreat`, `return`, `mining`, `explore`, `probing`; watchdog replans after `80` ticks (`4s`) without progress; skips failed targets for `1200` ticks (`60s`).
- Area mining (`mod_diamondminer_area.go`, `.miner area ...`): two tapped corners (captured read-only through the Manager's `passiveClientObserver` hook while the miner is off) or typed `pos1`/`pos2` define a box of up to `100,000` cells; `.miner area start` reuses the ore planner with the box's breakable blocks as targets (`OreIndex.MaxY` keeps them to the top two layers left) and breaks everything in reach at or above the feet first, so the box comes out top-down. Rescans every `600` ticks; halts with a count of what it left (unsafe, unreachable, unloaded).
- Sub-files: `keys.go` (MuMu walker), `yaw.go` (steering), `threat.go` (hostiles/hazards), `tools.go` & `supplies.go` (pickaxe/torches/food), `supervisor.go` (multi-phase orchestration), `probe.go` & `selftest.go` (diagnostics).

Citations: `internal/miner/planner.go:5-78`, `internal/miner/grid.go:6`, `internal/miner/grid.go:105`, `internal/hack/mod_diamondminer.go:20-75`, `internal/hack/mod_diamondminer.go:133`.

## Connected to

- **owns:** `internal/miner` (`Plan`, `Grid`, ore index), miner state machine & supervisor
- **owned-by:** [hack-manager.md](hack-manager.md)
- **joins:** [hack-world.md](hack-world.md) (block reads, inventory, `slotBorrowMiner`/`breakOwnerMiner`/`toolJobMiner`), [../world-view/xray.md](../world-view/xray.md) (`ResolveBlockHashes` & `ChunkCache` block lookups), [../relay/mumu-bridge.md](../relay/mumu-bridge.md) (`hack.Walker`)
- **looks-like-but-is-not:** `internal/hack/mod_autotunnel.go` (straight-line / debris tunnel digger) and `internal/hack/mod_veinminer.go` (local vein clear)

## If you change this

- **Hits:** `internal/miner/*_test.go`, `internal/miner/sim/` (strategy benchmark), `cmd/minerbench/main.go`, `internal/hack/mod_diamondminer*_test.go`, `internal/hack/livestate.go` (miner status in `/api/live`), `internal/launcher/web/play.js` (Miner quick row)
- **Does not hit:** `internal/mcstructure/`, `internal/worldmap/`, `internal/proxy/target.go`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat (`.miner ...`) | start/stop/pause/probe/target configuration |
| World Launcher (`/` Play tab Miner row, `/api/live`) | reads live miner state; triggers commands |
| `cmd/minerbench` & `scripts/minertest-*.sh` | offline A* benchmark and local BDS integration test harness |

## See

- Source: `internal/miner/planner.go`, `internal/miner/grid.go`, `internal/miner/index.go`, `internal/hack/mod_diamondminer.go`, `internal/hack/mod_diamondminer_supervisor.go`
