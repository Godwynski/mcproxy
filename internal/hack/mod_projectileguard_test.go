package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestProjectileGuardUsesMeleeOnClosestCrosshairProjectile(t *testing.T) {
	w := testWorld()
	eye := mgl32.Vec3{0.5, 65.5, 0.5}
	w.ObserveClient(authInput(eye, 10))
	w.Self.HeldSlot = 2
	w.Inventory[2] = item(11, 1)
	spawnMob(w, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 2.9}))
	spawnMob(w, 3, "minecraft:shulker_bullet", eye.Add(mgl32.Vec3{0, 0, 2.1}))
	spawnMob(w, 4, "minecraft:arrow", eye.Add(mgl32.Vec3{0, 0, 1}))
	spawnMob(w, 5, "minecraft:zombie", eye.Add(mgl32.Vec3{0, 0, 1}))
	ctx := &fakeCtx{}
	guard := NewProjectileGuard()
	manager := NewManager(ctx, w, "", []Module{guard})
	manager.tickOnce()
	if len(ctx.toServer) != 0 {
		t.Fatal("guard should start disabled")
	}
	if err := manager.SetEnabled("projectileguard", true); err != nil {
		t.Fatal(err)
	}
	checkAttack := func(want uint64) {
		t.Helper()
		txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
		if len(txs) != 1 || len(sentTo[*packet.Animate](ctx.toServer)) != 1 {
			t.Fatalf("expected one melee attack and one swing, got %v", ctx.toServer)
		}
		tx := txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData)
		if tx.TargetEntityRuntimeID != want || tx.ActionType != protocol.UseItemOnEntityActionAttack ||
			tx.HotBarSlot != 2 || tx.HeldItem.Stack.NetworkID != 11 || tx.Position != eye {
			t.Fatalf("unexpected melee attack: %+v", tx)
		}
		ctx.toServer = nil
	}
	manager.tickOnce()
	checkAttack(3)

	w.ObserveServer(&packet.RemoveActor{EntityUniqueID: 3})
	w.ObserveClient(authInput(eye, 13))
	manager.tickOnce()
	if len(ctx.toServer) != 0 {
		t.Fatal("guard ignored the attack cooldown")
	}
	w.ObserveClient(authInput(eye, 14))
	manager.tickOnce()
	checkAttack(2)
}

func TestProjectileGuardRespectsRangeAimTerrainAndPlayerState(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		offset                         mgl32.Vec3
		wall, dead, spectator, noInput bool
	}{
		{name: "out of reach", offset: mgl32.Vec3{0, 0, 3.1}},
		{name: "off crosshair", offset: mgl32.Vec3{1, 0, 2}},
		{name: "behind the player", offset: mgl32.Vec3{0, 0, -2}},
		{name: "behind a wall", offset: mgl32.Vec3{0, 0, 2}, wall: true},
		{name: "player dead", offset: mgl32.Vec3{0, 0, 2}, dead: true},
		{name: "spectator", offset: mgl32.Vec3{0, 0, 2}, spectator: true},
		{name: "no player input", offset: mgl32.Vec3{0, 0, 2}, noInput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := testWorld()
			eye := mgl32.Vec3{0.5, 65.5, 0.5}
			if !tc.noInput {
				w.ObserveClient(authInput(eye, 1))
			}
			w.Self.Dead = tc.dead
			if tc.spectator {
				w.Self.GameMode = packet.GameTypeSpectator
			}
			if tc.wall {
				w.BlockAt = func(_, _, z int32) (string, bool) {
					if z == 1 {
						return "minecraft:stone", true
					}
					return "minecraft:air", true
				}
			}
			spawnMob(w, 2, "minecraft:fireball", eye.Add(tc.offset))
			ctx := &fakeCtx{}
			guard := NewProjectileGuard()
			_ = guard.silent360.Set("off")
			if err := guard.OnTick(ctx, w); err != nil {
				t.Fatal(err)
			}
			if len(ctx.toServer) != 0 {
				t.Fatalf("guard attacked when %s: %v", tc.name, ctx.toServer)
			}
		})
	}
}

