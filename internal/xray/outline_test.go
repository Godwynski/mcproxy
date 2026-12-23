package xray

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// buildPalettedLayer builds a Bedrock network-paletted 16x16x16 storage layer where
// placements maps local (lx, ly, lz) -> palette index (default 0).
func buildPalettedLayer(bits int, palette []uint32, placements map[[3]int]int) []byte {
	var b bytes.Buffer
	b.WriteByte(byte(bits<<1 | 1))
	if bits > 0 {
		perWord := 32 / bits
		words := (4096 + perWord - 1) / perWord
		raw := make([]uint32, words)
		for pos, pIdx := range placements {
			lx, ly, lz := pos[0], pos[1], pos[2]
			idx := (lx << 8) | (lz << 4) | ly
			wIdx := idx / perWord
			shift := uint((idx % perWord) * bits)
			raw[wIdx] |= uint32(pIdx) << shift
		}
		for _, w := range raw {
			var tmp [4]byte
			binary.LittleEndian.PutUint32(tmp[:], w)
			b.Write(tmp[:])
		}
		protocol.WriteVarint32(&b, int32(len(palette)))
	}
	for _, id := range palette {
		protocol.WriteVarint32(&b, int32(id))
	}
	return b.Bytes()
}

func roundTripPrimitiveShapes(t *testing.T, pk *packet.PrimitiveShapes) *packet.PrimitiveShapes {
	t.Helper()
	var buf bytes.Buffer
	w := protocol.NewWriter(&buf, 0)
	pk.Marshal(w)
	var decoded packet.PrimitiveShapes
	r := protocol.NewReader(&buf, 0, false)
	decoded.Marshal(r)
	if buf.Len() != 0 {
		t.Fatalf("PrimitiveShapes round-trip left %d unread bytes", buf.Len())
	}
	return &decoded
}

