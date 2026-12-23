package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSurfaceRegisteredStandalone(t *testing.T) {
	found := false
	for _, mod := range All() {
		if mod.ID() == "surface" {
			found = true
			if _, ok := mod.(interface{ Transient() }); !ok {
				t.Fatal("Surface module must be transient")
			}
		}
	}
	if !found {
		t.Fatal("Surface module not registered in hack.All()")
	}
}

func TestSurfaceOpenSkyAndHazardChecks(t *testing.T) {
	blocks := map[miner.Pos]string{}
	w := testWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[miner.Pos{X: x, Y: y, Z: z}]; ok {
			return b, true
		}
		if y >= 63 {
			return "minecraft:air", true
		}
		return "minecraft:stone", true
	}

	if surfaceOpenSkyAbove(w, miner.Pos{X: 0, Y: 40, Z: 0}) {
		t.Fatal("Y=40 must not count as surface")
	}
	if !surfaceOpenSkyAbove(w, miner.Pos{X: 0, Y: 63, Z: 0}) {
		t.Fatal("Y=63 with open sky should count as surface")
	}
	blocks[miner.Pos{X: 0, Y: 70, Z: 0}] = "minecraft:stone"
	if surfaceOpenSkyAbove(w, miner.Pos{X: 0, Y: 63, Z: 0}) {
		t.Fatal("ceiling at Y=70 should block open sky check")
	}

	if hz := surfaceCeilingHazard(w, miner.Pos{X: 0, Y: 0, Z: 0}); hz != "" {
		t.Fatalf("expected safe ceiling, got %q", hz)
	}
	blocks[miner.Pos{X: 0, Y: 5, Z: 0}] = "minecraft:lava"
	if hz := surfaceCeilingHazard(w, miner.Pos{X: 0, Y: 0, Z: 0}); !strings.Contains(hz, "lava above ceiling") {
		t.Fatalf("expected lava above ceiling hazard, got %q", hz)
	}
	delete(blocks, miner.Pos{X: 0, Y: 5, Z: 0})

	blocks[miner.Pos{X: 1, Y: 2, Z: 0}] = "minecraft:water"
	if hz := surfaceCeilingHazard(w, miner.Pos{X: 0, Y: 0, Z: 0}); !strings.Contains(hz, "water beside ceiling") {
		t.Fatalf("expected water beside ceiling hazard, got %q", hz)
	}
	delete(blocks, miner.Pos{X: 1, Y: 2, Z: 0})

	blocks[miner.Pos{X: 0, Y: 2, Z: 0}] = "minecraft:bedrock"
	if hz := surfaceCeilingHazard(w, miner.Pos{X: 0, Y: 0, Z: 0}); !strings.Contains(hz, "unbreakable") {
		t.Fatalf("expected unbreakable hazard, got %q", hz)
	}
}

func TestSurfacePillarUpToTargetY(t *testing.T) {
	blocks := map[miner.Pos]string{
		{X: 0, Y: 0, Z: 0}: "minecraft:air",
		{X: 0, Y: 1, Z: 0}: "minecraft:air",
	}
	w := minerSafetyWorld()
	w.ItemNames[105] = "minecraft:cobbled_deepslate"
	w.Inventory[2] = protocol.ItemInstance{StackNetworkID: 5, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 105}, Count: 64,
	}}
	w.Self.Pos = mgl32.Vec3{0.5, 1.62, 0.5}
	w.Self.OnGround = true
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[miner.Pos{X: x, Y: y, Z: z}]; ok {
			return b, true
		}
		return "minecraft:stone", true
	}

	m := NewSurface()
	ctx := &fakeCtx{}
	if err := m.HandleCommand(ctx, w, ".surface", []string{"3"}); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled() || !m.active {
		t.Fatalf("Surface did not start: enabled=%v active=%v", m.Enabled(), m.active)
	}

	for tick := uint64(1); tick <= 400 && m.Enabled(); tick++ {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		inp := authInput(w.Self.Pos, tick, packet.InputFlagVerticalCollision)
		out, _ := m.OnClientPacket(ctx, w, inp)
		if qp, ok := out.(*packet.PlayerAuthInput); ok {
			if acts, ok := qp.BlockActions.Value(); ok {
				for _, act := range acts {
					if act.Action == protocol.PlayerActionPredictDestroyBlock {
						bp := miner.Pos{X: act.BlockPos.X(), Y: act.BlockPos.Y(), Z: act.BlockPos.Z()}
						blocks[bp] = "minecraft:air"
					}
				}
			}
			if tx, ok := qp.ItemInteractionData.Value(); ok && tx.BlockFace == 1 {
				placed := miner.Pos{X: tx.BlockPosition.X(), Y: tx.BlockPosition.Y() + 1, Z: tx.BlockPosition.Z()}
				blocks[placed] = "minecraft:cobbled_deepslate"
			}
		}
	}

	if m.Enabled() || m.active {
		t.Fatalf("did not finish ascending to Y=3: feet=%v phase=%d placed=%d", selfFeetPos(w), m.phase, m.blocksPlaced)
	}
	if got := selfFeetPos(w).Y; got < 3 {
		t.Fatalf("stopped at Y=%d, want >= 3; said=%q", got, ctx.said)
	}
}

