package hack

import (
	"os"
	"path/filepath"
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func writeBuilderUpload(t *testing.T, dir string) []byte {
	t.Helper()
	path := writeTestStructureFile(t, dir, "source.mcstructure", 1, 2, 1,
		[]map[string]any{{"name": "minecraft:air"}, {"name": "minecraft:cobblestone"}},
		map[[3]int32]int32{{0, 0, 0}: 1, {0, 1, 0}: 1})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBuilderSaysWhatItWaitsFor(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	entry, err := library.Import("wall.mcstructure", writeBuilderUpload(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		stock uint16
		x     int32
		waits string
	}{
		{"nothing to place", 0, 2, "Out of blocks. Get cobblestone to go on."},
		{"too far away", 4, 30, "Next is cobblestone at 30 64 0: walk closer."},
	} {
		w, grid := builderTestWorld()
		grid.set(tc.x, 63, 0, "minecraft:stone", nil)
		w.Inventory[0] = protocol.ItemInstance{}
		if tc.stock > 0 {
			w.Inventory[0] = item(10, tc.stock)
		}
		manager := NewManager(&fakeCtx{}, w, "", []Module{NewAutoBuilder()})
		if err := manager.BindBuilderJob(library, filepath.Join(dir, tc.name+".json")); err != nil {
			t.Fatal(err)
		}
		config := DefaultBuilderConfig()
		config.StructureID, config.Anchor = entry.ID, mcstructure.Pos{X: tc.x, Y: 64}
		classicConfig(&config)
		for _, command := range []BuilderCommand{{Action: "configure", Config: &config}, {Action: "start"}} {
			if err := manager.BuilderControl(command); err != nil {
				t.Fatal(err)
			}
		}
		manager.HandleClient(authInput(w.Self.Pos, 1))
		if got := manager.BuilderStatus().Activity; got != tc.waits {
			t.Errorf("%s: activity = %q, want %q", tc.name, got, tc.waits)
		}
	}
}

func TestBuilderJobReconcilesWorldAndPersistsPause(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	raw := writeBuilderUpload(t, dir)
	entry, err := library.Import("wall.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	jobPath := filepath.Join(dir, "world-player.json")
	w, grid := builderTestWorld()
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 4)
	manager := NewManager(&fakeCtx{}, w, "", []Module{NewAutoBuilder()})
	if err := manager.BindBuilderJob(library, jobPath); err != nil {
		t.Fatal(err)
	}
	config := DefaultBuilderConfig()
	config.StructureID, config.Anchor = entry.ID, mcstructure.Pos{X: 2, Y: 64}
	classicConfig(&config)
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &config}); err != nil {
		t.Fatal(err)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	first := authInput(w.Self.Pos, 1)
	manager.HandleClient(first)
	if _, sent := first.ItemInteractionData.Value(); !sent {
		t.Fatal("starting a job did not reach normal placement handling")
	}
	placed := grid.set(2, 64, 0, "minecraft:cobblestone", nil)
	manager.HandleServer(&packet.UpdateBlock{Position: protocol.BlockPos{2, 64, 0}, NewBlockRuntimeID: placed})
	manager.tickOnce()
	if snapshot := manager.BuilderStatus(); snapshot.Done != 1 || snapshot.Placed != 1 || snapshot.Total != 2 {
		t.Fatalf("unexpected verified progress: %+v", snapshot)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "pause"}); err != nil {
		t.Fatal(err)
	}
	manager.Stop()
	delete(grid.blocks, mcstructure.Pos{X: 2, Y: 64})
	rejoined := NewManager(&fakeCtx{}, w, "", []Module{NewAutoBuilder()})
	if err := rejoined.BindBuilderJob(library, jobPath); err != nil {
		t.Fatal(err)
	}
	if snapshot := rejoined.BuilderStatus(); snapshot.State != "paused" || snapshot.Done != 0 || snapshot.Config.Anchor != config.Anchor {
		t.Fatalf("recovery must preserve the job and recheck the world: %+v", snapshot)
	}
	input := authInput(w.Self.Pos, 2)
	rejoined.HandleClient(input)
	if _, sent := input.ItemInteractionData.Value(); sent {
		t.Fatal("paused job activated itself")
	}
	w.Self.GameMode = packet.GameTypeCreative
	if err := rejoined.BuilderControl(BuilderCommand{Action: "resume"}); err == nil {
		t.Fatal("resumed in Creative")
	}
	w.Self.GameMode = packet.GameTypeSurvival
	w.Self.Dimension = packet.DimensionNether
	if err := rejoined.BuilderControl(BuilderCommand{Action: "resume"}); err == nil {
		t.Fatal("resumed in the wrong dimension")
	}
}

// A block the build gave up on gets another try from Verify and from every way to go on.
func TestBuilderRetriesGivenUpBlocks(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	entry, err := library.Import("wall.mcstructure", writeBuilderUpload(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	w, grid := builderTestWorld()
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 4)
	builder := NewAutoBuilder()
	manager := NewManager(&fakeCtx{}, w, "", []Module{builder})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "job.json")); err != nil {
		t.Fatal(err)
	}
	config := DefaultBuilderConfig()
	config.StructureID, config.Anchor = entry.ID, mcstructure.Pos{X: 2, Y: 64}
	classicConfig(&config)
	control := func(action string) {
		t.Helper()
		if err := manager.BuilderControl(BuilderCommand{Action: action, Config: &config}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	control("configure")
	tick := uint64(0)
	places := func() bool {
		tick += 50 // past every pause between two placements
		in := authInput(w.Self.Pos, tick)
		manager.HandleClient(in)
		_, sent := in.ItemInteractionData.Value()
		return sent
	}
	giveUp := func() {
		for _, block := range builder.blueprint.Blocks {
			builder.attempts[block.Pos] = builder.maxAttempts.Value
		}
	}
	for _, action := range []string{"start", "resume", "restart"} {
		giveUp()
		control(action)
		if !places() {
			t.Fatalf("%s left the given-up blocks alone", action)
		}
		control("stop")
	}
	control("start")
	giveUp()
	if places() {
		t.Fatal("a given-up block was tried again on its own")
	}
	control("verify")
	if !places() {
		t.Fatal("verify left the given-up blocks alone")
	}
	for _, gone := range []string{"repair", "recalculate"} {
		if err := manager.BuilderControl(BuilderCommand{Action: gone}); err == nil {
			t.Fatalf("%s is still an action", gone)
		}
	}
}

func TestBuilderConfigurationValidatesTransformedAnchorAndRegion(t *testing.T) {
	structure := &mcstructure.Structure{Size: [3]int32{3, 2, 5}}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 50, Y: 65, Z: 90}
	config.LocalAnchor = mcstructure.Pos{X: 2, Y: 1, Z: 4}
	config.Rotation, config.Mirror = 90, "x"
	origin, err := config.PlacementOrigin(structure)
	if err != nil || origin != (mcstructure.Pos{X: 50, Y: 64, Z: 90}) {
		t.Fatalf("transformed anchor: %v, %v", origin, err)
	}
	config.LocalAnchor.Z = 5
	if _, err := config.PlacementOrigin(structure); err == nil {
		t.Fatal("accepted anchor outside the source dimensions")
	}
	config.LocalAnchor.Z = 4
	config.Region = &BuilderRegion{Min: mcstructure.Pos{X: 4}, Max: mcstructure.Pos{X: 5, Y: 1, Z: 2}}
	if _, err := config.PlacementOrigin(structure); err == nil {
		t.Fatal("accepted region outside the rotated dimensions")
	}
}

func TestBuilderPreviewSupportsLiveRepositionAndDirectStart(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	raw := writeBuilderUpload(t, dir)
	entry, err := library.Import("pillar.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	jobPath := filepath.Join(dir, "preview-move.json")
	w, grid := builderTestWorld()
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(3, 63, 1, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 4)
	ab := NewAutoBuilder()
	manager := NewManager(&fakeCtx{}, w, "", []Module{ab})
	if err := manager.BindBuilderJob(library, jobPath); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultBuilderConfig()
	cfg.StructureID = entry.ID
	cfg.Anchor = mcstructure.Pos{X: 2, Y: 64, Z: 0}
	cfg.Hologram = false
	classicConfig(&cfg)
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "preview"}); err != nil {
		t.Fatal(err)
	}
	if st := manager.BuilderStatus(); st.State != "preview" || !st.Config.Hologram || !ab.Enabled() {
		t.Fatalf("preview must enable hologram and stay in preview state: state=%q holo=%v enabled=%v", st.State, st.Config.Hologram, ab.Enabled())
	}

	// Move and rotate while previewing: must stay in preview mode at the new placement.
	moved := cfg
	moved.Anchor = mcstructure.Pos{X: 3, Y: 64, Z: 1}
	moved.Rotation = 90
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &moved}); err != nil {
		t.Fatal(err)
	}
	st := manager.BuilderStatus()
	if st.State != "preview" || !st.Config.Hologram || !ab.Enabled() {
		t.Fatalf("reconfiguring during preview must keep preview active: state=%q holo=%v enabled=%v", st.State, st.Config.Hologram, ab.Enabled())
	}
	if st.Config.Anchor != moved.Anchor || st.Config.Rotation != 90 {
		t.Fatalf("moved placement not applied: anchor=%+v rot=%d", st.Config.Anchor, st.Config.Rotation)
	}

	// Start directly from preview without stopping first and verify placement at moved anchor.
	if err := manager.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatalf("start from preview failed: %v", err)
	}
	if st := manager.BuilderStatus(); st.State != "running" {
		t.Fatalf("expected running after start from preview, got %q", st.State)
	}
	pk := authInput(w.Self.Pos, 1)
	manager.HandleClient(pk)
	if _, sent := pk.ItemInteractionData.Value(); !sent {
		t.Fatal("starting directly from preview did not place blocks at the moved anchor")
	}
}

