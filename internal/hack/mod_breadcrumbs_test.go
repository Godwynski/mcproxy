package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func breadcrumbsCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
	t.Helper()
	var out []protocol.PrimitiveShape
	for _, pk := range sentTo[*packet.PrimitiveShapes](pks) {
		if len(pk.Shapes) > breadcrumbsMaxPerPacket {
			t.Fatalf("packet has %d shapes, want <= %d", len(pk.Shapes), breadcrumbsMaxPerPacket)
		}
		out = append(out, pk.Shapes...)
	}
	return out
}

func TestBreadcrumbsRecordCadenceDisableAndDimensionChange(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewBreadcrumbs()
	_ = m.OnEnable(ctx, w)

	// Tick 0: records initial point only -> no line segment yet.
	_ = m.OnTick(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("single point should not draw any line")
	}

	// Move <= 3 blocks -> no new point recorded.
	w.Self.Pos = mgl32.Vec3{2.5, 64 + EyeHeight, 0}
	_ = m.OnTick(ctx, w) // tick 1
	if len(m.points) != 1 {
		t.Fatalf("moved <= 3 blocks recorded %d points, want 1", len(m.points))
	}

	// Move > 3 blocks on tick 2 -> recorded, but redraw waits until tick 10.
	w.Self.Pos = mgl32.Vec3{4, 64 + EyeHeight, 0}
	_ = m.OnTick(ctx, w) // tick 2
	if len(m.points) != 2 {
		t.Fatalf("moved > 3 blocks recorded %d points, want 2", len(m.points))
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("redrew before 10-tick cadence")
	}

	// Advance ticks 3..9: still no redraw.
	for range 7 {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("redrew during ticks 3..9")
	}

	// Tick 10: draws 1 line segment.
	_ = m.OnTick(ctx, w)
	shapes := breadcrumbsCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 {
		t.Fatalf("tick 10 drew %d shapes, want 1", len(shapes))
	}
	if typ, ok := shapes[0].Type.Value(); !ok || typ != protocol.PrimitiveShapeLine {
		t.Fatalf("shape type = %v ok=%v, want Line", typ, ok)
	}
	if _, ok := shapes[0].ExtraShapeData.(*protocol.LineShape); !ok {
		t.Fatalf("extra data = %T, want *LineShape", shapes[0].ExtraShapeData)
	}

	// OnDisable removes all drawn shapes and clears trail.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	rems := breadcrumbsCollectShapes(t, ctx.toClient)
	if len(rems) != 1 {
		t.Fatalf("OnDisable sent %d removals, want 1", len(rems))
	}
	if _, has := rems[0].Type.Value(); has {
		t.Fatalf("removal shape must have unset Type")
	}
	if len(m.points) != 0 {
		t.Fatalf("OnDisable did not clear trail")
	}

	// Re-enable, record 2 points, draw on tick 0 after moving before tick 10.
	_ = m.OnEnable(ctx, w)
	w.Self.Pos = mgl32.Vec3{0, 64 + EyeHeight, 0}
	_ = m.OnTick(ctx, w) // tick 0 (1 point)
	w.Self.Pos = mgl32.Vec3{5, 64 + EyeHeight, 0}
	for range 10 {
		_ = m.OnTick(ctx, w)
	}
	if len(m.drawn) != 1 {
		t.Fatalf("expected 1 drawn segment before ChangeDimension, got %d", len(m.drawn))
	}

	// ChangeDimension removes shapes and clears trail.
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionNether}
	w.ObserveServer(cd)
	out, drop := m.OnServerPacket(ctx, w, cd)
	if drop || out != cd {
		t.Fatalf("ChangeDimension returned (%v, %v)", out, drop)
	}
	rems = breadcrumbsCollectShapes(t, ctx.toClient)
	if len(rems) != 1 {
		t.Fatalf("ChangeDimension sent %d removals, want 1", len(rems))
	}
	if len(m.points) != 0 || len(m.drawn) != 0 {
		t.Fatalf("ChangeDimension left points=%d drawn=%d", len(m.points), len(m.drawn))
	}
}

func TestBreadcrumbsCapDropsOldest(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewBreadcrumbs()
	_ = m.maxPoints.Set("10")
	_ = m.OnEnable(ctx, w)

	// Record 15 points (moving 4 blocks each step) with periodic redraws.
	for i := 0; i < 15; i++ {
		w.Self.Pos = mgl32.Vec3{float32(i * 4), 64 + EyeHeight, 0}
		_ = m.OnTick(ctx, w)
	}
	// Trigger a redraw tick.
	for m.tick%breadcrumbsRedrawTicks != 0 {
		_ = m.OnTick(ctx, w)
	}
	_ = m.OnTick(ctx, w)

	if len(m.points) != 10 {
		t.Fatalf("trail length = %d, want capped at 10", len(m.points))
	}
	// Oldest kept point should be index 5 (x = 20), newest index 14 (x = 56).
	if m.points[0].pos.X() != 20 || m.points[len(m.points)-1].pos.X() != 56 {
		t.Fatalf("kept range X=[%v..%v], want [20..56]", m.points[0].pos.X(), m.points[len(m.points)-1].pos.X())
	}
	if len(m.drawn) != 9 {
		t.Fatalf("drawn segments = %d, want 9", len(m.drawn))
	}

	// Verify oldest shapes were removed when dropped.
	var removed int
	for _, s := range breadcrumbsCollectShapes(t, ctx.toClient) {
		if _, has := s.Type.Value(); !has {
			removed++
		}
	}
	if removed == 0 {
		t.Fatalf("expected removal shapes for dropped oldest segments")
	}
}

func TestBreadcrumbsDisabledSendsNothing(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewBreadcrumbs()
	mgr := NewManager(ctx, w, "", []Module{m})
	if m.Enabled() {
		t.Fatalf("expected module disabled by default")
	}
	for i := 0; i < 15; i++ {
		mgr.HandleClient(authInput(mgl32.Vec3{float32(i * 5), 64 + EyeHeight, 0}, uint64(i)))
	}
	mgr.HandleServer(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if len(ctx.toClient) != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("disabled breadcrumbs sent packets: client=%d server=%d", len(ctx.toClient), len(ctx.toServer))
	}
}
