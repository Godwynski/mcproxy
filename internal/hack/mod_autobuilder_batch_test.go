package hack

import (
	"slices"
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// classicPlacement pins the placement settings the older AutoBuilder tests were written against:
// one click riding PlayerAuthInput, line of sight, supports only and 4.2 reach. The batched,
// through-wall, air-place defaults are covered by the tests in this file.
func classicPlacement(m *AutoBuilder) {
	m.blocksPerTick.Value, m.lineOfSight.Value, m.airPlace.Value, m.reach.Value = 1, true, false, 4.2
}

// classicConfig is classicPlacement for managed jobs, which apply their config on activation.
func classicConfig(c *BuilderConfig) {
	c.BlocksPerTick, c.LineOfSight, c.AirPlace, c.Reach = 1, true, false, 4.2
}

// poseThenPlace sends two inputs. The server turns a block, and lets go of a chest, by the input before
// the click, so the first may only turn or crouch and the second places.
func poseThenPlace(t *testing.T, ctx *fakeCtx, w *World, m *AutoBuilder, tick uint64, flags ...int) (pose, place *packet.PlayerAuthInput) {
	t.Helper()
	pose = authInput(w.Self.Pos, tick, flags...)
	m.OnClientPacket(ctx, w, pose)
	if got := placedCells(ctx, pose); len(got) != 0 {
		t.Fatalf("placed at %v before the server knows how the player stands", got)
	}
	place = authInput(w.Self.Pos, tick+1, flags...)
	m.OnClientPacket(ctx, w, place)
	if pose.Yaw != place.Yaw || pose.Pitch != place.Pitch || pose.InputData.Load(packet.InputFlagSneaking) != place.InputData.Load(packet.InputFlagSneaking) {
		t.Fatalf("the two inputs differ: yaw %v then %v, sneaking %v then %v", pose.Yaw, place.Yaw,
			pose.InputData.Load(packet.InputFlagSneaking), place.InputData.Load(packet.InputFlagSneaking))
	}
	return pose, place
}

// echoInventory plays the server's answer to the builder's unanswered uses: BDS re-sends the whole
// inventory with the used stack lowered by each use it handled.
func echoInventory(ctx Ctx, w *World, m *AutoBuilder) {
	if m.places.uses.pending() == 0 {
		return
	}
	inv := slices.Clone(w.Inventory)
	for i, s := range m.places.uses.slots {
		inv[i].Stack.Count -= uint16(s.pending)
	}
	pk := &packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: inv}
	w.ObserveServer(pk)
	m.OnServerPacket(ctx, w, pk)
}

// floatingBuilder is a module-mode builder (default settings) for blocks at the given cells.
func floatingBuilder(w *World, name string, cells ...mcstructure.Pos) *AutoBuilder {
	m := NewAutoBuilder()
	origin := cells[0]
	var size [3]int32
	var blocks []mcstructure.Block
	for _, c := range cells {
		origin = mcstructure.Pos{X: min(origin.X, c.X), Y: min(origin.Y, c.Y), Z: min(origin.Z, c.Z)}
	}
	for _, c := range cells {
		l := mcstructure.Pos{X: c.X - origin.X, Y: c.Y - origin.Y, Z: c.Z - origin.Z}
		size = [3]int32{max(size[0], l.X+1), max(size[1], l.Y+1), max(size[2], l.Z+1)}
		blocks = append(blocks, mcstructure.Block{X: l.X, Y: l.Y, Z: l.Z, Name: name, ItemName: name})
	}
	m.origin, m.originDim, m.hasOrigin = origin, w.Self.Dimension, true
	m.structure = &mcstructure.Structure{Size: size, Blocks: blocks}
	m.rebuildBlueprint()
	return m
}

// sentUses returns the standalone ClickBlock transactions the module sent.
func sentUses(ctx *fakeCtx) []protocol.UseItemTransactionData {
	var out []protocol.UseItemTransactionData
	for _, tx := range sentTo[*packet.InventoryTransaction](ctx.toServer) {
		if use, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok {
			out = append(out, *use)
		}
	}
	return out
}

