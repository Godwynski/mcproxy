# TASK (sol): implement `internal/miner` — pure-Go planner core, simulator, benchmark

Read first: `docs/rd/diamond-miner-design.md` (decisions — follow them), `docs/rd/diamond-brief.md`.
You may create/edit ONLY files under `internal/miner/` and `cmd/minerbench/`. Do not touch `internal/hack`
(another agent is editing it in parallel). Module path: see `go.mod` (`mcproxy/...` style imports).
No dependency on gophertunnel or internal/hack. Go 1.25. No new third-party deps.

## API (implement exactly these names; add more as needed)
```go
package miner
type Pos struct{ X, Y, Z int32 }
type Class uint8 // Unknown, Air, Passable(torch/grass/...), Solid, Ore, Lava, Water, Falling, Avoid(infested, sculk*, magma, pointed_dripstone, cobweb, powder_snow, fire), Unbreakable(bedrock, obsidian, barrier, end_portal_frame, reinforced_deepslate)
func Classify(blockName string) Class            // "minecraft:" prefix optional; diamond_ore & deepslate_diamond_ore => Ore
type Grid interface{ Class(p Pos) Class; BreakTicks(p Pos) int } // BreakTicks only called for Solid/Ore/Falling
type CachedGrid struct{...} // wraps func(x,y,z)(name string, ok bool) + func(name)(ticks int); memoises; Invalidate(p Pos); Reset()
type Options struct{ MaxExpansions int; TurnPenalty, StepUpPenalty, WaterPenalty int; AllowStepUp bool; MinY, MaxY int32; WalkTicks int }
func DefaultOptions() Options // WalkTicks 5, TurnPenalty 6, StepUpPenalty 8, MaxExpansions 40000, AllowStepUp true
type StepKind uint8 // Flat, Down, Up
type Step struct{ Feet Pos; Kind StepKind; Dig []Pos /* in dig order, top first */; Dir Pos /* unit cardinal */ }
type Plan struct{ Steps []Step; Cost int; Target Pos; Expanded int }
func PlanToOres(g Grid, start Pos /*feet*/, startDir Pos, ores []Pos, o Options) (Plan, bool) // multi-goal: goal feet F where ore==F || ore==F+1y
func PlanTo(g Grid, start, startDir, goal Pos, o Options) (Plan, bool)                        // single feet goal (home / explore)
func ShellOres(g Grid, feet Pos) []Pos // ore in side walls at feet & head level and ceiling (feet+2y); NOT floor
func Standable(g Grid, feet Pos) bool
func SafeToDig(g Grid, p Pos) bool // false if 6-adjacent Lava/Water, Falling directly above, Avoid/Unbreakable/Unknown
type OreIndex struct{...} // Add(p), Remove(p), Nearest(from Pos, k int, maxDist int32, skip func(Pos)bool) []Pos; Veins() via 26-connectivity
type Breadcrumbs struct{...} // Push(feet), ReversePath() []Pos, compresses duplicates, cap 4096
```
Rules: implement every safety rule in design §4–5 inside the planner (moves: flat dig 2; step-down dig 3
(t+1,t,t-1) with floor at t-2... precisely: target feet t' = t-1y needs Standable; step-up needs headroom
above current feet+2y). Never dig straight down or pillar. Cells already Air/Passable cost 0 to "dig".
Water-adjacent walking allowed with WaterPenalty, lava-adjacent body cells forbidden. Heuristic must be
admissible (Manhattan × WalkTicks to nearest goal). Use a binary heap and a map/flat visited set; zero
allocation per expansion where practical.

## Simulator + benchmark
`internal/miner/sim`: seeded synthetic world generator (see design "Benchmark"), kinematic player
(1 cell per WalkTicks when clear, turn costs TurnPenalty ticks, breaks take BreakTicks, pickup when an
ore cell becomes part of the body or a ShellOres cell), visibility radius (render distance 64 blocks,
ore index only sees loaded cells), and three strategies (A ours, B greedy-euclid Manhattan tunnel,
C blind strip-mine Y=-58). Record: diamonds, sim minutes (20 ticks/s), blocks mined, hazard violations
(any dug cell 6-adjacent to lava = violation; standing over lava/air = death), planner time.
`cmd/minerbench`: runs N seeds × 3 strategies for T sim-minutes, prints a table (diamonds/min,
blocks/diamond, violations, deaths, avg plan µs).

## Tests (real behaviour, table-driven; no skip/only)
Classify table; planner: straight tunnel, avoids lava-adjacent cells (detours), refuses gravel column,
never digs down, step-down/up correctness and AllowStepUp=false, picks cheaper-by-dig-cost ore over
nearer-Euclidean one (e.g. nearer ore behind obsidian), Unknown blocks forbidden, MaxExpansions cap
returns false fast; ShellOres excludes floor; OreIndex nearest/veins/remove; Breadcrumbs reverse;
sim: strategy A yields 0 violations across 20 seeds and beats C on diamonds/min.

## Done when
`go vet ./internal/miner/... ./cmd/minerbench/` and `go test ./internal/miner/...` pass;
`go run ./cmd/minerbench -seeds 10 -minutes 20` prints the table. Do at least 2 check-fix passes.
Report: API summary, benchmark table, known limitations. End with `MINER CORE COMPLETE`.
NOTE: do not build proxy.exe or any other .exe in the repo root (firewall prompts); `go test` is fine.
