package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func placerTestWorld(feet protocol.BlockPos, blocks map[protocol.BlockPos]string) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{float32(feet[0]) + 0.5, float32(feet[1]) + EyeHeight, float32(feet[2]) + 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:stone_bricks", RuntimeID: 10},
			{Name: "minecraft:cobblestone", RuntimeID: 11},
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 12},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if name, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return name, true
		}
		return "minecraft:air", true
	}
	return w
}

func blockItem(netID int32, count uint16) protocol.ItemInstance {
	it := item(netID, count)
	it.Stack.BlockRuntimeID = int32(netID) + 100
	return it
}

func placedPositions(pkts []packet.Packet) ([]protocol.BlockPos, []uint16) {
	var positions []protocol.BlockPos
	var counts []uint16
	for _, pk := range pkts {
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			continue
		}
		use, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
		if !ok || use.ActionType != protocol.UseItemActionClickBlock {
			continue
		}
		positions = append(positions, use.BlockPosition)
		counts = append(counts, use.HeldItem.Stack.Count)
	}
	return positions, counts
}

func TestAutoPlacerSelectShapesAndLiveState(t *testing.T) {
	w := placerTestWorld(protocol.BlockPos{5, 64, 10}, map[protocol.BlockPos]string{})
	w.Self.Yaw = 0 // facing +Z (south)
	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	m := NewManager(ctx, w, "", []Module{ap})

	// Tap 2 corners while disabled.
	_, _ = m.Command(".place select")
	if ap.Enabled() {
		t.Fatal("select must not enable Auto Place")
	}
	if st := m.LiveState(); !strings.Contains(st.Placer, "Tap corner 1") || st.PlacerActive {
		t.Fatalf("LiveState selecting = %+v", st)
	}
	tap := func(pos protocol.BlockPos, tick uint64) {
		in := authInput(w.Self.Pos, tick, packet.InputFlagPerformBlockActions)
		in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{
			Action: protocol.PlayerActionStartBreak, BlockPos: pos, Face: 1,
		}})
		m.HandleClient(in)
	}
	tap(protocol.BlockPos{2, 64, 2}, 1)
	tap(protocol.BlockPos{4, 67, 2}, 2)
	if !ap.box.set || ap.box.min != (protocol.BlockPos{2, 64, 2}) || ap.box.max != (protocol.BlockPos{4, 67, 2}) {
		t.Fatalf("tapped box = %+v", ap.box)
	}

	// Quick shapes: wall, floor, chunk.
	_, _ = m.Command(".place wall 10 4")
	if ap.box.min != (protocol.BlockPos{5, 64, 11}) || ap.box.max != (protocol.BlockPos{5, 67, 20}) {
		t.Fatalf("wall 10 4 = min %v max %v", ap.box.min, ap.box.max)
	}
	_, _ = m.Command(".place floor 3 5")
	if ap.box.min[1] != 63 || ap.box.max[1] != 63 || ap.box.volume() != 15 {
		t.Fatalf("floor 3 5 = min %v max %v vol=%d", ap.box.min, ap.box.max, ap.box.volume())
	}
	_, _ = m.Command(".place chunk")
	if ap.box.min != (protocol.BlockPos{0, 63, 0}) || ap.box.max != (protocol.BlockPos{15, 63, 15}) {
		t.Fatalf("chunk = min %v max %v", ap.box.min, ap.box.max)
	}
}

