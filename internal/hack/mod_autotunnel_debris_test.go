package hack

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestCoveredDebrisTunnelFindsAndMinesBuriedDebris(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 12, 60, 71, -8, 8)
	target := protocol.BlockPos{2, 64, 1}
	blocks[target] = "minecraft:ancient_debris"
	// A small cave over the straight way (a sealed 1-block pocket would be safe to walk through).
	for _, c := range []protocol.BlockPos{{1, 66, 0}, {1, 67, 0}, {2, 67, 0}, {1, 67, -1}} {
		blocks[c] = "minecraft:air"
	}
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	if handled, err := m.Command(".autotunnel start debris east 4"); !handled || err != nil || !at.Enabled() {
		t.Fatalf("start covered mode: %v %v %v", handled, err, ctx.said)
	}
	broken, placed, _ := driveTunnel(m, w, blocks, 1, 650)
	if !slices.Contains(broken, target) {
		t.Fatalf("miner did not branch toward the debris: broken=%v, status=%s", broken, at.statusLine(w))
	}
	if slices.Contains(broken, protocol.BlockPos{1, 65, 0}) || len(placed) != 0 {
		t.Fatalf("miner opened into a cave or bridged: broken=%v placed=%v", broken, placed)
	}
}

// Bastions have slab floors. A dig that starts on one or comes over one goes on.
func TestCoveredDebrisTunnelCrossesSlabs(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 12, 60, 71, -8, 8)
	target := protocol.BlockPos{5, 64, 0}
	blocks[target] = "minecraft:ancient_debris"
	for x := int32(-1); x <= 6; x++ { // one straight corridor, so there is no way around the slabs
		for y := int32(63); y <= 66; y++ {
			blocks[protocol.BlockPos{x, y, -1}], blocks[protocol.BlockPos{x, y, 1}] = "minecraft:bedrock", "minecraft:bedrock"
		}
		blocks[protocol.BlockPos{x, 63, 0}], blocks[protocol.BlockPos{x, 66, 0}] = "minecraft:bedrock", "minecraft:bedrock"
	}
	for _, x := range []int32{0, 2, 3} {
		blocks[protocol.BlockPos{x, 63, 0}] = "minecraft:polished_blackstone_brick_slab"
	}
	w.Self.Pos[1] -= 0.5
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	if handled, err := m.Command(".autotunnel start debris east 6"); !handled || err != nil || !at.Enabled() {
		t.Fatalf("start covered mode: %v %v %v", handled, err, ctx.said)
	}
	broken, placed, pos := driveTunnel(m, w, blocks, 1, 650)
	if !slices.Contains(broken, target) || len(placed) != 0 {
		t.Fatalf("broken=%v placed=%v at %v, status=%s, said=%v", broken, placed, pos, at.statusLine(w), ctx.said)
	}
}

func TestCoveredDebrisTunnelStopsBeforeOpenAirOrLava(t *testing.T) {
	for _, tc := range []struct {
		name, block string
		pos         protocol.BlockPos
	}{
		{"open ahead behind debris", "minecraft:air", protocol.BlockPos{2, 64, 0}},
		{"ceiling opening", "minecraft:cave_air", protocol.BlockPos{1, 66, 0}},
		{"open side wall", "minecraft:air", protocol.BlockPos{1, 65, 1}},
		{"floor gap", "minecraft:air", protocol.BlockPos{1, 63, 0}},
		{"lava next to debris", "minecraft:flowing_lava", protocol.BlockPos{2, 64, 0}},
		{"unknown boundary", "", protocol.BlockPos{1, 65, -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-8, 10, 60, 71, -8, 8)
			if tc.block == "" {
				delete(blocks, tc.pos)
			} else {
				blocks[tc.pos] = tc.block
			}
			at := NewAutoTunnel()
			_ = at.detour.Set("off")
			ctx := &fakeCtx{}
			m := NewManager(ctx, w, "", []Module{at})
			_, _ = m.Command(".autotunnel start debris east 1")
			broken, placed, _ := driveTunnel(m, w, blocks, 1, 90)
			if len(broken) != 0 || len(placed) != 0 || at.Enabled() {
				t.Fatalf("unsafe area was modified: %v %v, status=%s", broken, placed, at.statusLine(w))
			}
		})
	}
}

