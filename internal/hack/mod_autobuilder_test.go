package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderWorldGrid struct {
	blocks map[mcstructure.Pos]uint32
	wet    map[mcstructure.Pos]bool // waterlogged
}

func newBuilderWorldGrid() *builderWorldGrid {
	return &builderWorldGrid{blocks: map[mcstructure.Pos]uint32{}, wet: map[mcstructure.Pos]bool{}}
}

func (g *builderWorldGrid) set(x, y, z int32, name string, states map[string]any) uint32 {
	h, at := mcstructure.HashBlockState(name, states), mcstructure.Pos{X: x, Y: y, Z: z}
	g.wet[at] = xray.HoldsWater(name) && (g.wet[at] || mcstructure.FluidSource(g.blocks[at]) == "water") // measured on BDS 1.26.70
	g.blocks[at] = h
	return h
}

func (g *builderWorldGrid) attach(w *World) {
	airHash := mcstructure.HashBlockState("minecraft:air", nil)
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if id, ok := g.blocks[mcstructure.Pos{X: x, Y: y, Z: z}]; ok {
			return id, true
		}
		return airHash, true
	}
	w.WaterloggedAt = func(x, y, z int32) bool { return g.wet[mcstructure.Pos{X: x, Y: y, Z: z}] }
}

func writeTestStructureFile(t *testing.T, dir, filename string, sx, sy, sz int32, palette []map[string]any, voxels map[[3]int32]int32) string {
	t.Helper()
	vol := int(sx * sy * sz)
	indices := make([]int32, vol)
	for i := range indices {
		indices[i] = -1
	}
	for pos, pIdx := range voxels {
		idx := (pos[0]*sy+pos[1])*sz + pos[2]
		indices[idx] = pIdx
	}
	doc := map[string]any{
		"format_version":         int32(1),
		"size":                   []int32{sx, sy, sz},
		"structure_world_origin": []int32{0, 0, 0},
		"structure": map[string]any{
			"block_indices": [][]int32{indices, make([]int32, vol)},
			"palette": map[string]any{
				"default": map[string]any{
					"block_palette": palette,
				},
			},
		},
	}
	raw, err := nbt.MarshalEncoding(doc, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("MarshalEncoding: %v", err)
	}
	full := filepath.Join(dir, filename)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

func builderTestWorld() (*World, *builderWorldGrid) {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		PlayerGameMode:  packet.GameTypeSurvival,
		Items: []protocol.ItemEntry{
			{Name: "minecraft:cobblestone", RuntimeID: 10},
			{Name: "minecraft:oak_planks", RuntimeID: 11},
			{Name: "minecraft:brick_block", RuntimeID: 12},
			{Name: "minecraft:oak_stairs", RuntimeID: 13},
			{Name: "minecraft:oak_slab", RuntimeID: 14},
			{Name: "minecraft:torch", RuntimeID: 15},
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 16},
			{Name: "minecraft:cooked_beef", RuntimeID: 17},
			{Name: "minecraft:totem_of_undying", RuntimeID: 18},
		},
	})
	grid := newBuilderWorldGrid()
	grid.attach(w)
	return w, grid
}

func TestAutoBuilderSurvivalOnlyEnforcement(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "wall.mcstructure", 1, 1, 1,
		[]map[string]any{{"name": "minecraft:cobblestone", "version": int32(1)}},
		map[[3]int32]int32{{0, 0, 0}: 0},
	)

	m := NewAutoBuilder()
	mgr := NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_, _ = mgr.Command(".build load wall")

	// Creative mode must fail to enable build mode.
	w.Self.GameMode = packet.GameTypeCreative
	if err := m.OnEnable(ctx, w); err == nil {
		t.Fatal("expected OnEnable to refuse Creative mode")
	}

	// Adventure and Spectator also refused via .build start.
	for _, gm := range []int32{packet.GameTypeAdventure, packet.GameTypeSpectator} {
		w.Self.GameMode = gm
		ctx.said = nil
		_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
		if m.Enabled() || len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "survival mode only") {
			t.Fatalf("gamemode %d should be refused, enabled=%v said=%v", gm, m.Enabled(), ctx.said)
		}
	}

	// Default (5) and Survival (0) are allowed; switching to Creative mid-build pauses placement.
	w.Self.GameMode = packet.GameTypeDefault
	w.ObserveServer(&packet.SetDefaultGameType{GameType: packet.GameTypeCreative})
	if err := m.OnEnable(ctx, w); err == nil {
		t.Fatal("inheriting a Creative world must refuse construction")
	}
	w.ObserveServer(&packet.SetDefaultGameType{GameType: packet.GameTypeSurvival})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	if !m.Enabled() {
		t.Fatal("expected AutoBuild enabled in GameTypeDefault")
	}
	w.Self.GameMode = packet.GameTypeCreative
	m.OnServerPacket(ctx, w, &packet.SetPlayerGameType{GameType: packet.GameTypeCreative})
	w.Inventory[0] = item(10, 64)
	in := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in)
	if _, placed := in.ItemInteractionData.Value(); placed {
		t.Fatal("must not place blocks when switched to Creative")
	}
}

