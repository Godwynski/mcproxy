package hack

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func boreTestWorld(eye mgl32.Vec3, yaw float32, blocks map[protocol.BlockPos]string) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		Dimension:       packet.DimensionNether,
		PlayerPosition:  eye,
		Yaw:             yaw,
		Items: []protocol.ItemEntry{
			{Name: "minecraft:netherite_pickaxe", RuntimeID: 1},
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 2},
			{Name: "minecraft:netherrack", RuntimeID: 3},
			{Name: "minecraft:blackstone", RuntimeID: 4},
			{Name: "minecraft:basalt", RuntimeID: 5},
			{Name: "minecraft:cobblestone", RuntimeID: 6},
			{Name: "minecraft:stone_bricks", RuntimeID: 7},
			{Name: "minecraft:diamond_shovel", RuntimeID: 8},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		if !ok {
			return "minecraft:air", true
		}
		return name, true
	}
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if _, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return 1, true
		}
		return 1, true
	}
	w.Inventory[0] = item(1, 1) // netherite_pickaxe
	w.Inventory[1] = boreBlockItem(3, 64)
	w.Inventory[2] = boreBlockItem(3, 64)
	w.Self.HeldSlot = 0
	return w
}

func boreBlockItem(netID int32, count uint16) protocol.ItemInstance {
	it := item(netID, count)
	it.Stack.BlockRuntimeID = netID + 100
	return it
}

type boreSimResult struct {
	haltReason string
	haltWarn   bool
	broken     []protocol.BlockPos
	placed     []protocol.BlockPos
	trail      []miner.Pos
	blocksDug  int
	goals      []boreMoveGoal
	body       puppetBody
	ticks      int
}

type boreSimOpts struct {
	requireSupport      bool
	rejectLavaPlacement bool
	simulateGravity     bool
	maxTicks            int
}

func runBoreAutoSim(t *testing.T, w *World, blocks map[protocol.BlockPos]string, cfg boreConfig, opts boreSimOpts) boreSimResult {
	t.Helper()
	ctx := &fakeCtx{}
	dir := boreResolveDir(cfg.Direction, w.Self.Yaw)
	origin := selfFeetPos(w)

	var eng boreEngine
	eng.reset(w, origin, dir, w.Self.Yaw)

	var breaker blockBreaker
	breakSlot := -1
	var breakTool, breakBlockName string
	var blocksDug int
	var trail []miner.Pos
	pushTrail := func(p miner.Pos) {
		if len(trail) == 0 || trail[len(trail)-1] != p {
			trail = append(trail, p)
		}
	}

	body := restingBody(w.Self.Pos, true)
	solid := worldTops(w)
	var res boreSimResult

	if opts.maxTicks <= 0 {
		opts.maxTicks = 400
	}

	for tick := uint64(1); tick <= uint64(opts.maxTicks); tick++ {
		w.Self.Tick = tick
		w.Self.Pos = body.feet.Add(mgl32.Vec3{0, EyeHeight, 0})
		w.Self.OnGround = body.onGround

		// Flush any queued server inventory responses if needed.
		for _, pk := range ctx.toServer {
			if _, ok := pk.(*packet.Interact); ok && w.Inv.state == 1 {
				w.Inv.ObserveServer(ctx, &packet.ContainerOpen{WindowID: 2, ContainerType: 0xff})
			}
		}

		ctx.toServer = nil
		if reason, warn := eng.onTick(ctx, w, cfg); reason != "" {
			res.haltReason, res.haltWarn = reason, warn
			res.ticks = int(tick)
			break
		}

		p := authInput(w.Self.Pos, tick)
		p.Yaw = w.Self.Yaw
		p.Delta = body.vel

		reason, warn := eng.step(
			ctx, w, p, cfg,
			&breaker, &breakSlot, &breakTool, &breakBlockName, &blocksDug,
			pushTrail, w.Self.Yaw, mgl32.Vec2{body.vel[0], body.vel[2]}, body.onGround,
		)

		// Process outgoing placement interactions (PlayerAuthInput.ItemInteractionData and InventoryTransactions).
		var uses []*protocol.UseItemTransactionData
		if use, ok := p.ItemInteractionData.Value(); ok && use.ActionType == protocol.UseItemActionClickBlock {
			u := use
			uses = append(uses, &u)
		}
		for _, pk := range ctx.toServer {
			tx, ok := pk.(*packet.InventoryTransaction)
			if !ok {
				continue
			}
			use, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
			if !ok || use.ActionType != protocol.UseItemActionClickBlock {
				continue
			}
			uses = append(uses, use)
		}
		for _, use := range uses {
			slot := int(use.HotBarSlot)
			if slot < 0 || slot >= 9 {
				t.Fatalf("tick %d: invalid hotbar slot %d", tick, slot)
			}
			srvItem := w.Inventory[slot]
			if use.HeldItem.Stack.Count != srvItem.Stack.Count {
				if opts.rejectLavaPlacement {
					// When earlier in-flight lava placements were rejected without resync, BDS rejects stale counts too.
					continue
				}
				t.Fatalf("tick %d: server count mismatch on slot %d: got %d, server has %d",
					tick, slot, use.HeldItem.Stack.Count, srvItem.Stack.Count)
			}
			if srvItem.Stack.Count == 0 {
				t.Fatalf("tick %d: placed from empty slot %d", tick, slot)
			}

			tp := use.BlockPosition
			if use.BlockPosition != (protocol.BlockPos{}) || use.ClickedPosition != (mgl32.Vec3{0.5, 0.5, 0.5}) {
				switch use.BlockFace {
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
			}
			isAirPlace := tp == use.BlockPosition
			if isAirPlace {
				if !cfg.AirPlace {
					t.Fatalf("tick %d: AirPlace used at %v while AirPlace=false", tick, tp)
				}
			} else if opts.requireSupport {
				supName, supOK := w.Block(use.BlockPosition[0], use.BlockPosition[1], use.BlockPosition[2])
				if !supOK || boreIsReplaceable(supName) {
					t.Fatalf("tick %d: clicked non-solid support %v (%q) to place %v", tick, use.BlockPosition, supName, tp)
				}
			}
			if placerHitsPlayer(w.Self.Pos, tp) {
				t.Fatalf("tick %d: placement %v overlaps player hitbox at eye %v", tick, tp, w.Self.Pos)
			}

			curName, _ := w.Block(tp[0], tp[1], tp[2])
			if boreNeedsBreakBeforePlace(curName) {
				t.Fatalf("tick %d: attempted ClickBlock placement into non-replaceable %q at %v without breaking first", tick, curName, tp)
			}
			if opts.rejectLavaPlacement && boreIsFluidOrFire(curName) {
				// Server rejects placement over lava; block stays lava, inventory unchanged.
				continue
			}

			itName := w.ItemName(srvItem)
			if itName == "" {
				t.Fatalf("tick %d: unknown item in slot %d", tick, slot)
			}
			blocks[tp] = itName
			res.placed = append(res.placed, tp)

			srvItem.Stack.Count--
			if srvItem.Stack.Count == 0 {
				srvItem = protocol.ItemInstance{}
			}
			w.Inventory[slot] = srvItem
			w.ObserveServer(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: srvItem})
		}

		// Process BlockActions as an authoritative server.
		if acts, ok := p.BlockActions.Value(); ok {
			for _, act := range acts {
				if act.Action == protocol.PlayerActionPredictDestroyBlock {
					bp := act.BlockPos
					mpos := miner.Pos{X: bp[0], Y: bp[1], Z: bp[2]}
					if lavaTouches(w, mpos) {
						t.Fatalf("tick %d: broke block %v touching lava!", tick, bp)
					}
					blocks[bp] = "minecraft:air"
					res.broken = append(res.broken, bp)
					if opts.simulateGravity {
						for y := bp[1] + 1; ; y++ {
							above := protocol.BlockPos{bp[0], y, bp[2]}
							aname, aok := w.Block(above[0], above[1], above[2])
							if !aok || miner.Classify(aname) != miner.Falling {
								break
							}
							blocks[above] = "minecraft:air"
							blocks[protocol.BlockPos{bp[0], y - 1, bp[2]}] = aname
						}
					}
				}
			}
		}

		g := eng.moveGoal()
		res.goals = append(res.goals, g)

		if reason != "" {
			res.haltReason, res.haltWarn = reason, warn
			res.ticks = int(tick)
			break
		}

		// Simulate Bedrock movement toward boreMoveGoal.
		pg := puppetGoal{
			active:     g.Active,
			target:     g.Target,
			stop:       g.Stop,
			jump:       g.Jump,
			sprint:     g.Sprint,
			sprintJump: g.SprintJump,
		}
		in := body.steer(pg, puppetWalkSpeed)
		body.step(in, puppetWalkSpeed, solid)
	}

	res.trail = trail
	res.blocksDug = blocksDug
	res.body = body
	return res
}