func TestCoveredDebrisTunnelRequiresNetherAndCoveredStart(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 5, 60, 70, -4, 4)
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	w.Self.Dimension = packet.DimensionOverworld
	_, _ = m.Command(".autotunnel start debris east")
	if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "Nether") {
		t.Fatalf("unexpected Overworld start: %v", ctx.said)
	}
	w.Self.Dimension = packet.DimensionNether
	blocks[protocol.BlockPos{0, 66, 0}] = "minecraft:air"
	_, _ = m.Command(".autotunnel start debris east")
	if at.Enabled() {
		t.Fatal("started unprotected from above")
	}
	blocks[protocol.BlockPos{0, 66, 0}] = "minecraft:netherrack"
	w.Inventory[0] = item(3, 1)
	_, _ = m.Command(".autotunnel start debris east")
	if at.Enabled() || !strings.Contains(ctx.said[len(ctx.said)-1], "pickaxe") {
		t.Fatalf("started with an iron pickaxe: %v", ctx.said)
	}
	_, _ = m.Command(".autotunnel start east")
	if !at.Enabled() || at.inspectTunnelStep(w, miner.Pos{Y: 64}, miner.Pos{X: 1, Y: 64}, miner.Pos{X: 1}, false) != "" {
		t.Fatal("regular Tunnel should remain available")
	}
}

func TestAutoTunnelModeSettingEndlessResetAndDropJunk(t *testing.T) {
	w, _ := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})

	// Setting mode=debris and toggling AutoTunnel on starts covered debris mode.
	if err := m.Set("autotunnel", "mode", "debris"); err != nil {
		t.Fatalf("set mode=debris: %v", err)
	}
	if err := m.SetEnabled("autotunnel", true); err != nil {
		t.Fatalf("enable autotunnel: %v", err)
	}
	if !at.debrisMode {
		t.Fatal("OnEnable with mode=debris must enable covered debris mode")
	}
	_ = m.SetEnabled("autotunnel", false)

	// Passing 0 after a finite length resets to endless (0).
	_, _ = m.Command(".autotunnel start regular east 25")
	if at.length.Value != 25 || at.debrisMode {
		t.Fatalf("after finite regular start: len=%d debris=%v", at.length.Value, at.debrisMode)
	}
	_, _ = m.Command(".autotunnel start regular east 0")
	if at.length.Value != 0 || at.debrisMode {
		t.Fatalf("after 0 length reset: len=%d debris=%v", at.length.Value, at.debrisMode)
	}

	// .autotunnel drop junk drops extra junk stacks but keeps the hotbar bridge/plug stack.
	w.Inventory[1] = item(4, 64) // hotbar netherrack (bridge/plug stack)
	w.Inventory[9] = item(4, 64) // main inventory netherrack (junk)
	_, _ = m.Command(".autotunnel drop junk")
	if w.Inventory[1].Stack.Count == 0 {
		t.Fatal("drop junk must preserve the hotbar lava-plugging netherrack stack")
	}
	if w.Inventory[9].Stack.Count != 0 {
		t.Fatal("drop junk must drop extra netherrack from main inventory")
	}
}

func TestAreaUnsafeDoesNotDisableDiamondMinerSafety(t *testing.T) {
	w, _ := netherTunnelWorld(-2, 2, 60, 66, -2, 2)
	ctx, dm := &fakeCtx{}, NewDiamondMiner()
	m := NewManager(ctx, w, "", []Module{dm})

	_, _ = m.Command(".miner area unsafe on")
	if !dm.areaUnsafe.Value {
		t.Fatal("expected areaUnsafe to be true")
	}
	if dm.unsafeMode.Value {
		t.Fatal(".miner area unsafe must not toggle diamondminer.unsafe")
	}
	dm.area.active = false
	if dm.isUnsafe() {
		t.Fatal("diamond mining must remain safe when only areaUnsafe is enabled")
	}
	dm.area.active = true
	if !dm.isUnsafe() {
		t.Fatal("area mining must honor areaUnsafe when active")
	}
}

