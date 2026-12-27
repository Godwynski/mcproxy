---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/hack/mod_autobuilder.go
description: Survival .mcstructure AutoBuild module, NBT blueprint parser/library, and session-scoped HTTP control surface
---

# AutoBuild & mcstructure (`hack.AutoBuilder`, `internal/mcstructure`, `proxy.AutoBuildView`)

`hack.AutoBuilder` builds `.mcstructure` blueprints in Survival with 3D hologram preview, directional/slab placement, excavation, scaffolding, crafting/furnace staging, and safety checks, backed by `internal/mcstructure` and exposed on `/autobuild` via `proxy.AutoBuildView`.

## Why this shape

Three layers stay strictly separated: `internal/mcstructure` parses/validates `.mcstructure` NBT (`maxVolume = 4,000,000`, `maxBlocks = 250,000`), transforms coordinates/rotations/mirrors into a `Blueprint`, and manages the disk `Library`; `hack.AutoBuilder` executes survival placement ticks against `hack.World`; and `internal/proxy/autobuild.go` binds ownership to a SHA-256 `(targetID, XUID)` scope so stale browser tabs or mismatched sessions cannot mutate a build (`ErrAutoBuildSessionChanged`, `ErrAutoBuildDenied`).

## Shape

- `internal/mcstructure`: `Structure` -> `Blueprint` (`PlacedBlock` with `ExactHash`/`DefaultHash`, `ItemName`, `AltItems`, `DoublePlace`), `PlacementPlan` (`placement.go`), `Library` stored at `%APPDATA%/mcproxy/autobuild/structures` (`.build list` and `.build load <name>` read it by name too). Every palette entry passes through `UpgradeBlockState` (`upgrade.go`), which maps legacy names/states (older Bedrock exports, pre-flattening names) onto the bundled version's real states so hashes resolve; `SameWhenPlaced` (`placed.go`) decides whether a placed block counts as done: it ignores what the game itself sets (corners, connections, power, growth) and knows blocks made of several items (`ItemsLeft`) and blocks that a click turns (`ClickedState`).
- Java files (`.litematic`, `.schem`, `.nbt`) are converted on import (`javaformat.go`). `LibraryEntry.Draft` marks plans of the [Builder](builder.md), which `List` leaves out. AutoBuild reports every settled placement and confirmed break to the Builder's undo journal, runs jobs that only clear blocks, and in Full auto walks to blocks it must break.
- `hack.AutoBuilder`: modularized across `mod_autobuilder.go` + `_job.go`, `_materials.go`, `_inventory.go`, `_storage.go`, `_command.go`, `_files.go`, `_pick.go`, `_cells.go`, `_hotbar.go`, `_craft.go`, `_furnace.go`, `_excavation.go`, `_scaffold.go`, `_terrain.go`, `_walk.go`, `_climb.go`, `_safety.go`, `_render.go`, `_deposit.go`, `_tune.go`, `_shulker.go`, `_fluid.go`, `_drain.go`.
- Fast placement (`mod_autobuilder_batch.go`): batchable cells go out as standalone `InventoryTransaction` ClickBlocks, up to `blocks_per_tick` (default and max 32) per tick, with enough batches in flight to cover the measured round trip (`pipelineRoom`, `roundTrip`; a Realm assumes 4 ticks until measured, max `builderMaxPipeline = 6`). The shared `placementTracker` (`m.places`) holds a per-hotbar-slot `builderUses` ledger predicting the held count, which BDS requires exactly; one genuine refusal makes the later predicted counts of that slot fail too. A slot with nothing in flight is reset to the server's count after `builderUsesGraceTicks`, so a silently lost use cannot livelock retries. After a server movement correction, a cell must also be within `builderServerReach` of where the server had the player (`noteDrift`, `serverEye`), because one refused click spoils the stack's later predicted counts. Refusals are decided one round trip plus `builderRefusalWindowTicks` after sending, since a neighbour's air refresh can arrive first. A late landing still counts (`landedLate`), and an emptied stack rolls over to the next hotbar stack without waiting, equipped behind the last batch on a Realm. Defaults are air place on, reach 6 (max 7, measured to the point clicked; the server itself measures eyes to the clicked block's corner and refuses above 7.2, `clickAllowed`, shared with AutoPlacer), and no line of sight (BDS accepts placement through walls). While airborne, `builderDanger` skips the mob and feet checks so elytra fly-bys keep placing. `internal/proxy/autobuild_fly_bds_test.go` checks this on BDS, optionally through a Realm-like delayed link (`latency_bds_test.go`).
- Setting blocks by clicks (`_tune.go`): doors, levers, repeater delays, tilled ground. One click at a time: the next one waits until the block has changed, and a click that changed it does not count as a failed try.
- Supplies: `Config.Material` `storage` restocks from chosen containers (`_storage.go`, up to `builderMaxStorage`); in every mode shulker boxes in the inventory are put down, emptied for the next layers and picked up again (`_shulker.go`).
- Water and lava (`internal/mcstructure/fluid.go`, `_fluid.go`): `Parse` keeps still liquid apart in `Structure.Fluids`, and `FillFluids` adds it when `AllowWater` is on. A pool (`pool`) is poured only when floor and walls stand (`waitsForPool`) and the player is out of the cell (`inPool`); blocks above wait. Water cells with two source neighbours are left to fill themselves, and `refill` clicks such a cell with the empty bucket, so `WaterBuckets` asks for at most `EndlessWater = 3`.
- Waterlogged blocks are one plan entry built in two steps: `now` swaps the block for its `PlacedBlock.Water()` until the cell holds a source, and `waitsForPool` keeps the block back until its whole pool is full, because only open water refills buckets. Where the water would run out (`builderPool.open`) it is built dry and counted in `BuilderStatus.Dry`. What stops a liquid and what can hold water comes from the server's own table (`xray.StopsFluid`, `xray.HoldsWater`). `Blueprint.Flows` are cells where the file has running water: a pool may run out there (`falls`), poured once `settled` says the blocks up to that layer stand.
- Water in the way (`_drain.go`): `stopWater` runs when no work spot can be walked to (`waterInTheWay`, which skips the plan's own pools) or the player stands in water. With `Replace` or `Terrain` it closes sources in the build area (`closable`, at most `builderSpringMax` that touch), else `stepTo` lays supports in wet cells to walk on; from the top of supports two high it plans over the water (`builderWalkGrid.over`), leans over the edge (`navigator.lean`, by packets; once per place, `drain.leaned`) and lays a step down. With every support in use it cleans up once and lays them anew (`drain.reused`). `wadeOut` walks a player out of shallow water. At the end `takeStones` takes supports that hold water back, the one furthest from dry land first (`floods` is where water will stand then), and `bridge` gets to the ones that lie apart, at most `builderBridges` steps. Where the water will run over all land near them, it takes them from there while it is still dry (`drain.daring`); `takeEnd` takes a row of supports from its far end while the ground under it holds. When it runs out of ideas with fewer supports left than the last time, it starts over with those (`drain.left`).
- Realm-safe timing: the relay calls `SetRealmTarget(target.IsRealm)` on session start; a Realm target forces the `realm_safe` setting on, widening the in-flight placement timeout from 12 to 30 ticks (`builderRealmInFlightTimeoutTicks`).
- Job actions are `start`, `stop`, `pause`, `preview`, `verify` and the repair tools; an old saved `emergency` job loads as `paused`. A build with nothing to place reports activity `builderWaiting`, and `BuilderStatus` says why (`waitReason` in `mod_autobuilder_job.go`).
- Walking (`mod_autobuilder_walk.go`): MuMu keys when a walker is set, else, or when the keys are refused or move nothing, packets through the shared `puppet` (`usePackets`). `planMovement` has one search timer per kind of walk (`walkFor`); every route uses `walkOptions`, which refuses the same floors as `standing`. Pauses the job after `minerMaxWalkFails` stalls. Owns `moveOwnerAutoBuilder` meanwhile.
- Climbing and supports (`mod_autobuilder_climb.go`, `_scaffold.go`): with `Config.Scaffold` set, `tryScaffold` puts a support where it lets a block be placed, `walkToUnsupported` goes to such blocks, and `startClimb` pillars up next to what is too high (needs packets, not keys), within the Travel limit; when a platform there leads to the work it climbs onto that once, instead of beside each block. Every support is in `job.Scaffolds` before it is sent; `cleanScaffolding` climbs down first, and `climbOffPillar` takes down a player whom Stop left up there; `checkSupports` squares the record with the world on start, configure and cleaning.
- Turning (`internal/mcstructure/placement.go`): BDS takes the yaw and the sneak from the input before the click, so `applyPose` sends them one input early. Up and down facing depend on where the player stands (`TurnsRight`), not on pitch. The rules in `facing_test.go` were read off a real 1.26.70 server; `xray.newStateBits` holds the states the bundled catalog lacks.
- `internal/proxy/autobuild.go` + `internal/launcher/autobuild_api.go`: exposes `GET /api/autobuild`, `GET /api/autobuild/structures`, `GET /api/autobuild/preview`, `GET /api/autobuild/storage`, `POST /api/autobuild/import`, `POST /api/autobuild/action`.

Citations: `internal/mcstructure/parse.go:21-80`, `internal/mcstructure/upgrade.go:59-114`, `internal/mcstructure/library.go:23`, `internal/mcstructure/placement.go:11`, `internal/hack/mod_autobuilder.go:17-82`, `internal/hack/mod_autobuilder_batch.go:13-307`, `internal/hack/mod_autobuilder_climb.go`, `internal/hack/mod_autobuilder_scaffold.go`, `internal/hack/mod_autobuilder_fluid.go`, `internal/hack/mod_autobuilder_drain.go`, `internal/mcstructure/fluid.go`, `internal/hack/mod_autobuilder_walk.go`, `internal/hack/mod_autobuilder.go:274-286`, `internal/proxy/relay.go:954`, `internal/proxy/autobuild.go:17-60`, `internal/launcher/autobuild_api.go:18-32`.

## Connected to

- **owns:** `mcstructure.Library` disk files, `AutoBuilder` job state & 3D preview shapes
- **owned-by:** [hack-manager.md](hack-manager.md) (module) and [../relay/proxy.md](../relay/proxy.md) (`autoBuildOwners` session scope)
- **joins:** [hack-world.md](hack-world.md) (`slotBorrowAutoBuilder`, `breakOwnerAutoBuilder`), [../world-view/xray.md](../world-view/xray.md) (block hash lookup & `ChunkCache`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/autobuild` tab)
- **looks-like-but-is-not:** [../world-view/worldmap.md](../world-view/worldmap.md) (explored terrain map, not structure preview)

## If you change this

- **Hits:** `internal/proxy/autobuild.go`, `internal/proxy/relay.go` (`SetRealmTarget` wiring), `internal/launcher/autobuild_api.go`, `internal/launcher/web/autobuild.js` & `autobuild-core.js`, `internal/launcher/autobuild_ui_test.mjs`, `internal/proxy/autobuild*_bds_test.go`
- **Shared with other jobs:** `internal/hack/puppet.go` and `internal/miner` route planning (Area Mine, Tunnel, `.goto`)
- **Does not hit:** `internal/social/`, `internal/config/config.go`

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (Jobs → AutoBuild, `/api/autobuild/*`) | imports `.mcstructure`, previews layers/materials, starts/stops/resumes/verifies builds |
| `%APPDATA%/mcproxy/autobuild/structures/` | persisted `.mcstructure` library files |
| In-game 3D hologram (`mod_autobuilder_render.go`) | renders ghost boxes/markers to the Bedrock client |

## See

- Source: `internal/mcstructure/parse.go`, `internal/mcstructure/library.go`, `internal/mcstructure/placement.go`, `internal/hack/mod_autobuilder.go`, `internal/proxy/autobuild.go`, `internal/launcher/autobuild_api.go`