func TestNormalizeStyle(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", StyleOutline, true},
		{"both", StyleOutline, true}, // glass removed: old saved styles fall back to frames
		{"outline", StyleOutline, true},
		{"esp", StyleOutline, true},
		{"box", StyleOutline, true},
		{"boxes", StyleOutline, true},
		{"wireframe", StyleOutline, true},
		{"glass", StyleOutline, true},
		{"invalid", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeStyle(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeStyle(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestScanSubChunkPayloadAndCoordinates(t *testing.T) {
	iron := Hash("minecraft:iron_ore", nil)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "south"})
	spawner := Hash("minecraft:mob_spawner", nil)
	planks := Hash("minecraft:cherry_planks", nil)

	// v9, 1 layer, 2-bit palette with diamond, iron, and chest at exact XZY coordinates.
	v9Payload := join(
		[]byte{9, 1, 0xFF}, // yIndex = -1
		buildPalettedLayer(2, []uint32{stone, diamond, iron, chest}, map[[3]int]int{
			{3, 5, 7}:   1,
			{15, 0, 15}: 2,
			{0, 12, 1}:  3,
		}),
	)
	got, err := ScanSubChunkPayload(v9Payload, -2, -1, 3)
	if err != nil {
		t.Fatalf("ScanSubChunkPayload(v9): %v", err)
	}
	want := map[BlockCoord]TargetKind{
		{-29, -11, 55}: TargetDiamond,
		{-17, -16, 63}: TargetIron,
		{-32, -4, 49}:  TargetChest,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d targets (%+v), want %d", len(got), got, len(want))
	}
	for _, tb := range got {
		c := BlockCoord{tb.X, tb.Y, tb.Z}
		if want[c] != tb.Kind {
			t.Errorf("unexpected target at %+v: got kind %d, want %d", c, tb.Kind, want[c])
		}
	}

	// v1, 1-bit storage.
	v1Payload := join(
		[]byte{1},
		buildPalettedLayer(1, []uint32{stone, spawner}, map[[3]int]int{{2, 4, 6}: 1}),
	)
	gotV1, err := ScanSubChunkPayload(v1Payload, 1, 2, 0)
	if err != nil {
		t.Fatalf("ScanSubChunkPayload(v1): %v", err)
	}
	if len(gotV1) != 1 || gotV1[0] != (TargetBlock{X: 18, Y: 36, Z: 6, Kind: TargetSpawner}) {
		t.Fatalf("v1 scan = %+v", gotV1)
	}

	// v8, 2 layers: layer 0 has chest, layer 1 (waterlogging) has diamond (must be ignored).
	v8Payload := join(
		[]byte{8, 2},
		buildPalettedLayer(1, []uint32{stone, chest}, map[[3]int]int{{1, 1, 1}: 1}),
		buildPalettedLayer(1, []uint32{water, diamond}, map[[3]int]int{{2, 2, 2}: 1}),
	)
	gotV8, err := ScanSubChunkPayload(v8Payload, 0, 0, 0)
	if err != nil {
		t.Fatalf("ScanSubChunkPayload(v8): %v", err)
	}
	if len(gotV8) != 1 || gotV8[0] != (TargetBlock{X: 1, Y: 1, Z: 1, Kind: TargetChest}) {
		t.Fatalf("v8 scan = %+v", gotV8)
	}

	// 0-bit uniform target sub-chunk produces a single representative sample (never 4096).
	uniform := join([]byte{9, 1, 0x00}, buildPalettedLayer(0, []uint32{diamond}, nil))
	gotUniform, err := ScanSubChunkPayload(uniform, 0, 0, 0)
	if err != nil {
		t.Fatalf("ScanSubChunkPayload(0-bit): %v", err)
	}
	if len(gotUniform) != 1 || gotUniform[0] != (TargetBlock{X: 8, Y: 8, Z: 8, Kind: TargetDiamond}) {
		t.Fatalf("0-bit uniform scan = %+v", gotUniform)
	}

	// Fast-path: no matching blocks in palette returns nil.
	empty := join([]byte{9, 1, 0x00}, buildPalettedLayer(1, []uint32{stone, planks}, map[[3]int]int{{0, 0, 0}: 1}))
	gotEmpty, err := ScanSubChunkPayload(empty, 0, 0, 0)
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("non-target sub-chunk returned (%+v, %v), want empty", gotEmpty, err)
	}
}

func TestScanLevelChunkPayloadMultiSubChunk(t *testing.T) {
	debris := Hash("minecraft:ancient_debris", nil)
	ender := Hash("minecraft:ender_chest", map[string]any{"minecraft:cardinal_direction": "west"})
	coal := Hash("minecraft:coal_ore", nil)

	subNeg2 := join(
		[]byte{9, 1, 0xFE},
		buildPalettedLayer(1, []uint32{stone, debris}, map[[3]int]int{{4, 3, 2}: 1}),
	)
	subPos4 := join(
		[]byte{9, 1, byte(int8(4))},
		buildPalettedLayer(2, []uint32{stone, ender, coal}, map[[3]int]int{
			{0, 1, 2}: 1,
			{7, 8, 9}: 2,
		}),
	)
	payload := append(subNeg2, subPos4...)
	payload = append(payload, 0xAA, 0xBB) // trailing biome bytes

	got, err := ScanLevelChunkPayload(payload, packet.DimensionOverworld, 5, -3, 2)
	if err != nil {
		t.Fatalf("ScanLevelChunkPayload: %v", err)
	}
	kNeg2 := SubChunkKey{Dimension: packet.DimensionOverworld, X: 5, Y: -2, Z: -3}
	kPos4 := SubChunkKey{Dimension: packet.DimensionOverworld, X: 5, Y: 4, Z: -3}
	if len(got[kNeg2]) != 1 || got[kNeg2][0] != (TargetBlock{X: 84, Y: -29, Z: -46, Kind: TargetAncientDebris}) {
		t.Fatalf("subY=-2 targets = %+v", got[kNeg2])
	}
	if len(got[kPos4]) != 2 {
		t.Fatalf("subY=4 targets = %+v, want 2", got[kPos4])
	}
}

func TestOutlineTrackerSyncClusteringFilteringDiffsAndWireRoundTrip(t *testing.T) {
	c := NewChunkCache(16)
	iron := Hash("minecraft:iron_ore", nil)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})

	// Near sub-chunk (0, 1, 0): blocks y=16..31.
	// - Adjacent 2-block diamond vein at (10, 20, 10) and (11, 20, 10)
	// - Iron ore at (12, 20, 12) (should be filtered out by diamond-only filter)
	// - Chest at (8, 20, 8) (containers stay visible regardless of ore filter)
	nearRaw := join(
		[]byte{9, 1, 0x01},
		buildPalettedLayer(2, []uint32{stone, diamond, iron, chest}, map[[3]int]int{
			{10, 4, 10}: 1,
			{11, 4, 10}: 1,
			{12, 4, 12}: 2,
			{8, 4, 8}:   3,
		}),
	)
	// Far sub-chunk (6, 1, 6): x=96..111, z=96..111 -> outside DefaultOutlineRadius (36).
	farRaw := join(
		[]byte{9, 1, 0x01},
		buildPalettedLayer(1, []uint32{stone, diamond}, map[[3]int]int{{4, 4, 4}: 1}),
	)

	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 1, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(nearRaw)},
			{Offset: protocol.SubChunkOffset{6, 0, 6}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(farRaw)},
		},
	})

	diamondOnly, err := NewFilter(Config{Preset: PresetCustom, SelectedOres: map[string]bool{"diamond": true}})
	if err != nil {
		t.Fatal(err)
	}

	tracker := NewOutlineTracker()
	// Place viewer diagonally at (6, 22, 6): chest (8,20,8) & diamond1 (10,20,10) show 3 front faces each,
	// while adjacent diamond2 (11,20,10) culls its shared -X seam face against diamond1 -> 2 front faces (8 total).
	pks := tracker.Sync(c, diamondOnly, packet.DimensionOverworld, 6, 22, 6)
	if len(pks) == 0 {
		t.Fatal("expected PrimitiveShapes packets from initial Sync")
	}

	var boxes []protocol.PrimitiveShape
	var labels []protocol.PrimitiveShape
	var frames []protocol.PrimitiveShape
	for _, rawPk := range pks {
		ps, ok := rawPk.(*packet.PrimitiveShapes)
		if !ok {
			t.Fatalf("expected *packet.PrimitiveShapes, got %T", rawPk)
		}
		decoded := roundTripPrimitiveShapes(t, ps)
		for _, sh := range decoded.Shapes {
			typ, hasType := sh.Type.Value()
			if !hasType {
				t.Fatalf("unexpected removal on initial sync: %+v", sh)
			}
			switch typ {
			case protocol.PrimitiveShapeBox:
				boxes = append(boxes, sh)
			case protocol.PrimitiveShapeText:
				if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && ts.Text == blockFrameText {
					frames = append(frames, sh)
				} else {
					labels = append(labels, sh)
				}
			default:
				t.Fatalf("unexpected shape type %d", typ)
			}
		}
	}

	if len(boxes) != 3 {
		t.Fatalf("got %d boxes, want 3 (2 diamond + 1 chest, excluding iron and far diamond)", len(boxes))
	}
	for _, bx := range boxes {
		extra, ok := bx.ExtraShapeData.(*protocol.BoxShape)
		if !ok || extra.BoxBound != (mgl32.Vec3{1.01, 1.01, 1.01}) {
			t.Fatalf("unexpected BoxShape extra data: %#v", bx.ExtraShapeData)
		}
	}
	if len(frames) != 8 {
		t.Fatalf("got %d through-wall faces, want 8 (3 chest + 3 diamond1 + 2 diamond2 with -X seam culled)", len(frames))
	}
	for _, bx := range boxes {
		loc, _ := bx.Location.Value()
		col, _ := bx.Colour.Value()
		coordMask := bx.NetworkID & 0x0000FFFFFFFFFFFF
		matched := 0
		for _, fr := range frames {
			if (fr.NetworkID & 0x0000FFFFFFFFFFFF) != coordMask {
				continue
			}
			floc, _ := fr.Location.Value()
			fcol, _ := fr.Colour.Value()
			ts := fr.ExtraShapeData.(*protocol.TextShape)
			if dist := faceMiddle(fr).Sub(loc).Len(); dist < 0.49 || dist > 0.51 {
				t.Fatalf("face at %v distance from box %v = %v, want ~%v", floc, loc, dist, BlockFaceOffset)
			}
			if fcol != col {
				t.Fatalf("face at %v color = %v, want %v", floc, fcol, col)
			}
			if ts.DepthTest {
				t.Fatalf("face at %v is depth-tested; it must render through walls", floc)
			}
			if !ts.UseRotation {
				t.Fatalf("face at %v must have UseRotation=true", floc)
			}
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
				t.Fatalf("face at %v background = %v (ok=%v), want transparent A=0", floc, bg, ok)
			}
			if sc, _ := fr.Scale.Value(); sc != blockFrameScale {
				t.Fatalf("face scale = %v, want %v", sc, blockFrameScale)
			}
			matched++
		}
		wantFaces := 3
		if loc.X() == 11.5 {
			wantFaces = 2 // adjacent diamond2 culls shared -X seam against diamond1
		}
		if matched != wantFaces {
			t.Fatalf("got %d through-wall faces for box at %v, want %d", matched, loc, wantFaces)
		}
	}
	if len(labels) != 2 {
		t.Fatalf("got %d vein labels, want 2 (Diamond x2 + Chest)", len(labels))
	}
	foundDiamondLabel := false
	foundChestLabel := false
	for _, lb := range labels {
		extra, ok := lb.ExtraShapeData.(*protocol.TextShape)
		if !ok {
			t.Fatalf("expected *protocol.TextShape, got %T", lb.ExtraShapeData)
		}
		if extra.DepthTest {
			t.Fatalf("through-wall label %q must have DepthTest=false", extra.Text)
		}
		loc, _ := lb.Location.Value()
		if extra.Text == "Diamond x2" {
			foundDiamondLabel = true
			if loc != (mgl32.Vec3{11.0, 20.5, 10.5}) {
				t.Fatalf("Diamond x2 label center = %v, want [11 20.5 10.5]", loc)
			}
		} else if extra.Text == "Chest" {
			foundChestLabel = true
			if loc != (mgl32.Vec3{8.5, 20.5, 8.5}) {
				t.Fatalf("Chest label center = %v, want [8.5 20.5 8.5]", loc)
			}
		}
	}
	if !foundDiamondLabel || !foundChestLabel {
		t.Fatalf("missing expected labels: diamond=%v chest=%v", foundDiamondLabel, foundChestLabel)
	}

	// Second Sync with no changes emits zero packets.
	if diff := tracker.Sync(c, diamondOnly, packet.DimensionOverworld, 6, 22, 6); len(diff) != 0 {
		t.Fatalf("expected 0 packets on unchanged Sync, got %d", len(diff))
	}

	// Mine one diamond block at (10, 20, 10) -> must emit removals (LastShape) + updated single "Diamond" label.
	c.Observe(&packet.UpdateBlock{
		Position:          protocol.BlockPos{10, 20, 10},
		NewBlockRuntimeID: stone,
		Layer:             0,
	})
	minePks := tracker.Sync(c, diamondOnly, packet.DimensionOverworld, 6, 22, 6)
	if len(minePks) == 0 {
		t.Fatal("expected diff packets after mining diamond block")
	}
	removals := 0
	updatedSingleDiamond := false
	for _, rawPk := range minePks {
		decoded := roundTripPrimitiveShapes(t, rawPk.(*packet.PrimitiveShapes))
		for _, sh := range decoded.Shapes {
			typ, hasType := sh.Type.Value()
			if !hasType {
				removals++
				continue
			}
			if typ == protocol.PrimitiveShapeText {
				if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && ts.Text == "Diamond" {
					updatedSingleDiamond = true
				}
			}
		}
	}
	if removals < 4 || !updatedSingleDiamond {
		t.Fatalf("after mining 1 of 2 diamonds: removals=%d (want >=4 for box+3 faces), updatedSingleDiamond=%v", removals, updatedSingleDiamond)
	}
	// 2 boxes + 2 labels + 6 through-wall faces (3 per box) = 10 active shapes.
	if tracker.ActiveCount() != 10 {
		t.Fatalf("ActiveCount = %d, want 10 (2 boxes + 2 labels + 6 faces)", tracker.ActiveCount())
	}

	// Switching dimension clears all Overworld shapes cleanly and round-trips wire format.
	dimPks := tracker.Sync(c, diamondOnly, packet.DimensionNether, 0, 64, 0)
	dimRemovals := 0
	for _, rawPk := range dimPks {
		decoded := roundTripPrimitiveShapes(t, rawPk.(*packet.PrimitiveShapes))
		for _, sh := range decoded.Shapes {
			if _, hasType := sh.Type.Value(); !hasType {
				dimRemovals++
			}
		}
	}
	if dimRemovals != 10 || tracker.ActiveCount() != 0 {
		t.Fatalf("dimension change removed %d shapes (active=%d), want 10 removed and 0 active", dimRemovals, tracker.ActiveCount())
	}

	// Re-sync in Overworld then Clear() must remove everything cleanly.
	_ = tracker.Sync(c, diamondOnly, packet.DimensionOverworld, 6, 22, 6)
	if tracker.ActiveCount() != 10 {
		t.Fatalf("re-synced ActiveCount = %d, want 10", tracker.ActiveCount())
	}
	clearPks := tracker.Clear()
	clearRemovals := 0
	for _, rawPk := range clearPks {
		decoded := roundTripPrimitiveShapes(t, rawPk.(*packet.PrimitiveShapes))
		clearRemovals += len(decoded.Shapes)
	}
	if clearRemovals != 10 || tracker.ActiveCount() != 0 {
		t.Fatalf("Clear() emitted %d removals (active=%d), want 10 and 0", clearRemovals, tracker.ActiveCount())
	}
}

