# DiamondMiner: Realm readiness (2026-11-26)

Source: Codex (gpt-6.2-sol) and Gemini Neon audits of the miner for a survival Realm (`realm-readiness-brief.md`),
plus the live BDS facts in `diamond-miner-live-2026-11-26.md`. Everything below has behavioural tests in
`internal/hack/*_test.go`. Nothing here has run on a Realm yet.

## In place
| Risk | What the miner does | Code |
|---|---|---|
| Latency: one mismatch draws a correction for every input in flight | Only a correction for an input sent after the last counted one is a new incident; 4 incidents in 80 ticks fails the puppet (falls back to keys via the supervisor) | `puppet.go` `correct` |
| Knockback | `SetActorMotion` is applied before the next tick (lifts off the ground), recorded in history and replayed; corrections in the next 15 ticks don't count | `puppet.go` |
| Correction older than the replay history (96 ticks) | Fails the puppet instead of replaying a wrong path | `puppet.go` |
| Unknown movement strictness | `.miner selftest`: walks 3 blocks out and back, any correction = FAIL ("use keys"); result shown in `.miner status` | `mod_diamondminer_selftest.go` |
| Mobs | Per-mob distance and retreat rules, line of sight required beyond 3 blocks; retreat, seal the tunnel with 2 filler blocks, wait 10 s after the last damage; never fights | `mod_diamondminer_threat.go` |
| Damage from anything unseen | Same retreat + quiet wait | `tookDamage` |
| Endermen | Never looks one in the eyes (looks at the floor and aborts the break) | `avoidEndermanGaze` |
| Lava flowing in / water over the head | Treated like damage: retreat + seal + wait | `minerFluidHazard` |
| Gravel/sand falling on the head | Digs the head cell out | `tryClearHead` |
| Eating | Miner eats by itself, standing still; never poison, raw chicken, suspicious stew or enchanted golden apples; golden apples only when critical. AutoEat waits while the miner runs | `mod_diamondminer_supplies.go`, `mod_autoeat.go` |
| Inventory moves rejected (status 49) | Shared server-side inventory screen (`World.Inv`) used by the miner, AutoTotem, AutoArmor, Replenish | `invscreen.go` |
| Junk drops | Never the held slot, the last filler stack, or any named/NBT stack | `minerJunkSlotWith` |
| AutoTorch swapping slots mid-break | AutoTorch waits while the miner runs | `mod_autotorch.go` |
| Realm chunks loading late | Explore waits up to 6 x 2 s for unknown terrain before turning | `pollPlanResult` |
| Friends on the Realm | Optional `Pause Near Player` distance (0 = off) | `playerNearby` |

## Not done
- Miner-placed torches (tunnels stay dark; mobs are handled by the threat policy instead).
- Ledge/drop penalty and pointed dripstone in the planner.
- Armor durability warning.
- Live test on BDS with `server-authoritative-movement-strict=true`, hard difficulty and mobs.

## First Realm run
1. Bring gear you can lose: a spare pick, food, a stack of cobblestone/cobbled deepslate in the hotbar.
   Turn on AutoTotem if you own a totem. Leave AutoLeave on.
2. Go to an existing tunnel with 3 clear blocks in a line. `.miner selftest`. On FAIL, set Movement to
   `keys` (or don't run it here).
3. `.miner sethome`, then `.miner start` and watch one minute with the stop key ready.
4. Then five minutes, then longer. Check `.miner status` for `recovery=`.
