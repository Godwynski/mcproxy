package hack

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func vitalshudDamagedItem(netID int32, damage int32) protocol.ItemInstance {
	it := item(netID, 1)
	it.Stack.NBTData = map[string]any{"Damage": damage}
	return it
}

func TestVitalsHUDLowHealthAndArmourWarningsAndClear(t *testing.T) {
	w := testWorld()
	w.ItemNames[100] = "minecraft:diamond_helmet" // max durability 363
	w.ItemNames[101] = "minecraft:elytra"         // max durability 432
	ctx := &fakeCtx{}
	m := NewVitalsHUD()
	_ = m.OnEnable(ctx, w)

	// Healthy (HP 20, armour healthy) -> nothing sent.
	w.Self.Health = 20
	w.Armour[0] = vitalshudDamagedItem(100, 10) // > 97%
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("healthy state sent %d packets, want 0", len(ctx.toClient))
	}

	// Boundary: HP = 9 (> default 8) -> still no warning.
	w.Self.Health = 9
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("HP=9 sent %d packets, want 0", len(ctx.toClient))
	}

	// Boundary: HP = 8 (<= default 8) -> actionbar + sound sent.
	w.Self.Health = 8
	_ = m.OnTick(ctx, w)
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	sounds := sentTo[*packet.PlaySound](ctx.toClient)
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionSetActionBar || !strings.Contains(titles[0].Text, "LOW HP: 8") {
		t.Fatalf("unexpected low HP titles: %+v", titles)
	}
	if len(sounds) != 1 {
		t.Fatalf("expected 1 warning sound, got %d", len(sounds))
	}

	// Next tick with unchanged state -> throttled (no packet spam).
	ctx.toClient = nil
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected throttled tick, got %d packets", len(ctx.toClient))
	}

	// Armour drops below 20% (helmet remaining 30/363 = 8%, elytra remaining 40/432 = 9%) -> text changes immediately.
	w.Armour[0] = vitalshudDamagedItem(100, 333)
	w.Armour[1] = vitalshudDamagedItem(101, 392)
	_ = m.OnTick(ctx, w)
	titles = sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "helmet 8%") || !strings.Contains(titles[0].Text, "elytra 9%") {
		t.Fatalf("expected combined HP + armour warning, got %+v", titles)
	}
	// Sound is still on cooldown -> no second PlaySound.
	if len(sentTo[*packet.PlaySound](ctx.toClient)) != 0 {
		t.Fatalf("sound should be throttled by cooldown")
	}

	// Recovery (heal + repair armour) -> sends TitleActionClear once.
	ctx.toClient = nil
	w.Self.Health = 20
	w.Armour[0] = vitalshudDamagedItem(100, 0)
	w.Armour[1] = protocol.ItemInstance{}
	_ = m.OnTick(ctx, w)
	titles = sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionClear {
		t.Fatalf("expected TitleActionClear on recovery, got %+v", titles)
	}

	// Subsequent healthy tick sends nothing.
	ctx.toClient = nil
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected no packets after clear, got %d", len(ctx.toClient))
	}
}

func TestVitalsHUDDisableDeathAndSoundOff(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewVitalsHUD()
	_ = m.sound.Set("false")
	_ = m.OnEnable(ctx, w)

	// Trigger warning with sound=false.
	w.Self.Health = 4
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.SetTitle](ctx.toClient)) != 1 {
		t.Fatalf("expected actionbar warning")
	}
	if len(sentTo[*packet.PlaySound](ctx.toClient)) != 0 {
		t.Fatalf("sound=false should not send PlaySound")
	}

	// OnDisable clears active warning.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionClear {
		t.Fatalf("OnDisable should send TitleActionClear, got %+v", titles)
	}

	// Re-enable, trigger, then die -> clears warning.
	ctx.toClient = nil
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	w.Self.Dead = true
	_ = m.OnTick(ctx, w)
	titles = sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionClear {
		t.Fatalf("death should send TitleActionClear, got %+v", titles)
	}
}