func TestCoveredDebrisTunnelRechecksTerrainMidBreak(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	target := protocol.BlockPos{1, 65, 0}
	blocks[target] = "minecraft:ancient_debris"
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	_ = at.detour.Set("off")
	m := NewManager(ctx, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris east 1")
	_, _, _ = driveTunnel(m, w, blocks, 1, 2)
	if !at.breaker.active {
		t.Fatalf("expected an active debris break, status=%s", at.statusLine(w))
	}
	// A cave opens over the debris mid-break (a sealed 1-block pocket would still be a safe way in).
	for _, c := range []protocol.BlockPos{{1, 66, 0}, {1, 67, 0}, {2, 66, 0}, {2, 67, 0}} {
		blocks[c] = "minecraft:air"
	}
	broken, _, _ := driveTunnel(m, w, blocks, 3, 130)
	if slices.Contains(broken, target) || at.Enabled() {
		t.Fatalf("continued breaking after the roof opened: %v, status=%s said=%v", broken, at.statusLine(w), ctx.said)
	}
}

func TestAutoTunnelDebrisAutoPullsBlocksFromMainInventory(t *testing.T) {
	w, _ := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	openTestUserInventory(w)
	// Remove blocks from hotbar and put 64 netherrack only in main inventory slot 12.
	for i := 0; i < 9; i++ {
		if tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(w.Inventory[i]), "minecraft:")] {
			w.Inventory[i] = protocol.ItemInstance{}
		}
	}
	w.ItemNames[120] = "minecraft:netherrack"
	w.Inventory[12] = protocol.ItemInstance{StackNetworkID: 42, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 120}, Count: 64,
	}}

	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	defer m.Stop()
	_, _ = m.Command(".autotunnel start debris east 4")
	if !at.Enabled() {
		t.Fatalf("debris mode refused to start with netherrack in main inventory: %q", ctx.said)
	}
	if err := at.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if tunnelBridgeSlot(w) < 0 {
		t.Fatal("expected netherrack to be staged onto hotbar automatically")
	}
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) == 0 {
		t.Fatal("expected ItemStackRequest to move netherrack from main inventory to hotbar")
	}
}

func TestAutoTunnelDebrisStartsFromPocketFacingSolidWall(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	// Open one side wall at origin (a 2-wide pocket) while the wall ahead (east) is solid netherrack.
	blocks[protocol.BlockPos{0, 64, -1}] = "minecraft:air"
	blocks[protocol.BlockPos{0, 65, -1}] = "minecraft:air"

	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	defer m.Stop()
	_, _ = m.Command(".autotunnel start debris east 4")
	if !at.Enabled() {
		t.Fatalf("expected debris mode to start from pocket facing solid wall, said=%q", ctx.said)
	}
}

func TestAutoTunnelDebrisMinesFloorAndCeilingShellDebris(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	// Ancient Debris on the floor of the starting cell (0,63,0) and ceiling of step 1 (1,66,0).
	floorDebris := protocol.BlockPos{0, 63, 0}
	ceilDebris := protocol.BlockPos{1, 66, 0}
	blocks[floorDebris] = "minecraft:ancient_debris"
	blocks[ceilDebris] = "minecraft:ancient_debris"

	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	defer m.Stop()
	_, _ = m.Command(".autotunnel start debris east 2")
	if !at.Enabled() {
		t.Fatalf("failed to start debris tunnel: %q", ctx.said)
	}
	broken, _, _ := driveTunnel(m, w, blocks, 1, 400)
	if !slices.Contains(broken, floorDebris) {
		t.Fatalf("walked past floor Ancient Debris at %v without mining it; broken=%v", floorDebris, broken)
	}
	if !slices.Contains(broken, ceilDebris) {
		t.Fatalf("walked past ceiling Ancient Debris at %v without mining it; broken=%v", ceilDebris, broken)
	}
}

