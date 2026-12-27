# Change-Impact Index

Open the listed cards **before** editing an area. This file is a catalog, not a waterfall copy—each card owns its exact `Hits` / `Does not hit` list.

## Forward: "If you are changing X, open these cards"

| If you are changing | Open these cards first |
|---|---|
| `cmd/proxy/main.go`, CLI flags, or startup wiring | [startup-and-auth.md](../processes/startup-and-auth.md), [proxy.md](../objects/relay/proxy.md), [config.md](../objects/relay/config.md) |
| `internal/proxy/relay.go`, `nethernet.go`, or auto-reconnect | [proxy.md](../objects/relay/proxy.md), [session-join-and-relay.md](../processes/session-join-and-relay.md), [target.md](../objects/relay/target.md) |
| `internal/clientpack/`, `internal/proxy/gamelook.go`, `internal/hack/mod_gamelook.go` (resource pack, Game Look) | [proxy.md](../objects/relay/proxy.md), [hack-manager.md](../objects/modules/hack-manager.md), [session-join-and-relay.md](../processes/session-join-and-relay.md) |
| Fog (`internal/hack/fog.go`): `World.SetFog` is the one owner of the game's fog list, shared by LavaGuard and Game Look | [hack-manager.md](../objects/modules/hack-manager.md), [hack-world.md](../objects/modules/hack-world.md) |
| Backup/restore (`*/backup.go`, `nav/waypoints_backup.go`, `launcher/backup_api.go`): every saved store it covers | [proxy.md](../objects/relay/proxy.md), [config.md](../objects/relay/config.md), [hack-manager.md](../objects/modules/hack-manager.md), [navigation.md](../objects/world-view/navigation.md), [input-automation.md](../objects/modules/input-automation.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/proxy/session.go`, packet loops, or action lines | [session.md](../objects/relay/session.md), [command-and-bind-dispatch.md](../processes/command-and-bind-dispatch.md), [module-catalog.md](../objects/surfaces/module-catalog.md) |
| `internal/proxy/access.go` or `mods.go` (`ModuleInfo`, in-game menu) | [module-catalog.md](../objects/surfaces/module-catalog.md), [world-launcher.md](../objects/surfaces/world-launcher.md), [hack-manager.md](../objects/modules/hack-manager.md) |
| `internal/config/` (`config.json`, `profiles.json`, hot-reload) or `internal/auth/` | [config.md](../objects/relay/config.md), [startup-and-auth.md](../processes/startup-and-auth.md) |
| `internal/hack/manager.go`, `module.go`, `presets.go`, or `offline.go` | [hack-manager.md](../objects/modules/hack-manager.md), [module-catalog.md](../objects/surfaces/module-catalog.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/hack/world.go`, `world_actions.go`, `livestate.go`, or slot/break locks | [hack-world.md](../objects/modules/hack-world.md), [diamond-miner.md](../objects/modules/diamond-miner.md), [autobuilder.md](../objects/modules/autobuilder.md) |
| Adding or editing a hack module (`internal/hack/mod_*.go`) | [hack-manager.md](../objects/modules/hack-manager.md), [hack-world.md](../objects/modules/hack-world.md) |
| `internal/miner/` or `mod_diamondminer*.go` | [diamond-miner.md](../objects/modules/diamond-miner.md), [hack-world.md](../objects/modules/hack-world.md), [xray.md](../objects/world-view/xray.md) |
| `internal/mcstructure/`, `mod_autobuilder*.go`, `proxy/autobuild.go`, or `launcher/autobuild_api.go` | [autobuilder.md](../objects/modules/autobuilder.md), [autobuild-workflow.md](../processes/autobuild-workflow.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `mod_buildtool*.go`, `mcstructure/{cells,shapes,cells_edit,encode,drafts}.go`, or the ghost blocks | [builder.md](../objects/modules/builder.md), [autobuilder.md](../objects/modules/autobuilder.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/organize/` or `mod_organizer*.go` | [organizer.md](../objects/modules/organizer.md), [hack-world.md](../objects/modules/hack-world.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/xray/` (outlines, `ChunkCache`, block hashes) | [xray.md](../objects/world-view/xray.md), [session.md](../objects/relay/session.md), [worldmap.md](../objects/world-view/worldmap.md) |
| `internal/nav/` or `internal/proxy/beacons.go` | [navigation.md](../objects/world-view/navigation.md), [worldmap.md](../objects/world-view/worldmap.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/worldmap/` or `/api/map*` | [worldmap.md](../objects/world-view/worldmap.md), [navigation.md](../objects/world-view/navigation.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/social/` or `internal/proxy/social.go` | [social.md](../objects/world-view/social.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/keybind/` or `internal/macro/` | [input-automation.md](../objects/modules/input-automation.md), [command-and-bind-dispatch.md](../processes/command-and-bind-dispatch.md), [world-launcher.md](../objects/surfaces/world-launcher.md) |
| `internal/launcher/mumu*.go`, `bridge_health.go`, `cmd/mumu-relay/`, or `internal/udprelay/` | [mumu-bridge.md](../objects/relay/mumu-bridge.md), [mumu-bridge-launch.md](../processes/mumu-bridge-launch.md), [build-and-deploy.md](../processes/build-and-deploy.md) |
| `internal/launcher/server.go` or `internal/launcher/web/*` | [world-launcher.md](../objects/surfaces/world-launcher.md), [module-catalog.md](../objects/surfaces/module-catalog.md) |
| `build.ps1`, `scripts/firewall-setup.ps1`, or `scripts/{start,stop,*startup}.ps1` | [build-and-deploy.md](../processes/build-and-deploy.md) |

## Backward: External consumers pointing INTO this repo

Nothing inside the codebase references these; breaking their paths, ports, or schemas fails silently outside the repo:

| External consumer | What it depends on | Owning card |
|---|---|---|
| **Windows Firewall inbound rule** (`scripts/firewall-setup.ps1`) | Exact path `<repo>\proxy.exe` (moving/renaming breaks firewall allow) | [build-and-deploy.md](../processes/build-and-deploy.md) |
| **Windows Startup folder shortcut** (`install-startup.ps1`) | Exact path `<repo>\scripts\start.ps1` and `<repo>\proxy.exe` | [build-and-deploy.md](../processes/build-and-deploy.md) |
| **User app-data dir** (`%APPDATA%\mcproxy\`) | Persisted schemas for `nethernet.pem`, `profiles.json` (incl. `hide_waypoint_labels`), `backup-undo.json` (state before the last restore), `waypoints.json`, `hacks.json`, `history.json` (finished job runs), `binds.json`, `autotunnel_trail_<target>.json` (AutoTunnel way out), `areamine_<target>.json` (Area Mine auto-saved selection), `automine_<target>.json` (Auto Mine blocks and types), `autobuild/structures/`, map PNG tiles, social logs | [config.md](../objects/relay/config.md), [hack-manager.md](../objects/modules/hack-manager.md), [navigation.md](../objects/world-view/navigation.md), [autobuilder.md](../objects/modules/autobuilder.md) |
| **MuMu Player (Android)** (`127.0.0.1:16416`) | In-guest binary `/data/local/tmp/mumu-relay` (`linux/amd64`), saved Bedrock server entry `127.0.0.1:19135`, ADB reverse TCP `19135` | [mumu-bridge.md](../objects/relay/mumu-bridge.md) |
| **Browser bookmarks / tabs** | `http://127.0.0.1:8787/` + legacy routes (`/hacks`, `/control`, `/map.html`, `/social.html`, `/macros.html`, `/settings`) | [world-launcher.md](../objects/surfaces/world-launcher.md) |
| **Local Bedrock Dedicated Server (`bds/`) & `scripts/minertest-*.sh`** | `config.bds.json`, `-control` HTTP `POST /api/command`, `proxy.exe` flags | [repo-leftovers.md](../objects/surfaces/repo-leftovers.md) |