func TestAutoTunnelBoreCardinalSolidDiggingAndTopDown(t *testing.T) {
	t.Run("3x3_solid_netherrack_top_down_and_length_completion", func(t *testing.T) {
		blocks := make(map[protocol.BlockPos]string)
		for x := int32(-1); x <= 8; x++ {
			for y := int32(62); y <= 68; y++ {
				for z := int32(-3); z <= 3; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
				}
			}
		}
		blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{0, 65, 0}] = "minecraft:air"

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Pace:         "walk",
			Length:       4,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			Lookahead:    1,
			PlacePerTick: 4,
			PickReserve:  10,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 300})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 4-block 3x3 tunnel") {
			t.Fatalf("unexpected halt: reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		if len(res.placed) != 0 {
			t.Fatalf("solid netherrack tunnel should place 0 blocks, placed %d", len(res.placed))
		}
		// Verify entire 3x3x(0..4) interior is clear and floor is solid.
		for x := int32(0); x <= 4; x++ {
			for z := int32(-1); z <= 1; z++ {
				if name, _ := w.Block(x, 63, z); name != "minecraft:netherrack" {
					t.Fatalf("floor (%d,63,%d) = %q, want netherrack", x, z, name)
				}
				for y := int32(64); y <= 66; y++ {
					if name, _ := w.Block(x, y, z); name != "minecraft:air" {
						t.Fatalf("interior (%d,%d,%d) = %q, want air", x, y, z, name)
					}
				}
			}
		}
		// Verify top-down break order on slice x=1 center column (z=0): 66 before 65 before 64.
		idx := map[int32]int{}
		for i, bp := range res.broken {
			if bp[0] == 1 && bp[2] == 0 {
				if _, seen := idx[bp[1]]; !seen {
					idx[bp[1]] = i
				}
			}
		}
		if !(idx[66] < idx[65] && idx[65] < idx[64]) {
			t.Fatalf("expected top-down break order 66<65<64 at x=1,z=0; got %+v", idx)
		}
	})

	t.Run("falling_gravel_drops_mines_and_seals_ceiling", func(t *testing.T) {
		blocks := make(map[protocol.BlockPos]string)
		for x := int32(-1); x <= 5; x++ {
			for y := int32(62); y <= 68; y++ {
				for z := int32(-2); z <= 2; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
				}
			}
		}
		blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{0, 65, 0}] = "minecraft:air"
		// Gravel column above (1,66,0) at y=67 and y=68 -> drops when (1,66,0) breaks.
		blocks[protocol.BlockPos{1, 67, 0}] = "minecraft:gravel"
		blocks[protocol.BlockPos{1, 68, 0}] = "minecraft:gravel"
		blocks[protocol.BlockPos{1, 69, 0}] = "minecraft:air"

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       2,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			Lookahead:    1,
			PlacePerTick: 4,
			PickReserve:  10,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, simulateGravity: true, maxTicks: 300})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 2-block 3x3 tunnel") {
			t.Fatalf("unexpected halt with gravel: reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		if name, _ := w.Block(1, 66, 0); name != "minecraft:air" {
			t.Fatalf("(1,66,0) after gravel drop = %q, want air", name)
		}
		if name, _ := w.Block(1, 67, 0); name != "minecraft:netherrack" {
			t.Fatalf("ceiling (1,67,0) should be sealed after gravel dropped, got %q", name)
		}
	})

	t.Run("halts_on_bedrock_and_low_pick_reserve", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
			{1, 63, 0}: "minecraft:netherrack",
			{1, 64, 0}: "minecraft:bedrock",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{Direction: "east", WalkMode: "auto", Length: 4, Width: 3, Height: 3, DigInterior: true, PickReserve: 10}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{maxTicks: 40})
		if !res.haltWarn || !strings.Contains(res.haltReason, "unbreakable bedrock") {
			t.Fatalf("expected unbreakable bedrock halt, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}

		// Low pickaxe durability below PickReserve.
		blocks2 := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
			{1, 64, 0}: "minecraft:netherrack",
		}
		w2 := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks2)
		w2.Inventory[0] = damagedItem(1, 2025) // 6 left < reserve 20
		cfg2 := boreConfig{Direction: "east", WalkMode: "auto", Length: 4, Width: 3, Height: 3, DigInterior: true, PickReserve: 20}
		res2 := runBoreAutoSim(t, w2, blocks2, cfg2, boreSimOpts{maxTicks: 40})
		if !res2.haltWarn || !strings.Contains(res2.haltReason, "reserve") {
			t.Fatalf("expected pick reserve halt, got reason=%q warn=%v", res2.haltReason, res2.haltWarn)
		}
	})

	t.Run("configurable_width_height_stop_on_debris_and_midbreak_lava_abort", func(t *testing.T) {
		// Width=5, Height=4 geometry check (east, df=0): l in [-2..2], dy in [0..3].
		origin := miner.Pos{X: 0, Y: 64, Z: 0}
		dir := miner.Pos{X: 1, Z: 0}
		ints := boreInteriorCells(origin, dir, 0, 5, 4)
		if len(ints) != 20 {
			t.Fatalf("5x4 interior cells = %d, want 20", len(ints))
		}

		// StopOnDebris halts cleanly with warn=false.
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
			{1, 63, 0}: "minecraft:netherrack",
			{1, 64, 1}: "minecraft:ancient_debris",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		res := runBoreAutoSim(t, w, blocks, boreConfig{
			Direction: "east", WalkMode: "auto", Length: 3, Width: 3, Height: 3, DigInterior: true, StopOnDebris: true,
		}, boreSimOpts{maxTicks: 20})
		if res.haltWarn || !strings.Contains(res.haltReason, "Ancient Debris found") {
			t.Fatalf("expected StopOnDebris halt, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}

		// Mid-break lava exposure aborts active break immediately.
		blocksLava := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
			{1, 63, 0}: "minecraft:netherrack",
			{1, 64, 0}: "minecraft:ancient_debris",
		}
		wl := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocksLava)
		var eng boreEngine
		eng.reset(wl, origin, dir, -90)
		var breaker blockBreaker
		var breakSlot int
		var breakTool, breakBlockName string
		cfgLava := boreConfig{Direction: "east", WalkMode: "auto", DigInterior: true, ClearLava: true, Width: 3, Height: 3}
		p1 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
		eng.step(&fakeCtx{}, wl, p1, cfgLava, &breaker, &breakSlot, &breakTool, &breakBlockName, nil, nil, -90, mgl32.Vec2{}, true)
		if !breaker.active {
			t.Fatalf("expected multi-tick ancient_debris break to start (status=%q)", eng.statusSummary())
		}
		// Lava suddenly flows adjacent to (1,64,0) -> next tick must emit AbortBreak and clear breaker.active.
		blocksLava[protocol.BlockPos{2, 64, 0}] = "minecraft:lava"
		p2 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 2)
		eng.step(&fakeCtx{}, wl, p2, cfgLava, &breaker, &breakSlot, &breakTool, &breakBlockName, nil, nil, -90, mgl32.Vec2{}, true)
		if breaker.active {
			t.Fatalf("expected breaker to abort when lavaTouches became true mid-break")
		}
		acts, ok := p2.BlockActions.Value()
		if !ok || len(acts) == 0 || acts[0].Action != protocol.PlayerActionAbortBreak {
			t.Fatalf("expected PlayerActionAbortBreak on tick 2, got %+v", acts)
		}
		if got := eng.statusSummary(); got != "" {
			t.Fatalf("a straight bore has no parts to report, got %q", got)
		}
		eng.hasTarget, eng.legs, eng.legIdx = true, make([]boreLeg, 3), 1
		if got := eng.statusSummary(); got != "part 2 of 3" {
			t.Fatalf("statusSummary = %q, want part 2 of 3", got)
		}
	})
}

func TestAutoTunnelBoreOpenAirCavernEnclosing(t *testing.T) {
	t.Run("encloses_full_3x3_shell_in_open_air_without_airplace", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack", // single block under player's feet
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		w.Inventory[3] = boreBlockItem(3, 64)
		w.Inventory[4] = boreBlockItem(3, 64)
		w.Inventory[5] = boreBlockItem(3, 64)

		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Pace:         "walk",
			Length:       4,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    2,
			PlacePerTick: 4,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 300})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 4-block 3x3 tunnel") {
			t.Fatalf("expected clean completion, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		// Verify complete watertight shell (floor, corners, walls, ceiling) and empty interior on slices 0..4.
		for x := int32(0); x <= 4; x++ {
			for z := int32(-2); z <= 2; z++ {
				for y := int32(63); y <= 67; y++ {
					isInt := z >= -1 && z <= 1 && y >= 64 && y <= 66
					name, _ := w.Block(x, y, z)
					if isInt {
						if name != "minecraft:air" {
							t.Fatalf("interior (%d,%d,%d) = %q, want air", x, y, z, name)
						}
					} else {
						if name != "minecraft:netherrack" {
							t.Fatalf("shell (%d,%d,%d) = %q, want netherrack", x, y, z, name)
						}
					}
				}
			}
		}
	})

	t.Run("halts_cleanly_when_out_of_filler_blocks", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		w.Inventory[1] = boreBlockItem(3, 5)
		w.Inventory[2] = protocol.ItemInstance{}

		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       4,
			Width:        3,
			Height:       3,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 4,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 100})
		if !res.haltWarn || res.haltReason != "out of filler blocks" {
			t.Fatalf("expected 'out of filler blocks' warn=true, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
	})
}

func TestAutoTunnelBoreLavaLakeTraversalAndRetryCap(t *testing.T) {
	t.Run("traverses_3d_lava_lake_leaving_dry_3x3_tunnel", func(t *testing.T) {
		blocks := make(map[protocol.BlockPos]string)
		for x := int32(-1); x <= 6; x++ {
			for y := int32(62); y <= 68; y++ {
				for z := int32(-3); z <= 3; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:lava"
				}
			}
		}
		// Starting safe pocket: standing block + 2-high air column.
		blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:netherrack"
		blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{0, 65, 0}] = "minecraft:air"

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		for s := 1; s <= 6; s++ {
			w.Inventory[s] = boreBlockItem(3, 64)
		}

		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Pace:         "walk",
			Length:       3,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 6,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 500})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 3-block 3x3 tunnel") {
			t.Fatalf("expected completion through lava lake, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		// Verify interior (0..3) is completely air, zero lava touches any interior cell, and shell is sealed!
		for x := int32(0); x <= 3; x++ {
			for z := int32(-1); z <= 1; z++ {
				for y := int32(64); y <= 66; y++ {
					name, _ := w.Block(x, y, z)
					if name != "minecraft:air" {
						t.Fatalf("interior (%d,%d,%d) = %q, want air", x, y, z, name)
					}
					if lavaTouches(w, miner.Pos{X: x, Y: y, Z: z}) {
						t.Fatalf("interior (%d,%d,%d) still touches lava!", x, y, z)
					}
				}
			}
		}
		if res.blocksDug == 0 {
			t.Fatalf("expected plugged interior blocks to be dug back out (blocksDug > 0)")
		}
	})

	t.Run("halts_after_4_rejected_lava_retries", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}:  "minecraft:netherrack",
			{1, 63, 0}:  "minecraft:lava",
			{0, 64, -1}: "minecraft:lava",
			{0, 64, 1}:  "minecraft:lava",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       3,
			Width:        3,
			Height:       3,
			ClearLava:    true,
			BuildFloor:   true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 1,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, rejectLavaPlacement: true, maxTicks: 200})
		if !res.haltWarn || !strings.Contains(res.haltReason, "lava placement rejected") {
			t.Fatalf("expected lava retry cap halt, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
	})
}

