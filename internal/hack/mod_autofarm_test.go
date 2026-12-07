package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type fakeBlock struct {
	name   string
	states map[string]any
}

func farmTestWorld(blocks map[protocol.BlockPos]fakeBlock) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:cobblestone", RuntimeID: 1},
			{Name: "minecraft:wheat_seeds", RuntimeID: 2},
			{Name: "minecraft:carrot", RuntimeID: 3},
			{Name: "minecraft:potato", RuntimeID: 4},
			{Name: "minecraft:beetroot_seeds", RuntimeID: 5},
			{Name: "minecraft:nether_wart", RuntimeID: 6},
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

func TestAutoFarmMaturityChecks(t *testing.T) {
	cases := []struct {
		name   string
		states map[string]any
		want   bool
	}{
		{"minecraft:wheat", map[string]any{"growth": int32(7)}, true},
		{"minecraft:wheat", map[string]any{"growth": int32(6)}, false},
		{"minecraft:carrots", map[string]any{"growth": int32(7)}, true},
		{"minecraft:carrots", map[string]any{"growth": int32(5)}, false},
		{"minecraft:potatoes", map[string]any{"growth": int32(7)}, true},
		{"minecraft:potatoes", map[string]any{"growth": int32(0)}, false},
		{"minecraft:beetroot", map[string]any{"growth": int32(3)}, true},
		{"minecraft:beetroot", map[string]any{"growth": int32(2)}, false},
		{"minecraft:nether_wart", map[string]any{"age": int32(3)}, true},
		{"minecraft:nether_wart", map[string]any{"age": int32(2)}, false},
		{"minecraft:wheat", nil, false},
		{"minecraft:stone", map[string]any{"growth": int32(7)}, false},
	}

	for _, tc := range cases {
		blocks := map[protocol.BlockPos]fakeBlock{
			{1, 64, 0}: {name: tc.name, states: tc.states},
		}
		w := farmTestWorld(blocks)
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoFarm()})
		if err := m.SetEnabled("autofarm", true); err != nil {
			t.Fatal(err)
		}

		pk, _ := m.HandleClient(authInput(w.Self.Pos, 1))
		out := pk.(*packet.PlayerAuthInput)
		actions, has := out.BlockActions.Value()
		got := has && len(actions) > 0
		if got != tc.want {
			t.Errorf("%s %v: harvested=%v, want %v", tc.name, tc.states, got, tc.want)
		}
		if got {
			if !out.InputData.Load(packet.InputFlagPerformBlockActions) {
				t.Errorf("%s: InputFlagPerformBlockActions not set", tc.name)
			}
			if actions[0].Action != protocol.PlayerActionStartBreak || actions[0].BlockPos != (protocol.BlockPos{1, 64, 0}) {
				t.Errorf("%s: unexpected first action %+v", tc.name, actions[0])
			}
		}
	}
}

func TestAutoFarmReachLimit(t *testing.T) {
	// Eye at (0.5, 65.62, 0.5). Block (6, 64, 0) center is ~5.7 away (> 4.5).
	blocks := map[protocol.BlockPos]fakeBlock{
		{6, 64, 0}: {name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}},
	}
	w := farmTestWorld(blocks)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoFarm()})
	_ = m.SetEnabled("autofarm", true)
	_ = m.Set("autofarm", "radius", "4.5")

	pk, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	out := pk.(*packet.PlayerAuthInput)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("harvested out-of-reach crop: %+v", actions)
	}

	// Block (3, 64, 0) center is ~3.2 away (within 4.5, outside radius 2).
	blocks[protocol.BlockPos{3, 64, 0}] = fakeBlock{name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}}
	_ = m.Set("autofarm", "radius", "2")
	pk, _ = m.HandleClient(authInput(w.Self.Pos, 2))
	out = pk.(*packet.PlayerAuthInput)
	if actions, ok := out.BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatalf("harvested crop outside configured radius: %+v", actions)
	}

	_ = m.Set("autofarm", "radius", "4")
	pk, _ = m.HandleClient(authInput(w.Self.Pos, 3))
	out = pk.(*packet.PlayerAuthInput)
	if actions, ok := out.BlockActions.Value(); !ok || len(actions) == 0 || actions[0].BlockPos != (protocol.BlockPos{3, 64, 0}) {
		t.Fatalf("expected harvest at (3,64,0), got %+v", actions)
	}
}

