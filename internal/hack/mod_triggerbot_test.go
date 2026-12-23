package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestTriggerBotCrosshairHitAndMiss(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{}
	defer func() { Friends = oldFriends }()

	w := testWorld()
	// Looking along +Z (yaw=0, pitch=0) from eye pos (0, 65.62, 0).
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 3})

	m := NewTriggerBot()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected 1 attack on crosshair mob, got %d", len(txs))
	}
	if txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID != 2 {
		t.Fatalf("expected target rt 2")
	}
	if len(sentTo[*packet.Animate](ctx.toServer)) != 1 {
		t.Fatalf("expected swing Animate packet")
	}

	// Look away (yaw=90 -> -X).
	w.Self.Yaw = 90
	ctx = &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected miss when looking away, got %d packets", len(ctx.toServer))
	}
}

func TestTriggerBotPlayerEyeHeightAndClosestTarget(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{}
	defer func() { Friends = oldFriends }()

	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	// Player at eye height 65.62 -> hitbox Y in [64.0, 65.8]. Look slightly down at chest (Y=65.0).
	yaw, pitch := w.LookAt(mgl32.Vec3{0, 65.0, 2.5})
	w.Self.Yaw, w.Self.Pitch = yaw, pitch
	spawnPlayer(w, 2, "Closer", mgl32.Vec3{0, 65.62, 2.5})
	spawnPlayer(w, 3, "Farther", mgl32.Vec3{0, 65.62, 3.4})

	m := NewTriggerBot()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected 1 attack, got %d", len(txs))
	}
	if got := txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID; got != 2 {
		t.Fatalf("expected closer player (rt 2), got %d", got)
	}
}

func TestTriggerBotRangeFriendsDeadNonLivingAndGuards(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{"buddy": true}
	defer func() { Friends = oldFriends }()

	w := testWorld()
	m := NewTriggerBot()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	_ = m.rng.Set("3.5")

	// Guard: Tick == 0.
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2})
	ctx := &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no attack before PlayerAuthInput")
	}

	// Guard: Dead.
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 2))
	w.Self.Dead = true
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no attack when dead")
	}

	// Reset alive, replace with friend, non-living, dead mob, out-of-range mob.
	w.Self.Dead = false
	w.Entities = map[uint64]*Entity{}
	spawnPlayer(w, 3, "Buddy", mgl32.Vec3{0, 65.62, 2.0})
	spawnMob(w, 4, "minecraft:arrow", mgl32.Vec3{0, 64, 2.2})
	spawnMob(w, 5, "minecraft:zombie", mgl32.Vec3{0, 64, 2.4})
	w.Entities[5].Health = -1
	spawnMob(w, 6, "minecraft:zombie", mgl32.Vec3{0, 64, 4.5}) // front face at 4.2 > 3.5

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected all non-valid targets skipped, got %d attacks", len(ctx.toServer))
	}
}

func TestTriggerBotCPS(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 2})

	m := NewTriggerBot()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	for range 20 {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sentTo[*packet.InventoryTransaction](ctx.toServer)); got != 8 {
		t.Fatalf("default cps=8: got %d attacks in 20 ticks, want 8", got)
	}
}

func TestReachUsesTheSizeTheServerSent(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1)) // looking along +Z
	ghast := func(rt uint64, x, scale float32) *Entity {
		w.ObserveServer(&packet.AddActor{EntityRuntimeID: rt, EntityUniqueID: int64(rt), EntityType: "minecraft:ghast", Position: mgl32.Vec3{x, 64, 5},
			EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyWidth: float32(4), protocol.EntityDataKeyHeight: float32(4), protocol.EntityDataKeyScale: scale}})
		return w.Entities[rt]
	}
	wide := ghast(2, 1.5, 1)
	if d := w.DistanceToBox(wide); d != 3 {
		t.Errorf("distance to a 4 wide mob 5 away = %v, want 3", d)
	}
	if d := w.DistanceToBox(ghast(3, 0, 0.5)); d != 4 {
		t.Errorf("distance to the same mob at half size = %v, want 4", d)
	}
	delete(w.Entities, 3)

	m := NewTriggerBot()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
		t.Error("TriggerBot missed the side of a wide mob under the crosshair")
	}
}
