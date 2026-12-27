---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/hack/mod_organizer.go
description: Sorts the inventory, an open chest, nearby chests and whole storage rooms, with shulker packing
---

# Organizer (`hack.Organizer`, `internal/organize`)

The Organizer moves the player's real items: inside the inventory, an open chest, chests nearby, or a whole storage area.

## Why this shape

`internal/organize` is pure: snapshots in, moves out, so item counts can be proven over random rooms. `hack.Organizer` only carries moves out, one at a time, and believes only what the server sends back.

## Shape

- `internal/organize`: `Categories`/`CategoryOf`, `Sort`, `Matching`, `Deposit`, `Restock`, `PlanStorage` (each group its own chest while there is room; groups stay where they are, `stay.go`), `NextHaul` (one container visit: first put, then take), `PlanBoxes`, `UnpackPlan`. A `Plan` keeps private trip state: make it once per job.
- `mod_organizer.go` (module, stops), `_api.go` (status and commands), `_local.go` (inventory, open chest, junk), `_near.go` (unload, restock), `_storage.go` (scan, plan, run), `_box.go` (put a shulker box down, fill it, pick it up), `_window.go` (opening containers without showing them), `_work.go` (moves and answers), `_save.go` (`organizer_<target>.json`).
- It refuses to run beside another job that uses the inventory. Junk needs a second press when a key or macro starts it.

Citations: `internal/organize/organize.go:7-45`, `internal/hack/mod_organizer_api.go:42-139`, `internal/hack/mod_organizer_save.go:96-143`.

## Connected to

- **owns:** `organizer_<target>.json` (rules, kit, hotbar, locked slots, area, junk list, last scan)
- **owned-by:** [hack-manager.md](hack-manager.md)
- **joins:** [hack-world.md](hack-world.md) (containers, stack requests), [../relay/proxy.md](../relay/proxy.md) (`builder_organizer.go`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/api/organizer`)
- **looks-like-but-is-not:** ChestStealer (only empties the open chest), the chest index (only remembers contents)

## If you change this

- **Hits:** `internal/launcher/organizer_api.go`, `internal/launcher/web/organizer.js`, `internal/macro/jobs.go` (job `organize`), `cmd/probebench/organizer.go`
- **Does not hit:** AutoBuild's own storage and shulker code (`mod_autobuilder_storage.go`, `_shulker.go`)

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (Jobs → Organizer) | everything |
| Keys and macros | sort, put away, restock, start, stop, junk |

## See

- Source: `internal/organize/organize.go`, `internal/hack/mod_organizer.go`, `internal/launcher/organizer_api.go`