func TestAutoFarmPacingAndReplant(t *testing.T) {
	blocks := map[protocol.BlockPos]fakeBlock{
		{1, 63, 0}: {name: "minecraft:farmland", states: map[string]any{"moisturized_amount": int32(7)}},
		{1, 64, 0}: {name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}},
	}
	w := farmTestWorld(blocks)
	w.Inventory[0] = item(1, 64) // cobblestone
	w.Inventory[2] = item(2, 16) // wheat_seeds
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoFarm()})
	_ = m.SetEnabled("autofarm", true) // default delay=4, replant=true

	// Tick 1: harvests wheat.
	pk, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	out := pk.(*packet.PlayerAuthInput)
	if actions, ok := out.BlockActions.Value(); !ok || len(actions) == 0 {
		t.Fatal("tick 1: expected harvest action")
	}
	// Simulate block broken -> air above farmland.
	blocks[protocol.BlockPos{1, 64, 0}] = fakeBlock{name: "minecraft:air"}

	// Ticks 2, 3, 4: must respect delay=4 (no replant yet).
	for tick := uint64(2); tick <= 4; tick++ {
		pk, _ = m.HandleClient(authInput(w.Self.Pos, tick))
		out = pk.(*packet.PlayerAuthInput)
		if _, ok := out.ItemInteractionData.Value(); ok {
			t.Fatalf("tick %d: replanted too early (delay=4)", tick)
		}
	}

	// Tick 5: replants on farmland top face, switching to slot 2.
	pk, _ = m.HandleClient(authInput(w.Self.Pos, 5))
	out = pk.(*packet.PlayerAuthInput)
	inter, ok := out.ItemInteractionData.Value()
	if !ok || !out.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatal("tick 5: expected UseItem ClickBlock replant")
	}
	if inter.ActionType != protocol.UseItemActionClickBlock || inter.BlockPosition != (protocol.BlockPos{1, 63, 0}) || inter.BlockFace != 1 {
		t.Fatalf("tick 5: unexpected interaction %+v", inter)
	}
	if inter.HotBarSlot != 2 || w.Self.HeldSlot != 2 {
		t.Fatalf("tick 5: expected seed slot 2, got interaction=%d held=%d", inter.HotBarSlot, w.Self.HeldSlot)
	}

	// Tick 6: restores original slot 0.
	m.HandleClient(authInput(w.Self.Pos, 6))
	if w.Self.HeldSlot != 0 {
		t.Fatalf("tick 6: expected HeldSlot restored to 0, got %d", w.Self.HeldSlot)
	}
}

func TestAutoFarmDisabledAndUnknownBlocks(t *testing.T) {
	blocks := map[protocol.BlockPos]fakeBlock{
		{1, 64, 0}: {name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}},
	}
	w := farmTestWorld(blocks)
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoFarm()})

	// Disabled: nothing happens.
	pk, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	if actions, ok := pk.(*packet.PlayerAuthInput).BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatal("disabled autofarm acted")
	}

	// Enabled with unknown blocks (no BlockAt/BlockStateAt): nothing happens.
	w.BlockAt = nil
	w.BlockStateAt = nil
	_ = m.SetEnabled("autofarm", true)
	pk, _ = m.HandleClient(authInput(w.Self.Pos, 2))
	if actions, ok := pk.(*packet.PlayerAuthInput).BlockActions.Value(); ok && len(actions) > 0 {
		t.Fatal("autofarm acted on unknown blocks")
	}
}