func TestOutlineTrackerCapsFramesButNotBoxes(t *testing.T) {
	c := NewChunkCache(16)
	// Five separated diamond blocks at increasing distance from the player at (0,20,0).
	xs := []int{2, 5, 8, 11, 14}
	placements := map[[3]int]int{}
	for _, x := range xs {
		placements[[3]int{x, 4, 0}] = 1
	}
	raw := join([]byte{9, 1, 0x01}, buildPalettedLayer(1, []uint32{stone, diamond}, placements))
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 1, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(raw)},
		},
	})
	f, err := NewFilter(Config{Preset: PresetCustom, SelectedOres: map[string]bool{"diamond": true}})
	if err != nil {
		t.Fatal(err)
	}

	tracker := NewOutlineTracker()
	tracker.maxFrames = 2
	// Viewer at (0, 22, -2) sees 3 front faces on each block (dx<0, dy>1, dz<0).
	pks := tracker.Sync(c, f, packet.DimensionOverworld, 0, 22, -2)

	var boxes, frames []protocol.PrimitiveShape
	for _, rawPk := range pks {
		for _, sh := range roundTripPrimitiveShapes(t, rawPk.(*packet.PrimitiveShapes)).Shapes {
			typ, _ := sh.Type.Value()
			if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && ts.Text == blockFrameText {
				frames = append(frames, sh)
			} else if typ == protocol.PrimitiveShapeBox {
				boxes = append(boxes, sh)
			}
		}
	}
	if len(boxes) != len(xs) {
		t.Fatalf("got %d boxes, want all %d (frame cap must not limit boxes)", len(boxes), len(xs))
	}
	if len(frames) != 6 {
		t.Fatalf("got %d face shapes, want 6 (maxFrames=2 * 3 faces)", len(frames))
	}
	// The faces must belong to the nearest two blocks (x=2 -> 2.5±0.502, x=5 -> 5.5±0.502).
	for _, fr := range frames {
		loc, _ := fr.Location.Value()
		nearTwo := loc.X() >= 1.9 && loc.X() <= 3.1
		nearFive := loc.X() >= 4.9 && loc.X() <= 6.1
		if !nearTwo && !nearFive {
			t.Fatalf("face at x=%v, want near x=2.5 or x=5.5", loc.X())
		}
		if ts := fr.ExtraShapeData.(*protocol.TextShape); ts.DepthTest || !ts.UseRotation {
			t.Fatalf("face must have DepthTest=false and UseRotation=true")
		}
	}
	if got := tracker.ActiveCount(); got < len(boxes)+len(frames) {
		t.Fatalf("ActiveCount = %d, want >= %d", got, len(boxes)+len(frames))
	}
}

