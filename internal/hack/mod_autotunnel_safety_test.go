package hack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func debrisRun(t *testing.T, w *World, args string) (*fakeCtx, *AutoTunnel, *Manager) {
	t.Helper()
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	if handled, err := m.Command(".autotunnel start " + args); !handled || err != nil || !at.Enabled() {
		t.Fatalf("start %q: %v %v %v", args, handled, err, ctx.said)
	}
	return ctx, at, m
}

func sentDisconnect(ctx *fakeCtx) bool {
	ctx.mu.Lock()
	defer ctx.mu.Unlock()
	for _, pk := range ctx.toClient {
		if _, ok := pk.(*packet.Disconnect); ok {
			return true
		}
	}
	return false
}

func TestDebrisTunnelCollectsSeveralFarDebris(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 16, 60, 72, -10, 12)
	first, second := protocol.BlockPos{4, 64, 7}, protocol.BlockPos{9, 65, -6}
	blocks[first] = "minecraft:ancient_debris"
	blocks[second] = "minecraft:ancient_debris"
	ctx, at, m := debrisRun(t, w, "debris east 12")
	broken, placed, _ := driveTunnel(m, w, blocks, 1, 6000)
	if !slices.Contains(broken, first) || !slices.Contains(broken, second) || at.debrisMined != 2 {
		t.Fatalf("debris not both mined: mined=%d broken=%v status=%s said=%v", at.debrisMined, broken, at.statusLine(w), ctx.said)
	}
	if len(placed) != 0 {
		t.Fatalf("placed blocks with no lava around: %v", placed)
	}
}

func TestDebrisTunnelPlugsSmallLavaBeforeMining(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 10, 60, 72, -6, 6)
	debris, lava := protocol.BlockPos{3, 64, 0}, protocol.BlockPos{3, 64, 1}
	blocks[debris] = "minecraft:ancient_debris"
	blocks[lava] = "minecraft:lava"
	ctx, at, m := debrisRun(t, w, "debris east 4")
	plugged := false
	for i := 0; i < 900 && at.Enabled(); i++ {
		broken, placed, _ := driveTunnel(m, w, blocks, uint64(i+1), 1)
		if slices.Contains(placed, lava) {
			plugged = true
		}
		if slices.Contains(broken, debris) && blocks[lava] == "minecraft:lava" {
			t.Fatal("broke the debris while lava still touched it")
		}
	}
	if !plugged || blocks[debris] != "minecraft:air" || at.debrisMined != 1 {
		t.Fatalf("plugged=%v debris=%s mined=%d status=%s said=%v", plugged, blocks[debris], at.debrisMined, at.statusLine(w), ctx.said)
	}
}

func TestDebrisTunnelSkipsDebrisWithRiskyLava(t *testing.T) {
	for _, tc := range []struct {
		name string
		lava []protocol.BlockPos
		kind string
		why  string
	}{
		{"lava above", []protocol.BlockPos{{3, 66, 4}}, "minecraft:lava", "lava above"},
		{"flowing lava beside", []protocol.BlockPos{{4, 64, 3}}, "minecraft:flowing_lava", "flowing lava"},
		{"too much lava", []protocol.BlockPos{{4, 64, 3}, {5, 64, 4}, {5, 64, 2}, {2, 63, 5}}, "minecraft:lava", "too much lava"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-6, 12, 60, 72, -6, 10)
			debris := protocol.BlockPos{3, 64, 3}
			blocks[debris] = "minecraft:ancient_debris"
			for _, l := range tc.lava {
				blocks[l] = tc.kind
			}
			ctx, at, m := debrisRun(t, w, "debris east 6")
			broken, placed, _ := driveTunnel(m, w, blocks, 1, 1500)
			if slices.Contains(broken, debris) || len(placed) != 0 {
				t.Fatalf("went for unsafe debris: broken=%v placed=%v", broken, placed)
			}
			if !strings.Contains(strings.Join(ctx.said, "\n"), tc.why) {
				t.Fatalf("no skip reason %q: %v (status %s)", tc.why, ctx.said, at.statusLine(w))
			}
		})
	}
}

func TestDebrisTunnelStaysFiveBelowLavaAndAwayFromLavaFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		lava []protocol.BlockPos
		why  string
	}{
		// 3 above the head: the old 2-block margin let the tunnel pass right under it.
		{"pool overhead", []protocol.BlockPos{{3, 68, 0}}, "lava in the ceiling"},
		{"lava field beside", []protocol.BlockPos{{1, 64, 4}, {2, 64, 4}, {3, 64, 4}, {4, 64, 4}, {5, 64, 4}, {6, 64, 4}, {7, 64, 4}}, "too much lava"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-6, 12, 60, 74, -6, 8)
			for _, l := range tc.lava {
				blocks[l] = "minecraft:lava"
			}
			ctx, at, m := debrisRun(t, w, "debris east 6")
			_ = at.detour.Set("off")
			broken, _, _ := driveTunnel(m, w, blocks, 1, 600)
			if slices.Contains(broken, protocol.BlockPos{3, 64, 0}) || at.Enabled() {
				t.Fatalf("tunneled into the unsafe spot: broken=%v status=%s", broken, at.statusLine(w))
			}
			if !strings.Contains(strings.Join(ctx.said, "\n"), tc.why) {
				t.Fatalf("stop reason %q missing: %v", tc.why, ctx.said)
			}
		})
	}
}

