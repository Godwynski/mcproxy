package hack

import (
	"reflect"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestKillAuraHappyPathAndNoRotationRewrite(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{}
	defer func() { Friends = oldFriends }()

	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	w.Self.Yaw, w.Self.Pitch = 42, -15
	w.Self.HeldSlot = 2
	w.Inventory[2] = item(11, 1)
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2.5})

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if w.Self.Yaw != 42 || w.Self.Pitch != -15 {
		t.Fatalf("expected yaw/pitch preserved, got %v/%v", w.Self.Yaw, w.Self.Pitch)
	}

	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected 1 InventoryTransaction, got %d", len(txs))
	}
	data, ok := txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData)
	if !ok {
		t.Fatalf("expected UseItemOnEntityTransactionData, got %T", txs[0].TransactionData)
	}
	if data.TargetEntityRuntimeID != 2 || data.ActionType != protocol.UseItemOnEntityActionAttack {
		t.Fatalf("unexpected attack data: %+v", data)
	}
	if data.HotBarSlot != 2 || !reflect.DeepEqual(data.HeldItem, w.Inventory[2]) || data.Position != w.Self.Pos {
		t.Fatalf("unexpected slot/item/pos: %+v", data)
	}

	anims := sentTo[*packet.Animate](ctx.toServer)
	if len(anims) != 1 || anims[0].ActionType != packet.AnimateActionSwingArm || anims[0].EntityRuntimeID != w.Self.RuntimeID {
		t.Fatalf("unexpected swing packets: %+v", anims)
	}
}

func TestKillAuraSwingDisabled(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2})

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	_ = m.swing.Set("false")
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
		t.Fatalf("expected 1 attack")
	}
	if len(sentTo[*packet.Animate](ctx.toServer)) != 0 {
		t.Fatalf("expected no swing when swing=false")
	}
}

func TestKillAuraCPSAccumulator(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2})

	for _, tc := range []struct {
		cps  string
		want int
	}{
		{"10", 10},
		{"20", 20},
		{"1", 1},
		{"7", 7},
	} {
		m := NewKillAura()
		m.setEnabled(true)
		_ = m.cps.Set(tc.cps)
		ctx := &fakeCtx{}
		for range 20 {
			if err := m.OnTick(ctx, w); err != nil {
				t.Fatal(err)
			}
		}
		got := len(sentTo[*packet.InventoryTransaction](ctx.toServer))
		if got != tc.want {
			t.Errorf("cps=%s: got %d attacks in 20 ticks, want %d", tc.cps, got, tc.want)
		}
	}
}

func TestKillAuraMultiTarget(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 3.0})
	spawnMob(w, 3, "minecraft:zombie", mgl32.Vec3{0, 64, 1.5})
	spawnMob(w, 4, "minecraft:zombie", mgl32.Vec3{0, 64, 2.0})
	spawnMob(w, 5, "minecraft:zombie", mgl32.Vec3{0, 64, 2.5})

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("multi=false: got %d attacks, want 1", len(txs))
	}
	if txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID != 3 {
		t.Fatalf("multi=false should hit closest (rt 3)")
	}

	ctx = &fakeCtx{}
	_ = m.multi.Set("true")
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	txs = sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 3 {
		t.Fatalf("multi=true: got %d attacks, want 3", len(txs))
	}
	gotIDs := []uint64{
		txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID,
		txs[1].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID,
		txs[2].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID,
	}
	if gotIDs[0] != 3 || gotIDs[1] != 4 || gotIDs[2] != 5 {
		t.Fatalf("multi=true hit %v, want [3 4 5]", gotIDs)
	}
}

