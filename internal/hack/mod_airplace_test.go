package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func airPlaceInput(eye mgl32.Vec3, pitch, yaw float32, action uint32, blockRID int32) *packet.PlayerAuthInput {
	p := authInput(eye, 1)
	p.Pitch, p.Yaw = pitch, yaw
	p.InputData.Set(packet.InputFlagPerformItemInteraction)
	held := item(5, 64)
	held.Stack.BlockRuntimeID = blockRID
	p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
		ActionType: action, HotBarSlot: 0, HeldItem: held, Position: eye,
	})
	return p
}

func enabledAirPlace(t *testing.T, w *World) *AirPlace {
	t.Helper()
	m := NewAirPlace()
	if err := m.OnEnable(&fakeCtx{}, w); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAirPlace_RewritesClickAirToTargetCell(t *testing.T) {
	w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"})
	m := enabledAirPlace(t, w)
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	// yaw 0 = +Z, pitch 0 = level: 3 blocks ahead of eye (y 65.62) is cell (0,65,3).
	out, drop := m.OnClientPacket(&fakeCtx{}, w, airPlaceInput(eye, 0, 0, protocol.UseItemActionClickAir, 7))
	if drop {
		t.Fatal("packet dropped")
	}
	use, ok := out.(*packet.PlayerAuthInput).ItemInteractionData.Value()
	if !ok || use.ActionType != protocol.UseItemActionClickBlock || use.BlockPosition != (protocol.BlockPos{0, 65, 3}) || use.BlockFace != 1 {
		t.Fatalf("got %+v", use)
	}
}

func TestAirPlace_DistanceSetting(t *testing.T) {
	w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 5}: "minecraft:air"})
	m := enabledAirPlace(t, w)
	m.distance.Value = 5
	out, _ := m.OnClientPacket(&fakeCtx{}, w, airPlaceInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 0, 0, protocol.UseItemActionClickAir, 7))
	if use, _ := out.(*packet.PlayerAuthInput).ItemInteractionData.Value(); use.BlockPosition != (protocol.BlockPos{0, 65, 5}) {
		t.Fatalf("got %v", use.BlockPosition)
	}
}

func TestAirPlace_LeavesOtherInteractionsAlone(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	cases := map[string]struct {
		blocks   map[protocol.BlockPos]string
		pitch    float32
		action   uint32
		blockRID int32
	}{
		"non-block item":      {map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"}, 0, protocol.UseItemActionClickAir, 0},
		"already click block": {map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"}, 0, protocol.UseItemActionClickBlock, 7},
		"target is solid":     {map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:stone"}, 0, protocol.UseItemActionClickAir, 7},
		"target unloaded":     {nil, 0, protocol.UseItemActionClickAir, 7},
		// distance 1 straight down from eye 65.62 lands in the feet/head column.
		"inside player": {map[protocol.BlockPos]string{{0, 64, 0}: "minecraft:air"}, 90, protocol.UseItemActionClickAir, 7},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := torchTestWorld(c.blocks)
			m := enabledAirPlace(t, w)
			m.distance.Value = 1
			if c.pitch == 0 {
				m.distance.Value = 3
			}
			in := airPlaceInput(eye, c.pitch, 0, c.action, c.blockRID)
			before, _ := in.ItemInteractionData.Value()
			out, _ := m.OnClientPacket(&fakeCtx{}, w, in)
			after, _ := out.(*packet.PlayerAuthInput).ItemInteractionData.Value()
			if after.ActionType != before.ActionType || after.BlockPosition != before.BlockPosition {
				t.Fatalf("rewritten: %+v", after)
			}
		})
	}
}

func TestAirPlaceTarget_Directions(t *testing.T) {
	eye := mgl32.Vec3{0.5, 10.5, 0.5}
	for _, c := range []struct {
		pitch, yaw float32
		want       protocol.BlockPos
	}{
		{0, 90, protocol.BlockPos{-2, 10, 0}},  // west
		{0, 180, protocol.BlockPos{0, 10, -2}}, // north
		{-90, 0, protocol.BlockPos{0, 12, 0}},  // up
	} {
		if got := airPlaceTarget(eye, c.pitch, c.yaw, 2); got != c.want {
			t.Errorf("pitch %v yaw %v: got %v want %v", c.pitch, c.yaw, got, c.want)
		}
	}
}

func swingInput(eye mgl32.Vec3, pitch, yaw float32) *packet.PlayerAuthInput {
	p := authInput(eye, 1)
	p.Pitch, p.Yaw = pitch, yaw
	p.InputData.Set(packet.InputFlagMissedSwing)
	return p
}

func holdBlock(w *World, rid int32, count uint16) {
	w.Self.HeldSlot = 2
	held := item(5, count)
	held.Stack.BlockRuntimeID = rid
	w.Inventory[2] = held
}

func TestAirPlace_SwingAtAirWithBlockPlacesIt(t *testing.T) {
	w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"})
	holdBlock(w, 7, 10)
	m := enabledAirPlace(t, w)
	out, drop := m.OnClientPacket(&fakeCtx{}, w, swingInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 0, 0))
	if drop {
		t.Fatal("packet dropped")
	}
	p := out.(*packet.PlayerAuthInput)
	use, ok := p.ItemInteractionData.Value()
	if !ok || !p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatalf("no item interaction attached: ok=%v flag=%v", ok, p.InputData.Load(packet.InputFlagPerformItemInteraction))
	}
	if use.ActionType != protocol.UseItemActionClickBlock || use.BlockPosition != (protocol.BlockPos{0, 65, 3}) ||
		use.HotBarSlot != 2 || use.HeldItem.Stack.BlockRuntimeID != 7 || use.HeldItem.Stack.Count != 10 {
		t.Fatalf("got %+v", use)
	}
}

