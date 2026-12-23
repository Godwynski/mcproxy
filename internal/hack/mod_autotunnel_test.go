package hack

import (
	"math"
	"strings"
	"testing"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func netherTunnelWorld(minX, maxX, minY, maxY, minZ, maxZ int32) (*World, map[protocol.BlockPos]string) {
	blocks := make(map[protocol.BlockPos]string)
	for x := minX; x <= maxX; x++ {
		for y := minY; y <= maxY; y++ {
			for z := minZ; z <= maxZ; z++ {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
			}
		}
	}
	// Standing chamber at (0, 64, 0) & (0, 65, 0)
	blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:air"
	blocks[protocol.BlockPos{0, 65, 0}] = "minecraft:air"

	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		Dimension:       packet.DimensionNether,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Yaw:             -90, // facing +X (east)
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 1},
			{Name: "minecraft:netherite_pickaxe", RuntimeID: 2},
			{Name: "minecraft:iron_pickaxe", RuntimeID: 3},
			{Name: "minecraft:netherrack", RuntimeID: 4},
			{Name: "minecraft:cobblestone", RuntimeID: 5},
			{Name: "minecraft:diamond_shovel", RuntimeID: 6},
			{Name: "minecraft:cooked_chicken", RuntimeID: 7},
			{Name: "minecraft:ancient_debris", RuntimeID: 8},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		return name, ok
	}
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if _, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return 1, true
		}
		return 0, false
	}
	// Like the proxy's chunk cache scan: every known block in the sphere whose state hash matches.
	hashes := map[string]map[uint32]bool{}
	w.ScanBlocksNear = func(_ int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		var hits []BlockHit
		for p, name := range blocks {
			d := mgl32.Vec3{float32(p[0]) + 0.5 - px, float32(p[1]) + 0.5 - py, float32(p[2]) + 0.5 - pz}
			if d.Len() > radius {
				continue
			}
			ids, ok := hashes[name]
			if !ok {
				ids = xray.ResolveBlockHashes(strings.TrimPrefix(name, "minecraft:"))
				hashes[name] = ids
			}
			for id := range ids {
				if match(id) {
					hits = append(hits, BlockHit{X: p[0], Y: p[1], Z: p[2], ID: id})
					break
				}
			}
		}
		return hits
	}
	w.Inventory[0] = item(2, 1)  // netherite_pickaxe
	w.Inventory[1] = item(4, 64) // netherrack for bridging/sealing
	w.Inventory[7] = item(7, 16) // cooked_chicken for food reserve
	w.Self.HeldSlot = 0
	return w, blocks
}

func driveTunnel(m *Manager, w *World, blocks map[protocol.BlockPos]string, startTick uint64, steps int) (broken []protocol.BlockPos, placed []protocol.BlockPos, finalPos mgl32.Vec3) {
	pos := w.Self.Pos
	yaw := w.Self.Yaw
	for i := 0; i < steps; i++ {
		tick := startTick + uint64(i)
		m.mu.Lock()
		for _, mod := range m.modules {
			if mod.Enabled() {
				_ = mod.OnTick(m.ctx, w)
			}
		}
		m.mu.Unlock()

		in := authInput(pos, tick)
		in.Yaw = yaw
		outPK, drop := m.HandleClient(in)
		if drop || outPK == nil {
			continue
		}
		out := outPK.(*packet.PlayerAuthInput)
		pos = out.Position

		if acts, ok := out.BlockActions.Value(); ok {
			for _, a := range acts {
				if a.Action == protocol.PlayerActionPredictDestroyBlock {
					blocks[a.BlockPos] = "minecraft:air"
					broken = append(broken, a.BlockPos)
				}
			}
		}
		if inter, ok := out.ItemInteractionData.Value(); ok && inter.ActionType == protocol.UseItemActionClickBlock {
			tp := inter.BlockPosition
			switch inter.BlockFace {
			case 0:
				tp[1]--
			case 1:
				tp[1]++
			case 2:
				tp[2]--
			case 3:
				tp[2]++
			case 4:
				tp[0]--
			case 5:
				tp[0]++
			}
			itName := w.ItemName(inter.HeldItem)
			if itName == "" && int(inter.HotBarSlot) < len(w.Inventory) {
				itName = w.ItemName(w.Inventory[inter.HotBarSlot])
			}
			if itName != "" {
				blocks[tp] = itName
				placed = append(placed, tp)
			}
		}

		// Stop early once AutoTunnel finishes & releases puppet.
		m.mu.Lock()
		at := m.byID["autotunnel"].(*AutoTunnel)
		done := !at.Enabled() && at.state == tunnelStateHalted
		m.mu.Unlock()
		if done && i > 0 {
			break
		}
	}
	return broken, placed, pos
}

func TestAutoTunnelStraightNetherLengthAndTopDown(t *testing.T) {
	w, blocks := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
	ctx := &fakeCtx{}
	at := NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})

	if handled, err := m.Command(".autotunnel start east 5"); !handled || err != nil {
		t.Fatalf(".autotunnel start: handled=%v err=%v", handled, err)
	}
	if !at.Enabled() || at.dir != (miner.Pos{X: 1, Z: 0}) {
		t.Fatalf("expected enabled heading east (1,0), got enabled=%v dir=%v", at.Enabled(), at.dir)
	}

	broken, _, finalPos := driveTunnel(m, w, blocks, 1, 200)
	if at.Enabled() || at.state != tunnelStateHalted {
		t.Fatalf("expected Tunnel to stop cleanly after 5 blocks; enabled=%v state=%v note=%q",
			at.Enabled(), at.state, at.statusNote)
	}
	if at.advanced != 5 {
		t.Fatalf("advanced = %d, want 5 (blocksDug=%d)", at.advanced, at.blocksDug)
	}
	if finalX := math.Floor(float64(finalPos.X())); finalX != 5 {
		t.Fatalf("final player X = %v (floor=%v), want 5", finalPos.X(), finalX)
	}
	// Verify top-down order on block 1: (1,65,0) broken before (1,64,0).
	headIdx, feetIdx := -1, -1
	for i, bp := range broken {
		if bp == (protocol.BlockPos{1, 65, 0}) && headIdx < 0 {
			headIdx = i
		}
		if bp == (protocol.BlockPos{1, 64, 0}) && feetIdx < 0 {
			feetIdx = i
		}
	}
	if headIdx < 0 || feetIdx < 0 || headIdx >= feetIdx {
		t.Fatalf("expected head (1,65,0) before feet (1,64,0); broken=%v", broken)
	}
}

