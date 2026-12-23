package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func espCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
	t.Helper()
	var out []protocol.PrimitiveShape
	for _, pk := range sentTo[*packet.PrimitiveShapes](pks) {
		if len(pk.Shapes) > shapesMaxPerPacket {
			t.Fatalf("packet has %d shapes, want <= %d", len(pk.Shapes), shapesMaxPerPacket)
		}
		out = append(out, pk.Shapes...)
	}
	return out
}

func espVecNear(a, b mgl32.Vec3, eps float32) bool {
	return a.Sub(b).Len() <= eps
}

// espSplit separates box shapes from through-wall frame shapes by id namespace.
func espSplit(shapes []protocol.PrimitiveShape) (boxes, frames map[uint64]protocol.PrimitiveShape) {
	boxes = map[uint64]protocol.PrimitiveShape{}
	frames = map[uint64]protocol.PrimitiveShape{}
	for _, s := range shapes {
		if s.NetworkID>>48 == 0x4557 {
			frames[s.NetworkID] = s
		} else {
			boxes[s.NetworkID] = s
		}
	}
	return
}

// espCheckFrame asserts the frame for box id matches the box and is a zero-shading depth-test-free text shape.
func espCheckFrame(t *testing.T, boxes, frames map[uint64]protocol.PrimitiveShape, boxID uint64, bound mgl32.Vec3, item bool) {
	t.Helper()
	box, ok := boxes[boxID]
	if !ok {
		t.Fatalf("no box %#x", boxID)
	}
	f, ok := frames[espWallID(boxID)]
	if !ok {
		t.Fatalf("missing frame for box %#x", boxID)
	}
	if typ, ok := f.Type.Value(); !ok || typ != protocol.PrimitiveShapeText {
		t.Fatalf("frame type=%v ok=%v, want Text", typ, ok)
	}
	bl, _ := box.Location.Value()
	fl, ok := f.Location.Value()
	ba, baOK := box.AttachedToEntityID.Value()
	fa, faOK := f.AttachedToEntityID.Value()
	if baOK != faOK || ba != fa {
		t.Fatalf("frame AttachedToEntityID=(%d,%v), want (%d,%v)", fa, faOK, ba, baOK)
	}
	bc, _ := box.Colour.Value()
	fc, ok := f.Colour.Value()
	if !ok || fc != bc {
		t.Fatalf("frame colour=%v, want %v", fc, bc)
	}
	ts, ok := f.ExtraShapeData.(*protocol.TextShape)
	if !ok {
		t.Fatalf("frame extra data %T, want *TextShape", f.ExtraShapeData)
	}
	wantText, wantScale, _ := espWallFrameFor(bound, item)
	// Measured in the game: lines are 0.2525 blocks apart per unit of scale, and the frame's middle shows up
	// 0.2525 (3 lines) or 0.36 (5 lines) below its location.
	height := float32(strings.Count(ts.Text, "\n")) * wantScale * 0.2525
	drop := float32(0.2525)
	if strings.Count(ts.Text, "\n") == 4 {
		drop = 0.36
	}
	if !ok || !espVecNear(fl.Sub(mgl32.Vec3{0, drop * wantScale, 0}), bl, 0.01) {
		t.Fatalf("frame starts at %v, which does not center it on %v", fl, bl)
	}
	if !item && (height < bound.Y()*0.95 || height > bound.Y()*1.05) {
		t.Fatalf("frame is %v blocks high around a mob of %v", height, bound.Y())
	}
	if ts.Text != wantText {
		t.Fatalf("frame text %q, want %q", ts.Text, wantText)
	}
	if sc, ok := f.Scale.Value(); !ok || sc != wantScale {
		t.Fatalf("frame scale %v ok=%v, want %v", sc, ok, wantScale)
	}
	if ts.DepthTest {
		t.Fatalf("frame DepthTest must be false")
	}
	if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
		t.Fatalf("frame background %v ok=%v, want transparent A=0", bg, ok)
	}
}

