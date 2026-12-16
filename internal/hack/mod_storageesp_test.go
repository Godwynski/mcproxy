package hack

import (
	"testing"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func storageespCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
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

func TestStorageESPBlockActorsColors3DFacesFiltersAndDisable(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.OnEnable(ctx, w)

	// Observe chest, barrel, shulker, ender chest, and an out-of-range chest via BlockActorData.
	m.OnServerPacket(ctx, w, &packet.BlockActorData{
		Position: protocol.BlockPos{4, 64, 0},
		NBTData:  map[string]any{"id": "Chest"},
	})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{
		Position: protocol.BlockPos{6, 64, 0},
		NBTData:  map[string]any{"id": "Barrel"},
	})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{
		Position: protocol.BlockPos{8, 64, 0},
		NBTData:  map[string]any{"id": "ShulkerBox"},
	})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{
		Position: protocol.BlockPos{10, 64, 0},
		NBTData:  map[string]any{"id": "EnderChest"},
	})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{
		Position: protocol.BlockPos{100, 64, 0}, // out of default range 32
		NBTData:  map[string]any{"id": "Chest"},
	})

	_ = m.OnTick(ctx, w) // tick 0 runs
	shapes := storageespCollectShapes(t, ctx.toClient)
	// Eye at (0, 65.62, 0), blocks at (4..10, 64, 0): pz=0 is in [0,1] -> 2 front faces (-X, +Y) + 1 box = 3 per block = 12.
	if len(shapes) != 12 {
		t.Fatalf("got %d shapes, want 12 (4 storage blocks * (1 box + 2 front faces))", len(shapes))
	}

	byID := map[uint64]protocol.PrimitiveShape{}
	for _, s := range shapes {
		byID[s.NetworkID] = s
		if typ, ok := s.Type.Value(); ok && typ == protocol.PrimitiveShapeText {
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if ts.DepthTest || !ts.UseRotation {
				t.Fatalf("StorageESP 3D face must have DepthTest=false and UseRotation=true: %+v", ts)
			}
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
				t.Fatalf("StorageESP 3D face must have zero shading (A=0), got %v (ok=%v)", bg, ok)
			}
		}
	}
	checkColor := func(pos storageespPos, want any) {
		t.Helper()
		s, ok := byID[storageespShapeID(pos)]
		if !ok {
			t.Fatalf("missing box shape at %+v", pos)
		}
		if col, _ := s.Colour.Value(); col != want {
			t.Fatalf("pos %+v color = %v, want %v", pos, col, want)
		}
	}
	checkColor(storageespPos{4, 64, 0}, storageespColorChest)
	checkColor(storageespPos{6, 64, 0}, storageespColorBarrel)
	checkColor(storageespPos{8, 64, 0}, storageespColorShulker)
	checkColor(storageespPos{10, 64, 0}, storageespColorEnder)

	// Disable barrels -> barrel box + 2 front faces = 3 removals on next cadence tick.
	ctx.toClient = nil
	_ = m.barrels.Set("false")
	for range storageespCadence {
		_ = m.OnTick(ctx, w)
	}
	shapes = storageespCollectShapes(t, ctx.toClient)
	if len(shapes) != 3 {
		t.Fatalf("disabling barrels: got %d shapes, want 3 removals", len(shapes))
	}
	for _, s := range shapes {
		if _, hasType := s.Type.Value(); hasType {
			t.Fatalf("expected removal shape, got %+v", s)
		}
	}

	// OnDisable removes the remaining 3 blocks (9 removals).
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if got := len(storageespCollectShapes(t, ctx.toClient)); got != 9 {
		t.Fatalf("OnDisable sent %d removals, want 9", got)
	}
}