func TestAutoTunnelBoreFloorOnlyAndBlockedWall(t *testing.T) {
	t.Run("bridges_floor_over_air_without_walls_or_ceiling", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       4,
			Width:        3,
			Height:       3,
			DigInterior:  false,
			BuildFloor:   true,
			BuildWalls:   false,
			BuildCeiling: false,
			BuildCorners: false,
			Lookahead:    1,
			PlacePerTick: 4,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 200})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 4-block 3x3 tunnel") {
			t.Fatalf("expected completion, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		for x := int32(0); x <= 4; x++ {
			for z := int32(-1); z <= 1; z++ {
				if name, _ := w.Block(x, 63, z); name != "minecraft:netherrack" {
					t.Fatalf("floor (%d,63,%d) = %q, want netherrack", x, z, name)
				}
				if name, _ := w.Block(x, 67, z); name != "minecraft:air" {
					t.Fatalf("ceiling (%d,67,%d) = %q, want air (BuildCeiling=false)", x, z, name)
				}
			}
			if name, _ := w.Block(x, 64, -2); name != "minecraft:air" {
				t.Fatalf("wall (%d,64,-2) = %q, want air (BuildWalls=false)", x, name)
			}
		}
	})

	t.Run("halts_on_solid_wall_when_dig_interior_false", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}:  "minecraft:netherrack",
			{1, 63, 0}:  "minecraft:netherrack",
			{1, 63, -1}: "minecraft:netherrack",
			{1, 63, 1}:  "minecraft:netherrack",
			{2, 64, 0}:  "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:   "east",
			WalkMode:    "auto",
			Length:      4,
			Width:       3,
			Height:      3,
			DigInterior: false,
			BuildFloor:  true,
			Lookahead:   1,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 100})
		if !res.haltWarn || res.haltReason != "solid block ahead (dig_interior is off)" {
			t.Fatalf("expected solid block ahead halt, got reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		if len(res.broken) != 0 {
			t.Fatalf("must not break blocks when DigInterior=false, broke %v", res.broken)
		}
	})
}

func TestAutoTunnelBoreAutoWalkPaceAndBraking(t *testing.T) {
	// Open floor from x=0..4, then solid obstacle at x=5 -> runway drops from 4 to 0 as player approaches x=4.
	makeOpenWorld := func() (*World, map[protocol.BlockPos]string) {
		blocks := make(map[protocol.BlockPos]string)
		for x := int32(0); x <= 4; x++ {
			for z := int32(-1); z <= 1; z++ {
				blocks[protocol.BlockPos{x, 63, z}] = "minecraft:netherrack"
			}
		}
		// Unbreakable wall at x=5..6 so runway never exceeds x=4.
		blocks[protocol.BlockPos{5, 63, 0}] = "minecraft:netherrack"
		blocks[protocol.BlockPos{5, 64, 0}] = "minecraft:netherrack"
		return boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks), blocks
	}

	t.Run("sprint_and_sprint_jump_gate_by_runway_and_brake", func(t *testing.T) {
		w, blocks := makeOpenWorld()
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{
			Direction:   "east",
			WalkMode:    "auto",
			Pace:        "sprint_jump",
			Length:      10,
			Width:       3,
			Height:      3,
			DigInterior: false,
			BuildFloor:  false,
			Lookahead:   1,
		}
		var breaker blockBreaker

		// At x=0 (curSlice=0), slices 1..4 are open -> runway=4 >= 3 -> Sprint=true, SprintJump=true, Stop=false.
		p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
		eng.step(nil, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		g := eng.moveGoal()
		if !g.Active || !g.Sprint || !g.SprintJump || g.Stop {
			t.Fatalf("at runway=4 want Active=true Sprint=true SprintJump=true Stop=false, got %+v", g)
		}

		// Move to x=2 (curSlice=2), open ahead is 3,4 -> runway=2 -> Sprint=true, SprintJump=false!
		p2 := authInput(mgl32.Vec3{2.5, 64 + EyeHeight, 0.5}, 2)
		eng.curSlice = 2
		eng.step(nil, w, p2, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		g2 := eng.moveGoal()
		if !g2.Active || !g2.Sprint || g2.SprintJump || g2.Stop {
			t.Fatalf("at runway=2 want Active=true Sprint=true SprintJump=false Stop=false, got %+v", g2)
		}

		// Move to x=3 (curSlice=3), open ahead is 4 -> runway=1 -> Sprint=false, SprintJump=false, Stop=true!
		p3 := authInput(mgl32.Vec3{3.5, 64 + EyeHeight, 0.5}, 3)
		eng.curSlice = 3
		eng.step(nil, w, p3, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		g3 := eng.moveGoal()
		if !g3.Active || g3.Sprint || g3.SprintJump || !g3.Stop {
			t.Fatalf("at runway=1 want Active=true Sprint=false SprintJump=false Stop=true, got %+v", g3)
		}

		// While breaking a block at x=4, SprintJump & Active must both be false even if runway were >= 3.
		blocks[protocol.BlockPos{4, 64, 0}] = "minecraft:netherrack"
		breaker.active = true
		breaker.pos = protocol.BlockPos{4, 64, 0}
		breaker.ticksRemaining = 5
		eng.curSlice = 0
		p4 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 4)
		eng.step(nil, w, p4, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		g4 := eng.moveGoal()
		if g4.Active || g4.SprintJump {
			t.Fatalf("must not move or jump while breaker.active, got %+v", g4)
		}
		_ = blocks
	})

	t.Run("sprint_pace_never_sets_sprint_jump", func(t *testing.T) {
		w, _ := makeOpenWorld()
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{Direction: "east", WalkMode: "auto", Pace: "sprint", Width: 3, Height: 3}
		var breaker blockBreaker
		p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
		eng.step(nil, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		g := eng.moveGoal()
		if !g.Active || !g.Sprint || g.SprintJump {
			t.Fatalf("Pace=sprint at runway=4: want Sprint=true SprintJump=false, got %+v", g)
		}
	})
}

func TestAutoTunnelBoreManualWalkJumpAndYield(t *testing.T) {
	t.Run("manual_sprint_jump_locks_groundY_places_shell_and_never_sets_goal", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		w.Inventory[1] = boreBlockItem(3, 64)
		ctx := &fakeCtx{}
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)

		cfg := boreConfig{
			Direction:    "follow",
			WalkMode:     "manual",
			Pace:         "sprint_jump",
			Width:        3,
			Height:       3,
			DigInterior:  true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 4,
		}
		var breaker blockBreaker

		// First grounded tick establishes groundY=64 and equips filler.
		p1 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
		eng.step(ctx, w, p1, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{0.25, 0}, true)
		if eng.moveGoal().Active {
			t.Fatalf("manual mode must never output active moveGoal")
		}

		// Simulate player jumping high (feet.Y=65.2, onGround=false) moving east at sprint speed:
		// floor must STILL be placed at y=63 (groundY-1), NOT y=64! Also boosts lookahead to 3 within 4.5 reach.
		for tick := uint64(2); tick <= 12; tick++ {
			ctx.toServer = nil
			p := authInput(mgl32.Vec3{0.5, 65.2 + EyeHeight, 0.5}, tick)
			eng.step(ctx, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{0.28, 0}, false)
			for _, pk := range ctx.toServer {
				if tx, ok := pk.(*packet.InventoryTransaction); ok {
					if use, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && use.ActionType == protocol.UseItemActionClickBlock {
						tp := use.BlockPosition
						switch use.BlockFace {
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
						if placerHitsPlayer(p.Position, tp) {
							t.Fatalf("manual jump placed inside player hitbox: %v", tp)
						}
						blocks[tp] = "minecraft:netherrack"
						w.Inventory[1].Stack.Count--
						eng.places.uses.observe(w)
					}
				}
			}
		}
		if eng.groundY != 64 {
			t.Fatalf("groundY shifted during jump: got %d, want 64", eng.groundY)
		}
		// Should have bridged floor up to x=3 (lookahead boosted to 3 in manual sprint_jump).
		if name, _ := w.Block(3, 63, 0); name != "minecraft:netherrack" {
			t.Fatalf("expected manual sprint_jump lookahead floor at (3,63,0), got %q", name)
		}
		if name, _ := w.Block(1, 64, 0); name != "minecraft:air" {
			t.Fatalf("jump must not place floor at y=64; (1,64,0)=%q", name)
		}
	})

	t.Run("manual_yields_on_break_and_waits_without_halt_or_watchdog_when_out_of_blocks", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		w.Inventory[1] = protocol.ItemInstance{}
		w.Inventory[2] = protocol.ItemInstance{}
		ctx := &fakeCtx{}
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{Direction: "east", WalkMode: "manual", BuildFloor: true}
		var breaker blockBreaker

		// Manual break action -> yields without placing or breaking.
		pBreak := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
		pBreak.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{1, 64, 0}, Face: 4}})
		reason, warn := eng.step(ctx, w, pBreak, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		if reason != "" || warn || len(ctx.toServer) != 0 {
			t.Fatalf("expected clean yield on manual break, got reason=%q warn=%v sent=%d", reason, warn, len(ctx.toServer))
		}

		// Out of filler blocks in manual mode -> status note set, NO halt!
		p2 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 2)
		reason, warn = eng.step(ctx, w, p2, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		if reason != "" || warn || eng.statusNote != "out of filler blocks" {
			t.Fatalf("manual out-of-blocks: want no halt + statusNote='out of filler blocks', got reason=%q warn=%v note=%q",
				reason, warn, eng.statusNote)
		}

		// Watchdog must NOT fire in manual mode even after 120 idle ticks.
		for i := 0; i < 120; i++ {
			hr, hw := eng.onTick(ctx, w, cfg)
			if hr != "" || hw {
				t.Fatalf("manual mode must not trigger watchdog, got reason=%q warn=%v at tick %d", hr, hw, i)
			}
		}
	})
}