// placedCells lists every cell the builder clicked this tick, on the input or in a batch.
func placedCells(ctx *fakeCtx, in *packet.PlayerAuthInput) []protocol.BlockPos {
	var out []protocol.BlockPos
	if use, ok := in.ItemInteractionData.Value(); ok {
		out = append(out, use.BlockPosition)
	}
	for _, use := range sentUses(ctx) {
		out = append(out, use.BlockPosition)
	}
	return out
}

func TestAutoBuilderBatchesAirPlacementsWithPredictedCounts(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	var cells []mcstructure.Pos
	for x := int32(2); x <= 4; x++ {
		for z := int32(0); z <= 1; z++ {
			cells = append(cells, mcstructure.Pos{X: x, Y: 66, Z: z})
		}
	}
	m := floatingBuilder(w, "minecraft:cobblestone", cells...)
	m.delay.Value, m.blocksPerTick.Value = 1, 4
	w.Inventory[0] = item(10, 64)

	in := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in)
	uses := sentUses(ctx)
	if _, onInput := in.ItemInteractionData.Value(); onInput || len(uses) != 4 {
		t.Fatalf("want 4 standalone placements and none on the input, got %d (input %v)", len(uses), onInput)
	}
	for i, use := range uses {
		pos := mcstructure.Pos{X: use.BlockPosition.X(), Y: use.BlockPosition.Y(), Z: use.BlockPosition.Z()}
		if !slices.Contains(cells, pos) || use.ActionType != protocol.UseItemActionClickBlock || use.HotBarSlot != 0 {
			t.Fatalf("placement %d is not an air click on a blueprint cell: %+v", i, use)
		}
		if want := uint16(64 - i); use.HeldItem.Stack.Count != want {
			t.Fatalf("placement %d carries held count %d, want %d (the server refuses any other)", i, use.HeldItem.Stack.Count, want)
		}
		if _, busy := m.places.inFlight[pos]; !busy {
			t.Fatalf("placement %d at %v is not tracked as in flight", i, pos)
		}
	}

	// The next tick pipelines the rest before the server answers, counting on the 4 uses in flight.
	ctx.toServer = nil
	in = authInput(w.Self.Pos, 2)
	m.OnClientPacket(ctx, w, in)
	uses = sentUses(ctx)
	if len(uses) != 2 || uses[0].HeldItem.Stack.Count != 60 || uses[1].HeldItem.Stack.Count != 59 {
		t.Fatalf("want the last 2 cells pipelined with counts 60, 59, got %+v", uses)
	}

	// A late echo for only the first batch keeps the prediction exact.
	w.Inventory[0].Stack.Count = 60
	m.OnServerPacket(ctx, w, &packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(w.Inventory)})
	if got := m.places.uses.held(w, 0).Stack.Count; got != 58 {
		t.Fatalf("after the first batch's echo the next use must carry 58, got %d", got)
	}
}

func TestAutoBuilderPipelineStopsAtTwoBatches(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	var cells []mcstructure.Pos
	for x := int32(2); x <= 4; x++ {
		for y := int32(64); y <= 67; y++ {
			cells = append(cells, mcstructure.Pos{X: x, Y: y, Z: 1})
		}
	}
	m := floatingBuilder(w, "minecraft:cobblestone", cells...)
	m.delay.Value, m.layerMode.Value, m.blocksPerTick.Value = 1, "all", 4
	w.Inventory[0] = item(10, 64)
	sent := 0
	for tick := uint64(1); tick <= 5; tick++ {
		ctx.toServer = nil
		in := authInput(w.Self.Pos, tick)
		m.OnClientPacket(ctx, w, in)
		sent += len(placedCells(ctx, in))
	}
	if want := 2 * 4; sent != want || len(m.places.inFlight) != want {
		t.Fatalf("with no answers from the server, want exactly %d placements in flight, sent %d, in flight %d", want, sent, len(m.places.inFlight))
	}
}