func TestAutoPlacerBottomToTopWallAndHitboxGuard(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	// Ground at Y=63
	for x := int32(-4); x <= 6; x++ {
		for z := int32(-4); z <= 6; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:stone"
		}
	}
	// Player stands ON TOP of the wall line at (0, 64, 0) while wall box covers (0, 64..66, 0..2).
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, blocks)
	w.Inventory[0] = blockItem(10, 64) // stone_bricks
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	m := NewManager(ctx, w, "", []Module{ap})

	_, _ = m.Command(".place pos1 0 64 0")
	_, _ = m.Command(".place pos2 0 66 2")
	_, _ = m.Command(".place start bottom")
	if !ap.Enabled() {
		t.Fatalf("Auto Place failed to start: %v", ctx.said)
	}

	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 1, 0))
	posList, counts := placedPositions(ctx.toServer)
	if len(posList) == 0 {
		t.Fatal("expected placements on tick 1")
	}
	// Must NOT place inside player's feet (0,64,0) or head (0,65,0) — only (0,66,0) and Z=1,2!
	for _, p := range posList {
		if p == (protocol.BlockPos{0, 64, 0}) || p == (protocol.BlockPos{0, 65, 0}) {
			t.Fatalf("placed inside player hitbox at %v", p)
		}
	}
	// Lowest layer (Y=64) must be placed before upper layers (Y=65, 66).
	if posList[0][1] != 64 && posList[0][1] != 63 { // support may be (x,63,z) if clicking ground top face
		t.Fatalf("first click was at Y=%d, want bottom layer", posList[0][1])
	}
	// Stack counts in the batch must decrement strictly: 64, 63, 62, ...
	for i, c := range counts {
		if want := uint16(64 - i); c != want {
			t.Fatalf("batch[%d] HeldItem.Count = %d, want %d", i, c, want)
		}
	}
}

// At reach 7 the server refuses clicks whose block corner is over 7.2 from the eyes; one of them spoils the
// held counts of the whole batch behind it.
func TestAutoPlacerAtFullReachStaysInTheServersRange(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	for x := int32(-9); x <= 9; x++ {
		for z := int32(-9); z <= 9; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:stone"
		}
	}
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, blocks)
	w.Inventory[0] = blockItem(10, 64)
	ap := NewAutoPlacer()
	m := NewManager(&fakeCtx{}, w, "", []Module{ap})
	ap.reach.Value = 7
	_, _ = m.Command(".place pos1 -8 64 -8")
	_, _ = m.Command(".place pos2 8 64 8")
	found := ap.collectCandidates(w, w.Self.Pos, placerModeBottom)
	west, east := false, false
	for _, c := range found {
		if !clickAllowed(w.Self.Pos, c.support[0], c.support[1], c.support[2]) {
			t.Fatalf("would click %v from %v: out of the server's range", c.support, w.Self.Pos)
		}
		west = west || c.pos == protocol.BlockPos{-6, 64, -1}
		east = east || c.pos == protocol.BlockPos{6, 64, 1}
	}
	if west || !east {
		t.Fatalf("6 blocks west clicked: %v (the server refuses it), 6 blocks east: %v (it takes that)", west, east)
	}
}

func TestAutoPlacerHollowWallsSkipsInterior(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, blocks)
	w.Inventory[0] = blockItem(10, 64)
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	ap.blocksPerTick.Value = 32
	m := NewManager(ctx, w, "", []Module{ap})

	// 3×1×3 box at X=2..4, Y=64, Z=0..2 -> 8 perimeter blocks, interior (3,64,1) must be skipped!
	_, _ = m.Command(".place pos1 2 64 0")
	_, _ = m.Command(".place pos2 4 64 2")
	_, _ = m.Command(".place start hollow")

	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 1, 0))
	posList, _ := placedPositions(ctx.toServer)
	if len(posList) != 8 {
		t.Fatalf("hollow 3×1×3 placed %d blocks, want 8 (perimeter only): %v", len(posList), posList)
	}
	for _, p := range posList {
		if p == (protocol.BlockPos{3, 64, 1}) {
			t.Fatal("hollow mode placed in interior cell (3,64,1)")
		}
	}
}

