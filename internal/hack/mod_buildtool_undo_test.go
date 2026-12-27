package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func (s *toolSim) wall(a, b *mcstructure.Pos) {
	s.t.Helper()
	s.do(BuildToolCommand{Action: "tool", Tool: "wall"})
	s.points(a, b)
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
}

func TestBuildToolReplaceKeepsTheWayStairsFace(t *testing.T) {
	s := newToolSim(t)
	west := map[string]any{"weirdo_direction": int32(1), "upside_down_bit": false, "minecraft:corner": "none"}
	s.grid.set(2, 64, 0, "minecraft:stone_stairs", west)
	s.grid.set(2, 64, 1, "minecraft:stone_stairs", west)
	s.grid.set(2, 64, 2, "minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	s.do(BuildToolCommand{Action: "tool", Tool: "replace"})
	s.options(func(o *BuildToolOptions) { o.From, o.To = "stone stairs", "oak stairs" })
	s.points(cell(2, 64, 0), cell(2, 64, 3))
	s.do(BuildToolCommand{Action: "build"})
	if c := s.b.job.Config; !c.Replace || c.Terrain {
		t.Fatalf("replace on, terrain off: %+v", c)
	}
	if msg := s.m.BuildToolStatus().Message; !strings.Contains(msg, "breaks 2 blocks") {
		t.Fatalf("it does not say that it breaks blocks: %q", msg)
	}
	s.finish()
	want := mcstructure.HashBlockState("minecraft:oak_stairs", west)
	for z := int32(0); z < 2; z++ {
		if s.grid.blocks[*cell(2, 64, z)] != want {
			_, got, _ := mcstructure.VanillaState(s.grid.blocks[*cell(2, 64, z)])
			t.Fatalf("stairs at z %d: %v", z, got)
		}
	}
	s.expect("chest", cell(2, 64, 2))

	// Undo puts the stone stairs back: none are carried, so it asks first.
	s.do(BuildToolCommand{Action: "undo"})
	st := s.m.BuildToolStatus()
	if st.Confirm != "undo" || !strings.Contains(st.Message, "2 stone stairs") || s.b.job.State != "complete" {
		t.Fatalf("undo without the blocks: %+v", st)
	}
}

func TestBuildToolLeavesWhatStandsInTheWay(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(2, 64, 0, "minecraft:stone", nil)
	s.grid.set(2, 64, 1, "minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	s.points(cell(2, 64, -1), cell(2, 64, 2))
	s.send(nil)
	if p := s.m.BuildToolStatus().Plan; p.Blocks != 2 || p.Breaks != 0 || len(p.Warnings) != 1 {
		t.Fatalf("plan around other blocks: %+v", p)
	}
	s.options(func(o *BuildToolOptions) { o.Clear = true })
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
	s.expect("oak_planks", cell(2, 64, -1), cell(2, 64, 0), cell(2, 64, 2))
	s.expect("chest", cell(2, 64, 1))
}

func TestBuildToolUndoAfterPartialChangesAndRedo(t *testing.T) {
	s := newToolSim(t)
	s.wall(cell(2, 64, -2), cell(2, 64, 2))
	s.grid.set(2, 64, 2, "minecraft:brick_block", nil) // somebody changed one place since
	s.grid.set(2, 64, 1, "minecraft:air", nil)         // and took one block away
	s.do(BuildToolCommand{Action: "undo"})
	st := s.m.BuildToolStatus()
	if st.Confirm != "undo" || !strings.Contains(st.Message, "1 place changed since") || !strings.Contains(st.Message, "breaks 3 blocks") {
		t.Fatalf("undo report: %+v", st)
	}
	s.do(BuildToolCommand{Action: "undo"})
	if c := s.b.job.Config; !c.Terrain || c.Replace {
		t.Fatalf("undo config: %+v", c)
	}
	s.finish()
	s.expect("air", cell(2, 64, -2), cell(2, 64, -1), cell(2, 64, 0), cell(2, 64, 1))
	s.expect("brick_block", cell(2, 64, 2))
	if st = s.m.BuildToolStatus(); len(st.Undo) != 1 || !st.Undo[0].Undone {
		t.Fatalf("the undo is in the list as a build of its own: %+v", st.Undo)
	}
	s.fails(BuildToolCommand{Action: "undo"}, "nothing to undo")

	s.do(BuildToolCommand{Action: "redo", Confirm: true})
	s.finish()
	s.expect("oak_planks", cell(2, 64, -2), cell(2, 64, 1))
	s.expect("brick_block", cell(2, 64, 2))
	if st = s.m.BuildToolStatus(); len(st.Undo) != 1 || st.Undo[0].Undone {
		t.Fatalf("after redo: %+v", st.Undo)
	}
}

func TestBuildToolUndoPutsBrokenBlocksBack(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(2, 64, 0, "minecraft:cobblestone", nil)
	s.options(func(o *BuildToolOptions) { o.Clear = true })
	s.wall(cell(2, 64, 0), cell(2, 64, 1))
	s.expect("oak_planks", cell(2, 64, 0), cell(2, 64, 1))
	s.do(BuildToolCommand{Action: "undo", Confirm: true})
	s.finish()
	s.expect("cobblestone", cell(2, 64, 0))
	s.expect("air", cell(2, 64, 1))
}

func TestBuildToolLevelClearsAndFills(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(3, 64, 0, "minecraft:cobblestone", nil)
	s.grid.set(3, 65, 0, "minecraft:cobblestone", nil)
	s.grid.set(3, 63, 1, "minecraft:air", nil)
	s.do(BuildToolCommand{Action: "tool", Tool: "level"})
	s.points(cell(3, 63, 0), cell(4, 63, 1))
	s.do(BuildToolCommand{Action: "build"})
	if c := s.b.job.Config; !c.Terrain || c.Replace {
		t.Fatalf("level config: %+v", c)
	}
	s.finish()
	s.expect("air", cell(3, 64, 0), cell(3, 65, 0))
	s.expect("oak_planks", cell(3, 63, 1))
	s.expect("stone", cell(3, 63, 0), cell(4, 63, 1))
}

// Snow falls on a cell that is clear already. AutoBuild leaves snow, so it must not wait for it either.
func TestBuildToolLevelEndsWhenSnowFalls(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(3, 64, 0, "minecraft:cobblestone", nil)
	s.grid.set(3, 65, 0, "minecraft:cobblestone", nil)
	s.do(BuildToolCommand{Action: "tool", Tool: "level"})
	s.points(cell(3, 63, 0), cell(3, 63, 0))
	s.do(BuildToolCommand{Action: "build"})
	s.grid.set(3, 65, 0, "minecraft:snow_layer", nil)
	s.finish()
	s.expect("air", cell(3, 64, 0))
}

func TestBuildToolReplacesWhatWasOutOfSight(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(4, 64, 0, "minecraft:cobblestone", nil)
	seen := s.w.BlockIDAt
	s.w.BlockIDAt = func(x, y, z int32) (uint32, bool) {
		if x >= 4 {
			return 0, false
		}
		return seen(x, y, z)
	}
	s.options(func(o *BuildToolOptions) { o.Clear = true })
	s.do(BuildToolCommand{Action: "tool", Tool: "wall"})
	s.points(cell(3, 64, 0), cell(4, 64, 0))
	s.options(func(o *BuildToolOptions) { o.Inside = true })
	s.do(BuildToolCommand{Action: "build"})
	s.w.BlockIDAt = seen
	s.finish()
	s.expect("oak_planks", cell(3, 64, 0), cell(4, 64, 0))
}

func TestBuildToolWalksToFarBreaks(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(16, 64, 0, "minecraft:cobblestone", nil)
	s.do(BuildToolCommand{Action: "tool", Tool: "level"})
	s.points(cell(16, 63, 0), cell(16, 63, 0))
	s.tool.walk.Value = true
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
	s.expect("air", cell(16, 64, 0))
}

func TestBuildToolCopyPasteExtendAndSave(t *testing.T) {
	s := newToolSim(t)
	s.grid.set(2, 64, 0, "minecraft:oak_planks", nil)
	s.grid.set(2, 65, 0, "minecraft:cobblestone", nil)
	s.do(BuildToolCommand{Action: "tool", Tool: "copy"})
	s.fails(BuildToolCommand{Action: "save", Name: "Post"}, "copy something")
	s.points(cell(2, 64, 0), cell(3, 65, 0))
	st := s.m.BuildToolStatus()
	if st.Tool != "paste" || st.Clipboard == nil || st.Clipboard.Blocks != 2 || st.Clipboard.Size != [3]int32{2, 2, 1} {
		t.Fatalf("copy: %+v", st)
	}
	s.points(cell(2, 64, 3))
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
	s.expect("oak_planks", cell(2, 64, 3))
	s.expect("cobblestone", cell(2, 65, 3))

	s.do(BuildToolCommand{Action: "save", Name: "Post"})
	if list, err := s.lib.List(); err != nil || len(list) != 1 || list[0].Name != "Post.mcstructure" || list[0].Blocks != 2 {
		t.Fatalf("library: %+v, %v", list, err)
	}
	s.fails(BuildToolCommand{Action: "save", Name: "../Post"}, "without a path")

	s.do(BuildToolCommand{Action: "tool", Tool: "extend"})
	s.tapOn(2, 65, 3, 4) // the west side of the cobblestone
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
	s.expect("cobblestone", cell(1, 65, 3))
	s.expect("air", cell(1, 64, 3)) // planks are another block
}

func TestBuildToolRefusesWhileAJobRunsAndAsksForAPausedOne(t *testing.T) {
	s := newToolSim(t)
	s.points(cell(2, 64, 0), cell(2, 64, 1))
	s.do(BuildToolCommand{Action: "build"})
	s.points(cell(5, 64, 0), cell(5, 64, 1))
	s.fails(BuildToolCommand{Action: "build"}, "still works on Wall 1 x 1 x 2")
	s.fails(BuildToolCommand{Action: "undo"}, "still works on")
	out := s.send(press(protocol.PlayerActionStartBreak, 2, 63, 0, 1))
	if actions, _ := out.BlockActions.Value(); len(actions) != 1 || *s.m.BuildToolStatus().A != *cell(5, 64, 0) {
		t.Fatalf("while AutoBuild works the player's own hands must stay free: %+v", actions)
	}
	s.do(BuildToolCommand{Action: "stop"})
	s.do(BuildToolCommand{Action: "build"})
	if st := s.m.BuildToolStatus(); st.Confirm != "build" || st.Job.State != "stopped" || !strings.Contains(st.Message, "ends the unfinished build") {
		t.Fatalf("no question before an unfinished build goes: %+v", st)
	}
	s.do(BuildToolCommand{Action: "build"})
	s.finish()
	s.expect("oak_planks", cell(5, 64, 0), cell(5, 64, 1))
}

func TestBuildToolRemovesOldDrafts(t *testing.T) {
	s := newToolSim(t)
	s.wall(cell(2, 64, 0), cell(2, 64, 1))
	first := s.b.job.Config.StructureID
	raw, _, err := mcstructure.EncodeCells([]mcstructure.Cell{{Name: "minecraft:stone"}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.lib.ImportDraft("Of another world.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(filepath.Dir(s.path), "other.json")
	if err := os.WriteFile(job, []byte(`{"config":{"structure_id":"`+other.ID+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * toolDraftAge)
	for _, id := range []string{first, other.ID} {
		if err := os.Chtimes(filepath.Join(s.lib.Dir, id+".json"), old, old); err != nil {
			t.Fatal(err)
		}
	}
	s.wall(cell(4, 64, 0), cell(4, 64, 2))
	if _, _, err := s.lib.Open(first); err == nil {
		t.Fatal("the old draft is still there")
	}
	for _, id := range []string{other.ID, s.b.job.Config.StructureID} {
		if _, _, err := s.lib.Open(id); err != nil {
			t.Fatalf("a draft in use is gone: %v", err)
		}
	}
}

func TestBuildJournalSurvivesARestart(t *testing.T) {
	s := newToolSim(t)
	s.wall(cell(2, 64, 0), cell(2, 64, 2))
	s.b.sessionClose()
	again := NewAutoBuilder()
	tool := NewBuildTool()
	m := NewManager(s.ctx, s.w, "", []Module{again, tool})
	if err := m.BindBuilderJob(s.lib, s.path); err != nil {
		t.Fatal(err)
	}
	s.b, s.m, s.tool = again, m, tool
	if st := m.BuildToolStatus(); len(st.Undo) != 1 || st.Undo[0].Blocks != 3 {
		t.Fatalf("undo list after a restart: %+v", st.Undo)
	}
	s.do(BuildToolCommand{Action: "undo"})
	s.finish()
	s.expect("air", cell(2, 64, 0), cell(2, 64, 1), cell(2, 64, 2))
}

func TestBuildJournalLimits(t *testing.T) {
	var j buildJournal
	stone, air := mcstructure.HashBlockState("minecraft:stone", nil), builderAirHash
	for i := range int32(journalBuilds + 5) {
		j.note(BuilderConfig{Anchor: mcstructure.Pos{X: i}}, "wall", mcstructure.Pos{X: i}, air, stone)
	}
	if len(j.records) != journalBuilds || j.records[0].cells[mcstructure.Pos{X: 5}].after != stone {
		t.Fatalf("%d builds kept, want the last %d", len(j.records), journalBuilds)
	}
	big := BuilderConfig{Anchor: mcstructure.Pos{Y: 9}}
	for i := range int32(journalCells + 10) {
		j.note(big, "big", mcstructure.Pos{X: i % 300, Y: i / 300}, air, stone)
	}
	if len(j.records) != 1 || j.size() != journalCells || !j.records[0].Cut {
		t.Fatalf("%d builds, %d cells, cut %v", len(j.records), j.size(), j.records[0].Cut)
	}
	// Broken and put back: nothing changed.
	small := BuilderConfig{Anchor: mcstructure.Pos{Y: 10}}
	j = buildJournal{}
	j.note(small, "small", mcstructure.Pos{}, stone, air)
	j.note(small, "small", mcstructure.Pos{}, air, stone)
	if len(j.records[0].cells) != 0 {
		t.Fatalf("a cell that is as it was is still listed: %v", j.records[0].cells)
	}
}

func TestMergeCellsCoversEveryCellOnce(t *testing.T) {
	cells, err := mcstructure.ShapeCells(mcstructure.Shape{Kind: "sphere", B: mcstructure.Pos{X: 6}, Hollow: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[mcstructure.Pos]int{}
	for _, b := range mergeCells(cells, toolColorPlan) {
		for _, p := range box(&b.lo, &b.hi) {
			seen[*p]++
		}
	}
	if len(seen) != len(cells) {
		t.Fatalf("%d cells drawn, want %d", len(seen), len(cells))
	}
	for p, n := range seen {
		if n != 1 {
			t.Fatalf("%v drawn %d times", p, n)
		}
	}
}

// BenchmarkBuildToolPlan measures one recompute at the size that still follows the aim.
func BenchmarkBuildToolPlan(b *testing.B) {
	for _, c := range []struct {
		name  string
		side  int32
		block string
		turn  int
		tool  string
	}{{"follow", 25, "oak_planks", 0, ""}, {"largest", 46, "oak_planks", 0, ""}, {"largest_turned", 46, "oak_log", 90, ""},
		{"replace_follow", 25, "oak_planks", 0, "replace"}, {"replace_largest", 46, "oak_planks", 0, "replace"}} {
		side := c.side
		b.Run(c.name, func(b *testing.B) {
			w, _ := builderTestWorld()
			tool := NewBuildTool()
			tool.tool = "box"
			tool.block, _ = plannedBlock(c.block, nil)
			tool.opts.Rotation = c.turn
			end := mcstructure.Pos{X: side - 1, Y: 64 + side - 1, Z: side - 1}
			from := mcstructure.Pos{Y: 64}
			if c.tool != "" {
				tool.tool, tool.opts.From, tool.opts.To = c.tool, "minecraft:stone_stairs", "minecraft:oak_stairs"
				id := mcstructure.HashBlockState("minecraft:stone_stairs", map[string]any{"weirdo_direction": int32(1), "upside_down_bit": false, "minecraft:corner": "none"})
				w.BlockIDAt = func(int32, int32, int32) (uint32, bool) { return id, true }
			}
			for b.Loop() {
				tool.plan = tool.makePlan(w, toolPoint{block: from, beside: from}, &toolPoint{block: end, beside: end})
				tool.planned = true
				tool.wantedView(w)
			}
			if tool.plan.blocks != int(side*side*side) {
				b.Fatal(tool.plan.blocks, tool.plan.err)
			}
		})
	}
}
