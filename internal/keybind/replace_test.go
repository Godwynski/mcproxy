package keybind

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceActionIsSavedOrUndone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "binds.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(Binds{Keys: map[string]string{"F3": ".x old", "Ctrl+K": ".x old", "F4": ".x older"}, SneakDoubleTap: ".x old"}); err != nil {
		t.Fatal(err)
	}
	check := func(when string, s *Store, want string) {
		t.Helper()
		b := s.Snapshot()
		vk, mods, err := Parse("Ctrl+K")
		if err != nil {
			t.Fatal(err)
		}
		pressed, _ := s.Lookup(vk, mods)
		if b.Keys["F3"] != want || b.Keys["Ctrl+K"] != want || pressed != want || b.SneakDoubleTap != want || b.Keys["F4"] != ".x older" {
			t.Errorf("%s: %+v, Ctrl+K runs %q, want %q", when, b, pressed, want)
		}
	}
	if err := s.ReplaceAction(".x old", ".x new"); err != nil {
		t.Fatal(err)
	}
	check("after", s, ".x new")
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	check("reopened", reopened, ".x new")

	// A file that cannot be written: a folder with something in it has its name.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceAction(".x nothing", ".x new"); err != nil {
		t.Errorf("nothing to change: %v", err)
	}
	if err := s.ReplaceAction(".x new", ".x lost"); err == nil {
		t.Error("a save that failed was reported as done")
	}
	check("after a failed save", s, ".x new")
}