func TestESPDrawsColorsPerMobBoundsAttachmentAndFilters(t *testing.T) {
	w := testWorld()
	w.Self.Dimension = packet.DimensionNether
	ctx := &fakeCtx{}
	m := NewESP()

	// Player (UniqueID=10) -> attached relative offset (0, 0.9, 0), bound (0.6, 1.8, 0.6).
	spawnPlayer(w, 10, "Steve", mgl32.Vec3{10, 64 + EyeHeight, 0})
	// Hostile enderman (UniqueID=20) -> attached relative offset (0, 1.45, 0), bound (0.6, 2.9, 0.6).
	spawnMob(w, 20, "minecraft:enderman", mgl32.Vec3{0, 64, 12})
	// Passive cow (UniqueID=30) -> attached relative offset (0, 0.7, 0), bound (0.9, 1.4, 0.9).
	spawnMob(w, 30, "minecraft:cow", mgl32.Vec3{-8, 64, 0})
	// Dropped item (UniqueID=40) -> attached relative offset (0, 0.2, 0), bound (0.4, 0.4, 0.4).
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 40,
		EntityUniqueID:  40,
		Position:        mgl32.Vec3{4, 64, 4},
		Item:            item(11, 1),
	})
	// Non-living projectile should never be drawn.
	spawnMob(w, 50, "minecraft:arrow", mgl32.Vec3{2, 65, 2})
	// Out-of-range player (> 64 blocks).
	spawnPlayer(w, 60, "FarAway", mgl32.Vec3{100, 64 + EyeHeight, 0})

	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatalf("OnEnable: %v", err)
	}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatalf("OnTick: %v", err)
	}

	shapes := espCollectShapes(t, ctx.toClient)
	byID, frames := espSplit(shapes)
	if len(byID) != 3 || len(frames) != 3 || len(shapes) != 6 {
		t.Fatalf("got %d boxes + %d frames (default items=false), want 3+3", len(byID), len(frames))
	}

	checkBox := func(rt uint64, wantAttach int64, wantLoc, wantBound mgl32.Vec3, wantCol [4]uint8) {
		t.Helper()
		id := (uint64(0x4553) << 48) | (rt & 0x0000FFFFFFFFFFFF)
		s, ok := byID[id]
		if !ok {
			t.Fatalf("missing shape for rt=%d (id=%#x)", rt, id)
		}
		if dim, ok := s.DimensionID.Value(); !ok || dim != packet.DimensionNether {
			t.Fatalf("rt=%d dim=%v ok=%v, want Nether", rt, dim, ok)
		}
		if typ, ok := s.Type.Value(); !ok || typ != protocol.PrimitiveShapeBox {
			t.Fatalf("rt=%d type=%v ok=%v, want Box", rt, typ, ok)
		}
		if wantAttach != 0 {
			if att, ok := s.AttachedToEntityID.Value(); !ok || att != wantAttach {
				t.Fatalf("rt=%d AttachedToEntityID=(%d,%v), want %d", rt, att, ok, wantAttach)
			}
		}
		loc, ok := s.Location.Value()
		if !ok || !espVecNear(loc, wantLoc, 0.001) {
			t.Fatalf("rt=%d loc=%v, want %v", rt, loc, wantLoc)
		}
		box, ok := s.ExtraShapeData.(*protocol.BoxShape)
		if !ok || !espVecNear(box.BoxBound, wantBound, 0.001) {
			t.Fatalf("rt=%d box=%#v, want %v", rt, s.ExtraShapeData, wantBound)
		}
		col, ok := s.Colour.Value()
		if !ok || col.R != wantCol[0] || col.G != wantCol[1] || col.B != wantCol[2] || col.A != wantCol[3] {
			t.Fatalf("rt=%d col=%v, want %v", rt, col, wantCol)
		}
	}

	playerBound := mgl32.Vec3{0.6, 1.8, 0.6}
	endermanBound := mgl32.Vec3{0.6, 2.9, 0.6}
	cowBound := mgl32.Vec3{0.9, 1.4, 0.9}
	itemBound := mgl32.Vec3{0.4, 0.4, 0.4}

	checkBox(10, 10, mgl32.Vec3{0, 0.9, 0}, playerBound, [4]uint8{espColorPlayer.R, espColorPlayer.G, espColorPlayer.B, espColorPlayer.A})
	checkBox(20, 20, mgl32.Vec3{0, 1.45, 0}, endermanBound, [4]uint8{espColorHostile.R, espColorHostile.G, espColorHostile.B, espColorHostile.A})
	checkBox(30, 30, mgl32.Vec3{0, 0.7, 0}, cowBound, [4]uint8{espColorPassive.R, espColorPassive.G, espColorPassive.B, espColorPassive.A})
	espCheckFrame(t, byID, frames, espShapeID(10), playerBound, false)
	espCheckFrame(t, byID, frames, espShapeID(20), endermanBound, false)
	espCheckFrame(t, byID, frames, espShapeID(30), cowBound, false)

	// Enable items and untick passive mobs -> passive cow removed, item added.
	ctx.toClient = nil
	m.items.Value = true
	m.who.passive.Value = false
	_ = m.OnTick(ctx, w) // tick 1 skipped (every 2 ticks)
	if len(ctx.toClient) != 0 {
		t.Fatalf("odd tick sent %d packets, want 0", len(ctx.toClient))
	}
	_ = m.OnTick(ctx, w) // tick 2 runs
	shapes = espCollectShapes(t, ctx.toClient)
	if len(shapes) != 4 {
		t.Fatalf("got %d delta shapes, want 4 (remove cow box+frame, add item box+frame)", len(shapes))
	}
	byID, frames = espSplit(shapes)
	cowID := (uint64(0x4553) << 48) | 30
	if cow, ok := byID[cowID]; !ok {
		t.Fatalf("expected removal for cow %#x", cowID)
	} else if _, hasType := cow.Type.Value(); hasType {
		t.Fatalf("expected cow removal to have unset Type")
	}
	checkBox(40, 40, mgl32.Vec3{0, 0.2, 0}, itemBound, [4]uint8{espColorItem.R, espColorItem.G, espColorItem.B, espColorItem.A})
	espCheckFrame(t, byID, frames, espShapeID(40), itemBound, true)
	if cf, ok := frames[espWallID(cowID)]; !ok {
		t.Fatalf("expected frame removal for cow")
	} else if _, hasType := cf.Type.Value(); hasType {
		t.Fatalf("expected cow frame removal to have unset Type")
	}
}

