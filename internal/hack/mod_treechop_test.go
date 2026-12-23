package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type testBlock struct {
	name   string
	states map[string]any
}

func treeTestWorld(blocks map[protocol.BlockPos]testBlock) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_axe", RuntimeID: 1},
			{Name: "minecraft:iron_axe", RuntimeID: 2},
			{Name: "minecraft:stone_pickaxe", RuntimeID: 3},
			{Name: "minecraft:shears", RuntimeID: 4},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		b, ok := blocks[protocol.BlockPos{x, y, z}]
		return b.name, ok
	}
	w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
		b, ok := blocks[protocol.BlockPos{x, y, z}]
		return b.name, b.states, ok
	}
	return w
}

func logBlock(name, axis string) testBlock {
	var st map[string]any
	if axis != "" {
		st = map[string]any{"pillar_axis": axis}
	}
	return testBlock{name: name, states: st}
}

func leafBlock(name string, persistent bool) testBlock {
	return testBlock{name: name, states: map[string]any{"persistent_bit": persistent, "update_bit": false}}
}

func addOakTree(blocks map[protocol.BlockPos]testBlock, x, baseY, z, height int32) {
	blocks[protocol.BlockPos{x, baseY - 1, z}] = testBlock{name: "minecraft:dirt"}
	for dy := int32(0); dy < height; dy++ {
		blocks[protocol.BlockPos{x, baseY + dy, z}] = logBlock("minecraft:oak_log", "y")
	}
	topY := baseY + height - 1
	blocks[protocol.BlockPos{x, topY + 1, z}] = leafBlock("minecraft:oak_leaves", false)
	blocks[protocol.BlockPos{x + 1, topY, z}] = leafBlock("minecraft:oak_leaves", false)
	blocks[protocol.BlockPos{x - 1, topY, z}] = leafBlock("minecraft:oak_leaves", false)
}

func driveChopUntilIdle(m *Manager, blocks map[protocol.BlockPos]testBlock, pos mgl32.Vec3, startTick uint64, maxTicks int) (destroyed []protocol.BlockPos, nextTick uint64) {
	tick := startTick
	idle := 0
	for i := 0; i < maxTicks; i++ {
		out := stepAuth(m, pos, 0, tick)
		tick++
		actions, ok := out.BlockActions.Value()
		if !ok || len(actions) == 0 {
			idle++
			if idle >= 3 {
				break
			}
			continue
		}
		idle = 0
		for _, a := range actions {
			if a.Action == protocol.PlayerActionPredictDestroyBlock {
				destroyed = append(destroyed, a.BlockPos)
				blocks[a.BlockPos] = testBlock{name: "minecraft:air"}
			}
		}
	}
	return destroyed, tick
}

func countSaid(said []string, substr string) int {
	n := 0
	for _, s := range said {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

func TestTreeChopOakTreeFullAndVanillaTiming(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 4) // logs at y=64,65,66,67 (all within reach from 0.5,65.62,0.5)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(3, 1) // stone_pickaxe held initially
	w.Inventory[2] = item(1, 1) // diamond_axe in hotbar slot 2
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	// Start breaking the base log.
	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	// Auto-axe should have switched to diamond_axe in slot 2 via MobEquipment.
	if w.Self.HeldSlot != 2 {
		t.Fatalf("expected auto-axe to select slot 2, got %d", w.Self.HeldSlot)
	}
	if equips := sentTo[*packet.MobEquipment](ctx.toServer); len(equips) == 0 || equips[0].HotBarSlot != 2 {
		t.Fatalf("expected MobEquipment for slot 2, got %+v", equips)
	}

	// Verify exact vanillaBreakTicks for oak_log + diamond_axe (= 8 ticks) on first log.
	wantTicks, ok := vanillaBreakTicks("minecraft:oak_log", "minecraft:diamond_axe")
	if !ok || wantTicks != 8 {
		t.Fatalf("vanillaBreakTicks(oak_log, diamond_axe) = (%d, %v), want (8, true)", wantTicks, ok)
	}
	tick := uint64(2)
	for step := 1; step <= wantTicks; step++ {
		out := stepAuth(m, w.Self.Pos, 0, tick)
		tick++
		switch step {
		case 1:
			if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("step 1: expected StartBreak at (2,64,0), got %+v", out.BlockActions)
			}
		case wantTicks:
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{2, 64, 0}) ||
				!hasAction(out, protocol.PlayerActionStopBreak, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("step %d: expected PredictDestroy+StopBreak, got %+v", step, out.BlockActions)
			}
			blocks[protocol.BlockPos{2, 64, 0}] = testBlock{name: "minecraft:air"}
		default:
			if !hasAction(out, protocol.PlayerActionCrackBreak, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("step %d: expected CrackBreak, got %+v", step, out.BlockActions)
			}
			if hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("step %d: broke faster than vanillaBreakTicks (%d)", step, wantTicks)
			}
		}
	}

	// Drive the rest of the tree to completion and verify bottom-up order.
	rest, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, tick, 60)
	wantRest := []protocol.BlockPos{{2, 65, 0}, {2, 66, 0}, {2, 67, 0}}
	if len(rest) != len(wantRest) {
		t.Fatalf("destroyed %v, want %v", rest, wantRest)
	}
	for i := range wantRest {
		if rest[i] != wantRest[i] {
			t.Fatalf("destroyed[%d] = %v, want %v (bottom-up)", i, rest[i], wantRest[i])
		}
	}
	// Leaves should remain untouched when leaves=false.
	if blocks[protocol.BlockPos{2, 68, 0}].name != "minecraft:oak_leaves" {
		t.Fatalf("leaves should not be broken when leaves=false")
	}
}

