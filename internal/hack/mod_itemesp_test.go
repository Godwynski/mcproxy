package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func itemespCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
	t.Helper()
	var out []protocol.PrimitiveShape
	for _, pk := range sentTo[*packet.PrimitiveShapes](pks) {
		if len(pk.Shapes) > itemespMaxPerPacket {
			t.Fatalf("packet has %d shapes, want <= %d", len(pk.Shapes), itemespMaxPerPacket)
		}
		out = append(out, pk.Shapes...)
	}
	return out
}

func TestItemESPFilterLabelsWallsAndDisable(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewItemESP()

	// Dropped diamond_sword (id 11), cobblestone (id 13), and a zombie (ignored).
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 10, EntityUniqueID: 10,
		Position: mgl32.Vec3{5, 64, 0}, Item: item(11, 1),
	})
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 11, EntityUniqueID: 11,
		Position: mgl32.Vec3{8, 64, 0}, Item: item(13, 1),
	})
	// Out-of-range item (> default 48).
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 12, EntityUniqueID: 12,
		Position: mgl32.Vec3{80, 64, 0}, Item: item(11, 1),
	})
	spawnMob(w, 20, "minecraft:zombie", mgl32.Vec3{3, 64, 0})

	// Empty filter: draws both in-range items (box + wall + label = 6 shapes).
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	shapes := itemespCollectShapes(t, ctx.toClient)
	if len(shapes) != 6 {
		t.Fatalf("empty filter: got %d shapes, want 6 (2 items * 3 shapes)", len(shapes))
	}

	// Check label text and zero-shading hollow wall frame for diamond_sword.
	foundLabel := false
	foundWall := false
	for _, s := range shapes {
		if s.NetworkID == itemespLabelID(itemespShapeID(10)) {
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if !strings.Contains(ts.Text, "diamond_sword") || !strings.Contains(ts.Text, "5m") {
				t.Fatalf("unexpected label text: %q", ts.Text)
			}
			foundLabel = true
		}
		if s.NetworkID == itemespWallID(itemespShapeID(10)) {
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
				t.Fatalf("item wall frame background = %v (ok=%v), want transparent A=0", bg, ok)
			}
			foundWall = true
		}
	}
	if !foundLabel || !foundWall {
		t.Fatalf("missing shapes for diamond_sword: label=%v wall=%v", foundLabel, foundWall)
	}

	// Filter to "diamond sword" (space matches underscore) -> cobblestone (rt 11) removed (3 removals).
	ctx.toClient = nil
	_ = m.filter.Set("diamond sword, totem")
	for range itemespCadence {
		_ = m.OnTick(ctx, w)
	}
	shapes = itemespCollectShapes(t, ctx.toClient)
	if len(shapes) != 3 {
		t.Fatalf("filtered out cobblestone: got %d shapes, want 3 removals", len(shapes))
	}
	for _, s := range shapes {
		if _, hasType := s.Type.Value(); hasType {
			t.Fatalf("expected removal shape, got %+v", s)
		}
	}

	// Turn off labels and walls -> sends 2 removals (wall + label for rt 10).
	ctx.toClient = nil
	_ = m.labels.Set("false")
	_ = m.walls.Set("false")
	for range itemespCadence {
		_ = m.OnTick(ctx, w)
	}
	shapes = itemespCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("disabling labels+walls: got %d removals, want 2", len(shapes))
	}

	// OnDisable removes the remaining box (1 removal).
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	shapes = itemespCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != itemespShapeID(10) {
		t.Fatalf("OnDisable shapes = %+v, want 1 box removal", shapes)
	}

	// ChangeDimension clears drawn state without sending removals.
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

func TestItemESPDisabledThroughManager(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewItemESP()
	mgr := NewManager(ctx, w, "", []Module{m})
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 10, EntityUniqueID: 10,
		Position: mgl32.Vec3{5, 64, 0}, Item: item(11, 1),
	})
	mgr.HandleServer(&packet.ChangeDimension{Dimension: packet.DimensionOverworld})
	if len(ctx.toClient) != 0 {
		t.Fatalf("disabled ItemESP sent %d packets", len(ctx.toClient))
	}
}

func TestItemESPAttachedTrackingStackCountAndDistanceBucketing(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewItemESP()

	// Stack of 16 diamond_swords at 20.1m (bucketed to 20m).
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 10, EntityUniqueID: 10,
		Position: mgl32.Vec3{20.1, 64 + EyeHeight, 0}, Item: item(11, 16),
	})
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	shapes := itemespCollectShapes(t, ctx.toClient)
	if len(shapes) != 3 {
		t.Fatalf("got %d shapes, want 3", len(shapes))
	}
	for _, s := range shapes {
		att, ok := s.AttachedToEntityID.Value()
		if !ok || att != 10 {
			t.Fatalf("shape %#x AttachedToEntityID=(%d,%v), want 10", s.NetworkID, att, ok)
		}
		if s.NetworkID == itemespLabelID(itemespShapeID(10)) {
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if !strings.Contains(ts.Text, "16x diamond_sword") || !strings.Contains(ts.Text, "20m") {
				t.Fatalf("unexpected stack/bucket label %q", ts.Text)
			}
			loc, _ := s.Location.Value()
			if loc.Sub(mgl32.Vec3{0, 0.65, 0}).Len() > 0.001 {
				t.Fatalf("attached label offset = %v, want (0, 0.65, 0)", loc)
			}
		} else {
			loc, _ := s.Location.Value()
			if loc.Sub(mgl32.Vec3{0, 0.2, 0}).Len() > 0.001 {
				t.Fatalf("attached box/wall offset = %v, want (0, 0.2, 0)", loc)
			}
		}
	}

	// Moving item slightly within the same 2m distance bucket (20.1m -> 20.4m) sends ZERO packets because attached!
	ctx.toClient = nil
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 10, Position: mgl32.Vec3{20.4, 64 + EyeHeight, 0}})
	for range itemespCadence {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected 0 packets for attached item move in same distance bucket, got %d", len(ctx.toClient))
	}
}