func TestSurfaceCountsWhatTheServerBreaksFirst(t *testing.T) {
	blocks := map[miner.Pos]string{{X: 0, Y: 0, Z: 0}: "minecraft:air", {X: 0, Y: 1, Z: 0}: "minecraft:air"}
	w := minerSafetyWorld()
	w.ItemNames[105] = "minecraft:cobbled_deepslate"
	w.Inventory[2] = protocol.ItemInstance{StackNetworkID: 5, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 105}, Count: 64,
	}}
	w.Self.Pos = mgl32.Vec3{0.5, 1.62, 0.5}
	w.Self.OnGround = true
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[miner.Pos{X: x, Y: y, Z: z}]; ok {
			return b, true
		}
		return "minecraft:stone", true
	}
	m := NewSurface()
	ctx := &fakeCtx{}
	if err := m.HandleCommand(ctx, w, ".surface", []string{"3"}); err != nil {
		t.Fatal(err)
	}
	tick := uint64(1)
	for ; !m.breaker.active && tick < 60; tick++ {
		_ = m.OnTick(ctx, w)
		_, _ = m.OnClientPacket(ctx, w, authInput(w.Self.Pos, tick, packet.InputFlagVerticalCollision))
	}
	if !m.breaker.active || m.blocksBroken != 0 {
		t.Fatalf("break did not start: active=%v broken=%d said=%q", m.breaker.active, m.blocksBroken, ctx.said)
	}
	bp := m.breaker.pos
	blocks[miner.Pos{X: bp.X(), Y: bp.Y(), Z: bp.Z()}] = "minecraft:air"
	_, _ = m.OnClientPacket(ctx, w, authInput(w.Self.Pos, tick, packet.InputFlagVerticalCollision))
	if m.blocksBroken != 1 {
		t.Fatalf("broken = %d, want 1", m.blocksBroken)
	}
}

func TestSurfaceSidestepsOverheadLava(t *testing.T) {
	blocks := map[miner.Pos]string{
		{X: 0, Y: 0, Z: 0}: "minecraft:air",
		{X: 0, Y: 1, Z: 0}: "minecraft:air",
		{X: 0, Y: 3, Z: 0}: "minecraft:lava",
	}
	w := minerSafetyWorld()
	w.ItemNames[105] = "minecraft:cobbled_deepslate"
	w.Inventory[2] = protocol.ItemInstance{StackNetworkID: 5, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 105}, Count: 64,
	}}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[miner.Pos{X: x, Y: y, Z: z}]; ok {
			return b, true
		}
		return "minecraft:stone", true
	}

	m := NewSurface()
	ctx := &fakeCtx{}
	if err := m.HandleCommand(ctx, w, ".surface", nil); err != nil {
		t.Fatal(err)
	}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if !m.hasRouteStep() || m.sidesteps != 1 {
		t.Fatalf("expected sidestep route around overhead lava, hasRoute=%v sidesteps=%d said=%q", m.hasRouteStep(), m.sidesteps, ctx.said)
	}
}