func TestStorageESPScanBlocksNearCopperChestHopperAndFurnace(t *testing.T) {
	w := testWorld()
	copperChestID := xray.Hash("minecraft:copper_chest", map[string]any{"minecraft:cardinal_direction": "north"})
	hopperID := xray.Hash("minecraft:hopper", map[string]any{"facing_direction": int32(0), "toggle_bit": false})
	furnaceID := xray.Hash("minecraft:furnace", map[string]any{"minecraft:cardinal_direction": "south"})

	hits := []BlockHit{
		{X: 3, Y: 64, Z: 0, ID: copperChestID},
		{X: 5, Y: 64, Z: 0, ID: hopperID},
		{X: 7, Y: 64, Z: 0, ID: furnaceID},
	}
	w.ScanBlocksNear = func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		var out []BlockHit
		for _, h := range hits {
			if match(h.ID) {
				out = append(out, h)
			}
		}
		return out
	}

	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.style.Set("frame")
	_ = m.hoppers.Set("true")
	_ = m.furnaces.Set("true")
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	shapes := storageespCollectShapes(t, ctx.toClient)
	// 3 storage blocks * (1 box + 1 hollow frame) = 6 shapes.
	if len(shapes) != 6 {
		t.Fatalf("ScanBlocksNear frame style: got %d shapes, want 6", len(shapes))
	}
	for _, s := range shapes {
		if typ, ok := s.Type.Value(); ok && typ == protocol.PrimitiveShapeText {
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
				t.Fatalf("frame style must have zero shading (A=0), got %v", bg)
			}
		}
	}
}

func TestStorageESPBlockScanAndBrokenBlockCleanup(t *testing.T) {
	w := testWorld()
	blocks := map[storageespPos]string{
		{3, 64, 0}:  "minecraft:trapped_chest",
		{-3, 64, 0}: "minecraft:red_shulker_box",
	}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[storageespPos{x, y, z}]; ok {
			return b, true
		}
		return "minecraft:air", true
	}

	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.walls.Set("false")
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	shapes := storageespCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("block scan: got %d boxes, want 2", len(shapes))
	}

	// Break the trapped_chest -> UpdateBlock + next tick removes its shape.
	ctx.toClient = nil
	delete(blocks, storageespPos{3, 64, 0})
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{3, 64, 0}})
	for range storageespCadence {
		_ = m.OnTick(ctx, w)
	}
	shapes = storageespCollectShapes(t, ctx.toClient)
	if len(shapes) != 1 || shapes[0].NetworkID != storageespShapeID(storageespPos{3, 64, 0}) {
		t.Fatalf("broken chest removal = %+v, want 1 removal", shapes)
	}
	if _, hasType := shapes[0].Type.Value(); hasType {
		t.Fatalf("expected removal shape with unset Type")
	}

	// ChangeDimension clears drawn state without sending removals.
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionNether, Position: mgl32.Vec3{0, 64, 0}}
	w.ObserveServer(cd)
	m.OnServerPacket(ctx, w, cd)
	_ = m.OnDisable(ctx, w)
	if len(ctx.toClient) != 0 {
		t.Fatalf("expected 0 packets after ChangeDimension + OnDisable, got %d", len(ctx.toClient))
	}
}

func TestStorageESPContainerOpenAndDisabled(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewStorageESP()
	mgr := NewManager(ctx, w, "", []Module{m})

	// While disabled, ContainerOpen is not processed by the module.
	mgr.HandleServer(&packet.ContainerOpen{
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: protocol.BlockPos{2, 64, 0},
	})
	if len(m.seen) != 0 {
		t.Fatalf("disabled StorageESP recorded %d containers", len(m.seen))
	}

	// Enable, observe ContainerOpen, tick -> draws chest (1 box + 2 front faces = 3 shapes).
	_ = mgr.SetEnabled("storageesp", true)
	ctx.toClient = nil
	mgr.HandleServer(&packet.ContainerOpen{
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: protocol.BlockPos{2, 64, 0},
	})
	_ = m.OnTick(ctx, w)
	if got := len(storageespCollectShapes(t, ctx.toClient)); got != 3 {
		t.Fatalf("ContainerOpen chest: got %d shapes, want 3 (1 box + 2 front faces)", got)
	}
}

