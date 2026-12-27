---
type: object
cluster: world-view
universe: live
status: verified
verified_date: 2026-12-25
entity: internal/nav/waypoints.go
description: Player pose/death tracker, per-target WaypointStore, entity index, HUD guidance, and 3D beacons
---

# Navigation & Waypoints (`internal/nav`, `proxy.beaconTracker`)

`internal/nav` tracks player pose, dimension, and last death (`Tracker`), indexes nearby entities (`EntityIndex`), persists up to 64 named waypoints per target (`WaypointStore`), and computes bearing/distance/Nether-converted guidance rendered via the 1 Hz HUD and `proxy.beaconTracker`.

## Why this shape

`nav.Tracker` and `nav.EntityIndex` observe packets independently of `hack.World` so core navigation (`.pos`, `.death`, `.wp`, HUD, beacons, `/map` waypoints) keeps working even when all hack modules are disabled or turned off. `WaypointStore` scopes bookmarks by `Target.ID` (`realm:<id>` or `server:<host:port>`) in `%APPDATA%/mcproxy/waypoints.json` using atomic `fsutil` writes.

## Shape

- `nav.Tracker`: observes client/server packets for pose, dimension, and `LastDeath` (persisted automatically on death in `internal/proxy/session.go:243-250`).
- `nav.WaypointStore`: per-target bookmarks (`MaxWaypointsPerTarget = 64`, `MaxWaypointNameLength = 40`) + `WaypointGuidance` (distance, bearing, cardinal, relative direction in words, Overworld/Nether `8x` conversion).
- Death timer (`deaths.go`): `ItemsLeft` is the least time dropped items still have (none with keepInventory or a fall into the void); `TakeItemNotice` says it once after respawn, and `/api/map/meta` sends `items_left` per death.
- Edits and history: `WaypointStore.Update` changes name, position or dimension in place (the launcher's **Edit**); each target keeps its last `MaxDeathHistory` (5) deaths, newest first, sent as `deaths` in `/api/map/meta`. `All`/`Check`/`ReplaceAll` (`waypoints_backup.go`) serve the backup.
- `.goto <waypoint>` walks to a saved waypoint in this dimension (`gotoWaypoint` in `internal/proxy/session.go`).
- `nav.EntityIndex`: bounded entity index (`NewEntityIndex(maxEntries)`).
- `proxy.beaconTracker`: renders in-world name labels (text shapes) for waypoints and last death, only for the dimension the player is in. The label grows with distance, so it stays readable at 64 blocks (further ones are drawn 64 blocks away).
- Turning the labels off is saved per target as `hide_waypoint_labels` in `profiles.json` ([../relay/config.md](../relay/config.md)).
- `.wp list [all]` and the in-game waypoint form show the current dimension (`waypointsHereLocked`); the launcher Map filters the same way (`placesIn` in `core.js`).

Citations: `internal/nav/state.go:55-70`, `internal/nav/waypoints.go:22-80`, `internal/nav/waypoints.go:175-202`, `internal/nav/waypoints.go:439-486`, `internal/proxy/world_bridge.go:201-232`, `internal/nav/entities.go:108-118`, `internal/proxy/beacons.go:58-63`, `internal/proxy/session.go:243-250`, `internal/nav/deaths.go:14-55`, `internal/proxy/session.go:261-263`.

## Connected to

- **owns:** `WaypointStore` (`waypoints.json`), `Tracker`, `EntityIndex`, `beaconTracker`
- **owned-by:** [../relay/proxy.md](../relay/proxy.md) (`WaypointStore`) and [../relay/session.md](../relay/session.md) (`Tracker`, `EntityIndex`, `beaconTracker`)
- **joins:** [worldmap.md](worldmap.md) (waypoints overlaid on `/map`), [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`world_api.go`, `/map`)
- **looks-like-but-is-not:** [../modules/hack-world.md](../modules/hack-world.md) (`hack.World` tracks entities/pose for cheat modules; `nav` tracks them for HUD/waypoints)

## If you change this

- **Hits:** `internal/proxy/session.go` (`.pos`, `.death`, `.wp`, `.hud`, `runHUDLoop`), `internal/proxy/world_bridge.go` (`WorldWaypoints`), `internal/launcher/world_api.go`, `internal/launcher/web/map.js`, `internal/launcher/web/places.js`, `internal/proxy/backup.go`
- **Does not hit:** `internal/hack/mod_*.go` (except `mod_vitalshud.go` if HUD packets overlap), `internal/mcstructure/`

## Surfaces

| Surface | Role |
|---|---|
| `%APPDATA%/mcproxy/waypoints.json` | persisted per-target waypoints and last-death coordinates |
| In-game chat (`.wp`, `.hud`, `.pos`, `.death`) | creates/selects/deletes waypoints and toggles HUD/beacons |
| World Launcher (`/map`, `/api/waypoints`) | lists, selects, edits, creates, and deletes waypoints; lists earlier deaths |

## See

- Source: `internal/nav/waypoints.go`, `internal/nav/waypoints_backup.go`, `internal/nav/deaths.go`, `internal/nav/state.go`, `internal/nav/entities.go`, `internal/proxy/beacons.go`, `internal/proxy/world_bridge.go`