func TestAutoTunnelStraightStartsOnASlab(t *testing.T) {
	w, blocks := netherTunnelWorld(-2, 12, 60, 70, -3, 3)
	blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:polished_blackstone_brick_slab"
	blocks[protocol.BlockPos{3, 63, 0}] = "minecraft:polished_blackstone_brick_slab"
	w.Self.Pos[1] -= 0.5
	ctx, at := &fakeCtx{}, NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	if handled, err := m.Command(".autotunnel start east 6"); !handled || err != nil || !at.Enabled() {
		t.Fatalf("start: %v %v %v", handled, err, ctx.said)
	}
	broken, _, pos := driveTunnel(m, w, blocks, 1, 900)
	if len(broken) != 12 || pos[0] < 6 {
		t.Fatalf("broke %v, ended at %v, said=%v", broken, pos, ctx.said)
	}
	for _, b := range broken {
		if b[1] != 64 && b[1] != 65 {
			t.Fatalf("dug %v, want the tunnel at the height of the slab's top cell", b)
		}
	}
}

func TestAutoTunnelStopsOrDetoursAroundLavaAndNeverBreaksTouchingLava(t *testing.T) {
	t.Run("detour_false_halts_without_breaking_into_lava", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
		// Place lava at x=2 feet level; breaking x=1 touches lava at x=2 -> must NOT break x=1.
		blocks[protocol.BlockPos{2, 64, 0}] = "minecraft:lava"
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "detour", "false")
		_ = m.Set("autotunnel", "lava_margin", "1")
		_, _ = m.Command(".autotunnel start east 6")

		broken, _, _ := driveTunnel(m, w, blocks, 1, 60)
		for _, bp := range broken {
			if bp.X() >= 1 {
				t.Fatalf("broke unsafe block %v adjacent to lava at (2,64,0)", bp)
			}
		}
		if at.Enabled() || !strings.Contains(at.haltReason, "lava") {
			t.Fatalf("expected halt mentioning lava, enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
	})

	t.Run("detour_true_routes_around_lava_pocket_and_resumes_centerline", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 14, 60, 70, -8, 8)
		// Lava pocket right across x=2,3 at z=0.
		blocks[protocol.BlockPos{2, 64, 0}] = "minecraft:lava"
		blocks[protocol.BlockPos{2, 65, 0}] = "minecraft:lava"
		blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:lava"
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "detour", "true")
		_ = m.Set("autotunnel", "lava_margin", "2")
		_ = m.Set("autotunnel", "detour_range", "6")
		_, _ = m.Command(".autotunnel start east 6")

		broken, _, finalPos := driveTunnel(m, w, blocks, 1, 500)
		if at.Enabled() {
			t.Fatalf("expected completion of 6-block tunnel after detour, still enabled (%s)", at.statusLine(w))
		}
		if at.detours < 1 {
			t.Fatalf("expected detours >= 1, got %d", at.detours)
		}
		if at.advanced < 6 {
			t.Fatalf("expected advanced >= 6, got %d (note=%q)", at.advanced, at.statusNote)
		}
		if math.Floor(float64(finalPos.X())) < 6 {
			t.Fatalf("expected X >= 6 past lava pocket, got %v", finalPos.X())
		}
		// Must never break a block directly adjacent to lava.
		for _, bp := range broken {
			if bp == (protocol.BlockPos{1, 64, 0}) || bp == (protocol.BlockPos{1, 65, 0}) {
				t.Fatalf("detour broke unsafe block %v right next to lava!", bp)
			}
		}
	})

	t.Run("lava_margin_2_detects_lava_3_blocks_ahead", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
		// Player at x=0, lava at x=3 (so x=1 and x=2 are solid netherrack).
		blocks[protocol.BlockPos{3, 64, 0}] = "minecraft:lava"
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "detour", "false")
		_ = m.Set("autotunnel", "lava_margin", "2")
		_, _ = m.Command(".autotunnel start east 6")

		broken, _, _ := driveTunnel(m, w, blocks, 1, 50)
		if len(broken) != 0 {
			t.Fatalf("lava_margin=2 should stop before x=1 when lava is at x=3, broke %v", broken)
		}
		if at.Enabled() || !strings.Contains(at.haltReason, "lava") {
			t.Fatalf("expected halt for lava ahead, enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
	})

	t.Run("ceiling_lava_and_falling_gravel_avoided", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 12, 60, 72, -8, 8)
		// Falling gravel above (1,65,0) and ceiling lava at (2,67,0).
		blocks[protocol.BlockPos{1, 66, 0}] = "minecraft:gravel"
		blocks[protocol.BlockPos{2, 67, 0}] = "minecraft:flowing_lava"
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "detour", "false")
		_, _ = m.Command(".autotunnel start east 4")

		broken, _, _ := driveTunnel(m, w, blocks, 1, 50)
		if len(broken) != 0 {
			t.Fatalf("expected 0 blocks broken under gravel hazard, got %v", broken)
		}
		if at.Enabled() || !strings.Contains(at.haltReason, "gravel") {
			t.Fatalf("expected halt for falling gravel, got enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
	})
}