func TestTreeChopSkipsLogHouse(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:dirt"},
		{2, 64, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 65, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 66, 0}: logBlock("minecraft:oak_log", "y"),
		{3, 64, 0}: {name: "minecraft:oak_planks"},
		{3, 65, 0}: {name: "minecraft:oak_planks"},
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	// Trigger twice on the same position -> message only once, no blocks broken.
	for tick := uint64(1); tick <= 2; tick++ {
		start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, tick)
		start.Position = w.Self.Pos
		m.HandleClient(start)
	}
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 3, 20)
	if len(destroyed) != 0 {
		t.Fatalf("log house was chopped: %v", destroyed)
	}
	if n := countSaid(ctx.said, "Not a natural tree, skipped"); n != 1 {
		t.Fatalf("expected skip message once, got %d (%v)", n, ctx.said)
	}
}

func TestTreeChopSkipsHouseWithPersistentLeaves(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:dirt"},
		{2, 64, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 65, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 66, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 67, 0}: leafBlock("minecraft:oak_leaves", true), // player-placed roof leaves
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 20)
	if len(destroyed) != 0 {
		t.Fatalf("house with persistent leaves was chopped: %v", destroyed)
	}
	if countSaid(ctx.said, "Not a natural tree, skipped") != 1 {
		t.Fatalf("expected skip message, got %v", ctx.said)
	}
}

func TestTreeChopSkipsLogPillarOnDirtWithoutLeaves(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:dirt"},
		{2, 64, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 65, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 66, 0}: logBlock("minecraft:oak_log", "y"),
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 20)
	if len(destroyed) != 0 {
		t.Fatalf("log pillar without leaves was chopped: %v", destroyed)
	}
	if countSaid(ctx.said, "Not a natural tree, skipped") != 1 {
		t.Fatalf("expected skip message, got %v", ctx.said)
	}
}

func TestTreeChopSkipsTreeAdjacentToPlanks(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 4)
	blocks[protocol.BlockPos{3, 64, 0}] = testBlock{name: "minecraft:spruce_planks"}

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 20)
	if len(destroyed) != 0 {
		t.Fatalf("tree adjacent to planks was chopped: %v", destroyed)
	}
	if countSaid(ctx.said, "Not a natural tree, skipped") != 1 {
		t.Fatalf("expected skip message, got %v", ctx.said)
	}
}

func TestTreeChopSkipsStrippedLogColumn(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:dirt"},
		{2, 64, 0}: logBlock("minecraft:stripped_oak_log", "y"),
		{2, 65, 0}: logBlock("minecraft:stripped_oak_log", "y"),
		{2, 66, 0}: leafBlock("minecraft:oak_leaves", false),
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 20)
	if len(destroyed) != 0 {
		t.Fatalf("stripped log column was chopped: %v", destroyed)
	}
	if countSaid(ctx.said, "Not a natural tree, skipped") != 1 {
		t.Fatalf("expected skip message, got %v", ctx.said)
	}
}

func TestTreeChopTallTreeOutOfReachAndResume(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 8) // y=64..69 reachable from (0.5,65.62,0.5); y=70,71 out of reach

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	destroyed, tick := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 100)
	if len(destroyed) != 6 {
		t.Fatalf("expected 6 reachable logs broken, got %d (%v)", len(destroyed), destroyed)
	}
	if countSaid(ctx.said, "2 logs left out of reach") != 1 {
		t.Fatalf("expected '2 logs left out of reach' once, got %v", ctx.said)
	}

	// Move player upward so y=70,71 are now in reach -> resumes automatically.
	higherPos := mgl32.Vec3{0.5, 69 + EyeHeight, 0.5}
	more, _ := driveChopUntilIdle(m, blocks, higherPos, tick, 40)
	if len(more) != 2 || more[0] != (protocol.BlockPos{2, 70, 0}) || more[1] != (protocol.BlockPos{2, 71, 0}) {
		t.Fatalf("expected remaining 2 logs broken after moving closer, got %v", more)
	}
}

