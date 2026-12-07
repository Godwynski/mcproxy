package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestFullbrightEnableDisableAndResend(t *testing.T) {
	w := testWorld()
	w.Self.RuntimeID = 42
	w.Self.Tick = 100
	ctx := &fakeCtx{}
	m := NewFullbright()

	assertAdd := func(p *packet.MobEffect) {
		t.Helper()
		if p.EntityRuntimeID != 42 {
			t.Fatalf("EntityRuntimeID = %d, want 42", p.EntityRuntimeID)
		}
		if p.Operation != packet.MobEffectAdd {
			t.Fatalf("Operation = %d, want MobEffectAdd (%d)", p.Operation, packet.MobEffectAdd)
		}
		if p.EffectType != packet.EffectNightVision {
			t.Fatalf("EffectType = %d, want EffectNightVision (%d)", p.EffectType, packet.EffectNightVision)
		}
		if p.Amplifier != 0 {
			t.Fatalf("Amplifier = %d, want 0", p.Amplifier)
		}
		if p.Particles {
			t.Fatalf("Particles = true, want false")
		}
		if p.Duration < 100_000 {
			t.Fatalf("Duration = %d, want very long duration", p.Duration)
		}
	}

	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatalf("OnEnable: %v", err)
	}
	adds := sentTo[*packet.MobEffect](ctx.toClient)
	if len(adds) != 1 {
		t.Fatalf("OnEnable sent %d MobEffect packets, want 1", len(adds))
	}
	assertAdd(adds[0])

	// Unrelated server packet does nothing.
	ctx.toClient = nil
	mp := &packet.MovePlayer{EntityRuntimeID: 99, Position: mgl32.Vec3{1, 2, 3}}
	out, drop := m.OnServerPacket(ctx, w, mp)
	if drop || out != mp {
		t.Fatalf("MovePlayer returned (%v, %v)", out, drop)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("unrelated packet sent %d packets, want 0", len(ctx.toClient))
	}

	// Still dead (searching for spawn): nothing yet.
	_, _ = m.OnServerPacket(ctx, w, &packet.Respawn{State: packet.RespawnStateSearchingForSpawn, EntityRuntimeID: 42})
	_ = m.OnTick(ctx, w)
	if n := len(sentTo[*packet.MobEffect](ctx.toClient)); n != 0 {
		t.Fatalf("re-applied while still dead: %d packets", n)
	}
	// Respawn re-sends Night Vision on the next tick, after the respawn packet reached the client
	// (sending it during OnServerPacket would arrive before the respawn wipes effects).
	respawn := &packet.Respawn{State: packet.RespawnStateReadyToSpawn, EntityRuntimeID: 42}
	out, drop = m.OnServerPacket(ctx, w, respawn)
	if drop || out != respawn {
		t.Fatalf("Respawn returned (%v, %v)", out, drop)
	}
	if n := len(sentTo[*packet.MobEffect](ctx.toClient)); n != 0 {
		t.Fatalf("sent %d effects before the respawn was delivered", n)
	}
	_ = m.OnTick(ctx, w)
	adds = sentTo[*packet.MobEffect](ctx.toClient)
	if len(adds) != 1 {
		t.Fatalf("Respawn sent %d MobEffect packets, want 1", len(adds))
	}
	assertAdd(adds[0])

	// ChangeDimension re-sends Night Vision.
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionNether}
	out, drop = m.OnServerPacket(ctx, w, cd)
	if drop || out != cd {
		t.Fatalf("ChangeDimension returned (%v, %v)", out, drop)
	}
	_ = m.OnTick(ctx, w)
	adds = sentTo[*packet.MobEffect](ctx.toClient)
	if len(adds) != 1 {
		t.Fatalf("ChangeDimension sent %d MobEffect packets, want 1", len(adds))
	}
	assertAdd(adds[0])

	// Milk removes Night Vision: Fullbright puts it back on the next tick, once.
	ctx.toClient = nil
	m.OnServerPacket(ctx, w, &packet.MobEffect{EntityRuntimeID: 42, Operation: packet.MobEffectRemove, EffectType: packet.EffectNightVision})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if adds = sentTo[*packet.MobEffect](ctx.toClient); len(adds) != 1 {
		t.Fatalf("after milk sent %d effects, want 1", len(adds))
	}
	assertAdd(adds[0])

	// OnDisable removes Night Vision.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	rems := sentTo[*packet.MobEffect](ctx.toClient)
	if len(rems) != 1 {
		t.Fatalf("OnDisable sent %d MobEffect packets, want 1", len(rems))
	}
	rem := rems[0]
	if rem.EntityRuntimeID != 42 || rem.Operation != packet.MobEffectRemove || rem.EffectType != packet.EffectNightVision {
		t.Fatalf("OnDisable sent %+v, want remove NightVision for rt=42", rem)
	}
}
