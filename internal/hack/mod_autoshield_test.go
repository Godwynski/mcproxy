package hack

import (
	"math"
	"strings"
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

// shieldHandWorld: totem in offhand, sword held in slot 0, an arrow 5 blocks behind flying in.
func shieldHandWorld(t *testing.T, shieldSlot int) (*World, *Manager, *fakeCtx, *AutoShield) {
	t.Helper()
	w := shieldTestWorld()
	w.Offhand = item(2, 1)
	w.Inventory[0] = item(3, 1)
	w.Self.HeldSlot = 0
	if shieldSlot >= 0 {
		w.Inventory[shieldSlot] = item(1, 1)
	}
	ctx := &fakeCtx{}
	as := NewAutoShield()
	_ = as.holdTicks.Set("2")
	m := NewManager(ctx, w, "", []Module{as})
	if err := m.SetEnabled("autoshield", true); err != nil {
		t.Fatal(err)
	}
	m.HandleServer(&packet.AddActor{EntityRuntimeID: 50, EntityUniqueID: 50, EntityType: "minecraft:arrow",
		Position: mgl32.Vec3{0.5, 65.0, -4.5}, Velocity: mgl32.Vec3{0, 0, 1.0}})
	return w, m, ctx, as
}

func sneakingOut(t *testing.T, pk packet.Packet) bool {
	t.Helper()
	return pk.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking)
}

func TestAutoShieldSwapsHotbarShieldIntoHandKeepingTotem(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	w, m, ctx, _ := shieldHandWorld(t, 4)

	out, _ := m.HandleClient(authInput(eye, 1))
	if !sneakingOut(t, out) || w.Self.HeldSlot != 4 {
		t.Fatalf("expected block with hotbar shield in hand, sneak=%v held=%d", sneakingOut(t, out), w.Self.HeldSlot)
	}
	if w.ItemName(w.Offhand) != "minecraft:totem_of_undying" {
		t.Fatalf("totem left the offhand: %+v", w.Offhand)
	}
	var sawEquip bool
	for _, pk := range ctx.toServer {
		if eq, ok := pk.(*packet.MobEquipment); ok && eq.HotBarSlot == 4 {
			sawEquip = true
		}
	}
	if !sawEquip {
		t.Fatalf("server was not told the shield slot is held: %v", ctx.toServer)
	}
	// The client echoes our switch; that must not cancel the swap-back.
	m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 4, InventorySlot: 4, WindowID: protocol.WindowIDInventory})

	// Arrow gone: shield stays up for hold_ticks, then the sword comes back.
	m.HandleServer(&packet.RemoveActor{EntityUniqueID: 50})
	for tick := uint64(2); tick <= 3; tick++ {
		if out, _ := m.HandleClient(authInput(eye, tick)); !sneakingOut(t, out) || w.Self.HeldSlot != 4 {
			t.Fatalf("tick %d: expected shield still held and raised", tick)
		}
	}
	if out, _ := m.HandleClient(authInput(eye, 4)); sneakingOut(t, out) || w.Self.HeldSlot != 0 {
		t.Fatalf("expected release and sword back in slot 0, sneak=%v held=%d", sneakingOut(t, out), w.Self.HeldSlot)
	}
	if w.Self.SlotBorrowed() {
		t.Fatal("hotbar still borrowed after release")
	}
}