func TestTreeChopRespects96Cap(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	// Build a 120-log connected oak cluster (2x2x30) on dirt with natural leaves near the base.
	for dx := int32(0); dx <= 1; dx++ {
		for dz := int32(0); dz <= 1; dz++ {
			blocks[protocol.BlockPos{2 + dx, 63, dz}] = testBlock{name: "minecraft:dirt"}
			for dy := int32(0); dy < 30; dy++ {
				blocks[protocol.BlockPos{2 + dx, 64 + dy, dz}] = logBlock("minecraft:oak_log", "y")
			}
		}
	}
	blocks[protocol.BlockPos{1, 66, 0}] = leafBlock("minecraft:oak_leaves", false)

	w := treeTestWorld(blocks)
	cluster := collectTreeCluster(w, protocol.BlockPos{2, 64, 0}, "minecraft:oak_log")
	if len(cluster) != 96 {
		t.Fatalf("expected cluster capped at 96, got %d", len(cluster))
	}
	if !validateNaturalTree(w, cluster, "oak") {
		t.Fatalf("expected 96-log cluster to pass natural tree validation")
	}
}

func TestTreeChopUnknownBlocksAndDisabled(t *testing.T) {
	// Unknown blocks (nil BlockAt/BlockStateAt): does nothing and says nothing.
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)
	ctx.said = nil

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("acted on unknown blocks: %+v", actions)
	}
	if len(ctx.said) != 0 {
		t.Fatalf("unexpected chat on unknown blocks: %v", ctx.said)
	}

	// Disabled module does nothing even on a valid oak tree.
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 4)
	w2 := treeTestWorld(blocks)
	w2.Inventory[0] = item(1, 1)
	ctx2 := &fakeCtx{}
	m2 := NewManager(ctx2, w2, "", []Module{NewTreeChop()})
	// Keep disabled.
	start2 := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start2.Position = w2.Self.Pos
	m2.HandleClient(start2)
	out2 := stepAuth(m2, w2.Self.Pos, 0, 2)
	if actions, ok := out2.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("disabled treechop broke blocks: %+v", actions)
	}
}

func TestTreeChopAuraPicksNearestTreeAndIgnoresHouse(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	// Closer log house at x=-1, z=0 (distance ~1.5), well separated from the trees' natural canopies.
	blocks[protocol.BlockPos{-1, 63, 0}] = testBlock{name: "minecraft:dirt"}
	blocks[protocol.BlockPos{-1, 64, 0}] = logBlock("minecraft:oak_log", "y")
	blocks[protocol.BlockPos{-1, 65, 0}] = logBlock("minecraft:oak_log", "y")
	blocks[protocol.BlockPos{-1, 66, 0}] = leafBlock("minecraft:oak_leaves", true) // persistent -> house

	// Further natural oak tree at x=3, z=0 (distance ~2.5).
	addOakTree(blocks, 3, 64, 0, 3)

	// Even further natural oak tree at x=0, z=4 (distance ~3.5).
	addOakTree(blocks, 0, 64, 4, 3)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(ctx, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	// First idle auth packet should pick the nearest qualifying tree at (3,64,0) and ignore the house at (-1,64,0).
	out := stepAuth(m, w.Self.Pos, 0, 1)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{3, 64, 0}) {
		t.Fatalf("expected aura to start on nearest tree (3,64,0), got %+v", out.BlockActions)
	}
	if blocks[protocol.BlockPos{-1, 64, 0}].name != "minecraft:oak_log" {
		t.Fatalf("aura touched log house")
	}

	// Finish chopping the first tree (3 logs).
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 40)
	for _, pos := range destroyed {
		if pos.X() == -1 && pos.Z() == 0 {
			t.Fatalf("aura broke house log at %v", pos)
		}
	}
	if len(destroyed) < 3 {
		t.Fatalf("expected all 3 logs of nearest tree chopped, got %v", destroyed)
	}
}

func TestTreeChopLeavesCommandAndCancel(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 2) // logs at y=64,65; leaves at (2,66,0), (3,65,0), (1,65,0)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.leaves.Value = true
	m := NewManager(ctx, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	// .chop status while idle.
	if handled, err := m.Command(".chop"); !handled || err != nil {
		t.Fatalf(".chop failed: handled=%v err=%v", handled, err)
	}
	if countSaid(ctx.said, "Chop one log") != 1 {
		t.Fatalf("expected idle status, got %v", ctx.said)
	}

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	// .chop status while active.
	ctx.said = nil
	_, _ = m.Command(".chop")
	if countSaid(ctx.said, "chopping oak_log") != 1 {
		t.Fatalf("expected active status, got %v", ctx.said)
	}

	// Drive to completion -> both logs and natural leaves within reach should be broken.
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 60)
	if len(destroyed) != 5 { // 2 logs + 3 leaves
		t.Fatalf("expected 2 logs + 3 leaves broken, got %d (%v)", len(destroyed), destroyed)
	}

	// Verify .chop stop emits AbortBreak and stops.
	addOakTree(blocks, 2, 64, 0, 3)
	start2 := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 100)
	start2.Position = w.Self.Pos
	m.HandleClient(start2)
	out := stepAuth(m, w.Self.Pos, 0, 101)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected StartBreak, got %+v", out.BlockActions)
	}
	_, _ = m.Command(".chop stop")
	out = stepAuth(m, w.Self.Pos, 0, 102)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected AbortBreak after .chop stop, got %+v", out.BlockActions)
	}
	out = stepAuth(m, w.Self.Pos, 0, 103)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("continued chopping after .chop stop: %+v", actions)
	}
}

