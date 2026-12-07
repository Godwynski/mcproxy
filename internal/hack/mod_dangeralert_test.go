package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDangerAlertCreeperWardenAndHysteresis(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDangerAlert()
	_ = m.OnEnable(ctx, w)

	// Zombie within range is ignored.
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{5, 64, 0})
	// Creeper out of range (default radius 12).
	spawnMob(w, 11, "minecraft:creeper", mgl32.Vec3{20, 64, 0})
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("out-of-range creeper + zombie sent %d packets, want 0", len(ctx.toClient))
	}

	// Creeper enters range (8 blocks).
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 11, Position: mgl32.Vec3{8, 64, 0}})
	_ = m.OnTick(ctx, w)
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	sounds := sentTo[*packet.PlaySound](ctx.toClient)
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionSetActionBar {
		t.Fatalf("got titles %#v, want 1 actionbar", titles)
	}
	if !strings.Contains(titles[0].Text, "Creeper") {
		t.Fatalf("actionbar %q missing Creeper", titles[0].Text)
	}
	if len(sounds) != 1 || sounds[0].SoundName == "" {
		t.Fatalf("got sounds %#v, want 1 PlaySound", sounds)
	}

	// Next tick still in range -> no spam.
	ctx.toClient = nil
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("still-in-range creeper spammed %d packets", len(ctx.toClient))
	}

	// Leaves radius (13 blocks) but still within radius+2 (14 blocks) -> does not reset.
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 11, Position: mgl32.Vec3{13, 64, 0}})
	_ = m.OnTick(ctx, w)
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 11, Position: mgl32.Vec3{8, 64, 0}})
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("hysteresis failed: re-alerted before leaving radius+2")
	}

	// Leaves radius+2 (16 blocks), then re-enters -> alerts again.
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 11, Position: mgl32.Vec3{16, 64, 0}})
	_ = m.OnTick(ctx, w)
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 11, Position: mgl32.Vec3{6, 64, 0}})
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.SetTitle](ctx.toClient)) != 1 {
		t.Fatalf("expected re-alert after leaving radius+2")
	}

	// Warden triggers alert too; with sound off, no PlaySound is sent.
	ctx.toClient = nil
	m.sound.Value = false
	spawnMob(w, 12, "minecraft:warden", mgl32.Vec3{0, 64, 10})
	_ = m.OnTick(ctx, w)
	titles = sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "Warden") {
		t.Fatalf("warden actionbar = %#v", titles)
	}
	if len(sentTo[*packet.PlaySound](ctx.toClient)) != 0 {
		t.Fatalf("sound=false still sent PlaySound")
	}
}

func TestDangerAlertPlayersAndDimensionChange(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDangerAlert()
	_ = m.OnEnable(ctx, w)

	spawnPlayer(w, 20, "Alex", mgl32.Vec3{5, 64 + EyeHeight, 0})
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("players=false alerted on player")
	}

	m.players.Value = true
	_ = m.OnTick(ctx, w)
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "Alex") {
		t.Fatalf("players=true actionbar = %#v", titles)
	}

	// ChangeDimension clears alerted map.
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionNether, Position: mgl32.Vec3{0, 64 + EyeHeight, 0}}
	w.ObserveServer(cd)
	out, drop := m.OnServerPacket(ctx, w, cd)
	if drop || out != cd {
		t.Fatalf("ChangeDimension returned (%v, %v)", out, drop)
	}
	spawnPlayer(w, 20, "Alex", mgl32.Vec3{5, 64 + EyeHeight, 0})
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.SetTitle](ctx.toClient)) != 1 {
		t.Fatalf("expected alert after ChangeDimension")
	}
}

func TestDangerAlertDisabledSendsNothing(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDangerAlert()
	mgr := NewManager(ctx, w, "", []Module{m})
	if m.Enabled() {
		t.Fatalf("expected module disabled by default")
	}
	mgr.HandleServer(&packet.AddActor{EntityRuntimeID: 10, EntityUniqueID: 10, EntityType: "minecraft:creeper", Position: mgl32.Vec3{3, 64, 0}})
	mgr.HandleServer(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if len(ctx.toClient) != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("disabled dangeralert sent packets: client=%d server=%d", len(ctx.toClient), len(ctx.toServer))
	}
}