func TestAutoTunnelDebrisConfirmsBreakRetriesAndWaitsForPickup(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	w.PickedUp = map[string]int{}
	debrisPos := protocol.BlockPos{1, 64, 0}
	blocks[debrisPos] = "minecraft:ancient_debris"

	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	defer m.Stop()
	_, _ = m.Command(".autotunnel start debris east 2")
	at.pup = newPuppet()
	at.pup.engage(w, w.Self.Pos, 0)

	// Start breaking debrisPos and finish the break WITHOUT removing the block (simulating server lag/reject).
	inp := authInput(w.Self.Pos, 1, packet.InputFlagVerticalCollision)
	at.startBreakCell(ctx, w, inp, miner.Pos{X: 1, Y: 64, Z: 0}, "minecraft:ancient_debris")
	at.breaker.ticksRemaining = 1
	at.stepActiveBreak(ctx, w, inp)

	if !at.debrisConfirm.active {
		t.Fatal("expected debrisConfirm to wait for server UpdateBlock after breaking Ancient Debris")
	}

	// Advance debrisConfirmTicks while block is still ancient_debris -> must retry breaking!
	for i := 0; i < debrisConfirmTicks; i++ {
		at.tickCount++
		at.stepDebrisConfirm(ctx, w, inp)
	}
	if !at.breaker.active || at.debrisConfirm.retries != 1 {
		t.Fatalf("expected retry break on unconfirmed debris, breaker=%v retries=%d", at.breaker.active, at.debrisConfirm.retries)
	}

	// Finish retry and have server confirm air -> must enter debrisPickup!
	at.breaker.ticksRemaining = 1
	at.stepActiveBreak(ctx, w, inp)
	blocks[debrisPos] = "minecraft:air"
	at.stepDebrisConfirm(ctx, w, inp)
	if at.debrisConfirm.active || !at.debrisPickup.active {
		t.Fatalf("expected debrisPickup active after server confirmed air, confirm=%v pickup=%v", at.debrisConfirm.active, at.debrisPickup.active)
	}

	// Pickup completes immediately when ancient_debris is picked up.
	w.PickedUp["minecraft:ancient_debris"]++
	if stillWaiting := at.stepDebrisPickup(ctx, w); stillWaiting || at.debrisPickup.active {
		t.Fatalf("expected debrisPickup to finish after pickup, waiting=%v active=%v", stillWaiting, at.debrisPickup.active)
	}
}

func TestAutoTunnelIgnoresHostileBehindSolidWall(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	// Piglin 2 blocks away on the other side of a solid netherrack wall at z=2 (wall is at z=1).
	blocks[protocol.BlockPos{0, 64, 2}] = "minecraft:air"
	blocks[protocol.BlockPos{0, 65, 2}] = "minecraft:air"
	w.Entities[99] = &Entity{
		RuntimeID: 99,
		Type:      "minecraft:piglin",
		Pos:       mgl32.Vec3{0.5, 64, 2.5},
	}

	at := NewAutoTunnel()
	if e, ok := at.nearbyHostile(w); ok {
		t.Fatalf("triggered on walled-off piglin behind solid netherrack: %+v", e)
	}

	// Open the wall between player and piglin -> now line-of-sight exists, so it MUST trigger!
	blocks[protocol.BlockPos{0, 64, 1}] = "minecraft:air"
	blocks[protocol.BlockPos{0, 65, 1}] = "minecraft:air"
	if _, ok := at.nearbyHostile(w); !ok {
		t.Fatal("expected nearbyHostile to trigger once piglin has line of sight")
	}
}

func TestAutoTunnelDebrisPickupWalksOntoDroppedItem(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	// Cell (1, 64, 0) just had Ancient Debris broken; both body cells are clear and floor (1, 63, 0) is solid.
	blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
	blocks[protocol.BlockPos{1, 65, 0}] = "minecraft:air"
	// Dropped item entity landed at (1.7, 64.0, 0.3).
	w.Entities[500] = &Entity{
		RuntimeID: 500,
		Type:      "minecraft:item",
		ItemName:  "minecraft:ancient_debris",
		Pos:       mgl32.Vec3{1.7, 64.0, 0.3},
	}

	at := NewAutoTunnel()
	at.debrisPickup = tunnelDebrisPickup{
		active: true,
		pos:    miner.Pos{X: 1, Y: 64, Z: 0},
	}
	g, ok := at.debrisPickupGoal(w)
	if !ok || !g.active || !g.stop {
		t.Fatalf("expected active stop pickup goal, got %+v ok=%v", g, ok)
	}
	// The centre of the item's cell: walking to the item's own x/z at a cell edge can leave us on the rim.
	if g.target != (mgl32.Vec2{1.5, 0.5}) {
		t.Fatalf("expected pickup goal at the centre of the item's cell (1.5, 0.5), got %v", g.target)
	}
	// Once inside the item's cell, walk onto the item itself.
	w.Self.Pos = mgl32.Vec3{1.5, 64 + EyeHeight, 0.5}
	if g, _ = at.debrisPickupGoal(w); g.target != (mgl32.Vec2{1.7, 0.3}) {
		t.Fatalf("inside the item's cell: goal %v, want the item at (1.7, 0.3)", g.target)
	}
}

