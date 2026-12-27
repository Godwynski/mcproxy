package mcstructure

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func draftPlan(t *testing.T, x int32) []byte {
	t.Helper()
	raw, _, err := EncodeCells([]Cell{{Name: "minecraft:stone"}, {Pos: Pos{X: x}, Name: "minecraft:stone"}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDraftStaysOutOfTheListUntilItIsNamed(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	raw := draftPlan(t, 1)
	draft, err := library.ImportDraft("Wall.mcstructure", raw)
	if err != nil || !draft.Draft || draft.Blocks != 2 {
		t.Fatalf("draft: %+v, %v", draft, err)
	}
	if list, err := library.List(); err != nil || len(list) != 0 {
		t.Fatalf("the list shows a draft: %+v, %v", list, err)
	}
	if entry, plan, err := library.Open(draft.ID); err != nil || entry != draft || len(plan.Blocks) != 2 {
		t.Fatalf("a job cannot open the draft: %+v, %v", entry, err)
	}
	saved, err := library.Import("Garden wall.mcstructure", raw)
	if err != nil || saved.Draft || saved.Name != "Garden wall.mcstructure" || saved.ID != draft.ID {
		t.Fatalf("saved: %+v, %v", saved, err)
	}
	// Building the same plan again must not hide what the player saved.
	if again, err := library.ImportDraft("Wall.mcstructure", raw); err != nil || again != saved {
		t.Fatalf("draft of a saved plan: %+v, %v", again, err)
	}
	if list, err := library.List(); err != nil || len(list) != 1 || list[0] != saved {
		t.Fatalf("list: %+v, %v", list, err)
	}
}

func TestRemoveDraftsKeepsUsedNewAndSaved(t *testing.T) {
	library := Library{Dir: filepath.Join(t.TempDir(), "structures")}
	if n, err := library.RemoveDrafts(nil, time.Now()); n != 0 || err != nil {
		t.Fatalf("no library yet: %d, %v", n, err)
	}
	add := func(x int32, draft bool) string {
		put := library.Import
		if draft {
			put = library.ImportDraft
		}
		entry, err := put("Plan.mcstructure", draftPlan(t, x))
		if err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(filepath.Join(library.Dir, entry.ID+".json"), old, old); err != nil {
			t.Fatal(err)
		}
		return entry.ID
	}
	unused, used, saved := add(1, true), add(2, true), add(3, false)
	fresh, err := library.ImportDraft("Plan.mcstructure", draftPlan(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := library.RemoveDrafts([]string{used}, time.Now().Add(-time.Hour)); n != 1 || err != nil {
		t.Fatalf("removed %d, %v", n, err)
	}
	if _, _, err := library.Open(unused); err == nil {
		t.Fatal("the unused draft is still there")
	}
	for _, id := range []string{used, saved, fresh.ID} {
		if _, _, err := library.Open(id); err != nil {
			t.Fatalf("%s is gone: %v", id, err)
		}
	}
	if files, _ := os.ReadDir(library.Dir); len(files) != 6 {
		t.Fatalf("%d files left, want 6", len(files))
	}
}
