---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-21
entity: internal/hack/mod_autobuilder.go
description: Survival .mcstructure AutoBuilder module, NBT blueprint parser/library, and session-scoped HTTP control surface
---

# AutoBuilder & mcstructure (`hack.AutoBuilder`, `internal/mcstructure`, `proxy.AutoBuildView`)

`hack.AutoBuilder` builds `.mcstructure` blueprints in Survival with 3D hologram preview, directional/slab placement, excavation, scaffolding, crafting/furnace staging, and safety checks, backed by `internal/mcstructure` and exposed on `/autobuild` via `proxy.AutoBuildView`.

## Why this shape

Three layers stay strictly separated: `internal/mcstructure` parses/validates `.mcstructure` NBT (`maxVolume = 4,000,000`, `maxBlocks = 250,000`), transforms coordinates/rotations/mirrors into a `Blueprint`, and manages the disk `Library`; `hack.AutoBuilder` executes survival placement ticks against `hack.World`; and `internal/proxy/autobuild.go` binds ownership to a SHA-256 `(targetID, XUID)` scope so stale browser tabs or mismatched sessions cannot mutate a build (`ErrAutoBuildSessionChanged`, `ErrAutoBuildDenied`).

## Shape

- `internal/mcstructure`: `Structure` -> `Blueprint` (`PlacedBlock` with `ExactHash`/`DefaultHash`, `ItemName`, `AltItems`, `DoublePlace`), `PlacementPlan` (`placement.go`), `Library` stored at `%APPDATA%/mcproxy/autobuild/structures`. Every palette entry passes through `UpgradeBlockState` (`upgrade.go`), which maps legacy names/states (older Bedrock exports, pre-flattening names) onto the bundled version's real states so hashes resolve; `SameIgnoringNeighborShape` lets placed stairs/panes/fences/walls count as done despite neighbour-derived corner/connection states.
- `hack.AutoBuilder`: modularized across `mod_autobuilder.go` + `_job.go`, `_materials.go`, `_inventory.go`, `_storage.go`, `_craft.go`, `_furnace.go`, `_excavation.go`, `_scaffold.go`, `_terrain.go`, `_walk.go`, `_safety.go`, `_render.go`, `_deposit.go`, `_tune.go`.
- Fast placement (`mod_autobuilder_batch.go`): batchable cells go out as standalone `InventoryTransaction` ClickBlocks, up to `blocks_per_tick` (default and max 32) per tick, with enough batches in flight to cover the measured round trip (`pipelineRoom`, `roundTrip`; a Realm assumes 4 ticks until measured, max `builderMaxPipeline = 6`). The shared `placementTracker` (`m.places`) holds a per-hotbar-slot `builderUses` ledger predicting the held count, which BDS requires exactly; one genuine refusal makes the later predicted counts of that slot fail too. A slot with nothing in flight is reset to the server's count after `builderUsesGraceTicks`, so a silently lost use cannot livelock retries. After a server movement correction, a cell must also be within `builderServerReach` of where the server had the player (`noteDrift`, `serverEye`), because one refused click spoils the stack's later predicted counts. Refusals are decided one round trip plus `builderRefusalWindowTicks` after sending, since a neighbour's air refresh can arrive first. A late landing still counts (`landedLate`), and an emptied stack rolls over to the next hotbar stack without waiting, equipped behind the last batch on a Realm. Defaults are air place on, reach 6 (max 7; BDS accepts 7.6), and no line of sight (BDS accepts placement through walls). While airborne, `builderDanger` skips the mob and feet checks so elytra fly-bys keep placing. `internal/proxy/autobuild_fly_bds_test.go` checks this on BDS, optionally through a Realm-like delayed link (`latency_bds_test.go`).
- Realm-safe timing: the relay calls `SetRealmTarget(target.IsRealm)` on session start; a Realm target forces the `realm_safe` setting on, widening the in-flight placement timeout from 12 to 30 ticks (`builderRealmInFlightTimeoutTicks`).
- `internal/proxy/autobuild.go` + `internal/launcher/autobuild_api.go`: exposes `GET /api/autobuild`, `GET /api/autobuild/structures`, `GET /api/autobuild/preview`, `POST /api/autobuild/import`, `POST /api/autobuild/action`.

Citations: `internal/mcstructure/parse.go:21-80`, `internal/mcstructure/upgrade.go:59-114`, `internal/mcstructure/library.go:23`, `internal/mcstructure/placement.go:7`, `internal/hack/mod_autobuilder.go:22-87`, `internal/hack/mod_autobuilder_batch.go:13-307`, `internal/hack/mod_autobuilder.go:257-269`, `internal/proxy/relay.go:877`, `internal/proxy/autobuild.go:17-60`, `internal/launcher/autobuild_api.go:17-31`.

## Connected to

- **owns:** `mcstructure.Library` disk files, `AutoBuilder` job state & 3D preview shapes
- **owned-by:** [hack-manager.md](hack-manager.md) (module) and [../relay/proxy.md](../relay/proxy.md) (`autoBuildOwners` session scope)
- **joins:** [hack-world.md](hack-world.md) (`slotBorrowAutoBuilder`, `breakOwnerAutoBuilder`), [../world-view/xray.md](../world-view/xray.md) (block hash lookup & `ChunkCache`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/autobuild` tab)
- **looks-like-but-is-not:** [../world-view/worldmap.md](../world-view/worldmap.md) (explored terrain map, not structure preview)

## If you change this

- **Hits:** `internal/proxy/autobuild.go`, `internal/proxy/relay.go` (`SetRealmTarget` wiring), `internal/launcher/autobuild_api.go`, `internal/launcher/web/autobuild.js` & `autobuild-core.js`, `internal/launcher/autobuild_ui_test.mjs`, `internal/proxy/autobuild*_bds_test.go`
- **Does not hit:** `internal/miner/`, `internal/social/`, `internal/config/config.go`

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (`/autobuild`, `/api/autobuild/*`) | imports `.mcstructure`, previews layers/materials, starts/pauses/verifies builds |
| `%APPDATA%/mcproxy/autobuild/structures/` | persisted `.mcstructure` library files |
| In-game 3D hologram (`mod_autobuilder_render.go`) | renders ghost boxes/markers to the Bedrock client |

## See

- Source: `internal/mcstructure/parse.go`, `internal/mcstructure/library.go`, `internal/mcstructure/placement.go`, `internal/hack/mod_autobuilder.go`, `internal/proxy/autobuild.go`, `internal/launcher/autobuild_api.go`