func TestOutlineTrackerSearchFilter(t *testing.T) {
	c := NewChunkCache(16)
	spawner := Hash("minecraft:mob_spawner", nil)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	raw := join([]byte{9, 1, 0x01}, buildPalettedLayer(2, []uint32{stone, diamond, spawner, chest}, map[[3]int]int{
		{2, 4, 2}: 1, // diamond at (2,20,2)
		{4, 4, 4}: 2, // spawner at (4,20,4)
		{6, 4, 6}: 3, // chest at (6,20,6)
	}))
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 1, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(raw)},
		},
	})

	searchSpawner, err := NewFilter(Config{Preset: PresetCustom, SearchBlock: "spawner"})
	if err != nil {
		t.Fatal(err)
	}
	tracker := NewOutlineTracker()
	pks := tracker.Sync(c, searchSpawner, packet.DimensionOverworld, 1, 22, 1)
	var frames []mgl32.Vec3
	for _, rawPk := range pks {
		for _, sh := range roundTripPrimitiveShapes(t, rawPk.(*packet.PrimitiveShapes)).Shapes {
			if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && ts.Text == blockFrameText {
				frames = append(frames, faceMiddle(sh))
			}
		}
	}
	if len(frames) != 3 {
		t.Fatalf("search spawner face count = %d (%v), want 3 faces around (4.5, 20.5, 4.5)", len(frames), frames)
	}
	center := mgl32.Vec3{4.5, 20.5, 4.5}
	for _, loc := range frames {
		if loc.Sub(center).Len() > 0.55 {
			t.Fatalf("face %v not attached to spawner center %v", loc, center)
		}
	}
}

