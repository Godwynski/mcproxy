package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func lastHaste(t *testing.T, ctx *fakeCtx) *packet.MobEffect {
	t.Helper()
	fx := sentTo[*packet.MobEffect](ctx.toClient)
	if len(fx) == 0 {
		t.Fatal("no MobEffect sent")
	}
	p := fx[len(fx)-1]
	if p.EffectType != packet.EffectHaste || p.EntityRuntimeID != 1 {
		t.Fatalf("effect = %+v, want Haste on self", p)
	}
	return p
}

func TestFastMineAppliesHasteAndSliderChangesIt(t *testing.T) {
	w, ctx, m := testWorld(), &fakeCtx{}, NewFastMine()
	m.level.Value = 3
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if p := lastHaste(t, ctx); p.Operation != packet.MobEffectAdd || p.Amplifier != 2 || p.Duration < 100_000 {
		t.Fatalf("enable sent %+v, want Haste III (amplifier 2), long duration", p)
	}

	// Unchanged slider: nothing resent.
	ctx.toClient = nil
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("tick without change sent %d packets", len(ctx.toClient))
	}
	// Slider moved to 7: next tick resends with amplifier 6.
	if err := m.level.Set("7"); err != nil {
		t.Fatal(err)
	}
	_ = m.OnTick(ctx, w)
	if p := lastHaste(t, ctx); p.Amplifier != 6 {
		t.Fatalf("after slider change amplifier = %d, want 6", p.Amplifier)
	}
	// Out-of-range level is clamped to the slider max.
	if err := m.level.Set("50"); err != nil || m.level.Value != 10 {
		t.Fatalf("level 50 -> %d (err %v), want clamped to 10", m.level.Value, err)
	}

	// Respawn reapplies on the next tick, after the respawn has reached the client.
	ctx.toClient = nil
	m.OnServerPacket(ctx, w, &packet.Respawn{State: packet.RespawnStateReadyToSpawn})
	if len(ctx.toClient) != 0 {
		t.Fatal("re-applied Haste before the respawn was delivered")
	}
	_ = m.OnTick(ctx, w)
	if p := lastHaste(t, ctx); p.Amplifier != 9 {
		t.Fatalf("after respawn amplifier = %d, want 9", p.Amplifier)
	}

	// Disable removes it when the server never gave Haste.
	ctx.toClient = nil
	_ = m.OnDisable(ctx, w)
	if p := lastHaste(t, ctx); p.Operation != packet.MobEffectRemove {
		t.Fatalf("disable sent %+v, want remove", p)
	}
}

func TestFastMineKeepsRealServerHaste(t *testing.T) {
	w, ctx, m := testWorld(), &fakeCtx{}, NewFastMine()
	m.level.Value = 5
	_ = m.OnEnable(ctx, w)

	// Weaker real Haste (beacon Haste I) is replaced by ours but remembered.
	beacon := &packet.MobEffect{EntityRuntimeID: 1, Operation: packet.MobEffectAdd, EffectType: packet.EffectHaste, Amplifier: 0, Duration: 260}
	out, drop := m.OnServerPacket(ctx, w, beacon)
	if drop || out.(*packet.MobEffect).Amplifier != 4 {
		t.Fatalf("weaker server haste: out=%+v drop=%v, want ours (amplifier 4)", out, drop)
	}
	// Server removing its Haste must not strip ours.
	if _, drop := m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 1, Operation: packet.MobEffectRemove, EffectType: packet.EffectHaste}); !drop {
		t.Fatal("server Haste removal reached the client while Fast Mine is on")
	}

	// Stronger real Haste passes through, and disable restores it instead of removing.
	strong := &packet.MobEffect{EntityRuntimeID: 1, Operation: packet.MobEffectAdd, EffectType: packet.EffectHaste, Amplifier: 9, Duration: 600}
	if out, drop := m.OnServerPacket(ctx, w, strong); drop || out != strong {
		t.Fatalf("stronger server haste was changed: %+v", out)
	}
	ctx.toClient = nil
	_ = m.OnDisable(ctx, w)
	if p := lastHaste(t, ctx); p.Operation != packet.MobEffectAdd || p.Amplifier != 9 || p.Duration != 600 {
		t.Fatalf("disable sent %+v, want the server's Haste back", p)
	}

	// Other players' effects and other effect types are untouched.
	other := &packet.MobEffect{EntityRuntimeID: 99, Operation: packet.MobEffectRemove, EffectType: packet.EffectHaste}
	if out, drop := m.OnServerPacket(ctx, w, other); drop || out != other {
		t.Fatal("touched another entity's effect")
	}
	speed := &packet.MobEffect{EntityRuntimeID: 1, Operation: packet.MobEffectRemove, EffectType: packet.EffectSpeed}
	if out, drop := m.OnServerPacket(ctx, w, speed); drop || out != speed {
		t.Fatal("touched a non-Haste effect")
	}
}