func TestAutoBuilderBatchIsCappedByStackAndSetting(t *testing.T) {
	cells := []mcstructure.Pos{{X: 2, Y: 66}, {X: 3, Y: 66}, {X: 4, Y: 66}, {X: 2, Y: 66, Z: 1}}
	for _, tc := range []struct {
		name               string
		count              uint16
		batch              int
		wantUses, wantPAIs int
	}{
		{"two left in the stack", 2, 4, 2, 0},
		{"one left rides the input", 1, 4, 0, 1},
		{"batch of one rides the input", 64, 1, 0, 1},
		{"batch of three", 64, 3, 3, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := builderTestWorld()
			ctx := &fakeCtx{}
			m := floatingBuilder(w, "minecraft:cobblestone", cells...)
			m.blocksPerTick.Value = tc.batch
			w.Inventory[0] = item(10, tc.count)
			in := authInput(w.Self.Pos, 1)
			m.OnClientPacket(ctx, w, in)
			_, onInput := in.ItemInteractionData.Value()
			if got := len(sentUses(ctx)); got != tc.wantUses || onInput != (tc.wantPAIs == 1) {
				t.Fatalf("standalone %d (want %d), on input %v (want %v)", got, tc.wantUses, onInput, tc.wantPAIs == 1)
			}
		})
	}
}

func TestAutoBuilderAimedBlocksRideTheInput(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	m := floatingBuilder(w, "minecraft:oak_stairs", mcstructure.Pos{X: 2, Y: 66}, mcstructure.Pos{X: 3, Y: 66})
	for i := range m.structure.Blocks {
		m.structure.Blocks[i].States = map[string]any{"weirdo_direction": int32(3), "upside_down_bit": uint8(0)}
	}
	m.rebuildBlueprint()
	w.Inventory[0] = item(13, 64)
	_, in := poseThenPlace(t, ctx, w, m, 1)
	if _, onInput := in.ItemInteractionData.Value(); !onInput || len(sentUses(ctx)) != 0 {
		t.Fatalf("stairs need this tick's aim, so they must ride the input alone: input %v, standalone %d", onInput, len(sentUses(ctx)))
	}
}

func TestAutoBuilderRetriesRefusedPlacementsQuickly(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	lower, upper := mcstructure.Pos{X: 3, Y: 66}, mcstructure.Pos{X: 3, Y: 67}
	m := floatingBuilder(w, "minecraft:cobblestone", lower, upper)
	m.realmSafe.Value = true // the 30 tick Realm timeout must not be what frees the builder
	m.delay.Value = 1        // no cooldown tick, like new jobs
	w.Inventory[0] = item(10, 64)
	w.Self.Tick = 1
	in := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in)
	if len(sentUses(ctx)) != 2 {
		t.Fatalf("want both cells in one batch, got %d", len(sentUses(ctx)))
	}
	air := mcstructure.HashBlockState("minecraft:air", nil)
	stone := grid.set(3, 66, 0, "minecraft:cobblestone", nil)
	// One server reply: the lower block lands and re-sends its neighbour (the upper cell) as air,
	// then the upper use is refused, re-sending the upper cell as air again.
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 66, 0}, NewBlockRuntimeID: stone})
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 67, 0}, NewBlockRuntimeID: air})
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 67, 0}, NewBlockRuntimeID: air})
	w.Inventory[0].Stack.Count = 63
	m.OnServerPacket(ctx, w, &packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(w.Inventory)})

	retry := uint64(1 + builderRefusalWindowTicks + builderRefusedBackoffTicks)
	for tick := uint64(2); tick <= retry; tick++ {
		ctx.toServer = nil
		w.Self.Tick = tick
		in = authInput(w.Self.Pos, tick)
		m.OnClientPacket(ctx, w, in)
		got := placedCells(ctx, in)
		if tick < retry && len(got) != 0 {
			t.Fatalf("tick %d: retried %v inside the short backoff", tick, got)
		}
		if tick == retry {
			use, ok := in.ItemInteractionData.Value()
			// The retry now builds on the block that landed: the top face of (3,66,0).
			if !ok || use.BlockPosition != (protocol.BlockPos{3, 66, 0}) || use.BlockFace != 1 || use.HeldItem.Stack.Count != 63 {
				t.Fatalf("want the refused cell retried with the server's count 63 at tick %d, got %v %+v (activity %q, in flight %v, backoff %v, uses %+v, cooldown %d)",
					retry, ok, use, m.activity, m.places.inFlight, m.places.skipUntil, m.places.uses, m.cooldown)
			}
		}
	}
	if m.placedCount != 1 {
		t.Fatalf("the landed block must count once, got %d", m.placedCount)
	}

	// A neighbour refresh alone, followed in the same reply by the block itself, is not a refusal.
	w2, grid2 := builderTestWorld()
	ctx2 := &fakeCtx{}
	m2 := floatingBuilder(w2, "minecraft:cobblestone", lower, upper)
	w2.Inventory[0] = item(10, 64)
	w2.Self.Tick = 1
	m2.OnClientPacket(ctx2, w2, authInput(w2.Self.Pos, 1))
	for _, c := range []mcstructure.Pos{lower, upper} {
		rid := grid2.set(c.X, c.Y, c.Z, "minecraft:cobblestone", nil)
		m2.OnServerPacket(ctx2, w2, &packet.UpdateBlock{Position: protocol.BlockPos{c.X, c.Y, c.Z}, NewBlockRuntimeID: rid})
		if c == lower {
			m2.OnServerPacket(ctx2, w2, &packet.UpdateBlock{Position: protocol.BlockPos{3, 67, 0}, NewBlockRuntimeID: air})
		}
	}
	m2.OnClientPacket(ctx2, w2, authInput(w2.Self.Pos, 2))
	if m2.placedCount != 2 || len(m2.places.inFlight) != 0 {
		t.Fatalf("both blocks landed: want 2 placed and none in flight, got %d placed, in flight %v", m2.placedCount, m2.places.inFlight)
	}
}