func TestAutoTunnelDebrisEarlyServerBreakStillTriggersPickup(t *testing.T) {
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	w.PickedUp = map[string]int{}
	debrisPos := protocol.BlockPos{1, 65, 0} // head-height debris above solid (1,64,0)
	blocks[debrisPos] = "minecraft:ancient_debris"

	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	defer m.Stop()
	_, _ = m.Command(".autotunnel start debris east 2")
	at.pup = newPuppet()
	at.pup.engage(w, w.Self.Pos, 0)

	inp := authInput(w.Self.Pos, 1, packet.InputFlagVerticalCollision)
	at.startBreakCell(ctx, w, inp, miner.Pos{X: 1, Y: 65, Z: 0}, "minecraft:ancient_debris")
	// Server breaks the debris 2 ticks BEFORE our local breaker timer reaches 0!
	blocks[debrisPos] = "minecraft:air"
	at.stepActiveBreak(ctx, w, inp)

	if !at.debrisPickup.active {
		t.Fatal("early server UpdateBlock skipped debrisPickup â€” player would walk away leaving debris!")
	}
	// Since (1,64,0) is still solid below head-height debris, pickup goal should lean toward x=0.95.
	g, ok := at.debrisPickupGoal(w)
	if !ok || g.target[0] <= 0.8 {
		t.Fatalf("expected pickup goal to lean toward head-height debris edge, got %+v ok=%v", g, ok)
	}
}

// debrisPickupFixture is a covered debris tunnel just after the Ancient Debris at pos broke.
func debrisPickupFixture(t *testing.T, pos miner.Pos) (*World, map[protocol.BlockPos]string, *fakeCtx, *AutoTunnel, func()) {
	t.Helper()
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	w.PickedUp = map[string]int{}
	blocks[protocol.BlockPos{pos.X, pos.Y, pos.Z}] = "minecraft:air"
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris east 2")
	if !at.Enabled() {
		t.Fatalf("failed to start debris tunnel: %q", ctx.said)
	}
	at.beginDebrisPickup(nil, w, pos, 0)
	return w, blocks, ctx, at, m.Stop
}

func TestAutoTunnelDebrisPickupIgnoresOtherItems(t *testing.T) {
	w, blocks, _, at, stop := debrisPickupFixture(t, miner.Pos{X: 1, Y: 64, Z: 0})
	defer stop()
	blocks[protocol.BlockPos{1, 65, 0}] = "minecraft:air" // both body cells open: walk onto the item
	// Junk netherrack we threw behind us lies closer to the broken block than the debris does.
	w.Entities[600] = &Entity{RuntimeID: 600, Type: "minecraft:item", ItemName: "minecraft:netherrack", Pos: mgl32.Vec3{1.5, 64, 0.5}}
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{1.8, 64, 0.2}}

	if e, found := debrisItem(w, at.debrisPickup.pos); !found || e.RuntimeID != 601 {
		t.Fatalf("debrisItem = %+v, want the Ancient Debris item 601", e)
	}
	if g, ok := at.debrisPickupGoal(w); !ok || g.target != (mgl32.Vec2{1.5, 0.5}) {
		t.Fatalf("pickup goal %v ok=%v, want the Ancient Debris item's cell (1.5, 0.5)", g.target, ok)
	}
	// Only the netherrack left near the block: that is not our item.
	delete(w.Entities, 601)
	if e, found := debrisItem(w, at.debrisPickup.pos); found {
		t.Fatalf("debrisItem picked a %s", e.ItemName)
	}
}

func TestAutoTunnelDebrisPickupWaitsWhileItemOnGround(t *testing.T) {
	w, _, ctx, at, stop := debrisPickupFixture(t, miner.Pos{X: 1, Y: 64, Z: 0})
	defer stop()
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{1.5, 64, 0.5}}

	// Well past the old 3 s give-up, the item is still on the ground: keep waiting.
	for i := 0; i < 100; i++ {
		if !at.stepDebrisPickup(ctx, w) {
			t.Fatalf("left after %d ticks with the Ancient Debris still on the ground", i+1)
		}
	}
	// A stale inventory count going up is not a pickup.
	w.Inventory[20] = item(8, 1)
	if !at.stepDebrisPickup(ctx, w) {
		t.Fatal("treated an inventory resync as picking up the dropped Ancient Debris")
	}
	// TakeItemActor to us (counted in PickedUp) finishes it.
	w.PickedUp["minecraft:ancient_debris"]++
	if at.stepDebrisPickup(ctx, w) || at.debrisPickup.active {
		t.Fatal("still waiting after the server gave us the Ancient Debris")
	}
}

