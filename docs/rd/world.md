# Task F: World Tools (`world`)

## Current State
- **Waypoints (`internal/nav/waypoints.go`, `internal/proxy/session.go`)**: `WaypointStore` already persists waypoints per-target (`Targets map[string][]Waypoint`) and per-dimension (`Dimension int32`, `ListInDimension`), with atomic temp-file writes and `Guidance()` bearing/distance math. Chat supports `.wp add|list|del|select|beacons` (no `.waypoint` alias).
- **Chest index (`internal/hack/mod_chestindex.go`)**: `ChestIndex` records opened container contents on `InventoryContent`/`InventorySlot` packets, persists to a single `chestindex.json` (non-synced `.tmp` rename), and handles `.find <item>` with plain substring matching on the nearest 5 containers.
- **Chunk decoding (`internal/xray/cache.go`, `blockat.go`, `xray.go`)**: `ChunkCache.Observe` receives `StartGame`, `LevelChunk`, `SubChunk`, `UpdateBlock`, `UpdateSubChunkBlocks`, and `ChangeDimension`. Falling sand and gravel (and blocks moved by pistons) come as `UpdateBlockSynced`; `plainBlockUpdate` in `internal/proxy/session.go` hands it to everything as a plain `UpdateBlock`, and the client still gets the original. Sub-chunk payloads use version 1/8/9 with packed varint palettes of FNV-1a hashed block runtime IDs; `xray.BlockName(id)` maps known hashes to `"minecraft:..."` names.
- **Launcher (`internal/launcher/server.go`)**: Loopback-only HTTP server with strict `default-src 'self'` CSP, same-origin POST enforcement, and optional interface assertions on `RuntimeProvider`.

## Gaps Found
1. **Waypoints**: Missing JSON export/import (`Export`/`Import` and `.wp export`/`import <file>`), missing nearest-5 query (`.wp near`), missing `.waypoint` alias, and no Launcher HTTP endpoints (`GET`/`POST /api/waypoints`).
2. **Chest index**: Not scoped per target (one shared `chestindex.json`), `save()` lacks `CreateTemp`+`Sync`, `.find` lacks fuzzy/multi-token matching and total result count, and no Launcher API (`GET /api/chests?q=`).
3. **Explored map**: No top-down explored map package, no bounded tile cache or PNG disk persistence, no map API (`GET /api/map.png`, `GET /api/map/meta`), and no `web/map.html` viewer.

## Chosen Design
- **Waypoints (`internal/nav/waypoints.go`)**:
  - Keep existing per-target, per-dimension store format intact.
  - Add `Dir()`, `ResolveDataFile()` (strictly confines filenames inside the data dir to prevent traversal), `Export()` (atomic JSON), `Import()` (validates, deduplicates, enforces cap, supports export/array/store formats), and `Nearest()` (same-dimension, sorted by 3D distance with `Guidance`).
  - Wire `.wp export`, `.wp import <file>`, `.wp near`, and `.waypoint` alias in `internal/proxy/session.go`.
- **Chest index (`internal/hack/mod_chestindex.go`)**:
  - Add `sync.RWMutex` for concurrent Launcher reads, `SetTarget(targetID)` for per-target files (`chestindex_<target>.json`, falling back to `chestindex.json` when unset to preserve backward compatibility), and atomic `CreateTemp`+`Sync`+`Rename` persistence.
  - Add fuzzy/partial matching (prefix-stripped substring, multi-token match, subsequence match, and 1-edit typo tolerance on words) plus total count in `.find` and exported `Search()`.
- **Explored map (`internal/worldmap`)**:
  - Tile grid of 16x16 chunks (256x256 blocks) per `(dim, tx, tz)` with a hard LRU cap (`DefaultMaxTiles = 16`, ~6 MB max RAM). Evicted dirty tiles persist atomically to PNG files in `<dataDir>/map/<target>/` and reload from disk on demand.
  - Async worker goroutine fed by a bounded channel (`Observe` drops work when full) so chunk decoding never blocks packet relay.
  - Reuses the Bedrock sub-chunk v1/v8/v9 storage decoder pattern and `xray.BlockName` with a compact block-to-colour table and neutral fallback.
- **Launcher API & Viewer (`internal/launcher/world_api.go`, `web/map.html`, `web/map.js`)**:
  - Add `worldProvider` optional interface on `RuntimeProvider` and register `/api/waypoints`, `/api/chests`, `/api/map.png`, `/api/map/meta` via one call in `server.go`.
  - Self-contained `web/map.html` + `web/map.js` (reusing `/style.css`, no inline scripts/styles for CSP compliance) renders `/api/map.png` and overlays player + waypoint markers on a `<canvas>`, refreshing every 3 s.

## Unverified Live
- Live Bedrock Realm chunk stream throughput and tile eviction under extended exploration (verified with synthetic v9 `LevelChunk`/`SubChunk` packets and channel-full drop tests).
- Visual rendering of `web/map.html` in a live browser against an active MuMu session (verified via `httptest` serving HTML/JS, PNG dimensions/colours, and JSON metadata).