func TestAutoTunnelBoreDiagonalAndFollowHysteresis(t *testing.T) {
	t.Run("direction_resolution_and_follow_hysteresis", func(t *testing.T) {
		cases := map[string]miner.Pos{
			"north": {X: 0, Z: -1},
			"south": {X: 0, Z: 1},
			"east":  {X: 1, Z: 0},
			"west":  {X: -1, Z: 0},
			"ne":    {X: 1, Z: -1},
			"nw":    {X: -1, Z: -1},
			"se":    {X: 1, Z: 1},
			"sw":    {X: -1, Z: 1},
		}
		for name, want := range cases {
			if got := boreResolveDir(name, 0); got != want {
				t.Fatalf("boreResolveDir(%q) = %v, want %v", name, got, want)
			}
		}
		if got := boreResolveDir("facing8", 225); got != (miner.Pos{X: 1, Z: -1}) {
			t.Fatalf("facing8(225) = %v, want NE (1,-1)", got)
		}
		if got := boreResolveDir("facing", 225); got != (miner.Pos{X: 1, Z: 0}) && got != (miner.Pos{X: 0, Z: -1}) {
			t.Fatalf("facing(225) = %v, want cardinal", got)
		}

		// Hysteresis around 247.5 deg boundary between NE (225) and East (270).
		prev := miner.Pos{X: 1, Z: 0} // East (270)
		// Slightly past 247.5 into NE side (242 deg, diff 28 <= 32.5) -> must stay East.
		if got := boreFollowDir8(prev, mgl32.Vec2{}, 242); got != prev {
			t.Fatalf("expected hysteresis to hold East at yaw=242, got %v", got)
		}
		// Past 237.5 (235 deg, diff 35 > 32.5) -> switches to NE.
		ne := miner.Pos{X: 1, Z: -1}
		if got := boreFollowDir8(prev, mgl32.Vec2{}, 235); got != ne {
			t.Fatalf("expected switch to NE at yaw=235, got %v", got)
		}
		// Velocity > 0.04 overrides yaw: moving SW (-0.1, +0.1) while yaw=180.
		if got := boreFollowDir8(ne, mgl32.Vec2{-0.1, 0.1}, 180); got != (miner.Pos{X: -1, Z: 1}) {
			t.Fatalf("expected velocity SW (-1,1) to override yaw, got %v", got)
		}
	})

	t.Run("diagonal_1wide_never_corner_clips", func(t *testing.T) {
		origin := miner.Pos{X: 0, Y: 64, Z: 0}
		dir := miner.Pos{X: 1, Z: -1} // NE
		cells := boreInteriorCells(origin, dir, 0, 1, 2)
		has := func(x, y, z int32) bool {
			for _, c := range cells {
				if c == (miner.Pos{X: x, Y: y, Z: z}) {
					return true
				}
			}
			return false
		}
		// Both shoulder cells (0,y,-1) and (1,y,0) must be included in W=1 diagonal so player never clips corners.
		if !has(0, 64, 0) || !has(0, 64, -1) || !has(1, 64, 0) {
			t.Fatalf("W=1 diagonal slice 0 missing corner-clearance cells: %v", cells)
		}
	})

	t.Run("diagonal_ne_open_air_and_orthogonal_trail", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 225, blocks)
		for s := 1; s <= 5; s++ {
			w.Inventory[s] = boreBlockItem(3, 64)
		}
		cfg := boreConfig{
			Direction:    "ne",
			WalkMode:     "auto",
			Pace:         "walk",
			Length:       3,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 6,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 400})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 3-block 3x3 tunnel") {
			t.Fatalf("diagonal NE open-air failed: reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		// Verify 4-connected orthogonal trail breadcrumbs!
		if len(res.trail) < 5 {
			t.Fatalf("expected orthogonal trail breadcrumbs, got %v", res.trail)
		}
		for i := 1; i < len(res.trail); i++ {
			a, b := res.trail[i-1], res.trail[i]
			if abs32(a.X-b.X)+abs32(a.Z-b.Z) != 1 || a.Y != b.Y {
				t.Fatalf("trail step %d->%d not 4-connected: %v -> %v (trail=%v)", i-1, i, a, b, res.trail)
			}
		}
		// Verify diagonal interior & walls on slice df=1 (u=2,3).
		for _, c := range boreInteriorCells(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: -1}, 1, 3, 3) {
			if name, _ := w.Block(c.X, c.Y, c.Z); name != "minecraft:air" {
				t.Fatalf("diag interior %v = %q, want air", c, name)
			}
		}
		for _, wc := range boreWallCells(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: -1}, 1, 3, 3) {
			if name, _ := w.Block(wc.X, wc.Y, wc.Z); name != "minecraft:netherrack" {
				t.Fatalf("diag wall %v = %q, want netherrack", wc, name)
			}
		}
	})

	t.Run("diagonal_sw_lava_lake_clear", func(t *testing.T) {
		blocks := make(map[protocol.BlockPos]string)
		for x := int32(-5); x <= 2; x++ {
			for y := int32(62); y <= 68; y++ {
				for z := int32(-2); z <= 5; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:lava"
				}
			}
		}
		blocks[protocol.BlockPos{0, 63, 0}] = "minecraft:netherrack"
		blocks[protocol.BlockPos{0, 64, 0}] = "minecraft:air"
		blocks[protocol.BlockPos{0, 65, 0}] = "minecraft:air"

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 45, blocks)
		for s := 1; s <= 7; s++ {
			w.Inventory[s] = boreBlockItem(3, 64)
		}
		cfg := boreConfig{
			Direction:    "sw",
			WalkMode:     "auto",
			Length:       2,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Lookahead:    1,
			PlacePerTick: 6,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 500})
		if res.haltWarn || !strings.Contains(res.haltReason, "completed 2-block 3x3 tunnel") {
			t.Fatalf("diagonal SW lava lake failed: reason=%q warn=%v", res.haltReason, res.haltWarn)
		}
		for df := 0; df <= 2; df++ {
			for _, c := range boreInteriorCells(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: -1, Z: 1}, df, 3, 3) {
				if name, _ := w.Block(c.X, c.Y, c.Z); name != "minecraft:air" {
					t.Fatalf("diag SW interior %v = %q, want air", c, name)
				}
				if lavaTouches(w, c) {
					t.Fatalf("diag SW interior %v touches lava!", c)
				}
			}
		}
	})
}

func TestAutoTunnelBoreBlockSourceRestockAndProtectSlot(t *testing.T) {
	t.Run("block_source_selection_and_protect_slot", func(t *testing.T) {
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 0, map[protocol.BlockPos]string{})
		w.Inventory[1] = boreBlockItem(6, 64) // cobblestone
		w.Inventory[2] = boreBlockItem(3, 12) // netherrack
		w.Inventory[3] = boreBlockItem(3, 40) // netherrack (larger)
		w.Inventory[4] = boreBlockItem(4, 32) // blackstone
		w.Inventory[5] = boreBlockItem(7, 16) // stone_bricks
		w.Inventory[10] = boreBlockItem(3, 64)

		var uses builderUses
		var locked string

		// auto prefers netherrack (largest stack = slot 3).
		if got := boreFillerSlot(w, &uses, boreConfig{BlockSource: "auto"}, &locked); got != 3 {
			t.Fatalf("auto filler slot = %d, want 3 (largest netherrack)", got)
		}
		// blackstone picks slot 4.
		if got := boreFillerSlot(w, &uses, boreConfig{BlockSource: "blackstone"}, &locked); got != 4 {
			t.Fatalf("blackstone filler slot = %d, want 4", got)
		}
		// CustomBlock overrides BlockSource.
		if got := boreFillerSlot(w, &uses, boreConfig{BlockSource: "blackstone", CustomBlock: "minecraft:stone_bricks"}, &locked); got != 5 {
			t.Fatalf("CustomBlock filler slot = %d, want 5", got)
		}
		// held locks onto currently held placeable block (slot 4).
		w.Self.HeldSlot = 4
		if got := boreFillerSlot(w, &uses, boreConfig{BlockSource: "held"}, &locked); got != 4 || locked != "minecraft:blackstone" {
			t.Fatalf("held filler = (slot=%d, locked=%q), want (4, minecraft:blackstone)", got, locked)
		}

		// protectSlot protects up to 2 filler stacks (slots 3 and 2 for auto netherrack, NOT 3rd stack slot 10 or non-filler slot 0).
		var eng boreEngine
		eng.reset(w, miner.Pos{}, miner.Pos{X: 1}, -90)
		cfgAuto := boreConfig{BlockSource: "auto"}
		if !eng.protectSlot(w, 3, cfgAuto) || !eng.protectSlot(w, 2, cfgAuto) {
			t.Fatalf("expected top 2 netherrack stacks (slots 3, 2) to be protected")
		}
		if eng.protectSlot(w, 10, cfgAuto) {
			t.Fatalf("expected 3rd filler stack (slot 10) NOT to be protected")
		}
		if eng.protectSlot(w, 0, cfgAuto) {
			t.Fatalf("expected pickaxe slot 0 NOT to be protected")
		}
	})

	t.Run("main_inventory_restock_in_onTick", func(t *testing.T) {
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
		w.Inventory[1] = protocol.ItemInstance{}
		w.Inventory[2] = protocol.ItemInstance{}
		w.Inventory[15] = boreBlockItem(3, 48) // netherrack in main inventory

		ctx := &fakeCtx{}
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{Direction: "east", WalkMode: "auto", BlockSource: "auto"}

		eng.onTick(ctx, w, cfg)
		if !eng.stageBusy {
			t.Fatalf("expected stageBusy while restocking from main inventory")
		}
		// Simulate server ContainerOpen + ItemStackResponse OK.
		w.Inv.ObserveServer(ctx, &packet.ContainerOpen{WindowID: 2, ContainerType: 0xff})
		reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
		if len(reqs) != 1 {
			t.Fatalf("expected 1 ItemStackRequest after ContainerOpen, got %d", len(reqs))
		}
		id := reqs[0].Requests[0].RequestID
		w.Inv.ObserveServer(ctx, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
			RequestID: id,
			Status:    protocol.ItemStackResponseStatusOK,
			ContainerInfo: []protocol.StackResponseContainerInfo{{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: 1, Count: 48, StackNetworkID: 201}},
			}},
		}}})
		if eng.stageBusy {
			t.Fatalf("expected stageBusy cleared after ItemStackResponse OK")
		}
		if w.ItemName(w.Inventory[1]) != "minecraft:netherrack" || w.Inventory[1].Stack.Count != 48 {
			t.Fatalf("expected hotbar slot 1 restocked with 48 netherrack, got %+v", w.Inventory[1])
		}
	})
}