func TestBuilderUsesSettleOnEchoesAndExpire(t *testing.T) {
	w, _ := builderTestWorld()
	w.Inventory[3] = item(10, 20)
	var u builderUses
	u.note(w, 3, 4, 100)
	if !u.busy(101, 30) {
		t.Fatal("4 unanswered uses must keep the builder waiting")
	}
	// Duplicate and partial echoes: BDS sends each count twice, one use at a time.
	for _, count := range []uint16{19, 19, 18, 18} {
		w.Inventory[3].Stack.Count = count
		u.observe(w)
	}
	if u.slots[3].pending != 2 || !u.busy(102, 30) {
		t.Fatalf("after 2 handled uses, want 2 pending, got %d", u.slots[3].pending)
	}
	w.Inventory[3].Stack.Count = 25 // a pickup raises the count; it settles nothing
	u.observe(w)
	if u.slots[3].pending != 2 {
		t.Fatalf("a refill must not settle uses, pending %d", u.slots[3].pending)
	}
	if u.busy(100+30, 30) {
		t.Fatal("uses the server never answered must count as refused after the timeout")
	}
	u.note(w, 3, 1, 200)
	w.Inventory[3] = protocol.ItemInstance{} // used up: the empty slot is the server's fresh truth
	u.observe(w)
	if u.busy(201, 30) {
		t.Fatal("a used-up stack must clear the pending uses")
	}
}

func TestAutoBuilderPlacesThroughWallsUnlessLineOfSightIsRequired(t *testing.T) {
	for _, sight := range []bool{false, true} {
		w, grid := builderTestWorld()
		ctx := &fakeCtx{}
		m := floatingBuilder(w, "minecraft:cobblestone", mcstructure.Pos{X: 3, Y: 64})
		m.airPlace.Value, m.lineOfSight.Value = false, sight
		grid.set(0, 63, 0, "minecraft:stone", nil)
		grid.set(4, 64, 0, "minecraft:stone", nil) // the only support, on the far side of the wall
		for y := int32(63); y <= 67; y++ {
			for z := int32(-1); z <= 1; z++ {
				grid.set(2, y, z, "minecraft:stone", nil)
			}
		}
		w.Inventory[0] = item(10, 64)
		in := authInput(w.Self.Pos, 1)
		m.OnClientPacket(ctx, w, in)
		got := placedCells(ctx, in)
		if sight && len(got) != 0 {
			t.Fatalf("line of sight required, but placed through the wall: %v", got)
		}
		if !sight && (len(got) != 1 || got[0] != (protocol.BlockPos{4, 64, 0})) {
			t.Fatalf("want one click on the support behind the wall, got %v", got)
		}
	}
}

