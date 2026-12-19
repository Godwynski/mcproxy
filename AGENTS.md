# mcproxy

Local man-in-the-middle proxy for Minecraft Bedrock Edition 1.26.70 (protocol 2259) in Go, with a local World Launcher web UI, X-ray outlines, navigation, AutoBuild, and toggleable survival/hack modules.

## Where things live

| Path | What it holds |
|---|---|
| `map/` | **System map** — start at [map/AGENTS.md](map/AGENTS.md) for architecture, object cards, processes, and change-impact |
| `cmd/` | Executables: `proxy` (main binary), `mumu-relay` (Android UDP relay), plus diagnostic tools (`realms`, `minerbench`, `elytrabench`, `placebench`, `probebench`) |
| `internal/` | All Go packages (`proxy`, `hack`, `launcher`, `xray`, `miner`, `mcstructure`, `nav`, `worldmap`, `config`, `auth`, `keybind`, `macro`, `social`, `supervise`, `udprelay`, `fsutil`, `logging`, `version`) |
| `scripts/` | Ops scripts (`start.ps1`, `stop.ps1`, `install-startup.ps1`, `firewall-setup.ps1`), BDS/miner harnesses, `check.py` workspace rules, `emulator/` |
| `docs/` | [CONVENTIONS.md](docs/CONVENTIONS.md) (workspace rules), `plans/`, `rd/` (research), `archive/` — notes, not the source of truth |
| `README.md` | Setup, CLI flags, config keys, and user-facing feature guide |

## Route by task

| If you are | Go to |
|---|---|
| Orienting or checking what a change hits | [map/AGENTS.md](map/AGENTS.md) |
| Checking change impact before editing | [map/effects/CONTEXT.md](map/effects/CONTEXT.md) |
| Looking up a subsystem or type | [map/objects/CONTEXT.md](map/objects/CONTEXT.md) |
| Tracing a runtime flow or build/deploy | [map/processes/CONTEXT.md](map/processes/CONTEXT.md) |
| Adding, moving or deleting anything (feature, module, command, UI control, doc, script, file) | [docs/CONVENTIONS.md](docs/CONVENTIONS.md) |
| Building or testing | `.\build.ps1` (vet, Go tests, launcher UI tests, `scripts/check.py` workspace rules; builds `proxy.exe`) |

## Rules

- This file plus [docs/CONVENTIONS.md](docs/CONVENTIONS.md) is the one rulebook for every agent (Claude, Codex, Gemini, Orca workers). New rules go there, not in tool-specific files.
- Code in `cmd/` and `internal/` is the source of truth. Verify anything in `docs/` against code before relying on it.
- Check `map/effects/CONTEXT.md` before modifying shared interfaces (`proxy.Proxy`, `hack.World`, `hack.Manager`, `launcher` APIs, or `%APPDATA%/mcproxy` schemas).
- After any code change, run `python -I map/_tools/heal.py`. If it exits 1, heal the cards it lists ([map/CONTEXT.md](map/CONTEXT.md#healing)) before finishing.
- Done means `.\build.ps1` is green. Commit through the hooks (`.githooks/pre-commit` runs the same workspace and map checks).
