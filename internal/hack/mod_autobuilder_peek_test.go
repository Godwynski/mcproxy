package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// peekJob configures a job for a structure whose palette is [air, cobblestone]: voxel value
// 0 is authored air, 1 is cobblestone, and an absent voxel is structure void.
func peekJob(t *testing.T, sx, sy, sz int32, voxels map[[3]int32]int32, anchor mcstructure.Pos) (*Manager, *fakeCtx, *World, *builderWorldGrid) {
	t.Helper()
	dir := t.TempDir()
	path := writeTestStructureFile(t, dir, "peek.mcstructure", sx, sy, sz,
		[]map[string]any{{"name": "minecraft:air"}, {"name": "minecraft:cobblestone"}}, voxels)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	entry, err := library.Import("peek.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	manager := NewManager(ctx, w, "", []Module{NewAutoBuilder()})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "peek.json")); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultBuilderConfig()
	cfg.StructureID = entry.ID
	cfg.Anchor = anchor
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	return manager, ctx, w, grid
}

// sentBlocks returns the last runtime ID sent to each position, and how many updates were sent.
func sentBlocks(ctx *fakeCtx) (map[mcstructure.Pos]uint32, int) {
	got := map[mcstructure.Pos]uint32{}
	n := 0
	for _, pk := range ctx.toClient {
		if ub, ok := pk.(*packet.UpdateBlock); ok {
			got[mcstructure.Pos{X: ub.Position.X(), Y: ub.Position.Y(), Z: ub.Position.Z()}] = ub.NewBlockRuntimeID
			n++
		}
	}
	return got, n
}

func togglePeek(t *testing.T, manager *Manager, ctx *fakeCtx) {
	t.Helper()
	ctx.toClient = nil
	if err := manager.BuilderControl(BuilderCommand{Action: "peek_solid"}); err != nil {
		t.Fatalf("peek_solid: %v", err)
	}
}

// Terrain inside the footprint used to hide the build: cells occupied by dirt were skipped
// and authored air left the hill standing. Peek must show both, and restore both.
func TestSolidPeekShowsBuildThroughTerrainAndRestoresIt(t *testing.T) {
	manager, ctx, _, grid := peekJob(t, 3, 2, 1, map[[3]int32]int32{
		{0, 0, 0}: 1, {1, 0, 0}: 1, {1, 1, 0}: 1, // cobblestone
		{2, 0, 0}: 0, {2, 1, 0}: 0, // authored air
		// {0, 1, 0} is structure void: outside the plan
	}, mcstructure.Pos{X: 10, Y: 64, Z: 0})
	dirt := grid.set(10, 64, 0, "minecraft:dirt", nil)          // terrain where cobblestone goes
	grid.set(12, 64, 0, "minecraft:dirt", nil)                  // terrain where the plan wants air
	grid.set(10, 65, 0, "minecraft:dirt", nil)                  // void cell: must stay untouched
	cobble := grid.set(11, 65, 0, "minecraft:cobblestone", nil) // already built
	air := builderAirHash

	togglePeek(t, manager, ctx)
	got, n := sentBlocks(ctx)
	want := map[mcstructure.Pos]uint32{
		{X: 10, Y: 64}: cobble, // shown through the dirt
		{X: 11, Y: 64}: cobble, // shown in open air (old behaviour)
		{X: 12, Y: 64}: air,    // dirt hidden so the build is visible
	}
	if n != len(want) {
		t.Fatalf("peek sent %d updates, want %d: %v", n, len(want), got)
	}
	for pos, id := range want {
		if got[pos] != id {
			t.Errorf("peek at %+v sent %d, want %d", pos, got[pos], id)
		}
	}
	if got := manager.BuilderStatus().Peeking; !got {
		t.Fatal("peek not active")
	}

	togglePeek(t, manager, ctx)
	got, n = sentBlocks(ctx)
	restore := map[mcstructure.Pos]uint32{{X: 10, Y: 64}: dirt, {X: 11, Y: 64}: air, {X: 12, Y: 64}: dirt}
	if n != len(restore) {
		t.Fatalf("clear sent %d updates, want %d: %v", n, len(restore), got)
	}
	for pos, id := range restore {
		if got[pos] != id {
			t.Errorf("clear at %+v restored %d, want %d", pos, got[pos], id)
		}
	}
}

// The test player stands at (0.5, 64, 0.5): authored air under their feet must not be
// hollowed out client-side, or they would fall through the ghost.
func TestSolidPeekKeepsGroundUnderPlayer(t *testing.T) {
	manager, ctx, _, grid := peekJob(t, 1, 1, 2, map[[3]int32]int32{{0, 0, 0}: 0, {0, 0, 1}: 1},
		mcstructure.Pos{X: 0, Y: 63, Z: 0})
	grid.set(0, 63, 0, "minecraft:stone", nil)

	togglePeek(t, manager, ctx)
	got, _ := sentBlocks(ctx)
	if _, touched := got[mcstructure.Pos{X: 0, Y: 63, Z: 0}]; touched {
		t.Fatalf("peek hollowed the block under the player: %v", got)
	}
	if _, drawn := got[mcstructure.Pos{X: 0, Y: 63, Z: 1}]; !drawn {
		t.Fatalf("peek skipped the cobblestone next to the player: %v", got)
	}
}

// Columns the proxy had not loaded yet when peek was turned on are drawn once they arrive.
func TestSolidPeekDrawsColumnsLoadedLater(t *testing.T) {
	manager, ctx, w, _ := peekJob(t, 1, 2, 1, map[[3]int32]int32{{0, 0, 0}: 1, {0, 1, 0}: 1},
		mcstructure.Pos{X: 40, Y: 64, Z: 0})
	loaded := false
	inner := w.BlockIDAt
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if x>>4 == 2 && !loaded {
			return 0, false
		}
		return inner(x, y, z)
	}

	togglePeek(t, manager, ctx)
	if got, n := sentBlocks(ctx); n != 0 {
		t.Fatalf("drew ghosts into an unloaded chunk: %v", got)
	}
	if ev := manager.BuilderStatus().Events; len(ev) == 0 || !strings.Contains(ev[len(ev)-1], "2 more once their chunks load") {
		t.Fatalf("peek event does not report the cells waiting for chunks: %v", ev)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "preview"}); err != nil {
		t.Fatal(err)
	}

	// A chunk elsewhere arrives: nothing to draw yet.
	ctx.toClient = nil
	manager.HandleServer(&packet.SubChunk{Dimension: 0, Position: protocol.SubChunkPos{0, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccessAllAir}}})
	manager.tickOnce()
	if _, n := sentBlocks(ctx); n != 0 {
		t.Fatalf("drew %d ghosts for an unrelated chunk", n)
	}

	// The build's column arrives.
	loaded = true
	ctx.toClient = nil
	manager.HandleServer(&packet.SubChunk{Dimension: 0, Position: protocol.SubChunkPos{2, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccessAllAir}}})
	manager.tickOnce()
	cobble := mcstructure.HashBlockState("minecraft:cobblestone", nil)
	got, n := sentBlocks(ctx)
	if n != 2 || got[mcstructure.Pos{X: 40, Y: 64}] != cobble || got[mcstructure.Pos{X: 40, Y: 65}] != cobble {
		t.Fatalf("after the column loaded got %d updates %v, want both cobblestone ghosts", n, got)
	}

	// Turning peek off restores the late-drawn cells too.
	togglePeek(t, manager, ctx)
	got, n = sentBlocks(ctx)
	if n != 2 || got[mcstructure.Pos{X: 40, Y: 64}] != builderAirHash {
		t.Fatalf("clear restored %d cells %v, want both back to air", n, got)
	}
}

// With strict states on (the default), a stair the game turned into a corner because of its
// neighbours is still the planned stair; a stair facing the wrong way is not.
func TestClassifyAcceptsNeighbourShapedStairsOnly(t *testing.T) {
	plan := mcstructure.PlacedBlock{Name: "minecraft:birch_stairs",
		States: map[string]any{"minecraft:corner": "none", "upside_down_bit": uint8(0), "weirdo_direction": int32(2)}}
	plan.ExactHash = mcstructure.HashBlockState(plan.Name, plan.States)
	corner := mcstructure.HashBlockState(plan.Name, map[string]any{"minecraft:corner": "outer_right", "upside_down_bit": uint8(0), "weirdo_direction": int32(2)})
	if got := classifyBuilderBlock(plan, corner, plan.Name, true); got != cellDone {
		t.Fatalf("corner-shaped stair classified %d, want done", got)
	}
	turned := mcstructure.HashBlockState(plan.Name, map[string]any{"minecraft:corner": "none", "upside_down_bit": uint8(0), "weirdo_direction": int32(0)})
	if got := classifyBuilderBlock(plan, turned, plan.Name, true); got != cellWrong {
		t.Fatalf("wrongly facing stair classified %d, want wrong", got)
	}
}
