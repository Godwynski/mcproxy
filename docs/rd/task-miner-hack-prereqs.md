# TASK (neon): hack-package prerequisites for the diamond miner

Read first: `docs/rd/diamond-miner-design.md`, `docs/rd/diamond-brief.md`.
Edit ONLY files in `internal/hack/` (another agent writes `internal/miner/` in parallel — don't touch it).
Do NOT create the miner module itself. Keep existing behaviour of all other modules; all existing tests
must still pass. Real behavioural tests, no t.Skip, no mocking the unit under test (use helpers_test.go
fakeCtx/testWorld patterns).

## 1. Enchant/effect-aware break timing
- New `itemEnchants(it protocol.ItemInstance) map[int16]int16` reading Bedrock NBT `ench` list
  (`[]any` of `map[string]any{"id": int16, "lvl": int16}`; tolerate int32/int64/uint8 variants).
  Bedrock enchant ids: efficiency=15, silk_touch=16, unbreaking=17, fortune=18.
- `World.Effects map[int32]EffectState` fed from `packet.MobEffect` for self (add/modify/remove, with
  amplifier and expiry by duration ticks). Bedrock effect ids: haste=3, mining_fatigue=4.
- `breakTicksFor(w *World, blockName string, held protocol.ItemInstance) (int, bool)`: vanilla formula —
  speed = tool speed; if correct tool and efficiency>0: speed += lvl²+1; haste: ×(1+0.2·(amp+1));
  mining fatigue: ×0.3^min(amp+1,4); underwater w/o aqua affinity ×0.2 (skip if unknown);
  not on ground ×0.2 (use InputData/OnGround if available, else assume on ground);
  damage = speed / hardness / (canHarvest ? 30 : 100); damage>1 ⇒ 1 tick (instant); ticks = ceil(1/damage).
  Keep `vanillaBreakTicks` as a thin wrapper so existing callers keep working (it may stay enchant-free,
  or route through the new function with no enchants — existing tests must pass).
  Table tests: diamond pick on deepslate (hardness 3) unenchanted vs Efficiency V vs haste II.
## 2. Real break face
- `faceToward(eye mgl32.Vec3, pos protocol.BlockPos) int32` → the block face the eye sees
  (0 down,1 up,2 north(-z),3 south(+z),4 west(-x),5 east(+x)) by dominant axis of eye−centre.
- Add face-aware variants used by blockBreaker (store face in blockBreaker; `start` takes face) WITHOUT
  changing behaviour for existing callers (default face 1 when they don't pass one).
## 3. Drops & inventory helpers
- `World.Drops` view: helper `(w *World) ItemDropsNear(p mgl32.Vec3, r float32) []*Entity` (entities with
  IsItem). Check how AddItemActor is stored in world.go and expose the item name if available.
- `(w *World) CountItem(nameSubstr string) int` over Inventory; `(w *World) FreeSlots() int`.
- `itemDurabilityLeft(w *World, it) (left, max int, ok bool)` — reuse `mod_durability.go` logic.
- `bestPickaxe(w *World, wantFortune bool) (slot int, ok bool)`: hotbar slots only; prefers highest tier,
  then fortune (if wantFortune) else efficiency; never picks silk touch when wantFortune; skips picks
  with durability left < 10.
## 4. Client yaw primitive
- `rotateClient(ctx Ctx, w *World, yaw, pitch float32) error`: client-bound `packet.MovePlayer` with
  Position = w.Self.Pos, Mode = packet.MoveModeRotation if the fork defines it (check the module cache:
  `go env GOMODCACHE`, fork `github.com/!hashim!the!arab/gophertunnel@...`), else MoveModeReset; OnGround true,
  Tick w.Self.Tick. Also update w.Self.Yaw/Pitch. Test the packet fields.
- `cardinalYaw(dx, dz int32) float32` (Bedrock: yaw 0 = +Z south, 90 = -X west, 180 = -Z, -90/270 = +X).
  Verify against existing `cardinalForward` in mod_veinminer.go so they agree; add a round-trip test.

## Done when
`go vet ./internal/hack/` and `go test ./internal/hack/` pass. At least 2 check-fix passes.
Report the new function signatures (one line each) and anything you could not verify.
End with `PREREQS COMPLETE`. Do not build any .exe in the repo root.