func TestResolveBlockHashesCoversStatesAndRefusesUnknownNames(t *testing.T) {
	// A bell always carries states on the wire, so its bare name hash matches nothing.
	bells := ResolveBlockHashes("bell")
	if len(bells) < 2 {
		t.Fatalf("bell resolved to %d IDs, want every state", len(bells))
	}
	for h := range bells {
		if name, ok := BlockName(h); !ok || name != "minecraft:bell" {
			t.Fatalf("bell includes %q", name)
		}
	}
	for _, q := range []string{"", "no_such_block", "minecraft:nope"} {
		if got := ResolveBlockHashes(q); len(got) != 0 {
			t.Errorf("ResolveBlockHashes(%q) = %d IDs, want none", q, len(got))
		}
	}
}

func TestResolveBlockHashesLavaAndBlocksMatchingWithID(t *testing.T) {
	lava0 := Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})
	flow5 := Hash("minecraft:flowing_lava", map[string]any{"liquid_depth": int32(5)})
	if !IsLavaID(lava0) || !IsLavaID(flow5) || IsLavaID(stone) {
		t.Fatalf("IsLavaID failed: lava0=%v flow5=%v stone=%v", IsLavaID(lava0), IsLavaID(flow5), IsLavaID(stone))
	}
	if !IsLavaName("minecraft:lava") || !IsLavaName("flowing_lava") || IsLavaName("minecraft:netherrack") {
		t.Fatalf("IsLavaName unexpected result")
	}
	lavaSet := ResolveBlockHashes("lava")
	if !lavaSet[lava0] || !lavaSet[flow5] {
		t.Fatalf("ResolveBlockHashes(lava) missing still or flowing lava")
	}
	debrisSet := ResolveBlockHashes("debris")
	if !debrisSet[Hash("minecraft:ancient_debris", nil)] {
		t.Fatalf("ResolveBlockHashes(debris) missing ancient_debris")
	}
	chestSet := ResolveBlockHashes("chest")
	if !chestSet[Hash("minecraft:copper_chest", map[string]any{"minecraft:cardinal_direction": "north"})] {
		t.Fatalf("ResolveBlockHashes(chest) missing copper_chest")
	}

	c := NewChunkCache(16)
	raw := join([]byte{9, 1, 0x01}, buildPalettedLayer(2, []uint32{stone, lava0, flow5}, map[[3]int]int{
		{1, 2, 3}: 1,
		{4, 5, 6}: 2,
	}))
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionNether,
		Position:  protocol.SubChunkPos{0, 1, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(raw)},
		},
	})
	hits := c.BlocksMatchingWithIDNear(packet.DimensionNether, 2, 18, 4, 16, IsLavaID)
	if len(hits) != 2 {
		t.Fatalf("got %d lava hits, want 2", len(hits))
	}
	seenIDs := map[uint32]bool{}
	for _, h := range hits {
		seenIDs[h.ID] = true
	}
	if !seenIDs[lava0] || !seenIDs[flow5] {
		t.Fatalf("hits missing expected IDs: %+v", hits)
	}
}

