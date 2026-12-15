package hack

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func shieldTestWorld() *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Yaw:             0, // facing +Z (south)
		Items: []protocol.ItemEntry{
			{Name: "minecraft:shield", RuntimeID: 1},
			{Name: "minecraft:totem_of_undying", RuntimeID: 2},
			{Name: "minecraft:diamond_sword", RuntimeID: 3},
		},
	})
	w.Offhand = item(1, 1)
	w.BlockAt = func(_, _, _ int32) (string, bool) { return "minecraft:air", true }
	return w
}

func angleDiffDeg(a, b float32) float64 {
	d := math.Mod(float64(a-b)+540, 360) - 180
	return math.Abs(d)
}

func TestAutoShieldBlocksIncomingProjectileFromBehindSilently(t *testing.T) {
	w := shieldTestWorld()
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	ctx := &fakeCtx{}
	as := NewAutoShield()
	_ = as.holdTicks.Set("2")
	m := NewManager(ctx, w, "", []Module{as})
	if err := m.SetEnabled("autoshield", true); err != nil {
		t.Fatal(err)
	}

	// Spawn an arrow 5 blocks behind the player (-Z), moving +Z at 1.0 block/tick (TTC = 5 ticks <= lead_ticks 10).
	m.HandleServer(&packet.AddActor{
		EntityRuntimeID: 50,
		EntityUniqueID:  50,
		EntityType:      "minecraft:arrow",
		Position:        mgl32.Vec3{0.5, 65.0, -4.5},
		Velocity:        mgl32.Vec3{0, 0, 1.0},
	})

	// Tick 1: client is facing south (yaw=0) and sprinting; AutoShield must silent-turn north (~180°), start sneaking, and clear sprint.
	in1 := authInput(eye, 1, packet.InputFlagSprinting, packet.InputFlagSprintDown)
	in1.Yaw, in1.HeadYaw = 0, 0
	out1PK, drop := m.HandleClient(in1)
	if drop || out1PK == nil {
		t.Fatal("AutoShield dropped PlayerAuthInput")
	}
	out1 := out1PK.(*packet.PlayerAuthInput)
	if angleDiffDeg(out1.Yaw, 180) > 5 || angleDiffDeg(out1.HeadYaw, 180) > 5 {
		t.Fatalf("expected silent turn toward -Z (~180°), got yaw=%.1f headYaw=%.1f", out1.Yaw, out1.HeadYaw)
	}
	if !out1.InputData.Load(packet.InputFlagStartSneaking) || !out1.InputData.Load(packet.InputFlagSneaking) || !out1.InputData.Load(packet.InputFlagSneakDown) {
		t.Fatalf("expected StartSneaking+Sneaking+SneakDown on rising edge")
	}
	if out1.InputData.Load(packet.InputFlagSprinting) || out1.InputData.Load(packet.InputFlagSprintDown) {
		t.Fatalf("expected sprint flags cleared while blocking")
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("AutoShield must not send camera/movement packets to client, got %v", ctx.toClient)
	}

	// Arrow despawns; hold_ticks=2 keeps shield up for 2 more ticks without re-sending StartSneaking, then releases with StopSneaking.
	m.HandleServer(&packet.RemoveActor{EntityUniqueID: 50})
	for tick := uint64(2); tick <= 3; tick++ {
		outPK, _ := m.HandleClient(authInput(eye, tick))
		out := outPK.(*packet.PlayerAuthInput)
		if !out.InputData.Load(packet.InputFlagSneaking) || out.InputData.Load(packet.InputFlagStartSneaking) {
			t.Fatalf("tick %d: expected sustained sneaking without StartSneaking", tick)
		}
	}
	outRelPK, _ := m.HandleClient(authInput(eye, 4))
	outRel := outRelPK.(*packet.PlayerAuthInput)
	if outRel.InputData.Load(packet.InputFlagSneaking) || !outRel.InputData.Load(packet.InputFlagStopSneaking) {
		t.Fatalf("expected clean StopSneaking release after hold_ticks")
	}
	if angleDiffDeg(outRel.Yaw, 0) > 1 {
		t.Fatalf("expected yaw restored to client yaw 0 after release, got %.1f", outRel.Yaw)
	}
}

