package hack

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestCoveredDebrisTunnelFindsAndMinesBuriedDebris(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 12, 60, 71, -8, 8)
	target := protocol.BlockPos{2, 64, 1}
	blocks[target] = "minecraft:ancient_debris"
	blocks[protocol.BlockPos{1, 66, 0}] = "minecraft:air"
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
		t.Fatal("regular AutoTunnel should remain available")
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
	blocks[protocol.BlockPos{1, 66, 0}] = "minecraft:air"
	broken, _, _ := driveTunnel(m, w, blocks, 3, 130)
	if slices.Contains(broken, target) || at.Enabled() {
		t.Fatalf("continued breaking after the roof opened: %v, status=%s", broken, at.statusLine(w))
	}
}