// faceMiddle is where the middle of a drawn face shows up: the game puts the first of its 3 lines on the
// location, half a block "above" the middle (on the top and bottom faces "up" runs along Z).
func faceMiddle(sh protocol.PrimitiveShape) mgl32.Vec3 {
	loc, _ := sh.Location.Value()
	rot, _ := sh.Rotation.Value()
	if rot.X() != 0 {
		return loc.Sub(mgl32.Vec3{0, 0, 0.5 * rot.X() / 90})
	}
	return loc.Sub(mgl32.Vec3{0, 0.5, 0})
}

// Minecraft puts a text's first line on its location and the rest below, so a 3-line frame placed on the middle of
// a block shows half a block too low (on the top and bottom faces: half a block too far north or south).
func TestThroughWallFramesAreLiftedOntoTheBlock(t *testing.T) {
	mid := mgl32.Vec3{5.5, 64.5, 5.5}
	at := func(sh protocol.PrimitiveShape) mgl32.Vec3 {
		loc, ok := sh.Location.Value()
		if !ok {
			t.Fatal("shape without a location")
		}
		return loc.Sub(mid)
	}
	want := [6]mgl32.Vec3{
		{0, 0.5, BlockFaceOffset}, {0, 0.5, -BlockFaceOffset},
		{BlockFaceOffset, 0.5, 0}, {-BlockFaceOffset, 0.5, 0},
		{0, BlockFaceOffset, 0.5}, {0, -BlockFaceOffset, -0.5},
	}
	faces := VisibleBlockFaces(0, 0, 0, 5, 64, 5, 0, true)
	if len(faces) != 6 {
		t.Fatalf("got %d faces", len(faces))
	}
	for _, f := range faces {
		got := at(MakeBlockFaceShape(1, 0, mid.Add(f.Offset), f.Rotation, color.RGBA{}, 48))
		if got.Sub(want[f.Index]).Len() > 0.001 {
			t.Errorf("face %d starts at %v from the block's middle, want %v", f.Index, got, want[f.Index])
		}
	}
	if got := at(MakeBlockHollowFrameShape(1, 0, mid, color.RGBA{}, 48)); got.Sub(mgl32.Vec3{0, 0.5, 0}).Len() > 0.001 {
		t.Errorf("far frame starts at %v from the block's middle", got)
	}
}