func TestSurfaceValidationAndMovementConflict(t *testing.T) {
	w := minerSafetyWorld()
	ctx := &fakeCtx{}
	m := NewSurface()

	// No building blocks -> refused.
	_ = m.HandleCommand(ctx, w, ".surface", nil)
	if m.Enabled() || !strings.Contains(strings.Join(ctx.said, " "), "building blocks") {
		t.Fatalf("expected building blocks error, enabled=%v said=%q", m.Enabled(), ctx.said)
	}

	// Conflict with active DiamondMiner -> refused.
	w.ItemNames[105] = "minecraft:cobbled_deepslate"
	w.Inventory[2] = protocol.ItemInstance{StackNetworkID: 5, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 105}, Count: 16}}
	dm := NewDiamondMiner()
	dm.setEnabled(true)
	dm.state = minerStateMining
	dm.syncWorldState(w)
	mgr := NewManager(ctx, w, "", []Module{dm, m})
	defer mgr.Stop()

	ctx.said = nil
	_ = m.HandleCommand(ctx, w, ".surface", nil)
	if m.Enabled() || !strings.Contains(strings.Join(ctx.said, " "), "Diamond Miner") {
		t.Fatalf("expected conflict with Diamond Miner, enabled=%v said=%q", m.Enabled(), ctx.said)
	}
}

func TestSurfaceSwimsUpInWater(t *testing.T) {
	// Underwater column from Y=56..61, open air at Y>=62.
	w := minerSafetyWorld()
	w.ItemNames[105] = "minecraft:cobbled_deepslate"
	w.Inventory[2] = protocol.ItemInstance{StackNetworkID: 5, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 105}, Count: 16,
	}}
	w.Self.Pos = mgl32.Vec3{0.5, 56 + EyeHeight, 0.5}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		switch {
		case y < 56:
			return "minecraft:stone", true
		case y <= 61:
			return "minecraft:water", true
		default:
			return "minecraft:air", true
		}
	}

	m := NewSurface()
	ctx := &fakeCtx{}
	if err := m.HandleCommand(ctx, w, ".surface", nil); err != nil {
		t.Fatal(err)
	}
	for tick := uint64(1); tick <= 200 && m.Enabled(); tick++ {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		inp := authInput(w.Self.Pos, tick, 0)
		m.OnClientPacket(ctx, w, inp)
	}
	if m.Enabled() || m.active {
		t.Fatalf("did not reach water surface in time: feet=%v phase=%d", selfFeetPos(w), m.phase)
	}
	if got := selfFeetPos(w).Y; got < 61 {
		t.Fatalf("stopped underwater at Y=%d, want >= 61; said=%q", got, ctx.said)
	}
}

func TestSurfaceSaysWhyItDidNotStart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(w *World)
		want  string // "" when it starts
	}{
		{"all there", func(*World) {}, ""},
		{"no pickaxe", func(w *World) { w.Inventory[0] = item(0, 0) }, "Surface: not started, need a usable pickaxe on the hotbar"},
		{"no blocks", func(w *World) { w.Inventory[1], w.Inventory[2] = item(0, 0), item(0, 0) }, "Surface: not started, need building blocks"},
		{"dead", func(w *World) { w.Self.Dead = true }, "Surface: not started, you are dead"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := boreTestWorld(mgl32.Vec3{0.5, 20 + EyeHeight, 0.5}, 0, map[protocol.BlockPos]string{{0, 19, 0}: "minecraft:stone"})
			tc.setup(w)
			ctx, m := &fakeCtx{}, NewSurface()
			if err := m.HandleCommand(ctx, w, ".surface", nil); err != nil {
				t.Fatal(err)
			}
			said := strings.Join(ctx.saidCopy(), " | ")
			if m.Enabled() != (tc.want == "") || !strings.Contains(said, tc.want) || tc.want == "" && strings.Contains(said, "not started") {
				t.Fatalf("enabled=%v said=%q, want %q", m.Enabled(), said, tc.want)
			}
		})
	}
}