func TestDebrisTunnelNeedsBlockToSealLava(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 6, 60, 70, -4, 4)
	w.Inventory[1] = protocol.ItemInstance{}
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris east")
	if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "netherrack or cobblestone") {
		t.Fatalf("started with nothing to block lava: %v", ctx.said)
	}
}

func TestAutoTunnelQuitsOnlyWhenUnattendedRunStops(t *testing.T) {
	lavaWall := func() (*World, map[protocol.BlockPos]string) {
		w, blocks := netherTunnelWorld(-4, 8, 60, 72, -4, 4)
		blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:lava"
		return w, blocks
	}
	w, blocks := lavaWall()
	ctx, at, m := debrisRun(t, w, "debris east 6")
	_ = at.detour.Set("off")
	_ = at.quitOnStop.Set("on")
	driveTunnel(m, w, blocks, 1, 300)
	if at.Enabled() || !sentDisconnect(ctx) {
		t.Fatalf("unattended stop did not quit: enabled=%v said=%v", at.Enabled(), ctx.said)
	}

	w, blocks = lavaWall()
	ctx, at, m = debrisRun(t, w, "debris east 6")
	_ = at.detour.Set("off")
	driveTunnel(m, w, blocks, 1, 300)
	if at.Enabled() || sentDisconnect(ctx) {
		t.Fatal("quit with Quit When Stopped off")
	}

	w, _ = lavaWall()
	ctx, at, m = debrisRun(t, w, "debris east 6")
	_ = at.quitOnStop.Set("on")
	_, _ = m.Command(".autotunnel stop")
	if sentDisconnect(ctx) {
		t.Fatal("a manual stop must not quit")
	}
}

// serveInventory plays the server for the shared inventory screen: it opens it when asked and
// accepts every stack request, returning the drops it accepted.
func serveInventory(m *Manager, ctx *fakeCtx, seen *int) (drops []*protocol.DropStackRequestAction) {
	ctx.mu.Lock()
	pending := append([]packet.Packet(nil), ctx.toServer[*seen:]...)
	*seen = len(ctx.toServer)
	ctx.mu.Unlock()
	for _, pk := range pending {
		switch p := pk.(type) {
		case *packet.Interact:
			m.HandleServer(&packet.ContainerOpen{WindowID: 2, ContainerType: 0xff})
		case *packet.ItemStackRequest:
			for _, r := range p.Requests {
				if d, ok := r.Actions[0].(*protocol.DropStackRequestAction); ok {
					drops = append(drops, d)
				}
				m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: r.RequestID, Status: protocol.ItemStackResponseStatusOK}}})
			}
		}
	}
	return drops
}

func TestAutoTunnelDropsNetherrackWhenInventoryFills(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	for i := 2; i < 36; i++ {
		if i == 7 {
			continue // keep food stack
		}
		w.Inventory[i] = item(4, 64)
	}
	ctx, at, m := debrisRun(t, w, "east 4")
	var drops []*protocol.DropStackRequestAction
	var broken []protocol.BlockPos
	seen := 0
	for i := 0; i < 600 && at.Enabled(); i++ {
		b, _, _ := driveTunnel(m, w, blocks, uint64(i+1), 1)
		broken = append(broken, b...)
		drops = append(drops, serveInventory(m, ctx, &seen)...)
	}
	// Two stacks leave two free slots; the kept hotbar netherrack (slot 1) stays.
	if len(drops) != 2 || w.FreeSlots() < 2 || w.Inventory[1].Stack.Count != 64 {
		t.Fatalf("drops=%d free=%d kept=%d", len(drops), w.FreeSlots(), w.Inventory[1].Stack.Count)
	}
	for _, d := range drops {
		if d.Source.Slot < 9 || d.Count != 64 {
			t.Fatalf("expected full main-inventory netherrack drops, got %+v", d)
		}
	}
	if len(broken) == 0 || at.blocksDug == 0 {
		t.Fatalf("did not go on tunneling after the drop: %s", at.statusLine(w))
	}
}