func TestAutoBuilderBottomUpPlacementAndCompletion(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	// 1x2x1 pillar at (2, 64, 0) and (2, 65, 0) using non-xray bricks!
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "pillar.mcstructure", 1, 2, 1,
		[]map[string]any{{"name": "minecraft:bricks", "version": int32(1)}},
		map[[3]int32]int32{
			{0, 0, 0}: 0,
			{0, 1, 0}: 0,
		},
	)
	// Solid ground beneath (2, 63, 0).
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[2] = item(12, 16) // bricks in hotbar slot 2
	w.Self.HeldSlot = 0

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "pillar"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	classicPlacement(m)

	// Tick 1: places layer 0 block (2,64,0) by clicking top of (2,63,0), borrowing slot 2.
	in1 := authInput(w.Self.Pos, 10)
	m.OnClientPacket(ctx, w, in1)
	tx1, ok := in1.ItemInteractionData.Value()
	if !ok {
		t.Fatal("expected placement on tick 1")
	}
	if tx1.BlockPosition != (protocol.BlockPos{2, 63, 0}) || tx1.BlockFace != 1 || tx1.HotBarSlot != 2 {
		t.Fatalf("unexpected tick 1 placement: %+v", tx1)
	}
	if !w.Self.SlotBorrowed() || w.Self.HeldSlot != 2 {
		t.Fatalf("expected slot 2 borrowed, held=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}

	// Only the intended server-observed block may confirm placement.
	placedAt := protocol.BlockPos{2, 64, 0}
	serverBrickRID := mcstructure.HashBlockState("minecraft:brick_block", nil)
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: placedAt, NewBlockRuntimeID: serverBrickRID, Layer: 1})
	m.OnServerPacket(ctx, w, &packet.UpdateSubChunkBlocks{Extra: []protocol.BlockChangeEntry{
		{BlockPos: placedAt, BlockRuntimeID: serverBrickRID},
	}})
	if m.placedCount != 0 || len(m.places.inFlight) != 1 {
		t.Fatal("secondary-layer changes confirmed a primary placement")
	}
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: placedAt, NewBlockRuntimeID: 0xDEAD1234})
	if m.placedCount != 0 {
		t.Fatal("unknown runtime ID counted as successful placement")
	}
	grid.blocks[mcstructure.Pos{X: 2, Y: 64, Z: 0}] = serverBrickRID
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{
		Position:          protocol.BlockPos{2, 64, 0},
		NewBlockRuntimeID: serverBrickRID,
	})
	echoInventory(ctx, w, m)

	// Tick 2: restores original slot 0 and places layer 1 block (2,65,0) against verified (2,64,0).
	in2 := authInput(w.Self.Pos, 11)
	m.OnClientPacket(ctx, w, in2)
	tx2, ok := in2.ItemInteractionData.Value()
	if !ok {
		t.Fatal("expected layer 1 placement on tick 2")
	}
	if tx2.BlockPosition != (protocol.BlockPos{2, 64, 0}) || tx2.BlockFace != 1 {
		t.Fatalf("unexpected tick 2 placement: %+v", tx2)
	}

	grid.blocks[mcstructure.Pos{X: 2, Y: 65, Z: 0}] = serverBrickRID
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{
		Position:          protocol.BlockPos{2, 65, 0},
		NewBlockRuntimeID: serverBrickRID,
	})
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}

	sounds := sentTo[*packet.PlaySound](ctx.toClient)
	if len(sounds) == 0 || sounds[0].SoundName != "note.pling" {
		t.Fatalf("expected completion note.pling sound, got %+v", sounds)
	}
	if w.Self.SlotBorrowed() || w.Self.HeldSlot != 0 {
		t.Fatalf("expected borrowed slot released & restored to 0, held=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
}

func TestAutoBuilderSelfCollisionNoAirPlaceAndSmartPlacement(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "smart.mcstructure", 3, 2, 1,
		[]map[string]any{
			{"name": "minecraft:cobblestone", "version": int32(1)},                                                                                     // 0: solid at player feet
			{"name": "minecraft:torch", "version": int32(1), "states": map[string]any{"torch_facing_direction": "top"}},                                // 1: non-solid at player feet
			{"name": "minecraft:oak_stairs", "version": int32(1), "states": map[string]any{"weirdo_direction": int32(3), "upside_down_bit": uint8(1)}}, // 2: upside-down stairs
			{"name": "minecraft:oak_slab", "version": int32(1), "states": map[string]any{"top_slot_bit": uint8(1)}},                                    // 3: top slab
		},
		map[[3]int32]int32{
			{0, 0, 0}: 0, // at (0,64,0) -> inside player feet (0.5, 64, 0.5)!
			{1, 1, 0}: 2, // at (1,65,0) -> floating initially (no solid neighbor)
			{2, 0, 0}: 3, // at (2,64,0) -> top slab next to a chest at (3,64,0)
		},
	)
	grid.set(0, 63, 0, "minecraft:stone", nil)
	grid.set(3, 64, 0, "minecraft:chest", nil) // interactive support for top slab!

	w.Inventory[0] = item(10, 64) // cobble
	w.Inventory[1] = item(13, 64) // stairs
	w.Inventory[2] = item(14, 64) // slab

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "smart"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "0", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	classicPlacement(m)

	// Tick 1: (0,64,0) is skipped (player stands there), (1,65,0) is skipped (floating/no support),
	// so it places top slab (2,64,0) against chest (3,64,0) WITH InputFlagSneaking and clicked.Y=0.85!
	pose1, in1 := poseThenPlace(t, ctx, w, m, 1, packet.InputFlagUp)
	tx1, ok := in1.ItemInteractionData.Value()
	if !ok {
		t.Fatal("expected top slab placement against chest")
	}
	if tx1.BlockPosition != (protocol.BlockPos{3, 64, 0}) || tx1.BlockFace != 4 || tx1.ClickedPosition.Y() != 0.85 {
		t.Fatalf("unexpected top slab tx: %+v", tx1)
	}
	if !in1.InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("expected InputFlagSneaking when clicking interactive chest support")
	}
	if !pose1.InputData.Load(packet.InputFlagStartSneaking) || in1.InputData.Load(packet.InputFlagStartSneaking) {
		t.Fatal("the crouch must start once, on the input before the click, or the server opens the chest")
	}

	// Now add ceiling support at (1,66,0) for upside-down stairs at (1,65,0) -> silent yaw 180!
	grid.set(1, 66, 0, "minecraft:stone", nil)
	grid.set(2, 64, 0, "minecraft:oak_slab", map[string]any{"minecraft:vertical_half": "top"})
	echoInventory(ctx, w, m)
	pose2, in2 := poseThenPlace(t, ctx, w, m, 3)
	tx2, ok := in2.ItemInteractionData.Value()
	if !ok {
		t.Fatal("expected stairs placement")
	}
	if !pose2.InputData.Load(packet.InputFlagStopSneaking) || pose2.InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("the player stays crouched after the chest is done with")
	}
	if tx2.BlockPosition != (protocol.BlockPos{1, 66, 0}) || tx2.BlockFace != 0 || in2.Yaw != 180 {
		t.Fatalf("unexpected stairs placement: tx=%+v yaw=%v", tx2, in2.Yaw)
	}
	wrongStairs := grid.set(1, 65, 0, "minecraft:oak_stairs", map[string]any{"weirdo_direction": int32(1), "upside_down_bit": true, "minecraft:corner": "none"})
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{1, 65, 0}, NewBlockRuntimeID: wrongStairs})
	if got := m.computeStats(w, w.Self.Pos).wrong; got != 1 {
		t.Fatalf("wrong stair orientation counted as correct: %d conflicts", got)
	}
	grid.set(1, 65, 0, "minecraft:oak_stairs", map[string]any{"weirdo_direction": int32(3), "upside_down_bit": true, "minecraft:corner": "none"})

	// Move player away from (0,64,0) -> cobble at (0,64,0) becomes placeable!
	echoInventory(ctx, w, m)
	w.Self.Pos = mgl32.Vec3{-2.5, 64 + EyeHeight, 0.5}
	in3 := authInput(w.Self.Pos, 5)
	m.OnClientPacket(ctx, w, in3)
	tx3, ok := in3.ItemInteractionData.Value()
	if !ok || tx3.BlockPosition != (protocol.BlockPos{0, 63, 0}) {
		t.Fatalf("expected cobble at (0,64,0) once player moved, got ok=%v %+v", ok, tx3)
	}
}

