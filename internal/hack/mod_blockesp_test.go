package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func blockespCollectShapes(t *testing.T, pks []packet.Packet) []protocol.PrimitiveShape {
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

func TestBlockESPLavaBoundaryCullingAndNetherSeaFilter(t *testing.T) {
	w := testWorld()
	w.Self.Dimension = packet.DimensionNether
	w.Self.Pos = mgl32.Vec3{0, 42 + EyeHeight, 0} // feet at Y=42 (>= 36 -> Nether lava sea <=31 skipped)

	lavaID := xray.Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})
	stoneID := xray.Hash("minecraft:netherrack", nil)

	worldBlocks := map[blockespCoord]uint32{}
	// 3x3x3 lava pocket around (6, 42, 0): 27 blocks total, 1 interior at (6, 42, 0), 26 boundary blocks.
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-1); dy <= 1; dy++ {
			for dz := int32(-1); dz <= 1; dz++ {
				worldBlocks[blockespCoord{6 + dx, 42 + dy, dz}] = lavaID
			}
		}
	}
	// Nether lava ocean block at Y=31 (should be skipped while player is at Y=42, shown when at Y=15).
	worldBlocks[blockespCoord{2, 31, 0}] = lavaID

	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if id, ok := worldBlocks[blockespCoord{x, y, z}]; ok {
			return id, true
		}
		return stoneID, true
	}
	w.ScanBlocksNear = func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		var out []BlockHit
		for c, id := range worldBlocks {
			if match(id) {
				out = append(out, BlockHit{X: c.x, Y: c.y, Z: c.z, ID: id})
			}
		}
		return out
	}

	ctx := &fakeCtx{}
	m := NewBlockESP()
	_ = m.chests.Set("false")
	_ = m.spawners.Set("false")
	_ = m.ores.Set("false")
	_ = m.lava.Set("true")
	_ = m.lavaSurfaceOnly.Set("true")
	_ = m.lavaSkipOcean.Set("true")
	_ = m.style.Set("3d")

	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)

	shapes := blockespCollectShapes(t, ctx.toClient)
	// 26 boundary lava blocks: interior (6,42,0) & sea (2,31,0) excluded, and interior/back faces culled.
	boxes := 0
	faces := 0
	interiorBoxID := blockespPackID(blockespBoxNS, packet.DimensionNether, 6, 42, 0)
	seaBoxID := blockespPackID(blockespBoxNS, packet.DimensionNether, 2, 31, 0)
	for _, s := range shapes {
		if s.NetworkID == interiorBoxID {
			t.Fatalf("interior lava block (6,42,0) must be culled when lava_surface_only=true")
		}
		if s.NetworkID == seaBoxID {
			t.Fatalf("Nether lava ocean block at Y=31 must be skipped when player feet Y=42")
		}
		typ, ok := s.Type.Value()
		if !ok {
			t.Fatalf("unexpected removal on initial tick")
		}
		switch typ {
		case protocol.PrimitiveShapeBox:
			boxes++
		case protocol.PrimitiveShapeText:
			faces++
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if ts.DepthTest {
				t.Fatalf("3D face must have DepthTest=false")
			}
			if !ts.UseRotation {
				t.Fatalf("3D face must have UseRotation=true")
			}
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 {
				t.Fatalf("3D face must have zero shading (A=0), got %v (ok=%v)", bg, ok)
			}
		}
	}
	if boxes != 26 || faces < 9 || faces >= 26*3 {
		t.Fatalf("got %d boxes and %d faces, want 26 boxes and 9 <= faces < %d (interior/backface culled)", boxes, faces, 26*3)
	}

	// Now strip-mine at Y=15 -> Nether lava ocean filter must NOT hide Y=31 lava.
	ctx.toClient = nil
	w.Self.Pos = mgl32.Vec3{0, 15 + EyeHeight, 0}
	for range blockespCadence {
		_ = m.OnTick(ctx, w)
	}
	foundSea := false
	for _, s := range blockespCollectShapes(t, ctx.toClient) {
		if s.NetworkID == seaBoxID {
			if _, ok := s.Type.Value(); ok {
				foundSea = true
			}
		}
	}
	if !foundSea {
		t.Fatalf("expected Y=31 lava to be shown when mining low at Y=15")
	}
}

