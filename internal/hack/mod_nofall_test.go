package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestNoFall_GlideFlagsOncePerFall(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewNoFall()
	m := NewManager(ctx, w, "", []Module{mod})

	// Disabled: falling > 3 blocks does nothing.
	_, _ = m.HandleClient(authInput(mgl32.Vec3{0, 70, 0}, 1))
	out, _ := m.HandleClient(authInput(mgl32.Vec3{0, 65, 0}, 2))
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("disabled NoFall should not set glide flags")
	}

	_ = m.SetEnabled("nofall", true)
	// Start at Y=70, fall 2.5 blocks -> no glide.
	_, _ = m.HandleClient(authInput(mgl32.Vec3{0, 70, 0}, 3))
	out, _ = m.HandleClient(authInput(mgl32.Vec3{0, 67.5, 0}, 4))
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("should not trigger glide before 3 blocks")
	}

	// Continue falling past 3 blocks (70 -> 66.5 = 3.5 blocks) -> StartGliding.
	out, _ = m.HandleClient(authInput(mgl32.Vec3{0, 66.5, 0}, 5))
	if !out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("expected InputFlagStartGliding after falling > 3 blocks")
	}

	// Next input while still falling -> StopGliding, and NOT StartGliding again.
	out, _ = m.HandleClient(authInput(mgl32.Vec3{0, 64, 0}, 6))
	pai := out.(*packet.PlayerAuthInput)
	if !pai.InputData.Load(packet.InputFlagStopGliding) || pai.InputData.Load(packet.InputFlagStartGliding) {
		t.Fatalf("expected InputFlagStopGliding only on consecutive input, got start=%v stop=%v",
			pai.InputData.Load(packet.InputFlagStartGliding), pai.InputData.Load(packet.InputFlagStopGliding))
	}

	// Further falling in the same fall does nothing.
	out, _ = m.HandleClient(authInput(mgl32.Vec3{0, 60, 0}, 7))
	pai = out.(*packet.PlayerAuthInput)
	if pai.InputData.Load(packet.InputFlagStartGliding) || pai.InputData.Load(packet.InputFlagStopGliding) {
		t.Fatal("should trigger only once per fall")
	}

	// Y stops decreasing (flat or rising) -> resets; next >3-block fall triggers again.
	_, _ = m.HandleClient(authInput(mgl32.Vec3{0, 60, 0}, 8))
	_, _ = m.HandleClient(authInput(mgl32.Vec3{0, 58, 0}, 9))
	out, _ = m.HandleClient(authInput(mgl32.Vec3{0, 56, 0}, 10))
	if !out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("expected NoFall to reset after Y stopped decreasing and trigger on second fall")
	}
}

func TestNoFallIgnoresTeleports(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	m := NewManager(ctx, w, "", []Module{NewNoFall()})
	_ = m.SetEnabled("nofall", true)

	_, _ = m.HandleClient(authInput(mgl32.Vec3{0, 100, 0}, 1))
	// The server teleports us 40 blocks down (e.g. /tp or a correction). That is not a fall.
	m.HandleServer(&packet.MovePlayer{EntityRuntimeID: w.Self.RuntimeID, Position: mgl32.Vec3{0, 60, 0}, Mode: packet.MoveModeTeleport})
	out, _ := m.HandleClient(authInput(mgl32.Vec3{0, 60, 0}, 2))
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("a downward teleport was treated as a fall")
	}
}
