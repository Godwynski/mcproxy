package hack

import (
	"slices"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestAutoTunnelDebrisGoesFarDownAndUp(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 14, 50, 76, -8, 8)
	deep, high := protocol.BlockPos{3, 57, 2}, protocol.BlockPos{7, 70, -3} // 7 below, 6 above the feet
	blocks[deep] = "minecraft:ancient_debris"
	blocks[high] = "minecraft:ancient_debris"
	ctx, at, m := debrisRun(t, w, "debris")
	broken, placed, _ := driveTunnel(m, w, blocks, 1, 4000)
	if !slices.Contains(broken, deep) || !slices.Contains(broken, high) || at.debrisMined != 2 {
		t.Fatalf("mined=%d broken deep=%v high=%v status=%s said=%v", at.debrisMined,
			slices.Contains(broken, deep), slices.Contains(broken, high), at.statusLine(w), ctx.said)
	}
	if len(placed) != 0 {
		t.Fatalf("placed blocks with no lava around: %v", placed)
	}
}

func TestAutoTunnelDebrisMinesEveryDebrisInATightCluster(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 14, 58, 74, -8, 8)
	// Three debris one block apart but not touching, plus one off to the side and one below.
	cluster := []protocol.BlockPos{{5, 64, 3}, {5, 64, 5}, {7, 65, 4}, {9, 66, -4}, {2, 61, -2}}
	for _, d := range cluster {
		blocks[d] = "minecraft:ancient_debris"
	}
	ctx, at, m := debrisRun(t, w, "debris")
	broken, _, _ := driveTunnel(m, w, blocks, 1, 6000)
	for _, d := range cluster {
		if !slices.Contains(broken, d) {
			t.Fatalf("skipped debris at %v: mined=%d broken=%v status=%s said=%v", d, at.debrisMined, broken, at.statusLine(w), ctx.said)
		}
	}
	if at.debrisMined != len(cluster) {
		t.Fatalf("mined %d, want %d", at.debrisMined, len(cluster))
	}
}

func TestAutoTunnelDebrisSwitchesToNearerDebrisOnTheWay(t *testing.T) {
	w, blocks := netherTunnelWorld(-10, 16, 60, 72, -6, 6)
	far := protocol.BlockPos{14, 64, 0}
	blocks[far] = "minecraft:ancient_debris"
	_, at, m := debrisRun(t, w, "debris")
	for i := 0; i < 400 && selfFeetPos(w).X < 2; i++ {
		driveTunnel(m, w, blocks, uint64(i+1), 1)
	}
	if !at.hasGoal || at.goal != (miner.Pos{X: 14, Y: 64}) {
		t.Fatalf("not heading to the far debris: %s", at.statusLine(w))
	}
	// A debris becomes known beside the way (e.g. its chunk just loaded): it is much nearer now, but
	// off the planned tunnel, so only a new plan gets it first.
	near := protocol.BlockPos{selfFeetPos(w).X + 1, 64, 3}
	blocks[near] = "minecraft:ancient_debris"
	broken, _, _ := driveTunnel(m, w, blocks, 500, 4000)
	ni, fi := slices.Index(broken, near), slices.Index(broken, far)
	if ni < 0 || fi < 0 || ni > fi {
		t.Fatalf("near mined at %d, far at %d: want the nearer one first (broken=%v)", ni, fi, broken)
	}
}