func TestBlockESPCustomSelectionStylesCommandsAndCleanup(t *testing.T) {
	w := testWorld()
	obsidianID := xray.Hash("minecraft:obsidian", nil)
	chestID := xray.Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})

	hits := []BlockHit{
		{X: 4, Y: 64, Z: 0, ID: obsidianID},
		{X: 6, Y: 64, Z: 0, ID: chestID},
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
	m := NewBlockESP()
	_ = m.lava.Set("false")
	_ = m.spawners.Set("false")
	_ = m.ores.Set("false")
	_ = m.chests.Set("false")

	// Add custom block via .blockesp command.
	if err := m.HandleCommand(ctx, w, ".blockesp", []string{"add", "obsidian"}); err != nil {
		t.Fatalf(".blockesp add: %v", err)
	}
	if !strings.Contains(m.blocks.Value, "obsidian") {
		t.Fatalf("blocks setting = %q, want obsidian", m.blocks.Value)
	}
	status := func() string {
		ctx.said = nil
		_ = m.HandleCommand(ctx, w, ".blockesp", nil)
		return strings.Join(ctx.said, "")
	}
	if got := status(); !strings.HasSuffix(got, "blocks: obsidian") {
		t.Fatalf("status with one custom block: %q", got)
	}
	_ = m.ores.Set("true")
	if got := status(); !strings.HasSuffix(got, "blocks: ores, obsidian") {
		t.Fatalf("status with ores too: %q", got)
	}
	_ = m.ores.Set("false")

	// Style "cube" emits 1 box + 6 faces = 7 shapes for obsidian only (chest preset is off).
	if err := m.HandleCommand(ctx, w, ".blockesp", []string{"style", "cube"}); err != nil {
		t.Fatalf(".blockesp style: %v", err)
	}
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	shapes := blockespCollectShapes(t, ctx.toClient)
	if len(shapes) != 7 {
		t.Fatalf("cube style for 1 custom block: got %d shapes, want 7 (1 box + 6 faces)", len(shapes))
	}

	// Switch to "frame" style -> removes 6 faces, adds 1 hollow frame (box stays unchanged).
	ctx.toClient = nil
	_ = m.HandleCommand(ctx, w, ".blockesp", []string{"style", "frame"})
	_ = m.OnTick(ctx, w)
	shapes = blockespCollectShapes(t, ctx.toClient)
	removals, addedFrames := 0, 0
	for _, s := range shapes {
		if typ, ok := s.Type.Value(); !ok {
			removals++
		} else if typ == protocol.PrimitiveShapeText {
			addedFrames++
			ts := s.ExtraShapeData.(*protocol.TextShape)
			if bg, ok := ts.BackgroundColour.Value(); !ok || bg.A != 0 || ts.UseRotation {
				t.Fatalf("frame style must be zero-shading billboard, got %+v", ts)
			}
		}
	}
	if removals != 6 || addedFrames != 1 {
		t.Fatalf("switching cube->frame: got %d removals and %d added frames, want 6 and 1", removals, addedFrames)
	}

	// Enable chests via command -> chest appears too.
	ctx.toClient = nil
	_ = m.HandleCommand(ctx, w, ".blockesp", []string{"chests", "on"})
	_ = m.OnTick(ctx, w)
	shapes = blockespCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("enabling chests in frame style: got %d shapes, want 2 (chest box + frame)", len(shapes))
	}

	// Remove obsidian via command -> obsidian box + frame removed.
	ctx.toClient = nil
	_ = m.HandleCommand(ctx, w, ".blockesp", []string{"remove", "obsidian"})
	_ = m.OnTick(ctx, w)
	shapes = blockespCollectShapes(t, ctx.toClient)
	if len(shapes) != 2 {
		t.Fatalf("removing obsidian: got %d shapes, want 2 removals", len(shapes))
	}
	for _, s := range shapes {
		if _, ok := s.Type.Value(); ok {
			t.Fatalf("expected removal shape, got %+v", s)
		}
	}

	// OnDisable cleans up remaining chest (box + visible faces).
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if got := len(blockespCollectShapes(t, ctx.toClient)); got != 2 {
		t.Fatalf("OnDisable sent %d removals, want 2", got)
	}
}

