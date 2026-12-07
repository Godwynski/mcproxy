package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func freecamBaseLayer(t *testing.T, pk *packet.UpdateAbilities) protocol.AbilityLayer {
	t.Helper()
	for _, l := range pk.AbilityData.Layers {
		if l.Type == protocol.AbilityLayerTypeBase {
			return l
		}
	}
	t.Fatalf("no base ability layer in %+v", pk.AbilityData)
	return protocol.AbilityLayer{}
}

func TestFreecamFreezesServerPositionAndRestores(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewFreecam()
	start := mgl32.Vec3{0, 64 + EyeHeight, 0}
	w.ObserveClient(authInput(start, 5))
	w.Self.Yaw, w.Self.Pitch = 90, 10
	w.ObserveServer(&packet.SetPlayerGameType{GameType: packet.GameTypeSurvival})

	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	gm := sentTo[*packet.SetPlayerGameType](ctx.toClient)
	if len(gm) != 1 || gm[0].GameType != packet.GameTypeSpectator {
		t.Fatalf("enable should switch the client to spectator, got %+v", gm)
	}
	ab := sentTo[*packet.UpdateAbilities](ctx.toClient)
	if len(ab) != 1 {
		t.Fatalf("enable sent %d ability packets", len(ab))
	}
	want := uint32(protocol.AbilityMayFly | protocol.AbilityFlying | protocol.AbilityNoClip)
	if l := freecamBaseLayer(t, ab[0]); l.Values&want != want || l.Abilities&want != want || l.FlySpeed != 0.1 {
		t.Fatalf("enable abilities = %+v, want fly + no-clip at speed 0.1", l)
	}

	// The camera moves and the client tries to jump, sneak and click a block: the server
	// only ever sees a still player at the start position, with the client's tick.
	moved := mgl32.Vec3{20, 80, -15}
	in := authInput(moved, 6, packet.InputFlagJumping, packet.InputFlagSneaking)
	in.Delta = mgl32.Vec3{1, 1, 1}
	in.MoveVector = mgl32.Vec2{0, 1}
	in.Yaw, in.Pitch = -45, 30
	in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock})
	in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak}})
	w.ObserveClient(in) // the manager observes before modules run
	out, drop := m.OnClientPacket(ctx, w, in)
	if drop {
		t.Fatal("auth input must still reach the server")
	}
	fwd := out.(*packet.PlayerAuthInput)
	if fwd.Position != start || fwd.Delta != (mgl32.Vec3{}) || fwd.MoveVector != (mgl32.Vec2{}) || fwd.Tick != 6 {
		t.Fatalf("forwarded input = pos %v delta %v move %v tick %d", fwd.Position, fwd.Delta, fwd.MoveVector, fwd.Tick)
	}
	if fwd.Yaw != 90 || fwd.Pitch != 10 {
		t.Fatalf("forwarded rotation = %v/%v, want frozen 90/10", fwd.Yaw, fwd.Pitch)
	}
	if fwd.InputData.Load(packet.InputFlagJumping) || fwd.InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("movement flags leaked to the server")
	}
	if _, ok := fwd.ItemInteractionData.Value(); ok {
		t.Fatal("item interaction leaked to the server")
	}
	if _, ok := fwd.BlockActions.Value(); ok {
		t.Fatal("block breaking leaked to the server")
	}
	if in.Position != moved {
		t.Fatal("the client's own packet must not be mutated")
	}
	if w.Self.Pos != start {
		t.Fatalf("world position = %v, want the real body at %v", w.Self.Pos, start)
	}

	// Clicks and legacy movement from the camera are dropped; inventory moves pass.
	for _, pk := range []packet.Packet{
		&packet.MovePlayer{Position: moved},
		&packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{}},
		&packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{}},
		&packet.PlayerAction{ActionType: protocol.PlayerActionStartBreak},
	} {
		if _, drop := m.OnClientPacket(ctx, w, pk); !drop {
			t.Fatalf("%T should be dropped while in freecam", pk)
		}
	}
	if _, drop := m.OnClientPacket(ctx, w, &packet.InventoryTransaction{TransactionData: &protocol.NormalTransactionData{}}); drop {
		t.Fatal("normal inventory transactions must pass")
	}

	// Server packets that would break the camera are held back; a server teleport moves
	// the body (and the return point) without moving the camera.
	if _, drop := m.OnServerPacket(ctx, w, &packet.SetPlayerGameType{GameType: packet.GameTypeCreative}); !drop {
		t.Fatal("server game mode change must not reach the client during freecam")
	}
	w.ObserveServer(&packet.SetPlayerGameType{GameType: packet.GameTypeCreative})
	tp := mgl32.Vec3{100, 70 + EyeHeight, 100}
	if _, drop := m.OnServerPacket(ctx, w, &packet.MovePlayer{EntityRuntimeID: w.Self.RuntimeID, Position: tp}); !drop {
		t.Fatal("server teleport of self must be held back")
	}
	if _, drop := m.OnServerPacket(ctx, w, &packet.MovePlayer{EntityRuntimeID: 99, Position: tp}); drop {
		t.Fatal("other entities' movement must pass")
	}
	if _, drop := m.OnServerPacket(ctx, w, &packet.CorrectPlayerMovePrediction{}); !drop {
		t.Fatal("movement corrections must be held back")
	}
	srvAb := &packet.UpdateAbilities{AbilityData: protocol.AbilityData{EntityUniqueID: w.Self.UniqueID,
		Layers: []protocol.AbilityLayer{{Type: protocol.AbilityLayerTypeBase, WalkSpeed: 0.1, FlySpeed: 0.05}}}}
	rew, drop := m.OnServerPacket(ctx, w, srvAb)
	if drop {
		t.Fatal("server abilities should be rewritten, not dropped")
	}
	if l := freecamBaseLayer(t, rew.(*packet.UpdateAbilities)); l.Values&want != want {
		t.Fatalf("server abilities lost no-clip during freecam: %+v", l)
	}

	// Disabling snaps the client back to the (teleported) body with the server's game
	// mode and the server's own abilities.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	mp := sentTo[*packet.MovePlayer](ctx.toClient)
	if len(mp) != 1 || mp[0].Position != tp || mp[0].Mode != packet.MoveModeReset || mp[0].EntityRuntimeID != w.Self.RuntimeID {
		t.Fatalf("disable teleport = %+v, want reset to %v", mp, tp)
	}
	gm = sentTo[*packet.SetPlayerGameType](ctx.toClient)
	if len(gm) != 1 || gm[0].GameType != packet.GameTypeCreative {
		t.Fatalf("disable game mode = %+v, want creative from the server", gm)
	}
	ab = sentTo[*packet.UpdateAbilities](ctx.toClient)
	if len(ab) != 1 {
		t.Fatalf("disable sent %d ability packets", len(ab))
	}
	if l := freecamBaseLayer(t, ab[0]); l.Values&protocol.AbilityNoClip != 0 || l.Values&protocol.AbilityFlying != 0 {
		t.Fatalf("disable left fly/no-clip on: %+v", l)
	}
}

