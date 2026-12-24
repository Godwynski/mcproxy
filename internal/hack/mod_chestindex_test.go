package hack

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func openAndIndex(m *Manager, winID byte, pos protocol.BlockPos, items ...protocol.ItemInstance) {
	m.HandleServer(&packet.ContainerOpen{
		WindowID:          winID,
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: pos,
	})
	m.HandleServer(&packet.InventoryContent{
		WindowID: uint32(winID),
		Content:  items,
	})
	m.HandleServer(&packet.ContainerClose{WindowID: winID})
}

func TestChestIndex_FindNearestUpdateAndClear(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[30] = "minecraft:diamond"

	mod := NewChestIndex()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("chestindex", true)

	// Open 6 chests at varying distances holding diamonds, plus 1 in the Nether.
	for i := 1; i <= 6; i++ {
		openAndIndex(m, byte(i), protocol.BlockPos{int32(i * 10), 64, 0}, item(30, uint16(i)))
	}
	w.Self.Dimension = 1
	openAndIndex(m, 7, protocol.BlockPos{1, 64, 0}, item(30, 64))
	w.Self.Dimension = 0

	// .find with no args asks for one.
	handled, err := m.Command(".find")
	if !handled || err != nil || len(ctx.said) == 0 || !strings.Contains(ctx.said[len(ctx.said)-1], "which item?") {
		t.Fatalf("expected usage message, handled=%v err=%v said=%v", handled, err, ctx.said)
	}

	// .find diamond returns at most 5 nearest in current dimension (excludes x=60 and Nether x=1).
	ctx.said = nil
	handled, err = m.Command(".find diamond")
	if !handled || err != nil || len(ctx.said) != 1 {
		t.Fatalf("unexpected .find result: handled=%v err=%v said=%v", handled, err, ctx.said)
	}
	out := ctx.said[0]
	if !strings.Contains(out, "in 6 containers, the nearest 5:") {
		t.Fatalf("expected 5 nearest containers, got:\n%s", out)
	}
	if strings.Contains(out, "60 64 0") || strings.Contains(out, "1 64 0") {
		t.Fatalf("should exclude 6th chest and other-dimension chest, got:\n%s", out)
	}
	if strings.Index(out, "(10, 64, 0)") > strings.Index(out, "(20, 64, 0)") {
		t.Fatalf("expected results sorted nearest first, got:\n%s", out)
	}

	// Reopening (10, 64, 0) with empty content updates the entry so it no longer matches.
	openAndIndex(m, 8, protocol.BlockPos{10, 64, 0})
	ctx.said = nil
	_, _ = m.Command(".find diamond")
	if strings.Contains(ctx.said[0], "10 64 0") {
		t.Fatalf("expected emptied chest to be updated out of results, got:\n%s", ctx.said[0])
	}
	if !strings.Contains(ctx.said[0], "60 64 0") {
		t.Fatalf("expected 6th chest to now appear in top 5, got:\n%s", ctx.said[0])
	}

	// .find works even while module is disabled.
	_ = m.SetEnabled("chestindex", false)
	ctx.said = nil
	_, _ = m.Command(".find diamond")
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Found") {
		t.Fatalf("expected .find to work while disabled, got %v", ctx.said)
	}

	// .find clear wipes index.
	ctx.said = nil
	_, _ = m.Command(".find clear")
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "cleared") {
		t.Fatalf("expected clear confirmation, got %v", ctx.said)
	}
	ctx.said = nil
	_, _ = m.Command(".find diamond")
	if !strings.Contains(ctx.said[0], "No containers") {
		t.Fatalf("expected empty search after clear, got %v", ctx.said)
	}
}

func TestChestIndex_PersistenceRoundTripAndCap(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")

	// Session 1: index a container and verify it persists next to hacks.json.
	w1 := testWorld()
	w1.ItemNames[30] = "minecraft:diamond"
	mod1 := NewChestIndex()
	m1 := NewManager(&fakeCtx{}, w1, hacksPath, []Module{mod1})
	_ = m1.SetEnabled("chestindex", true)
	openAndIndex(m1, 1, protocol.BlockPos{42, 70, -15}, item(30, 12))
	m1.Stop()

	// Session 2: fresh Manager loads chestindex.json from the same dir.
	ctx2 := &fakeCtx{}
	w2 := testWorld()
	mod2 := NewChestIndex()
	m2 := NewManager(ctx2, w2, hacksPath, []Module{mod2})
	_, _ = m2.Command(".find diamond")
	if len(ctx2.said) != 1 || !strings.Contains(ctx2.said[0], "x12 at 42 70 -15") {
		t.Fatalf("expected persisted chest to reload in session 2, got %v", ctx2.said)
	}

	// Cap at 500 containers: inserting 520 keeps at most 500.
	modCap := NewChestIndex()
	for i := range 520 {
		key := fmt.Sprintf("0:%d:64:0", i)
		modCap.entries[key] = &indexedContainer{
			Dimension: 0, X: int32(i), Y: 64, Z: 0,
			Items:     map[string]int{"minecraft:diamond": 1},
			UpdatedAt: int64(i + 1),
		}
	}
	modCap.evictExcess()
	if len(modCap.entries) != chestindexMaxEntries {
		t.Fatalf("expected cap at %d entries, got %d", chestindexMaxEntries, len(modCap.entries))
	}
	if _, ok := modCap.entries["0:0:64:0"]; ok {
		t.Fatalf("expected oldest entry to be evicted")
	}
	if _, ok := modCap.entries["0:519:64:0"]; !ok {
		t.Fatalf("expected newest entry to be retained")
	}
}