func TestAutoBuilderAutoPullAndRollbackAndToolProtection(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "pull.mcstructure", 1, 1, 1,
		[]map[string]any{{"name": "minecraft:cobblestone", "version": int32(1)}},
		map[[3]int32]int32{{0, 0, 0}: 0},
	)
	grid.set(2, 63, 0, "minecraft:stone", nil)

	// Fill hotbar 0..8 with protected tools/food/totem, leaving ONLY slot 8 as disposable dirt/planks,
	// or test all-protected refusal vs empty slot pull.
	for i := 0; i < 8; i++ {
		w.Inventory[i] = item(16, 1) // diamond_pickaxe
	}
	w.Inventory[8] = item(18, 1)   // totem_of_undying -> ALL 9 hotbar slots protected!
	w.Inventory[12] = item(10, 32) // cobblestone in main inv

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "pull"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})

	// With all 9 slots protected, auto-pull must refuse to overwrite tools/totem.
	m.OnClientPacket(ctx, w, authInput(w.Self.Pos, 1))
	if len(sentTo[*packet.Interact](ctx.toServer)) != 0 || len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 0 {
		t.Fatal("must not overwrite protected hotbar tools/totems")
	}

	// Replace slot 8 with non-protected planks -> auto-pull swaps slot 12 -> slot 8 via InvScreen.
	w.Inventory[8] = item(11, 4) // oak_planks
	m.OnClientPacket(ctx, w, authInput(w.Self.Pos, 2))
	// Complete the server ContainerOpen handshake so InvScreen flushes ItemStackRequest.
	m.OnServerPacket(ctx, w, &packet.ContainerOpen{WindowID: 1, ContainerType: 0xff})
	w.Inv.ObserveServer(ctx, &packet.ContainerOpen{WindowID: 1, ContainerType: 0xff})

	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || len(reqs[0].Requests) != 1 {
		t.Fatalf("expected 1 ItemStackRequest, got %+v", reqs)
	}
	if _, isSwap := reqs[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction); !isSwap {
		t.Fatalf("expected SwapStackRequestAction, got %T", reqs[0].Requests[0].Actions[0])
	}
	if w.ItemName(w.Inventory[8]) != "minecraft:oak_planks" {
		t.Fatalf("unacknowledged swap changed inventory to %q", w.ItemName(w.Inventory[8]))
	}
	blocked := authInput(w.Self.Pos, 30)
	m.OnClientPacket(ctx, w, blocked)
	if _, placed := blocked.ItemInteractionData.Value(); placed {
		t.Fatal("attempted placement with an unacknowledged stack")
	}

	// Simulate server rejecting the ItemStackRequest -> rollback restores planks to slot 8 & cobble to slot 12!
	reqID := reqs[0].Requests[0].RequestID
	_, drop := serverInv(ctx, w, &packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{{RequestID: reqID, Status: protocol.ItemStackResponseStatusError}},
	})
	if !drop {
		t.Fatal("expected AutoBuild ItemStackResponse to be consumed")
	}
	if w.ItemName(w.Inventory[8]) != "minecraft:oak_planks" || w.ItemName(w.Inventory[12]) != "minecraft:cobblestone" {
		t.Fatalf("rollback failed: slot8=%q slot12=%q", w.ItemName(w.Inventory[8]), w.ItemName(w.Inventory[12]))
	}
}