func TestAutoShieldIgnoresNonThreateningProjectiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  string
		pos  mgl32.Vec3
		vel  mgl32.Vec3
		wall bool
	}{
		{name: "flying away", typ: "minecraft:arrow", pos: mgl32.Vec3{0.5, 65.0, -3.5}, vel: mgl32.Vec3{0, 0, -1.0}},
		{name: "missing wide", typ: "minecraft:arrow", pos: mgl32.Vec3{4.5, 65.0, -4.5}, vel: mgl32.Vec3{0, 0, 1.0}},
		{name: "stuck in ground", typ: "minecraft:arrow", pos: mgl32.Vec3{0.5, 64.5, 2.0}, vel: mgl32.Vec3{0, 0, 0}},
		{name: "behind wall", typ: "minecraft:wither_skull", pos: mgl32.Vec3{0.5, 65.0, 4.5}, vel: mgl32.Vec3{0, 0, -1.0}, wall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := shieldTestWorld()
			if tc.wall {
				w.BlockAt = func(_, _, z int32) (string, bool) {
					if z == 2 {
						return "minecraft:stone", true
					}
					return "minecraft:air", true
				}
			}
			eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
			ctx := &fakeCtx{}
			m := NewManager(ctx, w, "", []Module{NewAutoShield()})
			_ = m.SetEnabled("autoshield", true)
			m.HandleServer(&packet.AddActor{
				EntityRuntimeID: 60,
				EntityUniqueID:  60,
				EntityType:      tc.typ,
				Position:        tc.pos,
				Velocity:        tc.vel,
			})
			outPK, _ := m.HandleClient(authInput(eye, 1))
			out := outPK.(*packet.PlayerAuthInput)
			if out.InputData.Load(packet.InputFlagSneaking) {
				t.Fatalf("unexpected block for %s", tc.name)
			}
		})
	}
}

func TestAutoShieldBlocksWitherSkeletonAndSkipsAxeBreakers(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}

	t.Run("wither_skeleton_behind_player", func(t *testing.T) {
		w := shieldTestWorld()
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		spawnMob(w, 70, "minecraft:wither_skeleton", mgl32.Vec3{0.5, 64.0, -2.5})
		outPK, _ := m.HandleClient(authInput(eye, 1))
		out := outPK.(*packet.PlayerAuthInput)
		if !out.InputData.Load(packet.InputFlagSneaking) || angleDiffDeg(out.Yaw, 180) > 5 {
			t.Fatalf("expected silent block facing wither_skeleton (~180°), sneak=%v yaw=%.1f", out.InputData.Load(packet.InputFlagSneaking), out.Yaw)
		}
	})

	t.Run("skips_piglin_brute_when_avoid_axes_on", func(t *testing.T) {
		w := shieldTestWorld()
		ctx := &fakeCtx{}
		as := NewAutoShield()
		m := NewManager(ctx, w, "", []Module{as})
		_ = m.SetEnabled("autoshield", true)
		spawnMob(w, 71, "minecraft:piglin_brute", mgl32.Vec3{0.5, 64.0, 2.5})
		outPK, _ := m.HandleClient(authInput(eye, 1))
		if outPK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
			t.Fatal("should skip piglin_brute when avoid_axes=on")
		}
		_ = as.avoidAxes.Set("off")
		out2PK, _ := m.HandleClient(authInput(eye, 2))
		if !out2PK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
			t.Fatal("should block piglin_brute when avoid_axes=off")
		}
	})

	t.Run("shulker_bullet_homing_close_with_zero_vel", func(t *testing.T) {
		w := shieldTestWorld()
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		spawnMob(w, 72, "minecraft:shulker_bullet", mgl32.Vec3{-2.0, 65.0, 0.5})
		outPK, _ := m.HandleClient(authInput(eye, 1))
		out := outPK.(*packet.PlayerAuthInput)
		if !out.InputData.Load(packet.InputFlagSneaking) || angleDiffDeg(out.Yaw, 90) > 10 {
			t.Fatalf("expected silent block facing shulker_bullet (~90° west), sneak=%v yaw=%.1f", out.InputData.Load(packet.InputFlagSneaking), out.Yaw)
		}
	})
}

func TestAutoShieldPreservesClientSneakAndRespectsEating(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	w := shieldTestWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoShield()})
	_ = m.SetEnabled("autoshield", true)
	spawnMob(w, 80, "minecraft:wither_skeleton", mgl32.Vec3{0.5, 64.0, -2.0})

	// Client already sneaking: still silent-rotates toward threat without synthesizing StartSneaking.
	in := authInput(eye, 1, packet.InputFlagSneaking, packet.InputFlagSneakDown)
	outPK, _ := m.HandleClient(in)
	out := outPK.(*packet.PlayerAuthInput)
	if angleDiffDeg(out.Yaw, 180) > 5 {
		t.Fatalf("expected silent rotation while client already sneaking, got yaw=%.1f", out.Yaw)
	}
	if out.InputData.Load(packet.InputFlagStartSneaking) || out.InputData.Load(packet.InputFlagStopSneaking) {
		t.Fatal("must not synthesize sneak edge flags when client is already sneaking")
	}

	// While AutoEat is eating, AutoShield must not interfere.
	w.Self.Eating = true
	outEatPK, _ := m.HandleClient(authInput(eye, 2))
	outEat := outEatPK.(*packet.PlayerAuthInput)
	if outEat.InputData.Load(packet.InputFlagSneaking) || angleDiffDeg(outEat.Yaw, 0) > 1 {
		t.Fatalf("AutoShield interfered while eating: sneak=%v yaw=%.1f", outEat.InputData.Load(packet.InputFlagSneaking), outEat.Yaw)
	}
}