func TestAutoTunnelBridgesSafeGapAndRejectsUnbridgeableGap(t *testing.T) {
	t.Run("bridges_one_block_chasm_and_continues", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 10, 60, 70, -4, 4)
		// Create a 1-wide air chasm at x=2 (air at y=63, y=64, y=65).
		blocks[protocol.BlockPos{2, 63, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{2, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{2, 65, 0}] = "minecraft:air"

		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "bridge_gaps", "true")
		_ = m.Set("autotunnel", "detour", "false")
		_, _ = m.Command(".autotunnel start east 4")

		_, placed, _ := driveTunnel(m, w, blocks, 1, 260)
		foundBridge := false
		for _, p := range placed {
			if p == (protocol.BlockPos{2, 63, 0}) {
				foundBridge = true
			}
		}
		if !foundBridge {
			t.Fatalf("expected Tunnel to bridge gap at (2,63,0); placed=%v status=%q", placed, at.statusLine(w))
		}
		if at.advanced < 4 || at.Enabled() {
			t.Fatalf("expected tunnel to finish 4 blocks across bridged gap; enabled=%v adv=%d note=%q",
				at.Enabled(), at.advanced, at.statusNote)
		}
	})

	t.Run("halts_over_gap_when_bridge_disabled", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 10, 60, 70, -4, 4)
		blocks[protocol.BlockPos{1, 63, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{1, 65, 0}] = "minecraft:air"

		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "bridge_gaps", "false")
		_ = m.Set("autotunnel", "detour", "false")
		_, _ = m.Command(".autotunnel start east 4")

		_, placed, finalPos := driveTunnel(m, w, blocks, 1, 40)
		if len(placed) != 0 || at.Enabled() {
			t.Fatalf("expected halt without bridging; placed=%v enabled=%v", placed, at.Enabled())
		}
		if math.Floor(float64(finalPos.X())) != 0 {
			t.Fatalf("walked into unbridged gap! final X = %v", finalPos.X())
		}
	})
}