func TestAutoBuilderCooperationBackoffAndDoubleSlab(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "dbl.mcstructure", 1, 1, 1,
		[]map[string]any{{"name": "minecraft:oak_double_slab", "version": int32(1)}},
		map[[3]int32]int32{{0, 0, 0}: 0},
	)
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[1] = item(14, 16) // oak_slab

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "dbl"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	classicPlacement(m)

	// Cooperates with AutoEat / slot borrow.
	w.Self.setSlotBorrow(slotBorrowAutoEat, true)
	inBlocked := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, inBlocked)
	if _, placed := inBlocked.ItemInteractionData.Value(); placed {
		t.Fatal("must defer while AutoEat borrows slot")
	}
	w.Self.setSlotBorrow(slotBorrowAutoEat, false)

	// Step 1: place first slab on (2,63,0).
	in1 := authInput(w.Self.Pos, 2)
	m.OnClientPacket(ctx, w, in1)
	if _, placed := in1.ItemInteractionData.Value(); !placed {
		t.Fatal("expected first slab placement")
	}

	// Timeout test: if unconfirmed for >12 ticks, moves to backoff without spamming every tick.
	w.Self.Tick = 20
	_ = m.OnTick(ctx, w)
	if len(m.places.inFlight) != 0 || m.places.skipUntil[mcstructure.Pos{X: 2, Y: 64, Z: 0}] != 20+builderBackoffTicks {
		t.Fatalf("expected timeout backoff, inFlight=%v backoff=%v", m.places.inFlight, m.places.skipUntil)
	}
	inRetryBlocked := authInput(w.Self.Pos, 21)
	m.OnClientPacket(ctx, w, inRetryBlocked)
	if _, placed := inRetryBlocked.ItemInteractionData.Value(); placed {
		t.Fatal("must not retry during backoff window")
	}

	// Retry after backoff expires and confirm first slab -> 2nd click clicks (2,64,0) itself!
	w.Self.Tick = 50
	inFirst := authInput(w.Self.Pos, 50)
	m.OnClientPacket(ctx, w, inFirst)
	if _, placed := inFirst.ItemInteractionData.Value(); !placed {
		t.Fatal("expected retry after backoff")
	}
	slabRID := mcstructure.HashBlockState("minecraft:oak_slab", map[string]any{"minecraft:vertical_half": "bottom"})
	grid.blocks[mcstructure.Pos{X: 2, Y: 64, Z: 0}] = slabRID
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{2, 64, 0}, NewBlockRuntimeID: slabRID})
	echoInventory(ctx, w, m)

	inSecond := authInput(w.Self.Pos, 51)
	m.OnClientPacket(ctx, w, inSecond)
	tx2, placed := inSecond.ItemInteractionData.Value()
	if !placed || tx2.BlockPosition != (protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected 2nd double-slab click on (2,64,0) itself, got placed=%v %+v", placed, tx2)
	}

	// Manual hotbar switch releases slot borrow cleanly.
	m.OnClientPacket(ctx, w, &packet.MobEquipment{
		EntityRuntimeID: w.Self.RuntimeID,
		WindowID:        protocol.WindowIDInventory,
		HotBarSlot:      4,
	})
	if w.Self.SlotBorrowed() {
		t.Fatal("expected manual MobEquipment to clear slotBorrowAutoBuild")
	}
}