func TestKillAuraFiltersDeadFriendsNonLivingAndOutOfRange(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{"bob": true}
	defer func() { Friends = oldFriends }()

	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))

	spawnPlayer(w, 2, "Bob", mgl32.Vec3{0, 65.62, 2})        // friend
	spawnPlayer(w, 3, "Enemy", mgl32.Vec3{0, 65.62, 2.5})    // player
	spawnMob(w, 4, "minecraft:pig", mgl32.Vec3{0, 64, 2})    // passive mob
	spawnMob(w, 5, "minecraft:zombie", mgl32.Vec3{0, 64, 2}) // hostile mob
	spawnMob(w, 6, "minecraft:item", mgl32.Vec3{0, 64, 1})   // non-living
	spawnMob(w, 7, "minecraft:zombie", mgl32.Vec3{0, 64, 2}) // dead via negative health
	w.Entities[7].Health = -1
	spawnMob(w, 8, "minecraft:zombie", mgl32.Vec3{0, 64, 2})  // dead via UpdateAttributes=0
	spawnMob(w, 9, "minecraft:zombie", mgl32.Vec3{0, 64, 10}) // out of range

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	_ = m.multi.Set("true")

	// Deliver UpdateAttributes health=0 for entity 8 through OnServerPacket.
	deathPkt := &packet.UpdateAttributes{
		EntityRuntimeID: 8,
		Attributes:      []protocol.Attribute{{Name: "minecraft:health", Value: 0}},
	}
	w.ObserveServer(deathPkt)
	m.OnServerPacket(&fakeCtx{}, w, deathPkt)

	checkTargets := func(mode string, want ...uint64) {
		t.Helper()
		m.who.players.Value = mode == "all" || mode == "players" || mode == "players+hostile"
		m.who.hostile.Value = mode != "players"
		m.who.passive.Value = mode == "all" || mode == "mobs"
		ctx := &fakeCtx{}
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
		if len(txs) != len(want) {
			t.Fatalf("targets=%s: got %d attacks, want %d", mode, len(txs), len(want))
		}
		seen := map[uint64]bool{}
		for _, tx := range txs {
			seen[tx.TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID] = true
		}
		for _, id := range want {
			if !seen[id] {
				t.Fatalf("targets=%s: missing expected target %d in %v", mode, id, seen)
			}
		}
	}

	checkTargets("all", 3, 4, 5)
	checkTargets("players", 3)
	checkTargets("mobs", 4, 5)
	checkTargets("hostile", 5)
	checkTargets("players+hostile", 3, 5)
}

func TestKillAuraGuards(t *testing.T) {
	w := testWorld()
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2})

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}

	// Before any PlayerAuthInput (Tick == 0).
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no attack while Tick == 0")
	}

	// Dead player.
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 5))
	w.Self.Dead = true
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no attack while Dead")
	}
}

func TestKillAuraLineOfSightFilter(t *testing.T) {
	w := testWorld()
	blocks := map[protocol.BlockPos]string{
		{2, 64, 0}: "minecraft:netherrack",
		{2, 65, 0}: "minecraft:netherrack",
	}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return b, true
		}
		return "minecraft:air", true
	}
	w.ObserveClient(authInput(mgl32.Vec3{0.5, 65.62, 0.5}, 1))
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{3.5, 64, 0.5})  // behind solid wall
	spawnMob(w, 11, "minecraft:zombie", mgl32.Vec3{-2.0, 64, 0.5}) // clear line of sight

	m := NewKillAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	_ = m.who.fov.Set("360")
	_ = m.multi.Set("true")

	// With line_of_sight=true (default), only visible mob 11 is attacked; walled mob 10 is skipped.
	ctx := &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 || txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID != 11 {
		t.Fatalf("LOS=true: got %d txs (%+v), want only mob 11", len(txs), txs)
	}

	// With line_of_sight=false, both walled and visible mobs are attacked.
	_ = m.los.Set("false")
	ctx2 := &fakeCtx{}
	if err2 := m.OnTick(ctx2, w); err2 != nil {
		t.Fatal(err2)
	}
	txs2 := sentTo[*packet.InventoryTransaction](ctx2.toServer)
	if len(txs2) != 2 {
		t.Fatalf("LOS=false: got %d txs, want 2", len(txs2))
	}
}

