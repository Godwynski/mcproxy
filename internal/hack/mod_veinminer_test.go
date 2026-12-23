package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func veinTestWorld(blocks map[protocol.BlockPos]string) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 1},
			{Name: "minecraft:iron_pickaxe", RuntimeID: 2},
			{Name: "minecraft:diamond_shovel", RuntimeID: 3},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		return name, ok
	}
	return w
}

func stepAuth(m *Manager, pos mgl32.Vec3, yaw float32, tick uint64) *packet.PlayerAuthInput {
	in := authInput(pos, tick)
	in.Yaw = yaw
	pk, _ := m.HandleClient(in)
	return pk.(*packet.PlayerAuthInput)
}

func hasAction(p *packet.PlayerAuthInput, act int32, pos protocol.BlockPos) bool {
	actions, ok := p.BlockActions.Value()
	if !ok {
		return false
	}
	for _, a := range actions {
		if a.Action == act && a.BlockPos == pos {
			return true
		}
	}
	return false
}

func TestVeinMinerHardnessPacingAndFloodFill(t *testing.T) {
	// 2 connected coal_ore blocks within reach, plus 1 stone neighbor and 1 coal_ore out of reach.
	blocks := map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:coal_ore",
		{2, 64, 0}: "minecraft:coal_ore",
		{1, 65, 0}: "minecraft:stone",
		{6, 64, 0}: "minecraft:coal_ore", // out of reach (>4.5)
	}
	w := veinTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_pickaxe -> coal_ore (hardness 3.0) = ceil(3*1.5/8*20) = 12 ticks
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewVeinMiner()})
	_ = m.SetEnabled("veinminer", true)

	// Record last started break at (1,64,0).
	start := startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	if handled, err := m.Command(".vein"); !handled || err != nil {
		t.Fatalf(".vein failed: handled=%v err=%v", handled, err)
	}

	// First block (1,64,0): tick 1 StartBreak, ticks 2..11 CrackBreak, tick 12 PredictDestroy + StopBreak.
	wantTicks, ok := vanillaBreakTicks("minecraft:coal_ore", "minecraft:diamond_pickaxe")
	if !ok || wantTicks != 12 {
		t.Fatalf("vanillaBreakTicks(coal_ore, diamond_pickaxe) = (%d, %v), want (12, true)", wantTicks, ok)
	}
	for tick := 1; tick <= wantTicks; tick++ {
		out := stepAuth(m, w.Self.Pos, 0, uint64(tick+1))
		switch tick {
		case 1:
			if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{1, 64, 0}) {
				t.Fatalf("tick 1: expected StartBreak at (1,64,0), got %+v", out.BlockActions)
			}
		case wantTicks:
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{1, 64, 0}) ||
				!hasAction(out, protocol.PlayerActionStopBreak, protocol.BlockPos{1, 64, 0}) {
				t.Fatalf("tick %d: expected PredictDestroy+StopBreak, got %+v", tick, out.BlockActions)
			}
			blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
		default:
			if !hasAction(out, protocol.PlayerActionCrackBreak, protocol.BlockPos{1, 64, 0}) {
				t.Fatalf("tick %d: expected CrackBreak, got %+v", tick, out.BlockActions)
			}
			if hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{1, 64, 0}) {
				t.Fatalf("tick %d: destroyed block faster than vanilla (%d ticks)", tick, wantTicks)
			}
		}
	}

	// Next tick starts second connected coal_ore at (2,64,0).
	out := stepAuth(m, w.Self.Pos, 0, 20)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected StartBreak on second vein block (2,64,0), got %+v", out.BlockActions)
	}
}

func TestVeinMinerStopCommand(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:stone",
		{2, 64, 0}: "minecraft:stone",
	}
	w := veinTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_pickaxe (6 ticks for stone)
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewVeinMiner()})
	_ = m.SetEnabled("veinminer", true)

	start := startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	_, _ = m.Command(".vein")

	// Start breaking first block.
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{1, 64, 0}) {
		t.Fatal("expected StartBreak")
	}

	// Issue .vein stop.
	if handled, err := m.Command(".vein stop"); !handled || err != nil {
		t.Fatalf(".vein stop failed: handled=%v err=%v", handled, err)
	}

	// Next packet emits AbortBreak and nothing after.
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{1, 64, 0}) {
		t.Fatalf("expected AbortBreak after stop, got %+v", out.BlockActions)
	}
	out = stepAuth(m, w.Self.Pos, 0, 4)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("continued mining after stop: %+v", actions)
	}
}

