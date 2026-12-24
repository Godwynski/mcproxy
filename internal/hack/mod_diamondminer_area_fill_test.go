package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func areaFillTestWorld(eye mgl32.Vec3, blocks map[protocol.BlockPos]string) *World {
	w := boreTestWorld(eye, 0, blocks)
	w.Self.Dimension = packet.DimensionOverworld
	w.Self.Health = 20
	w.Self.Hunger = 20
	return w
}

func TestAreaMinePlugsLavaAndWaterWithoutWallingDryCave(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	// Solid floor under player and box (0..3, y=64..66, z=0..3).
	for x := int32(-1); x <= 4; x++ {
		for z := int32(-1); z <= 4; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:cobblestone"
		}
	}
	// Interior lava at (2, 64, 0) and bordering water at (2, 64, -1); dry cave air at (1, 64, -1).
	blocks[protocol.BlockPos{2, 64, 0}] = "minecraft:lava"
	blocks[protocol.BlockPos{2, 64, -1}] = "minecraft:water"
	blocks[protocol.BlockPos{1, 64, -1}] = "minecraft:air"

	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)
	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 3, Y: 66, Z: 3}, packet.DimensionOverworld)
	m.area.active = true
	m.area.fill.reset()

	cands := m.areaCollectPlacements(w, w.Self.Pos, miner.Pos{X: 0, Y: 64, Z: 0})
	got := map[protocol.BlockPos]bool{}
	for _, c := range cands {
		got[c.pos] = true
	}
	if !got[protocol.BlockPos{2, 64, 0}] {
		t.Fatalf("expected interior lava (2,64,0) to be queued for plugging, got %v", got)
	}
	if !got[protocol.BlockPos{2, 64, -1}] {
		t.Fatalf("expected bordering water (2,64,-1) to be queued for plugging, got %v", got)
	}
	if got[protocol.BlockPos{1, 64, -1}] {
		t.Fatalf("dry cave air outside box (1,64,-1) must NEVER be walled off, got %v", got)
	}
}

func TestAreaMineBuildsFullFloorAndWalkableBridge(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:cobblestone", // player standing block
		{1, 63, 0}: "minecraft:air",         // hollow cave hole in bottom floor (y = a.min.Y - 1)
		{2, 63, 0}: "minecraft:air",         // chained floor hole
		{8, 63, 0}: "minecraft:air",         // far floor hole out of reach
		{7, 63, 0}: "minecraft:cobblestone", // standable neighbor next to far hole
	}
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)
	ctx := &fakeCtx{}
	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 8, Y: 65, Z: 2}, packet.DimensionOverworld)
	m.area.active = true
	m.area.fill.reset()
	w.Self.HeldSlot = 1 // hold filler block

	// First tick places into (1,63,0) and chains (2,63,0).
	handled := m.areaStepFill(ctx, w, authInput(w.Self.Pos, 1), miner.Pos{X: 0, Y: 64, Z: 0})
	if !handled {
		t.Fatalf("expected areaStepFill to place floor bridge blocks")
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) < 2 {
		t.Fatalf("expected at least 2 chained floor placements, got %d", len(txs))
	}

	// Out-of-reach floor hole at (8,63,0) yields a walk goal at standable neighbor (7,64,0).
	goals := m.areaFillWalkGoals(w, miner.Pos{X: 0, Y: 64, Z: 0})
	if len(goals) == 0 {
		t.Fatalf("expected areaFillWalkGoals to target remaining floor hole")
	}
}