func TestESPMovementAttachedAndUnattachedFallbackRemovalDisableAndDimensionChange(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewESP()

	// Entity with UniqueID=10 (attached -> client tracks at 60 FPS with zero movement resends).
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{5, 64, 0})
	// Entity with UniqueID=0 (unattached fallback -> uses world coords and resends on > 0.05 move).
	w.Entities[99] = &Entity{
		RuntimeID: 99,
		UniqueID:  0,
		Type:      "minecraft:zombie",
		Pos:       mgl32.Vec3{8, 64, 0},
	}

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w) // tick 0: draws both
	ctx.toClient = nil

	// Moving attached entity (rt=10) does NOT waste packets re-sending shapes.
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 10, Position: mgl32.Vec3{7, 64, 0}})
	// Small move <= 0.05 on unattached entity (rt=99) does NOT re-send.
	w.Entities[99].Pos = mgl32.Vec3{8.03, 64, 0}
	_ = m.OnTick(ctx, w) // tick 1 skipped
	_ = m.OnTick(ctx, w) // tick 2 runs
	if len(ctx.toClient) != 0 {
		t.Fatalf("attached move + small unattached move sent %d packets, want 0", len(ctx.toClient))
	}

	// Cumulative move > 0.05 on unattached entity (rt=99) -> must re-send world coords.
	w.Entities[99].Pos = mgl32.Vec3{8.06, 64, 0}
	_ = m.OnTick(ctx, w) // tick 3 skipped
	_ = m.OnTick(ctx, w) // tick 4 runs
	shapes := espCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("unattached cumulative move > 0.05 sent %d shapes, want 2 (box + frame)", len(shapes))
	}
	mb, mf := espSplit(shapes)
	zombieBound := espEntityBounds(w.Entities[99])
	espCheckFrame(t, mb, mf, espShapeID(99), zombieBound, false)
	if loc, _ := mb[espShapeID(99)].Location.Value(); !espVecNear(loc, mgl32.Vec3{8.06, 64 + zombieBound.Y()/2, 0}, 0.001) {
		t.Fatalf("unattached world loc = %v, want [8.06 %v 0]", loc, 64+zombieBound.Y()/2)
	}

	// Remove entity 10 -> sends removal shapes for rt=10.
	ctx.toClient = nil
	delete(w.Entities, 99)
	w.ObserveServer(&packet.RemoveActor{EntityUniqueID: 10})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	shapes = espCollectShapes(t, ctx.toClient)
	rb, rf := espSplit(shapes)
	if len(shapes) != 4 || len(rb) != 2 || len(rf) != 2 {
		t.Fatalf("expected 2 box+frame removals, got %#v", shapes)
	}
	for _, sh := range shapes {
		if _, ok := sh.Type.Value(); ok {
			t.Fatalf("removal shape must have unset Type")
		}
	}

	// Spawn two mobs, draw, then OnDisable removes both.
	spawnMob(w, 11, "minecraft:zombie", mgl32.Vec3{5, 64, 0})
	spawnMob(w, 12, "minecraft:zombie", mgl32.Vec3{6, 64, 0})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	shapes = espCollectShapes(t, ctx.toClient)
	if len(shapes) != 4 {
		t.Fatalf("OnDisable sent %d removals, want 4 (2 boxes + 2 frames)", len(shapes))
	}

	// Re-enable, draw, then ChangeDimension forgets shapes without sending removals.
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionEnd, Position: mgl32.Vec3{0, 64, 0}}
	w.ObserveServer(cd)
	out, drop := m.OnServerPacket(ctx, w, cd)
	if drop || out != cd {
		t.Fatalf("ChangeDimension hook returned (%v, %v)", out, drop)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("ChangeDimension should not send removals, sent %d packets", len(ctx.toClient))
	}
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable after ChangeDimension: %v", err)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("OnDisable after ChangeDimension sent %d packets, want 0", len(ctx.toClient))
	}
}

