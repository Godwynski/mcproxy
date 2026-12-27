package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func newTunnelTargetEnv(t *testing.T) (*Manager, *fakeCtx, *AutoTunnel) {
	t.Helper()
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
	w.Self.Health, w.Self.Hunger = 20, 20
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	if err := m.Set("autotunnel", "food_reserve", "0"); err != nil {
		t.Fatal(err)
	}
	return m, ctx, at
}

// Tunneling to a place is one run: the player's own tunnel settings stay as they were.
func TestTunnelToAPlaceKeepsTheSavedSettings(t *testing.T) {
	m, ctx, at := newTunnelTargetEnv(t)
	want := map[string]string{"length": "7", "walk_mode": "manual", "slope": "up", "mode": "regular"}
	for id, v := range want {
		if err := m.Set("autotunnel", id, v); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = m.Command(".autotunnel to 40 0")
	if !at.Enabled() || !at.boreMode {
		t.Fatalf("not started: %v", ctx.said)
	}
	for _, s := range at.Settings() {
		if v, ok := want[s.ID()]; ok && s.String() != v {
			t.Errorf("%s = %s after going to a place, want %s", s.ID(), s, v)
		}
	}
	cfg := at.boreConfig()
	if cfg.WalkMode != "auto" || at.bore.activeLength(cfg) != 40 || at.bore.activeSlope(cfg) != "flat" {
		t.Errorf("the run itself: walk=%s length=%d slope=%s, want auto 40 flat", cfg.WalkMode, at.bore.activeLength(cfg), at.bore.activeSlope(cfg))
	}
	if line := at.statusLine(m.world); !strings.Contains(line, "0 of 40 blocks") {
		t.Errorf("status = %q", line)
	}

	// The next plain run uses the saved settings again.
	_, _ = m.Command(".autotunnel stop")
	_, _ = m.Command(".autotunnel start 3x3")
	if cfg := at.boreConfig(); cfg.WalkMode != "manual" || at.bore.activeLength(cfg) != 7 {
		t.Errorf("plain run after it: walk=%s length=%d, want manual 7", cfg.WalkMode, at.bore.activeLength(cfg))
	}
	if line := at.statusLine(m.world); !strings.Contains(line, "0 of 7 blocks") {
		t.Errorf("status of the plain run = %q", line)
	}
}

func TestTunnelFillerSettingReplacesACustomBlock(t *testing.T) {
	m, _, at := newTunnelTargetEnv(t)
	for _, pick := range []string{"cobblestone", "auto"} { // auto is also what a custom block leaves in the setting
		_, _ = m.Command(".autotunnel block stone_bricks")
		if got := at.boreConfig().CustomBlock; got != "minecraft:stone_bricks" {
			t.Fatalf("custom block = %q", got)
		}
		if err := m.Set("autotunnel", "block_source", pick); err != nil {
			t.Fatal(err)
		}
		if cfg := at.boreConfig(); cfg.CustomBlock != "" || cfg.BlockSource != pick {
			t.Errorf("after choosing %s: custom=%q source=%q", pick, cfg.CustomBlock, cfg.BlockSource)
		}
	}
	_, _ = m.Command(".autotunnel block stone_bricks")
	if err := m.Set("autotunnel", "block_source", "cheese"); err == nil || at.customBlock == "" {
		t.Errorf("a refused value changed the filler: err=%v custom=%q", err, at.customBlock)
	}
}
