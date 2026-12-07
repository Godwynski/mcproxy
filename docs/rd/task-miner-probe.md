# TASK (neon): `.miner probe` live self-test + walker settings reuse. Edit only internal/hack/mod_diamondminer*.go
(and README.md one row). Don't touch internal/miner or internal/xray.

Goal: the 6 unknowns that cannot be simulated must be measurable by the user with one command on the live
Realm, with a deterministic PASS/FAIL report in chat and in the proxy log (use ctx.Say lines prefixed
"probe:"). Probe sequence (each step has a timeout, aborts cleanly, always releases forward):
1. yaw: rotateClient to current yaw+90 (snap to cardinal); PASS if within 40 ticks a PlayerAuthInput
   reports yaw within 5° of the requested value; report observed latency in ticks. Then rotate back.
2. forward: requires a Walker. Hold forward 10 ticks then release; PASS if feet moved ≥0.5 block while held
   and stopped (Δ<0.05/tick) within 20 ticks after release; report start latency and stop latency in ticks.
   Skip with SKIP if no walker or if the 2 cells ahead are not Air/Passable on solid floor.
3. break: pick the block directly in front at feet level if Solid & SafeToDig (else SKIP). Break it with
   computed ticks (breakTicksFor with held/best pick). PASS if UpdateBlock to air arrives within ticks+20;
   FAIL if the server restores it (report "server rejected"); report ticks used and enchant levels seen.
4. through-wall: find a Solid SafeToDig block 2 blocks ahead behind another Solid block (no LOS) within
   reach; break it; report ACCEPTED/REJECTED (informational — decides whether shell harvest may skip LOS).
5. pickup: if step 3 produced an item entity, report whether it was picked up (RemoveActor + inventory
   delta) within 40 ticks, and the distance at pickup.
6. autojump: informational only — report Self.InputMode and say whether Up steps will rely on touch auto-jump.
Summary line: "probe: yaw=PASS forward=PASS break=PASS wall=REJECTED pickup=PASS mode=touch".
Store the probe results on the module; if yaw FAILED, the miner refuses `.miner start` with a message
(override with `.miner start force`); if wall=ACCEPTED nothing changes (we never rely on it).

Also: setForward must use AutoWalk's current settings (mode/touchX/touchY/touchDrag) when the autowalk
module exists in the Manager, instead of hardcoded 0.15/0.74/0.14 (fall back to those).

Tests: drive each probe step with fakeCtx + scripted PlayerAuthInput/UpdateBlock sequences: pass paths,
timeout→FAIL paths, server-restores-block→FAIL, no-walker→SKIP, forward always released on abort/disable.
Done when go vet + go test ./internal/hack/ pass; 2 check-fix passes. End with `PROBE COMPLETE`.