func TestFreecamSpeedSettingResendsAbilities(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewFreecam()
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	_ = m.OnTick(ctx, w)
	if n := len(sentTo[*packet.UpdateAbilities](ctx.toClient)); n != 1 {
		t.Fatalf("unchanged speed resent abilities (%d packets)", n)
	}
	if err := m.speed.Set("0.3"); err != nil {
		t.Fatal(err)
	}
	_ = m.OnTick(ctx, w)
	ab := sentTo[*packet.UpdateAbilities](ctx.toClient)
	if len(ab) != 2 || freecamBaseLayer(t, ab[1]).FlySpeed != 0.3 {
		t.Fatalf("speed change not applied: %d packets", len(ab))
	}
}

func TestFreecamKeepsSpeedsAndPermissions(t *testing.T) {
	// No server abilities seen yet: the generated base layer must define every ability,
	// including walk speed, or the client freezes in place and zooms in.
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewFreecam()
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	l := freecamBaseLayer(t, sentTo[*packet.UpdateAbilities](ctx.toClient)[0])
	if l.Abilities != protocol.AbilityCount-1 || l.WalkSpeed != protocol.AbilityBaseWalkSpeed || l.Values&protocol.AbilityBuild == 0 {
		t.Fatalf("default layer = %+v; want full mask, base walk speed, survival values", l)
	}

	// Server abilities seen while Freecam was off are reused, keeping permissions and speeds.
	w = testWorld()
	ctx = &fakeCtx{}
	m = NewFreecam()
	w.ObserveServer(&packet.UpdateAbilities{AbilityData: protocol.AbilityData{
		EntityUniqueID: w.Self.UniqueID, PlayerPermissions: 2, CommandPermissions: 1,
		Layers: []protocol.AbilityLayer{{Type: protocol.AbilityLayerTypeBase, Abilities: protocol.AbilityCount - 1,
			Values: protocol.AbilityBuild | protocol.AbilityMine, WalkSpeed: 0.12, FlySpeed: 0.05}},
	}})
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	ab := sentTo[*packet.UpdateAbilities](ctx.toClient)[0]
	l = freecamBaseLayer(t, ab)
	if ab.AbilityData.PlayerPermissions != 2 || l.WalkSpeed != 0.12 || l.Values&protocol.AbilityMine == 0 || l.Values&protocol.AbilityNoClip == 0 {
		t.Fatalf("freecam lost server abilities: perms %d layer %+v", ab.AbilityData.PlayerPermissions, l)
	}
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	l = freecamBaseLayer(t, sentTo[*packet.UpdateAbilities](ctx.toClient)[0])
	if l.WalkSpeed != 0.12 || l.Values != protocol.AbilityBuild|protocol.AbilityMine {
		t.Fatalf("disable did not restore the server's abilities: %+v", l)
	}
}

func TestFreecamLetsRespawnAndPortalsThrough(t *testing.T) {
	w, ctx, m := testWorld(), &fakeCtx{}, NewFreecam()
	_ = m.OnEnable(ctx, w)
	for _, a := range []int32{protocol.PlayerActionRespawn, protocol.PlayerActionDimensionChangeDone} {
		pk := &packet.PlayerAction{ActionType: a}
		if out, drop := m.OnClientPacket(ctx, w, pk); drop || out != pk {
			t.Fatalf("action %d was blocked: the player would be stuck", a)
		}
	}
	if _, drop := m.OnClientPacket(ctx, w, &packet.PlayerAction{ActionType: protocol.PlayerActionStartBreak}); !drop {
		t.Fatal("block breaking from the frozen body went through")
	}
	m.OnServerPacket(ctx, w, &packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{5, 70, 5}})
	out, _ := m.OnClientPacket(ctx, w, &packet.PlayerAuthInput{Position: mgl32.Vec3{99, 99, 99}})
	if got := out.(*packet.PlayerAuthInput).Position; got != (mgl32.Vec3{5, 70, 5}) {
		t.Fatalf("after respawn the server sees %v, want the respawn point", got)
	}
}