func TestAutoTunnelBoreClearsTwistingVinesAndWarpedFungusOnShell(t *testing.T) {
	blocks := make(map[protocol.BlockPos]string)
	// Warped forest floor (warped_nylium) with twisting_vines and warped_fungus on wall & ceiling cells.
	for x := int32(0); x <= 4; x++ {
		for z := int32(-2); z <= 2; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:warped_nylium"
		}
	}
	// Standing slice x=0 clear; slices 1..3 have solid interior nylium + netherrack to dig,
	// plus twisting_vines and warped_fungus sitting on the wall/ceiling shell.
	for x := int32(1); x <= 3; x++ {
		for y := int32(64); y <= 66; y++ {
			for z := int32(-1); z <= 1; z++ {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
			}
		}
		blocks[protocol.BlockPos{x, 64, -2}] = "minecraft:twisting_vines"
		blocks[protocol.BlockPos{x, 65, -2}] = "minecraft:twisting_vines"
		blocks[protocol.BlockPos{x, 64, 2}] = "minecraft:warped_fungus"
		blocks[protocol.BlockPos{x, 67, 0}] = "minecraft:twisting_vines"
	}

	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	cfg := boreConfig{
		Direction:    "east",
		WalkMode:     "auto",
		Length:       3,
		Width:        3,
		Height:       3,
		DigInterior:  true,
		BuildFloor:   true,
		BuildWalls:   true,
		BuildCeiling: true,
		BuildCorners: true,
		Reach:        5,
		Lookahead:    4,
		PlacePerTick: 8,
	}
	res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 240})
	if res.haltWarn || res.haltReason != "completed 3-block 3x3 tunnel" {
		t.Fatalf("warped forest tunnel failed: reason=%q warn=%v", res.haltReason, res.haltWarn)
	}
	for x := int32(1); x <= 3; x++ {
		for _, check := range []protocol.BlockPos{{x, 64, -2}, {x, 65, -2}, {x, 64, 2}, {x, 67, 0}} {
			if got := blocks[check]; got != "minecraft:netherrack" {
				t.Fatalf("expected shell cell %v replaced with netherrack after clearing vine/fungus, got %q", check, got)
			}
		}
	}
}

func TestAutoTunnelBoreRejectedPlacementBackoffAndNoDeadlock(t *testing.T) {
	t.Run("rejected_wall_backs_off_without_deadlocking_progress_or_watchdog", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{}
		// Complete slice 0 & slice 1 shell except (1,64,-2) which stays air and will be rejected by server.
		for _, x := range []int32{0, 1} {
			for z := int32(-2); z <= 2; z++ {
				blocks[protocol.BlockPos{x, 63, z}] = "minecraft:netherrack"
				blocks[protocol.BlockPos{x, 67, z}] = "minecraft:netherrack"
			}
			for y := int32(64); y <= 66; y++ {
				blocks[protocol.BlockPos{x, y, -2}] = "minecraft:netherrack"
				blocks[protocol.BlockPos{x, y, 2}] = "minecraft:netherrack"
			}
		}
		delete(blocks, protocol.BlockPos{1, 64, -2})
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		ctx := &fakeCtx{}
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       1,
			Width:        3,
			Height:       3,
			DigInterior:  false,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			Reach:        5,
			Lookahead:    2,
			PlacePerTick: 4,
		}
		var breaker blockBreaker
		// First tick equips netherrack; simulate 4 rejected attempts separated by boreInFlightTicks.
		tick := uint64(1)
		for attempt := 0; attempt < boreMaxPlaceRetry; attempt++ {
			for step := 0; step <= boreInFlightTicks+2; step++ {
				p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick)
				reason, warn := eng.step(ctx, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
				if reason != "" || warn {
					t.Fatalf("wall backoff should not halt, got reason=%q warn=%v", reason, warn)
				}
				eng.onTick(ctx, w, cfg)
				tick++
				if eng.places.skipUntil[protocol.BlockPos{1, 64, -2}] > 0 {
					break
				}
			}
			if eng.places.skipUntil[protocol.BlockPos{1, 64, -2}] > 0 {
				break
			}
		}
		if eng.places.skipUntil[protocol.BlockPos{1, 64, -2}] == 0 {
			t.Fatalf("expected rejected wall cell (1,64,-2) to enter placeSkipUntil backoff")
		}
		// Now slice 1 should be treated as ready so auto-walk can proceed instead of deadlocking!
		p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick)
		eng.step(ctx, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
		if !eng.moveGoal().Active {
			t.Fatalf("expected active moveGoal after wall cell backoff, got %+v", eng.moveGoal())
		}
	})

	t.Run("rejected_floor_halts_cleanly_instead_of_looping", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{
			{0, 63, 0}: "minecraft:netherrack",
		}
		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		ctx := &fakeCtx{}
		var eng boreEngine
		eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Length:       4,
			Width:        3,
			Height:       3,
			BuildFloor:   true,
			BuildWalls:   false,
			BuildCeiling: false,
			BuildCorners: false,
			Reach:        5,
			Lookahead:    2,
			PlacePerTick: 1,
		}
		var breaker blockBreaker
		var haltReason string
		var haltWarn bool
		for tick := uint64(1); tick <= 200; tick++ {
			p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick)
			r, warn := eng.step(ctx, w, p, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
			if r != "" {
				haltReason, haltWarn = r, warn
				break
			}
			r2, warn2 := eng.onTick(ctx, w, cfg)
			if r2 != "" {
				haltReason, haltWarn = r2, warn2
				break
			}
		}
		if !haltWarn || !strings.Contains(haltReason, "floor placement rejected") {
			t.Fatalf("expected floor placement rejected halt, got reason=%q warn=%v", haltReason, haltWarn)
		}
	})
}

func TestAutoTunnelBoreFastOpenAirChainingAndSprint(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:netherrack",
	}
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	ctx := &fakeCtx{}
	var eng boreEngine
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	cfg := boreConfig{
		Direction:    "east",
		WalkMode:     "auto",
		Pace:         "sprint_jump",
		Length:       10,
		Width:        3,
		Height:       3,
		DigInterior:  false,
		BuildFloor:   true,
		BuildWalls:   false,
		BuildCeiling: false,
		BuildCorners: false,
		AirPlace:     false,
		Reach:        5,
		Lookahead:    4,
		PlacePerTick: 8,
	}
	var breaker blockBreaker
	// Tick 1 equips netherrack (held starts at slot 0 = pickaxe).
	p1 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1)
	eng.step(ctx, w, p1, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
	// Tick 2 settles swap.
	p2 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 2)
	eng.step(ctx, w, p2, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
	// Tick 3 places a full chained batch in a single tick without waiting for RTT!
	ctx.toServer = nil
	p3 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 3)
	eng.step(ctx, w, p3, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)

	txCount := len(sentTo[*packet.InventoryTransaction](ctx.toServer))
	if txCount < 4 {
		t.Fatalf("expected >=4 chained open-air floor placements in a single tick via virtualSolid, got %d", txCount)
	}
	// Apply those floor placements across slices 1..3 and verify sprint_jump stays active with NO sideways HasLook.
	for _, pk := range sentTo[*packet.InventoryTransaction](ctx.toServer) {
		use := pk.TransactionData.(*protocol.UseItemTransactionData)
		tp := use.BlockPosition
		switch use.BlockFace {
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
		blocks[tp] = "minecraft:netherrack"
	}
	// Ensure 3 full slices ahead have solid floor so runway >= 3 and sprint_jump triggers.
	for x := int32(1); x <= 3; x++ {
		for z := int32(-1); z <= 1; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:netherrack"
		}
	}
	// Place open air at x=4, z=-1..1 so tick 4 still has floor candidates to place while sprinting!
	p4 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 4)
	eng.step(ctx, w, p4, cfg, &breaker, nil, nil, nil, nil, nil, -90, mgl32.Vec2{}, true)
	g := eng.moveGoal()
	if !g.Active || !g.Sprint || !g.SprintJump {
		t.Fatalf("expected Sprint & SprintJump active on open-air runway >= 3, got %+v", g)
	}
	if g.HasLook {
		t.Fatalf("expected HasLook=false while sprinting/sprint-jumping so puppet does not turn sideways and cancel sprint, got %+v", g)
	}
}