func TestProjectileGuardSilent360SwatsBehindAndOffCrosshair(t *testing.T) {
	for _, tc := range []struct {
		name       string
		entityType string
		offset     mgl32.Vec3
		wall       bool
		wantAttack bool
	}{
		{name: "shulker bullet behind player", entityType: "minecraft:shulker_bullet", offset: mgl32.Vec3{0, 0, -2.0}, wantAttack: true},
		{name: "fireball off crosshair", entityType: "minecraft:fireball", offset: mgl32.Vec3{1.5, 0, 1.5}, wantAttack: true},
		{name: "behind a wall still blocked", entityType: "minecraft:shulker_bullet", offset: mgl32.Vec3{0, 0, 2.0}, wall: true, wantAttack: false},
		{name: "out of reach ignored", entityType: "minecraft:shulker_bullet", offset: mgl32.Vec3{0, 0, -3.5}, wantAttack: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := testWorld()
			eye := mgl32.Vec3{0.5, 65.5, 0.5}
			w.ObserveClient(authInput(eye, 10))
			if tc.wall {
				w.BlockAt = func(_, _, z int32) (string, bool) {
					if z == 1 {
						return "minecraft:stone", true
					}
					return "minecraft:air", true
				}
			}
			spawnMob(w, 7, tc.entityType, eye.Add(tc.offset))
			ctx := &fakeCtx{}
			guard := NewProjectileGuard() // silent_360 defaults to true
			if err := guard.OnTick(ctx, w); err != nil {
				t.Fatal(err)
			}
			txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
			if tc.wantAttack && len(txs) != 1 {
				t.Fatalf("expected 360 swat attack, got %v", ctx.toServer)
			}
			if !tc.wantAttack && len(txs) != 0 {
				t.Fatalf("unexpected attack when %s: %v", tc.name, ctx.toServer)
			}
		})
	}
}

// swatWorld: player eye at (0.5, 65.5, 0.5), looking south (+Z), Fireball Swat enabled.
func swatWorld(t *testing.T) (*World, *Manager, *fakeCtx, *ProjectileGuard, mgl32.Vec3) {
	t.Helper()
	w := testWorld()
	eye := mgl32.Vec3{0.5, 65.5, 0.5}
	w.ObserveClient(authInput(eye, 10))
	ctx := &fakeCtx{}
	guard := NewProjectileGuard()
	m := NewManager(ctx, w, "", []Module{guard})
	if err := m.SetEnabled("projectileguard", true); err != nil {
		t.Fatal(err)
	}
	return w, m, ctx, guard, eye
}

func addMoving(m *Manager, rt uint64, typ string, pos, vel mgl32.Vec3) {
	m.HandleServer(&packet.AddActor{EntityRuntimeID: rt, EntityUniqueID: int64(rt), EntityType: typ, Position: pos, Velocity: vel})
}

func TestFireballSwatLeadsIncomingFireballsForLag(t *testing.T) {
	swats := func(ctx *fakeCtx) int { return len(sentTo[*packet.InventoryTransaction](ctx.toServer)) }

	t.Run("approaching_just_outside_reach_is_swatted", func(t *testing.T) {
		_, m, ctx, _, eye := swatWorld(t)
		addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 4.5}), mgl32.Vec3{0, 0, -1})
		m.tickOnce()
		if swats(ctx) != 1 {
			t.Fatalf("expected a lag-led swat at 4.5 blocks, got %v", ctx.toServer)
		}
	})
	t.Run("lead_off_waits_for_melee_reach", func(t *testing.T) {
		_, m, ctx, guard, eye := swatWorld(t)
		_ = guard.lagLead.Set("0")
		addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 4.5}), mgl32.Vec3{0, 0, -1})
		m.tickOnce()
		if swats(ctx) != 0 {
			t.Fatal("swatted beyond reach with lag lead off")
		}
	})
	t.Run("receding_fireball_gets_no_lead", func(t *testing.T) {
		_, m, ctx, _, eye := swatWorld(t)
		addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 3.5}), mgl32.Vec3{0, 0, 1})
		m.tickOnce()
		if swats(ctx) != 0 {
			t.Fatal("swatted a fireball flying away beyond melee reach")
		}
	})
	t.Run("lead_is_capped", func(t *testing.T) {
		_, m, ctx, _, eye := swatWorld(t)
		addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 5.5}), mgl32.Vec3{0, 0, -3})
		m.tickOnce()
		if swats(ctx) != 0 {
			t.Fatal("lead reached past melee reach + 2 blocks")
		}
	})
}

