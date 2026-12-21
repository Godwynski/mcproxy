package social

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMuteAndUnmuteRollbackOnSaveFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mutes.json")

	// Start with a valid store, then point its path to a directory so saveLocked fails.
	ms := NewMuteStore(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	added, err := ms.Mute("Alice")
	if err == nil {
		t.Fatal("expected Mute to fail when path is a directory")
	}
	if added {
		t.Fatal("expected added=false on save failure")
	}
	if ms.IsPlayerMuted("Alice") || len(ms.Players()) != 0 {
		t.Fatalf("Mute did not roll back memory state: players=%v", ms.Players())
	}

	// Replace the directory with a valid file, mute Bob, then block saves again to test Unmute rollback.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	added, err = ms.Mute("Bob")
	if err != nil || !added {
		t.Fatalf("Mute Bob: added=%v err=%v", added, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	removed, err := ms.Unmute("bob")
	if err == nil {
		t.Fatal("expected Unmute to fail when path is a directory")
	}
	if removed {
		t.Fatal("expected removed=false on save failure")
	}
	if !ms.IsPlayerMuted("Bob") {
		t.Fatal("Unmute did not roll back Bob")
	}
	players := ms.Players()
	if len(players) != 1 || players[0] != "Bob" {
		t.Fatalf("expected original display name [Bob] preserved after rollback, got %v", players)
	}
}