func TestAutoBuilderHologramColorsAndCleanupAndCommands(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "house.mcstructure", 3, 1, 1,
		[]map[string]any{
			{"name": "minecraft:cobblestone", "version": int32(1)},
			{"name": "minecraft:bricks", "version": int32(1)},
			{"name": "minecraft:oak_planks", "version": int32(1)},
		},
		map[[3]int32]int32{
			{0, 0, 0}: 0, // cobble (we HAVE in inv -> cyan)
			{1, 0, 0}: 1, // bricks (MISSING from inv -> amber)
			{2, 0, 0}: 2, // planks (WRONG block at pos -> red)
		},
	)
	grid.set(4, 64, 0, "minecraft:stone", nil) // wrong block at (4,64,0)
	w.Inventory[0] = item(10, 64)              // cobble

	ci := NewChestIndex()
	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m, ci})

	// Seed ChestIndex with bricks at (15, 64, -5).
	ci.mu.Lock()
	ci.entries["0:15:64:-5"] = &indexedContainer{
		Dimension: 0, X: 15, Y: 64, Z: -5,
		Items: map[string]int{"minecraft:brick_block": 128},
	}
	ci.mu.Unlock()

	// .build list & load & transform commands.
	_ = m.HandleCommand(ctx, w, ".build", []string{"list"})
	if !strings.Contains(strings.Join(ctx.said, "\n"), "house.mcstructure") {
		t.Fatalf("expected .build list to show house.mcstructure, got %v", ctx.said)
	}
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "house", "here"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"move", "0", "0", "0"})

	// .build missing includes ChestIndex hint!
	ctx.said = nil
	_ = m.HandleCommand(ctx, w, ".build", []string{"missing"})
	joined := strings.Join(ctx.said, "\n")
	if !strings.Contains(joined, "brick_block") || !strings.Contains(joined, "chest at 15 64 -5 x128") {
		t.Fatalf("expected missing materials with ChestIndex hint, got %q", joined)
	}

	// .build preview emits cyan/amber/red/lime PrimitiveShapes and actionbar HUD.
	_ = m.HandleCommand(ctx, w, ".build", []string{"preview"})
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	pks := sentTo[*packet.PrimitiveShapes](ctx.toClient)
	if len(pks) == 0 {
		t.Fatal("expected PrimitiveShapes hologram packets in preview mode")
	}
	sawColor := map[[3]uint8]bool{}
	for _, pk := range pks {
		for _, sh := range pk.Shapes {
			if c, ok := sh.Colour.Value(); ok {
				sawColor[[3]uint8{c.R, c.G, c.B}] = true
			}
		}
	}
	stoneReady := builderMaterialColor("minecraft:cobblestone", true)
	bricksMiss := builderMaterialColor("minecraft:bricks", false)
	for name, col := range map[string][3]uint8{
		"stone(ready)": {stoneReady.R, stoneReady.G, stoneReady.B},
		"bricks(miss)": {bricksMiss.R, bricksMiss.G, bricksMiss.B},
		"red(wrong)":   {builderColorWrong.R, builderColorWrong.G, builderColorWrong.B},
		"lime(origin)": {builderColorOrigin.R, builderColorOrigin.G, builderColorOrigin.B},
		"mint(bounds)": {builderColorBounds.R, builderColorBounds.G, builderColorBounds.B},
	} {
		if !sawColor[col] {
			t.Errorf("missing %s color %v in hologram shapes: %+v", name, col, sawColor)
		}
	}

	// VitalsHUD priority: when HP <= 8, AutoBuilder clears/defers actionbar.
	w.Self.Health = 6
	ctx.toClient = nil
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 0 || w.ActionbarBusy(ActionbarHUD) {
		t.Fatalf("AutoBuild kept the line at low health, or sent %+v", titles)
	}

	// Rotate, mirror, layer, status, stop, clear, OnDisable cleanup.
	_ = m.HandleCommand(ctx, w, ".build", []string{"rotate", "cw"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"mirror", "x"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"layer", "0"})
	ctx.said = nil
	_ = m.HandleCommand(ctx, w, ".build", []string{"status"})
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "turned 90°") || !strings.Contains(ctx.said[0], "mirrored x") {
		t.Fatalf("unexpected status: %v", ctx.said)
	}

	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	remPks := sentTo[*packet.PrimitiveShapes](ctx.toClient)
	if len(remPks) == 0 {
		t.Fatal("expected removal PrimitiveShapes on OnDisable")
	}
	for _, pk := range remPks {
		for _, sh := range pk.Shapes {
			if _, isLast := sh.ExtraShapeData.(*protocol.LastShape); !isLast {
				t.Fatalf("expected LastShape removal on OnDisable, got %T", sh.ExtraShapeData)
			}
		}
	}

	_ = m.HandleCommand(ctx, w, ".build", []string{"clear"})
	if m.blueprint != nil || m.Enabled() {
		t.Fatal("expected clear to unload blueprint and disable AutoBuild")
	}
}