func TestAutoTunnelWalksHomeUpAndDownItsStairs(t *testing.T) {
	w, blocks := netherTunnelWorld(-8, 12, 58, 74, -8, 8)
	high := protocol.BlockPos{4, 68, 2}
	blocks[high] = "minecraft:ancient_debris"
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	at.setConfigDir(t.TempDir()) // the way out is saved here
	m := NewManager(ctx, w, "", []Module{at})
	if _, err := m.Command(".autotunnel start debris"); err != nil || !at.Enabled() {
		t.Fatalf("start: %v %v", err, ctx.said)
	}
	for i := 0; i < 2000 && at.debrisMined == 0; i++ {
		driveTunnel(m, w, blocks, uint64(i+1), 1)
	}
	if at.debrisMined == 0 || selfFeetPos(w).Y <= 64 {
		t.Fatalf("did not climb to the debris: feet=%v status=%s", selfFeetPos(w), at.statusLine(w))
	}
	driveTunnel(m, w, blocks, 2100, 100) // finish the pickup wait
	if _, err := m.Command(".autotunnel stop"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Command(".autotunnel home"); err != nil || !at.Enabled() {
		t.Fatalf("home: %v said=%v", err, ctx.said)
	}
	if line := at.statusLine(w); !strings.HasPrefix(line, "Going home · ") || !strings.HasSuffix(line, " left") || strings.Contains(line, "dug") {
		t.Fatalf("status on the way home = %q", line)
	}
	driveTunnel(m, w, blocks, 2300, 1500)
	if selfFeetPos(w) != (miner.Pos{Y: 64}) || !strings.Contains(strings.Join(ctx.said, "\n"), "back at the start") {
		t.Fatalf("did not walk back down to the start: feet=%v said=%v", selfFeetPos(w), ctx.said)
	}
}

func TestAutoTunnelDebrisPickupCirclesWhenNotPickedUp(t *testing.T) {
	pos := miner.Pos{X: 1, Y: 64}
	w, blocks, _, at, stop := debrisPickupFixture(t, pos)
	defer stop()
	blocks[protocol.BlockPos{1, 65, 0}] = "minecraft:air" // the broken debris opened a cell we can step into
	w.Entities[900] = &Entity{RuntimeID: 900, Type: "minecraft:item", ItemName: "minecraft:ancient_debris", Pos: mgl32.Vec3{1.5, 64, 0.5}}
	first, _ := at.debrisPickupGoal(w)
	at.debrisPickup.waitTicks = debrisWiggleTicks
	seen := map[mgl32.Vec2]bool{}
	for i := 0; i < 4*debrisWiggleEvery; i++ {
		g, ok := at.debrisPickupGoal(w)
		if !ok || g.target[0] < 1.19 || g.target[0] > 1.81 || g.target[1] < 0.19 || g.target[1] > 0.81 {
			t.Fatalf("circling left the item's cell: %+v", g)
		}
		seen[g.target] = true
		at.debrisPickup.waitTicks++
	}
	if len(seen) != 4 || seen[first.target] {
		t.Fatalf("want 4 circling points around the cell centre %v, got %v", first.target, seen)
	}
}

func TestAutoTunnelPlugsApprovedLavaAboveOrBelowADig(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 6, 60, 70, -4, 4)
	at := NewAutoTunnel()
	ctx := &fakeCtx{}
	NewManager(ctx, w, "", []Module{at})
	dig := miner.Pos{X: 1, Y: 64}
	for _, tc := range []struct {
		lava miner.Pos
		face int32
		y    float32
	}{{miner.Pos{X: 1, Y: 65}, 1, 1}, {miner.Pos{X: 1, Y: 63}, 0, 0}} {
		w.BlockAt = func(x, y, z int32) (string, bool) {
			if (miner.Pos{X: x, Y: y, Z: z}) == tc.lava {
				return "minecraft:lava", true
			}
			return "minecraft:netherrack", true
		}
		at.plugOK = map[miner.Pos]miner.Pos{tc.lava: {X: 2, Y: 64}}
		lava, ok := at.plugNextTo(w, dig)
		if !ok || lava != tc.lava {
			t.Fatalf("plugNextTo(%v) = %v %v, want %v", dig, lava, ok, tc.lava)
		}
		at.beginPlug(ctx, w, dig, lava)
		if b := at.bridge; !b.active || b.face != tc.face || b.clicked.Y() != tc.y || b.support != dig {
			t.Fatalf("plug %v: %+v", tc.lava, b)
		}
		at.bridge = tunnelBridgeState{restore: -1}
	}
}

func TestAutoTunnelDebrisPlansOffTheTick(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 12, 60, 72, -6, 6)
	debris := protocol.BlockPos{5, 64, 3}
	blocks[debris] = "minecraft:ancient_debris"
	// As in the proxy: chunk snapshots can be read off the tick (none cached here, so it falls back).
	w.BlockIDsSub = func(int32, int32, int32, int32) (*[4096]uint32, bool) { return nil, false }
	_, at, m := debrisRun(t, w, "debris")
	driveTunnel(m, w, blocks, 1, 1)
	if at.planCh == nil || len(at.route) != 0 || at.walking {
		t.Fatalf("route search did not run off the tick: %s", at.statusLine(w))
	}
	for deadline := time.Now().Add(5 * time.Second); len(at.planCh) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("route search never finished")
		}
	}
	broken, _, _ := driveTunnel(m, w, blocks, 2, 1500)
	if !slices.Contains(broken, debris) || at.debrisMined != 1 {
		t.Fatalf("debris not mined after the background search: broken=%v status=%s", broken, at.statusLine(w))
	}
}