func TestBuilderSolidPeekSendsAndRestoresBlocksAndClearsOnStart(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	raw := writeBuilderUpload(t, dir)
	entry, err := library.Import("peek.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	w, grid := builderTestWorld()
	grid.set(2, 63, 0, "minecraft:stone", nil)
	ctx := &fakeCtx{}
	ab := NewAutoBuilder()
	manager := NewManager(ctx, w, "", []Module{ab})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "peek.json")); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultBuilderConfig()
	cfg.StructureID = entry.ID
	cfg.Anchor = mcstructure.Pos{X: 2, Y: 64, Z: 0}
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}

	// Enable solid peek: sends 2 UpdateBlock packets with blueprint ExactHash.
	airRID, _ := w.BlockIDAt(2, 64, 0)
	ctx.toClient = nil
	if err := manager.BuilderControl(BuilderCommand{Action: "peek_solid"}); err != nil {
		t.Fatalf("enable peek_solid: %v", err)
	}
	if !manager.BuilderStatus().Peeking {
		t.Fatal("expected Peeking=true after peek_solid")
	}
	var peekSent int
	for _, pk := range ctx.toClient {
		if ub, ok := pk.(*packet.UpdateBlock); ok && ub.NewBlockRuntimeID != airRID {
			peekSent++
		}
	}
	if peekSent != 2 {
		t.Fatalf("expected 2 ghost UpdateBlock packets, got %d", peekSent)
	}

	// The server re-sends the column (the player flew away and back): the client drops the
	// ghosts, so the next tick must draw them again, and only once.
	ghosts := func() int {
		n := 0
		for _, pk := range ctx.toClient {
			if ub, ok := pk.(*packet.UpdateBlock); ok && ub.NewBlockRuntimeID != airRID {
				n++
			}
		}
		return n
	}
	// As in game: the in-game preview is on, so the module runs.
	if err := manager.BuilderControl(BuilderCommand{Action: "preview"}); err != nil {
		t.Fatal(err)
	}
	if !ab.Enabled() || !manager.BuilderStatus().Peeking {
		t.Fatalf("preview must run the module and keep solid peek: enabled=%v", ab.Enabled())
	}
	ctx.toClient = nil
	manager.HandleServer(&packet.LevelChunk{Dimension: 0, Position: protocol.ChunkPos{5, 5}})
	manager.tickOnce()
	if n := ghosts(); n != 0 {
		t.Fatalf("a chunk far from the build redrew %d ghosts", n)
	}
	manager.HandleServer(&packet.SubChunk{Dimension: 0, Position: protocol.SubChunkPos{0, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccessAllAir}}})
	manager.tickOnce()
	if n := ghosts(); n != 2 {
		t.Fatalf("after the build's chunk was re-sent, %d ghosts were redrawn; want 2", n)
	}
	ctx.toClient = nil
	manager.tickOnce()
	if n := ghosts(); n != 0 {
		t.Fatalf("ghosts redrawn again with no new chunk data: %d", n)
	}

	// Toggle off: restores both blocks back to real world air runtime ID.
	ctx.toClient = nil
	if err := manager.BuilderControl(BuilderCommand{Action: "peek_solid"}); err != nil {
		t.Fatalf("disable peek_solid: %v", err)
	}
	if manager.BuilderStatus().Peeking {
		t.Fatal("expected Peeking=false after second peek_solid")
	}
	var restored int
	for _, pk := range ctx.toClient {
		if ub, ok := pk.(*packet.UpdateBlock); ok && ub.NewBlockRuntimeID == airRID {
			restored++
		}
	}
	if restored != 2 {
		t.Fatalf("expected 2 restore UpdateBlock packets, got %d", restored)
	}

	// Re-enable peek, then start build: start must automatically clear solid peek.
	if err := manager.BuilderControl(BuilderCommand{Action: "peek_solid"}); err != nil {
		t.Fatal(err)
	}
	if !manager.BuilderStatus().Peeking {
		t.Fatal("expected Peeking=true before start")
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatalf("start from peek: %v", err)
	}
	if manager.BuilderStatus().Peeking {
		t.Fatal("start must clear solid peek automatically")
	}
}