func TestAutoTunnelDebrisPickupHaltsInsteadOfLeavingIt(t *testing.T) {
	w, _, ctx, at, stop := debrisPickupFixture(t, miner.Pos{X: 1, Y: 64, Z: 0})
	defer stop()
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{1.5, 64, 0.5}}
	for i := 0; i < debrisPickupMaxTicks; i++ {
		at.stepDebrisPickup(ctx, w)
	}
	if at.state != tunnelStateHalted || !strings.Contains(at.haltReason, "not picked up") {
		t.Fatalf("state=%v reason=%q, want a halt naming the unpicked Ancient Debris", at.state, at.haltReason)
	}
}

func TestAutoTunnelDebrisPickupGoneOrNoDropMovesOn(t *testing.T) {
	w, _, ctx, at, stop := debrisPickupFixture(t, miner.Pos{X: 1, Y: 64, Z: 0})
	defer stop()
	// Item shows up, then disappears without a TakeItemActor to us (despawned / someone else took it).
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{0.5, 64, 0.5}}
	at.stepDebrisPickup(ctx, w)
	delete(w.Entities, 601)
	if at.stepDebrisPickup(ctx, w) || at.debrisPickup.active {
		t.Fatal("kept waiting for an Ancient Debris item that is gone")
	}

	// No item ever appears: give up after debrisNoDropTicks, not before.
	at.beginDebrisPickup(nil, w, miner.Pos{X: 1, Y: 64, Z: 0}, 0)
	for i := 1; i < debrisNoDropTicks; i++ {
		if !at.stepDebrisPickup(ctx, w) {
			t.Fatalf("gave up on the drop after only %d ticks", i)
		}
	}
	if at.stepDebrisPickup(ctx, w) {
		t.Fatal("still waiting for a drop that never came")
	}
}

func TestAutoTunnelDebrisPickupThrowsJunkOnceWhenStuck(t *testing.T) {
	w, _, ctx, at, stop := debrisPickupFixture(t, miner.Pos{X: 1, Y: 64, Z: 0})
	defer stop()
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{0.5, 64, 0.5}}
	w.Inventory[2] = item(4, 64) // a second netherrack stack: junk we may throw
	if w.FreeSlots() == 0 {
		t.Fatal("fixture should look like it has free slots (stale view)")
	}
	for i := 1; i < debrisForceDropTicks; i++ {
		at.stepDebrisPickup(ctx, w)
		if at.drop.active {
			t.Fatalf("threw junk after %d ticks while the inventory looks roomy", i)
		}
	}
	at.stepDebrisPickup(ctx, w)
	if !at.drop.active || !at.debrisPickup.dropped {
		t.Fatal("item stuck on the ground for 2 s: expected one junk stack thrown to make room")
	}
	at.drop = tunnelDropState{}
	for i := 0; i < 20; i++ {
		at.stepDebrisPickup(ctx, w)
	}
	if at.drop.active {
		t.Fatal("threw a second junk stack for the same Ancient Debris")
	}
}