func TestAutoPlacerSideSweepAndFloorBrushAndNoAirPlace(t *testing.T) {
	// 1. Side sweep places nearest X slice first.
	blocks := map[protocol.BlockPos]string{}
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, blocks)
	w.Inventory[0] = blockItem(10, 64)
	w.Self.HeldSlot = 0
	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	ap.blocksPerTick.Value = 1
	m := NewManager(ctx, w, "", []Module{ap})

	_, _ = m.Command(".place pos1 2 64 0")
	_, _ = m.Command(".place pos2 5 65 0")
	_, _ = m.Command(".place start side")
	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 1, 0))
	posList, _ := placedPositions(ctx.toServer)
	if len(posList) != 1 || posList[0] != (protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("side mode first placement = %v, want (2,64,0)", posList)
	}

	// 2. Floor brush places 3×3 at feet.Y-1 without needing a box.
	_, _ = m.Command(".place clear")
	ap.blocksPerTick.Value = 16
	_, _ = m.Command(".place start brush")
	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 2, 0))
	posList, _ = placedPositions(ctx.toServer)
	if len(posList) != 9 {
		t.Fatalf("brush radius=1 placed %d blocks, want 9", len(posList))
	}
	for _, p := range posList {
		if p[1] != 63 {
			t.Fatalf("brush placed at Y=%d, want 63 (under feet)", p[1])
		}
	}

	// 3. airPlace=false refuses floating blocks with no solid neighbor.
	ap.airPlace.Value = false
	ap.places.reset()
	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 3, 0))
	posList, _ = placedPositions(ctx.toServer)
	if len(posList) != 0 {
		t.Fatalf("airPlace=false placed %d floating blocks with no support", len(posList))
	}
}

func TestAutoPlacerBlockCommandWarnsAboutAnUnknownName(t *testing.T) {
	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	m := NewManager(ctx, placerTestWorld(protocol.BlockPos{0, 64, 0}, nil), "", []Module{ap})
	for _, tc := range []struct {
		line, reply string
		warns       bool
	}{
		{".place block stone_bricks", "minecraft:stone_bricks", false},
		{".place block stone_briks", "minecraft:stone_briks", true},
		{".place block held", "held block", false},
	} {
		ctx.said = nil
		if _, err := m.Command(tc.line); err != nil {
			t.Fatal(err)
		}
		if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], tc.reply) || strings.Contains(ctx.said[0], "no block has that name") != tc.warns {
			t.Errorf("%s replied %q", tc.line, ctx.said)
		}
	}
}

func TestAutoPlacerStackRolloverAndAutoFinish(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, blocks)
	w.Inventory[0] = blockItem(10, 2) // 2 stone_bricks in slot 0
	w.Inventory[1] = blockItem(10, 5) // 5 more stone_bricks in slot 1
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	ap := NewAutoPlacer()
	m := NewManager(ctx, w, "", []Module{ap})

	_, _ = m.Command(".place pos1 2 64 0")
	_, _ = m.Command(".place pos2 4 64 0") // 3 blocks total -> needs rollover from slot 0 to slot 1
	_, _ = m.Command(".place start nearest")

	// Tick 1: places 2 from slot 0 and immediately pre-equips slot 1.
	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 1, 0))
	pos1, _ := placedPositions(ctx.toServer)
	if len(pos1) != 2 {
		t.Fatalf("tick 1 placed %d, want 2", len(pos1))
	}
	if w.Self.HeldSlot != 1 {
		t.Fatalf("after emptying slot 0, HeldSlot = %d, want 1", w.Self.HeldSlot)
	}
	// Simulate server confirming those 2 blocks.
	for _, p := range pos1 {
		blocks[p] = "minecraft:stone_bricks"
		m.HandleServer(&packet.UpdateBlock{Position: p})
	}
	w.Inventory[0] = protocol.ItemInstance{}
	m.HandleServer(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: 0})

	// Tick 2: swapSettle tick. Tick 3: places 3rd block from slot 1.
	m.HandleClient(authInput(w.Self.Pos, 2, 0))
	ctx.toServer = nil
	m.HandleClient(authInput(w.Self.Pos, 3, 0))
	pos3, _ := placedPositions(ctx.toServer)
	if len(pos3) != 1 {
		t.Fatalf("tick 3 placed %d, want 1", len(pos3))
	}
	// Mark all 3 target box cells solid and confirm via UpdateBlock.
	for x := int32(2); x <= 4; x++ {
		p := protocol.BlockPos{x, 64, 0}
		blocks[p] = "minecraft:stone_bricks"
		m.HandleServer(&packet.UpdateBlock{Position: p})
	}

	// After 10 idle ticks with 0 empty cells left, AutoPlacer auto-finishes.
	for tick := uint64(4); tick <= 16 && ap.Enabled(); tick++ {
		m.HandleClient(authInput(w.Self.Pos, tick, 0))
	}
	if ap.Enabled() {
		t.Fatal("Auto Place should auto-disable once box is completely filled")
	}
}

