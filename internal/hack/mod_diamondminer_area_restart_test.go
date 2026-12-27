package hack

import (
	"math"
	"strings"
	"testing"

	"mcproxy/internal/miner"
)

// A finished area must not be mined again when the module is switched off and on.
func TestMinerSwitchedOffAndOnAfterAnAreaLooksForDiamonds(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	env.fillBox(-3, -1, -3, 3, 0, 3, "minecraft:stone")
	_, _ = env.mgr.Command(".miner area pos1 0 0 0")
	_, _ = env.mgr.Command(".miner area pos2 1 0 1")
	_, _ = env.mgr.Command(".miner area start")
	if !env.mod.area.active {
		t.Fatal("area start did not switch to area mining")
	}
	env.mod.halt(env.ctx, env.w, "area cleared (4 blocks mined)")
	for _, on := range []bool{false, true} {
		if err := env.mgr.SetEnabled("diamondminer", on); err != nil {
			t.Fatal(err)
		}
	}
	if env.mod.area.active || !env.mod.area.set {
		t.Fatalf("after off and on: active=%v selected=%v, want the box kept but not mined", env.mod.area.active, env.mod.area.set)
	}
	if jobs := env.mgr.LiveState().Jobs; len(jobs) != 1 || jobs[0] != "miner" {
		t.Fatalf("running jobs = %v, want the diamond search only", jobs)
	}
}

func TestBoxVolumeRefusesCornersOutsideTheWorld(t *testing.T) {
	const lo, hi = math.MinInt32, math.MaxInt32
	for name, tc := range map[string]struct {
		a, b miner.Pos
		want int
	}{
		"one cell":              {miner.Pos{X: 5, Y: 64, Z: 5}, miner.Pos{X: 5, Y: 64, Z: 5}, 1},
		"small box":             {miner.Pos{X: -1, Y: -64, Z: 0}, miner.Pos{X: 1, Y: 319, Z: 1}, 3 * 384 * 2},
		"the whole world":       {miner.Pos{X: -30_000_000, Y: -64, Z: -30_000_000}, miner.Pos{X: 30_000_000, Y: 319, Z: 30_000_000}, 60_000_001 * 384 * 60_000_001},
		"width wraps to zero":   {miner.Pos{X: lo, Y: 64}, miner.Pos{X: hi, Y: 64}, math.MaxInt},
		"height wraps":          {miner.Pos{Y: lo}, miner.Pos{Y: hi}, math.MaxInt},
		"one cell at the limit": {miner.Pos{X: hi, Y: 64}, miner.Pos{X: hi, Y: 64}, math.MaxInt},
	} {
		if got := boxVolume(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: volume = %d, want %d", name, got, tc.want)
		}
	}
}

// A box from a damaged save file or a wrong number must be refused, not looped over with the lock held.
func TestMinerAreaExtremeCornersDoNotHang(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	_, _ = env.mgr.Command(".miner area pos1 2147483647 64 0")
	if env.mod.area.selecting != 0 || !strings.Contains(env.lastSaid(), "outside the world") {
		t.Fatalf("corner taken: selecting=%d said %q", env.mod.area.selecting, env.lastSaid())
	}
	for _, x := range []int32{math.MinInt32, math.MaxInt32} {
		env.mod.area.setCorners(miner.Pos{X: x, Y: 64}, miner.Pos{X: math.MaxInt32, Y: 64}, env.w.Self.Dimension)
		runWithDeadline(t, "area status and start", func() {
			_, _ = env.mgr.Command(".miner area status")
			_, _ = env.mgr.Command(".miner area start")
		})
		if env.mod.Enabled() {
			t.Fatalf("mining started on a box from x=%d", x)
		}
	}
}