func TestAutoTunnelStopsWhenInventoryFullOfKeepers(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	for i := 2; i < 36; i++ {
		if i == 7 {
			continue // keep food stack
		}
		w.Inventory[i] = item(6, 1) // diamond shovels: never thrown away
	}
	ctx, at, m := debrisRun(t, w, "east 4")
	_ = at.quitOnStop.Set("on")
	driveTunnel(m, w, blocks, 1, 40)
	if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "inventory full") || sentDisconnect(ctx) {
		t.Fatalf("full inventory: enabled=%v disconnected=%v said=%v", at.Enabled(), sentDisconnect(ctx), ctx.said)
	}
}

func TestAutoTunnelWayOutSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	w, blocks := netherTunnelWorld(-4, 30, 60, 72, -4, 4)
	at := NewAutoTunnel()
	at.setConfigDir(dir)
	at.SetTarget("realm:42")
	m := NewManager(&fakeCtx{}, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris east")
	// Crash safety: the file is written during the run, not only when it stops.
	path := filepath.Join(dir, "autotunnel_trail_realm_42.json")
	for i := 0; i < 3000 && at.advanced < tunnelTrailSaveSteps+2; i++ {
		driveTunnel(m, w, blocks, uint64(i+1), 1)
	}
	var f tunnelTrailFile
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &f) != nil || len(f.Path) < tunnelTrailSaveSteps || f.Dimension != packet.DimensionNether {
		t.Fatalf("way out not saved mid-run: err=%v len=%d", err, len(f.Path))
	}
	m.Stop() // proxy closed

	// Restart: a fresh module walks home from the file alone.
	ctx2, at2 := &fakeCtx{}, NewAutoTunnel()
	at2.setConfigDir(dir)
	at2.SetTarget("realm:42")
	m2 := NewManager(ctx2, w, "", []Module{at2})
	if _, err := m2.Command(".autotunnel home"); err != nil || !at2.Enabled() {
		t.Fatalf("home did not start: %v %v", err, ctx2.said)
	}
	broken, _, _ := driveTunnel(m2, w, blocks, 5000, 3000)
	if end := selfFeetPos(w); len(broken) != 0 || end != (miner.Pos{Y: 64}) {
		t.Fatalf("home walk: broken=%v end=%v said=%v", broken, end, ctx2.said)
	}
	if !strings.Contains(strings.Join(ctx2.said, "\n"), "back at the start") {
		t.Fatalf("no arrival message: %v", ctx2.said)
	}
}

func TestAutoTunnelHomeDigsOutBlockedPathButStopsAtLava(t *testing.T) {
	dir := t.TempDir()
	w, blocks := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
	at := NewAutoTunnel()
	at.setConfigDir(dir)
	m := NewManager(&fakeCtx{}, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start east 6")
	driveTunnel(m, w, blocks, 1, 1500)

	// A block fell into the way home with lava beside it: never dug, the walk stops.
	blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:netherrack"
	blocks[protocol.BlockPos{3, 64, 1}] = "minecraft:lava"
	w.Inventory[0] = damagedItem(2, 2026) // netherite pick: 5 left < reserve 30
	ctx := &fakeCtx{}
	m2 := NewManager(ctx, w, "", []Module{at})
	_, _ = m2.Command(".autotunnel home")
	broken, _, _ := driveTunnel(m2, w, blocks, 4000, 400)
	if len(broken) != 0 || at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "way home blocked") {
		t.Fatalf("blocked home next to lava: broken=%v said=%v", broken, ctx.said)
	}

	// Without the lava the fallen block is dug out, even with the pickaxe below pick_reserve.
	blocks[protocol.BlockPos{3, 64, 1}] = "minecraft:netherrack"
	ctx = &fakeCtx{}
	m3 := NewManager(ctx, w, "", []Module{at})
	_, _ = m3.Command(".autotunnel home")
	broken, _, _ = driveTunnel(m3, w, blocks, 8000, 600)
	if !slices.Equal(broken, []protocol.BlockPos{{3, 64, 0}}) || selfFeetPos(w) != (miner.Pos{Y: 64}) ||
		!strings.Contains(strings.Join(ctx.said, "\n"), "back at the start") {
		t.Fatalf("home did not dig out the fallen block: broken=%v end=%v said=%v", broken, selfFeetPos(w), ctx.said)
	}
}