func TestAutoTunnelEmergencyRetreatSealVitalsAndDebris(t *testing.T) {
	t.Run("emergency_retreat_and_seal_on_sudden_lava", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-6, 12, 60, 70, -4, 4)
		// Open tunnel from x=-2..3 so breadcrumbs exist back along -X.
		for x := int32(-2); x <= 3; x++ {
			blocks[protocol.BlockPos{x, 64, 0}] = "minecraft:air"
			blocks[protocol.BlockPos{x, 65, 0}] = "minecraft:air"
		}
		w.Self.Pos = mgl32.Vec3{3.5, 64 + EyeHeight, 0.5}

		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_, _ = m.Command(".autotunnel start east 10")
		// Push breadcrumbs back to x=0 so AutoTunnel has safe cells to retreat into.
		for x := int32(0); x <= 3; x++ {
			at.breadcrumbs.Push(miner.Pos{X: x, Y: 64, Z: 0})
		}
		at.breadcrumbs.Push(miner.Pos{X: 3, Y: 64, Z: 0})

		// Suddenly spawn lava at (4, 64, 0) adjacent to player at (3, 64, 0).
		blocks[protocol.BlockPos{4, 64, 0}] = "minecraft:lava"
		_, placed, finalPos := driveTunnel(m, w, blocks, 1, 140)
		if at.Enabled() || !strings.Contains(at.haltReason, "emergency retreat") {
			t.Fatalf("expected emergency retreat halt, enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
		if math.Floor(float64(finalPos.X())) >= 3 {
			t.Fatalf("expected retreat behind x=3, finalPos.X = %v", finalPos.X())
		}
		if len(placed) == 0 {
			t.Fatalf("expected tunnel seal placement during lava retreat, placed=%v", placed)
		}
	})

	t.Run("halts_on_damage_or_hostile_mob", func(t *testing.T) {
		w, _ := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		w.Self.Health = 20
		_, _ = m.Command(".autotunnel start east 10")

		// Drop health by 4 -> must halt cleanly on damage.
		w.Self.Health = 16
		m.tickOnce()
		if at.Enabled() || !strings.Contains(at.haltReason, "took damage") {
			t.Fatalf("expected halt on damage, enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}

		// Nearby blaze with line of sight triggers retreat/halt.
		w2, blocks2 := netherTunnelWorld(-5, 12, 60, 70, -4, 4)
		for x := int32(-3); x <= 4; x++ {
			blocks2[protocol.BlockPos{x, 64, 0}] = "minecraft:air"
			blocks2[protocol.BlockPos{x, 65, 0}] = "minecraft:air"
		}
		spawnMob(w2, 42, "minecraft:blaze", mgl32.Vec3{3.5, 64, 0.5})
		at2 := NewAutoTunnel()
		m2 := NewManager(&fakeCtx{}, w2, "", []Module{at2})
		_, _ = m2.Command(".autotunnel start east 10")
		driveTunnel(m2, w2, blocks2, 1, 30)
		if at2.Enabled() || !strings.Contains(at2.haltReason, "blaze") {
			t.Fatalf("expected halt near blaze, enabled=%v reason=%q", at2.Enabled(), at2.haltReason)
		}
	})

	t.Run("respects_pick_reserve_and_spots_ancient_debris", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
		blocks[protocol.BlockPos{1, 64, 1}] = "minecraft:ancient_debris"
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "stop_on_debris", "true")
		_, _ = m.Command(".autotunnel start east 5")

		driveTunnel(m, w, blocks, 1, 20)
		if at.Enabled() || !strings.Contains(at.haltReason, "Ancient Debris") {
			t.Fatalf("expected stop on ancient debris, enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
		foundMsg := false
		for _, s := range ctx.said {
			if strings.Contains(s, "Ancient Debris") && strings.Contains(s, "1 64 1") {
				foundMsg = true
			}
		}
		if !foundMsg {
			t.Fatalf("expected Ancient Debris chat announcement, said=%v", ctx.said)
		}

		// Low-durability pickaxe below pick_reserve halts cleanly before digging.
		w2, _ := netherTunnelWorld(-3, 12, 60, 70, -4, 4)
		w2.Inventory[0] = damagedItem(2, 2026) // netherite pick (max 2031) -> 5 left < reserve 15
		at2 := NewAutoTunnel()
		m2 := NewManager(&fakeCtx{}, w2, "", []Module{at2})
		_, _ = m2.Command(".autotunnel start east 5")
		if _, reason := tunnelToolFor(w2, "minecraft:netherrack", 15); !strings.Contains(reason, "reserve") {
			t.Fatalf("expected reserve refusal, got %q", reason)
		}
		driveTunnel(m2, w2, map[protocol.BlockPos]string{}, 1, 5)
		if at2.Enabled() {
			t.Fatalf("expected halt when pickaxe durability < reserve")
		}
	})
}

func TestAutoTunnelMutualExclusionAndLiveState(t *testing.T) {
	w, _ := netherTunnelWorld(-3, 10, 60, 70, -4, 4)
	ctx := &fakeCtx{}
	at := NewAutoTunnel()
	pm := NewPacketMove()
	dm := NewDiamondMiner()
	m := NewManager(ctx, w, "", []Module{at, pm, dm})

	if _, err := m.Command(".autotunnel start east 10"); err != nil {
		t.Fatal(err)
	}
	st := m.LiveState()
	if want := "Tunneling east · 0 of 10 blocks · 0 dug"; st.Tunnel != want {
		t.Fatalf("LiveState.Tunnel = %q, want %q", st.Tunnel, want)
	}
	if !w.Self.AutoTunnelActive() {
		t.Fatal("expected w.Self.TunnelActive() == true")
	}

	// PacketMove refuses .goto while AutoTunnel is active.
	_, _ = m.Command(".goto 2 64 0")
	if pm.Enabled() {
		t.Fatal("Move should not start while Tunnel is active")
	}

	// Disabling cleanly releases AutoTunnel claim and updates LiveState.
	if err := m.SetEnabled("autotunnel", false); err != nil {
		t.Fatal(err)
	}
	if w.Self.AutoTunnelActive() {
		t.Fatal("expected w.Self.TunnelActive() == false after disable")
	}
	if st2 := m.LiveState(); st2.Tunnel != "" {
		t.Fatalf("LiveState.Tunnel after disable = %q, want empty", st2.Tunnel)
	}

	// AutoTunnel refuses to enable while DiamondMiner is active.
	_ = m.SetEnabled("diamondminer", true)
	if err := at.OnEnable(ctx, w); err == nil || !strings.Contains(err.Error(), "Diamond Miner") {
		t.Fatalf("expected Diamond Miner conflict error, got %v", err)
	}
}

func TestAutoTunnelNetherBlockHardnessKnown(t *testing.T) {
	w, _ := netherTunnelWorld(-1, 1, 63, 66, -1, 1)
	pick := w.Inventory[0]
	for _, b := range []string{
		"minecraft:netherrack",
		"minecraft:crimson_nylium",
		"minecraft:warped_nylium",
		"minecraft:polished_blackstone",
		"minecraft:nether_brick",
		"minecraft:quartz_ore",
		"minecraft:glowstone",
		"minecraft:bone_block",
		"minecraft:magma",
	} {
		ticks, ok := breakTicksFor(w, b, pick)
		if !ok || ticks < 1 {
			t.Fatalf("breakTicksFor(%q) = (%d, %v), want known >= 1", b, ticks, ok)
		}
	}
}

func TestAutoTunnel3x3SettingsAndDefaults(t *testing.T) {
	at := NewAutoTunnel()
	if !strings.Contains(at.Description(), "1×2") || !strings.Contains(at.Description(), "Ancient Debris") || !strings.Contains(at.Description(), "3×3") {
		t.Fatalf("unexpected description: %q", at.Description())
	}

	wantModeOpts := []string{"regular", "debris", "3x3"}
	if len(at.mode.Options) != len(wantModeOpts) {
		t.Fatalf("mode.Options = %v, want %v", at.mode.Options, wantModeOpts)
	}
	for i, opt := range wantModeOpts {
		if at.mode.Options[i] != opt {
			t.Fatalf("mode.Options[%d] = %q, want %q", i, at.mode.Options[i], opt)
		}
	}

	wantDirOpts := []string{"facing", "facing8", "north", "south", "east", "west", "ne", "nw", "se", "sw", "follow"}
	if len(at.direction.Options) != len(wantDirOpts) {
		t.Fatalf("direction.Options = %v, want %v", at.direction.Options, wantDirOpts)
	}
	for i, opt := range wantDirOpts {
		if at.direction.Options[i] != opt {
			t.Fatalf("direction.Options[%d] = %q, want %q", i, at.direction.Options[i], opt)
		}
	}

	// Verify all 14 settings under "3×3 Tunnel & Surroundings" section & their defaults.
	type settingExpect struct {
		id  string
		val string
	}
	wants := []settingExpect{
		{"walk_mode", "auto"},
		{"pace", "walk"},
		{"slope", "flat"},
		{"tunnel_width", "3"},
		{"tunnel_height", "3"},
		{"dig_interior", "true"},
		{"clear_lava", "true"},
		{"build_floor", "true"},
		{"build_walls", "true"},
		{"build_ceiling", "true"},
		{"build_corners", "true"},
		{"block_source", "auto"},
		{"air_place", "false"},
		{"bore_reach", "5"},
		{"lookahead", "4"},
		{"place_per_tick", "8"},
	}
	byID := map[string]Setting{}
	for _, s := range at.Settings() {
		byID[s.ID()] = s
	}
	for _, w := range wants {
		s, ok := byID[w.id]
		if !ok {
			t.Fatalf("missing setting %q", w.id)
		}
		if s.String() != w.val {
			t.Fatalf("setting %q default = %q, want %q", w.id, s.String(), w.val)
		}
		if grp := at.settingGroup(w.id); grp != "3×3 Tunnel & Surroundings" {
			t.Fatalf("setting %q group = %q, want %q", w.id, grp, "3×3 Tunnel & Surroundings")
		}
	}
	if at.tunnelWidth.Min != 1 || at.tunnelWidth.Max != 5 {
		t.Fatalf("tunnelWidth bounds = [%d,%d], want [1,5]", at.tunnelWidth.Min, at.tunnelWidth.Max)
	}
	if at.tunnelHeight.Min != 2 || at.tunnelHeight.Max != 4 {
		t.Fatalf("tunnelHeight bounds = [%d,%d], want [2,4]", at.tunnelHeight.Min, at.tunnelHeight.Max)
	}
	if at.boreReach.Min != 3 || at.boreReach.Max != 7 {
		t.Fatalf("boreReach bounds = [%d,%d], want [3,7]", at.boreReach.Min, at.boreReach.Max)
	}
	if at.lookahead.Min != 1 || at.lookahead.Max != 6 {
		t.Fatalf("lookahead bounds = [%d,%d], want [1,6]", at.lookahead.Min, at.lookahead.Max)
	}
	if at.placePerTick.Min != 1 || at.placePerTick.Max != 16 {
		t.Fatalf("placePerTick bounds = [%d,%d], want [1,16]", at.placePerTick.Min, at.placePerTick.Max)
	}
}

func TestAutoTunnel3x3CommandsAndBlockSelection(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 4, 60, 70, -4, 4)
	ctx := &fakeCtx{}
	at := NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})

	// Full 3x3 command with walkMode, pace, slope, diagonal direction, and length.
	if handled, err := m.Command(".autotunnel start 3x3 manual sprint_jump up ne 40"); !handled || err != nil {
		t.Fatalf("start 3x3: handled=%v err=%v", handled, err)
	}
	if !at.Enabled() || !at.boreMode || at.debrisMode {
		t.Fatalf("expected enabled boreMode=true debrisMode=false; enabled=%v bore=%v debris=%v",
			at.Enabled(), at.boreMode, at.debrisMode)
	}
	if at.mode.Value != "3x3" || at.walkMode.Value != "manual" || at.pace.Value != "sprint_jump" ||
		at.slope.Value != "up" || at.direction.Value != "ne" || at.length.Value != 40 {
		t.Fatalf("unexpected settings: mode=%s walk=%s pace=%s slope=%s dir=%s len=%d",
			at.mode.Value, at.walkMode.Value, at.pace.Value, at.slope.Value, at.direction.Value, at.length.Value)
	}
	if at.dir != (miner.Pos{X: 1, Z: -1}) {
		t.Fatalf("dir = %v, want {1, 0, -1}", at.dir)
	}
	st := at.statusLine(w)
	if want := "3×3 tunnel northeast · 0 of 40 blocks · 0 dug"; st != want {
		t.Fatalf("statusLine = %q, want %q", st, want)
	}
	_ = m.SetEnabled("autotunnel", false)

	// Aliases: highway -> 3x3, run -> sprint, stairs_down -> down, northeast -> ne.
	if _, err := m.Command(".autotunnel start highway auto run stairs_down northeast 15"); err != nil {
		t.Fatalf("start highway aliases: %v", err)
	}
	if !at.boreMode || at.mode.Value != "3x3" || at.walkMode.Value != "auto" ||
		at.pace.Value != "sprint" || at.slope.Value != "down" || at.direction.Value != "ne" || at.length.Value != 15 {
		t.Fatalf("alias mismatch: bore=%v mode=%s walk=%s pace=%s slope=%s dir=%s len=%d",
			at.boreMode, at.mode.Value, at.walkMode.Value, at.pace.Value, at.slope.Value, at.direction.Value, at.length.Value)
	}
	_ = m.SetEnabled("autotunnel", false)

	// Aliases: bore -> 3x3, runjump -> sprint_jump, southwest -> sw.
	if _, err := m.Command(".autotunnel start bore runjump southwest 0"); err != nil {
		t.Fatalf("start bore aliases: %v", err)
	}
	if !at.boreMode || at.pace.Value != "sprint_jump" || at.direction.Value != "sw" || at.length.Value != 0 {
		t.Fatalf("alias mismatch 2: bore=%v pace=%s dir=%s len=%d",
			at.boreMode, at.pace.Value, at.direction.Value, at.length.Value)
	}
	_ = m.SetEnabled("autotunnel", false)

	// Floor-only 3x3 in open space without a pickaxe starts cleanly.
	w.Inventory[0] = protocol.ItemInstance{}
	_ = m.Set("autotunnel", "dig_interior", "false")
	if _, err := m.Command(".autotunnel start 3x3 east 10"); err != nil {
		t.Fatalf("start floor-only without pickaxe: %v", err)
	}
	if !at.Enabled() || !at.boreMode {
		t.Fatalf("expected 3x3 floor-only start without pickaxe, said=%v", ctx.said)
	}
	_ = m.SetEnabled("autotunnel", false)

	// Setting mode=3x3 and toggling AutoTunnel on via OnEnable starts boreMode.
	if err := m.Set("autotunnel", "mode", "3x3"); err != nil {
		t.Fatalf("set mode=3x3: %v", err)
	}
	if err := m.SetEnabled("autotunnel", true); err != nil {
		t.Fatalf("enable autotunnel in 3x3 mode: %v", err)
	}
	if !at.boreMode || at.debrisMode {
		t.Fatalf("OnEnable with mode=3x3: boreMode=%v debrisMode=%v", at.boreMode, at.debrisMode)
	}
	_ = m.SetEnabled("autotunnel", false)

	// .autotunnel block commands.
	if _, err := m.Command(".autotunnel block blackstone"); err != nil {
		t.Fatal(err)
	}
	if at.customBlock != "minecraft:blackstone" || at.blockSource.Value != "blackstone" {
		t.Fatalf("after block blackstone: custom=%q source=%q", at.customBlock, at.blockSource.Value)
	}
	if _, err := m.Command(".autotunnel block cobbled_deepslate"); err != nil {
		t.Fatal(err)
	}
	if at.customBlock != "minecraft:cobbled_deepslate" || at.blockSource.Value != "auto" {
		t.Fatalf("after block cobbled_deepslate: custom=%q source=%q", at.customBlock, at.blockSource.Value)
	}
	if _, err := m.Command(".autotunnel block held"); err != nil {
		t.Fatal(err)
	}
	if at.customBlock != "" || at.blockSource.Value != "held" {
		t.Fatalf("after block held: custom=%q source=%q", at.customBlock, at.blockSource.Value)
	}
	if _, err := m.Command(".autotunnel block auto"); err != nil {
		t.Fatal(err)
	}
	if at.customBlock != "" || at.blockSource.Value != "auto" {
		t.Fatalf("after block auto: custom=%q source=%q", at.customBlock, at.blockSource.Value)
	}
	_, _ = m.Command(".autotunnel block")
	if last := ctx.said[len(ctx.said)-1]; !strings.Contains(last, "auto") {
		t.Fatalf("expected block status to mention auto, got %q", last)
	}
}