func TestVisibleBlockFacesFrontFaceAndNeighborCulling(t *testing.T) {
	// Eye strictly inside block (5,64,5) -> 0 faces (never blind the viewer).
	if got := VisibleBlockFaces(5.5, 64.5, 5.5, 5, 64, 5, 0, false); len(got) != 0 {
		t.Fatalf("eye inside block got %d faces, want 0", len(got))
	}
	// Eye straight down a 1x1 tunnel aligned in Y and Z -> only 1 face (-X).
	faces := VisibleBlockFaces(1.5, 64.5, 5.5, 5, 64, 5, 0, false)
	if len(faces) != 1 || faces[0].Index != 3 {
		t.Fatalf("tunnel straight ahead faces = %+v, want single -X (idx 3)", faces)
	}
	// Corner view -> 3 front faces (-X idx 3, +Y idx 4, -Z idx 1); hiding -X leaves 2.
	faces = VisibleBlockFaces(1.5, 66.5, 1.5, 5, 64, 5, FaceNegX, false)
	if len(faces) != 2 {
		t.Fatalf("corner minus hidden -X got %d faces, want 2", len(faces))
	}
	for _, f := range faces {
		if f.Index == 3 {
			t.Fatalf("hidden -X face was emitted")
		}
	}
	// allSix with 2 hidden faces emits 4 exposed faces.
	if got := VisibleBlockFaces(0, 0, 0, 5, 64, 5, FacePosX|FaceNegY, true); len(got) != 4 {
		t.Fatalf("allSix minus 2 hidden got %d, want 4", len(got))
	}
}