func TestChestIndex_PerTargetPersistenceAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")

	w := testWorld()
	w.ItemNames[30] = "minecraft:diamond"
	w.ItemNames[31] = "minecraft:emerald"

	modA := NewChestIndex()
	modA.SetTarget("realm:101")
	mA := NewManager(&fakeCtx{}, w, hacksPath, []Module{modA})
	_ = mA.SetEnabled("chestindex", true)
	openAndIndex(mA, 1, protocol.BlockPos{10, 64, 10}, item(30, 8))
	mA.Stop()

	modB := NewChestIndex()
	modB.SetTarget("realm:202")
	mB := NewManager(&fakeCtx{}, w, hacksPath, []Module{modB})
	_ = mB.SetEnabled("chestindex", true)
	openAndIndex(mB, 2, protocol.BlockPos{20, 64, 20}, item(31, 4))
	mB.Stop()

	// Target A must not see Target B's chests and vice versa.
	if got := modA.Search("emerald", nil); len(got) != 0 {
		t.Fatalf("realm:101 leaked emerald from realm:202: %+v", got)
	}
	if got := modB.Search("diamond", nil); len(got) != 0 {
		t.Fatalf("realm:202 leaked diamond from realm:101: %+v", got)
	}

	// Reload Target A in a fresh session (SetTarget called after NewManager).
	modA2 := NewChestIndex()
	_ = NewManager(&fakeCtx{}, testWorld(), hacksPath, []Module{modA2})
	modA2.SetTarget("realm:101")
	gotA := modA2.Search("diamond", nil)
	if len(gotA) != 1 || gotA[0].Count != 8 || gotA[0].X != 10 {
		t.Fatalf("reloaded realm:101 = %+v, want 1 chest with 8 diamonds at x=10", gotA)
	}

	// No leftover temp files.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestChestIndex_FuzzyMatchingResultCountAndDisabled(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[10] = "minecraft:diamond_pickaxe"
	w.ItemNames[11] = "minecraft:golden_apple"
	w.ItemNames[12] = "minecraft:iron_ingot"

	mod := NewChestIndex()
	m := NewManager(ctx, w, "", []Module{mod})

	// While disabled, opening containers must not record anything.
	openAndIndex(m, 1, protocol.BlockPos{1, 64, 1}, item(10, 1))
	if got := mod.Search("", nil); len(got) != 0 {
		t.Fatalf("disabled ChestIndex recorded container: %+v", got)
	}

	_ = m.SetEnabled("chestindex", true)
	openAndIndex(m, 2, protocol.BlockPos{5, 64, 0}, item(10, 2), item(11, 5))
	openAndIndex(m, 3, protocol.BlockPos{15, 64, 0}, item(12, 16))

	for _, q := range []string{"diam", "dia pick", "diamnd", "pckx", "gold app", "iron ingot", "minecraft:golden_apple"} {
		if got := mod.Search(q, nil); len(got) == 0 {
			t.Errorf("expected fuzzy query %q to match, got 0", q)
		}
	}
	if got := mod.Search("netherite", nil); len(got) != 0 {
		t.Errorf("unexpected match for netherite: %+v", got)
	}

	// Total item count and container count in .find output.
	ctx.said = nil
	_, _ = m.Command(".find dia pick")
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "in 1 container, nearest first") {
		t.Fatalf("expected total count in .find output, got %v", ctx.said)
	}
}

// A failed save must keep the changes so the next flush writes them.
func TestChestIndexKeepsChangesWhenSaveFails(t *testing.T) {
	dir := t.TempDir()
	mod := NewChestIndex()
	mod.setConfigDir(dir)
	block := mod.path
	if err := os.Mkdir(block, 0o700); err != nil { // a directory where the file should go
		t.Fatal(err)
	}
	mod.mu.Lock()
	mod.entries["0:1:64:2"] = &indexedContainer{X: 1, Y: 64, Z: 2, Items: map[string]int{"minecraft:diamond": 3}, UpdatedAt: 1}
	mod.dirty = true
	mod.mu.Unlock()

	if err := mod.flushToDisk(); err == nil {
		t.Fatal("flush into a directory succeeded")
	}
	if !mod.dirty {
		t.Fatal("failed flush cleared dirty")
	}
	mod.mu.Lock()
	mod.saveLocked()
	stillDirty := mod.dirty
	mod.mu.Unlock()
	if !stillDirty {
		t.Fatal("failed saveLocked cleared dirty")
	}

	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := mod.flushToDisk(); err != nil || mod.dirty {
		t.Fatalf("retry: err %v dirty %v", err, mod.dirty)
	}
	data, err := os.ReadFile(block)
	if err != nil || !strings.Contains(string(data), "minecraft:diamond") {
		t.Fatalf("retry did not write the entry: %v %s", err, data)
	}
}