func TestKillAuraLineOfSightStabilityEdgeCases(t *testing.T) {
	t.Run("player under 2-high ceiling is attacked", func(t *testing.T) {
		w := testWorld()
		blocks := map[protocol.BlockPos]string{}
		for x := int32(-1); x <= 4; x++ {
			blocks[protocol.BlockPos{x, 66, 0}] = "minecraft:stone"
		}
		w.BlockAt = func(x, y, z int32) (string, bool) {
			if b, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
				return b, true
			}
			return "minecraft:air", true
		}
		// Player Pos is EYE height (feet 64 + 1.62 = 65.62).
		w.ObserveClient(authInput(mgl32.Vec3{0.5, 65.62, 0.5}, 1))
		spawnPlayer(w, 20, "TargetPlayer", mgl32.Vec3{3.0, 65.62, 0.5})

		m := NewKillAura()
		m.setEnabled(true)
		_ = m.cps.Set("20")
		_ = m.who.players.Set("true")
		_ = m.who.fov.Set("360")
		ctx := &fakeCtx{}
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
			t.Fatalf("expected KillAura to attack player under 2-high ceiling")
		}
	})

	t.Run("mob with blocked head but visible torso is attacked", func(t *testing.T) {
		w := testWorld()
		// Lintel at y=65 blocks eye-to-head ray, but torso at y=64.9 is open.
		blocks := map[protocol.BlockPos]string{
			{2, 65, 0}: "minecraft:stone",
		}
		w.BlockAt = func(x, y, z int32) (string, bool) {
			if b, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
				return b, true
			}
			return "minecraft:air", true
		}
		w.ObserveClient(authInput(mgl32.Vec3{0.5, 65.62, 0.5}, 1))
		spawnMob(w, 21, "minecraft:zombie", mgl32.Vec3{3.2, 64.0, 0.5})

		m := NewKillAura()
		m.setEnabled(true)
		_ = m.cps.Set("20")
		_ = m.who.fov.Set("360")
		ctx := &fakeCtx{}
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
			t.Fatalf("expected KillAura to attack mob whose torso is visible under lintel")
		}
	})

	t.Run("non-full blocks allow LOS while full solid walls block LOS", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			block     string
			wantSwing bool
		}{
			{"oak_fence", "minecraft:oak_fence", true},
			{"stone_slab", "minecraft:stone_block_slab", true},
			{"oak_stairs", "minecraft:oak_stairs", true},
			{"glass", "minecraft:glass", true},
			{"oak_leaves", "minecraft:oak_leaves", true},
			{"grass_block", "minecraft:grass_block", false},
			{"bedrock", "minecraft:bedrock", false},
			{"netherrack", "minecraft:netherrack", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := testWorld()
				blocks := map[protocol.BlockPos]string{
					{2, 64, 0}: tc.block,
					{2, 65, 0}: tc.block,
				}
				w.BlockAt = func(x, y, z int32) (string, bool) {
					if b, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
						return b, true
					}
					return "minecraft:air", true
				}
				w.ObserveClient(authInput(mgl32.Vec3{0.5, 65.62, 0.5}, 1))
				spawnMob(w, 30, "minecraft:zombie", mgl32.Vec3{3.5, 64, 0.5})

				m := NewKillAura()
				m.setEnabled(true)
				_ = m.cps.Set("20")
				_ = m.who.fov.Set("360")
				ctx := &fakeCtx{}
				if err := m.OnTick(ctx, w); err != nil {
					t.Fatal(err)
				}
				got := len(sentTo[*packet.InventoryTransaction](ctx.toServer)) == 1
				if got != tc.wantSwing {
					t.Fatalf("block=%s: attacked=%v, want %v", tc.block, got, tc.wantSwing)
				}
			})
		}
	})
}