func TestAutoTunnelResolvedDir8And4WayFallback(t *testing.T) {
	w, _ := netherTunnelWorld(-2, 2, 60, 70, -2, 2)
	at := NewAutoTunnel()

	// Explicit 8-way directions.
	cases := []struct {
		dir    string
		dx, dz int32
	}{
		{"north", 0, -1},
		{"south", 0, 1},
		{"east", 1, 0},
		{"west", -1, 0},
		{"ne", 1, -1},
		{"nw", -1, -1},
		{"se", 1, 1},
		{"sw", -1, 1},
	}
	for _, tc := range cases {
		if err := at.direction.Set(tc.dir); err != nil {
			t.Fatalf("set direction %q: %v", tc.dir, err)
		}
		dx, dz := at.resolvedDir8(w)
		if dx != tc.dx || dz != tc.dz {
			t.Fatalf("resolvedDir8(%q) = (%d,%d), want (%d,%d)", tc.dir, dx, dz, tc.dx, tc.dz)
		}
	}

	// Yaw-based facing8 and follow across all 8 octants.
	yawCases := []struct {
		yaw    float32
		dx, dz int32
	}{
		{0, 0, 1},     // South
		{45, -1, 1},   // SW
		{90, -1, 0},   // West
		{135, -1, -1}, // NW
		{180, 0, -1},  // North
		{-135, 1, -1}, // NE
		{-90, 1, 0},   // East
		{-45, 1, 1},   // SE
	}
	for _, modeDir := range []string{"facing8", "follow"} {
		_ = at.direction.Set(modeDir)
		for _, yc := range yawCases {
			w.Self.Yaw = yc.yaw
			dx, dz := at.resolvedDir8(w)
			if dx != yc.dx || dz != yc.dz {
				t.Fatalf("resolvedDir8(%s, yaw=%v) = (%d,%d), want (%d,%d)", modeDir, yc.yaw, dx, dz, yc.dx, yc.dz)
			}
		}
	}

	// Regular 4-way resolvedDir falls back cleanly to cardinalForward when direction is diagonal/facing8/follow.
	w.Self.Yaw = -90 // East (1, 0)
	for _, d := range []string{"ne", "sw", "facing8", "follow", "facing"} {
		_ = at.direction.Set(d)
		dx, dz := at.resolvedDir(w)
		if dx != 1 || dz != 0 {
			t.Fatalf("resolvedDir(%q, yaw=-90) = (%d,%d), want (1,0)", d, dx, dz)
		}
	}

	// Backward compatibility: starting regular after 3x3 resets boreMode=false and uses 4-way dir.
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{at})
	_ = at.direction.Set("ne")
	if _, err := m.Command(".autotunnel start regular 5"); err != nil {
		t.Fatal(err)
	}
	if at.boreMode || at.debrisMode || at.dir != (miner.Pos{X: 1, Z: 0}) {
		t.Fatalf("regular after diagonal: bore=%v debris=%v dir=%v", at.boreMode, at.debrisMode, at.dir)
	}
}