func TestAutoTunnelBoreStaircaseUpAndDown(t *testing.T) {
	t.Run("staircase_up_open_air_and_solid_with_risers_no_airplace", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{}
		// Starting platform at x=0, z=-1..1 (y=63). Slices 1..2 are open air (tests risers),
		// slices 3..4 are solid netherrack (tests digging up + headroom).
		for z := int32(-1); z <= 1; z++ {
			blocks[protocol.BlockPos{0, 63, z}] = "minecraft:netherrack"
		}
		for x := int32(3); x <= 5; x++ {
			for y := int32(64); y <= 75; y++ {
				for z := int32(-3); z <= 3; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
				}
			}
		}

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Pace:         "sprint",
			Slope:        "up",
			Length:       4,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Reach:        5,
			Lookahead:    4,
			PlacePerTick: 8,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 320})
		if res.haltWarn || res.haltReason != "completed 4-block 3x3 tunnel" {
			t.Fatalf("staircase up failed: reason=%q warn=%v feet=%v", res.haltReason, res.haltWarn, res.body.feet)
		}
		if res.body.feet[1] < 67.9 || res.body.feet[1] > 68.1 {
			t.Fatalf("expected climbed to y=68 after 4 up steps, got feet=%v", res.body.feet)
		}
		for df := int32(1); df <= 4; df++ {
			baseY := int32(64) + df
			for z := int32(-1); z <= 1; z++ {
				if got := blocks[protocol.BlockPos{df, baseY - 1, z}]; got == "" || got == "minecraft:air" {
					t.Fatalf("missing step floor at (%d,%d,%d)", df, baseY-1, z)
				}
				for y := baseY; y <= baseY+3; y++ {
					if got := blocks[protocol.BlockPos{df, y, z}]; got != "" && got != "minecraft:air" {
						t.Fatalf("expected clear stair headroom at (%d,%d,%d), got %q", df, y, z, got)
					}
				}
				if got := blocks[protocol.BlockPos{df, baseY + 4, z}]; got == "" || got == "minecraft:air" {
					t.Fatalf("missing stair ceiling at (%d,%d,%d)", df, baseY+4, z)
				}
			}
		}
	})

	t.Run("staircase_down_through_lava_and_open_air", func(t *testing.T) {
		blocks := map[protocol.BlockPos]string{}
		for z := int32(-1); z <= 1; z++ {
			blocks[protocol.BlockPos{0, 63, z}] = "minecraft:netherrack"
		}
		// Put a lava pocket around slices 1..2 and solid rock on slices 3..4.
		for x := int32(1); x <= 2; x++ {
			for y := int32(58); y <= 68; y++ {
				for z := int32(-2); z <= 2; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:lava"
				}
			}
		}
		for x := int32(3); x <= 5; x++ {
			for y := int32(56); y <= 68; y++ {
				for z := int32(-3); z <= 3; z++ {
					blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
				}
			}
		}

		w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
		w.Inventory[3] = boreBlockItem(3, 64)
		cfg := boreConfig{
			Direction:    "east",
			WalkMode:     "auto",
			Pace:         "sprint",
			Slope:        "down",
			Length:       4,
			Width:        3,
			Height:       3,
			DigInterior:  true,
			ClearLava:    true,
			BuildFloor:   true,
			BuildWalls:   true,
			BuildCeiling: true,
			BuildCorners: true,
			AirPlace:     false,
			Reach:        5,
			Lookahead:    4,
			PlacePerTick: 8,
		}
		res := runBoreAutoSim(t, w, blocks, cfg, boreSimOpts{requireSupport: true, maxTicks: 380})
		if res.haltWarn || res.haltReason != "completed 4-block 3x3 tunnel" {
			t.Fatalf("staircase down failed: reason=%q warn=%v feet=%v", res.haltReason, res.haltWarn, res.body.feet)
		}
		if res.body.feet[1] < 59.9 || res.body.feet[1] > 60.1 {
			t.Fatalf("expected descended to y=60 after 4 down steps, got feet=%v", res.body.feet)
		}
		for df := int32(1); df <= 4; df++ {
			baseY := int32(64) - df
			for z := int32(-1); z <= 1; z++ {
				if got := blocks[protocol.BlockPos{df, baseY - 1, z}]; got != "minecraft:netherrack" {
					t.Fatalf("missing stair floor at (%d,%d,%d), got %q", df, baseY-1, z, got)
				}
				for y := baseY; y <= baseY+3; y++ {
					if got := blocks[protocol.BlockPos{df, y, z}]; got != "" && got != "minecraft:air" {
						t.Fatalf("expected clear stair interior at (%d,%d,%d), got %q", df, y, z, got)
					}
				}
				if got := blocks[protocol.BlockPos{df, baseY + 4, z}]; got != "minecraft:netherrack" {
					t.Fatalf("missing stair ceiling at (%d,%d,%d), got %q", df, baseY+4, z, got)
				}
			}
		}
	})
}

func TestAutoTunnelBoreRefusedUpdateBlockReleasesInFlightAndUsesFast(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, -1}: "minecraft:netherrack",
		{0, 63, 0}:  "minecraft:netherrack",
		{0, 63, 1}:  "minecraft:netherrack",
		{1, 63, -1}: "minecraft:netherrack",
		{1, 63, 1}:  "minecraft:netherrack",
	}
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	w.Self.HeldSlot = 1
	w.Inventory[1] = boreBlockItem(3, 64)

	ctx := &fakeCtx{}
	at := NewAutoTunnel()
	m := NewManager(ctx, w, "", []Module{at})
	_ = m.Set("autotunnel", "food_reserve", "0")
	_ = m.Set("autotunnel", "avoid_mobs", "off")
	_ = m.Set("autotunnel", "build_floor", "true")
	_ = m.Set("autotunnel", "build_walls", "false")
	_ = m.Set("autotunnel", "build_ceiling", "false")
	_ = m.Set("autotunnel", "build_corners", "false")
	_ = m.Set("autotunnel", "dig_interior", "false")
	_ = m.Set("autotunnel", "lookahead", "1")
	_ = m.Set("autotunnel", "bore_reach", "3")
	_ = m.Set("autotunnel", "place_per_tick", "1")
	if _, err := m.Command(".autotunnel start 3x3 manual walk flat east 1"); err != nil {
		t.Fatal(err)
	}

	// Tick 10: places the single missing floor cell (1,63,0); server refuses by re-sending air UpdateBlock.
	m.HandleClient(authInput(w.Self.Pos, 10))
	if len(at.bore.places.inFlight) != 1 {
		t.Fatalf("expected 1 placement inFlight, got %d (status=%q halt=%q)", len(at.bore.places.inFlight), at.statusNote, at.haltReason)
	}
	if got := at.bore.places.uses.held(w, 1).Stack.Count; got != 63 {
		t.Fatalf("predicted slot 1 count = %d, want 63", got)
	}
	wantPos := protocol.BlockPos{1, 63, 0}
	if _, ok := at.bore.places.inFlight[wantPos]; !ok {
		t.Fatalf("expected (1,63,0) inFlight, got %+v", at.bore.places.inFlight)
	}

	// Server immediately re-sends air UpdateBlock (refused placement) -> should release before 20-tick timeout!
	airRID := mcstructure.HashBlockState("minecraft:air", nil)
	m.HandleServer(&packet.UpdateBlock{
		Position:          wantPos,
		NewBlockRuntimeID: airRID,
		Layer:             0,
	})
	if inf := at.bore.places.inFlight[wantPos]; inf.refusedAt == 0 {
		t.Fatalf("expected UpdateBlock(air) to mark refusedAt, got %+v", inf)
	}

	// Advance past boreRefusalWindowTicks (well under boreInFlightTicks=20): cell retries with restored count 64.
	ctx.toServer = nil
	for tick := uint64(11); tick <= 14; tick++ {
		m.HandleClient(authInput(w.Self.Pos, tick))
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) == 0 {
		t.Fatalf("expected fast refusal retry before 20-tick timeout")
	}
	use, ok := txs[0].TransactionData.(*protocol.UseItemTransactionData)
	if !ok || use.HeldItem.Stack.Count != 64 {
		t.Fatalf("expected restored HeldItem.Count=64 on retry, got %+v", txs[0].TransactionData)
	}
}

