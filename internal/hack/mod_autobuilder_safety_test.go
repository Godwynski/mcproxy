package hack

import (
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoBuilderRejectsUnsafeVitalsAndOccludedClicks(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	m := NewAutoBuilder()
	classicPlacement(m)
	m.origin = mcstructure.Pos{X: 3, Y: 64}
	m.originDim, m.hasOrigin = w.Self.Dimension, true
	m.structure = &mcstructure.Structure{Size: [3]int32{1, 1, 1}, Blocks: []mcstructure.Block{
		{Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"},
	}}
	m.rebuildBlueprint()
	grid.set(3, 63, 0, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 8)
	grid.set(1, 65, 0, "minecraft:stone", nil)
	for i, condition := range []string{"wall", "hunger", "health", "creeper", "night", "lava"} {
		if i > 0 {
			delete(grid.blocks, mcstructure.Pos{X: 1, Y: 65})
		}
		w.Self.Hunger, w.Self.Health = 20, 20
		w.DayTime = 0
		clear(w.Entities)
		delete(grid.blocks, mcstructure.Pos{X: 0, Y: 63})
		switch condition {
		case "hunger":
			w.Self.Hunger = 1
		case "health":
			w.Self.Health = 4
		case "creeper":
			w.Entities[99] = &Entity{Type: "minecraft:creeper", Pos: w.Self.Pos}
		case "night":
			w.ObserveServer(&packet.SetTime{Time: 14_000})
		case "lava":
			grid.set(0, 63, 0, "minecraft:lava", map[string]any{"liquid_depth": int32(0)})
		}
		in := authInput(w.Self.Pos, uint64(i+1))
		m.OnClientPacket(ctx, w, in)
		if _, placed := in.ItemInteractionData.Value(); placed {
			t.Fatalf("placed with %s", condition)
		}
	}
	grid.set(0, 63, 0, "minecraft:stone", nil)
	in := authInput(w.Self.Pos, 10)
	m.OnClientPacket(ctx, w, in)
	if _, placed := in.ItemInteractionData.Value(); !placed {
		t.Fatal("clear and safe placement was blocked")
	}
}

func TestAutoBuilderDoorMustFitTheSelectedBuildArea(t *testing.T) {
	w, _ := builderTestWorld()
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	b := fixtureManagedBuilder(w, config)
	b.structure.Size = [3]int32{1, 2, 1}
	b.structure.Blocks[0] = mcstructure.Block{Name: "minecraft:oak_door", ItemName: "minecraft:oak_door"}
	b.blueprint = b.structure.Transform("door", config.Anchor, 0, "none")
	door := b.blueprint.Blocks[0]
	layer := int32(0)
	b.job.Config.Layer = &layer
	if b.placementSpace(w, w.Self.Feet(), door) {
		t.Fatal("door was allowed to place its upper block outside the selected layer")
	}
	b.job.Config.Layer = nil
	if !b.placementSpace(w, w.Self.Feet(), door) {
		t.Fatal("door was blocked after selecting both its cells")
	}
}