func TestAirPlace_SwingIgnoredWithoutBlockOrWhenTriggerIsUse(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	for name, setup := range map[string]func(w *World, m *AirPlace){
		"holding a non-block": func(w *World, m *AirPlace) { holdBlock(w, 0, 1) },
		"empty stack":         func(w *World, m *AirPlace) { holdBlock(w, 7, 0) },
		"trigger use only":    func(w *World, m *AirPlace) { holdBlock(w, 7, 5); _ = m.trigger.Set("use") },
		"target is solid": func(w *World, m *AirPlace) {
			holdBlock(w, 7, 5)
			w.BlockAt = func(x, y, z int32) (string, bool) { return "minecraft:stone", true }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"})
			m := enabledAirPlace(t, w)
			setup(w, m)
			out, _ := m.OnClientPacket(&fakeCtx{}, w, swingInput(eye, 0, 0))
			p := out.(*packet.PlayerAuthInput)
			if _, ok := p.ItemInteractionData.Value(); ok || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
				t.Fatal("placed when it should not")
			}
		})
	}
}

func TestAirPlace_TriggerSwingOnlyLeavesClickAirAlone(t *testing.T) {
	w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"})
	m := enabledAirPlace(t, w)
	_ = m.trigger.Set("swing")
	out, _ := m.OnClientPacket(&fakeCtx{}, w, airPlaceInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 0, 0, protocol.UseItemActionClickAir, 7))
	if use, _ := out.(*packet.PlayerAuthInput).ItemInteractionData.Value(); use.ActionType != protocol.UseItemActionClickAir {
		t.Fatalf("ClickAir rewritten with trigger=swing: %+v", use)
	}
}

func TestAirPlace_RewritesInventoryTransactionClickAir(t *testing.T) {
	w := torchTestWorld(map[protocol.BlockPos]string{{0, 65, 3}: "minecraft:air"})
	w.Self.Pitch, w.Self.Yaw = 0, 0
	m := enabledAirPlace(t, w)
	held := item(5, 64)
	held.Stack.BlockRuntimeID = 7
	use := &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir, HotBarSlot: 1, HeldItem: held,
		Position: mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}}
	out, drop := m.OnClientPacket(&fakeCtx{}, w, &packet.InventoryTransaction{TransactionData: use})
	if drop {
		t.Fatal("dropped")
	}
	got := out.(*packet.InventoryTransaction).TransactionData.(*protocol.UseItemTransactionData)
	if got.ActionType != protocol.UseItemActionClickBlock || got.BlockPosition != (protocol.BlockPos{0, 65, 3}) || got.HotBarSlot != 1 {
		t.Fatalf("got %+v", got)
	}
}