func TestAutoTunnelBoreDoesNotRemineRecentlyBrokenBlockWhileAwaitingUpdate(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}:  "minecraft:netherrack",
		{1, 63, -1}: "minecraft:netherrack",
		{1, 63, 0}:  "minecraft:netherrack",
		{1, 63, 1}:  "minecraft:netherrack",
		{1, 64, 0}:  "minecraft:netherrack",
	}
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	// Swap starts on filler slot 1 so we also verify the 1-tick swapSettle to pickaxe slot 0.
	w.Self.HeldSlot = 1

	cfg := boreConfig{
		Direction:    "east",
		WalkMode:     "auto",
		Length:       2,
		Width:        3,
		Height:       3,
		DigInterior:  true,
		BuildFloor:   false,
		BuildWalls:   false,
		BuildCeiling: false,
		BuildCorners: false,
		Lookahead:    1,
		PlacePerTick: 4,
		PickReserve:  10,
	}
	ctx := &fakeCtx{}
	var eng boreEngine
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	var breaker blockBreaker
	breakSlot := -1
	var breakTool, breakBlockName string
	var blocksDug int

	stepTick := func(tick uint64) *packet.PlayerAuthInput {
		w.Self.Tick = tick
		ctx.toServer = nil
		eng.onTick(ctx, w, cfg)
		p := authInput(w.Self.Pos, tick)
		eng.step(ctx, w, p, cfg, &breaker, &breakSlot, &breakTool, &breakBlockName, &blocksDug, nil, -90, mgl32.Vec2{}, true)
		return p
	}

	// Tick 1: swaps from slot 1 -> slot 0 and waits 1 settle tick (no StartBreak on swap tick).
	p1 := stepTick(1)
	if w.Self.HeldSlot != 0 || eng.swapSettle != 1 {
		t.Fatalf("tick 1: heldSlot=%d settle=%d, want 0 and 1", w.Self.HeldSlot, eng.swapSettle)
	}
	if _, hasActs := p1.BlockActions.Value(); hasActs {
		t.Fatalf("tick 1: must not break on swap tick, got %+v", p1.BlockActions)
	}

	// Tick 2: settle completes (no break yet).
	p2 := stepTick(2)
	if _, hasActs := p2.BlockActions.Value(); hasActs {
		t.Fatalf("tick 2: settle tick must not start break yet")
	}

	// Tick 3: starts breaking (1,64,0) with StartBreak; ticks=2+1=3 (Start -> Crack -> PredictDestroy).
	p3 := stepTick(3)
	acts3, _ := p3.BlockActions.Value()
	if len(acts3) != 1 || acts3[0].Action != protocol.PlayerActionStartBreak || acts3[0].BlockPos != (protocol.BlockPos{1, 64, 0}) {
		t.Fatalf("tick 3: expected StartBreak at (1,64,0), got %+v", acts3)
	}
	_ = stepTick(4)   // CrackBreak
	p5 := stepTick(5) // PredictDestroyBlock + StopBreak
	acts5, _ := p5.BlockActions.Value()
	if len(acts5) < 1 || acts5[0].Action != protocol.PlayerActionPredictDestroyBlock {
		t.Fatalf("tick 5: expected PredictDestroyBlock, got %+v", acts5)
	}

	// Tick 6: server UpdateBlock(air) hasn't arrived yet (world still reads netherrack); must NOT re-mine!
	p6 := stepTick(6)
	if _, hasActs := p6.BlockActions.Value(); hasActs {
		t.Fatalf("tick 6: re-mined (1,64,0) while UpdateBlock(air) was still in flight: %+v", p6.BlockActions)
	}

	// Once UpdateBlock confirms air (or hold expires and block is actually still solid), engine moves on cleanly.
	blocks[protocol.BlockPos{1, 64, 0}] = "minecraft:air"
	eng.onBlockUpdate(w, protocol.BlockPos{1, 64, 0}, mcstructure.HashBlockState("minecraft:air", nil))
	if _, stillHeld := eng.recentlyBroken[miner.Pos{X: 1, Y: 64, Z: 0}]; stillHeld {
		t.Fatalf("expected UpdateBlock(air) to clear recentlyBroken entry")
	}
}

func TestAutoTunnelBoreCountsWhatTheServerBreaksFirst(t *testing.T) {
	target := protocol.BlockPos{1, 64, 0}
	blocks := map[protocol.BlockPos]string{{0, 63, 0}: "minecraft:netherrack", {1, 63, 0}: "minecraft:netherrack", target: "minecraft:netherrack"}
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	cfg := boreConfig{Direction: "east", WalkMode: "auto", Length: 1, Width: 3, Height: 3, DigInterior: true, Lookahead: 1, PlacePerTick: 4, PickReserve: 10}
	ctx := &fakeCtx{}
	var eng boreEngine
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	var breaker blockBreaker
	breakSlot, dug := -1, 0
	var breakTool, breakBlockName string
	step := func(tick uint64) {
		w.Self.Tick = tick
		eng.onTick(ctx, w, cfg)
		eng.step(ctx, w, authInput(w.Self.Pos, tick), cfg, &breaker, &breakSlot, &breakTool, &breakBlockName, &dug, nil, -90, mgl32.Vec2{}, true)
	}
	tick := uint64(1)
	for ; !breaker.active && tick < 20; tick++ {
		step(tick)
	}
	if !breaker.active || breaker.pos != target || dug != 0 {
		t.Fatalf("break did not start: %+v dug=%d", breaker, dug)
	}
	blocks[target] = "minecraft:air"
	step(tick)
	if breaker.active || dug != 1 {
		t.Fatalf("breaking = %v, dug = %d; want false and 1", breaker.active, dug)
	}
}

func TestAutoTunnel3x3IgnoresDebrisStopByDefault(t *testing.T) {
	// User's 1x2 stop_on_debris=true must NOT halt 3x3 when bore_stop_on_debris=false (default).
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}:  "minecraft:netherrack",
		{1, 63, 0}:  "minecraft:netherrack",
		{1, 64, 0}:  "minecraft:netherrack",
		{2, 64, 0}:  "minecraft:ancient_debris",
		{2, 64, -1}: "minecraft:ancient_debris",
	}
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	w.Self.Health = 20
	w.Self.Hunger = 20

	m := NewAutoTunnel()
	_ = m.foodReserve.Set("0")
	_ = m.stopOnDebris.Set("true")
	_ = m.direction.Set("east")
	_ = m.length.Set("4")
	ctx := &fakeCtx{}
	if err := m.HandleCommand(ctx, w, ".autotunnel", []string{"start", "3x3", "east", "4"}); err != nil {
		t.Fatal(err)
	}
	if !m.boreMode || m.boreStopOnDebris.Value {
		t.Fatalf("expected boreMode=true and boreStopOnDebris=false by default (said=%v)", ctx.saidCopy())
	}

	// Simulate ticks: should spot debris in chat without halting.
	res, dropped := m.OnClientPacket(ctx, w, authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1))
	if res == nil || dropped {
		t.Fatalf("expected 3x3 packet handler to forward packet, got res=%v dropped=%v", res, dropped)
	}
	if !m.Enabled() || m.state != tunnelStateActive {
		t.Fatalf("3x3 halted on debris unexpectedly: state=%v reason=%q", m.state, m.haltReason)
	}
	spotted := false
	for _, msg := range ctx.saidCopy() {
		if strings.Contains(msg, "Ancient Debris spotted") {
			spotted = true
		}
	}
	if !spotted {
		t.Fatalf("expected debris spot announcement, got %v", ctx.saidCopy())
	}

	// Explicitly enabling bore_stop_on_debris=true halts 3x3 at the next unseen debris.
	_ = m.boreStopOnDebris.Set("true")
	blocks[protocol.BlockPos{3, 64, 1}] = "minecraft:ancient_debris"
	m.OnClientPacket(ctx, w, authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 2))
	if m.Enabled() || !strings.Contains(m.haltReason, "Ancient Debris found") {
		t.Fatalf("expected bore_stop_on_debris=true to halt, enabled=%v reason=%q", m.Enabled(), m.haltReason)
	}
}

func TestAutoTunnel3x3NonPickFallbackPreservesPickaxe(t *testing.T) {
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
	w.Inventory[0] = item(2, 1)           // minecraft:diamond_pickaxe
	w.Inventory[1] = boreBlockItem(3, 64) // minecraft:netherrack
	for s := 2; s < 9; s++ {
		w.Inventory[s] = protocol.ItemInstance{}
	}
	w.Self.HeldSlot = 0

	for _, blk := range []string{"minecraft:gravel", "minecraft:soul_sand", "minecraft:warped_wart_block", "minecraft:shroomlight"} {
		slot, status := tunnelToolFor(w, blk, 30)
		if status != "" {
			t.Fatalf("block=%s unexpected error: %s", blk, status)
		}
		if slot == 0 {
			t.Fatalf("block=%s selected pickaxe slot 0 when empty/non-tool slots exist", blk)
		}
	}
}

func TestAutoTunnel3x3MendsDamagedMendingPickaxeOnQuartz(t *testing.T) {
	blocks := map[protocol.BlockPos]string{}
	for x := int32(-1); x <= 4; x++ {
		for z := int32(-2); z <= 2; z++ {
			for y := int32(63); y <= 67; y++ {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:netherrack"
			}
		}
	}
	// Clear interior slice 0..2 so tryMendPickaxe reaches the wall quartz cleanly.
	for df := int32(0); df <= 2; df++ {
		for z := int32(-1); z <= 1; z++ {
			for y := int32(64); y <= 66; y++ {
				blocks[protocol.BlockPos{df, y, z}] = "minecraft:air"
			}
		}
	}
	// Place quartz_ore in the north wall (z=-2) at slice 1.
	blocks[protocol.BlockPos{1, 65, -2}] = "minecraft:quartz_ore"

	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	ctx := &fakeCtx{}
	w.Inventory[0] = boreEnchantedPick(200, enchantMending, 1) // netID 2 diamond_pickaxe with Mending
	w.Inventory[1] = boreBlockItem(3, 64)
	w.Self.HeldSlot = 0

	if !borePickWantsXP(w, 0) {
		t.Fatalf("expected damaged Mending pickaxe to report borePickWantsXP=true")
	}
	eng := boreEngine{}
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	cfg := boreConfig{WalkMode: "manual", DigInterior: true, BuildFloor: true, BuildWalls: true, BuildCeiling: true, BuildCorners: true, MendPick: true}.normalized()
	breaker := &blockBreaker{}
	var breakSlot int
	var breakTool, breakBlock string
	var dug int

	for tick := uint64(1); tick <= 60; tick++ {
		w.Self.Tick = tick
		p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick)
		eng.tickCount++
		eng.step(ctx, w, p, cfg, breaker, &breakSlot, &breakTool, &breakBlock, &dug, nil, -90, mgl32.Vec2{}, true)
		if dug > 0 {
			blocks[protocol.BlockPos{1, 65, -2}] = "minecraft:air"
			eng.onBlockUpdate(w, protocol.BlockPos{1, 65, -2}, mcstructure.HashBlockState("minecraft:air", nil))
			break
		}
	}
	if dug == 0 {
		t.Fatalf("expected damaged Mending pickaxe to mine wall quartz_ore (status=%q)", eng.statusNote)
	}
}

