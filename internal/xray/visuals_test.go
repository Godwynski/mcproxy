package xray

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestVisualsLocalDaylight(t *testing.T) {
	v := NewVisuals()

	// Seed initial world time from StartGame.
	sg := &packet.StartGame{Time: 18500, EntityRuntimeID: 42}
	out, drop := v.FilterServerPacket(sg)
	if drop || out != sg {
		t.Fatalf("StartGame should pass through untouched: out=%v drop=%v", out, drop)
	}

	// Enable daylight -> emits noon (6000).
	pks := v.SetDaylight(true)
	if !v.Daylight() {
		t.Fatal("Daylight() should be true")
	}
	if len(pks) != 1 {
		t.Fatalf("len(SetDaylight(true)) = %d, want 1", len(pks))
	}
	if st, ok := pks[0].(*packet.SetTime); !ok || st.Time != DaylightNoonTime {
		t.Fatalf("emitted packet = %#v, want SetTime{Time:%d}", pks[0], DaylightNoonTime)
	}

	// Idempotent enable emits nothing.
	if dup := v.SetDaylight(true); len(dup) != 0 {
		t.Fatalf("redundant SetDaylight(true) emitted %d packets", len(dup))
	}

	// Upstream SetTime packets are suppressed while enabled, but latest value is recorded.
	if out, drop := v.FilterServerPacket(&packet.SetTime{Time: 19000}); !drop || out != nil {
		t.Fatalf("expected SetTime to be dropped while daylight enabled: out=%v drop=%v", out, drop)
	}
	if out, drop := v.FilterServerPacket(&packet.SetTime{Time: 22450}); !drop || out != nil {
		t.Fatalf("expected second SetTime to be dropped while daylight enabled: out=%v drop=%v", out, drop)
	}

	// Disable restores the NEWEST upstream time (22450), not the stale StartGame time.
	restore := v.SetDaylight(false)
	if v.Daylight() {
		t.Fatal("Daylight() should be false")
	}
	if len(restore) != 1 {
		t.Fatalf("len(SetDaylight(false)) = %d, want 1", len(restore))
	}
	if st, ok := restore[0].(*packet.SetTime); !ok || st.Time != 22450 {
		t.Fatalf("restored packet = %#v, want SetTime{Time:22450}", restore[0])
	}

	// Once disabled, upstream SetTime passes through normally.
	live := &packet.SetTime{Time: 23000}
	out, drop = v.FilterServerPacket(live)
	if drop || out != live {
		t.Fatalf("SetTime should pass through when daylight disabled: out=%v drop=%v", out, drop)
	}

	// Enabling and disabling without any recorded upstream time emits no restore packet.
	fresh := NewVisuals()
	if got := fresh.SetDaylight(true); len(got) != 1 {
		t.Fatalf("fresh enable = %d packets, want 1", len(got))
	}
	if got := fresh.SetDaylight(false); len(got) != 0 {
		t.Fatalf("fresh disable without upstream time = %d packets, want 0", len(got))
	}
}