func TestAutoTunnelUnreadableWayOutIsKept(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "autotunnel_trail.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, blocks := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	at := NewAutoTunnel()
	at.setConfigDir(dir)
	m := NewManager(&fakeCtx{}, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start east 3")
	driveTunnel(m, w, blocks, 1, 600)
	if bad, err := os.ReadFile(path + ".bad"); err != nil || string(bad) != "{broken" {
		t.Fatalf("damaged file not moved aside: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("new way out not saved after moving the damaged one aside: %v", err)
	}
}

func TestAutoTunnelNeverBreaksIntoRealLavaEvenIfApproved(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 8, 60, 72, -4, 4)
	blocks[protocol.BlockPos{2, 64, 0}] = "minecraft:lava"
	ctx, at, m := debrisRun(t, w, "debris east 4")
	at.plugOK[miner.Pos{X: 2, Y: 64}] = miner.Pos{X: 1, Y: 64} // a stale approval must not open the block
	m.mu.Lock()
	at.startBreakCell(ctx, w, authInput(w.Self.Pos, 1), miner.Pos{X: 1, Y: 64}, "minecraft:netherrack")
	m.mu.Unlock()
	if at.Enabled() || at.breaker.active || !strings.Contains(strings.Join(ctx.said, "\n"), "lava touches") {
		t.Fatalf("started a break next to lava: said=%v", ctx.said)
	}
}

func TestMinerStartInNetherRunsDebrisTunnel(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 8, 60, 72, -4, 4)
	ctx, dm, at := &fakeCtx{}, NewDiamondMiner(), NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{dm, at})
	if _, err := m.Command(".miner start"); err != nil {
		t.Fatal(err)
	}
	if dm.Enabled() || !at.Enabled() || !at.debrisMode || !strings.Contains(strings.Join(ctx.said, "\n"), "Ancient Debris") {
		t.Fatalf("miner=%v tunnel=%v debris=%v said=%v", dm.Enabled(), at.Enabled(), at.debrisMode, ctx.said)
	}
}

func TestAutoTunnelSwitchesToSecondPickaxeAndKeepsReserveOnBoth(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	w.Inventory[0] = damagedItem(2, 2032-25) // 25 uses left: below the 30 reserve
	w.Inventory[2] = damagedItem(2, 100)     // second netherite pickaxe, plenty left
	ctx, _, m := debrisRun(t, w, "east 3")
	broken, _, _ := driveTunnel(m, w, blocks, 1, 600)
	if len(broken) == 0 || w.Self.HeldSlot != 2 {
		t.Fatalf("did not switch to the second pickaxe: held=%d broken=%v said=%v", w.Self.HeldSlot, broken, ctx.said)
	}

	w2, blocks2 := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	w2.Inventory[0] = damagedItem(2, 2032-25)
	w2.Inventory[2] = damagedItem(2, 2032-29)
	ctx2, at2, m2 := debrisRun(t, w2, "east 3")
	broken2, _, _ := driveTunnel(m2, w2, blocks2, 1, 200)
	if len(broken2) != 0 || at2.Enabled() || !strings.Contains(strings.Join(ctx2.said, "\n"), "reserve") {
		t.Fatalf("used a pickaxe at its reserve: broken=%v said=%v", broken2, ctx2.said)
	}
}

// A debris far to the side pulls the tunnel off its starting line; a cave after it must
// still be detoured around from where the player is now, not stop with "no safe detour".
func TestDebrisTunnelDetoursAroundCaveFarFromStartLine(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 30, 60, 72, -4, 24)
	debris := protocol.BlockPos{3, 64, 14}
	blocks[debris] = "minecraft:ancient_debris"
	for x := int32(7); x <= 8; x++ {
		for z := int32(12); z <= 16; z++ {
			blocks[protocol.BlockPos{x, 64, z}] = "minecraft:air"
			blocks[protocol.BlockPos{x, 65, z}] = "minecraft:air"
		}
	}
	ctx, at, m := debrisRun(t, w, "debris east")
	broken, _, _ := driveTunnel(m, w, blocks, 1, 4000)
	past := slices.ContainsFunc(broken, func(p protocol.BlockPos) bool { return p.X() >= 12 && p.Z() >= 8 })
	if at.debrisMined != 1 || !past {
		t.Fatalf("mined=%d past cave=%v status=%s said=%v", at.debrisMined, past, at.statusLine(w), ctx.said)
	}
	for _, s := range ctx.said {
		if strings.Contains(s, "no safe detour") {
			t.Fatalf("stopped although rock was all around: %v", ctx.said)
		}
	}
}

// An endless debris run blocked by a cave too wide to detour turns sideways and keeps digging.
func TestEndlessDebrisTunnelTurnsWhenWayAheadIsBlocked(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 12, 60, 72, -24, 24)
	for x := int32(6); x <= 7; x++ {
		for z := int32(-24); z <= 24; z++ {
			for y := int32(61); y <= 70; y++ {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:air"
			}
		}
	}
	ctx, at, m := debrisRun(t, w, "debris east")
	broken, _, _ := driveTunnel(m, w, blocks, 1, 3000)
	turned := slices.ContainsFunc(broken, func(p protocol.BlockPos) bool { return p.X() <= 4 && (p.Z() >= 8 || p.Z() <= -8) })
	if !turned {
		t.Fatalf("did not turn and keep digging: enabled=%v status=%s said=%v", at.Enabled(), at.statusLine(w), ctx.said)
	}
	for _, s := range broken {
		if s.X() >= 5 {
			t.Fatalf("dug into the cave wall at %v", s)
		}
	}
}