func TestAutoBuilderDefaultReachCoversSixBlocks(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	near := mcstructure.Pos{X: 5, Y: 65} // 5 blocks from the eye: out of the old 4.2 reach
	far := mcstructure.Pos{X: 7, Y: 65}  // 7 blocks: beyond the 6 block default
	m := floatingBuilder(w, "minecraft:cobblestone", near, far)
	w.Inventory[0] = item(10, 64)
	in := authInput(w.Self.Pos, 1)
	m.OnClientPacket(ctx, w, in)
	if got := placedCells(ctx, in); len(got) != 1 || got[0] != (protocol.BlockPos{5, 65, 0}) {
		t.Fatalf("want only the 5 block cell, got %v", got)
	}
	if err := m.reach.Set("9"); err == nil && m.reach.Value > builderMaxReach {
		t.Fatalf("reach accepted %.1f, beyond what the server allows", m.reach.Value)
	}
}

func TestAutoBuilderKeepsPlacingWhileFlying(t *testing.T) {
	setup := func(onGround bool) (*fakeCtx, *packet.PlayerAuthInput) {
		w, _ := builderTestWorld()
		ctx := &fakeCtx{}
		m := floatingBuilder(w, "minecraft:cobblestone", mcstructure.Pos{X: 3, Y: 66})
		spawnMob(w, 50, "minecraft:zombie", w.Self.Pos.Add(mgl32.Vec3{1, -1, 0}))
		w.Self.OnGround = onGround
		w.Inventory[0] = item(10, 64)
		in := authInput(w.Self.Pos, 1)
		m.OnClientPacket(ctx, w, in)
		return ctx, in
	}
	if ctx, in := setup(false); len(placedCells(ctx, in)) != 1 {
		t.Fatal("an elytra flyer passing a zombie must still place")
	}
	// Standing on the ground the same mob still stops the builder.
	if ctx, in := setup(true); len(placedCells(ctx, in)) != 0 {
		t.Fatal("on the ground a nearby hostile must still stop placement")
	}
	w, _ := builderTestWorld()
	m := floatingBuilder(w, "minecraft:cobblestone", mcstructure.Pos{X: 3, Y: 66})
	w.Self.OnGround, w.Self.Hunger = false, 2
	if reason := m.builderDanger(w, w.Self.Pos); reason != "Hunger is below the minimum" {
		t.Fatalf("flying must still respect the hunger floor, got %q", reason)
	}
}

func TestBuilderConfigReachAndBatchDefaultsAndBounds(t *testing.T) {
	w, _ := builderTestWorld()
	old := DefaultBuilderConfig()
	old.Reach, old.BlocksPerTick, old.LineOfSight = 0, 0, false // a job saved before these existed
	old.Anchor = mcstructure.Pos{X: 2, Y: 64}
	b := fixtureManagedBuilder(w, old)
	if b.reach.Value != builderDefaultReach || b.blocksPerTick.Value != builderDefaultBatch || b.lineOfSight.Value {
		t.Fatalf("old job got reach %.1f batch %d sight %v", b.reach.Value, b.blocksPerTick.Value, b.lineOfSight.Value)
	}
	for _, bad := range []func(*BuilderConfig){
		func(c *BuilderConfig) { c.Reach = builderMaxReach + 0.5 },
		func(c *BuilderConfig) { c.Reach = 1 },
		func(c *BuilderConfig) { c.BlocksPerTick = builderMaxBatch + 1 },
		func(c *BuilderConfig) { c.BlocksPerTick = -1 },
	} {
		c := DefaultBuilderConfig()
		bad(&c)
		if c.validate() == nil {
			t.Fatalf("accepted out-of-range config reach %.1f batch %d", c.Reach, c.BlocksPerTick)
		}
	}
	if d := DefaultBuilderConfig(); d.validate() != nil || !d.AirPlace || d.Interval != 1 {
		t.Fatalf("defaults must be valid with air place on and a 1 tick interval: %+v", d)
	}
}

