# Follow-up (sol): make the simulator realistic, then re-benchmark. Edit only internal/miner/sim/ and cmd/minerbench/.
Current numbers (42 diamonds/min, 3.2 blocks/diamond) are not credible. Fix:
1. Ore density ~vanilla: per chunk 7 small vein attempts (size 1-4) + 1 large attempt per 9 chunks (size 4-12)
   + 4 buried attempts (size 1-8). Height triangular over [-144,16] truncated to [-64,16] (density rises
   linearly toward -64). Air exposure: each ore 6-adjacent to Air/Lava is discarded with p=0.5 (small/large)
   and p=1.0 (buried). Target average ≈ 7-10 diamond ore per chunk; add a test asserting the mean over 200
   chunks is within [5,14].
2. Blocks: deepslate below Y=0 (hardness 3), stone above (1.5); deepslate_diamond_ore 4.5 / diamond_ore 3.
   Break ticks from a tool profile flag `-tool plain|eff5` (diamond pick: plain deepslate 12, stone 6,
   deep ore 17, ore 12; eff5 = speed 8+26=34 → ceil(hardness*30/34)). +1 tick overhead per block broken.
3. Movement: WalkTicks 5 per cell (4.3 m/s), +3 ticks actuator latency on every heading change and on
   every resume after a stop; caves: more and larger air caves (cheese/spaghetti-ish blobs), lava-filled below -55.
4. Fortune: report both `ore/min` and `diamonds/min` (Fortune III avg 2.2: 1 + (roll 0..4 → bonus) vanilla:
   multiplier = max(1, rand(0..fortune+1)) → avg 2.2 for III). Flag `-fortune 0|3`.
5. Mobs (simple): every 1200 ticks on average a hostile encounter costs 60 ticks idle (Poisson, seeded). 
6. Charge planner wall time to sim ticks if > 50 ms (ceil(ms/50)).
7. minerbench: add columns ore/min, diamonds/min, blocks/diamond, violations, deaths, avg/max plan ms;
   flags -seeds -minutes -tool -fortune. Also benchmark Planner with MaxExpansions 3000 vs 20000 and with
   TurnPenalty 0 vs 6 (sensitivity table).
Keep all existing tests passing; update thresholds honestly (no weakening of safety assertions:
Planner must still have 0 violations and 0 deaths over 20 seeds). 2 check-fix passes.
Report the new tables. End with `SIM REALISM COMPLETE`.