func TestTreeChopPillarAxisAndCancelEvents(t *testing.T) {
	// Horizontal branch <= 20% touching natural leaves passes.
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 4)                                          // 4 vertical logs
	blocks[protocol.BlockPos{3, 67, 0}] = logBlock("minecraft:oak_log", "x") // 1/5 = 20%, touches leaf at (2,68,0)/(3,67,0)
	blocks[protocol.BlockPos{4, 67, 0}] = leafBlock("minecraft:oak_leaves", false)
	w := treeTestWorld(blocks)
	cluster := collectTreeCluster(w, protocol.BlockPos{2, 64, 0}, "minecraft:oak_log")
	if !validateNaturalTree(w, cluster, "oak") {
		t.Fatalf("expected <=20%% branch log touching natural leaves to pass")
	}

	// Horizontal log beam (>20% non-y) fails.
	blocks[protocol.BlockPos{3, 66, 0}] = logBlock("minecraft:oak_log", "x")
	cluster = collectTreeCluster(w, protocol.BlockPos{2, 64, 0}, "minecraft:oak_log")
	if validateNaturalTree(w, cluster, "oak") {
		t.Fatalf("expected >20%% non-y logs to fail validation")
	}

	// Cancel on dimension change.
	blocks2 := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks2, 2, 64, 0, 3)
	w2 := treeTestWorld(blocks2)
	w2.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w2, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)
	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w2.Self.Pos
	m.HandleClient(start)
	stepAuth(m, w2.Self.Pos, 0, 2)
	m.HandleServer(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	out := stepAuth(m, w2.Self.Pos, 0, 3)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("continued chopping after ChangeDimension: %+v", actions)
	}

	// Cancel on death.
	start2 := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 4)
	start2.Position = w2.Self.Pos
	m.HandleClient(start2)
	stepAuth(m, w2.Self.Pos, 0, 5)
	m.HandleServer(&packet.SetHealth{Health: 0})
	out = stepAuth(m, w2.Self.Pos, 0, 6)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("continued chopping after death: %+v", actions)
	}
}

func destroyedSet(list []protocol.BlockPos) map[protocol.BlockPos]bool {
	out := make(map[protocol.BlockPos]bool, len(list))
	for _, p := range list {
		out[p] = true
	}
	return out
}

func TestTreeChopNoFilterChopsLogHouseAndStripped(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:stone"}, // not tree ground
		{2, 64, 0}: logBlock("minecraft:oak_log", "x"),
		{2, 65, 0}: logBlock("minecraft:oak_log", "x"),
		{3, 64, 0}: {name: "minecraft:oak_planks"}, // build block next to it
		{0, 64, 2}: logBlock("minecraft:stripped_spruce_log", "y"),
		{0, 65, 2}: logBlock("minecraft:stripped_spruce_log", "y"),
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.natural.Value = false
	m := NewManager(ctx, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	destroyed, tick := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 80)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 64, 0}] || !got[protocol.BlockPos{2, 65, 0}] {
		t.Fatalf("no-filter did not chop the log house: %v", destroyed)
	}
	if got[protocol.BlockPos{3, 64, 0}] || got[protocol.BlockPos{2, 63, 0}] {
		t.Fatalf("chopped non-log blocks: %v", destroyed)
	}

	start = startBreakAuthInput(protocol.BlockPos{0, 64, 2}, tick)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	destroyed, _ = driveChopUntilIdle(m, blocks, w.Self.Pos, tick+1, 80)
	if len(destroyed) != 2 {
		t.Fatalf("stripped logs not chopped: %v", destroyed)
	}
	if countSaid(ctx.said, "Not a natural tree") != 0 {
		t.Fatalf("no-filter should never skip: %v", ctx.said)
	}
}