func TestAutoTunnelKeepTwoFillerStacksIn3x3Mode(t *testing.T) {
	w, _ := netherTunnelWorld(-4, 4, 60, 70, -4, 4)
	for i := 0; i < 36; i++ {
		w.Inventory[i] = item(3, 1) // iron pickaxes (non-junk)
	}
	// Put 3 netherrack stacks: two in hotbar (1=64, 2=32) and one in main inventory (9=64).
	w.Inventory[1] = item(4, 64)
	w.Inventory[2] = item(4, 32)
	w.Inventory[9] = item(4, 64)

	// Regular/debris keeps only 1 stack (slot 1), dropping slot 9 first.
	slot1, ok1 := tunnelJunkSlot(w)
	if !ok1 || slot1 != 9 {
		t.Fatalf("tunnelJunkSlot = (%d, %v), want (9, true)", slot1, ok1)
	}

	// 3x3 keeps up to 2 stacks of tunnelPlaceBlocks (slot 1 and slot 9), dropping the smaller slot 2.
	keep := tunnelKeepBridgeSlots(w, 2)
	if len(keep) != 2 || !keep[1] || !keep[9] {
		t.Fatalf("tunnelKeepBridgeSlots(2) = %v, want slots 1 and 9 kept", keep)
	}
	slot2, ok2 := tunnelJunkSlotKeep(w, keep)
	if !ok2 || slot2 != 2 {
		t.Fatalf("tunnelJunkSlotKeep = (%d, %v), want (2, true)", slot2, ok2)
	}

	// When only 2 stacks exist total in 3x3 mode, neither is dropped as junk.
	w.Inventory[2] = item(3, 1)
	keep2 := tunnelKeepBridgeSlots(w, 2)
	if slot3, ok3 := tunnelJunkSlotKeep(w, keep2); ok3 {
		t.Fatalf("expected no junk slot when only 2 filler stacks exist, got (%d, true)", slot3)
	}

	// .autotunnel drop junk in boreMode also preserves 2 filler stacks while dropping a 3rd.
	w.Inventory[2] = item(4, 32)
	w.Inventory[7] = item(7, 16) // cooked_chicken so food reserve check allows starting
	ctx := &fakeCtx{}
	at := NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_, _ = m.Command(".autotunnel start 3x3 east 10")
	if !at.boreMode {
		t.Fatalf("expected boreMode=true after start 3x3, said=%v", ctx.said)
	}
	_, _ = m.Command(".autotunnel drop junk")
	if w.Inventory[1].Stack.Count == 0 || w.Inventory[9].Stack.Count == 0 {
		t.Fatalf("drop junk in 3x3 mode must keep 2 filler stacks (slot1=%d, slot9=%d)",
			w.Inventory[1].Stack.Count, w.Inventory[9].Stack.Count)
	}
	if w.Inventory[2].Stack.Count != 0 {
		t.Fatalf("drop junk in 3x3 mode should drop excess 3rd stack (slot2=%d)", w.Inventory[2].Stack.Count)
	}
}

