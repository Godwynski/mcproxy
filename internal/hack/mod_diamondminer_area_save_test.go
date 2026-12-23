package hack

import (
	"os"
	"path/filepath"
	"testing"

	"mcproxy/internal/miner"
)

func TestDiamondMinerAreaAutoSaveAndRestoreAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	w := testWorld()
	w.Self.Dimension = 1 // Nether
	ctx := &fakeCtx{}

	m := NewDiamondMiner()
	m.setConfigDir(dir)
	m.SetTarget("realm_123")

	if err := m.HandleCommand(ctx, w, ".miner", []string{"area", "pos1", "10", "60", "-20"}); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleCommand(ctx, w, ".miner", []string{"area", "pos2", "20", "65", "-10"}); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleCommand(ctx, w, ".miner", []string{"area", "mode", "side"}); err != nil {
		t.Fatal(err)
	}

	// Simulate proxy restart: new DiamondMiner pointing at same configDir + target.
	m2 := NewDiamondMiner()
	m2.setConfigDir(dir)
	m2.SetTarget("realm_123")
	if !m2.area.set {
		t.Fatal("expected saved area to restore after restart")
	}
	wantMin := miner.Pos{X: 10, Y: 60, Z: -20}
	wantMax := miner.Pos{X: 20, Y: 65, Z: -10}
	if m2.area.min != wantMin || m2.area.max != wantMax || m2.area.dim != 1 {
		t.Fatalf("restored area = (%v..%v dim %d), want (%v..%v dim 1)", m2.area.min, m2.area.max, m2.area.dim, wantMin, wantMax)
	}
	if got := m2.currentAreaMode(); got != areaModeSide {
		t.Fatalf("restored mode = %q, want %q", got, areaModeSide)
	}

	// Per-target isolation: another Realm has no selection.
	mOther := NewDiamondMiner()
	mOther.setConfigDir(dir)
	mOther.SetTarget("realm_999")
	if mOther.area.set {
		t.Fatalf("different target unexpectedly loaded realm_123 area: %+v", mOther.area)
	}

	// Shifting deeper via `.miner area down 2` updates the saved file.
	w.ItemNames[100] = "minecraft:diamond_pickaxe" // it also starts, and that takes a pickaxe
	w.Inventory[0] = item(100, 1)
	if err := m2.HandleCommand(ctx, w, ".miner", []string{"area", "down", "2"}); err != nil {
		t.Fatal(err)
	}
	m3 := NewDiamondMiner()
	m3.setConfigDir(dir)
	m3.SetTarget("realm_123")
	if !m3.area.set || m3.area.min.Y != 58 || m3.area.max.Y != 59 {
		t.Fatalf("after area down 2, restored Y = %d..%d, want 58..59", m3.area.min.Y, m3.area.max.Y)
	}

	// Clearing removes the saved file so a subsequent restart starts empty.
	if err := m3.HandleCommand(ctx, w, ".miner", []string{"area", "clear"}); err != nil {
		t.Fatal(err)
	}
	m4 := NewDiamondMiner()
	m4.setConfigDir(dir)
	m4.SetTarget("realm_123")
	if m4.area.set {
		t.Fatalf("expected cleared area to stay cleared across restart, got %+v", m4.area)
	}
}

func TestDiamondMinerAreaAutoSavePreservesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "areamine_realm_bad.json")
	raw := []byte("{not valid json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewDiamondMiner()
	m.setConfigDir(dir)
	m.SetTarget("realm_bad")
	if m.area.set {
		t.Fatal("corrupt save should not set area")
	}

	w := testWorld()
	ctx := &fakeCtx{}
	_ = m.HandleCommand(ctx, w, ".miner", []string{"area", "pos1", "1", "2", "3"})
	_ = m.HandleCommand(ctx, w, ".miner", []string{"area", "pos2", "4", "5", "6"})

	gotBad, err := os.ReadFile(path + ".bad")
	if err != nil {
		t.Fatalf("expected corrupt file moved aside to .bad: %v", err)
	}
	if string(gotBad) != string(raw) {
		t.Fatalf(".bad file content = %q, want %q", string(gotBad), string(raw))
	}
	// New valid selection is saved cleanly and restores on next restart.
	m2 := NewDiamondMiner()
	m2.setConfigDir(dir)
	m2.SetTarget("realm_bad")
	if !m2.area.set || m2.area.min != (miner.Pos{X: 1, Y: 2, Z: 3}) || m2.area.max != (miner.Pos{X: 4, Y: 5, Z: 6}) {
		t.Fatalf("expected new selection restored after corrupt file quarantined, got %+v", m2.area)
	}
}