func TestBuilderSetLayerMaterialColorsAndOuterBounds(t *testing.T) {
	if !DefaultBuilderConfig().AllowNight {
		t.Fatal("DefaultBuilderConfig().AllowNight must default to true so builds do not silently stall at night")
	}

	// Material colors should differentiate block families and dim missing items.
	pinkHave := builderMaterialColor("minecraft:cherry_planks", true)
	pinkMiss := builderMaterialColor("minecraft:cherry_planks", false)
	leafHave := builderMaterialColor("minecraft:oak_leaves", true)
	woodHave := builderMaterialColor("minecraft:oak_planks", true)
	if pinkHave == leafHave || leafHave == woodHave || pinkHave == woodHave {
		t.Fatalf("expected distinct category colors: pink=%v leaf=%v wood=%v", pinkHave, leafHave, woodHave)
	}
	if pinkMiss.R >= pinkHave.R {
		t.Fatalf("missing block color should be dimmed relative to available: have=%v miss=%v", pinkHave, pinkMiss)
	}

	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	raw := writeBuilderUpload(t, dir)
	entry, err := library.Import("layers.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	ab := NewAutoBuilder()
	manager := NewManager(ctx, w, "", []Module{ab})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "layers.json")); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultBuilderConfig()
	cfg.StructureID = entry.ID
	cfg.Anchor = mcstructure.Pos{X: 2, Y: 64, Z: 0}
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}

	// Pin layer 1 live, reject out-of-range layer, then reset to Auto (nil).
	one := int32(1)
	if err := manager.BuilderControl(BuilderCommand{Action: "set_layer", Layer: &one}); err != nil {
		t.Fatalf("set_layer 1: %v", err)
	}
	if st := manager.BuilderStatus(); st.Config.Layer == nil || *st.Config.Layer != 1 {
		t.Fatalf("expected pinned layer 1, got %+v", st.Config.Layer)
	}
	bad := int32(99)
	if err := manager.BuilderControl(BuilderCommand{Action: "set_layer", Layer: &bad}); err == nil {
		t.Fatal("expected error for out-of-range layer 99")
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "set_layer"}); err != nil {
		t.Fatalf("reset layer to auto: %v", err)
	}
	if st := manager.BuilderStatus(); st.Config.Layer != nil {
		t.Fatalf("expected nil layer (auto), got %v", *st.Config.Layer)
	}

	// Verify syncHologram emits the full-structure outer bounding box.
	ctx.toClient = nil
	if err := manager.BuilderControl(BuilderCommand{Action: "preview"}); err != nil {
		t.Fatal(err)
	}
	manager.tickOnce()
	foundBounds := false
	for _, pk := range ctx.toClient {
		if ps, ok := pk.(*packet.PrimitiveShapes); ok {
			for _, sh := range ps.Shapes {
				if sh.NetworkID == (builderBoundsNS | 1) {
					if box, ok := sh.ExtraShapeData.(*protocol.BoxShape); ok && box.BoxBound[0] == 1 && box.BoxBound[1] == 2 && box.BoxBound[2] == 1 {
						foundBounds = true
					}
				}
			}
		}
	}
	if !foundBounds {
		t.Fatal("syncHologram did not emit full-structure outer bounding box shape")
	}
}