func TestESPCapAndBatching(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewESP()

	for i := uint64(10); i < 240; i++ {
		spawnMob(w, i, "minecraft:zombie", mgl32.Vec3{float32(i%20) + 1, 64, float32(i/20) + 1})
	}
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	pks := sentTo[*packet.PrimitiveShapes](ctx.toClient)
	// 96 capped entities -> 96 boxes + 96 frames = 192 shapes -> 128+64.
	if len(pks) != 2 {
		t.Fatalf("expected 2 batched packets for 192 shapes, got %d", len(pks))
	}
	total := 0
	for _, p := range pks {
		if len(p.Shapes) > 128 {
			t.Fatalf("packet exceeded 128 shapes: %d", len(p.Shapes))
		}
		total += len(p.Shapes)
	}
	if total != espMaxShapes*2 {
		t.Fatalf("total shapes = %d, want %d", total, espMaxShapes*2)
	}
	boxes, frames := espSplit(espCollectShapes(t, ctx.toClient))
	if len(boxes) != espMaxShapes || len(frames) != espMaxShapes {
		t.Fatalf("got %d boxes + %d frames, want %d+%d", len(boxes), len(frames), espMaxShapes, espMaxShapes)
	}
	for id := range boxes {
		if _, ok := frames[espWallID(id)]; !ok {
			t.Fatalf("box %#x has no frame", id)
		}
	}
}