// Live bug: with the spare netherrack stack held in hand, a full inventory stopped the tunnel.
func TestAutoTunnelDropsHeldSpareNetherrack(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 4, 60, 70, -4, 4)
	for i := 2; i < 36; i++ {
		w.Inventory[i] = item(3, 1) // iron pickaxes: keepers
	}
	w.Inventory[6], w.Inventory[8] = item(4, 64), item(4, 62)
	w.Inventory[1] = item(3, 1)
	keep := tunnelBridgeSlot(w)
	w.Self.HeldSlot = 6 + 8 - keep // hold the stack the tunnel does not keep for bridging
	slot, ok := tunnelJunkSlot(w)
	if !ok || slot == keep || (slot != 6 && slot != 8) {
		t.Fatalf("junk slot=%d ok=%v keep=%d held=%d", slot, ok, keep, w.Self.HeldSlot)
	}
}

// Live bug: after branching to a debris, walking back beside its own earlier tunnel read as
// an "uncovered" cave and the run halted with "no safe detour".
func TestDebrisTunnelWalksBesideItsOwnBranches(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 16, 60, 72, -10, 10)
	// Narrow netherrack corridor with bedrock on both sides and a dead-end pocket at (3,64,1):
	// after branching south to mine (3,64,1), the player must re-enter (3,64,0) beside (2,64,0)
	// and then step into (3,64,-1) beside (3,64,0).
	for x := int32(-4); x <= 14; x++ {
		for y := int32(63); y <= 66; y++ {
			blocks[protocol.BlockPos{x, y, 2}] = "minecraft:bedrock"
			blocks[protocol.BlockPos{x, y, -2}] = "minecraft:bedrock"
		}
	}
	blocks[protocol.BlockPos{4, 64, 1}] = "minecraft:bedrock"
	blocks[protocol.BlockPos{4, 65, 1}] = "minecraft:bedrock"
	cluster := []protocol.BlockPos{{3, 64, 1}, {3, 64, -1}, {7, 64, 1}}
	for _, p := range cluster {
		blocks[p] = "minecraft:ancient_debris"
	}
	ctx, at, m := debrisRun(t, w, "debris east 10")
	driveTunnel(m, w, blocks, 1, 8000)
	for _, s := range ctx.said {
		if strings.Contains(s, "uncovered tunnel boundary (air)") && strings.Contains(s, "no safe detour") {
			t.Fatalf("stopped beside its own tunnel: mined=%d said=%v", at.debrisMined, ctx.said)
		}
	}
	if at.debrisMined != len(cluster) {
		t.Fatalf("mined %d of %d: said=%v", at.debrisMined, len(cluster), ctx.said)
	}
}

func TestAutoTunnelRestartInsideOwnBranchesStarts(t *testing.T) {
	dir := t.TempDir()
	w, blocks := netherTunnelWorld(-6, 16, 60, 72, -10, 10)
	// Branch south to mine (3,64,1), then stop (as on a proxy restart) while standing in the
	// branch cell with the dug entrance (3,64,0) directly to the north, perpendicular to east.
	blocks[protocol.BlockPos{3, 64, 1}] = "minecraft:ancient_debris"
	at := NewAutoTunnel()
	at.setConfigDir(dir)
	m := NewManager(&fakeCtx{}, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start debris east 10")
	for i := 0; i < 4000 && at.debrisMined == 0 && at.Enabled(); i++ {
		driveTunnel(m, w, blocks, 1, 1)
	}
	if at.debrisMined != 1 {
		t.Fatalf("first run did not mine branch debris: mined=%d pos=%v said=%v", at.debrisMined, w.Self.Pos, m.ctx.(*fakeCtx).said)
	}
	_, _ = m.Command(".autotunnel stop")
	// A fresh proxy (new module, empty memory) restarts where the player stands, beside its branch.
	ctx2, at2 := &fakeCtx{}, NewAutoTunnel()
	at2.setConfigDir(dir)
	m2 := NewManager(ctx2, w, "", []Module{at2})
	if _, err := m2.Command(".autotunnel start debris east"); err != nil || !at2.Enabled() {
		t.Fatalf("restart inside own tunnel refused: %v %v", err, ctx2.said)
	}
}

func TestAutoTunnelLeavesWhenFoodOrHungerReachesOne(t *testing.T) {
	t.Run("stops_and_quits_when_food_drops_to_1", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
		w.Inventory[7] = item(7, 2)
		ctx, at, m := debrisRun(t, w, "east 8")
		_ = at.quitOnStop.Set("on")
		// With 2 food left, tunneling must continue.
		driveTunnel(m, w, blocks, 1, 20)
		if !at.Enabled() || sentDisconnect(ctx) {
			t.Fatalf("stopped too early at 2 food: enabled=%v said=%v", at.Enabled(), ctx.said)
		}
		// Dropping to 1 food must halt and disconnect.
		w.Inventory[7] = item(7, 1)
		driveTunnel(m, w, blocks, 21, 5)
		if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "low food: 1 left, and Keep food is 1") || !sentDisconnect(ctx) {
			t.Fatalf("expected low food disconnect at 1 food: enabled=%v said=%v disconnected=%v", at.Enabled(), ctx.said, sentDisconnect(ctx))
		}
	})

	t.Run("refuses_start_at_1_food", func(t *testing.T) {
		w, _ := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
		w.Inventory[7] = item(7, 1)
		ctx, at := &fakeCtx{}, NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_, _ = m.Command(".autotunnel start debris east")
		if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "Tunnel: not started, only 1 food left, and Keep food is 1") {
			t.Fatalf("expected start refusal at 1 food: enabled=%v said=%v", at.Enabled(), ctx.said)
		}
	})

	t.Run("stops_and_quits_when_hunger_drops_to_1", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
		ctx, at, m := debrisRun(t, w, "east 8")
		_ = at.quitOnStop.Set("on")
		driveTunnel(m, w, blocks, 1, 10)
		if !at.Enabled() {
			t.Fatalf("stopped unexpectedly before low hunger: said=%v", ctx.said)
		}
		w.Self.Hunger = 1
		driveTunnel(m, w, blocks, 11, 5)
		if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "low hunger (1 <= 1)") || !sentDisconnect(ctx) {
			t.Fatalf("expected low hunger disconnect at hunger 1: enabled=%v said=%v disconnected=%v", at.Enabled(), ctx.said, sentDisconnect(ctx))
		}
	})
}