// Solid peek must show a whole house, not only the nearest corner of it.
func TestBuilderSolidPeekShowsMoreThanTwoThousandBlocks(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	const sx, sy, sz = 20, 10, 20 // 4,000 blocks
	blocks := map[[3]int32]int32{}
	for x := int32(0); x < sx; x++ {
		for y := int32(0); y < sy; y++ {
			for z := int32(0); z < sz; z++ {
				blocks[[3]int32{x, y, z}] = 1
			}
		}
	}
	path := writeTestStructureFile(t, dir, "house.mcstructure", sx, sy, sz,
		[]map[string]any{{"name": "minecraft:air"}, {"name": "minecraft:cobblestone"}}, blocks)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := library.Import("house.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	manager := NewManager(ctx, w, "", []Module{NewAutoBuilder()})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "house.json")); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultBuilderConfig()
	cfg.StructureID = entry.ID
	cfg.Anchor = mcstructure.Pos{X: 2, Y: 64, Z: 0}
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	airRID, _ := w.BlockIDAt(2, 64, 0)
	ctx.toClient = nil
	if err := manager.BuilderControl(BuilderCommand{Action: "peek_solid"}); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for _, pk := range ctx.toClient {
		if ub, ok := pk.(*packet.UpdateBlock); ok && ub.NewBlockRuntimeID != airRID {
			sent++
		}
	}
	if sent != sx*sy*sz {
		t.Fatalf("solid peek showed %d of %d blocks", sent, sx*sy*sz)
	}
}

func TestBuilderConfigAirPlaceReachesTheModule(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	entry, err := library.Import("pillar.mcstructure", writeBuilderUpload(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	w, _ := builderTestWorld()
	ab := NewAutoBuilder()
	manager := NewManager(&fakeCtx{}, w, "", []Module{ab})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "job.json")); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		cfg := DefaultBuilderConfig()
		cfg.StructureID, cfg.Anchor, cfg.Hologram, cfg.AirPlace = entry.ID, mcstructure.Pos{X: 2, Y: 64, Z: 0}, false, on
		if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
			t.Fatal(err)
		}
		if ab.airPlace.Value != on || ab.job == nil || ab.job.Config.AirPlace != on {
			t.Fatalf("air_place=%v: module setting %v, job %+v", on, ab.airPlace.Value, ab.job)
		}
	}
}

