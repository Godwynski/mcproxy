package hack

import (
	"math"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A wall that reaches into chunks that are not loaded yet is not finished.
func TestAutoPlacerWaitsForTheUnloadedEndOfAWall(t *testing.T) {
	blocks := map[protocol.BlockPos]string{{14, 64, 0}: "minecraft:stone_bricks", {15, 64, 0}: "minecraft:stone_bricks"}
	w := placerTestWorld(protocol.BlockPos{12, 64, 0}, blocks)
	near, loaded := w.BlockAt, false
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if x >= 16 && !loaded {
			return "", false
		}
		return near(x, y, z)
	}
	w.Inventory[0] = blockItem(10, 64)
	ctx, ap := &fakeCtx{}, NewAutoPlacer()
	m := NewManager(ctx, w, "", []Module{ap})
	for _, line := range []string{".place pos1 14 64 0", ".place pos2 30 64 0"} {
		_, _ = m.Command(line)
	}
	if last := ctx.said[len(ctx.said)-1]; !strings.Contains(last, "0 empty cells (+15 cells not loaded)") {
		t.Fatalf("status = %q", last)
	}
	_, _ = m.Command(".place start")
	tick := uint64(0)
	idle := func() {
		for range 25 {
			tick++
			m.HandleClient(authInput(w.Self.Pos, tick, 0))
		}
	}
	idle()
	if !ap.Enabled() {
		t.Fatalf("finished with 15 cells not loaded: %v", ctx.said)
	}
	loaded = true
	for x := int32(16); x <= 30; x++ {
		blocks[protocol.BlockPos{x, 64, 0}] = "minecraft:stone_bricks"
	}
	idle()
	if ap.Enabled() {
		t.Fatal("still running with every cell filled")
	}
}

func TestAutoPlacerWillNotSwitchOnWithoutAUsableBox(t *testing.T) {
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, nil)
	ap := NewAutoPlacer()
	m := NewManager(&fakeCtx{}, w, "", []Module{ap})
	at := func(x, y, z int32) protocol.BlockPos { return protocol.BlockPos{x, y, z} }
	for _, tc := range []struct {
		name string
		box  func()
		want string
	}{
		{"no box", func() {}, "no area selected"},
		{"too big", func() { ap.box.setCorners(at(0, 64, 0), at(999, 64, 999), 0) }, "1000000 cells"},
		{"other dimension", func() { ap.box.setCorners(at(0, 64, 0), at(3, 64, 3), 1) }, "different dimension"},
		{"wraps around", func() { ap.box.setCorners(at(math.MinInt32, 64, 0), at(math.MaxInt32, 64, 0), 0) }, "limit is"},
	} {
		tc.box()
		if err := m.SetEnabled("autoplacer", true); err == nil || !strings.Contains(err.Error(), tc.want) || ap.Enabled() {
			t.Errorf("%s: err=%v enabled=%v, want %q", tc.name, err, ap.Enabled(), tc.want)
		}
	}
	if empty, unloaded := ap.countRemaining(w); empty+unloaded == 0 {
		t.Error("a box over the limit counts as finished")
	}

	ap.box.setCorners(at(2, 64, 0), at(4, 64, 0), 0)
	if err := m.SetEnabled("autoplacer", true); err != nil {
		t.Errorf("a good box was refused: %v", err)
	}
	_ = m.SetEnabled("autoplacer", false)
	ap.box = placerBox{}
	_ = m.Set("autoplacer", "mode", placerModeBrush)
	if err := m.SetEnabled("autoplacer", true); err != nil {
		t.Errorf("the brush needs no box: %v", err)
	}
}

func TestAutoPlacerExtremeCornersDoNotHang(t *testing.T) {
	ctx, ap := &fakeCtx{}, NewAutoPlacer()
	w := placerTestWorld(protocol.BlockPos{0, 64, 0}, nil)
	m := NewManager(ctx, w, "", []Module{ap})
	_, _ = m.Command(".place pos1 0 64 -2147483648")
	if ap.box.selecting != 0 || !strings.Contains(ctx.said[0], "outside the world") {
		t.Fatalf("corner taken: selecting=%d said %v", ap.box.selecting, ctx.said)
	}
	ap.box.setCorners(protocol.BlockPos{math.MinInt32, 64, 0}, protocol.BlockPos{math.MaxInt32, 64, 0}, 0)
	runWithDeadline(t, "place status", func() { _, _ = m.Command(".place status") })
}