func TestOutlineTrackerDistanceLODAndPriorityOrdering(t *testing.T) {
	c := NewChunkCache(16)
	coal := Hash("minecraft:coal_ore", nil)
	// Place closer coal at (11,20,11) (~15.6m from 0,20,0, >10m prox) and far diamond at (25,20,25) (~35.4m >20m LOD & >32m BoxDist).
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{11, 20, 11}, NewBlockRuntimeID: coal})
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{25, 20, 25}, NewBlockRuntimeID: diamond})

	f, err := NewFilter(Config{Preset: PresetAll})
	if err != nil {
		t.Fatal(err)
	}
	tracker := NewOutlineTracker()
	tracker.radius = 48
	tracker.maxBoxes = 1 // tight cap: priority diamond must beat >10m coal!
	pks := tracker.Sync(c, f, packet.DimensionOverworld, 0, 20, 0)

	var shapes []protocol.PrimitiveShape
	for _, pk := range pks {
		shapes = append(shapes, roundTripPrimitiveShapes(t, pk.(*packet.PrimitiveShapes)).Shapes...)
	}
	// Diamond at ~35.4m (>20m LOD, >32m BoxDist, index 0 < maxFrames): 1 hollow frame (frameShapeNamespace),
	// 1 label ("Diamond"), and 1 BoxShape (because i < o.maxFrames) — ZERO rotated 3D face shapes!
	var rotatedFaces, hollowFrames, labels int
	for _, sh := range shapes {
		if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok {
			if ts.Text == blockFrameText {
				if ts.UseRotation {
					rotatedFaces++
				} else {
					hollowFrames++
				}
			} else if ts.Text == "Diamond" {
				labels++
			}
		}
	}
	if rotatedFaces != 0 || hollowFrames != 1 || labels != 1 {
		t.Fatalf("LOD/priority shapes: rotated=%d hollow=%d labels=%d, want 0/1/1", rotatedFaces, hollowFrames, labels)
	}
}
