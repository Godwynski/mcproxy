package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestVelocityDropZeroAndForwardOthers(t *testing.T) {
	w := testWorld()
	m := NewVelocity()
	m.setEnabled(true)
	ctx := &fakeCtx{}

	// Self SetActorMotion with default 0%/0% -> dropped.
	out, drop := m.OnServerPacket(ctx, w, &packet.SetActorMotion{
		EntityRuntimeID: w.Self.RuntimeID,
		Velocity:        mgl32.Vec3{0.4, 0.5, -0.3},
	})
	if !drop || out != nil {
		t.Fatalf("expected drop=true for 0/0 self motion, got out=%v drop=%v", out, drop)
	}

	// Other entity's SetActorMotion -> untouched.
	other := &packet.SetActorMotion{
		EntityRuntimeID: 99,
		Velocity:        mgl32.Vec3{1, 2, 3},
	}
	out, drop = m.OnServerPacket(ctx, w, other)
	if drop || out != other || other.Velocity != (mgl32.Vec3{1, 2, 3}) {
		t.Fatalf("expected other entity velocity untouched")
	}

	// Unrelated packet -> untouched.
	anim := &packet.Animate{EntityRuntimeID: w.Self.RuntimeID}
	out, drop = m.OnServerPacket(ctx, w, anim)
	if drop || out != anim {
		t.Fatalf("expected unrelated packet untouched")
	}
}

func TestVelocityScaleComponents(t *testing.T) {
	w := testWorld()
	m := NewVelocity()
	m.setEnabled(true)
	_ = m.horizontal.Set("50")
	_ = m.vertical.Set("25")
	ctx := &fakeCtx{}

	pk := &packet.SetActorMotion{
		EntityRuntimeID: w.Self.RuntimeID,
		Velocity:        mgl32.Vec3{2.0, 4.0, -6.0},
	}
	out, drop := m.OnServerPacket(ctx, w, pk)
	if drop {
		t.Fatalf("expected scaled packet not dropped")
	}
	got := out.(*packet.SetActorMotion).Velocity
	want := mgl32.Vec3{1.0, 1.0, -3.0}
	if got != want {
		t.Fatalf("scaled velocity = %v, want %v", got, want)
	}

	// One axis 0, one non-zero -> should scale and forward, not drop.
	_ = m.horizontal.Set("0")
	_ = m.vertical.Set("100")
	pk2 := &packet.SetActorMotion{
		EntityRuntimeID: w.Self.RuntimeID,
		Velocity:        mgl32.Vec3{1.5, 0.8, -1.5},
	}
	out, drop = m.OnServerPacket(ctx, w, pk2)
	if drop {
		t.Fatalf("expected non-zero vertical packet not dropped")
	}
	if out.(*packet.SetActorMotion).Velocity != (mgl32.Vec3{0, 0.8, 0}) {
		t.Fatalf("unexpected partially zeroed velocity: %v", out.(*packet.SetActorMotion).Velocity)
	}
}
