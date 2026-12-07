package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func torchTestWorld(blocks map[protocol.BlockPos]string) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 1},
			{Name: "minecraft:torch", RuntimeID: 2},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		return name, ok
	}
	return w
}

func flatFloor(minX, maxX, minZ, maxZ int32) map[protocol.BlockPos]string {
	blocks := map[protocol.BlockPos]string{}
	for x := minX; x <= maxX; x++ {
		for z := minZ; z <= maxZ; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:stone"
			blocks[protocol.BlockPos{x, 64, z}] = "minecraft:air"
		}
	}
	return blocks
}

func TestAutoTorchSpacingAndSlotRestore(t *testing.T) {
	blocks := flatFloor(-2, 20, -2, 2)
	w := torchTestWorld(blocks)
	w.Inventory[0] = item(1, 1)  // diamond_pickaxe
	w.Inventory[4] = item(2, 64) // torch
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTorch()})
	_ = m.SetEnabled("autotorch", true) // default spacing = 8

	// Walk 1 block per tick from x=0.5 to x=7.5 (7 blocks walked < 8): no torch yet.
	for step := 0; step <= 7; step++ {
		pos := mgl32.Vec3{float32(step) + 0.5, 64 + EyeHeight, 0.5}
		pk, _ := m.HandleClient(authInput(pos, uint64(step+1)))
		if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
			t.Fatalf("step %d: placed torch before spacing=8", step)
		}
	}

	// Step 8 (x=8.5, 8 blocks walked): places torch on solid ground next to player, switches to slot 4.
	pos8 := mgl32.Vec3{8.5, 64 + EyeHeight, 0.5}
	pk, _ := m.HandleClient(authInput(pos8, 9))
	out := pk.(*packet.PlayerAuthInput)
	inter, ok := out.ItemInteractionData.Value()
	if !ok || !out.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatal("step 8: expected torch ClickBlock placement")
	}
	if inter.ActionType != protocol.UseItemActionClickBlock || inter.BlockFace != 1 {
		t.Fatalf("step 8: unexpected interaction %+v", inter)
	}
	if inter.HotBarSlot != 4 || w.Self.HeldSlot != 4 {
		t.Fatalf("step 8: expected slot 4, got interaction=%d held=%d", inter.HotBarSlot, w.Self.HeldSlot)
	}
	srvEq := sentTo[*packet.MobEquipment](ctx.toServer)
	if len(srvEq) != 1 || srvEq[0].HotBarSlot != 4 {
		t.Fatalf("step 8: expected MobEquipment to slot 4, got %+v", srvEq)
	}

	// Next tick restores original slot 0.
	ctx.toServer = nil
	m.HandleClient(authInput(pos8, 10))
	if w.Self.HeldSlot != 0 {
		t.Fatalf("after placement: expected HeldSlot restored to 0, got %d", w.Self.HeldSlot)
	}
	srvEq = sentTo[*packet.MobEquipment](ctx.toServer)
	if len(srvEq) != 1 || srvEq[0].HotBarSlot != 0 {
		t.Fatalf("after placement: expected MobEquipment back to slot 0, got %+v", srvEq)
	}

	// Custom spacing = 4: walk 4 more blocks -> places again.
	_ = m.Set("autotorch", "spacing", "4")
	for step := 9; step <= 11; step++ {
		pos := mgl32.Vec3{float32(step) + 0.5, 64 + EyeHeight, 0.5}
		pk, _ := m.HandleClient(authInput(pos, uint64(step+5)))
		if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
			t.Fatalf("step %d: placed torch before spacing=4", step)
		}
	}
	pk, _ = m.HandleClient(authInput(mgl32.Vec3{12.5, 64 + EyeHeight, 0.5}, 20))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); !ok {
		t.Fatal("step 12: expected second torch after walking 4 blocks")
	}
}