func TestVeinMinerTunnelMoveForwardAndStop(t *testing.T) {
	// Facing +Z (yaw 0). Player at (0.5, 65.62, 0.5), feet at (0, 64, 0).
	// Put stone at step 1 (z=1) and step 6 (z=6, out of reach).
	blocks := map[protocol.BlockPos]string{
		{0, 65, 1}: "minecraft:stone",
		{0, 64, 1}: "minecraft:stone",
		{0, 65, 6}: "minecraft:stone",
		{0, 64, 6}: "minecraft:stone",
	}
	for z := int32(2); z <= 5; z++ {
		blocks[protocol.BlockPos{0, 65, z}] = "minecraft:air"
		blocks[protocol.BlockPos{0, 64, z}] = "minecraft:air"
	}
	w := veinTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_pickaxe (6 ticks for stone)
	w.Self.HeldSlot = 0
	w.Self.Yaw = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewVeinMiner()})
	_ = m.SetEnabled("veinminer", true)

	if handled, err := m.Command(".tunnel 6"); !handled || err != nil {
		t.Fatalf(".tunnel 6 failed: handled=%v err=%v", handled, err)
	}

	// Break step 1 head (0,65,1) and feet (0,64,1): 6 ticks each = 12 ticks.
	tick := uint64(1)
	for i := 0; i < 6; i++ {
		out := stepAuth(m, w.Self.Pos, 0, tick)
		tick++
		if i == 5 {
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{0, 65, 1}) {
				t.Fatalf("expected (0,65,1) destroyed on tick 6")
			}
			blocks[protocol.BlockPos{0, 65, 1}] = "minecraft:air"
		}
	}
	for i := 0; i < 6; i++ {
		out := stepAuth(m, w.Self.Pos, 0, tick)
		tick++
		if i == 5 {
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{0, 64, 1}) {
				t.Fatalf("expected (0,64,1) destroyed on tick 12")
			}
			blocks[protocol.BlockPos{0, 64, 1}] = "minecraft:air"
		}
	}

	// Next block is (0,65,6), out of reach -> says "move forward" once and waits.
	ctx.said = nil
	stepAuth(m, w.Self.Pos, 0, tick)
	tick++
	stepAuth(m, w.Self.Pos, 0, tick)
	tick++
	moveCount := 0
	for _, s := range ctx.said {
		if strings.Contains(strings.ToLower(s), "move forward") {
			moveCount++
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected 'move forward' once, got %d (%v)", moveCount, ctx.said)
	}

	// Move player forward to z=4.5 -> (0,65,6) is now within 4.5 reach and starts breaking.
	newPos := mgl32.Vec3{0.5, 64 + EyeHeight, 4.5}
	out := stepAuth(m, newPos, 0, tick)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{0, 65, 6}) {
		t.Fatalf("expected tunnel to resume at (0,65,6) after moving forward, got %+v", out.BlockActions)
	}

	// .tunnel stop cancels.
	_, _ = m.Command(".tunnel stop")
	out = stepAuth(m, newPos, 0, tick+1)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{0, 65, 6}) {
		t.Fatalf("expected AbortBreak after .tunnel stop, got %+v", out.BlockActions)
	}
}

func TestVeinMinerForbiddenUnknownAndUnderFeet(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:stone",       // directly under player feet (0,64,0)
		{0, 65, 1}: "minecraft:bedrock",     // forbidden
		{0, 64, 1}: "minecraft:chest",       // forbidden
		{0, 65, 2}: "minecraft:mob_spawner", // forbidden
		{0, 64, 2}: "minecraft:mystery_ore", // unknown hardness
	}
	w := veinTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewVeinMiner()})
	_ = m.SetEnabled("veinminer", true)

	// Tunnel through forbidden + unknown blocks should skip all of them without breaking.
	_, _ = m.Command(".tunnel 2")
	out := stepAuth(m, w.Self.Pos, 0, 1)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("broke forbidden or unknown block: %+v", actions)
	}

	// Vein on block under feet must never break under-feet block.
	start := startBreakAuthInput(protocol.BlockPos{0, 63, 0}, 2)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	_, _ = m.Command(".vein")
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("broke block under player's feet: %+v", actions)
	}
}

func TestVeinMinerDisabledAndUnknownWorld(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 65, 1}: "minecraft:stone",
		{0, 64, 1}: "minecraft:stone",
	}
	w := veinTestWorld(blocks)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewVeinMiner()})

	// Disabled: it breaks nothing by itself, and stopping it does not turn it on.
	_, _ = m.Command(".tunnel stop")
	out := stepAuth(m, w.Self.Pos, 0, 1)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("disabled veinminer broke blocks: %+v", actions)
	}
	// Asking for a tunnel is asking for the module.
	_, _ = m.Command(".tunnel 2")
	if out := stepAuth(m, w.Self.Pos, 0, 2); !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{0, 65, 1}) {
		t.Fatalf(".tunnel did not start digging: %+v (%v)", out.BlockActions, ctx.said)
	}
	_, _ = m.Command(".tunnel stop")
	stepAuth(m, w.Self.Pos, 0, 3) // sends the abort of the block it was on

	// Enabled with nil BlockAt: skips unknown blocks cleanly.
	w.BlockAt = nil
	_ = m.SetEnabled("veinminer", true)
	_, _ = m.Command(".tunnel 2")
	out = stepAuth(m, w.Self.Pos, 0, 4)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("veinminer acted when blocks are unknown: %+v", actions)
	}
}