func TestTreeChopNoFilterAuraClearsEverythingInReach(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	// Log house with persistent leaves (natural mode ignores it), a natural tree and a warped stem.
	blocks[protocol.BlockPos{-1, 63, 0}] = testBlock{name: "minecraft:stone"}
	blocks[protocol.BlockPos{-1, 64, 0}] = logBlock("minecraft:oak_log", "y")
	blocks[protocol.BlockPos{-1, 65, 0}] = logBlock("minecraft:oak_log", "y")
	blocks[protocol.BlockPos{-1, 66, 0}] = leafBlock("minecraft:oak_leaves", true)
	addOakTree(blocks, 3, 64, 0, 3)
	blocks[protocol.BlockPos{0, 64, 3}] = logBlock("minecraft:warped_stem", "y")
	blocks[protocol.BlockPos{0, 65, 3}] = logBlock("minecraft:oak_wood", "y")
	blocks[protocol.BlockPos{1, 64, 1}] = testBlock{name: "minecraft:cobblestone"}

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.natural.Value = false
	tc.aura.Value = true
	tc.leaves.Value = true
	m := NewManager(ctx, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	var all []protocol.BlockPos
	tick := uint64(1)
	for round := 0; round < 6; round++ {
		var d []protocol.BlockPos
		d, tick = driveChopUntilIdle(m, blocks, w.Self.Pos, tick, 200)
		all = append(all, d...)
		for i := 0; i < treeAuraRecheckTick+1; i++ { // let the aura cooldown elapse
			stepAuth(m, w.Self.Pos, 0, tick)
			tick++
		}
	}
	got := destroyedSet(all)
	for _, want := range []protocol.BlockPos{
		{-1, 64, 0}, {-1, 65, 0}, {-1, 66, 0}, // house logs + persistent leaf
		{3, 64, 0}, {3, 65, 0}, {3, 66, 0}, // natural tree
		{0, 64, 3}, {0, 65, 3}, // stem and wood
	} {
		if !got[want] {
			t.Fatalf("aura left %v standing; destroyed %v", want, all)
		}
	}
	if got[protocol.BlockPos{1, 64, 1}] || got[protocol.BlockPos{-1, 63, 0}] {
		t.Fatalf("aura broke non-wood blocks: %v", all)
	}
}

func TestTreeChopNaturalModeStillDefault(t *testing.T) {
	if !NewTreeChop().natural.Value {
		t.Fatal("natural-only must stay the default so player builds are safe")
	}
}

func shearTestBlocks() map[protocol.BlockPos]testBlock {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 3, 64, 0, 3)                                                  // logs (3,64..66,0), natural leaves at (3,67,0) (4,66,0) (2,66,0)
	blocks[protocol.BlockPos{0, 65, 2}] = leafBlock("minecraft:birch_leaves", false) // natural, other wood
	blocks[protocol.BlockPos{-2, 65, 0}] = leafBlock("minecraft:oak_leaves", true)   // player-placed
	return blocks
}

func runAura(m *Manager, blocks map[protocol.BlockPos]testBlock, pos mgl32.Vec3, rounds int) []protocol.BlockPos {
	var all []protocol.BlockPos
	tick := uint64(1)
	for round := 0; round < rounds; round++ {
		var d []protocol.BlockPos
		d, tick = driveChopUntilIdle(m, blocks, pos, tick, 300)
		all = append(all, d...)
		for i := 0; i < treeAuraRecheckTick+1; i++ {
			stepAuth(m, pos, 0, tick)
			tick++
		}
	}
	return all
}

func TestTreeChopShearsAuraClearsNaturalLeavesOnly(t *testing.T) {
	blocks := shearTestBlocks()
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(4, 1) // shears
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	got := destroyedSet(runAura(m, blocks, w.Self.Pos, 4))
	for _, want := range []protocol.BlockPos{{3, 67, 0}, {4, 66, 0}, {2, 66, 0}, {0, 65, 2}} {
		if !got[want] {
			t.Fatalf("shears left natural leaf %v; destroyed %v", want, got)
		}
	}
	for _, keep := range []protocol.BlockPos{{-2, 65, 0}, {3, 64, 0}, {3, 65, 0}, {3, 66, 0}} {
		if got[keep] {
			t.Fatalf("shears broke %v (player leaf or log)", keep)
		}
	}
	if ticks, _ := vanillaBreakTicks("minecraft:oak_leaves", "minecraft:shears"); ticks != 1 {
		t.Fatalf("shears on leaves = %d ticks, want 1 (vanilla speed 15)", ticks)
	}
}

func TestTreeChopShearsNoFilterTakesPlayerLeavesToo(t *testing.T) {
	blocks := shearTestBlocks()
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(4, 1)
	tc := NewTreeChop()
	tc.aura.Value = true
	tc.natural.Value = false
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)
	got := destroyedSet(runAura(m, blocks, w.Self.Pos, 4))
	if !got[protocol.BlockPos{-2, 65, 0}] {
		t.Fatalf("no-filter shears skipped placed leaves: %v", got)
	}
	if got[protocol.BlockPos{3, 64, 0}] {
		t.Fatal("shears must not chop logs")
	}
}

func TestTreeChopAuraIdleWithoutAxeOrShears(t *testing.T) {
	blocks := shearTestBlocks()
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(3, 1) // stone pickaxe
	tc := NewTreeChop()
	tc.aura.Value = true
	tc.natural.Value = false
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)
	if got := runAura(m, blocks, w.Self.Pos, 3); len(got) != 0 {
		t.Fatalf("aura ran without an axe or shears: %v", got)
	}
}

func TestTreeChopAuraStopsWhenAxePutAway(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 3)
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // axe
	w.Inventory[1] = item(3, 1) // pickaxe
	tc := NewTreeChop()
	tc.aura.Value = true
	tc.axe.Value = false
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	out := stepAuth(m, w.Self.Pos, 0, 1)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("axe aura did not start: %+v", out.BlockActions)
	}
	m.HandleClient(&packet.MobEquipment{EntityRuntimeID: w.Self.RuntimeID, HotBarSlot: 1, InventorySlot: 1, WindowID: protocol.WindowIDInventory})
	out = stepAuth(m, w.Self.Pos, 0, 2)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected AbortBreak after switching off the axe, got %+v", out.BlockActions)
	}
	for tick := uint64(3); tick < 60; tick++ {
		out = stepAuth(m, w.Self.Pos, 0, tick)
		if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
			t.Fatalf("kept chopping without an axe: %+v", actions)
		}
	}
}