func TestAutoShieldAutoEquipsOnlyIntoEmptyOffhand(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}

	t.Run("equips_from_inventory_into_empty_offhand", func(t *testing.T) {
		w := shieldTestWorld()
		w.Offhand = protocol.ItemInstance{}
		w.Inventory[12] = item(1, 1) // shield in main inventory
		w.ObserveClient(authInput(eye, 1))
		spawnMob(w, 90, "minecraft:wither_skeleton", mgl32.Vec3{0.5, 64.0, 2.5})
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		m.tickOnce()
		if w.ItemName(w.Offhand) != "minecraft:shield" || w.Inventory[12].Stack.Count != 0 {
			t.Fatalf("expected shield equipped to offhand, offhand=%+v slot12=%+v", w.Offhand, w.Inventory[12])
		}
	})

	t.Run("never_overwrites_totem_in_offhand", func(t *testing.T) {
		w := shieldTestWorld()
		w.Offhand = item(2, 1) // totem of undying
		w.Inventory[12] = item(1, 1)
		w.ObserveClient(authInput(eye, 1))
		spawnMob(w, 91, "minecraft:wither_skeleton", mgl32.Vec3{0.5, 64.0, 2.5})
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		m.tickOnce()
		if w.ItemName(w.Offhand) != "minecraft:totem_of_undying" {
			t.Fatalf("AutoShield overwrote totem in offhand: %+v", w.Offhand)
		}
	})

	t.Run("works_with_shield_in_main_hand", func(t *testing.T) {
		w := shieldTestWorld()
		w.Offhand = protocol.ItemInstance{}
		w.Inventory[0] = item(1, 1) // shield in held hotbar slot 0
		w.Self.HeldSlot = 0
		spawnMob(w, 92, "minecraft:wither_skeleton", mgl32.Vec3{0.5, 64.0, -2.0})
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		outPK, _ := m.HandleClient(authInput(eye, 1))
		if !outPK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
			t.Fatal("expected AutoShield to block when shield is held in main hand")
		}
	})

	t.Run("infers_velocity_from_move_packets", func(t *testing.T) {
		w := shieldTestWorld()
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		// Spawn wither_skull with zero initial velocity, then move it toward player via MoveActorAbsolute.
		m.HandleServer(&packet.AddActor{
			EntityRuntimeID: 93,
			EntityUniqueID:  93,
			EntityType:      "minecraft:wither_skull",
			Position:        mgl32.Vec3{0.5, 65.0, -6.5},
		})
		m.HandleServer(&packet.MoveActorAbsolute{
			EntityRuntimeID: 93,
			Position:        mgl32.Vec3{0.5, 65.0, -5.5},
		})
		outPK, _ := m.HandleClient(authInput(eye, 1))
		out := outPK.(*packet.PlayerAuthInput)
		if !out.InputData.Load(packet.InputFlagSneaking) || angleDiffDeg(out.Yaw, 180) > 5 {
			t.Fatalf("expected silent block from inferred MoveActorAbsolute velocity, sneak=%v yaw=%.1f", out.InputData.Load(packet.InputFlagSneaking), out.Yaw)
		}
	})
}

func TestAutoShieldBlocksEnemyPlayersAndIgnoresFriends(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	RemoveFriend("Raider")
	t.Cleanup(func() { RemoveFriend("Raider") })

	w := shieldTestWorld()
	ctx := &fakeCtx{}
	as := NewAutoShield()
	m := NewManager(ctx, w, "", []Module{as})
	_ = m.SetEnabled("autoshield", true)

	// Enemy player 2.5 blocks behind -> must silent-turn (~180°) and block.
	w.Entities[200] = &Entity{RuntimeID: 200, UniqueID: 200, Type: "minecraft:player", Name: "Raider", Pos: mgl32.Vec3{0.5, 64.0, -2.0}, IsPlayer: true}
	outPK, _ := m.HandleClient(authInput(eye, 1))
	out := outPK.(*packet.PlayerAuthInput)
	if !out.InputData.Load(packet.InputFlagSneaking) || angleDiffDeg(out.Yaw, 180) > 5 {
		t.Fatalf("expected silent block against enemy player, sneak=%v yaw=%.1f", out.InputData.Load(packet.InputFlagSneaking), out.Yaw)
	}

	// Mark player as friend -> ignored when ignore_friends=on.
	AddFriend("Raider")
	_ = as.OnDisable(ctx, w)
	outFriendPK, _ := m.HandleClient(authInput(eye, 2))
	if outFriendPK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("should ignore friend player when ignore_friends=on")
	}

	// With ignore_friends=off -> blocks friend too.
	_ = as.ignoreFriends.Set("off")
	outFriendOffPK, _ := m.HandleClient(authInput(eye, 3))
	if !outFriendOffPK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("should block friend player when ignore_friends=off")
	}

	// With players=off -> ignores all players.
	_ = as.players.Set("off")
	_ = as.OnDisable(ctx, w)
	outOffPK, _ := m.HandleClient(authInput(eye, 4))
	if outOffPK.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("should ignore players when players=off")
	}
}