// chestIndexRig is a manager with a running ChestIndex in a world where a diamond is item 30.
func chestIndexRig(t *testing.T) (*Manager, *World, *ChestIndex) {
	t.Helper()
	w := testWorld()
	w.ItemNames[30] = "minecraft:diamond"
	mod := NewChestIndex()
	m := NewManager(&fakeCtx{}, w, "", []Module{mod})
	if err := m.SetEnabled("chestindex", true); err != nil {
		t.Fatal(err)
	}
	return m, w, mod
}

// openChest replays what BDS sends when a player opens the chest at pos: the items, the lid of the
// half that stands for the chest, and the items again.
func openChest(m *Manager, winID byte, pos, lead protocol.BlockPos, slots, diamonds int) {
	content := make([]protocol.ItemInstance, slots)
	content[0] = item(30, uint16(diamonds))
	m.HandleServer(&packet.ContainerOpen{WindowID: winID, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: pos})
	m.HandleServer(&packet.InventoryContent{WindowID: uint32(winID), Content: content})
	m.HandleServer(&packet.BlockEvent{Position: lead, EventType: packet.BlockEventChangeChestState, EventData: 1})
	m.HandleServer(&packet.InventoryContent{WindowID: uint32(winID), Content: content})
	m.HandleServer(&packet.BlockEvent{Position: lead, EventType: packet.BlockEventChangeChestState})
	m.HandleServer(&packet.ContainerClose{WindowID: winID})
}

func TestChestIndexCountsADoubleChestOnce(t *testing.T) {
	m, _, mod := chestIndexRig(t)
	left, right := protocol.BlockPos{212, 71, 210}, protocol.BlockPos{213, 71, 210}
	openChest(m, 2, left, left, 54, 12)
	openChest(m, 3, right, left, 54, 12)
	if got := mod.Search("diamond", nil); len(got) != 1 || got[0].Count != 12 || got[0].X != 212 {
		t.Fatalf("one double chest with 12 diamonds is indexed as %+v", got)
	}
	// Later contents count wherever it was opened from.
	openChest(m, 4, right, left, 54, 5)
	if got := mod.Search("diamond", nil); len(got) != 1 || got[0].Count != 5 {
		t.Fatalf("after taking 7 out: %+v", got)
	}
	// The next double chest in the row and the single chest beside it are containers of their own.
	openChest(m, 5, protocol.BlockPos{214, 71, 210}, protocol.BlockPos{215, 71, 210}, 54, 12)
	openChest(m, 6, protocol.BlockPos{211, 71, 210}, protocol.BlockPos{212, 71, 210}, 27, 1)
	if got := mod.Search("diamond", nil); len(got) != 3 {
		t.Fatalf("want three containers, got %+v", got)
	}
	// Someone else opening a chest elsewhere says nothing about ours.
	openChest(m, 7, protocol.BlockPos{300, 71, 210}, protocol.BlockPos{310, 71, 210}, 54, 2)
	if got := mod.Search("diamond", nil); len(got) != 4 || got[2].X != 300 && got[1].X != 300 && got[3].X != 300 {
		t.Fatalf("a chest took the position of a far one: %+v", got)
	}
}

func TestChestIndexForgetsBrokenChestsAndMergesEnderChests(t *testing.T) {
	m, w, mod := chestIndexRig(t)
	rid := func(name string) uint32 {
		for id := range xray.ResolveBlockHashes(name) {
			return id
		}
		t.Fatalf("no block %s", name)
		return 0
	}
	a, b := protocol.BlockPos{1, 64, 0}, protocol.BlockPos{5, 64, 0}
	openChest(m, 1, a, a, 27, 3)
	openChest(m, 2, b, b, 27, 4)
	m.HandleServer(&packet.UpdateBlock{Position: a, NewBlockRuntimeID: rid("chest")})
	m.HandleServer(&packet.UpdateBlock{Position: a, NewBlockRuntimeID: rid("air"), Layer: 1}) // no longer waterlogged
	if got := mod.Search("diamond", nil); len(got) != 2 {
		t.Fatalf("a chest that still stands was forgotten: %+v", got)
	}
	m.HandleServer(&packet.UpdateBlock{Position: a, NewBlockRuntimeID: rid("air")})
	m.HandleServer(&packet.UpdateSubChunkBlocks{Blocks: []protocol.BlockChangeEntry{{BlockPos: b, BlockRuntimeID: rid("water")}}})
	if got := mod.Search("diamond", nil); len(got) != 0 {
		t.Fatalf("broken chests are still listed: %+v", got)
	}

	w.BlockAt = func(int32, int32, int32) (string, bool) { return "minecraft:ender_chest", true }
	openChest(m, 3, a, a, 27, 9)
	openChest(m, 4, b, b, 27, 9)
	if got := mod.Search("diamond", nil); len(got) != 1 || got[0].Count != 9 || got[0].X != 5 {
		t.Fatalf("every ender chest holds the same 9 diamonds, got %+v", got)
	}
}
