# Task: 15 implementation ideas for an autonomous diamond miner

Read `docs/rd/diamond-brief.md` first (system facts + constraints). You may skim `internal/hack/world_actions.go`,
`internal/hack/mod_veinminer.go`, `internal/hack/mod_autowalk.go`, `internal/xray/blockat.go`. Do NOT edit files.

Produce exactly 15 distinct ideas. They must cover the whole problem, not 15 variants of one thing:
target selection, path planning, movement/steering primitive, mining execution, drop pickup, hazards
(lava/water/gravel/falling blocks/caves), mobs, hunger/health/armor/durability, inventory, stuck recovery,
return to base, and anything we overlooked. Include at least 2 unconventional ideas.

For EACH idea, one compact block:
- Name + 2–4 sentence mechanism (concrete: data structures, algorithm, packets/primitives used).
- Scores 1–5: speed, pathfinding, CPU, impl complexity (5=easy), reliability, resource mgmt, survival, token use (5=zero LLM).
- Biggest weakness / assumption that could be false.

Then: (a) your top-3 combination as a hybrid architecture in <=12 lines, (b) the 5 riskiest unknowns that
must be tested live first, (c) overlooked risks/mechanics list (<=10 bullets).

Keep the whole answer under ~1800 words. Plain markdown. End with the line `IDEAS COMPLETE`.