func TestVisualsClearWeather(t *testing.T) {
	v := NewVisuals()

	// Seed StartGame with active rain, no thunder.
	v.FilterServerPacket(&packet.StartGame{RainLevel: 1.0, LightningLevel: 0})

	// Enable clear weather -> emits StopRaining + StopThunderstorm.
	pks := v.SetClearWeather(true)
	if !v.ClearWeather() {
		t.Fatal("ClearWeather() should be true")
	}
	if len(pks) != 2 {
		t.Fatalf("len(SetClearWeather(true)) = %d, want 2", len(pks))
	}
	if ev0 := pks[0].(*packet.LevelEvent); ev0.EventType != packet.LevelEventStopRaining {
		t.Fatalf("pks[0].EventType = %d, want StopRaining", ev0.EventType)
	}
	if ev1 := pks[1].(*packet.LevelEvent); ev1.EventType != packet.LevelEventStopThunderstorm {
		t.Fatalf("pks[1].EventType = %d, want StopThunderstorm", ev1.EventType)
	}

	// Unrelated LevelEvent (e.g. sound/particle) MUST pass through while clear weather is enabled.
	unrelated := &packet.LevelEvent{EventType: packet.LevelEventSoundOpenDoor, EventData: 123}
	if out, drop := v.FilterServerPacket(unrelated); drop || out != unrelated {
		t.Fatalf("unrelated LevelEvent should pass through: out=%v drop=%v", out, drop)
	}

	// Upstream weather updates are suppressed and tracked while enabled.
	if _, drop := v.FilterServerPacket(&packet.LevelEvent{
		EventType: packet.LevelEventStartThunderstorm,
		EventData: 55000,
	}); !drop {
		t.Fatal("StartThunderstorm should be dropped while ClearWeather enabled")
	}
	if _, drop := v.FilterServerPacket(&packet.LevelEvent{
		EventType: packet.LevelEventStartRaining,
		EventData: 48000,
	}); !drop {
		t.Fatal("StartRaining should be dropped while ClearWeather enabled")
	}

	// Disable restores BOTH active rain and thunder with their newest EventData.
	restore := v.SetClearWeather(false)
	if len(restore) != 2 {
		t.Fatalf("len(restore) = %d, want 2 (rain + thunder)", len(restore))
	}
	r0 := restore[0].(*packet.LevelEvent)
	r1 := restore[1].(*packet.LevelEvent)
	if r0.EventType != packet.LevelEventStartRaining || r0.EventData != 48000 {
		t.Fatalf("restore[0] = %+v, want StartRaining/48000", r0)
	}
	if r1.EventType != packet.LevelEventStartThunderstorm || r1.EventData != 55000 {
		t.Fatalf("restore[1] = %+v, want StartThunderstorm/55000", r1)
	}

	// Re-enable, then upstream stops rain and thunder while overridden -> disable emits nothing (world is clear!).
	_ = v.SetClearWeather(true)
	if _, drop := v.FilterServerPacket(&packet.LevelEvent{EventType: packet.LevelEventStopRaining}); !drop {
		t.Fatal("StopRaining should be dropped while ClearWeather enabled")
	}
	if _, drop := v.FilterServerPacket(&packet.LevelEvent{EventType: packet.LevelEventStopThunderstorm}); !drop {
		t.Fatal("StopThunderstorm should be dropped while ClearWeather enabled")
	}
	if restoreClear := v.SetClearWeather(false); len(restoreClear) != 0 {
		t.Fatalf("expected 0 restore packets when upstream storm already ended, got %d", len(restoreClear))
	}
}

