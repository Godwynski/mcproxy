# mcproxy System Map

Walkable edit graph for `mcproxy` (`cmd/`, `internal/`, `scripts/`, `build.ps1`). Source code stays the source of truth; this map cites `path:line` and never copies specs.

## Universes

| Universe | Meaning |
|---|---|
| **live** | Active production path. Implement and cite against these. |
| **leftover** | Still present, no longer the primary path (e.g. glass X-ray code, root backup `.exe`s). Touch only if in scope. |
| **ghost** | Named in historical docs (`docs/archive/plan-2026-11.md`, `docs/rd/`) or unmounted stubs, not wired. Do not implement against these. |

## Name collisions (read before opening cards)

| Term | Code / File | Meaning |
|---|---|---|
| **World Launcher** | `internal/launcher` + `web/` | Local HTTP server & embedded SPA at `127.0.0.1:8787` |
| **World** (×3) | `hack.World` / `launcher.World` / `worldmap.WorldMap` | Live packet state / Android MuMu save / PNG explored map |
| **Mods / Hacks** | `proxy.ModuleInfo` vs `hack.Module` | `.mods` & `/mods` merge built-in proxy features + `hack_` cheat modules |
| **Target** (×2) | `config.TargetConfig` vs `proxy.Target` | Static JSON entry in `config.json` vs resolved runtime upstream |
| **Preset** (×2) | `xray.Preset*` vs `hack.Manager` presets | Ore filter preset (`all`/`overworld`/`nether`) vs saved hack module snapshot |
| **Config / Profile / Hacks** | `config.json` / `profiles.json` / `hacks.json` | Startup config (repo root) / X-ray+HUD prefs / hack toggles (`%APPDATA%/mcproxy/`) |
| **Miner** (×2) | `internal/miner` vs `hack.DiamondMiner` | Pure A* pathfinder library vs live `miner` module state machine |
| **AutoBuild** (×3) | `internal/mcstructure` / `hack.AutoBuilder` / `proxy.AutoBuildView` | `.mcstructure` parser+library / build module / session-scoped API |

## Where to go

| If you need | Open |
|---|---|
| How to walk, inventory, verification rules | [CONTEXT.md](CONTEXT.md) |
| What a change hits (and external consumers) | [effects/CONTEXT.md](effects/CONTEXT.md) |
| A subsystem, struct, or store (nouns) | [objects/CONTEXT.md](objects/CONTEXT.md) |
| A runtime or build/deploy flow (verbs) | [processes/CONTEXT.md](processes/CONTEXT.md) |
| Card schema and frontmatter rules | [_meta/schema.md](_meta/schema.md) |
| Is the map current? Which cards drifted? | [_status.md](_status.md) (generated) |

## Maintenance (run from repo root)

- One command: `python -I map/_tools/heal.py`. It re-anchors moved citations, flags drifted cards `stale`, rebuilds `_index.md` / `_graph.jsonl` / `viz.html`, checks links, writes `_status.md`. Exit 1 = heal per [CONTEXT.md](CONTEXT.md#healing).
- It also runs from `build.ps1` and as a Claude Code Stop hook (`.claude/settings.json`).
- Tests: `python -I map/_tools/test_heal.py`
