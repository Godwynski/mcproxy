package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/mcstructure"
)

// Structures imported in the launcher live in its library under a hash; .build must know them by name.
func TestBuildCommandKnowsStructuresImportedInTheLauncher(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	dir := t.TempDir()
	m := NewAutoBuilder()
	manager := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{m})
	library := mcstructure.Library{Dir: filepath.Join(dir, "library")}
	if err := manager.BindBuilderJob(library, ""); err != nil {
		t.Fatal(err)
	}
	build := func(args ...string) string {
		t.Helper()
		ctx.said = nil
		if err := m.HandleCommand(ctx, w, ".build", args); err != nil {
			t.Fatal(err)
		}
		return strings.Join(ctx.said, "\n")
	}

	if got := build("list"); !strings.Contains(got, "No structures yet") || !strings.Contains(got, "AutoBuild") {
		t.Errorf("empty list does not say what to do: %q", got)
	}

	raw, err := os.ReadFile(writeTestStructureFile(t, dir, "source.mcstructure", 2, 1, 1,
		[]map[string]any{{"name": "minecraft:cobblestone", "version": int32(1)}},
		map[[3]int32]int32{{0, 0, 0}: 0, {1, 0, 0}: 0}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := library.Import("Stone Gate.mcstructure", raw); err != nil {
		t.Fatal(err)
	}
	if got := build("list"); !strings.Contains(got, "Stone Gate.mcstructure") {
		t.Errorf("the imported structure is not listed: %q", got)
	}
	if got := build("load", "stone", "gate", "here"); !strings.Contains(got, "2 blocks") {
		t.Errorf("the imported structure did not load: %q", got)
	}
	if m.structure == nil || m.structure.Size != [3]int32{2, 1, 1} {
		t.Fatalf("wrong structure loaded: %+v", m.structure)
	}

	loaded := m.structure
	if got := build("load", "castle"); !strings.Contains(got, `no structure named "castle"`) || strings.Contains(got, dir) {
		t.Errorf("unknown name: %q", got)
	}
	if m.structure != loaded {
		t.Error("an unknown name dropped the loaded structure")
	}
}

// The "Done" line was sent again and again, so the coordinates line never came back after a build.
func TestFinishedBuildShowsDoneOnceOnTheActionBar(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	dir := t.TempDir()
	writeTestStructureFile(t, filepath.Join(dir, "structures"), "post.mcstructure", 1, 1, 1,
		[]map[string]any{{"name": "minecraft:cobblestone", "version": int32(1)}}, map[[3]int32]int32{{0, 0, 0}: 0})
	m := NewAutoBuilder()
	NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{m})
	w.Inventory[0] = item(10, 64)
	_ = m.HandleCommand(ctx, w, ".build", []string{"load", "post"})
	_ = m.HandleCommand(ctx, w, ".build", []string{"origin", "2", "64", "2"})
	lines := func(ticks int) (texts []string) {
		t.Helper()
		ctx.toClient = nil
		for range ticks {
			if err := m.syncHUD(ctx, w); err != nil {
				t.Fatal(err)
			}
		}
		for _, title := range sentTo[*packet.SetTitle](ctx.toClient) {
			texts = append(texts, title.Text)
		}
		return texts
	}

	if got := lines(3 * builderHUDTicks); len(got) < 3 || !strings.Contains(got[0], "0/1") {
		t.Fatalf("an unfinished build must keep its line up: %q", got)
	}
	grid.set(2, 64, 2, "minecraft:cobblestone", nil)
	m.dirty, m.hasEval = true, false
	if got := lines(3 * builderHUDTicks); len(got) != 1 || !strings.Contains(got[0], "1/1") {
		t.Fatalf("a finished build sent %q, want one line", got)
	}
	grid.set(2, 64, 2, "minecraft:air", nil)
	m.dirty, m.hasEval = true, false
	if got := lines(1); len(got) != 1 || !strings.Contains(got[0], "0/1") {
		t.Fatalf("a broken block must bring the line back: %q", got)
	}
}