func TestAutoBuilderCountsPlacementsThatLandAfterTheRefusalWindow(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	lower, upper, other := mcstructure.Pos{X: 3, Y: 66}, mcstructure.Pos{X: 3, Y: 67}, mcstructure.Pos{X: 2, Y: 66, Z: 1}
	m := floatingBuilder(w, "minecraft:cobblestone", lower, upper, other)
	m.delay.Value = 1
	w.Inventory[0] = item(10, 64)
	w.Self.Tick = 1
	m.OnClientPacket(ctx, w, authInput(w.Self.Pos, 1))
	if len(sentUses(ctx)) != 3 {
		t.Fatalf("want all 3 cells in one batch, got %d", len(sentUses(ctx)))
	}
	land := func(c mcstructure.Pos) {
		rid := grid.set(c.X, c.Y, c.Z, "minecraft:cobblestone", nil)
		m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{c.X, c.Y, c.Z}, NewBlockRuntimeID: rid})
	}
	echo := func(count uint16) {
		w.Inventory[0].Stack.Count = count
		m.OnServerPacket(ctx, w, &packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(w.Inventory)})
	}
	// The lower block lands and refreshes the upper cell as air; the upper result is a server tick late.
	land(lower)
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 67, 0}, NewBlockRuntimeID: mcstructure.HashBlockState("minecraft:air", nil)})
	echo(63)
	for tick := uint64(2); tick <= 1+builderRefusalWindowTicks; tick++ {
		w.Self.Tick = tick
		m.OnClientPacket(ctx, w, authInput(w.Self.Pos, tick))
	}
	if _, busy := m.places.inFlight[upper]; busy {
		t.Fatalf("the upper cell must be given up as refused once the window passes: %v", m.places.inFlight)
	}
	land(upper)
	echo(62)
	if m.placedCount != 2 {
		t.Fatalf("a block landing after the refusal window must still count, placed %d", m.placedCount)
	}
	if _, blocked := m.places.skipUntil[upper]; blocked || len(m.lateDrops) != 0 {
		t.Fatalf("a late landing must clear its retry state: backoff %v, late drops %v", m.places.skipUntil, m.lateDrops)
	}
	// The server holds 62 and still owes the answer for the third cell: the next use must carry 61.
	if got := m.places.uses.held(w, 0).Stack.Count; got != 61 {
		t.Fatalf("after the late landing the predicted held count must be 61, got %d (uses %+v)", got, m.places.uses)
	}
}

