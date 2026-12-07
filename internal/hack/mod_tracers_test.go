package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func tracersCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
	t.Helper()
	var out []protocol.PrimitiveShape
	for _, pk := range sentTo[*packet.PrimitiveShapes](pks) {
		if len(pk.Shapes) > tracersMaxPerPacket {
			t.Fatalf("packet has %d shapes, want <= %d", len(pk.Shapes), tracersMaxPerPacket)
		}
		out = append(out, pk.Shapes...)
	}
	return out
}

func TestTracersGeometryDefaultsAndFilters(t *testing.T) {
	w := testWorld()
	w.Self.Yaw = 0 // LookVector(0, 0) = (0, 0, 1)
	w.Self.Pitch = 0
	ctx := &fakeCtx{}
	m := NewTracers()

	// Player at eye (10, 65.62, 0) -> hitbox center (10, 64.9, 0).
	spawnPlayer(w, 10, "Alex", mgl32.Vec3{10, 64 + EyeHeight, 0})
	// Hostile zombie and passive cow (mob boxes default to off).
	spawnMob(w, 20, "minecraft:zombie", mgl32.Vec3{0, 64, 15})
	spawnMob(w, 30, "minecraft:cow", mgl32.Vec3{-5, 64, 0})

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w) // tick 0

	shapes := tracersCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 {
		t.Fatalf("default settings got %d shapes, want 1 (player only)", len(shapes))
	}
	s := shapes[0]
	wantID := (uint64(0x5452) << 48) | 10
	if s.NetworkID != wantID {
		t.Fatalf("NetworkID = %#x, want %#x", s.NetworkID, wantID)
	}
	if typ, ok := s.Type.Value(); !ok || typ != protocol.PrimitiveShapeLine {
		t.Fatalf("Type = %v ok=%v, want Line", typ, ok)
	}
	wantStart := w.Self.Pos.Add(mgl32.Vec3{0, 0, 0.5})
	if loc, ok := s.Location.Value(); !ok || loc.Sub(wantStart).Len() > 0.001 {
		t.Fatalf("start = %v, want %v", loc, wantStart)
	}
	line, ok := s.ExtraShapeData.(*protocol.LineShape)
	if !ok {
		t.Fatalf("ExtraShapeData = %T, want *LineShape", s.ExtraShapeData)
	}
	wantEnd := mgl32.Vec3{10, 64.9, 0}
	if line.LineEndLocation.Sub(wantEnd).Len() > 0.001 {
		t.Fatalf("end = %v, want %v", line.LineEndLocation, wantEnd)
	}
	if col, ok := s.Colour.Value(); !ok || col != tracersColorPlayer {
		t.Fatalf("col = %v, want red %v", col, tracersColorPlayer)
	}

	// Tick hostile mobs -> adds zombie only.
	ctx.toClient = nil
	m.who.hostile.Value = true
	_ = m.OnTick(ctx, w) // tick 1 skipped
	_ = m.OnTick(ctx, w) // tick 2 runs
	shapes = tracersCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != tracersShapeID(20) {
		t.Fatalf("expected hostile zombie tracer, got %#v", shapes)
	}
	if col, _ := shapes[0].Colour.Value(); col != tracersColorHostile {
		t.Fatalf("zombie color = %v, want orange %v", col, tracersColorHostile)
	}

	// Also tick passive mobs -> cow added while the zombie stays (both boxes work together).
	ctx.toClient = nil
	m.who.passive.Value = true
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	shapes = tracersCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != tracersShapeID(30) {
		t.Fatalf("expected passive cow tracer, got %#v", shapes)
	}
	if col, _ := shapes[0].Colour.Value(); col != tracersColorPassive {
		t.Fatalf("cow color = %v, want green %v", col, tracersColorPassive)
	}
}