func TestAutoShieldFetchesStoredShieldToHotbar(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}

	// answer opens the inventory screen and answers the shield move with status.
	answer := func(t *testing.T, m *Manager, ctx *fakeCtx, status uint8) {
		t.Helper()
		m.HandleServer(&packet.ContainerOpen{WindowID: 7, ContainerType: 0xff})
		reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
		if len(reqs) != 1 {
			t.Fatalf("expected one move request after the screen opened, got %d", len(reqs))
		}
		m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: reqs[0].Requests[0].RequestID, Status: status}}})
	}

	t.Run("into_empty_slot_then_held_after_server_ok", func(t *testing.T) {
		w, m, ctx, _ := shieldHandWorld(t, 20)
		m.HandleClient(authInput(eye, 1))
		if w.ItemName(w.Inventory[1]) != "minecraft:shield" || w.Inventory[20].Stack.Count != 0 {
			t.Fatalf("expected shield moved to empty slot 1, slot1=%+v slot20=%+v", w.Inventory[1], w.Inventory[20])
		}
		if w.Self.HeldSlot != 0 {
			t.Fatalf("selected the shield before the server confirmed the move (held=%d)", w.Self.HeldSlot)
		}
		req := sentTo[*packet.ItemStackRequest](ctx.toServer)
		if len(req) != 0 {
			t.Fatal("move request sent before the inventory screen opened")
		}
		answer(t, m, ctx, protocol.ItemStackResponseStatusOK)
		if _, ok := sentTo[*packet.ItemStackRequest](ctx.toServer)[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction); !ok {
			t.Fatal("expected a place into the empty slot")
		}
		out, _ := m.HandleClient(authInput(eye, 2))
		if !sneakingOut(t, out) || w.Self.HeldSlot != 1 {
			t.Fatalf("expected block with the fetched shield, sneak=%v held=%d", sneakingOut(t, out), w.Self.HeldSlot)
		}
	})

	t.Run("full_hotbar_swaps_with_slot_8", func(t *testing.T) {
		w, m, ctx, _ := shieldHandWorld(t, -1)
		for i := 1; i < 9; i++ {
			w.Inventory[i] = item(3, 1)
		}
		w.Inventory[20] = item(1, 1)
		m.HandleClient(authInput(eye, 1))
		if w.ItemName(w.Inventory[8]) != "minecraft:shield" || w.ItemName(w.Inventory[20]) != "minecraft:diamond_sword" {
			t.Fatalf("expected shield swapped into slot 8, slot8=%+v slot20=%+v", w.Inventory[8], w.Inventory[20])
		}
		answer(t, m, ctx, protocol.ItemStackResponseStatusOK)
		if _, ok := sentTo[*packet.ItemStackRequest](ctx.toServer)[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction); !ok {
			t.Fatal("expected a swap with a full hotbar")
		}
	})

	t.Run("server_refusal_rolls_back_and_never_selects", func(t *testing.T) {
		w, m, ctx, _ := shieldHandWorld(t, 20)
		m.HandleClient(authInput(eye, 1))
		answer(t, m, ctx, protocol.ItemStackResponseStatusError)
		if w.ItemName(w.Inventory[20]) != "minecraft:shield" || w.Inventory[1].Stack.Count != 0 || w.Self.HeldSlot != 0 {
			t.Fatalf("expected rollback, slot1=%+v slot20=%+v held=%d", w.Inventory[1], w.Inventory[20], w.Self.HeldSlot)
		}
		m.HandleClient(authInput(eye, 2))
		if w.ItemName(w.Inventory[20]) != "minecraft:shield" {
			t.Fatal("a refused move was retried on the very next tick")
		}
	})
}

func TestAutoShieldHandSwapYieldsToThePlayer(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}

	t.Run("attack_puts_weapon_back_first", func(t *testing.T) {
		w, m, _, _ := shieldHandWorld(t, 4)
		m.HandleClient(authInput(eye, 1))
		if w.Self.HeldSlot != 4 {
			t.Fatalf("setup: shield not in hand (held=%d)", w.Self.HeldSlot)
		}
		hit := &protocol.UseItemOnEntityTransactionData{TargetEntityRuntimeID: 77, ActionType: protocol.UseItemOnEntityActionAttack,
			HotBarSlot: 4, HeldItem: w.Inventory[4]}
		m.HandleClient(&packet.InventoryTransaction{TransactionData: hit})
		if w.Self.HeldSlot != 0 || hit.HotBarSlot != 0 || w.ItemName(hit.HeldItem) != "minecraft:diamond_sword" {
			t.Fatalf("attack should go out with the sword, held=%d hitSlot=%d item=%q", w.Self.HeldSlot, hit.HotBarSlot, w.ItemName(hit.HeldItem))
		}
		// Arrow still incoming, but you just swung: no grabbing the hand back right away.
		m.HandleClient(authInput(eye, 2))
		if w.Self.HeldSlot != 0 {
			t.Fatalf("hand-swap retook the hand right after an attack (held=%d)", w.Self.HeldSlot)
		}
	})

	t.Run("manual_slot_pick_wins", func(t *testing.T) {
		w, m, _, _ := shieldHandWorld(t, 4)
		m.HandleClient(authInput(eye, 1))
		m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 2, InventorySlot: 2, WindowID: protocol.WindowIDInventory})
		if w.Self.HeldSlot != 2 || w.Self.SlotBorrowed() {
			t.Fatalf("manual pick should end the swap, held=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		m.HandleServer(&packet.RemoveActor{EntityUniqueID: 50})
		for tick := uint64(2); tick <= 5; tick++ {
			m.HandleClient(authInput(eye, tick))
		}
		if w.Self.HeldSlot != 2 {
			t.Fatalf("release switched away from the slot you picked (held=%d)", w.Self.HeldSlot)
		}
	})

	t.Run("setting_off_never_touches_hand", func(t *testing.T) {
		w, m, _, as := shieldHandWorld(t, 4)
		_ = as.handSwap.Set("false")
		if out, _ := m.HandleClient(authInput(eye, 1)); sneakingOut(t, out) || w.Self.HeldSlot != 0 {
			t.Fatalf("hand_swap off: expected no block and no switch, held=%d", w.Self.HeldSlot)
		}
	})

	t.Run("other_module_holding_the_hotbar", func(t *testing.T) {
		w, m, _, _ := shieldHandWorld(t, 4)
		w.Self.setSlotBorrow(slotBorrowAutoEat, true)
		m.HandleClient(authInput(eye, 1))
		if w.Self.HeldSlot != 0 {
			t.Fatalf("hand-swap took the hotbar from another module (held=%d)", w.Self.HeldSlot)
		}
	})
}

