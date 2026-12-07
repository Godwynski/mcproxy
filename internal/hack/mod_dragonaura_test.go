package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func dragonTick(t *testing.T, m *DragonAura, w *World) []uint64 {
	t.Helper()
	ctx := &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	var ids []uint64
	for _, tx := range sentTo[*packet.InventoryTransaction](ctx.toServer) {
		ids = append(ids, tx.TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID)
	}
	return ids
}

func newTestDragonAura() *DragonAura {
	m := NewDragonAura()
	m.setEnabled(true)
	_ = m.cps.Set("20")
	return m
}

func TestDragonAuraHitsOnlyDragon(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 2, "minecraft:zombie", mgl32.Vec3{0, 64, 1})
	spawnMob(w, 3, "minecraft:enderman", mgl32.Vec3{1, 64, 0})
	spawnMob(w, 4, "minecraft:ender_crystal", mgl32.Vec3{0, 64, -1})
	m := newTestDragonAura()
	if got := dragonTick(t, m, w); len(got) != 0 {
		t.Fatalf("attacked non-dragons: %v", got)
	}
	// Center is 8 blocks away, but its wide body is within the default 5.
	spawnMob(w, 5, "minecraft:ender_dragon", mgl32.Vec3{0, 64, 8})
	if got := dragonTick(t, m, w); len(got) != 1 || got[0] != 5 {
		t.Fatalf("expected only dragon 5, got %v", got)
	}
}

func TestDragonAuraSkipsFarAndDeadDragon(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnMob(w, 5, "minecraft:ender_dragon", mgl32.Vec3{0, 64, 9.5})
	m := newTestDragonAura()
	if got := dragonTick(t, m, w); len(got) != 0 {
		t.Fatalf("hit out-of-range dragon: %v", got)
	}
	w.Entities[5].Pos = mgl32.Vec3{0, 64, 5}
	m.OnServerPacket(&fakeCtx{}, w, &packet.UpdateAttributes{EntityRuntimeID: 5, Attributes: []protocol.Attribute{
		{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 0}},
	}})
	if got := dragonTick(t, m, w); len(got) != 0 {
		t.Fatalf("hit dead dragon: %v", got)
	}
}
