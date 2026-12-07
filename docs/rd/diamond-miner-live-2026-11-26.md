# Diamond miner — live test on local BDS (2026-11-26)

Setup: BDS 1.26.66.1 (NetherNet, peaceful, seed 424242, `bds/`), proxy `-config config.bds.json -control 127.0.0.1:8788`,
MuMu touch client. Scripts: `scripts/minertest-restart.sh` (build + relaunch + join), `minertest-mine-scene.sh`
(deepslate box with placed diamonds, a gravel-capped one, one sealed next to lava), `minertest-run.sh <secs>`
(reset scene, `.miner start force`, print status + miner debug log).

## Result (final build)
4-minute autonomous run, no halt: **48 diamonds on the server** (status counter 45), 649 blocks, 11.2 diamonds/min,
0 deaths. All 4 reachable scene diamonds mined; the lava-adjacent one left in place; the gravel-capped one
reached by stepping down under the gravel. The miner then followed natural veins out of the test box
(Y -59 up to -26). Watchdog stalls (28 in the run) recovered on their own.
Caveat: peaceful mode, so mob retreat, hunger and AutoEat were not exercised live.

## What the live tests found (and the fixes)
| Finding | Fix |
|---|---|
| Client ignores MoveModeRotation for itself; MoveModeReset turns the camera but eases in over a few ticks, a newer packet restarts it, and the applied fraction varies (0.5–1.0) | `yawServo`: send one correction, wait until the reported yaw moved and settled, learn the gain, repeat (`mod_diamondminer_yaw.go`) |
| With the touch joystick held, a Reset turn applies only ~10%, and every Reset snaps the player back to its last position | Never send yaw while forward is held; turns over 20° release forward, wait 6 ticks, then turn |
| After walking the player stops off-centre (z=.70) and its 0.6-wide box catches the corner of a 1-wide side opening | Pure-pursuit aim at a point past the next cell's centre (±30°, 5° steps); Bedrock slides the player into the opening |
| Step-ups stuck at 18° off: auto-jump needs to hit the block squarely | Step-up walk tolerance 6° |
| Forward release over adb lags ~0.3 s, so the player walks into a step-down column before its floor is dug → every replan needs "dig down" → halt | Finish an overshot step-down: dig exactly that planned cell (floor already verified solid, SafeToDig rechecked) |
| Watchdog skip cells were treated as Avoid even after being dug, including the cell the player stood in → replans failed | `penalisedGrid` only blocks skip cells that are still solid |
| Pickups send no InventorySlot during the session, so the diamond counter stayed at 0 | Count `TakeItemActor` (taker = self) per item; status uses max(inventory delta, picked-up) with an exact `minecraft:diamond` match |
| AutoWalk drag 0.14 barely moves the joystick | Miner fallback drag 0.3; live runs set `.set autowalk touch_drag 0.3` |
| Probe break step only looked 1 cell ahead | Looks up to 2 cells |
| Through-wall break: accepted twice, rejected twice | Not relied on: the miner only digs visible path and shell cells |

Diagnostics added: `.miner walktest` (turn to each cardinal, hold forward, log displacement and MoveVector),
`.miner yawtest <mode> <yaw>`, debug logs `miner plan|watchdog|stopPlan|step reached|broke`, `yaw servo`.

## Round 2: WASD key movement + pickaxe kits (same night)
- **Key movement (`.set diamondminer move keys`, now the default):** the miner holds W/A/S/D (+Space on
  step-ups) on Minecraft's display keyboard through a persistent `adb shell` (`internal/launcher/mumu_keys.go`).
  Keyboard WASD moves along world axes relative to the camera (camera yaw 0: W=+Z, A=+X, S=-Z, D=-X), so the
  camera is parked on a cardinal once and **never turns**. Each step picks the key for its world direction.
  At turns it walks 45° (two keys) toward the corridor centre until within 0.06 blocks.
  Keyboard input flips Bedrock to keyboard+mouse mode, which is fine. `move touch` keeps the old joystick+turn path.
  Live: the 4 scene diamonds took 18 s (vs ~37 s with turning) with **0 watchdog stalls**.
- **Unreachable ores no longer halt the run:** they are blacklisted after 3 failed plans and the miner explores.
- **Pickaxe choice (`mod_diamondminer_tools.go`):** for ore, only iron+ picks; highest Fortune first, then tier,
  Efficiency; Silk Touch last. For stone, the fastest real break time, saving the Fortune pick. With no iron+ pick
  it refuses to mine (diamond ore would drop nothing).
  | Kit | Live result (60 s) |
  |---|---|
  | Netherite Eff V + iron Fortune III | stone with netherite (3 ticks), ore with iron Fortune III; 10 ores → 17 diamonds; 15/min; 0 stalls |
  | plain iron | 15 ticks/deepslate, all breaks accepted; 4/min |
  | stone + wooden | refused before digging anything, with the reason in chat |
- Scripts: `scripts/keytest.sh` (WASD displacement), `scripts/minertest-kit.sh fortune|iron|stone|eff`.