func TestAutoTorchRequiresSolidGroundAndAirAbove(t *testing.T) {
	blocks := flatFloor(-2, 10, -2, 2)
	// Replace ground at x=8 and its neighbors with water or blocked air above.
	for x := int32(7); x <= 9; x++ {
		for z := int32(-1); z <= 1; z++ {
			blocks[protocol.BlockPos{x, 64, z}] = "minecraft:stone" // no air above
		}
	}
	w := torchTestWorld(blocks)
	w.Inventory[1] = item(2, 64) // torch
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTorch()})
	_ = m.SetEnabled("autotorch", true)
	_ = m.Set("autotorch", "spacing", "2")

	m.HandleClient(authInput(mgl32.Vec3{6.5, 64 + EyeHeight, 0.5}, 1))
	pk, _ := m.HandleClient(authInput(mgl32.Vec3{8.5, 64 + EyeHeight, 0.5}, 2))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
		t.Fatal("placed torch when no neighbor had air above solid ground")
	}

	// Non-solid under feet (water): must not place.
	blocks[protocol.BlockPos{8, 63, 0}] = "minecraft:water"
	blocks[protocol.BlockPos{9, 64, 0}] = "minecraft:air"
	pk, _ = m.HandleClient(authInput(mgl32.Vec3{8.5, 64 + EyeHeight, 0.5}, 3))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
		t.Fatal("placed torch while standing over non-solid block")
	}
}

func TestAutoTorchDisabledAndUnknownBlocks(t *testing.T) {
	blocks := flatFloor(-2, 10, -2, 2)
	w := torchTestWorld(blocks)
	w.Inventory[1] = item(2, 64)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTorch()})
	_ = m.Set("autotorch", "spacing", "2")

	// Disabled: nothing happens.
	m.HandleClient(authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1))
	pk, _ := m.HandleClient(authInput(mgl32.Vec3{4.5, 64 + EyeHeight, 0.5}, 2))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
		t.Fatal("disabled autotorch placed a torch")
	}

	// Enabled with unknown blocks: nothing happens.
	w.BlockAt = nil
	_ = m.SetEnabled("autotorch", true)
	m.HandleClient(authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 3))
	pk, _ = m.HandleClient(authInput(mgl32.Vec3{4.5, 64 + EyeHeight, 0.5}, 4))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
		t.Fatal("autotorch placed a torch when blocks are unknown")
	}
}

func TestClickBlockNamesTheClickedBlock(t *testing.T) {
	w := torchTestWorld(flatFloor(-2, 2, -2, 2))
	pos := protocol.BlockPos{1, 63, 0}

	// Unwired (or uncached) lookup: runtime ID stays 0.
	p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
	if !injectClickBlock(w, p, pos, 0, item(2, 1)) {
		t.Fatal("click not injected")
	}
	if d, _ := p.ItemInteractionData.Value(); d.BlockRuntimeID != 0 {
		t.Fatalf("unknown block sent runtime ID %d", d.BlockRuntimeID)
	}

	// Cached: the click carries the server's runtime ID for that exact position.
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if (protocol.BlockPos{x, y, z}) == pos {
			return 0xC0FFEE, true
		}
		return 0, false
	}
	p = authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 2)
	injectClickBlock(w, p, pos, 0, item(2, 1))
	if d, _ := p.ItemInteractionData.Value(); d.BlockRuntimeID != 0xC0FFEE || d.BlockPosition != pos {
		t.Fatalf("click = %+v, want runtime ID 0xC0FFEE at %v", d, pos)
	}
}

// The miner owns the hotbar and the input packets while it runs; AutoTorch holds its torch until it stops.
func TestAutoTorchWaitsWhileTheMinerRuns(t *testing.T) {
	w := torchTestWorld(flatFloor(-2, 20, -2, 2))
	w.Inventory[0] = item(1, 1)
	w.Inventory[4] = item(2, 64)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTorch()})
	_ = m.SetEnabled("autotorch", true)
	w.Self.setToolJob(toolJobMiner, true)
	for step := 0; step <= 12; step++ {
		pk, _ := m.HandleClient(authInput(mgl32.Vec3{float32(step) + 0.5, 64 + EyeHeight, 0.5}, uint64(step+1)))
		if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok || w.Self.HeldSlot != 0 {
			t.Fatalf("step %d: placed a torch / switched slot while the miner runs", step)
		}
	}
	w.Self.setToolJob(toolJobMiner, false)
	pk, _ := m.HandleClient(authInput(mgl32.Vec3{13.5, 64 + EyeHeight, 0.5}, 14))
	if _, ok := pk.(*packet.PlayerAuthInput).ItemInteractionData.Value(); !ok {
		t.Fatalf("no torch once the miner stopped")
	}
}
