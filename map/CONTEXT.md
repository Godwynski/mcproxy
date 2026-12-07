# How to walk the mcproxy System Map

Load only what the current task needs: `AGENTS.md` + one router (`objects/CONTEXT.md`, `processes/CONTEXT.md`, or `effects/CONTEXT.md`) + the 1–3 cards relevant to your edit (stay under ~8,000 tokens). Never slurp the whole `objects/` tree.

## Reading order

1. Start at [AGENTS.md](AGENTS.md) to resolve colliding names and pick a router.
2. Before editing any file, check [effects/CONTEXT.md](effects/CONTEXT.md) to see which cards to open and which external consumers point into the repo.
3. Open only the named object or process cards, then follow their `See` links straight to source code.

## Repo inventory (classified)

| Area | Role | Universe | Notes |
|---|---|---|---|
| `cmd/proxy/`, `cmd/mumu-relay/` | Product (live binaries) | **live** | Main Windows proxy + Linux/Android UDP relay |
| `internal/*` (18 packages) | Product (core source) | **live** | Source of truth; see [objects/CONTEXT.md](objects/CONTEXT.md) |
| `internal/launcher/web/` | Product (embedded SPA) | **live** | Embedded via `//go:embed web` in `internal/launcher/server.go:29` |
| `build.ps1`, `firewall-setup.ps1`, `scripts/{start,stop,*startup}.ps1` | Factory / Ops | **live** | Build, firewall, background service lifecycle |
| `config.json`, `config.example.json`, `macros.example.json` | Config / Reference | **live** | Runtime config + example templates (`token.json` is local secret) |
| `cmd/probe/`, `cmd/realms/`, `cmd/minerbench/` | Diagnostic / Bench | **leftover** | Standalone CLI tools; see [repo-leftovers.md](objects/surfaces/repo-leftovers.md) |
| `bds/`, `config.bds.json`, `scripts/minertest-*.sh`, `scripts/bds*` | Test harness | **leftover** | Local Bedrock Dedicated Server + integration scripts |
| `addons/example-survival/` | Companion pack | **leftover** | Optional Bedrock addon (`/example:menu`); not required by proxy |
| `docs/rd/`, `docs/hack/`, `docs/superpowers/`, `PLAN.md`, `UI_*.md` | Historical specs | **ghost** / **leftover** | Past briefs and plans; never cite as current behavior without checking code |
| Root `proxy-*.exe`, `*.exe~`, `*.log`, `*.err`, `.backup/`, `bds-dl/`, `graphify-out/` | Dead / Artifacts | **leftover** | Build backups, diagnostic logs, generated graph artifacts |

## Verification rules

- `status: verified` requires `verified_date`, exact `path:line` citations, and checked `Hits` / `Does not hit` lists.
- If a comment or doc disagrees with Go/JS code, the code wins and the card notes the mismatch.
- Never hand-edit generated files: `_index.md`, `_status.md`, `_graph.jsonl`, `viz.html`, `_meta/anchors.json`.
- Run `python -I map/_tools/heal.py` after any code or map edit; exit 0 is required.

## Healing

`heal.py` fixes what a script can (citations whose lines only moved) and flags the rest. The agent half:

1. Run `python -I map/_tools/heal.py`, open [_status.md](_status.md).
2. **Stale card:** open the card and the cited source ranges. Fix citations, Shape, and Hits / Does not hit against the code. Set `status: verified` and `verified_date:` to today; a status flip without a new date is not accepted.
3. **Broken citation:** the cited file or range is gone. Re-cite the code that now owns the fact.
4. **Uncovered package:** name it in the owning card's Shape and See, or copy `_templates/object.md` as a `status: stub` card. Add a row to [effects/CONTEXT.md](effects/CONTEXT.md) if edits there hit other cards.
5. Rerun `heal.py` until it exits 0. Only touch the cards listed; never rewrite healthy ones.