func boreEnchantedPick(dmg int32, enchID, lvl int16) protocol.ItemInstance {
	return protocol.ItemInstance{
		Stack: protocol.ItemStack{
			NetworkID: 2,
			Count:     1,
			NBTData: map[string]any{
				"Damage": dmg,
				"ench":   []any{map[string]any{"id": enchID, "lvl": lvl}},
			},
		},
	}
}

func TestAutoTunnel3x3RestocksReplacementPickaxe(t *testing.T) {
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
	ctx := &fakeCtx{}
	w.Inventory[0] = protocol.ItemInstance{Stack: protocol.ItemStack{NetworkID: 2, Count: 1, NBTData: map[string]any{"Damage": int32(1550)}}} // only 11 dur left
	w.Inventory[1] = boreBlockItem(3, 64)
	w.Inventory[12] = protocol.ItemInstance{Stack: protocol.ItemStack{NetworkID: 2, Count: 1, NBTData: map[string]any{"Damage": int32(10)}}} // fresh replacement in main inv

	eng := boreEngine{}
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	cfg := boreConfig{WalkMode: "auto", DigInterior: true, PickReserve: 30}.normalized()

	reason, warn := eng.onTick(ctx, w, cfg)
	if reason != "" || warn {
		t.Fatalf("unexpected onTick halt during pick restock: reason=%q warn=%v", reason, warn)
	}
	if !eng.stageBusy || len(eng.restockPend) != 1 {
		t.Fatalf("expected pickaxe restock request to be in flight, stageBusy=%v pend=%d", eng.stageBusy, len(eng.restockPend))
	}
}

func TestAutoTunnel3x3TargetCoordsMultiLeg(t *testing.T) {
	// Flat 8-way target uses diagonal leg then cardinal leg.
	legs, slope, err := borePlanLegs(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 4, Y: 64, Z: 2}, false)
	if err != nil || slope != "flat" {
		t.Fatalf("flat legs failed: err=%v slope=%s", err, slope)
	}
	want := []boreLeg{
		{dir: miner.Pos{X: 1, Z: 1}, slope: "flat", length: 2},
		{dir: miner.Pos{X: 1, Z: 0}, slope: "flat", length: 2},
	}
	if !slices.Equal(legs, want) {
		t.Fatalf("flat legs = %+v, want %+v", legs, want)
	}

	// Sloped target checks steepness and splits up/flat across cardinal legs.
	if _, _, steepErr := borePlanLegs(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Y: 70, Z: 0}, true); steepErr == nil {
		t.Fatalf("expected steep target error when |dy| > |dx|+|dz|")
	}
	slopedLegs, firstSlope, sErr := borePlanLegs(miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 2, Y: 66, Z: 2}, true)
	if sErr != nil || firstSlope != "up" {
		t.Fatalf("sloped legs failed: err=%v firstSlope=%s", sErr, firstSlope)
	}
	wantSloped := []boreLeg{
		{dir: miner.Pos{X: 1}, slope: "up", length: 2},
		{dir: miner.Pos{Z: 1}, slope: "flat", length: 2},
	}
	if !slices.Equal(slopedLegs, wantSloped) {
		t.Fatalf("sloped legs = %+v, want %+v", slopedLegs, wantSloped)
	}

	// Simulate multi-leg target execution setup via HandleCommand.
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
	w.Self.Health = 20
	w.Self.Hunger = 20
	ctx := &fakeCtx{}
	m := NewAutoTunnel()
	_ = m.foodReserve.Set("0")
	if err := m.HandleCommand(ctx, w, ".autotunnel", []string{"to", "2", "66", "2"}); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled() || len(m.bore.legs) != 2 || m.bore.targetPos != (miner.Pos{X: 2, Y: 66, Z: 2}) {
		t.Fatalf("unexpected target setup: enabled=%v legs=%+v said=%v", m.Enabled(), m.bore.legs, ctx.saidCopy())
	}
}

func TestAutoTunnel3x3KillAuraYieldPreservesWatchdog(t *testing.T) {
	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, map[protocol.BlockPos]string{})
	w.Self.Health = 20
	w.Self.Hunger = 20
	ctx := &fakeCtx{}
	m := NewAutoTunnel()
	_ = m.foodReserve.Set("0")
	if err := m.HandleCommand(ctx, w, ".autotunnel", []string{"start", "3x3", "east", "10"}); err != nil {
		t.Fatal(err)
	}
	// Simulate another module (KillAura/AutoWeapon) borrowing the hotbar slot across >4s (90 ticks).
	w.Self.slotBorrows |= slotBorrowAutoWeapon
	for tick := uint64(1); tick <= 95; tick++ {
		w.Self.Tick = tick
		m.OnTick(ctx, w)
		m.OnClientPacket(ctx, w, authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick))
		if !m.Enabled() {
			t.Fatalf("tick %d: 3x3 halted during KillAura slot borrow: %s", tick, m.haltReason)
		}
	}
	w.Self.slotBorrows &^= slotBorrowAutoWeapon
}

func TestAutoTunnel3x3RepeatedShellSendYieldsToDig(t *testing.T) {
	// Enclosed slice 0..2 except ceiling cell (2,67,0) stays air while interior (1,66,0) is netherrack.
	blocks := map[protocol.BlockPos]string{}
	for x := int32(0); x <= 2; x++ {
		for z := int32(-2); z <= 2; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = "minecraft:netherrack"
			blocks[protocol.BlockPos{x, 67, z}] = "minecraft:netherrack"
		}
		for y := int32(64); y <= 66; y++ {
			blocks[protocol.BlockPos{x, y, -2}] = "minecraft:netherrack"
			blocks[protocol.BlockPos{x, y, 2}] = "minecraft:netherrack"
		}
	}
	blocks[protocol.BlockPos{2, 67, 0}] = "minecraft:air"        // stubborn ceiling cell
	blocks[protocol.BlockPos{1, 66, 0}] = "minecraft:netherrack" // occluding interior block

	w := boreTestWorld(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, -90, blocks)
	ctx := &fakeCtx{}
	var eng boreEngine
	eng.reset(w, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)
	cfg := boreConfig{
		Direction:    "east",
		WalkMode:     "auto",
		Length:       2,
		Width:        3,
		Height:       3,
		DigInterior:  true,
		BuildFloor:   true,
		BuildWalls:   true,
		BuildCeiling: true,
		BuildCorners: true,
		Reach:        5,
		Lookahead:    2,
		PlacePerTick: 8,
		PickReserve:  10,
	}.normalized()
	var breaker blockBreaker
	breakSlot := -1
	var breakTool, breakBlock string
	var dug int

	ceil := protocol.BlockPos{2, 67, 0}
	solidRID := mcstructure.HashBlockState("minecraft:netherrack", nil)

	sends := 0
	dugStarted := false
	for tick := uint64(1); tick <= 30; tick++ {
		w.Self.Tick = tick
		ctx.toServer = nil
		eng.tickCount++
		p := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick)
		eng.step(ctx, w, p, cfg, &breaker, &breakSlot, &breakTool, &breakBlock, &dug, nil, -90, mgl32.Vec2{}, true)
		for _, tx := range sentTo[*packet.InventoryTransaction](ctx.toServer) {
			if u, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && u.ActionType == protocol.UseItemActionClickBlock {
				sends++
			}
		}
		if strings.Contains(eng.statusNote, "digging netherrack at 1 66 0") || strings.Contains(eng.statusNote, "selecting tool for netherrack at 1 66 0") {
			dugStarted = true
			break
		}
		// Simulate transient server solid flip followed by actual cell staying air.
		if _, inf := eng.places.inFlight[ceil]; inf {
			eng.onBlockUpdate(w, ceil, solidRID)
		}
	}
	if sends != 2 {
		t.Fatalf("expected 2 ceiling sends before yielding to dig, got %d (status=%q)", sends, eng.statusNote)
	}
	if !dugStarted {
		t.Fatalf("expected boreEngine to yield to digging (1,66,0) after repeated shell sends, status=%q skipUntil=%d tick=%d", eng.statusNote, eng.places.skipUntil[ceil], eng.tickCount)
	}
	if eng.places.skipUntil[ceil] <= eng.tickCount {
		t.Fatalf("expected backoff on stubborn ceiling cell, got skipUntil=%d tick=%d", eng.places.skipUntil[ceil], eng.tickCount)
	}

	// Verify placeSends resets when reaching boreMaxPlaceRetry (4) and sets full 60-tick backoff.
	eng.places.skipUntil = make(map[protocol.BlockPos]uint64)
	eng.places.sends[ceil] = boreMaxPlaceRetry - 1
	eng.tickCount = 50
	w.Self.Tick = 50
	eng.step(ctx, w, authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 50), cfg, &breaker, &breakSlot, &breakTool, &breakBlock, &dug, nil, -90, mgl32.Vec2{}, true)
	// First tick may equip filler slot; run up to 3 ticks to fire the 4th send.
	for tick := uint64(51); tick <= 53 && eng.places.sends[ceil] != 0; tick++ {
		w.Self.Tick = tick
		eng.tickCount = tick
		eng.step(ctx, w, authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, tick), cfg, &breaker, &breakSlot, &breakTool, &breakBlock, &dug, nil, -90, mgl32.Vec2{}, true)
	}
	if eng.places.sends[ceil] != 0 || eng.places.skipUntil[ceil] < eng.tickCount+boreSkipBackoffTicks-3 {
		t.Fatalf("expected full backoff after %d sends, got placeSends=%d skipUntil=%d tick=%d", boreMaxPlaceRetry, eng.places.sends[ceil], eng.places.skipUntil[ceil], eng.tickCount)
	}
}
