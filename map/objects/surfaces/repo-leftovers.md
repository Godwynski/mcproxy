---
type: object
cluster: surfaces
universe: leftover
status: verified
verified_date: 2026-12-16
entity: cmd/realms/main.go
description: Catalog of leftover diagnostic binaries, test harnesses, companion addons, root artifacts, and historical docs
---

# Repo Leftovers, Tools & Historical Docs

Non-production executables, local test harnesses, optional addons, root binary backups, and historical design docs present in the repo tree. Do not treat these as live production architecture or implement against ghost specs.

## Why this shape

Separating `leftover` and `ghost` trees onto one card stops cold agents from mistaking `docs/archive/plan-2026-11.md`, `docs/rd/*`, or root `proxy-*.exe` backups for active contracts, while documenting where real diagnostic and BDS test tools live when you explicitly need them.

## Shape

- **Diagnostic / benchmark CLIs (`leftover`):**
  - `cmd/realms/main.go`: standalone CLI to list Realms or headless `-join` test using `token.json`.
  - `cmd/minerbench/main.go`: offline A* pathfinder benchmark for `internal/miner`.
  - `cmd/elytrabench/main.go`: joins the local BDS headless, gives itself an elytra and measures whether server-authoritative movement accepts positions beyond its own glide simulation. Result 2026-12-06: it does not. Offsets are corrected and never add real distance, so a rocket-free elytra "fly" cannot work by packets. `-mode rescue` (`cmd/elytrabench/rescue.go`) replays `hack.VoidRescue`'s real inputs instead: result 2026-12-16 on BDS 1.26.71, glide + 6 rockets at pitch -80 climbed ~+180 blocks in 6 s; a deploy input sent while already gliding ends the glide.
  - `cmd/placebench/main.go`: joins the local BDS headless and measures which survival block placements the server accepts (reach, mid-air cells, supports behind walls, away-facing faces, aim, several per tick, while gliding), checking each cell with `/testforblock` via `scripts/bds_console.py`.
- **Local BDS test harness (`leftover`):** `bds/`, `bds-dl/`, `config.bds.json`, `scripts/bds_console.py`, `scripts/bdscmd.sh`, `scripts/minertest-*.sh`, `scripts/keytest.sh`, `scripts/packettest.sh` — used for local Bedrock Dedicated Server integration runs and `internal/proxy/autobuild*_bds_test.go`.
- **Companion Bedrock addon (`leftover`):** `addons/example-survival/` — optional Realm behavior pack (`/example:menu`, `/example:reset` referenced in `internal/launcher/server.go:349-350`).
- **Historical docs (`ghost` / `leftover`):** `docs/archive/plan-2026-11.md`, `docs/rd/*`, `docs/archive/hack-tasks/*`, `docs/plans/*` — past design briefs and task specs; superseded by live Go/JS code.
- **Root build/log clutter (`leftover`):** `proxy-*.exe`, `*.exe~`, `xray.test.exe`, `probe.exe`, `realms.exe`, `live.log`, `proxy-*.log`, `world-launcher.log`, `.backup/`, `graphify-out/`.

Citations: `cmd/realms/main.go:1-33`, `cmd/minerbench/main.go:1-10`, `cmd/elytrabench/main.go:1-10`, `cmd/placebench/main.go:1-8`, `internal/launcher/server.go:349-350`.

## Connected to

- **owns:** standalone diagnostic tools and local BDS harness
- **owned-by:** repo root
- **joins:** [../modules/diamond-miner.md](../modules/diamond-miner.md) (`cmd/minerbench`, `scripts/minertest-*.sh`), [../modules/autobuilder.md](../modules/autobuilder.md) (`bds/` BDS tests)
- **looks-like-but-is-not:** `cmd/proxy/` and `cmd/mumu-relay/` (the only live production binaries built by `build.ps1`)

## If you change this

- **Hits:** only the specific diagnostic tool or BDS script being edited
- **Does not hit:** `proxy.exe`, `mumu-relay`, `internal/launcher/web/`, or `scripts/start.ps1`

## Surfaces

| Surface | Role |
|---|---|
| Developer terminal | manually runs `cmd/realms`, `cmd/minerbench`, or `scripts/minertest-*.sh` |
| `go test ./...` | compiles `cmd/*` packages (must still build cleanly) |

## See

- Source: `cmd/realms/main.go`, `cmd/minerbench/main.go`, `scripts/minertest-run.sh`
