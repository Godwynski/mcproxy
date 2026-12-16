package hack

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func healthPk(rt uint64, v float32) *packet.UpdateAttributes {
	return &packet.UpdateAttributes{EntityRuntimeID: rt, Attributes: []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: v}}}}
}

func TestAutoLeave(t *testing.T) {
	w := testWorld()
	m := NewAutoLeave()
	ctx := &fakeCtx{}
	_ = m.OnEnable(ctx, w)
	for _, pk := range []packet.Packet{healthPk(1, 20), healthPk(1, 7), healthPk(2, 3), &packet.Respawn{}} {
		if out, drop := m.OnServerPacket(ctx, w, pk); drop || out != pk {
			t.Fatal("packet altered")
		}
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("fired early: %d", len(ctx.toClient))
	}
	m.OnServerPacket(ctx, w, healthPk(1, 6))
	d := sentTo[*packet.Disconnect](ctx.toClient)
	if len(d) != 1 || !strings.Contains(d[0].Message, "health was 6") {
		t.Fatalf("disconnects = %+v", d)
	}
	m.OnServerPacket(ctx, w, healthPk(1, 2))
	if len(ctx.toClient) != 1 {
		t.Fatal("fired twice")
	}
	_ = m.OnEnable(ctx, w) // re-enable re-arms
	m.OnServerPacket(ctx, w, healthPk(1, 8))
	m.OnServerPacket(ctx, w, healthPk(1, 2))
	if len(ctx.toClient) != 2 {
		t.Fatal("did not re-arm")
	}
}

// Rejoining (OnEnable runs on join) with low health must not kick again on the join-time
// reading, or the player is locked out of the world. It warns, then still fires on a further drop.
func TestAutoLeaveJoinAtLowHealthWarnsInsteadOfKicking(t *testing.T) {
	w := testWorld()
	m := NewAutoLeave()
	ctx := &fakeCtx{}
	_ = m.OnEnable(ctx, w)
	m.OnServerPacket(ctx, w, healthPk(1, 2))
	if len(ctx.toClient) != 0 {
		t.Fatalf("kicked on join-time health: %+v", ctx.toClient)
	}
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "health is low (2)") {
		t.Fatalf("warning = %q", ctx.said)
	}
	m.OnServerPacket(ctx, w, healthPk(1, 2)) // same value resent: no kick
	m.OnServerPacket(ctx, w, healthPk(1, 4)) // healing: no kick
	if len(ctx.toClient) != 0 {
		t.Fatal("kicked without a drop")
	}
	m.OnServerPacket(ctx, w, healthPk(1, 3)) // drops again while still low: leave
	d := sentTo[*packet.Disconnect](ctx.toClient)
	if len(d) != 1 || !strings.Contains(d[0].Message, "health was 3") {
		t.Fatalf("disconnects = %+v", d)
	}
}

func TestAutoLeaveNoFireOnDeathOrCustomThreshold(t *testing.T) {
	w := testWorld()
	m := NewAutoLeave()
	ctx := &fakeCtx{}
	m.OnServerPacket(ctx, w, healthPk(1, 0))
	w.Self.Dead = true
	m.OnServerPacket(ctx, w, healthPk(1, 3))
	if len(ctx.toClient) != 0 {
		t.Fatal("fired while dead")
	}
	w.Self.Dead = false
	m.health.Value = 10
	m.OnServerPacket(ctx, w, healthPk(1, 12)) // baseline
	m.OnServerPacket(ctx, w, healthPk(1, 10))
	if len(ctx.toClient) != 1 {
		t.Fatal("did not fire at threshold boundary")
	}
}

func TestAutoLeaveTotemPop(t *testing.T) {
	w := testWorld()
	m := NewAutoLeave()
	ctx := &fakeCtx{}
	_ = m.OnEnable(ctx, w)

	totemSelf := &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID, EventType: packet.ActorEventTalismanActivate}
	totemOther := &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID + 1, EventType: packet.ActorEventTalismanActivate}

	// Disabled by default.
	m.OnServerPacket(ctx, w, totemSelf)
	if len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 {
		t.Fatal("disconnected on totem pop when totem_pop is false")
	}

	m.totemPop.Value = true
	// Other entity's totem pop must not disconnect us.
	m.OnServerPacket(ctx, w, totemOther)
	if len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 {
		t.Fatal("disconnected on another entity's totem pop")
	}

	// Self totem pop disconnects immediately.
	m.OnServerPacket(ctx, w, totemSelf)
	d := sentTo[*packet.Disconnect](ctx.toClient)
	if len(d) != 1 || !strings.Contains(d[0].Message, "totem popped") {
		t.Fatalf("disconnects = %+v, want totem popped", d)
	}
}
