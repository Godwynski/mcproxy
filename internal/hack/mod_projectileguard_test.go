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
			if err := guard.OnTick(ctx, w); err != nil {
				t.Fatal(err)
			}
			if len(ctx.toServer) != 0 {
				t.Fatalf("guard attacked when %s: %v", tc.name, ctx.toServer)
			}
		})
	}
}
