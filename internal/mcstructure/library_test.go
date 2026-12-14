package mcstructure

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLibraryImportsListsAndReopensByDigest(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	raw := encodeTestMCStructure(t, 2, 1, 1, []testPaletteEntry{{Name: "minecraft:air"}, {Name: "minecraft:stone"}}, map[[3]int32]int32{{1, 0, 0}: 1}, false)
	entry, err := library.Import("Stone wall.mcstructure", raw)
	if err != nil || entry.Blocks != 1 || entry.Size != [3]int32{2, 1, 1} || len(entry.ID) != 64 {
		t.Fatalf("import: %+v, %v", entry, err)
	}
	duplicate, err := library.Import("Renamed copy.mcstructure", raw)
	if err != nil || duplicate != entry {
		t.Fatalf("duplicate: %+v, %v", duplicate, err)
	}
	entries, err := library.List()
	if err != nil || !reflect.DeepEqual(entries, []LibraryEntry{entry}) {
		t.Fatalf("list: %+v, %v", entries, err)
	}
	// A damaged entry beside it is skipped, not allowed to empty the whole list.
	damaged := strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(library.Dir, damaged+".json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err = library.List()
	if err != nil || !reflect.DeepEqual(entries, []LibraryEntry{entry}) {
		t.Fatalf("list with a damaged entry: %+v, %v", entries, err)
	}
	got, structure, err := library.Open(entry.ID)
	if err != nil || got != entry || len(structure.Blocks) != 1 || structure.Blocks[0].X != 1 {
		t.Fatalf("open: %+v, %+v, %v", got, structure, err)
	}
	if err := os.WriteFile(filepath.Join(library.Dir, entry.ID+".mcstructure"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := library.Open(entry.ID); err == nil {
		t.Fatal("opened a file whose content does not match its ID")
	}
}

func TestLibraryRejectsTraversalAndInvalidUploads(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	raw := encodeTestMCStructure(t, 1, 1, 1, []testPaletteEntry{{Name: "minecraft:stone"}}, map[[3]int32]int32{{0, 0, 0}: 0}, false)
	for _, name := range []string{"../escape.mcstructure", `..\escape.mcstructure`, "world.txt", "NUL\x00.mcstructure", "C:wall.mcstructure"} {
		if _, err := library.Import(name, raw); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
	if _, err := library.Import("truncated.mcstructure", raw[:11]); err == nil {
		t.Fatal("accepted truncated structure")
	}
	if _, err := library.Import("huge.mcstructure", bytes.Repeat([]byte{0}, UploadLimit+1)); err == nil {
		t.Fatal("accepted oversized upload")
	}
	if _, _, err := library.Open("../escape"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if entries, err := library.List(); err != nil || len(entries) != 0 {
		t.Fatalf("invalid imports left library entries: %+v, %v", entries, err)
	}
}