func TestAreaMineDownCommandShiftsDeeperAndStarts(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	for x := int32(0); x <= 2; x++ {
		for z := int32(0); z <= 2; z++ {
			for y := int32(55); y <= 63; y++ {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:stone"
			}
		}
	}
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)
	ctx := &fakeCtx{}
	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 2, Y: 66, Z: 2}, packet.DimensionOverworld)

	// Shift 2 levels down -> Y = 62..63 and start immediately.
	if err := m.areaCommand(ctx, w, []string{"down", "2"}); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled() || !m.area.active {
		t.Fatalf("expected .miner area down 2 to start Area Mine, said=%v", ctx.saidCopy())
	}
	if m.area.min != (miner.Pos{X: 0, Y: 62, Z: 0}) || m.area.max != (miner.Pos{X: 2, Y: 63, Z: 2}) {
		t.Fatalf("shifted box = %v..%v, want (0,62,0)..(2,63,2)", m.area.min, m.area.max)
	}

	// Shift 1 more level down -> Y = 61..61.
	if err := m.areaCommand(ctx, w, []string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if m.area.min.Y != 61 || m.area.max.Y != 61 {
		t.Fatalf("second down shift = Y %d..%d, want 61..61", m.area.min.Y, m.area.max.Y)
	}

	// Reject invalid depth.
	ctx.said = nil
	_ = m.areaCommand(ctx, w, []string{"down", "0"})
	if !strings.Contains(strings.Join(ctx.saidCopy(), " "), "1 to 64 blocks") {
		t.Fatalf("expected usage error on down 0, got %v", ctx.saidCopy())
	}
}

func TestAreaMineFallingGravelAndNonPickToolPreservesPickaxe(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{1, 64, 0}:  "minecraft:stone",
		{1, 65, 0}:  "minecraft:gravel", // falling block directly overhead
		{2, 64, 0}:  "minecraft:lava",   // adjacent lava (plugged when areaPlugFluids=true + filler present)
		{1, 63, 0}:  "minecraft:stone",
		{0, 64, 0}:  "minecraft:air",
		{1, 64, 1}:  "minecraft:stone",
		{1, 64, -1}: "minecraft:stone",
	}
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)
	w.Inventory[0] = item(2, 1) // diamond_pickaxe
	w.Inventory[1] = boreBlockItem(3, 64)
	for s := 2; s < 9; s++ {
		w.Inventory[s] = protocol.ItemInstance{}
	}
	w.Self.HeldSlot = 0

	m := NewDiamondMiner()
	m.area.active = true
	if !m.safeToDig(w, miner.Pos{X: 1, Y: 64, Z: 0}) {
		t.Fatalf("expected Area Mine to allow digging under falling gravel and beside pluggable lava")
	}

	// Non-pickaxe block (dirt/gravel) without a shovel on hotbar must pick empty/non-tool slot, not pickaxe slot 0.
	slot, ok := m.toolSlotFor(w, "minecraft:gravel", miner.Falling)
	if !ok || slot == 0 {
		t.Fatalf("toolSlotFor(gravel) = (%d, %v), want non-pickaxe slot != 0", slot, ok)
	}
}

func TestAreaMineRestocksFillerFromMainInventory(t *testing.T) {
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, map[protocol.BlockPos]string{})
	w.Inventory[0] = item(2, 1)
	for s := 1; s < 9; s++ {
		w.Inventory[s] = protocol.ItemInstance{}
	}
	w.Inventory[12] = boreBlockItem(3, 64) // netherrack in main inventory

	m := NewDiamondMiner()
	m.area.active = true
	src, ok := m.areaNeedsFillerRestock(w)
	if !ok || src != 12 {
		t.Fatalf("areaNeedsFillerRestock = (%d, %v), want (12, true)", src, ok)
	}
}

func TestAreaMineKeysModePlugsWaterTopDownFromBorder(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:stone",
		{1, 63, 0}: "minecraft:stone",
		{2, 63, 0}: "minecraft:stone",
		{3, 63, 0}: "minecraft:stone",
		{3, 64, 0}: "minecraft:stone",
		// Water spilling in from border (3,65,0) down to (2,65,0) and (2,64,0).
		{3, 65, 0}: "minecraft:water",
		{2, 65, 0}: "minecraft:flowing_water",
		{2, 64, 0}: "minecraft:flowing_water",
	}
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)

	m := NewDiamondMiner()
	_ = m.moveMode.Set("keys")
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 2, Y: 65, Z: 0}, 0)
	m.area.active = true

	if !m.areaPlugFluidsEnabled() || !m.areaFillFloorEnabled() {
		t.Fatalf("expected areaPlugFluids and areaFillFloor enabled in keys mode")
	}

	cands := m.areaCollectPlacements(w, w.Self.Pos, miner.Pos{X: 0, Y: 64, Z: 0})
	if len(cands) < 1 {
		t.Fatalf("expected at least 1 water placement, got %d (%+v)", len(cands), cands)
	}
	// Border source (3,65,0) must be prioritized first; interior flowing water is skipped while source is plugged.
	if cands[0].pos != (protocol.BlockPos{3, 65, 0}) {
		t.Fatalf("first water plug = %v, want border source (3,65,0)", cands[0].pos)
	}
	for _, c := range cands {
		if c.pos == (protocol.BlockPos{2, 65, 0}) || c.pos == (protocol.BlockPos{2, 64, 0}) {
			t.Fatalf("should not waste blocks plugging interior flowing water %v while border source is plugged", c.pos)
		}
	}
}

