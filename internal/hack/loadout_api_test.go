package hack

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestLiveStateShowsEquipmentAndWear(t *testing.T) {
	w := testWorld()
	w.ItemNames[900], w.ItemNames[901] = "minecraft:iron_boots", "minecraft:shield"
	mgr := NewManager(&fakeCtx{}, w, "", nil)

	data, _ := json.Marshal(mgr.LiveState())
	if s := string(data); !strings.Contains(s, `"armor":[]`) || strings.Contains(s, "offhand") {
		t.Fatalf("nothing worn: %s", s)
	}

	worn := item(900, 1)
	worn.Stack.NBTData = map[string]any{"Damage": int32(5000)} // worn past its maximum
	w.Armour[3] = worn
	w.Offhand = item(901, 1)
	w.Inventory[0] = item(10, 1) // a totem cannot wear
	w.Inventory[2] = item(11, 1) // diamond sword, new
	st := mgr.LiveState()

	if len(st.Armor) != 1 || st.Armor[0].Slot != 3 || st.Armor[0].MaxDurability != 195 || st.Armor[0].Durability == nil || *st.Armor[0].Durability != 0 {
		t.Fatalf("armor = %+v", st.Armor)
	}
	if st.Offhand == nil || st.Offhand.Name != "minecraft:shield" || *st.Offhand.Durability != 336 {
		t.Fatalf("offhand = %+v", st.Offhand)
	}
	data, _ = json.Marshal(st.Items)
	want := `[{"slot":0,"name":"minecraft:totem_of_undying","count":1},{"slot":2,"name":"minecraft:diamond_sword","count":1,"durability":1562,"max_durability":1562}]`
	if string(data) != want {
		t.Fatalf("items = %s", data)
	}
	w.Armour = []protocol.ItemInstance{} // the server has not sent armour yet
	if got := mgr.LiveState().Armor; len(got) != 0 {
		t.Fatalf("armor = %+v", got)
	}
}

func TestRenamePresetNeverOverwrites(t *testing.T) {
	for name, path := range map[string]string{"disk": filepath.Join(t.TempDir(), "hacks.json"), "memory": ""} {
		t.Run(name, func(t *testing.T) {
			m := NewManager(&fakeCtx{}, testWorld(), path, nil)
			for _, p := range []string{"base", "other"} {
				if err := m.SavePreset(p); err != nil {
					t.Fatal(err)
				}
			}
			for _, tc := range []struct {
				from, to string
				want     error
			}{
				{"base", "", ErrInvalidPresetName},
				{"base", strings.Repeat("a", 49), ErrInvalidPresetName},
				{"gone", "new", ErrPresetNotFound},
				{"base", "other", ErrPresetExists},
				{"base", "base", ErrPresetExists},
				{"base", "Base", nil}, // names are case-sensitive
				{"Base", strings.Repeat("a", 48), nil},
			} {
				if err := m.RenamePreset(tc.from, tc.to); !errors.Is(err, tc.want) {
					t.Fatalf("rename %q to %q: %v, want %v", tc.from, tc.to, err, tc.want)
				}
			}
			names, err := m.ListPresets()
			if err != nil || strings.Join(names, ",") != strings.Repeat("a", 48)+",other" {
				t.Fatalf("presets = %v %v", names, err)
			}
		})
	}
}

func TestForgetOneChest(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Manager, *ChestIndex) {
		ci := NewChestIndex()
		m := NewManager(&fakeCtx{}, testWorld(), filepath.Join(dir, "hacks.json"), []Module{ci})
		return m, ci
	}
	m, ci := open()
	if err := m.SetEnabled("chestindex", true); err != nil {
		t.Fatal(err)
	}
	openAndIndex(m, 1, protocol.BlockPos{1, 64, 1}, item(11, 1))
	openAndIndex(m, 2, protocol.BlockPos{5, 64, 1}, item(11, 1))

	for _, miss := range [][4]int32{{1, 1, 64, 1}, {0, 2, 64, 1}} {
		if ok, err := ci.Forget(miss[0], miss[1], miss[2], miss[3]); ok || err != nil {
			t.Fatalf("forget %v = %v %v", miss, ok, err)
		}
	}
	if ok, err := ci.Forget(0, 1, 64, 1); !ok || err != nil {
		t.Fatalf("forget = %v %v", ok, err)
	}
	_, saved := open()
	if got := saved.Search("", nil); len(got) != 1 || got[0].X != 5 {
		t.Fatalf("saved index = %+v", got)
	}
}
