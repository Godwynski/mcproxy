# Claude — 15 ideas (scores: speed, path, CPU, ease, reliab, resource, survival, tokens; 5=best)

1. **Ore index from xray cache** — maintain an incremental `map[BlockPos]ore` of diamond ore, fed by the
   ChunkCache scan on chunk arrival + UpdateBlock (no periodic full rescans). Cluster with 26-connectivity into
   veins. 5,4,5,4,5,3,3,5. Weak: only loaded chunks (render distance) are visible.
2. **Vein-level TSP with greedy + 2-opt** — order veins by `cost = A* dig cost` not Euclidean; re-plan only
   when a vein is finished or invalidated. 5,4,4,3,4,3,3,5. Weak: few veins in range → TSP gains small.
3. **Dig-aware 3D A\*** — grid A* over cells where cost = move cost + breakTicks(block, tool) for the 2 cells
   of the body column; hazards (lava/water adjacent, gravel above, void) get infinite/penalty cost. Path
   becomes a 1x2 tunnel. 5,5,3,3,4,4,5,5. Weak: walking primitive must follow 3D path (stairs up/down).
4. **Mine-from-standing "reach sweep"** — at every stop, break every diamond (and the tunnel cells) within 4.5
   reach before moving; only walk when nothing is in reach. 5,3,5,5,4,4,4,5. Weak: drops need pickup walk.
5. **Yaw via client MovePlayer + forward-hold adb walker** — steering = rotate client view to the next
   cardinal waypoint, hold forward for N blocks, stop on reaching cell centre (pos feedback from
   PlayerAuthInput). Restrict paths to axis-aligned segments to keep it robust. 4,4,5,3,3,3,3,5.
   Weak: rotation packet may be ignored/fight touch camera; adb latency overshoot.
6. **Staircase descent primitive** — reach Y≈-58 with a 1-wide stair (dig forward+down) walking forward only
   (no jump needed going down). Going up uses dig-up + jump, so avoid ascents; plan in a descend-then-flat
   pattern. 4,4,5,4,4,3,4,5. Weak: returning to surface needs ascent (jump) primitive.
7. **Hazard field precompute** — per-cell danger bitmask (lava within 1, water source, gravel/sand above,
   pointed dripstone, air below = fall). Never break a block whose neighbour is lava/water without first
   placing a cobble/deepslate plug (`injectClickBlock` with a junk block). 3,4,4,3,5,4,5,5.
8. **Falling-block simulation** — before breaking a cell, check the column above for gravel/sand; schedule
   "break and wait for fall" loop until air, budget N retries. 3,3,5,4,5,3,4,5.
9. **Drop pickup tracking** — after a diamond breaks, watch AddItemActor near the cell; plan step into the
   cell (always reachable because we just dug its neighbour); verify inventory count grew; else retry once.
   4,4,5,4,5,5,4,5. Weak: item may fall into a cave below.
10. **Supervisor state machine with watchdog** — states: Idle, Plan, Travel, Mine, Collect, Hazard, Fight,
    Eat, Retreat, Home, Stuck. Every state has timeout and progress metric (distance-to-goal must drop in
    K ticks) else → Stuck recovery (backtrack along breadcrumb, re-plan with failed cell cost ×10).
    4,4,5,3,5,4,4,5.
11. **Reuse existing modules as subsystems** — AutoEat, AutoArmor, AutoTotem, AutoTool, Replenish,
    AutoTorch, Durability; miner only coordinates via claims (`setBreaking`, `setSlotBorrow`).
    4,3,5,5,4,5,4,5. Weak: interaction bugs between modules running concurrently.
12. **Efficiency/Haste-aware break timing** — parse Efficiency level from item NBT and Haste effect,
    on-ground/in-water penalty; exact vanilla ticks. Up to 4x faster deepslate digging with Eff V.
    5,3,5,4,4,4,3,5. Weak: too fast → server rejects break (fallback: +1 tick margin, learn per server).
13. **Mob response policy** — hostile within 6: if in a 1x2 tunnel, place a block behind (tunnel seal);
    creeper → back off along breadcrumb; skeletons ignored in tunnel (no LOS). Use existing killaura/
    triggerbot only when cornered. 3,3,4,3,4,3,5,5.
14. **Simulation harness** — offline voxel world (synthetic + recorded chunk dumps) runs the full
    planner/executor with a simple kinematic player model to benchmark diamonds/min, blocks mined, deaths.
    Enables benchmarking A* vs greedy vs strip-mine. 3,5,5,3,5,3,5,5. (Unconventional: deterministic
    replay of recorded sessions.)
15. **Exploration when index empty** — pick the unexplored direction that loads new chunks at Y-58 (frontier
    by chunk coverage), tunnel straight 1x2 along it (cheapest movement, also branch-mine yield), re-query
    index every new chunk. 4,4,5,4,4,3,4,5.

Top hybrid: 1+3+5+10 core loop, 7/8/9 safety, 12 speed, 11 reuse, 14 for benchmarks, 15 when idle.
Riskiest unknowns: rotation via MovePlayer; adb walking precision; through-wall break acceptance;
injected jump flag; pickup when standing in the ore cell.
