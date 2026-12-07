# TASK: `diamondminer` hack module (wires internal/miner core to the proxy)

Read first: `docs/rd/diamond-miner-design.md` (follow it), `internal/miner/` (planner core, already done),
the new helpers in `internal/hack/` (breakTicksFor, faceToward, bestPickaxe, rotateClient, cardinalYaw,
ItemDropsNear, CountItem, FreeSlots, itemDurabilityLeft, World.Effects), `mod_veinminer.go` (how a job drives
`blockBreaker` from `OnClientPacket(*packet.PlayerAuthInput)` and respects `SlotBorrowed/BreakingByOther`
claims), `mod_autowalk.go` + `internal/proxy/relay.go` ~L768 (how the device Walker is injected).

Files you may create/edit: `internal/hack/mod_diamondminer.go`, `internal/hack/mod_diamondminer_test.go`,
`internal/hack/world.go` (only to add a breakOwner/slotBorrow constant), `internal/proxy/relay.go` (only to
inject the Walker into the new module, same pattern as autowalk), `README.md` (one command-table row +
short section). Do not change other modules' behaviour.

## Behaviour
- Module id `diamondminer`, name "DiamondMiner", CatWorld, Transient (never auto-enabled on join).
  Commands: `.miner start|stop|status|home|sethome|y <n>`. Settings: targetY (-58), maxOreDist (48),
  minHealth (10), minHunger (8), pickReserve (10), allowStepUp (true), fortuneOnOre (true), retreatOnMob (true).
- Supervisor FSM evaluated each tick (20 Hz `OnTick`) in priority order: Dead/disabled → Halt;
  health<minHealth or hunger<minHunger → Pause (release forward, abort break; resume when recovered);
  hostile within 5 blocks (creeper 6) and retreatOnMob → Retreat 4 cells along breadcrumbs then Pause;
  no usable pickaxe (bestPickaxe fails) or FreeSlots()==0 → Return home (if set) else Halt with message;
  else Mine/Travel; no ore within maxOreDist → Explore (staircase down to targetY, then straight trunk
  along current heading — use miner.PlanTo to a feet goal 16 cells ahead at targetY).
- Planning: build a `miner.CachedGrid` over `w.BlockAt` (+BreakTicks via breakTicksFor with the pick the
  block would be mined with). Ore list = diamond_ore/deepslate_diamond_ore from `w.ScanBlocksNear`
  every 40 ticks into a `miner.OreIndex` (and on UpdateBlock: invalidate grid cell; remove ore if gone).
  Run `miner.PlanToOres` in a goroutine (never in the packet path); result handed back via a channel
  read in OnTick; stale results discarded by generation counter.
- Execution (in OnClientPacket for PlayerAuthInput, like VeinMiner): current step's Dig cells in order
  with blockBreaker + faceToward face, equipping bestPickaxe (fortune for ore cells when fortuneOnOre,
  efficiency otherwise) via equipHotbarSlot; claim breaking via setBreaking(breakOwnerMiner).
  Skip cells that became Air. If a dig cell is no longer SafeToDig (world changed) → replan.
  Steering: when the next step's Dir differs from current yaw cardinal → rotateClient(cardinalYaw).
  Forward: hold continuously (wall-press) through the Walker while a plan is active; release when
  paused/halted/stopped/disabled/session close and when the final step's feet cell is reached.
  Step reached = floor(feet) == step.Feet. After each reached step: dig miner.ShellOres(feet) first.
  Breadcrumbs.Push(feet) on each reached cell.
- Watchdog: no reached step and no broken block for 80 ticks → replan with that step's cells marked
  penalised (simple: add to a skip set for 60 s); same target fails 3× → blacklist target; 5 consecutive
  failures → Halt, release, `ctx.Say` reason.
- Status (`.miner status`): state, target, diamonds collected this run (CountItem("diamond") delta),
  blocks broken, elapsed, diamonds/min.
- Without a Walker (tests / no emulator): module still mines everything within reach and Says
  "walk forward" hints (like VeinMiner), never fakes movement packets.

## Tests (mod_diamondminer_test.go) — real behaviour
Use fakeCtx/testWorld; a map-backed BlockAt/ScanBlocksNear; a fake Walker recording holds; and a tiny
kinematic driver that advances PlayerAuthInput feet one cell along the current yaw when forward is held
and the cell + head are Air in the map (and applies breaks: when the module emits StopBreak for a
pos, set it to air in the map). Cover: mines a straight 1x2 tunnel to an ore 6 cells ahead and the
ore ends up broken; refuses to dig a cell next to lava (detours or halts, never breaks it); pauses and
releases forward on low health and resumes; retreat on creeper; halts after repeated failures and
releases forward; rotateClient sent on direction change; shell ore beside the tunnel is mined;
disable releases forward and aborts break. Planning goroutine results must be deterministic in tests
(you may expose a synchronous plan hook for tests only — not mocking the planner itself).

## Done when
`go vet ./internal/...` and `go test ./internal/hack/ ./internal/miner/... ./internal/proxy/` pass.
At least 2 check-fix passes. Report signatures + limitations. End with `MODULE COMPLETE`.
Do not build any .exe in the repo root.