func TestAutoTunnelDropCommandDropsNamedItems(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 10, 60, 72, -4, 4)
	w.Inventory[10] = item(6, 1)  // diamond_shovel
	w.Inventory[11] = item(4, 12) // netherrack
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_, err := m.Command(".autotunnel drop diamond_shovel 11")
	if err != nil {
		t.Fatalf("drop command error: %v", err)
	}
	seen := 0
	var drops []*protocol.DropStackRequestAction
	for i := 0; i < 4; i++ {
		drops = append(drops, serveInventory(m, ctx, &seen)...)
	}
	if len(drops) != 2 {
		t.Fatalf("expected 2 drops, got %d (%v)", len(drops), ctx.said)
	}
	if w.Inventory[10].Stack.Count != 0 || w.Inventory[11].Stack.Count != 0 {
		t.Fatalf("expected slots 10 and 11 cleared, got %d and %d", w.Inventory[10].Stack.Count, w.Inventory[11].Stack.Count)
	}
}

func TestAutoTunnelDetoursAroundSoulSandAndStartsOnSoulSand(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 12, 60, 72, -6, 6)
	// Standing on soul_sand at (0,63,0) sinks feet to 63.875; tunnel must still start at Y=64.
	blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:soul_sand"
	w.Self.Pos[1] = 63.875 + EyeHeight
	// Soul sand floor ahead at (3,63,0) must be detoured around so the full-cube puppet never desyncs.
	blocks[protocol.BlockPos{3, 63, 0}] = "minecraft:soul_sand"
	ctx, at, m := debrisRun(t, w, "debris east 6")
	if at.origin.Y != 64 {
		t.Fatalf("started at wrong Y=%d (want 64) when standing on soul_sand: said=%v", at.origin.Y, ctx.said)
	}
	driveTunnel(m, w, blocks, 1, 4000)
	if blocks[protocol.BlockPos{3, 64, 0}] == "minecraft:air" {
		t.Fatalf("tunnel dug over soul_sand floor at (3,63,0) instead of detouring: said=%v", ctx.said)
	}
	if at.blocksDug == 0 || at.Enabled() {
		t.Fatalf("expected completed tunnel after detouring soul_sand: dug=%d enabled=%v said=%v", at.blocksDug, at.Enabled(), ctx.said)
	}
}

func TestAutoTunnelDamageLogsHPBlocksAndMobs(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
	ctx, _, m := debrisRun(t, w, "debris east 8")
	w.Self.Health = 20
	driveTunnel(m, w, blocks, 1, 5)
	// Simulate a 1-HP hit with a block at head and a nearby skeleton.
	feet := selfFeetPos(w)
	blocks[protocol.BlockPos{feet.X, feet.Y + 1, feet.Z}] = "minecraft:gravel"
	w.Entities[99] = &Entity{RuntimeID: 99, Type: "minecraft:skeleton", Pos: w.Self.Pos.Add(mgl32.Vec3{4, 0, 0})}
	w.Self.Health = 19
	driveTunnel(m, w, blocks, 6, 5)
	joined := strings.Join(ctx.said, "\n")
	for _, want := range []string{"took damage while tunneling", "20.0->19.0", "head=gravel", "mobs=skeleton@4.0"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in damage report: %s", want, joined)
		}
	}
}