func placedPosForFace(sup protocol.BlockPos, face int32) protocol.BlockPos {
	tp := sup
	switch face {
	case 0:
		tp[1]--
	case 1:
		tp[1]++
	case 2:
		tp[2]--
	case 3:
		tp[2]++
	case 4:
		tp[0]--
	case 5:
		tp[0]++
	}
	return tp
}

func driveTunnel3x3(m *Manager, ctx *fakeCtx, w *World, blocks map[protocol.BlockPos]string, startTick uint64, steps int) (broken, placed []protocol.BlockPos) {
	pos := w.Self.Pos
	yaw := w.Self.Yaw
	sentIdx := len(ctx.toServer)
	for i := 0; i < steps; i++ {
		tick := startTick + uint64(i)
		m.mu.Lock()
		for _, mod := range m.modules {
			if mod.Enabled() {
				_ = mod.OnTick(m.ctx, w)
			}
		}
		m.mu.Unlock()

		in := authInput(pos, tick)
		in.Yaw = yaw
		outPK, drop := m.HandleClient(in)
		if !drop && outPK != nil {
			out := outPK.(*packet.PlayerAuthInput)
			pos = out.Position
			if acts, ok := out.BlockActions.Value(); ok {
				for _, a := range acts {
					if a.Action == protocol.PlayerActionPredictDestroyBlock {
						blocks[a.BlockPos] = "minecraft:air"
						broken = append(broken, a.BlockPos)
					}
				}
			}
		}
		for ; sentIdx < len(ctx.toServer); sentIdx++ {
			tx, ok := ctx.toServer[sentIdx].(*packet.InventoryTransaction)
			if !ok {
				continue
			}
			use, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
			if !ok || use.ActionType != protocol.UseItemActionClickBlock {
				continue
			}
			tp := placedPosForFace(use.BlockPosition, use.BlockFace)
			slot := int(use.HotBarSlot)
			itName := w.ItemName(use.HeldItem)
			if itName == "" && slot >= 0 && slot < len(w.Inventory) {
				itName = w.ItemName(w.Inventory[slot])
			}
			if itName != "" {
				blocks[tp] = itName
				placed = append(placed, tp)
				if slot >= 0 && slot < len(w.Inventory) && w.Inventory[slot].Stack.Count > 0 {
					w.Inventory[slot].Stack.Count--
					if w.Inventory[slot].Stack.Count == 0 {
						w.Inventory[slot] = protocol.ItemInstance{}
					}
				}
			}
		}

		m.mu.Lock()
		at := m.byID["autotunnel"].(*AutoTunnel)
		done := !at.Enabled() && at.state == tunnelStateHalted
		m.mu.Unlock()
		if done && i > 0 {
			break
		}
	}
	return broken, placed
}