func TestStorageESPDoubleChestNeighborCullingAndLOD(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0, 62 + EyeHeight, 0} // eye at (0, 63.62, 0)
	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.rangeS.Set("64")
	_ = m.OnEnable(ctx, w)

	// Double chest along X at (5,64,5) and (6,64,5): (6,64,5) has -X neighbor (5,64,5), so shared seam culled!
	// Far chest at (25,64,25): >20m LOD (billboard frame), >32m BoxDist (no box).
	m.OnServerPacket(ctx, w, &packet.BlockActorData{Position: protocol.BlockPos{5, 64, 5}, NBTData: map[string]any{"id": "Chest"}})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{Position: protocol.BlockPos{6, 64, 5}, NBTData: map[string]any{"id": "Chest"}})
	m.OnServerPacket(ctx, w, &packet.BlockActorData{Position: protocol.BlockPos{25, 64, 25}, NBTData: map[string]any{"id": "Chest"}})

	_ = m.OnTick(ctx, w)
	shapes := storageespCollectShapes(t, ctx.toClient)

	chest5Box := storageespShapeID(storageespPos{5, 64, 5})
	chest6Box := storageespShapeID(storageespPos{6, 64, 5})
	chestFarBox := storageespShapeID(storageespPos{25, 64, 25})

	var faces5, faces6, farFrames, farRotated int
	for _, s := range shapes {
		switch s.NetworkID {
		case storageespWallID(chestFarBox):
			farFrames++
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if ts.UseRotation {
				t.Fatalf("far chest billboard frame must have UseRotation=false")
			}
		case chestFarBox:
			t.Fatalf("far chest beyond BoxDist (35.4m > 32m) must not emit occluded BoxShape")
		}
		for f := uint8(0); f < 6; f++ {
			switch s.NetworkID {
			case storageespFaceID(chest5Box, f):
				faces5++
			case storageespFaceID(chest6Box, f):
				if f == 3 {
					t.Fatalf("shared -X seam face between double chest halves must be culled")
				}
				faces6++
			case storageespFaceID(chestFarBox, f):
				farRotated++
			}
		}
	}
	if faces5 != 3 || faces6 != 2 || farFrames != 1 || farRotated != 0 {
		t.Fatalf("double chest + LOD counts: faces5=%d faces6=%d farFrames=%d farRotated=%d, want 3/2/1/0",
			faces5, faces6, farFrames, farRotated)
	}
}

func TestStorageESPLongRangeShowsFarChestAndThrottlesRescans(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0, 64 + EyeHeight, 0}
	chestID := xray.Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	var scans int
	var gotRadius float32
	w.ChunkRevision = func() uint64 { return 1 }
	w.ScanBlocksNear = func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		scans++
		gotRadius = radius
		if match(chestID) {
			return []BlockHit{{X: 300, Y: 64, Z: 0, ID: chestID}}
		}
		return nil
	}

	ctx := &fakeCtx{}
	m := NewStorageESP()
	if err := m.rangeS.Set("304"); err != nil || m.rangeS.Value != 304 {
		t.Fatalf("range 304 (19 chunks) rejected: err=%v value=%v", err, m.rangeS.Value)
	}
	_ = m.rangeS.Set("1000")
	if m.rangeS.Value > storageespMaxRange {
		t.Fatalf("range not clamped to max: %v", m.rangeS.Value)
	}
	_ = m.rangeS.Set("304")
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	if gotRadius != 304 {
		t.Fatalf("scan radius = %v, want 304", gotRadius)
	}
	if len(storageespCollectShapes(t, ctx.toClient)) == 0 {
		t.Fatal("chest 300 blocks away produced no shapes at range 304")
	}

	// Range 304 rescans every 19 blocks: a 5-block step reuses the scan, a 20-block step rescans.
	step := func(dx float32) {
		w.Self.Pos = w.Self.Pos.Add(mgl32.Vec3{dx, 0, 0})
		for range storageespCadence {
			_ = m.OnTick(ctx, w)
		}
	}
	step(5)
	if scans != 1 {
		t.Fatalf("5-block move rescanned at range 304: scans=%d", scans)
	}
	step(15)
	if scans != 2 {
		t.Fatalf("20-block move did not rescan: scans=%d", scans)
	}
}
