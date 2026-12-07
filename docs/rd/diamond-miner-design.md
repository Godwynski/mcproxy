# Diamond miner — decided architecture (synthesis of 45 ideas: Claude, neon, sol 6.2)

Zero LLM at runtime. Pure-Go deterministic core (`internal/miner`, no packet deps, fully simulated)
+ thin hack module (`internal/hack/mod_diamondminer.go`) that wires it to World/Ctx/actuators.

## Key decisions (and why)
1. **Wall-press tunnelling instead of precise walking.** Hold forward continuously and only dig path cells.
   The undug tunnel walls physically stop the player, so adb latency/overshoot and lateral drift stop
   mattering (1-wide tunnel centres the player). Release forward only in open air (caves) near turns
   and at the path end. Kills the hardest problem (precise steering) instead of solving it.
2. **Multi-goal dig-aware A\*.** Goal set = feet cells F where a target ore is in the body (F or F+1y), for
   the K nearest ores. Cost = walk ticks + break ticks (exact, enchant-aware) + turn penalty + hazard
   penalties. One search returns the *cheapest* diamond by real dig cost, not Euclidean distance.
   Dug cells become Air (cost 0), so return trips naturally reuse our own tunnels.
3. **Free shell harvest.** After each step, ore in the tunnel shell (side walls at feet/head, ceiling) is
   mined immediately: its drop lands inside pickup range (player box inflated 1 block horizontally).
   Floor ore is only mined when it is a planned target.
4. **Safety by construction in the planner** (cheaper and more reliable than reactive plugging in v1):
   never dig a cell 6-adjacent to lava/water, never dig under a falling-block column, never stand over
   non-solid floor, never dig straight down, avoid infested/sculk/magma/pointed dripstone/cobweb,
   treat Unknown (unloaded) as forbidden. Bedrock & obsidian forbidden.
5. **Moves:** 4 cardinal; flat (dig 2), step-down (dig 3: t+1,t,t-1), step-up (dig 3 incl. headroom above
   current; needs jump: touch auto-jump on MuMu or adb jump; penalised, disable-able).
6. **Steering:** yaw = cardinal of next step via client-bound MovePlayer (to live-test); fallback adb
   camera drag closed-loop on PlayerAuthInput yaw. Actuator is an interface so the core never cares.
7. **Tools:** Fortune pick for diamond ore (Fortune III ≈ 2.2× diamonds/ore = biggest yield multiplier),
   best Efficiency pick for stone/deepslate (Eff V ≈ 4× faster). Never Silk Touch on ore unless only option.
8. **Supervisor FSM (priority order):** Panic/Dead → Vitals (health/hunger → pause, AutoEat) →
   Threat (hostile ≤5 → stop/retreat along breadcrumbs; creeper ≤4 retreat) → Resources (pick durability
   reserve, inventory full → Return) → Mine/Travel → Explore. Every state has a progress watchdog
   (no new cell / no block broken in N ticks → replan with edge penalty ×10; 3× same edge → blacklist
   target; 5 consecutive failures → safe halt, release inputs, alert).
9. **Explore when no ore known:** descend by staircase to target Y (default -58, configurable), then
   straight trunk along current heading; chunks streaming in refill the ore index.
10. **Return:** reverse breadcrumbs (our own tunnel = known safe), A* shortcut when home is loaded.

## Benchmark (offline simulator)
Synthetic deepslate worlds (seeded): triangular diamond distribution, veins 1–8, air caves, lava-filled
caves below Y=-55, gravel blobs, bedrock -64..-60. Strategies: (A) ours, (B) greedy Euclidean nearest +
Manhattan tunnel, (C) blind strip-mine Y=-58 (no xray, 1-block visibility). Metrics: diamonds/min,
blocks mined per diamond, hazard violations, planner µs/plan.

## Live tests needed (cannot be simulated)
MovePlayer yaw acceptance; wall-press forward hold via adb; through-wall break acceptance & face rules;
enchant break-timing acceptance; pickup radius from shell cells; touch auto-jump on step-up.