func TestAutoTunnelDebrisContinuesWithPartialDebrisStackWhenSlotsFull(t *testing.T) {
	w, blocks := netherTunnelWorld(-4, 12, 60, 72, -4, 4)
	for i := 2; i < 36; i++ {
		if i == 7 {
			continue // keep food stack
		}
		w.Inventory[i] = item(6, 1) // diamond shovels: keepers
	}
	w.Inventory[8] = item(8, 1) // partial ancient_debris stack (room for 63 more)
	ctx, at, m := debrisRun(t, w, "debris east 10")
	driveTunnel(m, w, blocks, 1, 20)
	if !at.Enabled() || strings.Contains(strings.Join(ctx.said, "\n"), "inventory full") {
		t.Fatalf("stopped on inventory full despite partial ancient_debris stack: enabled=%v said=%v", at.Enabled(), ctx.said)
	}
	// Once the partial stack reaches 64 with 0 free slots and no junk, it must halt.
	w.Inventory[8] = item(8, 64)
	driveTunnel(m, w, blocks, 21, 40)
	if at.Enabled() || !strings.Contains(strings.Join(ctx.said, "\n"), "inventory full") {
		t.Fatalf("expected halt once ancient_debris stack hit 64: enabled=%v said=%v", at.Enabled(), ctx.said)
	}
}

// Gravel resting on something is a floor on the way home and on an emergency retreat, floating gravel is not.
func TestTunnelFloorAtGravel(t *testing.T) {
	for _, tc := range []struct {
		floor, below string
		want         bool
	}{
		{"minecraft:netherrack", "minecraft:air", true},
		{"minecraft:gravel", "minecraft:netherrack", true},
		{"minecraft:gravel", "minecraft:gravel", true},
		{"minecraft:gravel", "minecraft:air", false},
		{"minecraft:gravel", "minecraft:lava", false},
		{"minecraft:gravel", "", false},
		{"minecraft:air", "minecraft:netherrack", false},
		{"minecraft:lava", "minecraft:netherrack", false},
		{"", "minecraft:netherrack", false},
	} {
		w, blocks := netherTunnelWorld(-2, 2, 60, 68, -2, 2)
		for y, name := range map[int32]string{63: tc.floor, 62: tc.below} {
			if name == "" {
				delete(blocks, protocol.BlockPos{1, y, 0})
			} else {
				blocks[protocol.BlockPos{1, y, 0}] = name
			}
		}
		if got := tunnelFloorAt(w, miner.Pos{X: 1, Y: 63}); got != tc.want {
			t.Errorf("%q on %q: floor=%v, want %v", tc.floor, tc.below, got, tc.want)
		}
	}
}

// A hole in the floor of the dug tunnel is filled on the way home with a block from the hotbar.
func TestAutoTunnelHomeFillsAHoleInTheFloor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		holes []protocol.BlockPos
		setup func(w *World, blocks map[protocol.BlockPos]string)
		home  bool
	}{
		{"gravel floor needs nothing", nil, func(_ *World, blocks map[protocol.BlockPos]string) {
			blocks[protocol.BlockPos{3, 63, 0}] = "minecraft:gravel"
		}, true},
		{"one block deep", []protocol.BlockPos{{3, 63, 0}}, nil, true},
		{"deep shaft", []protocol.BlockPos{{3, 63, 0}, {3, 62, 0}, {3, 61, 0}}, nil, true},
		{"two holes in a row", []protocol.BlockPos{{3, 63, 0}, {2, 63, 0}}, nil, true},
		{"nothing to place", []protocol.BlockPos{{3, 63, 0}}, func(w *World, _ map[protocol.BlockPos]string) {
			for i, it := range w.Inventory {
				if tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] {
					w.Inventory[i] = protocol.ItemInstance{}
				}
			}
		}, false},
		{"lava in the hole", nil, func(_ *World, blocks map[protocol.BlockPos]string) {
			blocks[protocol.BlockPos{3, 63, 0}] = "minecraft:lava"
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-4, 12, 58, 72, -4, 4)
			at := NewAutoTunnel()
			at.setConfigDir(t.TempDir())
			ctx := &fakeCtx{}
			m := NewManager(ctx, w, "", []Module{at})
			_, _ = m.Command(".autotunnel start east 6")
			driveTunnel(m, w, blocks, 1, 1500)
			if selfFeetPos(w) != (miner.Pos{X: 6, Y: 64}) {
				t.Fatalf("tunnel ended at %v: %v", selfFeetPos(w), ctx.said)
			}
			for _, h := range tc.holes {
				blocks[h] = "minecraft:air"
			}
			if tc.setup != nil {
				tc.setup(w, blocks)
			}
			if _, err := m.Command(".autotunnel home"); err != nil {
				t.Fatal(err)
			}
			_, placed, _ := driveTunnel(m, w, blocks, 4000, 800)
			said := strings.Join(ctx.said, "\n")
			if !tc.home {
				if len(placed) != 0 || at.Enabled() || !strings.Contains(said, "way home blocked: no floor at 3 63 0") || selfFeetPos(w).X != 4 {
					t.Fatalf("placed=%v feet=%v said=%v", placed, selfFeetPos(w), ctx.said)
				}
				return
			}
			if selfFeetPos(w) != (miner.Pos{Y: 64}) || !strings.Contains(said, "back at the start") {
				t.Fatalf("not home: placed=%v feet=%v said=%v", placed, selfFeetPos(w), ctx.said)
			}
			floorHoles := 0
			for _, h := range tc.holes {
				if h[1] == 63 {
					floorHoles++
				}
			}
			if len(placed) != floorHoles {
				t.Fatalf("placed %v for holes %v", placed, tc.holes)
			}
			for _, p := range placed {
				if p[1] != 63 {
					t.Fatalf("placed %v, want only floor blocks", placed)
				}
			}
			if w.Self.HeldSlot != 0 {
				t.Fatalf("pickaxe not back in hand: slot %d", w.Self.HeldSlot)
			}
		})
	}
}