func TestBlockESPPriorityLODScanCacheAndImmediateUpdateBlock(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0, 64 + EyeHeight, 0}

	coalID := xray.Hash("minecraft:coal_ore", nil)
	diamondID := xray.Hash("minecraft:diamond_ore", nil)
	stoneID := xray.Hash("minecraft:stone", nil)

	var rev uint64 = 1
	hits := []BlockHit{
		{X: 12, Y: 64, Z: 12, ID: coalID},    // ~17m, prio=3, close LOD
		{X: 25, Y: 64, Z: 25, ID: diamondID}, // ~35m (>20m LOD, >32m BoxDist), prio=0
	}
	scanCalls := 0
	w.ChunkRevision = func() uint64 { return rev }
	w.ScanBlocksNear = func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		scanCalls++
		var out []BlockHit
		for _, h := range hits {
			if match(h.ID) {
				out = append(out, h)
			}
		}
		return out
	}

	ctx := &fakeCtx{}
	m := NewBlockESP()
	_ = m.lava.Set("false")
	_ = m.chests.Set("false")
	_ = m.spawners.Set("false")
	_ = m.ores.Set("true")
	_ = m.rangeS.Set("64")
	_ = m.maxBlocks.Set("10")
	_ = m.style.Set("3d")

	// Tight budget test: with maxBlocks=1, priority 0 diamond beats closer >10m coal.
	m.maxBlocks.Value = 1
	_ = m.OnEnable(ctx, w)
	_ = m.OnTick(ctx, w)
	if scanCalls != 1 {
		t.Fatalf("expected 1 scan call, got %d", scanCalls)
	}
	shapes := blockespCollectShapes(t, ctx.toClient)
	// Far diamond (>20m LOD, >32m BoxDist) should emit 1 billboard hollow frame and 0 BoxShape/rotated faces.
	if len(shapes) != 1 || shapes[0].NetworkID != blockespPackID(blockespFrameNS, w.Self.Dimension, 25, 64, 25) {
		t.Fatalf("expected 1 far billboard frame for priority diamond, got %+v", shapes)
	}
	if ts := shapes[0].ExtraShapeData.(*protocol.TextShape); ts.UseRotation {
		t.Fatalf("far LOD (>20m) frame must be billboard (UseRotation=false)")
	}

	// Stationary player & unchanged ChunkRevision must NOT trigger ScanBlocksNear on next cadence cycle.
	ctx.toClient = nil
	for range blockespCadence {
		_ = m.OnTick(ctx, w)
	}
	if scanCalls != 1 {
		t.Fatalf("stationary unchanged tick should reuse scan cache (scanCalls=%d, want 1)", scanCalls)
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("stationary unchanged tick emitted %d packets, want 0", len(ctx.toClient))
	}

	// UpdateBlock removes the diamond immediately on the very next single OnTick (without waiting 6 cadence ticks).
	rev++
	hits = []BlockHit{{X: 12, Y: 64, Z: 12, ID: coalID}}
	_ = stoneID
	m.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{25, 64, 25}, NewBlockRuntimeID: stoneID, Layer: 0})
	_ = m.OnTick(ctx, w) // just 1 tick!
	if scanCalls != 2 {
		t.Fatalf("expected scan after ChunkRevision bump + UpdateBlock, got %d", scanCalls)
	}
	rmOrAdd := blockespCollectShapes(t, ctx.toClient)
	removedDiamond := false
	for _, s := range rmOrAdd {
		if s.NetworkID == blockespPackID(blockespFrameNS, w.Self.Dimension, 25, 64, 25) {
			if _, ok := s.Type.Value(); !ok {
				removedDiamond = true
			}
		}
	}
	if !removedDiamond {
		t.Fatalf("expected immediate removal of mined diamond on next tick, got %+v", rmOrAdd)
	}
}