func TestAutoShieldBlocksTridentsAndWindCharges(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	for _, typ := range []string{"minecraft:thrown_trident", "minecraft:breeze_wind_charge_projectile", "minecraft:wind_charge_projectile"} {
		w := shieldTestWorld()
		m := NewManager(&fakeCtx{}, w, "", []Module{NewAutoShield()})
		_ = m.SetEnabled("autoshield", true)
		m.HandleServer(&packet.AddActor{EntityRuntimeID: 60, EntityUniqueID: 60, EntityType: typ,
			Position: mgl32.Vec3{0.5, 65.0, -4.5}, Velocity: mgl32.Vec3{0, 0, 1.0}})
		if out, _ := m.HandleClient(authInput(eye, 1)); !sneakingOut(t, out) {
			t.Fatalf("%s: expected AutoShield to block", typ)
		}
	}
}

func TestAutoShieldPicksTheShieldWithMostUses(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	w, m, _, _ := shieldHandWorld(t, -1)
	w.Inventory[3] = damagedItem(1, 300) // 36 uses left
	w.Inventory[5] = damagedItem(1, 10)  // 326 uses left
	w.Inventory[20] = item(1, 1)         // full, but stored: a hotbar shield blocks sooner
	m.HandleClient(authInput(eye, 1))
	if w.Self.HeldSlot != 5 {
		t.Fatalf("expected the healthier hotbar shield in slot 5, held=%d", w.Self.HeldSlot)
	}
}

func TestAutoShieldWarnsOnceWhenShieldIsNearlyBroken(t *testing.T) {
	w := shieldTestWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 1))
	w.Offhand = damagedItem(1, 320) // 16 uses left
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoShield()})
	_ = m.SetEnabled("autoshield", true)
	warnings := func() []string {
		var out []string
		for _, msg := range ctx.saidCopy() {
			if strings.Contains(msg, "almost broken") {
				out = append(out, msg)
			}
		}
		return out
	}
	m.tickOnce()
	m.tickOnce()
	said := warnings()
	if len(said) != 1 || !strings.Contains(said[0], "16 uses left") {
		t.Fatalf("expected one low-durability warning, got %q", said)
	}
	// A fresh shield clears the warning; wearing it down again warns again.
	w.Offhand = item(1, 1)
	m.tickOnce()
	w.Offhand = damagedItem(1, 330)
	m.tickOnce()
	if said = warnings(); len(said) != 2 || !strings.Contains(said[1], "6 uses left") {
		t.Fatalf("expected a second warning for the next worn shield, got %q", said)
	}
}

func TestAutoShieldLeavesTheHandAloneWhileMiningOrUsingItems(t *testing.T) {
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}

	t.Run("mining_returns_the_hand", func(t *testing.T) {
		w, m, _, _ := shieldHandWorld(t, 4)
		m.HandleClient(authInput(eye, 1))
		if w.Self.HeldSlot != 4 {
			t.Fatalf("setup: shield not in hand (held=%d)", w.Self.HeldSlot)
		}
		in := authInput(eye, 2, packet.InputFlagPerformBlockActions)
		in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{3, 64, 0}, Face: 1}})
		m.HandleClient(in)
		if w.Self.HeldSlot != 0 {
			t.Fatalf("mining with the shield: expected your tool back in slot 0, held=%d", w.Self.HeldSlot)
		}
		m.HandleClient(authInput(eye, 3))
		if w.Self.HeldSlot != 0 {
			t.Fatalf("hand-swap retook the hand right after mining (held=%d)", w.Self.HeldSlot)
		}
	})

	t.Run("using_an_item_pauses_hand_swap", func(t *testing.T) {
		w, m, _, _ := shieldHandWorld(t, 4)
		m.HandleClient(&packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir}})
		m.HandleClient(authInput(eye, 1))
		if w.Self.HeldSlot != 0 {
			t.Fatalf("hand-swap took the hand right after you used an item (held=%d)", w.Self.HeldSlot)
		}
	})
}
