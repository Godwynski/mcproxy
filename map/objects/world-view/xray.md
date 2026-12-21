---
type: object
cluster: world-view
universe: live
status: verified
verified_date: 2026-12-21
entity: internal/xray/xray.go
description: Frame-based X-ray ore/storage outlines, bounded ChunkCache, and block-hash catalog
---

# X-ray & Chunk Cache (`internal/xray`)

`internal/xray` caches bounded raw `LevelChunk` and `SubChunk` payloads (`ChunkCache`), indexes target ore/storage block hashes (`Filter`), and renders 3D wireframe outlines (`OutlineTracker`, `Visuals`) to the Bedrock client.

## Why this shape

`ChunkCache` (starts at `512` columns, LRU eviction; `PrunePublisher` grows it to the server view radius, capped at 4096 columns, so the nearest chunks, which load first, are not the first evicted) serves double duty: it indexes ore and container coordinates for instant X-ray outline toggling and serves block lookups (`blockat.go`) to `DiamondMiner` and `AutoBuilder`. Glass X-ray mode was removed (`internal/proxy/session.go:486-487`: `"Glass X-ray was removed. X-ray now always uses frames: .xray outline or .xray storage"`). `fillerBlocks` and `restoreClickedBlock` are gone; only `StyleGlass` and `StyleBoth` constants remain in `internal/xray/outline.go:64-76` to normalize legacy profiles and reject old commands.

## Shape

- `Filter` + `Config`: ore presets (`PresetAll`, `PresetOverworld`, `PresetNether`, `PresetCustom`), `SelectedOres`, `SearchBlock`, and lock-free init-time `blockNames`/`blockStates` hash tables (requires `StartGame.UseBlockNetworkIDHashes`).
- `ChunkCache`: thread-safe LRU of `ChunkKey` columns + `SubChunkKey` sub-chunks + indexed `targets` map; also answers `SubChunkRequest` replays and provides `BlockAt` lookups.
- `OutlineTracker` & `Visuals`: manages client-side 3D debug-shape wireframe boxes and auto night-vision visuals, synced on chunk/block updates and dimension changes.

Citations: `internal/xray/xray.go:26-84`, `internal/xray/cache.go:13-83`, `internal/xray/cache.go:546-564`, `internal/xray/outline.go:64-76`, `internal/xray/outline.go:355-366`, `internal/xray/visuals.go:18-36`, `internal/proxy/session.go:486-487`, `internal/proxy/session.go:503-544`.

## Connected to

- **owns:** `ChunkCache`, `Filter`, `OutlineTracker`, `Visuals`, hashed block-state lookup tables (`subchunkids.go`, `blockat.go`)
- **owned-by:** [../relay/session.md](../relay/session.md)
- **joins:** [../modules/diamond-miner.md](../modules/diamond-miner.md) (`ResolveBlockHashes`, `ChunkCache`), [../modules/autobuilder.md](../modules/autobuilder.md) (`ChunkCache`), [worldmap.md](worldmap.md) (block decoding helpers)
- **looks-like-but-is-not:** `hack.Manager` presets in [../modules/hack-manager.md](../modules/hack-manager.md) (`xray.Preset*` selects ore groups, not hack module snapshots)

## If you change this

- **Hits:** `internal/proxy/session.go` (`handleXrayCommandLocked`, `syncOutlinesLocked`), `internal/config/profiles.go` (persisted X-ray preset/style/ores), `internal/hack/mod_diamondminer.go` & `mod_autobuilder.go` (block hash resolution), `internal/worldmap/decode.go`
- **Does not hit:** `internal/launcher/mumu.go`, `internal/social/`, `internal/macro/`

## Surfaces

| Surface | Role |
|---|---|
| In-game chat (`.xray ...`, `.xstats`) | toggles outlines/storage/search and reports cache stats |
| World Launcher (`/` Play X-ray buttons, `/mods`) | toggles X-ray Off/Ores/Storage via `/api/command` |
| `DiamondMiner` / `AutoBuilder` / `WorldMap` | reads cached chunk blocks and block-name hash tables |

## See

- Source: `internal/xray/xray.go`, `internal/xray/cache.go`, `internal/xray/outline.go`, `internal/xray/visuals.go`, `internal/xray/blockat.go`, `internal/xray/subchunkids.go`