func TestTreeChopAbortedBreakRequeuesLog(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 3) // y=64, 65, 66

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_axe (8 ticks/log)
	origPos := w.Self.Pos
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	// Start breaking base log (2,64,0).
	out := stepAuth(m, origPos, 0, 1)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected StartBreak on (2,64,0), got %+v", out.BlockActions)
	}
	// Step out of reach mid-break -> must emit AbortBreak and NOT permanently lose (2,64,0).
	farPos := mgl32.Vec3{-6, 64 + EyeHeight, 0.5}
	out = stepAuth(m, farPos, 0, 2)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected AbortBreak when moving out of reach, got %+v", out.BlockActions)
	}
	// Step back in reach -> must retry (2,64,0) and chop all 3 logs of the tree.
	destroyed, _ := driveChopUntilIdle(m, blocks, origPos, 3, 60)
	got := destroyedSet(destroyed)
	for _, want := range []protocol.BlockPos{{2, 64, 0}, {2, 65, 0}, {2, 66, 0}} {
		if !got[want] {
			t.Fatalf("aborted log %v was lost; destroyed = %v", want, destroyed)
		}
	}
}

func TestTreeChopStandingOnLogDoesNotDropIt(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 3)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	m := NewManager(&fakeCtx{}, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	// Stand on top of the base log (2,64,0) when starting the job.
	onLog := mgl32.Vec3{2.5, 65 + EyeHeight, 0.5}
	start := startBreakAuthInput(protocol.BlockPos{2, 65, 0}, 1)
	start.Position = onLog
	m.HandleClient(start)

	destroyed, tick := driveChopUntilIdle(m, blocks, onLog, 2, 40)
	got := destroyedSet(destroyed)
	if got[protocol.BlockPos{2, 64, 0}] {
		t.Fatalf("must not mine log directly under feet: %v", destroyed)
	}
	if !got[protocol.BlockPos{2, 65, 0}] || !got[protocol.BlockPos{2, 66, 0}] {
		t.Fatalf("expected upper logs chopped while standing on base, got %v", destroyed)
	}

	// Step off the base log -> it must still be queued and get chopped.
	offLog := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	more, _ := driveChopUntilIdle(m, blocks, offLog, tick, 40)
	if !destroyedSet(more)[protocol.BlockPos{2, 64, 0}] {
		t.Fatalf("base log was permanently pruned while standing on it; more = %v", more)
	}
}

func TestTreeChopAuraSwitchesAwayFromUnreachableTree(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 8)  // tall tree: y=70,71 unreachable from ground
	addOakTree(blocks, 12, 64, 0, 3) // second tree 10 blocks away

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(ctx, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	// Chop reachable bottom 6 logs of tree 1; top 2 remain out of reach.
	d1, tick := driveChopUntilIdle(m, blocks, w.Self.Pos, 1, 100)
	if len(d1) != 6 {
		t.Fatalf("expected 6 reachable logs of tree 1 chopped, got %d (%v)", len(d1), d1)
	}

	// Player walks over to tree 2 without putting away the axe or running .chop stop.
	nearTree2 := mgl32.Vec3{10.5, 64 + EyeHeight, 0.5}
	var d2 []protocol.BlockPos
	for round := 0; round < 2; round++ {
		var d []protocol.BlockPos
		d, tick = driveChopUntilIdle(m, blocks, nearTree2, tick, 80)
		d2 = append(d2, d...)
		for i := 0; i < treeAuraRecheckTick+1; i++ {
			stepAuth(m, nearTree2, 0, tick)
			tick++
		}
	}
	got := destroyedSet(d2)
	for _, want := range []protocol.BlockPos{{12, 64, 0}, {12, 65, 0}, {12, 66, 0}} {
		if !got[want] {
			t.Fatalf("aura stalled on unreachable tree 1 and never chopped tree 2 (%v); destroyed = %v", want, d2)
		}
	}
}

func TestTreeChopNaturalModeFinishesPartiallyChoppedTreeAndPaleOak(t *testing.T) {
	// Partially chopped oak tree (bottom 2 logs already air above dirt) still passes natural check.
	blocks := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:dirt"},
		{2, 64, 0}: {name: "minecraft:air"},
		{2, 65, 0}: {name: "minecraft:air"},
		{2, 66, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 67, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 68, 0}: leafBlock("minecraft:oak_leaves", false),
	}
	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 1, 50)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 66, 0}] || !got[protocol.BlockPos{2, 67, 0}] {
		t.Fatalf("failed to finish partially chopped natural tree: %v", destroyed)
	}

	// Floating log build over stone must still be rejected even with natural leaves.
	floating := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:stone"},
		{2, 64, 0}: {name: "minecraft:air"},
		{2, 65, 0}: logBlock("minecraft:oak_log", "y"),
		{2, 66, 0}: leafBlock("minecraft:oak_leaves", false),
	}
	wf := treeTestWorld(floating)
	if validateNaturalTree(wf, collectTreeCluster(wf, protocol.BlockPos{2, 65, 0}, "minecraft:oak_log"), "oak") {
		t.Fatal("floating log over stone must not pass natural tree validation")
	}

	// Pale oak on pale_moss_block passes natural validation.
	pale := map[protocol.BlockPos]testBlock{
		{2, 63, 0}: {name: "minecraft:pale_moss_block"},
		{2, 64, 0}: logBlock("minecraft:pale_oak_log", "y"),
		{2, 65, 0}: logBlock("minecraft:pale_oak_log", "y"),
		{2, 66, 0}: leafBlock("minecraft:pale_oak_leaves", false),
	}
	wp := treeTestWorld(pale)
	if !validateNaturalTree(wp, collectTreeCluster(wp, protocol.BlockPos{2, 64, 0}, "minecraft:pale_oak_log"), "pale_oak") {
		t.Fatal("pale oak on pale_moss_block should pass natural tree validation")
	}
}