func TestAreaMineKillsWaterSourceHoldsPlugWhileWetThenMinesBackOut(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:stone",
		{1, 63, 0}: "minecraft:stone",
		{2, 63, 0}: "minecraft:stone",
		{3, 63, 0}: "minecraft:stone",
		{4, 63, 0}: "minecraft:stone",
		{2, 64, 0}: "minecraft:water",         // interior source 1
		{3, 64, 0}: "minecraft:water",         // adjacent source 2 (2-block pool)
		{1, 64, 0}: "minecraft:flowing_water", // flowing toward player
	}
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)

	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 4, Y: 65, Z: 0}, 0)
	m.area.active = true
	m.area.fill.ensureInit()

	// Collect placements: only the two source blocks (2,64,0) and (3,64,0), NOT flowing (1,64,0).
	cands := m.areaCollectPlacements(w, w.Self.Pos, miner.Pos{X: 0, Y: 64, Z: 0})
	if len(cands) != 2 {
		t.Fatalf("expected 2 source placements, got %d (%+v)", len(cands), cands)
	}
	for _, c := range cands {
		if c.pos == (protocol.BlockPos{1, 64, 0}) {
			t.Fatalf("should not plug flowing water (1,64,0) while source blocks exist")
		}
	}

	// Simulate placing cobble on source (2,64,0); while neighbor (3,64,0) is still water, hold plug intact.
	pos1 := protocol.BlockPos{2, 64, 0}
	mpos1 := miner.Pos{X: 2, Y: 64, Z: 0}
	m.area.fill.places.send(pos1, 1, 1, borePlaceMeta{wasLava: true})
	blocks[pos1] = "minecraft:cobblestone"
	m.areaReapFillInFlight(w, 2)

	if !m.area.fill.plugged[mpos1] {
		t.Fatalf("expected interior fluid plug %v tracked in plugged map", mpos1)
	}
	if m.areaSafeToDig(w, mpos1) {
		t.Fatalf("expected areaSafeToDig(%v) = false while adjacent water still exists (prevents 2x2 regen)", mpos1)
	}

	// Once adjacent water clears, the temporary plug becomes safe to mine back out.
	blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:air"
	blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
	if !m.areaSafeToDig(w, mpos1) {
		t.Fatalf("expected areaSafeToDig(%v) = true once adjacent water is gone", mpos1)
	}
}

func TestAreaMineUrgentFluidWalkGoalTargetsDistantWaterSource(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	for x := int32(0); x <= 10; x++ {
		blocks[protocol.BlockPos{x, 63, 0}] = "minecraft:stone"
		blocks[protocol.BlockPos{x, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{x, 65, 0}] = "minecraft:air"
	}
	blocks[protocol.BlockPos{8, 64, 0}] = "minecraft:water" // distant source 8 blocks away
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, blocks)

	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 10, Y: 65, Z: 0}, 0)
	m.area.active = true
	goals := m.areaUrgentFluidWalkGoals(w, miner.Pos{X: 0, Y: 64, Z: 0})
	if len(goals) != 1 || goals[0] != (miner.Pos{X: 7, Y: 64, Z: 0}) {
		t.Fatalf("areaUrgentFluidWalkGoals = %v, want [(7,64,0)]", goals)
	}
}