// Ticking Air place in the launcher during a running build must take effect without a pause.
func TestBuilderSetOptionsTurnsOnAirPlaceMidBuild(t *testing.T) {
	dir := t.TempDir()
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	entry, err := library.Import("pillar.mcstructure", writeBuilderUpload(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	w, grid := builderTestWorld()
	grid.set(0, 63, 0, "minecraft:stone", nil) // the player's floor; the pillar floats above air
	w.Inventory[0] = item(10, 64)
	ab := NewAutoBuilder()
	manager := NewManager(&fakeCtx{}, w, "", []Module{ab})
	if err := manager.BindBuilderJob(library, filepath.Join(dir, "job.json")); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultBuilderConfig()
	cfg.StructureID, cfg.Anchor, cfg.Hologram, cfg.Interval = entry.ID, mcstructure.Pos{X: 2, Y: 66, Z: 0}, false, 1
	classicConfig(&cfg)
	if err := manager.BuilderControl(BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	in := authInput(w.Self.Pos, 1)
	manager.HandleClient(in)
	if _, sent := in.ItemInteractionData.Value(); sent {
		t.Fatal("placed a floating block with air place off")
	}

	live := cfg
	live.AirPlace = true
	live.Scaffold, live.MaxScaffold = "minecraft:dirt", 9
	live.Anchor = mcstructure.Pos{X: 50, Y: 66, Z: 0} // not a live option: must be ignored
	if err := manager.BuilderControl(BuilderCommand{Action: "set_options", Config: &live}); err != nil {
		t.Fatalf("set_options during a running build: %v", err)
	}
	if s := manager.BuilderStatus(); s.State != "running" || !s.Config.AirPlace || s.Config.Anchor != cfg.Anchor ||
		s.Config.Scaffold != "minecraft:dirt" || s.Config.MaxScaffold != 9 {
		t.Fatalf("after set_options: state=%q config=%+v", s.State, s.Config)
	}
	bad := live
	bad.Scaffold = "minecraft:chest"
	if err := manager.BuilderControl(BuilderCommand{Action: "set_options", Config: &bad}); err == nil {
		t.Fatal("a chest was accepted as Temporary support")
	}
	in = authInput(w.Self.Pos, 20)
	manager.HandleClient(in)
	if tx, ok := in.ItemInteractionData.Value(); !ok || tx.BlockPosition != (protocol.BlockPos{2, 66, 0}) {
		t.Fatalf("air place should now fill the floating cell (2,66,0), got ok=%v %+v", ok, tx)
	}
	if err := manager.BuilderControl(BuilderCommand{Action: "set_options"}); err == nil {
		t.Fatal("set_options without a config must fail")
	}
}