func TestESPWallsOffSendsNoFramesAndRemovesExisting(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewESP()
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{5, 64, 0})
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	boxes, frames := espSplit(espCollectShapes(t, ctx.toClient))
	if len(boxes) != 1 || len(frames) != 1 {
		t.Fatalf("initial %d boxes %d frames, want 1+1", len(boxes), len(frames))
	}

	// Walls off: existing frame removed, box stays drawn.
	ctx.toClient = nil
	m.walls.Value = false
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	boxes, frames = espSplit(espCollectShapes(t, ctx.toClient))
	rm, ok := frames[espWallID(espShapeID(10))]
	if !ok || len(frames) != 1 {
		t.Fatalf("expected exactly the frame removal, got frames=%v", frames)
	}
	if _, has := rm.Type.Value(); has {
		t.Fatalf("frame removal must have unset Type")
	}
	for id, b := range boxes {
		if id != espShapeID(10) {
			t.Fatalf("unexpected box id %#x", id)
		}
		if _, has := b.Type.Value(); !has {
			t.Fatalf("box must stay drawn, got removal")
		}
	}

	// Turning walls back on re-sends the frame.
	ctx.toClient = nil
	m.walls.Value = true
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	boxes, frames = espSplit(espCollectShapes(t, ctx.toClient))
	espCheckFrame(t, boxes, frames, espShapeID(10), espEntityBounds(w.Entities[10]), false)

	// OnDisable removes both ids.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	boxes, frames = espSplit(espCollectShapes(t, ctx.toClient))
	if len(boxes) != 1 || len(frames) != 1 {
		t.Fatalf("OnDisable: %d box + %d frame removals, want 1+1", len(boxes), len(frames))
	}
}

func TestESPUsesProtocolMetadataDimensionsAndScale(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewESP()

	// Spawn a baby zombie (Width=0.6, Height=1.95, Scale=0.5 -> bound 0.3x0.975x0.3) and update it via SetActorData.
	w.ObserveServer(&packet.AddActor{
		EntityRuntimeID: 77,
		EntityUniqueID:  77,
		EntityType:      "minecraft:zombie",
		Position:        mgl32.Vec3{6, 64, 0},
		EntityMetadata: protocol.EntityMetadata{
			protocol.EntityDataKeyWidth:  float32(0.6),
			protocol.EntityDataKeyHeight: float32(1.95),
			protocol.EntityDataKeyScale:  float32(0.5),
		},
	})
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	boxes, _ := espSplit(espCollectShapes(t, ctx.toClient))
	bx := boxes[espShapeID(77)]
	bound := bx.ExtraShapeData.(*protocol.BoxShape).BoxBound
	wantBaby := mgl32.Vec3{0.3, 0.975, 0.3}
	if !espVecNear(bound, wantBaby, 0.001) {
		t.Fatalf("baby zombie bound = %v, want %v", bound, wantBaby)
	}
	if loc, _ := bx.Location.Value(); !espVecNear(loc, mgl32.Vec3{0, wantBaby.Y() / 2, 0}, 0.001) {
		t.Fatalf("baby zombie offset = %v, want %v", loc, mgl32.Vec3{0, wantBaby.Y() / 2, 0})
	}

	// SetActorData updates slime size dynamically.
	ctx.toClient = nil
	w.ObserveServer(&packet.SetActorData{
		EntityRuntimeID: 77,
		EntityMetadata: protocol.EntityMetadata{
			protocol.EntityDataKeyWidth:  float32(2.04),
			protocol.EntityDataKeyHeight: float32(2.04),
			protocol.EntityDataKeyScale:  float32(1.0),
		},
	})
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	boxes, _ = espSplit(espCollectShapes(t, ctx.toClient))
	bound = boxes[espShapeID(77)].ExtraShapeData.(*protocol.BoxShape).BoxBound
	if !espVecNear(bound, mgl32.Vec3{2.04, 2.04, 2.04}, 0.001) {
		t.Fatalf("updated bound = %v, want (2.04, 2.04, 2.04)", bound)
	}
}

func TestESPOnDisableWithWallsOffRemovesOnlyBoxes(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewESP()
	m.walls.Value = false
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{5, 64, 0})
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	_ = m.OnDisable(ctx, w)
	boxes, frames := espSplit(espCollectShapes(t, ctx.toClient))
	if len(boxes) != 1 || len(frames) != 0 {
		t.Fatalf("got %d box %d frame removals, want 1+0", len(boxes), len(frames))
	}
}
