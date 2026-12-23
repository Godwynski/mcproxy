---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-23
entity: internal/hack/world.go
description: Live packet-tracked mirror of player state, entities, inventory, containers, and cooperative slot/break locks
---

# Hack World (`hack.World`, `hack.Self`, `hack.Entity`)

`hack.World` is the in-memory game-state mirror maintained from client and server packets for all hack modules: local player pose/vitals/hotbar (`Self`), tracked mobs/players/items (`Entity`), inventory/containers, block reader hooks, and cooperative bitmask locks (`slotBorrows`, `activeBreaks`, `toolJobs`).

## Why this shape

Every module needs consistent player coordinates, health, entity positions, and inventory without duplicating packet parsers. Storing `Self.Pos` as Bedrock's raw `PlayerAuthInput.Position` (eye position = feet + `EyeHeight` `1.62`) avoids drift across movement and combat modules, while bitmask flags (`slotBorrow`, `breakOwner`, `toolJob`) prevent modules like `AutoEat`, `AutoTorch`, `AutoTool`, `DiamondMiner`, and `AutoBuilder` from fighting over the held hotbar slot or breaking actions.

## Shape

- `Self`: `Pos` (eye pos), `Yaw`/`Pitch`, `Tick`, `Health`, `Hunger`, `MoveSpeed`, `Dimension`, `HeldSlot`, `OnGround`, `Dead`, `Gliding` (server glide flag from `SetActorData`, used by `VoidRescue`), plus cooperative bitmasks `slotBorrows` (including `slotBorrowAutoPlacer`, `slotBorrowVoidRescue`, `slotBorrowAutoShield` for its shield hand-swap, `slotBorrowElytra` while the elytra pilot fires a rocket), `activeBreaks`, `toolJobs`, and `activeMoves` (`moveOwnerMiner`, `moveOwnerAutoTunnel`, `moveOwnerSurface`, `moveOwnerPacketMove`, `moveOwnerElytra`, `moveOwnerAutoBuilder`).
- `Entity`: `RuntimeID`, `UniqueID`, `Type`, `Name`, `ItemName`/`ItemCount` (dropped item info from `AddItemActor`), `Pos`, `Yaw`/`Pitch`, `Health`, `Width`/`Height`/`Scale`, `IsPlayer`, `Owner` (who threw or cast it: AutoFish finds its own hook), `Label()` (the plain name for messages), `IsHostile()` (zombified piglins treated as neutral), `IsItem()`, `IsLiving()`.
- Inventory & containers: `world_inventory.go` (optimistic zero-delay client `ItemStackRequest`/`ItemStackResponse` tracking with rollback) + `invscreen.go` (the shared inventory screen and the router for answers to modules' own requests; `World.applyStackSlots` copies accepted stack IDs back) + `containers.go` + `world_actions.go` handle `ItemStackRequest` / `InventoryTransaction` swaps and container indexing.
- `World.moveToHotbar` (`world_inventory.go`): moves an inventory stack to a hotbar slot for a module (VoidRescue and Elytra rockets). Worn armour gets its wear from `PlayerArmourDamage` (total damage), which is the only packet that reports it.
- Live snapshot: `livestate.go` exports `LiveState` (including `Area`/`AreaActive`, `Placer`/`PlacerActive`, `Elytra` flight status and `Corrections`, the server's movement corrections since joining) for World Launcher's `/api/live` HUD.

- Digging: block actions (`blockBreaker`, `world_actions.go`) go on `PlayerAuthInput` only. BDS 1.26.70 kicks "for exploiting" when an abort arrives as a `PlayerAction` packet. A module turned off mid-block still owes the abort: the manager sends it for every `digger` (`manager.go`), so a new module that owns a `blockBreaker` must implement `digging()`.

Citations: `internal/hack/world.go:18-39`, `internal/hack/world.go:102-186`, `internal/hack/world.go:364`, `internal/hack/livestate.go`, `internal/hack/world_actions.go`, `internal/hack/invscreen.go`.

## Connected to

- **owns:** `Self`, tracked `Entity` map, inventory/container state, `LiveState` builder
- **owned-by:** [hack-manager.md](hack-manager.md)
- **joins:** [../world-view/xray.md](../world-view/xray.md) (block lookup bridge via `ChunkCache`), [diamond-miner.md](diamond-miner.md), [autobuilder.md](autobuilder.md), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/api/live`)
- **looks-like-but-is-not:** `launcher.World` (Android save folder on MuMu) and [../world-view/worldmap.md](../world-view/worldmap.md) (`worldmap.WorldMap`, top-down explored PNG map)

## If you change this

- **Hits:** all `internal/hack/mod_*.go` modules, `internal/hack/world_actions.go`, `internal/hack/livestate.go`, `internal/hack/slot_coop_test.go`, `internal/proxy/relay.go` (world initialization on StartGame)
- **Does not hit:** `internal/nav/` (`nav.Tracker` and `nav.EntityIndex` observe packets independently), `internal/worldmap/`

## Surfaces

| Surface | Role |
|---|---|
| `hack.Manager` packet hooks | updates `World` on every client and server packet |
| `internal/hack/mod_*.go` | reads state and acquires `slotBorrows`/`activeBreaks`/`toolJobs` |
| World Launcher (`/api/live`) | reads `LiveState` snapshot (HP, food, pos, hotbar, miner/autobuild status) |

## See

- Source: `internal/hack/world.go`, `internal/hack/world_inventory.go`, `internal/hack/world_actions.go`, `internal/hack/livestate.go`, `internal/hack/containers.go`, `internal/hack/invscreen.go`, `internal/hack/targets.go`