func TestTreeChopPausesForAutoEatAndResumesSameTree(t *testing.T) {
	for _, auraMode := range []bool{true, false} {
		name := "manual"
		if auraMode {
			name = "aura"
		}
		t.Run(name, func(t *testing.T) {
			blocks := map[protocol.BlockPos]testBlock{}
			addOakTree(blocks, 2, 64, 0, 4)

			w := NewWorld(minecraft.GameData{
				EntityRuntimeID: 1,
				EntityUniqueID:  1,
				PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
				Items: []protocol.ItemEntry{
					{Name: "minecraft:diamond_axe", RuntimeID: 1},
					{Name: "minecraft:cooked_beef", RuntimeID: 2},
				},
			})
			w.BlockAt = func(x, y, z int32) (string, bool) {
				b, ok := blocks[protocol.BlockPos{x, y, z}]
				return b.name, ok
			}
			w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
				b, ok := blocks[protocol.BlockPos{x, y, z}]
				return b.name, b.states, ok
			}
			w.Inventory[0] = item(1, 1)  // diamond_axe
			w.Inventory[3] = item(2, 16) // cooked_beef
			w.Self.HeldSlot = 0
			w.Self.Hunger = 20

			ctx := &fakeCtx{}
			ae := NewAutoEat()
			tc := NewTreeChop()
			tc.aura.Value = auraMode
			m := NewManager(ctx, w, "", []Module{ae, tc})
			_ = m.SetEnabled("autoeat", true)
			_ = m.SetEnabled("treechop", true)

			tick := uint64(1)
			if !auraMode {
				start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, tick)
				start.Position = w.Self.Pos
				m.HandleClient(start)
				tick++
			}
			// Start breaking the first log (takes 8 ticks).
			out := stepAuth(m, w.Self.Pos, 0, tick)
			tick++
			if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("expected StartBreak on (2,64,0), got %+v", out.BlockActions)
			}
			// Hunger drops mid-break -> AutoEat switches to slot 3 (food).
			w.Self.Hunger = 10
			_ = ae.OnTick(ctx, w)
			if w.Self.HeldSlot != 3 || !w.Self.Eating {
				t.Fatalf("expected AutoEat to hold slot 3 and set Eating, got slot=%d eating=%v", w.Self.HeldSlot, w.Self.Eating)
			}
			// Next input tick must abort (2,64,0) and NOT yank slot back to axe.
			out = stepAuth(m, w.Self.Pos, 0, tick)
			tick++
			if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("expected AbortBreak when AutoEat starts, got %+v", out.BlockActions)
			}
			// Run through all 32 eating ticks; TreeChop must never steal slot 3 or break blocks with food.
			for i := 0; i < 32; i++ {
				if w.Self.HeldSlot != 3 {
					t.Fatalf("tick %d: TreeChop stole hotbar slot %d during AutoEat", i, w.Self.HeldSlot)
				}
				if i < 31 {
					o := stepAuth(m, w.Self.Pos, 0, tick)
					tick++
					if acts, ok := o.BlockActions.Value(); ok && len(acts) > 0 {
						t.Fatalf("TreeChop sent block actions while AutoEat was eating: %+v", acts)
					}
				}
				_ = ae.OnTick(ctx, w)
			}
			// AutoEat finished and restored the axe to slot 0; hunger recovered.
			w.Self.Hunger = 18
			if w.Self.HeldSlot != 0 || w.Self.Eating {
				t.Fatalf("expected AutoEat to restore slot 0 and clear Eating, got slot=%d eating=%v", w.Self.HeldSlot, w.Self.Eating)
			}
			// TreeChop must resume and finish ALL 4 logs of the original tree (including the aborted base log!).
			destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, tick, 80)
			got := destroyedSet(destroyed)
			for _, want := range []protocol.BlockPos{{2, 64, 0}, {2, 65, 0}, {2, 66, 0}, {2, 67, 0}} {
				if !got[want] {
					t.Fatalf("log %v left standing after AutoEat pause; destroyed = %v", want, destroyed)
				}
			}
		})
	}
}