func TestAutoBuilderRollsOverToTheNextStackWithoutWaiting(t *testing.T) {
	var cells []mcstructure.Pos
	for x := int32(2); x <= 4; x++ {
		for z := int32(0); z <= 1; z++ {
			cells = append(cells, mcstructure.Pos{X: x, Y: 66, Z: z})
		}
	}
	for _, realm := range []bool{false, true} {
		w, _ := builderTestWorld()
		ctx := &fakeCtx{}
		m := floatingBuilder(w, "minecraft:cobblestone", cells...)
		m.delay.Value, m.realmSafe.Value = 1, realm
		w.Inventory[0], w.Inventory[1] = item(10, 2), item(10, 64)
		m.OnClientPacket(ctx, w, authInput(w.Self.Pos, 1))
		if uses := sentUses(ctx); len(uses) != 2 || uses[0].HotBarSlot != 0 || uses[1].HeldItem.Stack.Count != 1 {
			t.Fatalf("realm %v: want the 2-block stack used up first, got %+v", realm, uses)
		}
		// No echo yet: the ledger says slot 0 is empty, so the builder moves to slot 1 at once (on a
		// Realm right behind the batch that emptied it).
		var rest []protocol.UseItemTransactionData
		equipped := false
		for _, eq := range sentTo[*packet.MobEquipment](ctx.toServer) {
			equipped = equipped || eq.HotBarSlot == 1
		}
		// Realms spend one settle tick after equipping before using the new slot.
		for tick := uint64(2); tick <= 4 && len(rest) == 0; tick++ {
			ctx.toServer = nil
			m.OnClientPacket(ctx, w, authInput(w.Self.Pos, tick))
			for _, eq := range sentTo[*packet.MobEquipment](ctx.toServer) {
				equipped = equipped || eq.HotBarSlot == 1
			}
			rest = sentUses(ctx)
		}
		if !equipped || len(rest) != 4 {
			t.Fatalf("realm %v: want slot 1 equipped and the other 4 cells placed before any echo, equipped %v, placed %d", realm, equipped, len(rest))
		}
		for i, use := range rest {
			if use.HotBarSlot != 1 || use.HeldItem.Stack.Count != uint16(64-i) {
				t.Fatalf("realm %v: use %d must come from slot 1 with count %d, got slot %d count %d", realm, i, 64-i, use.HotBarSlot, use.HeldItem.Stack.Count)
			}
		}
	}
}
func TestAutoBuilderWaitsOneRoundTripBeforeCallingARefusal(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	first, later := mcstructure.Pos{X: 3, Y: 66}, mcstructure.Pos{X: 14, Y: 66}
	m := floatingBuilder(w, "minecraft:cobblestone", first, later)
	m.delay.Value = 1
	w.Inventory[0] = item(10, 64)
	start, past := w.Self.Pos, w.Self.Pos.Add(mgl32.Vec3{11, 0, 0}) // flying from one cell to the other
	step := func(tick uint64, eye mgl32.Vec3) {
		w.Self.Tick = tick
		ctx.toServer = nil
		m.OnClientPacket(ctx, w, authInput(eye, tick))
	}
	step(1, start)
	step(4, past)
	if _, busy := m.places.inFlight[later]; !busy {
		t.Fatalf("the second cell must be sent while the first is unanswered: in flight %v", m.places.inFlight)
	}
	// Five ticks of lag: the first block lands at tick 6 and the server refreshes the later cell as
	// air before the later cell's own answer can be back (sent at 4, due about tick 9).
	w.Self.Tick = 6
	rid := grid.set(first.X, first.Y, first.Z, "minecraft:cobblestone", nil)
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 66, 0}, NewBlockRuntimeID: rid})
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{14, 66, 0}, NewBlockRuntimeID: mcstructure.HashBlockState("minecraft:air", nil)})
	if m.roundTrip() != 5 {
		t.Fatalf("want the measured round trip of 5 ticks, got %d", m.roundTrip())
	}
	giveUp := uint64(4 + 5 + builderRefusalWindowTicks)
	for tick := uint64(7); tick < giveUp; tick++ {
		step(tick, past)
		if _, busy := m.places.inFlight[later]; !busy {
			t.Fatalf("tick %d: a neighbour's air refresh inside the round trip was taken as a refusal", tick)
		}
	}
	step(giveUp, past)
	if _, busy := m.places.inFlight[later]; busy {
		t.Fatalf("with no answer one round trip and the window after sending, the cell must count as refused")
	}
	if want := min(5+1, builderMaxPipeline) * m.blocksPerTick.Value; m.pipelineRoom() != want-len(m.places.inFlight) {
		t.Fatalf("a 5 tick round trip must allow %d placements in flight, room %d with %d in flight", want, m.pipelineRoom(), len(m.places.inFlight))
	}
}
func TestAutoBuilderKeepsUsingTheNewStackWhileTheOldOneIsUnanswered(t *testing.T) {
	var cells []mcstructure.Pos
	for x := int32(2); x <= 4; x++ {
		for z := int32(0); z <= 1; z++ {
			for y := int32(66); y <= 67; y++ {
				cells = append(cells, mcstructure.Pos{X: x, Y: y, Z: z})
			}
		}
	}
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	m := floatingBuilder(w, "minecraft:cobblestone", cells...)
	m.delay.Value, m.blocksPerTick.Value, m.layerMode.Value = 1, 4, "all"
	w.Inventory[0], w.Inventory[1] = item(10, 2), item(10, 64)
	var counts []uint16
	for tick := uint64(1); tick <= 3; tick++ {
		ctx.toServer = nil
		m.OnClientPacket(ctx, w, authInput(w.Self.Pos, tick))
		uses := sentUses(ctx)
		if tick == 3 && len(uses) == 0 {
			t.Fatalf("tick 3: with slot 0's two uses still unanswered the builder stalled instead of using slot 1 (in flight %d)", len(m.places.inFlight))
		}
		for _, use := range uses {
			if tick > 1 && use.HotBarSlot != 1 {
				t.Fatalf("tick %d: use from slot %d, want slot 1", tick, use.HotBarSlot)
			}
			counts = append(counts, use.HeldItem.Stack.Count)
		}
	}
	want := []uint16{2, 1, 64, 63, 62, 61}
	if len(counts) < len(want)+1 || !slices.Equal(counts[:len(want)], want) || counts[len(want)] != 60 {
		t.Fatalf("held counts sent %v, want %v then 60 and down", counts, want)
	}
}
func TestAutoBuilderRecoversTheCountAfterASilentlyLostUse(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	a, b, d := mcstructure.Pos{X: 3, Y: 66}, mcstructure.Pos{X: 2, Y: 66, Z: 1}, mcstructure.Pos{X: 14, Y: 66}
	m := floatingBuilder(w, "minecraft:cobblestone", a, b, d)
	m.delay.Value, m.blocksPerTick.Value = 1, 2
	w.Inventory[0] = item(10, 64)
	start, past := w.Self.Pos, w.Self.Pos.Add(mgl32.Vec3{11, 0, 0})
	w.Self.Tick = 1
	m.OnClientPacket(ctx, w, authInput(start, 1))
	if len(sentUses(ctx)) != 2 {
		t.Fatalf("want a and b in one batch, got %d", len(sentUses(ctx)))
	}
	// a lands; b is refused with no block refresh at all, so only the timeout ever frees it.
	rid := grid.set(a.X, a.Y, a.Z, "minecraft:cobblestone", nil)
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{a.X, a.Y, a.Z}, NewBlockRuntimeID: rid})
	server := uint16(63)
	echo := func() {
		w.Inventory[0].Stack.Count = server
		m.OnServerPacket(ctx, w, &packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(w.Inventory)})
	}
	echo()
	air := mcstructure.HashBlockState("minecraft:air", nil)
	var tries []uint16
	placed := false
	for tick := uint64(2); tick <= 30 && !placed; tick++ {
		w.Self.Tick = tick
		_ = m.OnTick(ctx, w)
		eye := start
		if tick >= 12 {
			eye = past // d comes into reach while b is still unanswered
		}
		ctx.toServer = nil
		in := authInput(eye, tick)
		m.OnClientPacket(ctx, w, in)
		for _, pos := range placedCells(ctx, in) {
			if pos != (protocol.BlockPos{d.X, d.Y, d.Z}) {
				continue
			}
			use, onInput := in.ItemInteractionData.Value()
			if !onInput {
				use = sentUses(ctx)[0]
			}
			tries = append(tries, use.HeldItem.Stack.Count)
			if use.HeldItem.Stack.Count != server {
				// BDS refuses a wrong count and re-sends the cell as it was.
				m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: pos, NewBlockRuntimeID: air})
				echo()
				continue
			}
			rid := grid.set(d.X, d.Y, d.Z, "minecraft:cobblestone", nil)
			m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: pos, NewBlockRuntimeID: rid})
			server--
			echo()
			placed = true
		}
	}
	if !placed {
		t.Fatalf("d was never placed: every try carried a stale count %v while the server held 63", tries)
	}
}
func TestAutoBuilderKeepsClicksInTheServersReachAfterACorrection(t *testing.T) {
	cell := mcstructure.Pos{X: 5, Y: 66}
	run := func(correct bool) (placedAt uint64) {
		w, _ := builderTestWorld()
		ctx := &fakeCtx{}
		m := floatingBuilder(w, "minecraft:cobblestone", cell)
		m.delay.Value = 1
		w.Inventory[0] = item(10, 64)
		eye := w.Self.Pos // about 5 blocks from the cell: inside the 6 block reach
		away := eye.Add(mgl32.Vec3{-10, 0, 0})
		w.Self.Tick = 1
		m.OnClientPacket(ctx, w, authInput(away, 1))
		if correct {
			// The server had the player 3 blocks further from the cell than the client claimed.
			m.OnServerPacket(ctx, w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
				Position: away.Add(mgl32.Vec3{-3, 0, 0}), Tick: 1})
		}
		for tick := uint64(2); tick < 2+builderDriftTicks+2; tick++ {
			w.Self.Tick = tick
			ctx.toServer = nil
			in := authInput(eye, tick)
			m.OnClientPacket(ctx, w, in)
			if len(placedCells(ctx, in)) > 0 {
				return tick
			}
		}
		return 0
	}
	if got := run(false); got != 2 {
		t.Fatalf("without a correction the cell is in reach at once, placed at tick %d", got)
	}
	got := run(true)
	if got != 0 && got < 1+builderDriftTicks {
		t.Fatalf("the server has the player 8 blocks away, so the click would be refused; placed at tick %d", got)
	}
	if got == 0 {
		t.Fatalf("once the correction is old the cell must be placed again")
	}
}