func TestAutoTunnel3x3EndToEndIntegration(t *testing.T) {
	t.Run("auto_walk_through_lava_lake_without_false_retreat", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 8, 60, 70, -4, 4)
		// Clear standing 3x3 slice x=0 and make x=1..4 a solid lava pool inside the tunnel + surroundings.
		for y := int32(64); y <= 66; y++ {
			for z := int32(-1); z <= 1; z++ {
				blocks[protocol.BlockPos{0, y, z}] = "minecraft:air"
			}
		}
		for x := int32(1); x <= 4; x++ {
			for y := int32(63); y <= 67; y++ {
				for z := int32(-2); z <= 2; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:lava"
				}
			}
		}
		w.Inventory[1] = item(4, 64)
		w.Inventory[2] = item(4, 64)
		w.Inventory[3] = item(4, 64)
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "avoid_mobs", "off")
		if _, err := m.Command(".autotunnel start 3x3 east 3"); err != nil {
			t.Fatal(err)
		}
		driveTunnel3x3(m, ctx, w, blocks, 1, 220)
		if at.Enabled() || at.haltReason != "completed 3-block 3x3 tunnel" {
			t.Fatalf("unexpected end state: enabled=%v reason=%q note=%q", at.Enabled(), at.haltReason, at.statusNote)
		}
		// Verify slices 1..3 have air interior and solid enclosed floor/walls/ceiling.
		for x := int32(1); x <= 3; x++ {
			for z := int32(-1); z <= 1; z++ {
				if got := blocks[protocol.BlockPos{x, 63, z}]; got != "minecraft:netherrack" {
					t.Fatalf("floor (%d,63,%d) = %q, want netherrack", x, z, got)
				}
				if got := blocks[protocol.BlockPos{x, 67, z}]; got != "minecraft:netherrack" {
					t.Fatalf("ceiling (%d,67,%d) = %q, want netherrack", x, z, got)
				}
				for y := int32(64); y <= 66; y++ {
					if got := blocks[protocol.BlockPos{x, y, z}]; got != "minecraft:air" {
						t.Fatalf("interior (%d,%d,%d) = %q, want air", x, y, z, got)
					}
				}
			}
			for y := int32(64); y <= 66; y++ {
				for _, z := range []int32{-2, 2} {
					if got := blocks[protocol.BlockPos{x, y, z}]; got != "minecraft:netherrack" {
						t.Fatalf("wall (%d,%d,%d) = %q, want netherrack", x, y, z, got)
					}
				}
			}
		}
	})

	t.Run("auto_walk_sprint_jump_and_diagonal_ne", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-6, 8, 60, 70, -8, 6)
		// Open air cavern around NE diagonal.
		for x := int32(-5); x <= 7; x++ {
			for z := int32(-7); z <= 5; z++ {
				for y := int32(63); y <= 68; y++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:air"
				}
			}
		}
		blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:netherrack"
		w.Inventory[1] = item(4, 64)
		w.Inventory[2] = item(4, 64)
		w.Inventory[3] = item(4, 64)
		w.Inventory[4] = item(4, 64)
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "avoid_mobs", "off")
		_ = m.Set("autotunnel", "place_per_tick", "6")
		if _, err := m.Command(".autotunnel start 3x3 auto sprint_jump ne 3"); err != nil {
			t.Fatal(err)
		}
		driveTunnel3x3(m, ctx, w, blocks, 1, 220)
		if at.Enabled() || at.haltReason != "completed 3-block 3x3 tunnel" {
			t.Fatalf("diagonal 3x3 failed: enabled=%v reason=%q", at.Enabled(), at.haltReason)
		}
		// Verify trail recorded 4-connected orthogonal steps for diagonal move.
		for i := 1; i < len(at.trail); i++ {
			d := abs32(at.trail[i].X-at.trail[i-1].X) + abs32(at.trail[i].Z-at.trail[i-1].Z)
			if d != 1 || at.trail[i].Y != at.trail[i-1].Y {
				t.Fatalf("trail[%d->%d] not 4-connected: %v -> %v", i-1, i, at.trail[i-1], at.trail[i])
			}
		}
	})

	t.Run("manual_walk_never_engages_puppet_or_rewrites_player_pose", func(t *testing.T) {
		w, blocks := netherTunnelWorld(-3, 8, 60, 70, -4, 4)
		for x := int32(-2); x <= 6; x++ {
			for z := int32(-3); z <= 3; z++ {
				for y := int32(63); y <= 67; y++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:air"
				}
			}
		}
		blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:netherrack"
		w.Inventory[1] = item(4, 64)
		w.Inventory[2] = item(4, 64)
		ctx := &fakeCtx{}
		at := NewAutoTunnel()
		m := NewManager(ctx, w, "", []Module{at})
		_ = m.Set("autotunnel", "build_walls", "false")
		_ = m.Set("autotunnel", "build_ceiling", "false")
		_ = m.Set("autotunnel", "build_corners", "false")
		_ = m.Set("autotunnel", "dig_interior", "false")
		if _, err := m.Command(".autotunnel start 3x3 manual sprint follow 0"); err != nil {
			t.Fatal(err)
		}
		pos := w.Self.Pos
		for i := 0; i < 15; i++ {
			in := authInput(pos, uint64(i+1))
			in.Yaw = -90 // east
			outPK, drop := m.HandleClient(in)
			if drop {
				t.Fatal("manual walk dropped player packet")
			}
			out := outPK.(*packet.PlayerAuthInput)
			if out.Position != pos || out.Yaw != -90 {
				t.Fatalf("manual walk rewrote pose/yaw: got (%v, %v), want (%v, -90)", out.Position, out.Yaw, pos)
			}
			if at.pup != nil && at.pup.engaged {
				t.Fatal("manual walk must never engage puppet")
			}
		}
		for _, txPK := range ctx.toServer {
			if tx, ok := txPK.(*packet.InventoryTransaction); ok {
				if use, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && use.ActionType == protocol.UseItemActionClickBlock {
					tp := placedPosForFace(use.BlockPosition, use.BlockFace)
					blocks[tp] = "minecraft:netherrack"
				}
			}
		}
		if blocks[protocol.BlockPos{1, 63, 0}] != "minecraft:netherrack" {
			t.Fatalf("expected manual follow mode to bridge floor ahead at (1,63,0), got %q", blocks[protocol.BlockPos{1, 63, 0}])
		}
	})
}
