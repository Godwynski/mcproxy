# Workspace cleanup (2026-12-16)

Rules live in [../CONVENTIONS.md](../CONVENTIONS.md); `scripts/check.py` enforces the mechanical ones.

## Done

- Rulebook: `docs/CONVENTIONS.md`, linked from `AGENTS.md` (read by Claude via `CLAUDE.md`, Gemini via `GEMINI.md`, Codex natively).
- Gate: `scripts/check.py` + `scripts/test_check.py`, run by `build.ps1`, `.githooks/pre-commit` (installed via `core.hooksPath`) and the Claude Stop hook.
- `build.ps1` now runs the launcher UI tests (`node --test internal/launcher/*.mjs`), which nothing ran before.
- Moved (git mv): `PLAN.md` → `docs/archive/plan-2026-11.md`; `docs/hack/` → `docs/archive/hack-tasks/`;
  `docs/logo-candidates/` → `docs/archive/`; `android-bedrock-on-pc/README.md` → `docs/archive/wsa-android-bedrock.md`;
  `internal/miner/review-perf.md` → `docs/rd/miner-review-perf.md`; `docs/superpowers/plans/*` → `docs/plans/`;
  `firewall-setup.ps1` → `scripts/` (now targets the repo-root `proxy.exe`); `emulator-restore.sh` and
  `emulator-packages-before.txt` → `scripts/emulator/`. All references updated (README, AGENTS, map cards, memory).

## Pending: deletions (git-ignored, unrecoverable once deleted)

| Path | Size | Why delete |
|---|---|---|
| `.backup/` | 13 MB | Tarball snapshots from 2026-11-23 to 12-06. They predate git (history starts 2026-12-08), so deleting them loses that pre-git history. Git is the backup now. |
| `graphify-out/` | 3.9 MB | Stale knowledge graph from 2026-11-22; regenerate with `/graphify` if needed |
| `node_modules/` (root) | 0.8 MB | Only `.vite`/`.vitest-cache` caches; there is no root `package.json` |

## Pending: refactors (do alongside feature work, not as a big bang)

- Split by aspect when next touched: `mod_diamondminer.go` (2573 lines), `mod_autobuilder.go` (2075), `mod_autotunnel.go` (1953). `check.py` warns until then.
- Launcher UI: follow [2026-12-16-launcher-ux-overhaul.md](2026-12-16-launcher-ux-overhaul.md).
- Add `.surface` to `COMMANDS` in `core.js` (missing today).
- `cmd/mumu-relay`, `cmd/placebench` and `cmd/realms` have no tests (`check.py` only requires tests under `internal/`).
