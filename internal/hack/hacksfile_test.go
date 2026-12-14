package hack

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var damagedHacks = []byte(`{"modules": {"fastmine": {"enabled": true,}}`)

func TestDamagedHacksFileMovedAsideNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	if err := os.WriteFile(path, damagedHacks, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoSprint()})
	m.Start()
	m.Stop()

	if got, err := os.ReadFile(path + ".bad"); err != nil || !bytes.Equal(got, damagedHacks) {
		t.Fatalf("damaged file not kept in .bad: %q, %v", got, err)
	}
	if _, err := readSavedFileLocked(path); err != nil {
		t.Fatalf("session did not write a fresh valid file: %v", err)
	}

	// Offline edits from the website take the same path.
	if err := os.WriteFile(path, damagedHacks, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".bad"); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabledFile(path, "fastmine", true); err != nil {
		t.Fatalf("SetEnabledFile on damaged file: %v", err)
	}
	if got, _ := os.ReadFile(path + ".bad"); !bytes.Equal(got, damagedHacks) {
		t.Fatalf("offline edit lost the damaged file: %q", got)
	}
}

func TestDamagedHacksFileThatCannotMoveIsNeverWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	if err := os.WriteFile(path, damagedHacks, 0o600); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at .bad makes the move fail.
	if err := os.MkdirAll(filepath.Join(path+".bad", "x"), 0o700); err != nil {
		t.Fatal(err)
	}

	m := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoSprint()})
	m.Start()
	if err := m.SetEnabled("autosprint", true); err != nil {
		t.Fatal(err)
	}
	m.Stop()
	if err := SetEnabledFile(path, "fastmine", true); err == nil {
		t.Fatal("SetEnabledFile wrote over an unreadable file")
	}
	if err := PanicFile(path); err == nil {
		t.Fatal("PanicFile wrote over an unreadable file")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, damagedHacks) {
		t.Fatalf("unreadable hacks.json was overwritten: %q", got)
	}
}

// pinDamaged writes damaged bytes to path and blocks path+".bad" with a non-empty directory,
// so the file can be neither parsed nor moved aside. The caller must then never write path.
func pinDamaged(t *testing.T, path string) []byte {
	t.Helper()
	damaged := []byte(`{"damaged": [1, 2,]}`)
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".bad", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".bad", "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return damaged
}

func assertUnchanged(t *testing.T, path string, want []byte) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s was overwritten: %q, %v", path, got, err)
	}
}

func TestDamagedFriendsFileMovedAsideNotOverwritten(t *testing.T) {
	resetFriendsForTest(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "friends.json")
	damaged := []byte(`{"friends": ["Alice", "Bob",]}`)
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewFriendsModule()
	m.setConfigDir(dir)
	if err := m.HandleCommand(&fakeCtx{}, nil, ".friend", []string{"add", "Carol"}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path + ".bad"); err != nil || !bytes.Equal(got, damaged) {
		t.Fatalf("damaged friends file not kept in .bad: %q, %v", got, err)
	}
}

func TestDamagedFriendsFileThatCannotMoveIsNeverWritten(t *testing.T) {
	resetFriendsForTest(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "friends.json")
	damaged := pinDamaged(t, path)
	m := NewFriendsModule()
	m.setConfigDir(dir)
	if err := m.HandleCommand(&fakeCtx{}, nil, ".friend", []string{"add", "Carol"}); err != nil {
		t.Fatal(err)
	}
	if !IsFriend("Carol") {
		t.Fatal("friend not added in memory")
	}
	assertUnchanged(t, path, damaged)
}

func TestChestIndexKeepsDamagedFiles(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "chestindex.json")
		damaged := []byte("{oops")
		if pinned {
			damaged = pinDamaged(t, path)
		} else if err := os.WriteFile(path, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		w := testWorld()
		w.ItemNames[30] = "minecraft:diamond"
		m := NewManager(&fakeCtx{}, w, filepath.Join(dir, "hacks.json"), []Module{NewChestIndex()})
		_ = m.SetEnabled("chestindex", true)
		openAndIndex(m, 1, protocol.BlockPos{1, 64, 1}, item(30, 3))
		m.Stop()
		if pinned {
			assertUnchanged(t, path, damaged)
		} else if got, err := os.ReadFile(path + ".bad"); err != nil || !bytes.Equal(got, damaged) {
			t.Fatalf("damaged chest index not kept in .bad: %q, %v", got, err)
		}
	}
}