func TestVisualsNightVisionStandaloneAndGenuineCoexistence(t *testing.T) {
	const playerID uint64 = 77
	const otherMobID uint64 = 999

	t.Run("standalone enable and disable without genuine effect", func(t *testing.T) {
		v := NewVisuals()
		pks := v.SetNightVision(true, playerID)
		if !v.NightVision() {
			t.Fatal("NightVision() should be true")
		}
		if len(pks) != 1 {
			t.Fatalf("len(enable) = %d, want 1", len(pks))
		}
		me := pks[0].(*packet.MobEffect)
		if me.EntityRuntimeID != playerID || me.Operation != packet.MobEffectAdd ||
			me.EffectType != packet.EffectNightVision || me.Particles != false {
			t.Fatalf("unexpected synthetic MobEffect: %+v", me)
		}

		// Unrelated effects and other entities always pass through untouched.
		poison := &packet.MobEffect{EntityRuntimeID: playerID, Operation: packet.MobEffectAdd, EffectType: packet.EffectPoison, Duration: 200}
		if out, drop := v.FilterServerPacket(poison); drop || out != poison {
			t.Fatal("unrelated player effect should pass through")
		}
		otherNV := &packet.MobEffect{EntityRuntimeID: otherMobID, Operation: packet.MobEffectAdd, EffectType: packet.EffectNightVision, Duration: 600}
		if out, drop := v.FilterServerPacket(otherNV); drop || out != otherNV {
			t.Fatal("other entity NightVision should pass through")
		}
		if v.HasGenuineNightVision() {
			t.Fatal("other entity NightVision must not mark local player as having genuine NV")
		}

		// Disable removes Night Vision cleanly.
		off := v.SetNightVision(false, playerID)
		if len(off) != 1 {
			t.Fatalf("len(disable) = %d, want 1", len(off))
		}
		rem := off[0].(*packet.MobEffect)
		if rem.EntityRuntimeID != playerID || rem.Operation != packet.MobEffectRemove || rem.EffectType != packet.EffectNightVision {
			t.Fatalf("unexpected remove MobEffect: %+v", rem)
		}
	})

	t.Run("genuine night vision arrives while override is active then override disabled", func(t *testing.T) {
		v := NewVisuals()
		v.FilterServerPacket(&packet.StartGame{EntityRuntimeID: playerID})
		_ = v.SetNightVision(true, playerID)

		// Player drinks a real Night Vision potion -> server sends Add, then Modify.
		genuineAdd := &packet.MobEffect{
			EntityRuntimeID: playerID,
			Operation:       packet.MobEffectAdd,
			EffectType:      packet.EffectNightVision,
			Amplifier:       0,
			Particles:       true,
			Duration:        3600,
			Tick:            100,
		}
		out, drop := v.FilterServerPacket(genuineAdd)
		if drop || out != genuineAdd {
			t.Fatal("genuine NightVision Add must pass through intact")
		}
		if !v.HasGenuineNightVision() {
			t.Fatal("expected HasGenuineNightVision() == true")
		}

		genuineMod := &packet.MobEffect{
			EntityRuntimeID: playerID,
			Operation:       packet.MobEffectModify,
			EffectType:      packet.EffectNightVision,
			Amplifier:       0,
			Particles:       true,
			Duration:        9600,
			Tick:            200,
		}
		out, drop = v.FilterServerPacket(genuineMod)
		if drop || out != genuineMod {
			t.Fatal("genuine NightVision Modify must pass through intact")
		}

		// Disabling client-only Night Vision MUST NOT send MobEffectRemove; it restores the genuine effect.
		off := v.SetNightVision(false, playerID)
		if len(off) != 1 {
			t.Fatalf("len(disable with genuine NV) = %d, want 1 restore packet", len(off))
		}
		restored := off[0].(*packet.MobEffect)
		if restored.Operation == packet.MobEffectRemove {
			t.Fatal("disable must NOT remove genuine upstream Night Vision")
		}
		if restored.EffectType != packet.EffectNightVision || restored.Duration != 9600 || !restored.Particles {
			t.Fatalf("restored genuine effect = %+v, want Duration=9600 Particles=true", restored)
		}
	})

	t.Run("override enabled while genuine NV already active then genuine expires", func(t *testing.T) {
		v := NewVisuals()
		v.FilterServerPacket(&packet.StartGame{EntityRuntimeID: playerID})

		// Genuine NV active before user enables toggle.
		genuine := &packet.MobEffect{
			EntityRuntimeID: playerID,
			Operation:       packet.MobEffectAdd,
			EffectType:      packet.EffectNightVision,
			Particles:       true,
			Duration:        1200,
		}
		v.FilterServerPacket(genuine)

		// Enabling toggle while genuine NV is active does NOT clobber genuine effect.
		if pks := v.SetNightVision(true, playerID); len(pks) != 0 {
			t.Fatalf("expected 0 packets when enabling NV while genuine NV is active, got %d", len(pks))
		}

		// Genuine potion expires -> server sends Remove; since override is ON, proxy re-applies synthetic NV!
		out, drop := v.FilterServerPacket(&packet.MobEffect{
			EntityRuntimeID: playerID,
			Operation:       packet.MobEffectRemove,
			EffectType:      packet.EffectNightVision,
		})
		if drop || out == nil {
			t.Fatal("expected synthetic NightVision Add replacement when genuine NV expires while override active")
		}
		me := out.(*packet.MobEffect)
		if me.Operation != packet.MobEffectAdd || me.EffectType != packet.EffectNightVision || me.Particles != false {
			t.Fatalf("unexpected replacement packet when genuine NV expired: %+v", me)
		}
		if v.HasGenuineNightVision() {
			t.Fatal("HasGenuineNightVision() should be false after upstream Remove")
		}

		// Now disabling override MUST emit MobEffectRemove since no genuine NV remains.
		off := v.SetNightVision(false, playerID)
		if len(off) != 1 || off[0].(*packet.MobEffect).Operation != packet.MobEffectRemove {
			t.Fatalf("expected MobEffectRemove on disable after genuine expired, got %#v", off)
		}
	})
}