func TestTreeChopAuraChopsWhenBaseOutOfReachButTrunkReachable(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 60, 0, 7) // base at y=60 (dist ~5.8 from y=65.62), trunk y=63..66 reachable

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	tc := NewTreeChop()
	tc.aura.Value = true
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 1, 80)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 63, 0}] || !got[protocol.BlockPos{2, 64, 0}] {
		t.Fatalf("expected aura to chop reachable trunk logs even when base is >4.5m away, got %v", destroyed)
	}
}

func TestTreeChopToolSwitchMidBreakAbortsAndRequeues(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 2)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_axe (8 ticks)
	w.Inventory[1] = item(3, 1) // stone_pickaxe (60 ticks on log)
	tc := NewTreeChop()
	tc.axe.Value = false
	m := NewManager(&fakeCtx{}, w, "", []Module{tc})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected StartBreak, got %+v", out.BlockActions)
	}
	// Player switches off axe to pickaxe mid-break -> must abort instead of finishing at axe speed.
	m.HandleClient(&packet.MobEquipment{EntityRuntimeID: w.Self.RuntimeID, HotBarSlot: 1, InventorySlot: 1, WindowID: protocol.WindowIDInventory})
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected AbortBreak after mid-break tool change, got %+v", out.BlockActions)
	}
	// Switch back to diamond axe -> retries (2,64,0) and finishes both logs.
	m.HandleClient(&packet.MobEquipment{EntityRuntimeID: w.Self.RuntimeID, HotBarSlot: 0, InventorySlot: 0, WindowID: protocol.WindowIDInventory})
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 4, 50)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 64, 0}] || !got[protocol.BlockPos{2, 65, 0}] {
		t.Fatalf("expected both logs broken after returning to axe, got %v", destroyed)
	}
}

func TestTreeChopWaitsWhilePlayerIsActivelyCracking(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	addOakTree(blocks, 2, 64, 0, 2)

	w := treeTestWorld(blocks)
	w.Inventory[0] = item(1, 1)
	m := NewManager(&fakeCtx{}, w, "", []Module{NewTreeChop()})
	_ = m.SetEnabled("treechop", true)

	start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	// Tick 2: client is still holding left-click (CrackBreak on base log). TreeChop must not
	// inject a duplicate StartBreak into the same packet.
	crack := authInput(w.Self.Pos, 2, packet.InputFlagPerformBlockActions)
	crack.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionCrackBreak, BlockPos: protocol.BlockPos{2, 64, 0}, Face: 1},
	})
	outPk, _ := m.HandleClient(crack)
	out := outPk.(*packet.PlayerAuthInput)
	if hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("injected duplicate StartBreak on top of client CrackBreak: %+v", out.BlockActions)
	}
	// Tick 3: client finishes breaking (2,64,0) itself (before server UpdateBlock arrives).
	fin := authInput(w.Self.Pos, 3, packet.InputFlagPerformBlockActions)
	fin.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionPredictDestroyBlock, BlockPos: protocol.BlockPos{2, 64, 0}, Face: 1},
		{Action: protocol.PlayerActionStopBreak, BlockPos: protocol.BlockPos{2, 64, 0}, Face: 1},
	})
	outPk, _ = m.HandleClient(fin)
	out = outPk.(*packet.PlayerAuthInput)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 65, 0}) {
		t.Fatalf("expected TreeChop to advance immediately to (2,65,0) after client broke (2,64,0), got %+v", out.BlockActions)
	}
}

// Poplar leaves are named after their colour, not after the tree.
func TestTreeChopTakesPoplarAndStillSkipsOtherWoodsLeaves(t *testing.T) {
	for _, tc := range []struct {
		log, leaf string
		chops     bool
	}{
		{"minecraft:poplar_log", "minecraft:orange_poplar_leaves", true},
		{"minecraft:poplar_log", "minecraft:yellow_poplar_leaves", true},
		{"minecraft:poplar_log", "minecraft:birch_leaves", false},
		{"minecraft:oak_log", "minecraft:azalea_leaves_flowered", true},
		{"minecraft:oak_log", "minecraft:dark_oak_leaves", false},
	} {
		blocks := map[protocol.BlockPos]testBlock{{2, 63, 0}: {name: "minecraft:dirt"}}
		for y := int32(64); y < 68; y++ {
			blocks[protocol.BlockPos{2, y, 0}] = logBlock(tc.log, "y")
		}
		for _, p := range []protocol.BlockPos{{2, 68, 0}, {3, 67, 0}, {1, 67, 0}, {2, 67, 1}, {2, 67, -1}} {
			blocks[p] = leafBlock(tc.leaf, false)
		}
		w := treeTestWorld(blocks)
		w.Inventory[0] = item(1, 1) // diamond_axe
		m := NewManager(&fakeCtx{}, w, "", []Module{NewTreeChop()})
		_ = m.SetEnabled("treechop", true)
		start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
		start.Position = w.Self.Pos
		m.HandleClient(start)
		got, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 2, 200)
		if (len(got) == 4) != tc.chops || (!tc.chops && len(got) != 0) {
			t.Errorf("%s with %s: broke %v, want chopped %v", tc.log, tc.leaf, got, tc.chops)
		}
	}
}