func TestTracersMoveThresholdBothEndsAndCleanup(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewTracers()
	spawnPlayer(w, 10, "Alex", mgl32.Vec3{10, 64 + EyeHeight, 0})

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w) // tick 0
	ctx.toClient = nil

	// Small target move <= 0.1 -> no resend.
	w.ObserveServer(&packet.MovePlayer{EntityRuntimeID: 10, Position: mgl32.Vec3{10.06, 64 + EyeHeight, 0}})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("small move <= 0.1 sent %d packets, want 0", len(ctx.toClient))
	}

	// Another small target step (total 0.12 > 0.1 from last sent end) -> resends (no silent drift).
	w.ObserveServer(&packet.MovePlayer{EntityRuntimeID: 10, Position: mgl32.Vec3{10.12, 64 + EyeHeight, 0}})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if len(tracersCollectShapes(t, ctx.toClient)) != 1 {
		t.Fatalf("cumulative target move > 0.1 did not resend tracer")
	}
	ctx.toClient = nil

	// Rotate player camera so start point moves > 0.1 -> resends.
	w.Self.Yaw = 90 // start moves from (0,y,0.5) to (-0.5,y,0), distance ~0.707 > 0.1
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if len(tracersCollectShapes(t, ctx.toClient)) != 1 {
		t.Fatalf("camera turn > 0.1 did not resend tracer")
	}

	// Move target > 0.1 -> resends.
	ctx.toClient = nil
	w.ObserveServer(&packet.MovePlayer{EntityRuntimeID: 10, Position: mgl32.Vec3{10.5, 64 + EyeHeight, 0}})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if len(tracersCollectShapes(t, ctx.toClient)) != 1 {
		t.Fatalf("target move > 0.1 did not resend tracer")
	}

	// Target leaves range -> removal shape.
	ctx.toClient = nil
	w.ObserveServer(&packet.MovePlayer{EntityRuntimeID: 10, Position: mgl32.Vec3{200, 64 + EyeHeight, 0}})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	shapes := tracersCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != tracersShapeID(10) {
		t.Fatalf("expected removal when out of range, got %#v", shapes)
	}
	if _, hasType := shapes[0].Type.Value(); hasType {
		t.Fatalf("removal shape must have unset Type")
	}

	// Bring back, draw, then OnDisable removes it.
	w.ObserveServer(&packet.MovePlayer{EntityRuntimeID: 10, Position: mgl32.Vec3{10, 64 + EyeHeight, 0}})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	if len(tracersCollectShapes(t, ctx.toClient)) != 1 {
		t.Fatalf("OnDisable did not remove active tracer")
	}

	// Re-enable, draw, ChangeDimension forgets state without sending removals.
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionNether}
	w.ObserveServer(cd)
	m.OnServerPacket(ctx, w, cd)
	_ = m.OnDisable(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected 0 packets after ChangeDimension + OnDisable, got %d", len(ctx.toClient))
	}
}

func TestTracersDynamicHitboxCenterPerEntity(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewTracers()
	m.who.players.Value = false
	m.who.hostile.Value = true

	spawnMob(w, 20, "minecraft:enderman", mgl32.Vec3{0, 64, 10}) // height 2.9 -> center 65.45
	spawnMob(w, 21, "minecraft:spider", mgl32.Vec3{0, 64, 12})   // height 0.9 -> center 64.45

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	for _, s := range tracersCollectShapes(t, ctx.toClient) {
		end := s.ExtraShapeData.(*protocol.LineShape).LineEndLocation
		if s.NetworkID == tracersShapeID(20) && end.Sub(mgl32.Vec3{0, 65.45, 10}).Len() > 0.001 {
			t.Fatalf("enderman tracer end = %v, want (0, 65.45, 10)", end)
		}
		if s.NetworkID == tracersShapeID(21) && end.Sub(mgl32.Vec3{0, 64.45, 12}).Len() > 0.001 {
			t.Fatalf("spider tracer end = %v, want (0, 64.45, 12)", end)
		}
	}
}
