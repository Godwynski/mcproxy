---
type: object
cluster: world-view
universe: live
status: verified
verified_date: 2026-12-08
entity: internal/worldmap/worldmap.go
description: Bounded async top-down explored map renderer with LRU PNG tile persistence
---

# WorldMap (`worldmap.WorldMap`)

`worldmap.WorldMap` builds a top-down explored map from incoming Bedrock `LevelChunk` / `SubChunk` packets on a bounded async worker queue and evicts/persists 256×256-block (`16×16` chunks) tiles as PNG files on disk.

## Why this shape

Chunk decoding and PNG encoding must never stall the `serverToClient` packet pump. `WorldMap` decouples packet arrival via a bounded channel (`DefaultQueueSize = 256`) and caps RAM with an LRU tile cache (`DefaultMaxTiles = 16`), flushing dirty tiles to disk under `%APPDATA%/mcproxy/` and serving stitched PNGs + metadata to the World Launcher `/map` tab.

## Shape

- Tile geometry: `TileChunks = 16`, `TileSize = 256` blocks per tile, keyed by `tileKey{dim, tx, tz}` with `image.NRGBA` + `topY` heightmap.
- `WorldMap` (`New(cfg Config)`): async worker + LRU eviction + PNG persistence + stitched map rendering for HTTP export. A render checks each missing tile file once (`Stats.DiskMisses`).
- Decoding: `decode.go` & `colors.go` reuse `internal/xray` block-state hash lookups to map top surface blocks to RGB colors.

Citations: `internal/worldmap/worldmap.go:30-66`, `internal/worldmap/worldmap.go:116-141`, `internal/worldmap/decode.go`, `internal/worldmap/colors.go`.

## Connected to

- **owns:** explored PNG tiles on disk, in-memory LRU tile cache
- **owned-by:** [../relay/session.md](../relay/session.md)
- **joins:** [xray.md](xray.md) (block hash decoding), [navigation.md](navigation.md) (waypoints overlaid on `/map`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`/api/map.png`, `/api/map/meta`)
- **looks-like-but-is-not:** [../modules/hack-world.md](../modules/hack-world.md) (`hack.World` is live gameplay state, not a tile map) and `launcher.World` (Android save folder on MuMu)

## If you change this

- **Hits:** `internal/proxy/world_bridge.go`, `internal/launcher/world_api.go` (`/api/map.png`, `/api/map/meta`), `internal/launcher/web/map.js` & `home.js` (minimap)
- **Does not hit:** `internal/hack/`, `internal/miner/`, `internal/mcstructure/`

## Surfaces

| Surface | Role |
|---|---|
| `proxy.session` (`serverToClient`) | enqueues chunk packets asynchronously |
| `%APPDATA%/mcproxy/` map tile directory | stores persisted PNG tiles per target/dimension |
| World Launcher (`/map`, `/` minimap, `/api/map.png`, `/api/map/meta`) | renders explored map and metadata |

## See

- Source: `internal/worldmap/worldmap.go`, `internal/worldmap/decode.go`, `internal/worldmap/colors.go`, `internal/launcher/world_api.go`