// Being out of food stops the digging, but never the walk home; low health still stops both.
func TestAutoTunnelWalksHomeHungry(t *testing.T) {
	for _, tc := range []struct {
		name           string
		hunger, health float32
		home           bool
	}{
		{"no food left", 6, 20, true},
		{"starving", 0, 20, true},
		{"nearly dead", 0, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, blocks := netherTunnelWorld(-4, 12, 58, 72, -4, 4)
			at := NewAutoTunnel()
			at.setConfigDir(t.TempDir())
			ctx := &fakeCtx{}
			m := NewManager(ctx, w, "", []Module{at})
			_, _ = m.Command(".autotunnel start east 6")
			driveTunnel(m, w, blocks, 1, 1500)
			for i, it := range w.Inventory {
				if autoeatIsFood(w.ItemName(it)) {
					w.Inventory[i] = protocol.ItemInstance{}
				}
			}
			w.Self.Hunger, w.Self.Health = tc.hunger, tc.health
			_, _ = m.Command(".autotunnel home")
			driveTunnel(m, w, blocks, 4000, 400)
			said := strings.Join(ctx.said, "\n")
			if tc.home && (selfFeetPos(w) != (miner.Pos{Y: 64}) || !strings.Contains(said, "back at the start")) {
				t.Fatalf("stayed at %v: %v", selfFeetPos(w), ctx.said)
			}
			if !tc.home && (selfFeetPos(w).X == 0 || !strings.Contains(said, "low health")) {
				t.Fatalf("walked to %v with %v health: %v", selfFeetPos(w), tc.health, ctx.said)
			}
		})
	}
}

// Near a lava sea there are dozens of debris to leave alone: one chat line, not one each.
func TestAutoTunnelTellsAboutManySkippedDebrisOnce(t *testing.T) {
	w, blocks := netherTunnelWorld(-6, 24, 58, 74, -10, 10)
	for _, p := range []protocol.BlockPos{{8, 64, 6}, {12, 64, -6}, {16, 64, 6}} {
		blocks[p] = "minecraft:ancient_debris"
		blocks[protocol.BlockPos{p[0], p[1] + 1, p[2]}] = "minecraft:lava"
	}
	skips := func(ctx *fakeCtx) (out []string) {
		for _, s := range ctx.said {
			if strings.Contains(s, "skipping") {
				out = append(out, s)
			}
		}
		return out
	}
	ctx, at, m := debrisRun(t, w, "debris")
	driveTunnel(m, w, blocks, 1, 20)
	if got := skips(ctx); len(got) != 1 || !strings.Contains(got[0], "skipping 3 Ancient Debris") || !strings.Contains(got[0], "8 64 6") {
		t.Fatalf("three skipped at once: %q", got)
	}
	// One more a moment later waits its turn, then is told with its reason.
	m.mu.Lock()
	at.skipDebris(ctx, miner.Pos{X: 20, Y: 64}, "lava above it", true)
	early := len(skips(ctx))
	at.tickCount = at.skipSayAt
	at.saySkipped(ctx)
	at.saySkipped(ctx)
	m.mu.Unlock()
	if got := skips(ctx); early != 1 || len(got) != 2 || !strings.Contains(got[1], "at 20 64 0: lava above it") {
		t.Fatalf("one more: early=%d said=%q", early, got)
	}
}