// Out of stone, Area Mine used to floor caves with whatever full block was held or stocked.
func TestAreaMineNeverUsesValuablesOrStorageAsFloor(t *testing.T) {
	w := areaFillTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, map[protocol.BlockPos]string{})
	for i := range w.Inventory {
		w.Inventory[i] = protocol.ItemInstance{}
	}
	give := func(slot int, id int32, name string, count uint16) {
		w.ItemNames[id] = "minecraft:" + name
		w.Inventory[slot] = boreBlockItem(id, count)
	}
	give(0, 901, "diamond_block", 64)
	give(1, 902, "white_shulker_box", 1)
	give(2, 903, "crafting_table", 5)
	give(9, 904, "chest", 20)
	give(10, 905, "oak_planks", 64)
	m := NewDiamondMiner()
	m.area.active = true
	if areaHasAnyFiller(w, nil) {
		t.Fatalf("filler found: hotbar %d, inventory %d", areaFillerSlot(w, nil), areaMainFillerSlot(w))
	}
	if src, ok := m.areaNeedsFillerRestock(w); ok {
		t.Fatalf("restocks slot %d", src)
	}

	give(4, 906, "cobblestone", 3)
	give(5, 907, "end_stone", 40)
	give(11, 908, "dirt", 12)
	if got := areaFillerSlot(w, nil); got != 5 {
		t.Fatalf("hotbar filler = %d, want the biggest stack (5)", got)
	}
	w.Self.HeldSlot = 4
	if got := areaFillerSlot(w, nil); got != 4 {
		t.Fatalf("hotbar filler = %d, want the held stack (4)", got)
	}
	if got := areaMainFillerSlot(w); got != 11 {
		t.Fatalf("inventory filler = %d, want 11", got)
	}
}

// Standing over an empty room, Area Mine used to floor a 7×7 patch and then dig it all up again.
func TestAreaMineLaysOnlyTheFloorItNeeds(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	for x := int32(-6); x <= 6; x++ {
		for z := int32(-6); z <= 6; z++ {
			blocks[protocol.BlockPos{x, 69, z}] = "minecraft:air"
		}
	}
	blocks[protocol.BlockPos{0, 69, 0}] = "minecraft:stone"
	w := areaFillTestWorld(mgl32.Vec3{0.5, 70 + EyeHeight, 0.5}, blocks)
	m := NewDiamondMiner()
	m.area.setCorners(miner.Pos{X: -6, Y: 60, Z: -6}, miner.Pos{X: 6, Y: 72, Z: 6}, packet.DimensionOverworld)
	m.area.active = true
	m.area.fill.reset()
	feet := miner.Pos{Y: 70}

	span := func() (n int, far int32) {
		got := m.areaCollectPlacements(w, w.Self.Pos, feet)
		for _, c := range got {
			far = max(far, absInt32(c.pos[0]), absInt32(c.pos[2]))
		}
		return len(got), far
	}
	if n, _ := span(); n != 0 {
		t.Fatalf("lays %d blocks inside the box, which it would only have to dig out again", n)
	}
	m.consecutiveFailures = 1 // no way across: bridge further
	if n, far := span(); far != 3 || n < 24 {
		t.Fatalf("after a failed route it lays %d blocks up to %d away, want 3", n, far)
	}
	hole := miner.Pos{X: 1, Y: 69} // the way down goes through here
	m.plan = miner.Plan{Steps: []miner.Step{{Feet: hole, Kind: miner.Down, Dir: miner.Pos{X: 1}}}}
	m.planKind = minerPlanOre
	for _, c := range m.areaCollectPlacements(w, w.Self.Pos, feet) {
		if c.pos == (protocol.BlockPos{hole.X, hole.Y, hole.Z}) {
			t.Fatal("fills the cell the route goes through")
		}
	}
	m.plan, m.planKind, m.consecutiveFailures = miner.Plan{}, minerPlanNone, 0
	m.area.min.Y = 70 // the floor under the box stays, so all of it in reach is laid
	if n, far := span(); far != 4 || n < 24 {
		t.Fatalf("lays %d blocks up to %d away under the box, want all in reach", n, far)
	}
	m.areaFillFloor.Value = false
	if got := m.areaCollectPlacements(w, w.Self.Pos, feet); len(got) != 0 {
		t.Fatalf("Area Fill Floor is off, but it lays %d blocks", len(got))
	}
}