func TestVisualsResetAll(t *testing.T) {
	const playerID uint64 = 55
	v := NewVisuals()

	// No-op when nothing active.
	if got := v.ResetAll(playerID); len(got) != 0 {
		t.Fatalf("ResetAll on clean Visuals emitted %d packets", len(got))
	}

	v.FilterServerPacket(&packet.StartGame{Time: 1000, RainLevel: 0.5, EntityRuntimeID: playerID})
	_ = v.SetDaylight(true)
	_ = v.SetClearWeather(true)
	_ = v.SetNightVision(true, playerID)

	// Upstream updates arrive while all three overrides are active.
	v.FilterServerPacket(&packet.SetTime{Time: 15000})
	v.FilterServerPacket(&packet.LevelEvent{EventType: packet.LevelEventStartRaining, EventData: 60000})
	v.FilterServerPacket(&packet.LevelEvent{EventType: packet.LevelEventStartThunderstorm, EventData: 40000})

	pks := v.ResetAll(playerID)
	if v.Daylight() || v.ClearWeather() || v.NightVision() {
		t.Fatal("ResetAll did not clear all override flags")
	}
	// Expect: SetTime(15000), StartRaining(60000), StartThunderstorm(40000), MobEffectRemove(NightVision).
	if len(pks) != 4 {
		t.Fatalf("len(ResetAll) = %d, want 4: %#v", len(pks), pks)
	}
	if st := pks[0].(*packet.SetTime); st.Time != 15000 {
		t.Fatalf("pks[0] = %+v, want SetTime(15000)", st)
	}
	if ev1 := pks[1].(*packet.LevelEvent); ev1.EventType != packet.LevelEventStartRaining || ev1.EventData != 60000 {
		t.Fatalf("pks[1] = %+v, want StartRaining(60000)", ev1)
	}
	if ev2 := pks[2].(*packet.LevelEvent); ev2.EventType != packet.LevelEventStartThunderstorm || ev2.EventData != 40000 {
		t.Fatalf("pks[2] = %+v, want StartThunderstorm(40000)", ev2)
	}
	if me := pks[3].(*packet.MobEffect); me.Operation != packet.MobEffectRemove || me.EffectType != packet.EffectNightVision || me.EntityRuntimeID != playerID {
		t.Fatalf("pks[3] = %+v, want MobEffectRemove(NightVision, 55)", me)
	}

	// Second ResetAll is a no-op.
	if got := v.ResetAll(playerID); len(got) != 0 {
		t.Fatalf("second ResetAll emitted %d packets", len(got))
	}

	// ResetAll with active genuine Night Vision restores genuine effect instead of removing it.
	v.FilterServerPacket(&packet.MobEffect{
		EntityRuntimeID: playerID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectNightVision,
		Particles:       true,
		Duration:        4800,
	})
	_ = v.SetNightVision(true, playerID)
	resetWithGenuine := v.ResetAll(playerID)
	if len(resetWithGenuine) != 1 {
		t.Fatalf("len(ResetAll with genuine NV) = %d, want 1", len(resetWithGenuine))
	}
	me := resetWithGenuine[0].(*packet.MobEffect)
	if me.Operation != packet.MobEffectAdd || me.Duration != 4800 || !me.Particles {
		t.Fatalf("ResetAll must restore genuine NV, got %+v", me)
	}

	// Unrelated packets always pass through untouched.
	chat := &packet.Text{Message: "hello"}
	if out, drop := v.FilterServerPacket(chat); drop || out != chat {
		t.Fatalf("unrelated packet altered: out=%v drop=%v", out, drop)
	}
}
