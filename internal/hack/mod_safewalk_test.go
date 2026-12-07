package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func safeWalkWorld(blocks map[protocol.BlockPos]string) *World {
	w := testWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		return name, ok
	}
	return w
}

func TestSafeWalkSneaksOverAirAndLavaEdges(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{0, 63, 0}: "minecraft:stone",
		{0, 62, 0}: "minecraft:stone",
		{1, 63, 0}: "minecraft:air",
		{1, 62, 0}: "minecraft:air",
		{0, 63, 1}: "minecraft:lava",
		{0, 62, 1}: "minecraft:flowing_lava",
	}
	w := safeWalkWorld(blocks)
	m := NewManager(&fakeCtx{}, w, "", []Module{NewSafeWalk()})
	if err := m.SetEnabled("safewalk", true); err != nil {
		t.Fatal(err)
	}

	// Walking +X toward 2-deep air at (1,63,0)/(1,62,0) via Delta.
	p1 := authInput(mgl32.Vec3{0.6, 64 + EyeHeight, 0.5}, 1, packet.InputFlagVerticalCollision, packet.InputFlagSprinting)
	p1.Delta = mgl32.Vec3{0.2, 0, 0}
	out1, _ := m.HandleClient(p1)
	pai1 := out1.(*packet.PlayerAuthInput)
	if !pai1.InputData.Load(packet.InputFlagStartSneaking) || !pai1.InputData.Load(packet.InputFlagSneaking) || !pai1.InputData.Load(packet.InputFlagSneakDown) {
		t.Fatalf("expected sneak flags over 2-deep air drop")
	}
	if pai1.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("sprint flag must be cleared when SafeWalk forces sneak")
	}

	// Continuing to step toward lava via MoveVector (Yaw=0 -> +Z) keeps sneaking without re-sending StartSneaking.
	p2 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.6}, 2, packet.InputFlagVerticalCollision)
	p2.Yaw = 0
	p2.MoveVector = mgl32.Vec2{0, 1}
	out2, _ := m.HandleClient(p2)
	pai2 := out2.(*packet.PlayerAuthInput)
	if !pai2.InputData.Load(packet.InputFlagSneaking) || pai2.InputData.Load(packet.InputFlagStartSneaking) {
		t.Fatalf("expected sustained sneak over lava without duplicate StartSneaking")
	}

	// Moving back onto solid ground clears sneak with StopSneaking.
	p3 := authInput(mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 3, packet.InputFlagVerticalCollision)
	p3.Delta = mgl32.Vec3{-0.1, 0, 0}
	out3, _ := m.HandleClient(p3)
	pai3 := out3.(*packet.PlayerAuthInput)
	if pai3.InputData.Load(packet.InputFlagSneaking) || !pai3.InputData.Load(packet.InputFlagStopSneaking) {
		t.Fatalf("expected StopSneaking when back over solid ground")
	}
}

func TestSafeWalkIgnoresShallowDropAirborneSneakingUncachedAndDisabled(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{1, 63, 0}: "minecraft:air",
		{1, 62, 0}: "minecraft:stone", // only 1-deep step down: safe
		{2, 63, 0}: "minecraft:air",
		{2, 62, 0}: "minecraft:air", // 2-deep drop
	}
	w := safeWalkWorld(blocks)
	m := NewManager(&fakeCtx{}, w, "", []Module{NewSafeWalk()})
	_ = m.SetEnabled("safewalk", true)

	// 1-deep step down must not trigger.
	shallow := authInput(mgl32.Vec3{0.7, 64 + EyeHeight, 0.5}, 1, packet.InputFlagVerticalCollision)
	shallow.Delta = mgl32.Vec3{0.2, 0, 0}
	out, _ := m.HandleClient(shallow)
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("1-deep step down must not trigger SafeWalk")
	}

	// Airborne (no VerticalCollision) over 2-deep drop must not trigger.
	airborne := authInput(mgl32.Vec3{1.7, 64 + EyeHeight, 0.5}, 2)
	airborne.Delta = mgl32.Vec3{0.2, 0, 0}
	out, _ = m.HandleClient(airborne)
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("airborne player must not trigger SafeWalk")
	}

	// Already sneaking player must not get StartSneaking or StopSneaking injected.
	sneaking := authInput(mgl32.Vec3{1.7, 64 + EyeHeight, 0.5}, 3, packet.InputFlagVerticalCollision, packet.InputFlagSneaking)
	sneaking.Delta = mgl32.Vec3{0.2, 0, 0}
	out, _ = m.HandleClient(sneaking)
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartSneaking) || out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStopSneaking) {
		t.Fatal("already-sneaking player should not get synthetic sneak edge flags")
	}

	// Uncached destination blocks do nothing.
	uncached := authInput(mgl32.Vec3{50.7, 64 + EyeHeight, 0.5}, 4, packet.InputFlagVerticalCollision)
	uncached.Delta = mgl32.Vec3{0.2, 0, 0}
	out, _ = m.HandleClient(uncached)
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("uncached blocks must not trigger SafeWalk")
	}

	// Disabled SafeWalk does nothing even over 2-deep air.
	_ = m.SetEnabled("safewalk", false)
	off := authInput(mgl32.Vec3{1.7, 64 + EyeHeight, 0.5}, 5, packet.InputFlagVerticalCollision)
	off.Delta = mgl32.Vec3{0.2, 0, 0}
	out, _ = m.HandleClient(off)
	if out.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagSneaking) {
		t.Fatal("disabled SafeWalk must not trigger")
	}
}
