package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoRespawn_PacketAndDelay(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	m := NewManager(ctx, w, "", []Module{NewAutoRespawn()})
	if err := m.Set("autorespawn", "delay", "5"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("autorespawn", true); err != nil {
		t.Fatal(err)
	}

	// Respawn packet for another entity must be ignored.
	m.HandleServer(&packet.Respawn{
		State:           packet.RespawnStateSearchingForSpawn,
		EntityRuntimeID: 999,
	})
	for range 10 {
		_ = m.Modules()[0].OnTick(ctx, w)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no respawn packets for another entity, got %d", len(ctx.toServer))
	}

	// Respawn packet for us triggers after delay ticks.
	m.HandleServer(&packet.Respawn{
		State:           packet.RespawnStateSearchingForSpawn,
		EntityRuntimeID: w.Self.RuntimeID,
	})
	for range 5 {
		_ = m.Modules()[0].OnTick(ctx, w)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("respawn sent before delay elapsed: %d", len(ctx.toServer))
	}
	_ = m.Modules()[0].OnTick(ctx, w)

	resps := sentTo[*packet.Respawn](ctx.toServer)
	acts := sentTo[*packet.PlayerAction](ctx.toServer)
	if len(resps) != 1 || resps[0].State != packet.RespawnStateClientReadyToSpawn || resps[0].EntityRuntimeID != w.Self.RuntimeID {
		t.Fatalf("unexpected Respawn packets: %+v", resps)
	}
	if len(acts) != 1 || acts[0].ActionType != protocol.PlayerActionRespawn || acts[0].EntityRuntimeID != w.Self.RuntimeID {
		t.Fatalf("unexpected PlayerAction packets: %+v", acts)
	}

	// Extra ticks do not send a second respawn for the same death.
	for range 10 {
		_ = m.Modules()[0].OnTick(ctx, w)
	}
	if len(ctx.toServer) != 2 {
		t.Fatalf("expected exactly 2 packets total, got %d", len(ctx.toServer))
	}

	// Server finishes respawn; a second death should respawn again.
	m.HandleServer(&packet.Respawn{
		State:           packet.RespawnStateReadyToSpawn,
		EntityRuntimeID: w.Self.RuntimeID,
		Position:        mgl32.Vec3{1, 64, 1},
	})
	if acts := sentTo[*packet.PlayerAction](ctx.toServer); len(acts) != 2 || acts[1].ActionType != protocol.PlayerActionRespawn {
		t.Fatalf("the respawn must be confirmed once the server is ready: %+v", acts)
	}
	_ = m.Modules()[0].OnTick(ctx, w)
	m.HandleServer(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, EntityRuntimeID: w.Self.RuntimeID})
	if acts := sentTo[*packet.PlayerAction](ctx.toServer); len(acts) != 2 {
		t.Fatalf("confirmed a respawn it did not ask for: %d actions", len(acts))
	}
	m.HandleServer(&packet.Respawn{
		State:           packet.RespawnStateSearchingForSpawn,
		EntityRuntimeID: w.Self.RuntimeID,
	})
	for range 6 {
		_ = m.Modules()[0].OnTick(ctx, w)
	}
	if len(sentTo[*packet.Respawn](ctx.toServer)) != 2 {
		t.Fatalf("expected respawn on second death, got %d", len(sentTo[*packet.Respawn](ctx.toServer)))
	}
}

func TestAutoRespawn_DeadStateAndDisabled(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewAutoRespawn()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.Set("autorespawn", "delay", "0")

	// Disabled: Respawn packet does not queue respawn.
	m.HandleServer(&packet.Respawn{State: packet.RespawnStateSearchingForSpawn, EntityRuntimeID: w.Self.RuntimeID})
	if mod.pending {
		t.Fatalf("disabled module must not queue respawn")
	}

	// Enable while dead: sends once, then resets when alive again.
	m.HandleServer(&packet.SetHealth{Health: 0})
	_ = m.SetEnabled("autorespawn", true)
	_ = mod.OnTick(ctx, w)
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.Respawn](ctx.toServer)) != 1 {
		t.Fatalf("expected 1 respawn while dead, got %d", len(sentTo[*packet.Respawn](ctx.toServer)))
	}

	// Disable mid-countdown clears pending state.
	m.HandleServer(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, EntityRuntimeID: w.Self.RuntimeID})
	_ = mod.OnTick(ctx, w)
	_ = m.Set("autorespawn", "delay", "5")
	m.HandleServer(&packet.SetHealth{Health: 0})
	_ = mod.OnTick(ctx, w)
	_ = m.SetEnabled("autorespawn", false)
	w.Self.Dead = false
	_ = m.SetEnabled("autorespawn", true)
	for range 10 {
		_ = mod.OnTick(ctx, w)
	}
	if len(sentTo[*packet.Respawn](ctx.toServer)) != 1 {
		t.Fatalf("stale pending respawn fired after disable/re-enable")
	}
}
