---
type: object
cluster: modules
universe: live
status: verified
verified_date: 2026-12-26
entity: internal/hack/mod_buildtool.go
description: In-game Builder that turns shapes, copies, replacements and undo into AutoBuild jobs, with see-through ghost blocks
---

# Builder (`hack.BuildTool`, module `buildtool`)

The Builder turns two points picked in the game into a plan (shape, extend, copy, paste, replace, level) and hands it to AutoBuild. The product word is "Builder"; the Go type is `BuildTool`.

## Why this shape

Every tool makes a list of `mcstructure.Cell`, written as a normal structure (`EncodeCells`) and stored as a library draft. AutoBuild then runs it like any imported file, so preview, supplies, walking, retries and resuming exist once.

## Shape

- `internal/mcstructure`: `shapes.go` (`ShapeCells`), `cells_edit.go` (turn, mirror, repeat, extend, replace, copy, level), `encode.go`, `drafts.go` (`ImportDraft`, `RemoveDrafts`), `javaformat*.go` (`.litematic`, `.schem`, `.nbt` import).
- `mod_buildtool.go` (options, commands), `_plan.go` (working out the plan), `_tap.go` (taps in the game), `_view.go` (outlines), `_build.go` (jobs, undo, status), `_journal.go` (what the server confirmed, saved beside the job as `.undo.json`).
- Ghosts: `mod_autobuilder_ghost.go`, `clientpack/ghosts.go`, `proxy/ghosts.go`. Blocks only this client knows are added to a copy of `StartGame`; every client packet that could name one is rewritten or dropped before it goes up.
- Undo is a new plan of the blocks before, for cells that still hold what was built.

Citations: `internal/hack/mod_buildtool.go:75-131`, `internal/hack/mod_buildtool_journal.go:29-60`, `internal/mcstructure/cells.go:5-29`, `internal/clientpack/ghosts.go:1-174`, `internal/proxy/ghosts.go:1-22`.

## Connected to

- **owns:** drafts in the structure library, the undo journal
- **owned-by:** [hack-manager.md](hack-manager.md)
- **joins:** [autobuilder.md](autobuilder.md) (runs every plan), [../relay/proxy.md](../relay/proxy.md) (`builder_organizer.go`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/api/builder`)
- **looks-like-but-is-not:** Auto Place (`mod_autoplacer.go`), the older box filler with its own click loop

## If you change this

- **Hits:** `internal/launcher/builder_api.go`, `internal/launcher/web/builder.js`, AutoBuild's journal hooks, `cmd/probebench/organizer.go`
- **Does not hit:** `internal/organize/`, the miners

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (Jobs → Builder) | picks tool, points, changes; builds, undoes, saves |
| Taps in the game, keys and macros | set points, turn, mirror, build, undo |

## See

- Source: `internal/hack/mod_buildtool.go`, `internal/mcstructure/shapes.go`, `docs/plans/2026-12-25-all-in-one-builder.md`
