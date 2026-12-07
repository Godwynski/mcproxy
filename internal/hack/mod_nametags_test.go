package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func nametagsCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
	t.Helper()
	var out []protocol.PrimitiveShape
	for _, pk := range sentTo[*packet.PrimitiveShapes](pks) {
		if len(pk.Shapes) > nametagsMaxPerPacket {
			t.Fatalf("packet has %d shapes, want <= %d", len(pk.Shapes), nametagsMaxPerPacket)
		}
		out = append(out, pk.Shapes...)
	}
	return out
}

func TestNametagsFormattingDepthTestAndPosition(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewNametags()

	// Player with known health 15, 10m away at eye (10, 65.62, 0) -> label at (10, 66.3, 0).
	spawnPlayer(w, 10, "Steve", mgl32.Vec3{10, 64 + EyeHeight, 0})
	w.ObserveServer(&packet.UpdateAttributes{
		EntityRuntimeID: 10,
		Attributes:      []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 15}}},
	})
	// Player with unknown health (0), 20m away.
	spawnPlayer(w, 11, "Alex", mgl32.Vec3{0, 64 + EyeHeight, 20})
	// Unnamed zombie 10m away (ignored while mobs=false).
	spawnMob(w, 20, "minecraft:zombie", mgl32.Vec3{-10, 64, 0})
	// Out-of-range player.
	spawnPlayer(w, 30, "Far", mgl32.Vec3{100, 64 + EyeHeight, 0})

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w) // tick 0

	shapes := nametagsCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("got %d shapes (mobs=false), want 2", len(shapes))
	}
	byID := map[uint64]protocol.PrimitiveShape{}
	for _, s := range shapes {
		byID[s.NetworkID] = s
	}

	steve := byID[(uint64(0x4E54)<<48)|10]
	if typ, ok := steve.Type.Value(); !ok || typ != protocol.PrimitiveShapeText {
		t.Fatalf("Type = %v ok=%v, want Text", typ, ok)
	}
	if att, ok := steve.AttachedToEntityID.Value(); !ok || att != 10 {
		t.Fatalf("Steve AttachedToEntityID = (%d, %v), want (10, true)", att, ok)
	}
	loc, _ := steve.Location.Value()
	wantLoc := mgl32.Vec3{0, 2.25, 0}
	if loc.Sub(wantLoc).Len() > 0.001 {
		t.Fatalf("Steve attached label offset = %v, want %v", loc, wantLoc)
	}
	ts, ok := steve.ExtraShapeData.(*protocol.TextShape)
	if !ok {
		t.Fatalf("ExtraShapeData = %T, want *TextShape", steve.ExtraShapeData)
	}
	if ts.DepthTest {
		t.Fatalf("DepthTest = true, want false (through walls)")
	}
	if ts.Text != "Steve §c15❤§r §710m" {
		t.Fatalf("Steve text = %q, want %q", ts.Text, "Steve §c15❤§r §710m")
	}

	alex := byID[(uint64(0x4E54)<<48)|11]
	alexTS := alex.ExtraShapeData.(*protocol.TextShape)
	if alexTS.Text != "Alex §720m" {
		t.Fatalf("Alex text = %q, want %q", alexTS.Text, "Alex §720m")
	}

	// Enable mobs -> unnamed zombie shows type without "minecraft:" on next 5-tick cadence.
	ctx.toClient = nil
	m.who.hostile.Value = true
	for i := 0; i < 4; i++ {
		_ = m.OnTick(ctx, w) // ticks 1..4 skipped
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("ticks 1..4 sent %d packets, want 0", len(ctx.toClient))
	}
	_ = m.OnTick(ctx, w) // tick 5 runs
	shapes = nametagsCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != nametagsShapeID(20) {
		t.Fatalf("expected only new zombie label on tick 5, got %#v", shapes)
	}
	zLoc, _ := shapes[0].Location.Value()
	// Zombie hitbox height 1.95 + 0.45 = 2.40 attached offset.
	if zLoc.Sub(mgl32.Vec3{0, 2.40, 0}).Len() > 0.001 {
		t.Fatalf("zombie attached label offset = %v, want (0, 2.4, 0)", zLoc)
	}
	zTS := shapes[0].ExtraShapeData.(*protocol.TextShape)
	if zTS.Text != "zombie §710m" {
		t.Fatalf("zombie text = %q, want %q", zTS.Text, "zombie §710m")
	}
}

