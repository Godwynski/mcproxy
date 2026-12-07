# System Map Schema

Defines the closed set of node types, frontmatter fields, and naming conventions for `map/`.

## Naming

- All card filenames use `kebab-case.md` (e.g. `hack-manager.md`, `startup-and-auth.md`).
- Generated indexes are named `_index.md` and built exclusively by `map/_tools/index.py`.
- Links between cards are relative paths (e.g. `../modules/hack-world.md`) and must resolve under `python -I map/_tools/links.py map`.
- Source citations use repo-root-relative `path:line` inside backticks (e.g. `` `internal/proxy/session.go:24` ``).

## Closed node types

### 1. `object` (noun card — in `map/objects/<cluster>/`)

Copy from [../_templates/object.md](../_templates/object.md).

Required frontmatter:
```yaml
---
type: object
cluster: relay | modules | world-view | surfaces
universe: live | leftover | ghost
status: stub | verified | stale
verified_date: YYYY-MM-DD   # required when status: verified
entity: path/to/owning/file.go
description: One-line summary for _index.md
---
```

Required sections (in order):
1. `# {Name}` + one-sentence summary (stating both product name and code name if they differ)
2. `## Why this shape` — load-bearing architectural rationale, not a field tour
3. `## Shape` — key types, constraints, owning files, and `Citations:` with `path:line`
4. `## Connected to` — `owns`, `owned-by`, `joins`, `looks-like-but-is-not` (relative links to other cards)
5. `## If you change this` — first-order `Hits` and `Does not hit`
6. `## Surfaces` — table of readers/writers (apps, APIs, files, external consumers)
7. `## See` — repo-relative source file paths (and at most one doc if still accurate)

### 2. `process` (verb card — in `map/processes/`)

Copy from [../_templates/process.md](../_templates/process.md).

Required frontmatter:
```yaml
---
type: process
status: stub | verified | stale
verified_date: YYYY-MM-DD   # required when status: verified
description: One-line summary for _index.md
consumes: [../objects/...]
produces: [../objects/...]
---
```

Required sections (in order):
1. `# {process-name}` + one-sentence movement summary
2. `## Input → Movement → Output`
3. `## Why this shape`
4. `## Steps` — numbered steps citing `path:line`
5. `## If you change this` — first-order `Hits` and `Does not hit`
6. `## Surfaces` — table of actors/interfaces
7. `## See` — links to object cards + source file paths
