# mcproxy

Local man-in-the-middle proxy for Minecraft Bedrock Edition 1.26.70 (protocol 2259) in Go, with a local World Launcher web UI, X-ray outlines, navigation, AutoBuild, and toggleable survival/hack modules.

## Where things live

| Path | What it holds |
|---|---|
| `map/` | **System map** — start at [map/AGENTS.md](map/AGENTS.md) for architecture, object cards, processes, and change-impact |
| `cmd/` | Executables: `proxy` (main binary), `mumu-relay` (Android UDP relay), plus diagnostic tools (`realms`, `minerbench`, `elytrabench`, `placebench`) |
| `internal/` | All Go packages (`proxy`, `hack`, `launcher`, `xray`, `miner`, `mcstructure`, `nav`, `worldmap`, `config`, `auth`, `keybind`, `macro`, `social`, `supervise`, `udprelay`, `fsutil`, `logging`, `version`) |
| `scripts/` | Operational PowerShell scripts (`start.ps1`, `stop.ps1`, `install-startup.ps1`) and BDS test harnesses |
| `docs/` | Historical design briefs (`docs/rd/`), module task specs (`docs/hack/`), and plans (`docs/superpowers/`) — not the source of truth |
| `README.md` | Setup, CLI flags, config keys, and user-facing feature guide |

## Route by task

| If you are | Go to |
|---|---|
| Orienting or checking what a change hits | [map/AGENTS.md](map/AGENTS.md) |
| Checking change impact before editing | [map/effects/CONTEXT.md](map/effects/CONTEXT.md) |
| Looking up a subsystem or type | [map/objects/CONTEXT.md](map/objects/CONTEXT.md) |
| Tracing a runtime flow or build/deploy | [map/processes/CONTEXT.md](map/processes/CONTEXT.md) |
| Building or testing | `.\build.ps1` (runs `go vet ./...`, `go test ./... -count=1`, builds `proxy.exe` + `mumu-relay`) |

## Rules

- Code in `cmd/` and `internal/` is the source of truth. Do not treat `docs/` or `PLAN.md` as current behavior without verifying against code.
- Check `map/effects/CONTEXT.md` before modifying shared interfaces (`proxy.Proxy`, `hack.World`, `hack.Manager`, `launcher` APIs, or `%APPDATA%/mcproxy` schemas).
- After any code change, run `python -I map/_tools/heal.py`. If it exits 1, heal the cards it lists ([map/CONTEXT.md](map/CONTEXT.md#healing)) before finishing.