func TestAutoPlacerRestockRollbackAndConfirm(t *testing.T) {
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, nil)
	openTestUserInventory(w)
	bricks := blockItem(10, 32)
	bricks.StackNetworkID = 77
	w.Inventory[20] = bricks
	ctx := &fakeCtx{}
	ap := NewAutoPlacer()

	if !ap.restockFromMain(ctx, w, "minecraft:stone_bricks") {
		t.Fatal("restock not sent")
	}
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("want 1 stack request, got %d", len(reqs))
	}
	id := reqs[0].Requests[0].RequestID
	if w.Inventory[0].StackNetworkID != 77 || w.Inventory[20].Stack.Count != 0 {
		t.Fatalf("move not applied locally: hotbar=%+v main=%+v", w.Inventory[0], w.Inventory[20])
	}

	// Rejected: both slots go back and are resent; the client's own response in the same packet is kept.
	ctx.toClient = nil
	out, drop := serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: -3}, {RequestID: id, Status: protocol.ItemStackResponseStatusError},
	}})
	if kept := out.(*packet.ItemStackResponse).Responses; drop || len(kept) != 1 || kept[0].RequestID != -3 {
		t.Fatalf("want only the client's response kept, got drop=%v %+v", drop, out)
	}
	if w.Inventory[20].StackNetworkID != 77 || w.Inventory[0].Stack.Count != 0 {
		t.Fatalf("rollback failed: hotbar=%+v main=%+v", w.Inventory[0], w.Inventory[20])
	}
	if n := len(sentTo[*packet.InventorySlot](ctx.toClient)); n != 2 {
		t.Fatalf("client not resynced: %d slot packets", n)
	}
	if ap.restockCD == 0 || len(ap.restockPend) != 0 {
		t.Fatalf("after rejection want cooldown and nothing pending, got cd=%d pending=%d", ap.restockCD, len(ap.restockPend))
	}

	// Accepted: the response is swallowed and the server's stack ID is applied.
	ap.restockCD = 0
	ctx.toServer = nil
	if !ap.restockFromMain(ctx, w, "minecraft:stone_bricks") {
		t.Fatal("second restock not sent")
	}
	id = sentTo[*packet.ItemStackRequest](ctx.toServer)[0].Requests[0].RequestID
	out, drop = serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: id,
		Status:    protocol.ItemStackResponseStatusOK,
		ContainerInfo: []protocol.StackResponseContainerInfo{{
			Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
			SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: 0, Count: 32, StackNetworkID: 90}},
		}},
	}}})
	if !drop || out != nil {
		t.Fatalf("our OK response must be dropped, got drop=%v %+v", drop, out)
	}
	if w.Inventory[0].StackNetworkID != 90 || w.Inventory[0].Stack.Count != 32 || len(ap.restockPend) != 0 {
		t.Fatalf("confirm not applied: hotbar=%+v pending=%d", w.Inventory[0], len(ap.restockPend))
	}
}