func TestAutoTunnelDebrisPickupStepsIntoFloorHoleAndBack(t *testing.T) {
	// Floor debris behind us at (0,63,0) broke while we stand in (1,64,0); the item rests in the hole.
	w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
	blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
	blocks[protocol.BlockPos{1, 65, 0}] = "minecraft:air"
	blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:air"
	w.Self.Pos = mgl32.Vec3{1.5, 64 + EyeHeight, 0.5}
	w.Entities[601] = &Entity{RuntimeID: 601, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{0.5, 63, 0.5}}

	at := NewAutoTunnel()
	at.beginDebrisPickup(nil, w, miner.Pos{X: 0, Y: 63, Z: 0}, 0)
	g, ok := at.debrisPickupGoal(w)
	if !ok || g.target != (mgl32.Vec2{0.5, 0.5}) {
		t.Fatalf("goal %v ok=%v, want to step down into the hole onto the item at (0.5, 0.5)", g.target, ok)
	}
	// Picked up while in the hole: climb back to (1,64,0) before tunneling on.
	w.Self.Pos = mgl32.Vec3{0.5, 63 + EyeHeight, 0.5}
	w.PickedUp = map[string]int{"minecraft:ancient_debris": 1}
	delete(w.Entities, 601)
	if !at.stepDebrisPickup(&fakeCtx{}, w) {
		t.Fatal("resumed tunneling from inside the floor hole")
	}
	g, _ = at.debrisPickupGoal(w)
	if g.target != (mgl32.Vec2{1.5, 0.5}) || !g.jump {
		t.Fatalf("goal %+v, want a jump back to (1.5, 0.5)", g)
	}
	w.Self.Pos = mgl32.Vec3{1.5, 64 + EyeHeight, 0.5}
	if !at.stepDebrisPickup(&fakeCtx{}, w) || at.debrisPickup.active {
		t.Fatal("pickup should be over, holding only to fill the hole back")
	}
	// The hole in the tunnel floor is filled back (by clicking our floor's side) so the way home stays walkable.
	if !at.bridge.active || at.bridge.target != (miner.Pos{X: 0, Y: 63, Z: 0}) || at.bridge.support != (miner.Pos{X: 1, Y: 63, Z: 0}) {
		t.Fatalf("bridge %+v, want the floor hole (0,63,0) filled from (1,63,0)", at.bridge)
	}

	// A drop from high in the dug column above us lands at our feet and still counts as ours.
	w.Entities[602] = &Entity{RuntimeID: 602, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{1.5, 64, 0.5}}
	if _, found := debrisItem(w, miner.Pos{X: 1, Y: 64 + debrisColumnMax, Z: 0}); !found {
		t.Fatal("lost track of a drop that fell down the column to our feet")
	}

	// Never step down into a hole with lava next to the drop (only clear cells count).
	blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:lava"
	if debrisStandable(w, miner.Pos{X: 1, Y: 64, Z: 0}, miner.Pos{X: 0, Y: 63, Z: 0}) {
		t.Fatal("stepped toward a cell with lava in it")
	}
}

func TestAutoTunnelDebrisClimbsToHighDebris(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 12, 60, 72, -8, 8)
	high := protocol.BlockPos{2, 68, 0} // feet+4: far above the old one-height tunnel
	blocks[high] = "minecraft:ancient_debris"
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris 4")
	broken, placed, _ := driveTunnel(m, w, blocks, 1, 900)
	if !slices.Contains(broken, high) || !strings.Contains(strings.Join(ctx.said, "\n"), "Ancient Debris mined at 2 68 0") {
		t.Fatalf("did not climb to the debris at %v: broken=%v said=%v status=%s", high, broken, ctx.said, at.statusLine(w))
	}
	if slices.Contains(broken, protocol.BlockPos{2, 69, 0}) || len(placed) != 0 {
		t.Fatalf("dug past the debris or placed blocks: broken=%v placed=%v", broken, placed)
	}
}

// Every block it opens must keep lava, caves and falling blocks shut out: debris next to them is
// mined only after the lava is blocked, from a covered side, or not at all.
func TestAutoTunnelDebrisNeverOpensCaveLavaOrGravel(t *testing.T) {
	for _, tc := range []struct {
		name, block string
		pos         protocol.BlockPos
		mined       bool
	}{
		{"cave beside the column", "minecraft:air", protocol.BlockPos{3, 67, 0}, true},
		{"lava beside the debris", "minecraft:lava", protocol.BlockPos{2, 68, 1}, true},
		{"gravel on the debris", "minecraft:gravel", protocol.BlockPos{2, 69, 0}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-8, 12, 60, 72, -8, 8)
			debris := protocol.BlockPos{2, 68, 0}
			blocks[debris] = "minecraft:ancient_debris"
			blocks[tc.pos] = tc.block
			at := NewAutoTunnel()
			m := NewManager(&fakeCtx{}, w, "", []Module{at})
			_, _ = m.Command(".autotunnel start debris 4")
			var all []protocol.BlockPos
			for i := 0; i < 1500 && at.Enabled(); i++ {
				broken, _, _ := driveTunnel(m, w, blocks, uint64(i+1), 1)
				for _, b := range broken {
					for _, d := range []protocol.BlockPos{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}} {
						nb := protocol.BlockPos{b[0] + d[0], b[1] + d[1], b[2] + d[2]}
						if nb == tc.pos && blocks[nb] == tc.block {
							t.Fatalf("opened %v right next to %s at %v", b, tc.block, nb)
						}
					}
				}
				all = append(all, broken...)
			}
			if got := slices.Contains(all, debris); got != tc.mined {
				t.Fatalf("debris mined=%v, want %v: broken=%v status=%s", got, tc.mined, all, at.statusLine(w))
			}
		})
	}
}