func TestFireballSwatAimsBackAtTheGhast(t *testing.T) {
	clientInput := func(eye mgl32.Vec3) *packet.PlayerAuthInput {
		in := authInput(eye, 11)
		in.Yaw, in.HeadYaw, in.Pitch = 90, 90, 10 // looking west, slightly down
		return in
	}
	ghastAt := mgl32.Vec3{0.5, 63.5, 20.5} // body center = (0.5, 65.5, 20.5): due south, level

	t.Run("faces_the_ghast_while_its_fireball_closes_in", func(t *testing.T) {
		w, m, ctx, _, eye := swatWorld(t)
		spawnMob(w, 30, "minecraft:ghast", ghastAt)
		addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 8}), mgl32.Vec3{0, 0, -1})
		out, _ := m.HandleClient(clientInput(eye))
		p := out.(*packet.PlayerAuthInput)
		if angleDiffDeg(p.Yaw, 0) > 2 || angleDiffDeg(p.HeadYaw, 0) > 2 || p.Pitch < -2 || p.Pitch > 2 {
			t.Fatalf("expected server rotation at the ghast (yaw 0, pitch 0), got yaw=%.1f head=%.1f pitch=%.1f", p.Yaw, p.HeadYaw, p.Pitch)
		}
		if len(ctx.toClient) != 0 {
			t.Fatal("aiming back must not move the client camera")
		}
	})

	for _, tc := range []struct {
		name  string
		setup func(w *World, m *Manager, g *ProjectileGuard, eye mgl32.Vec3)
	}{
		{"setting_off", func(w *World, m *Manager, g *ProjectileGuard, eye mgl32.Vec3) {
			_ = g.aimBack.Set("false")
			spawnMob(w, 30, "minecraft:ghast", ghastAt)
			addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 8}), mgl32.Vec3{0, 0, -1})
		}},
		{"crosshair_mode", func(w *World, m *Manager, g *ProjectileGuard, eye mgl32.Vec3) {
			_ = g.silent360.Set("false")
			spawnMob(w, 30, "minecraft:ghast", ghastAt)
			addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 8}), mgl32.Vec3{0, 0, -1})
		}},
		{"fireball_flying_away", func(w *World, m *Manager, _ *ProjectileGuard, eye mgl32.Vec3) {
			spawnMob(w, 30, "minecraft:ghast", ghastAt)
			addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 8}), mgl32.Vec3{0, 0, 1})
		}},
		{"ghast_off_the_flight_path", func(w *World, m *Manager, _ *ProjectileGuard, eye mgl32.Vec3) {
			spawnMob(w, 30, "minecraft:ghast", mgl32.Vec3{20.5, 63.5, 8.5})
			addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 8}), mgl32.Vec3{0, 0, -1})
		}},
		{"fireball_too_far", func(w *World, m *Manager, _ *ProjectileGuard, eye mgl32.Vec3) {
			spawnMob(w, 30, "minecraft:ghast", mgl32.Vec3{0.5, 63.5, 40.5})
			addMoving(m, 2, "minecraft:fireball", eye.Add(mgl32.Vec3{0, 0, 20}), mgl32.Vec3{0, 0, -1})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, m, _, g, eye := swatWorld(t)
			tc.setup(w, m, g, eye)
			out, _ := m.HandleClient(clientInput(eye))
			if p := out.(*packet.PlayerAuthInput); p.Yaw != 90 || p.HeadYaw != 90 || p.Pitch != 10 {
				t.Fatalf("rotation should be the client's own, got yaw=%.1f head=%.1f pitch=%.1f", p.Yaw, p.HeadYaw, p.Pitch)
			}
		})
	}
}