func TestNametagsDiffingRemovalDisableAndDimensionChange(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewNametags()
	spawnPlayer(w, 10, "Steve", mgl32.Vec3{10, 64 + EyeHeight, 0})

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w) // tick 0
	ctx.toClient = nil

	// Unchanged for 5 ticks -> nothing sent.
	for i := 0; i < 5; i++ {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("unchanged entity sent %d packets, want 0", len(ctx.toClient))
	}

	// Health changes -> re-sent on next cadence tick.
	w.ObserveServer(&packet.UpdateAttributes{
		EntityRuntimeID: 10,
		Attributes:      []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 8}}},
	})
	for i := 0; i < 5; i++ {
		_ = m.OnTick(ctx, w)
	}
	shapes := nametagsCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 {
		t.Fatalf("health update sent %d shapes, want 1", len(shapes))
	}
	if got := shapes[0].ExtraShapeData.(*protocol.TextShape).Text; got != "Steve §c8❤§r §710m" {
		t.Fatalf("updated text = %q, want %q", got, "Steve §c8❤§r §710m")
	}

	// Remove entity -> sends removal.
	ctx.toClient = nil
	w.ObserveServer(&packet.RemoveActor{EntityUniqueID: 10})
	for i := 0; i < 5; i++ {
		_ = m.OnTick(ctx, w)
	}
	shapes = nametagsCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != nametagsShapeID(10) {
		t.Fatalf("expected removal for rt=10, got %#v", shapes)
	}
	if _, hasType := shapes[0].Type.Value(); hasType {
		t.Fatalf("removal must have unset Type")
	}

	// Re-spawn, draw, OnDisable removes.
	spawnPlayer(w, 10, "Steve", mgl32.Vec3{10, 64 + EyeHeight, 0})
	for i := 0; i < 5; i++ {
		_ = m.OnTick(ctx, w)
	}
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	if len(nametagsCollectShapes(t, ctx.toClient)) != 1 {
		t.Fatalf("OnDisable did not remove active nametag")
	}

	// ChangeDimension clears internal state without sending removals.
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionEnd}
	w.ObserveServer(cd)
	m.OnServerPacket(ctx, w, cd)
	_ = m.OnDisable(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected 0 packets after ChangeDimension + OnDisable, got %d", len(ctx.toClient))
	}
}

func TestNametagsAttachedDynamicHeightAndUnattachedFallback(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewNametags()
	m.who.hostile.Value = true

	// Attached enderman (2.9 + 0.45 = 3.35) and unattached spider (UniqueID=0, world Y = 64 + 0.9 + 0.45 = 65.35).
	spawnMob(w, 20, "minecraft:enderman", mgl32.Vec3{5, 64, 0})
	w.Entities[99] = &Entity{RuntimeID: 99, UniqueID: 0, Type: "minecraft:spider", Pos: mgl32.Vec3{8, 64, 0}}

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	byID := map[uint64]protocol.PrimitiveShape{}
	for _, s := range nametagsCollectShapes(t, ctx.toClient) {
		byID[s.NetworkID] = s
	}
	eLoc, _ := byID[nametagsShapeID(20)].Location.Value()
	if eLoc.Sub(mgl32.Vec3{0, 3.35, 0}).Len() > 0.001 {
		t.Fatalf("enderman label offset = %v, want (0, 3.35, 0)", eLoc)
	}
	sSh := byID[nametagsShapeID(99)]
	if _, hasAtt := sSh.AttachedToEntityID.Value(); hasAtt {
		t.Fatalf("UniqueID=0 entity must use unattached world coordinates")
	}
	sLoc, _ := sSh.Location.Value()
	if sLoc.Sub(mgl32.Vec3{8, 65.35, 0}).Len() > 0.001 {
		t.Fatalf("unattached spider label pos = %v, want (8, 65.35, 0)", sLoc)
	}

	// Attached enderman moving slightly horizontally (same distance bucket) emits zero packets.
	ctx.toClient = nil
	w.ObserveServer(&packet.MoveActorAbsolute{EntityRuntimeID: 20, Position: mgl32.Vec3{5, 64, 0.5}})
	for range nametagsCadence {
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected 0 packets when attached entity moves in same distance bucket, got %d", len(ctx.toClient))
	}
}