func TestAutoTunnelDebrisGoesToNearestFirst(t *testing.T) {
	w, blocks := netherTunnelWorld(-10, 16, 60, 72, -6, 6)
	near := protocol.BlockPos{-3, 64, 0} // body debris 3 steps behind
	far := protocol.BlockPos{5, 66, 0}   // ceiling debris 5 steps ahead
	blocks[near] = "minecraft:ancient_debris"
	blocks[far] = "minecraft:ancient_debris"
	at := NewAutoTunnel()
	m := NewManager(&fakeCtx{}, w, "", []Module{at})
	// No direction: debris mode explores the way you face and goes to the nearest debris anywhere.
	if _, err := m.Command(".autotunnel start debris"); err != nil || !at.Enabled() {
		t.Fatalf("start: %v", err)
	}
	broken, _, _ := driveTunnel(m, w, blocks, 1, 1500)
	ni, fi := slices.Index(broken, near), slices.Index(broken, far)
	if ni < 0 || fi < 0 || ni > fi {
		t.Fatalf("mined near at %d, far at %d: want both, the near one first (broken=%v)", ni, fi, broken)
	}
}

func TestAutoTunnelDebrisWornPickaxeWalksHome(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 16, 60, 72, -4, 4)
	ctx, at, m := debrisRun(t, w, "debris")
	_ = at.quitOnStop.Set("on")
	for i := 0; i < 2000 && at.advanced < 4; i++ {
		driveTunnel(m, w, blocks, uint64(i+1), 1)
	}
	if at.advanced < 4 {
		t.Fatalf("did not tunnel: %s", at.statusLine(w))
	}
	w.Inventory[0] = damagedItem(2, 2026) // 5 left < reserve 30
	broken, _, _ := driveTunnel(m, w, blocks, 3000, 1500)
	said := strings.Join(ctx.said, "\n")
	// At most the break already under way finishes; nothing new is started with the worn pickaxe.
	if len(broken) > 1 || selfFeetPos(w) != (miner.Pos{Y: 64}) || !strings.Contains(said, "walking home") ||
		!strings.Contains(said, "back at the start") || !sentDisconnect(ctx) {
		t.Fatalf("worn pickaxe: broken=%v end=%v disconnected=%v said=%v", broken, selfFeetPos(w), sentDisconnect(ctx), said)
	}
}

func TestAutoTunnelDebrisMinesQuartzForMendingXP(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pick     protocol.ItemInstance
		wantMine bool
	}{
		{"damaged mending pick", enchantedItem(2, 300, [2]int16{enchantMending, 1}), true},
		{"full mending pick", enchantedItem(2, 0, [2]int16{enchantMending, 1}), false},
		{"no mending", enchantedItem(2, 300), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-5, 8, 60, 71, -5, 5)
			w.Inventory[0] = tc.pick
			wall, ceil := protocol.BlockPos{0, 64, 1}, protocol.BlockPos{0, 66, 0}
			blocks[wall] = "minecraft:quartz_ore"
			blocks[ceil] = "minecraft:quartz_ore"
			blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:ancient_debris" // something to mine toward

			ctx, at := &fakeCtx{}, NewAutoTunnel()
			m := NewManager(ctx, w, "", []Module{at})
			defer m.Stop()
			_, _ = m.Command(".autotunnel start debris 4")
			if !at.Enabled() {
				t.Fatalf("failed to start: %q", ctx.said)
			}
			broken, _, _ := driveTunnel(m, w, blocks, 1, 400)
			for _, q := range []protocol.BlockPos{wall, ceil} {
				if got := slices.Contains(broken, q); got != tc.wantMine {
					t.Fatalf("quartz %v mined=%v, want %v; broken=%v", q, got, tc.wantMine, broken)
				}
			}
		})
	}
}
