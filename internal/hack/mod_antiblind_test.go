package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAntiBlindDropsOnlyOwnBadEffects(t *testing.T) {
	w := testWorld()
	m := NewAntiBlind()
	ctx := &fakeCtx{}
	for _, e := range []int32{packet.EffectBlindness, packet.EffectDarkness, packet.EffectNausea} {
		for _, op := range []byte{packet.MobEffectAdd, packet.MobEffectModify} {
			if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 1, EffectType: e, Operation: op}); !drop {
				t.Fatalf("effect %d op %d not dropped", e, op)
			}
		}
		if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 1, EffectType: e, Operation: packet.MobEffectRemove}); drop {
			t.Fatalf("remove of %d dropped", e)
		}
		if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 2, EffectType: e, Operation: packet.MobEffectAdd}); drop {
			t.Fatalf("other entity effect %d dropped", e)
		}
	}
	if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 1, EffectType: packet.EffectSpeed, Operation: packet.MobEffectAdd}); drop {
		t.Fatal("speed dropped")
	}
	if _, drop := m.OnServerPacket(ctx, w, &packet.Respawn{}); drop {
		t.Fatal("unrelated packet dropped")
	}
}

func TestAntiBlindSettingsAndEnable(t *testing.T) {
	w := testWorld()
	m := NewAntiBlind()
	ctx := &fakeCtx{}
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	rem := sentTo[*packet.MobEffect](ctx.toClient)
	if len(rem) != 3 {
		t.Fatalf("sent %d removes, want 3", len(rem))
	}
	for _, p := range rem {
		if p.Operation != packet.MobEffectRemove || p.EntityRuntimeID != 1 {
			t.Fatalf("bad remove %+v", p)
		}
	}
	m.nausea.Value = false
	ctx.toClient = nil
	_ = m.OnEnable(ctx, w)
	if n := len(sentTo[*packet.MobEffect](ctx.toClient)); n != 2 {
		t.Fatalf("sent %d removes with nausea off, want 2", n)
	}
	if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 1, EffectType: packet.EffectNausea, Operation: packet.MobEffectAdd}); drop {
		t.Fatal("nausea dropped while setting off")
	}
}
