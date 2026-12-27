---
type: process
status: verified
verified_date: 2026-12-26
description: Importing .mcstructure files, binding session scope, previewing holograms, and executing survival AutoBuild
consumes: [../objects/modules/autobuilder.md, ../objects/modules/hack-world.md, ../objects/world-view/xray.md]
produces: [../objects/modules/autobuilder.md, ../objects/surfaces/world-launcher.md]
---

# autobuild-workflow

Imports `.mcstructure` NBT blueprints (or Java schematics, converted) into the local library, or takes a plan the Builder made, binds build control to the authorized player session, renders a 3D hologram preview, and drives survival block placement/excavation/material staging on the 20 Hz hack tick.

## Input → Movement → Output

Takes an uploaded `.mcstructure` file and placement parameters (origin, rotation, mirror, layer mode) from the Jobs → AutoBuild panel. Parses and stores the structure in `%APPDATA%/mcproxy/autobuild/structures`, verifies session ownership via SHA-256 `(targetID, XUID)`, computes exact block hashes and placement plans, and executes tick-paced survival placements while reporting progress to `/api/autobuild`.

## Why this shape

Session-scoped ownership (`bindAutoBuild`) prevents a stale browser tab or a reconnect to a different Realm from sending build actions to the wrong world. Separating `mcstructure` parsing/planning from `hack.AutoBuilder` lets preview/material lists work offline in the web UI before a player even joins.

## Steps

1. User uploads a `.mcstructure` file to `POST /api/autobuild/import` (`internal/launcher/autobuild_api.go:18`, `internal/launcher/autobuild_api.go:32`, `internal/launcher/autobuild_api.go:63`); `internal/mcstructure/parse.go` validates volume/block caps and saves it to `mcstructure.Library` (`internal/mcstructure/library.go:23`, `internal/proxy/autobuild.go:36-41`).
2. User previews layers and material counts via `GET /api/autobuild/preview` (`internal/launcher/autobuild_api.go:30`).
3. When a player joins, `Proxy.bindAutoBuild` computes a SHA-256 scope from `(target.ID, XUID)` and registers the owning session (`internal/proxy/autobuild.go:43-60`); the relay also calls `SetRealmTarget(target.IsRealm)`, which turns on Realm-safe placement timing for Realm targets (`internal/proxy/relay.go:955`, `internal/hack/mod_autobuilder.go:274-286`).
4. User starts, stops, resumes, or configures a build via `POST /api/autobuild/action` (`internal/launcher/autobuild_api.go:33`), which checks `TargetID` and `Session` match before forwarding `hack.BuilderCommand` to `AutoBuilder` (`internal/proxy/autobuild.go:17-34`).
5. On each 50 ms `OnTick`, `AutoBuilder` compares the `Blueprint` against `ChunkCache` blocks, acquires `slotBorrowAutoBuilder`/`breakOwnerAutoBuilder`, handles walking, climbing on supports, excavation/scaffolding/crafting/furnace/inventory staging, places blocks (in pipelined batches of standalone ClickBlock transactions tracked by `placementTracker` with ledger-predicted held counts, `internal/hack/mod_autobuilder_batch.go:13-307`), and updates 3D hologram shapes (`internal/hack/mod_autobuilder.go:863`, timeouts and state types at `internal/hack/mod_autobuilder.go:17-82`).

## If you change this

- **Hits:** `internal/mcstructure/`, `internal/hack/mod_autobuilder*.go`, `internal/proxy/autobuild.go`, `internal/launcher/autobuild_api.go`, `internal/launcher/web/autobuild*.js`, `internal/proxy/autobuild*_bds_test.go`
- **Does not hit:** `internal/social/`, `internal/keybind/`

## Surfaces

| Surface | Role |
|---|---|
| World Launcher (Jobs → AutoBuild, `/api/autobuild/*`) | import, preview, material checklist, start/stop/resume/verify controls |
| `%APPDATA%/mcproxy/autobuild/structures/` | persisted `.mcstructure` files |
| Bedrock client | receives 3D hologram preview shapes and survival placement actions |

## See

- Objects: [../objects/modules/autobuilder.md](../objects/modules/autobuilder.md), [../objects/modules/hack-world.md](../objects/modules/hack-world.md), [../objects/surfaces/world-launcher.md](../objects/surfaces/world-launcher.md)
- Source: `internal/mcstructure/parse.go`, `internal/hack/mod_autobuilder.go`, `internal/proxy/autobuild.go`, `internal/launcher/autobuild_api.go`
