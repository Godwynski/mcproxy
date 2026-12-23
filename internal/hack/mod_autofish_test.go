package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func fishSetup(t *testing.T) (*AutoFish, *World, *fakeCtx) {
	t.Helper()
	w := testWorld()
	w.Inventory[0] = item(14, 1) // fishing rod
	w.Self.HeldSlot = 0
	spawnMob(w, 50, "minecraft:fishing_hook", mgl32.Vec3{3, 64, 3})
	m := NewAutoFish()
	m.setEnabled(true)
	return m, w, &fakeCtx{}
}

func bite(rt uint64, ev byte) *packet.ActorEvent {
	return &packet.ActorEvent{EntityRuntimeID: rt, EventType: ev}
}

func useTx(t *testing.T, pk packet.Packet) *protocol.UseItemTransactionData {
	t.Helper()
	tx, ok := pk.(*packet.InventoryTransaction)
	if !ok {
		t.Fatalf("not a transaction: %T", pk)
	}
	d, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
	if !ok || d.ActionType != protocol.UseItemActionClickAir {
		t.Fatalf("bad transaction data %+v", tx.TransactionData)
	}
	return d
}

func TestAutoFishReelsThenRecasts(t *testing.T) {
	m, w, ctx := fishSetup(t)
	out, drop := m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	if drop || out == nil {
		t.Fatalf("event must pass through to client")
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("expected reel, got %d packets", len(ctx.toServer))
	}
	d := useTx(t, ctx.toServer[0])
	if d.HotBarSlot != 0 || d.HeldItem.Stack.NetworkID != 14 {
		t.Fatalf("bad held item data %+v", d)
	}
	for range 14 {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("recast too early")
	}
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 2 {
		t.Fatalf("expected recast after 15 ticks, got %d", len(ctx.toServer))
	}
	useTx(t, ctx.toServer[1])
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 2 {
		t.Fatalf("must not recast twice")
	}
}

func TestAutoFishNoRecast(t *testing.T) {
	m, w, ctx := fishSetup(t)
	m.autoRecast.Value = false
	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	for range 40 {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("expected only reel, got %d", len(ctx.toServer))
	}
}

func TestAutoFishIgnores(t *testing.T) {
	m, w, ctx := fishSetup(t)

	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookBubble))   // not a bite
	m.OnServerPacket(ctx, w, bite(99, packet.ActorEventFishhookHookTime)) // unknown entity
	spawnMob(w, 51, "minecraft:zombie", mgl32.Vec3{1, 64, 1})
	m.OnServerPacket(ctx, w, bite(51, packet.ActorEventFishhookHookTime)) // not a hook
	spawnMob(w, 52, "minecraft:fishing_hook", mgl32.Vec3{200, 64, 0})
	m.OnServerPacket(ctx, w, bite(52, packet.ActorEventFishhookHookTime)) // too far
	m.OnServerPacket(ctx, w, &packet.Text{})
	if len(ctx.toServer) != 0 {
		t.Fatalf("unexpected packets: %d", len(ctx.toServer))
	}

	w.Self.Dead = true
	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	w.Self.Dead = false
	w.Inventory[0] = item(11, 1) // sword
	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	if len(ctx.toServer) != 0 {
		t.Fatalf("must not act while dead or without rod, got %d", len(ctx.toServer))
	}
}

func TestAutoFishCancelsRecastWhenRodSwapped(t *testing.T) {
	m, w, ctx := fishSetup(t)
	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	w.Inventory[0] = item(11, 1)
	for range 30 {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("recast must be cancelled without a rod, got %d", len(ctx.toServer))
	}
	// Back to a rod: a later bite works again.
	w.Inventory[0] = item(14, 1)
	m.OnServerPacket(ctx, w, bite(50, packet.ActorEventFishhookHookTime))
	if len(ctx.toServer) != 2 {
		t.Fatalf("expected reel after cancel")
	}
}

func TestAutoFishLeavesOtherPlayersHooksAlone(t *testing.T) {
	m, w, ctx := fishSetup(t)
	cast := func(rt uint64, owner int64) {
		w.ObserveServer(&packet.AddActor{EntityRuntimeID: rt, EntityUniqueID: int64(rt), EntityType: "minecraft:fishing_hook",
			Position: mgl32.Vec3{3, 64, 3}, EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyOwner: owner}})
	}
	cast(60, -777)
	m.OnServerPacket(ctx, w, bite(60, packet.ActorEventFishhookHookTime))
	if len(ctx.toServer) != 0 {
		t.Fatal("reeled in on a friend's bite")
	}
	cast(61, w.Self.UniqueID)
	m.OnServerPacket(ctx, w, bite(61, packet.ActorEventFishhookHookTime))
	if len(ctx.toServer) != 1 {
		t.Fatalf("own bite: %d packets, want 1", len(ctx.toServer))
	}
}
