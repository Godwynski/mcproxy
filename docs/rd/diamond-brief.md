# Autonomous diamond miner — shared brief (read-only context)

## System (verified facts)
- Go MITM proxy (`cmd/proxy`, gophertunnel fork) between a Bedrock 1.26.66 client (MuMu Android emulator)
  and a Realm (BDS). Server-authoritative movement AND server-authoritative block breaking.
- Hack modules: `internal/hack/*.go`, interface in `module.go`: `OnClientPacket`, `OnServerPacket`,
  `OnTick` (20 Hz), `Ctx.SendToServer/SendToClient/Say`. Shared state `World` (`world.go`): Self{Pos(eye),
  Yaw, Pitch, Health, Hunger, Dimension, HeldSlot, InputMode, Dead}, Entities (type, pos, IsHostile),
  Inventory, Armour, `BlockAt/BlockStateAt/BlockIDAt(x,y,z)`, `ScanBlocksNear(dim,px,py,pz,r,match)`.
- Diamond detection: `internal/xray` ChunkCache parses every LevelChunk/SubChunk the client receives
  (unfiltered real blocks + UpdateBlock edits). Only chunks inside client render distance are known.
  Full block knowledge (air, lava, water, gravel, bedrock) is available the same way.
- Mining: `world_actions.go` injects StartBreak/CrackBreak/PredictDestroyBlock/StopBreak into the client's
  own PlayerAuthInput (`blockBreaker`, `vanillaBreakTicks` in `mod_veinminer.go`); reach 4.5 from eye.
  Existing: VeinMiner (`.vein`, `.tunnel n`), TreeChop, AutoTool, AutoEat, AutoArmor, AutoTotem,
  Replenish, AutoTorch, LavaGuard (lava proximity alert/fog), DangerAlert, Durability, SafeWalk, NoFall.
- Movement: the proxy CANNOT move the player directly without rubber-banding. AutoWalk holds "forward" on
  the emulator via adb (touch joystick or evdev W key) — that is the only real movement primitive today.
  Freecam shows the proxy can send `MovePlayer` to the client (rotation/teleport of the client view).
  Injecting movement flags into PlayerAuthInput is simulated by the server and then corrected
  (CorrectPlayerMovePrediction) — untested whether usable as "server-driven" movement.
- Hotbar switching: `equipHotbarSlot` (MobEquipment + PlayerHotBar). Item use: `injectClickBlock`.
- Optional server-side Behavior Pack (`addons/example-survival`, @minecraft/server 2.11 stable) exists but
  is NOT confirmed installed on the live Realm (achievements risk). Do not rely on it for the core.
- Diamond ore gen (1.18+): triangular, Y -64..16, densest near Y -59; reduced when air-exposed.
  `diamond_ore` and `deepslate_diamond_ore`, veins 1–10 (usually 1–5).

## Hard constraints
- Deterministic Go runtime, no LLM in the loop. 20 Hz tick budget; must not block packet relay.
- Real tests (go test), no mocking of the unit under test.
- Movement primitives are the main bottleneck: forward-hold (adb, ~50–150 ms latency), yaw via client
  MovePlayer (to verify), jump/sneak only via packet flags (risky) or adb.
- Items drop where the ore was; pickup needs the player within ~1 block, so the bot must reach the cell.

## Open questions to reason about
1. Does BDS validate line-of-sight for block breaking (through-wall mining within 4.5)?
2. Best yaw control: client MovePlayer rotation vs adb touch-drag camera.
3. Best travel primitive to a target 10–60 blocks away underground: 1x2 tunnel along a 3D path.