func TestAutoBuilderGuidedSpecificBlocksFilterAndAutoSelect(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "guided.mcstructure", 3, 1, 2,
		[]map[string]any{
			{"name": "minecraft:cobblestone", "version": int32(1)},
			{"name": "minecraft:oak_stairs", "version": int32(1), "states": map[string]any{"weirdo_direction": int32(3), "upside_down_bit": uint8(1)}},
			{"name": "minecraft:bricks", "version": int32(1)},
		},
		map[[3]int32]int32{
			{0, 0, 0}: 0, // (2,64,0) cobblestone
			{1, 0, 1}: 1, // (3,64,1) oak_stairs (N, top) - unobstructed line of sight from (0.5, 65.62, 0.5)
			{2, 0, 0}: 2, // (4,64,0) bricks
		},
	)
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(3, 63, 1, "minecraft:stone", nil)
	grid.set(4, 63, 0, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 16) // cobblestone
	w.Inventory[3] = item(13, 16) // oak_stairs
	w.Self.HeldSlot = 0

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "guided"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"labels", "on"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"autoselect", "on"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"preview"})

	// Aim directly from eye (0.5, 65.62, 0.5) toward center of (3, 64, 1) = (3.5, 64.5, 1.5).
	yaw, pitch := w.LookAt(mgl32.Vec3{3.5, 64.5, 1.5})
	w.Self.Yaw, w.Self.Pitch = yaw, pitch
	in := authInput(w.Self.Pos, 1)
	in.Yaw, in.Pitch = yaw, pitch
	m.OnClientPacket(ctx, w, in)
	if w.Self.HeldSlot != 3 || w.Self.SlotBorrowed() {
		t.Fatalf("expected manual autoselect to switch to oak_stairs slot 3 without borrowing, held=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}

	// Tick emits TextShape labels with block names/states AND actionbar HUD naming the looked-at block.
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	var labelTexts []string
	for _, pk := range sentTo[*packet.PrimitiveShapes](ctx.toClient) {
		for _, sh := range pk.Shapes {
			if txt, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && (sh.NetworkID&^builderIDMask) == builderLabelNS {
				labelTexts = append(labelTexts, txt.Text)
			}
		}
	}
	joinedLabels := strings.Join(labelTexts, " | ")
	if !strings.Contains(joinedLabels, "oak_stairs (N, top)") || !strings.Contains(joinedLabels, "cobblestone") {
		t.Fatalf("expected specific block labels in hologram, got %q", joinedLabels)
	}
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) == 0 || !strings.Contains(titles[len(titles)-1].Text, "Place: oak_stairs (N, top) [Slot 4]") {
		t.Fatalf("expected actionbar HUD to show looked-at block and slot, got %+v", titles)
	}

	// Filter to held block (slot 3 = oak_stairs): removes cobblestone & bricks boxes, keeps oak_stairs + origin.
	ctx.toClient = nil
	_ = m.HandleCommand(ctx, w, ".build", []string{"filter", "held"})
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	remCount := 0
	for _, pk := range sentTo[*packet.PrimitiveShapes](ctx.toClient) {
		for _, sh := range pk.Shapes {
			if _, isLast := sh.ExtraShapeData.(*protocol.LastShape); isLast {
				remCount++
			}
		}
	}
	_, keptOak := m.activeShapes[builderPackID(builderBoxNS, w.Self.Dimension, 3, 64, 1)]
	_, keptCobble := m.activeShapes[builderPackID(builderBoxNS, w.Self.Dimension, 2, 64, 0)]
	if remCount == 0 || !keptOak || keptCobble {
		t.Fatalf("expected held filter to prune non-matching cells and keep oak_stairs, remCount=%d keptOak=%v keptCobble=%v", remCount, keptOak, keptCobble)
	}

	// Filtering also scopes semi-auto placement: filter=oak_stairs ignores cobblestone and places only oak_stairs.
	grid.set(3, 64, 2, "minecraft:stone", nil) // side wall support for upside-down stairs (north face visible from z=0.5)
	_ = m.HandleCommand(ctx, w, ".build", []string{"filter", "oak_stairs"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	_, inPlace := poseThenPlace(t, ctx, w, m, 2)
	tx, placed := inPlace.ItemInteractionData.Value()
	if !placed || tx.BlockPosition != (protocol.BlockPos{3, 64, 2}) {
		t.Fatalf("expected filter=oak_stairs to place only at (3,64,1) via wall (3,64,2), got placed=%v %+v", placed, tx)
	}
}

func TestAutoBuilderRealmSafeTimingAndSemiAirborne(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "realmsafe.mcstructure", 2, 1, 1,
		[]map[string]any{{"name": "minecraft:bricks", "version": int32(1)}},
		map[[3]int32]int32{{0, 0, 0}: 0, {1, 0, 0}: 0},
	)
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(3, 63, 0, "minecraft:stone", nil)
	w.Inventory[2] = item(12, 16) // bricks in slot 2
	w.Self.HeldSlot = 0

	m := NewAutoBuilder()
	m.SetRealmTarget(true)
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "realmsafe"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	classicPlacement(m)

	// Semi mode allows placing even while jumping/bridging (!OnGround).
	w.Self.OnGround = false

	// Tick 1: RealmSafe borrows slot 2 via MobEquipment and waits 1 tick to settle before clicking.
	in1 := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in1)
	if _, placed := in1.ItemInteractionData.Value(); placed {
		t.Fatal("RealmSafe must not click on the same tick as MobEquipment hotbar swap")
	}
	if w.Self.HeldSlot != 2 || !w.Self.SlotBorrowed() {
		t.Fatalf("expected slot 2 borrowed during settle, held=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}

	// Tick 2: settle tick finishes without flipping back to slot 0.
	in2 := authInput(w.Self.Pos, 2)
	m.OnClientPacket(ctx, w, in2)
	if _, placed := in2.ItemInteractionData.Value(); placed || w.Self.HeldSlot != 2 {
		t.Fatalf("expected settle tick to hold slot 2 without clicking yet, held=%d placed=%v", w.Self.HeldSlot, placed)
	}

	// Tick 3: places (2,64,0) using slot 2 and sends Animate arm swing.
	ctx.toServer = nil
	in3 := authInput(w.Self.Pos, 3)
	m.OnClientPacket(ctx, w, in3)
	tx3, placed := in3.ItemInteractionData.Value()
	if !placed || tx3.HotBarSlot != 2 || tx3.BlockPosition != (protocol.BlockPos{2, 63, 0}) {
		t.Fatalf("expected placement on tick 3 after settle, got placed=%v %+v", placed, tx3)
	}
	if swings := sentTo[*packet.Animate](ctx.toServer); len(swings) == 0 || swings[0].ActionType != packet.AnimateActionSwingArm {
		t.Fatalf("expected AnimateActionSwingArm on RealmSafe placement, got %+v", swings)
	}

	// Extended Realm timeout: at tick 20 (< 3 + 30), inFlight stays active; at tick 35 (>= 3 + 30), expires.
	w.Self.Tick = 20
	_ = m.OnTick(ctx, w)
	if len(m.places.inFlight) != 1 {
		t.Fatalf("expected RealmSafe inFlight to survive 17 ticks, got %v", m.places.inFlight)
	}
	w.Self.Tick = 35
	_ = m.OnTick(ctx, w)
	if len(m.places.inFlight) != 0 || m.places.skipUntil[mcstructure.Pos{X: 2, Y: 64, Z: 0}] == 0 {
		t.Fatalf("expected RealmSafe inFlight to expire after 30 ticks, inFlight=%v backoff=%v", m.places.inFlight, m.places.skipUntil)
	}
}

func TestAutoBuilderAnyCircumstanceRepairScaffoldWaterAndLayers(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}

	// 1. Repair breaks building blocks not in veinminer's ore table (e.g. stone_bricks) even without a pickaxe.
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.Mode, config.Replace, config.AllowNight = "semi", true, true
	classicConfig(&config)
	b := fixtureManagedBuilder(w, config)
	b.structure = &mcstructure.Structure{Size: [3]int32{1, 2, 1}, Blocks: []mcstructure.Block{
		{Y: 0, Name: "minecraft:bricks", ItemName: "minecraft:bricks"},
		{Y: 1, Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"},
	}}
	b.blueprint = b.structure.Transform("repair", config.Anchor, 0, "none")
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(2, 64, 0, "minecraft:stone_bricks", nil) // conflict not in blockHardness!
	w.Inventory[0] = item(10, 16)                     // only cobblestone in hotbar (no pickaxe)
	inBreak := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, inBreak)
	if actions, ok := inBreak.BlockActions.Value(); !ok || len(actions) == 0 || actions[0].Action != protocol.PlayerActionStartBreak {
		t.Fatalf("expected Replace to break stone_bricks conflict without requiring ore hardness entry or pickaxe, got %+v", actions)
	}
	b.stopExcavation(w)

	// 2. syncAutoLayer skips layer 0 when bricks are missing and advances to layer 1 where cobblestone is ready.
	delete(grid.blocks, mcstructure.Pos{X: 2, Y: 64, Z: 0})
	b.syncAutoLayer(w)
	if b.activeLayer != 1 {
		t.Fatalf("expected syncAutoLayer to advance to layer 1 with available cobblestone, got layer %d", b.activeLayer)
	}

	// 3. Semi mode builds while standing ankle-deep in shallow water, but stops if head is underwater (drowning).
	grid.set(0, 64, 0, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
	if reason := b.builderDanger(w, w.Self.Pos); reason != "" {
		t.Fatalf("semi mode should permit shallow water at feet, got %q", reason)
	}
	grid.set(0, 65, 0, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
	if reason := b.builderDanger(w, w.Self.Pos); reason == "" {
		t.Fatal("drowning (head underwater) must still pause builder")
	}
	delete(grid.blocks, mcstructure.Pos{X: 0, Y: 64, Z: 0})
	delete(grid.blocks, mcstructure.Pos{X: 0, Y: 65, Z: 0})

	// 4. Scaffolding works in semi mode and supports horizontal bridge/overhang placement.
	b.structure = &mcstructure.Structure{Size: [3]int32{1, 1, 1}, Blocks: []mcstructure.Block{
		{X: 0, Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"}, // (2,64,0) floating horizontally
	}}
	b.blueprint = b.structure.Transform("overhang", config.Anchor, 0, "none")
	b.job.Config.Scaffold = "minecraft:cobblestone"
	b.job.Config.MaxScaffold = 4
	b.job.Config.Replace = false
	b.repairing = false
	grid.set(3, 64, 1, "minecraft:stone", nil) // anchor wall at (3,64,1) with north face visible from z=0.5
	delete(grid.blocks, mcstructure.Pos{X: 2, Y: 63, Z: 0})
	inScaf := authInput(w.Self.Pos, 2)
	b.OnClientPacket(ctx, w, inScaf)
	if tx, ok := inScaf.ItemInteractionData.Value(); !ok || tx.BlockPosition != (protocol.BlockPos{3, 64, 1}) || len(b.job.Scaffolds) != 1 {
		t.Fatalf("expected horizontal scaffold at (3,64,0) off (3,64,1) in semi mode, got ok=%v tx=%+v scaffolds=%+v", ok, tx, b.job.Scaffolds)
	}
	clear(b.places.inFlight)
	b.job.Scaffolds = nil

	// 5. .build look reports targeted block + ChestIndex hint, and .build night / mode / replace work live.
	ci := NewChestIndex()
	NewManager(ctx, w, "", []Module{b, ci})
	ci.mu.Lock()
	ci.entries["0:10:64:10"] = &indexedContainer{Dimension: 0, X: 10, Y: 64, Z: 10, Items: map[string]int{"minecraft:cobblestone": 64}}
	ci.mu.Unlock()
	w.Inventory[0] = protocol.ItemInstance{} // empty hotbar so ChestIndex hint appears
	yaw, pitch := w.LookAt(mgl32.Vec3{3.5, 64.5, 0.5})
	w.Self.Yaw, w.Self.Pitch = yaw, pitch
	ctx.said = nil
	_ = b.HandleCommand(ctx, w, ".build", []string{"look"})
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "cobblestone") || !strings.Contains(ctx.said[0], "chest at 10 64 10") {
		t.Fatalf("expected .build look to report cobblestone and ChestIndex location, got %v", ctx.said)
	}
	_ = b.HandleCommand(ctx, w, ".build", []string{"replace", "on"})
	_ = b.HandleCommand(ctx, w, ".build", []string{"mode", "manual"})
	if !b.job.Config.Replace || b.job.Config.Mode != "manual" || b.repairing {
		t.Fatalf("expected live replace/mode chat updates, got config=%+v repairing=%v", b.job.Config, b.repairing)
	}
	_ = b.HandleCommand(ctx, w, ".build", []string{"mode", "semi"})
	b.activateJob(w)
	if !b.repairing {
		t.Fatal("expected activateJob (used by AutoResume) to restore b.repairing when Replace=true")
	}
}

func TestAutoBuilderAirPlaceFillsFloatingCellsOnlyWhenEnabled(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	cfgDir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(cfgDir, "structures"), "float.mcstructure", 1, 1, 2,
		[]map[string]any{
			{"name": "minecraft:cobblestone", "version": int32(1)},
			{"name": "minecraft:torch", "version": int32(1), "states": map[string]any{"torch_facing_direction": "top"}},
		},
		map[[3]int32]int32{{0, 0, 0}: 0, {0, 0, 1}: 1},
	)
	grid.set(0, 63, 0, "minecraft:stone", nil) // the player's floor; both cells float 2 blocks above it
	w.Inventory[0] = item(10, 64)              // cobblestone

	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(cfgDir, "hacks.json"), []Module{m})
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "float"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "66", "0"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"start"})
	_ = m.delay.Set("1")
	classicPlacement(m)

	in := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in)
	if tx, ok := in.ItemInteractionData.Value(); ok {
		t.Fatalf("placed a floating block with air place off: %+v", tx)
	}

	ctx.said = nil
	_ = m.HandleCommand(ctx, w, ".build", []string{"airplace", "on"})
	if !m.airPlace.Value || len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "air place §aON") {
		t.Fatalf(".build airplace on: value=%v said=%v", m.airPlace.Value, ctx.said)
	}
	in = authInput(w.Self.Pos, 2)
	m.OnClientPacket(ctx, w, in)
	tx, ok := in.ItemInteractionData.Value()
	if !ok || tx.ActionType != protocol.UseItemActionClickBlock || tx.BlockPosition != (protocol.BlockPos{2, 66, 0}) {
		t.Fatalf("air place should click the empty target cell (2,66,0), got ok=%v %+v", ok, tx)
	}
	// The clicked face must face the player.
	hit := mgl32.Vec3{2, 66, 0}.Add(tx.ClickedPosition)
	if n := builderFaceNormal[tx.BlockFace]; hit.Sub(w.Self.Pos).Dot(n) >= 0 {
		t.Fatalf("clicked face %d at %v faces away from the eye %v", tx.BlockFace, hit, w.Self.Pos)
	}

	// Once the cobblestone is there, the torch has real support only from below… it has none
	// (it floats too), so even with air place on it is never placed.
	grid.set(2, 66, 0, "minecraft:cobblestone", nil)
	w.Inventory[1] = item(19, 64)
	w.ItemNames[19] = "minecraft:torch"
	for tick := uint64(3); tick < 8; tick++ {
		in = authInput(w.Self.Pos, tick)
		m.OnClientPacket(ctx, w, in)
		if tx, ok := in.ItemInteractionData.Value(); ok && tx.BlockPosition == (protocol.BlockPos{2, 66, 1}) {
			t.Fatalf("air-placed a torch: %+v", tx)
		}
	}
}
