package mcstructure

import (
	"reflect"
	"testing"
)

type testWorld map[Pos]Cell

// at is a loaded world of air around the blocks; nothing at X 100 and beyond is loaded.
func (w testWorld) at(p Pos) (string, map[string]any, bool) {
	if p.X >= 100 {
		return "", nil, false
	}
	if c, ok := w[p]; ok {
		return c.Name, c.States, true
	}
	return "minecraft:air", nil, true
}

func byPos(cells []Cell) map[Pos]Cell {
	out := map[Pos]Cell{}
	for _, c := range cells {
		out[c.Pos] = c
	}
	return out
}

var eastStairs = map[string]any{"weirdo_direction": int32(0), "upside_down_bit": false, "minecraft:corner": "none"}

// A turned or mirrored cell faces the way the same block does after Parse and Transform of the file.
func TestTurnCellsMatchesTransform(t *testing.T) {
	cells := []Cell{
		{Pos: Pos{0, 0, 0}, Name: "minecraft:oak_stairs", States: eastStairs},
		{Pos: Pos{2, 0, 1}, Name: "minecraft:oak_log", States: map[string]any{"pillar_axis": "x"}},
	}
	raw, origin, err := EncodeCells(cells)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, rot := range []int{0, 90, 180, 270} {
		for _, mir := range []string{"none", "x", "z"} {
			turned := TurnCells(cells, origin, rot, mir)
			bp := st.Transform("t", origin, rot, mir)
			shift := Pos{bp.Blocks[0].Pos.X - turned[0].Pos.X, 0, bp.Blocks[0].Pos.Z - turned[0].Pos.Z}
			for i, b := range bp.Blocks {
				at := turned[i].Pos
				if b.Pos != (Pos{at.X + shift.X, at.Y, at.Z + shift.Z}) || !reflect.DeepEqual(normalizeStates(b.States), turned[i].States) {
					t.Errorf("%d %s: %v %v, file gives %v %v", rot, mir, at, turned[i].States, b.Pos, b.States)
				}
			}
		}
	}
}

func TestCopiesKeepTheFirstCell(t *testing.T) {
	pivot := Pos{5, 0, 5}
	cells := []Cell{{Pos: Pos{7, 0, 5}, Name: "minecraft:oak_stairs", States: eastStairs}, {Pos: pivot, Name: "minecraft:stone"}}
	facing := func(c Cell) any { return c.States["weirdo_direction"] }

	got, err := MirrorCells(cells, pivot, "x")
	if m := byPos(got); err != nil || len(got) != 3 || facing(m[Pos{3, 0, 5}]) != int32(1) || facing(m[Pos{7, 0, 5}]) != int32(0) {
		t.Errorf("mirror x: %v %v", got, err)
	}
	if got, err = MirrorCells(cells, pivot, "both"); err != nil || len(got) != 3 {
		t.Errorf("mirror both: %v %v", got, err)
	}
	got, err = RadialCells(cells, pivot)
	if m := byPos(got); err != nil || len(got) != 5 || facing(m[Pos{5, 0, 7}]) != int32(2) || facing(m[Pos{5, 0, 3}]) != int32(3) || facing(m[Pos{3, 0, 5}]) != int32(1) {
		t.Errorf("radial: %v %v", got, err)
	}
	got, err = RepeatCells(cells, Pos{X: -2}, 3)
	if m := byPos(got); err != nil || len(got) != 4 || m[pivot].Name != "minecraft:stone" || m[Pos{3, 0, 5}].Name == "" || m[Pos{1, 0, 5}].Name != "minecraft:stone" {
		t.Errorf("repeat: %v %v", got, err)
	}
	many := make([]Cell, maxCells/2+1)
	for _, f := range []func() ([]Cell, error){
		func() ([]Cell, error) { return MirrorCells(cells, pivot, "y") },
		func() ([]Cell, error) { return MirrorCells(many, pivot, "x") },
		func() ([]Cell, error) { return RadialCells(many, pivot) },
		func() ([]Cell, error) { return RepeatCells(many, Pos{Y: 1}, 2) },
		func() ([]Cell, error) { return RepeatCells(cells, Pos{Y: 1}, 0) },
		func() ([]Cell, error) { return RepeatCells(cells, Pos{Y: 1}, 1<<62) },
	} {
		if got, err := f(); err == nil || got != nil {
			t.Errorf("accepted: %d cells", len(got))
		}
	}
}

func TestExtendCells(t *testing.T) {
	w := testWorld{}
	for x := int32(0); x < 4; x++ {
		for z := int32(0); z < 3; z++ {
			w[Pos{x, 0, z}] = Cell{Name: "minecraft:stone"}
		}
	}
	w[Pos{1, 1, 1}] = Cell{Name: "minecraft:dirt"}  // covers its stone
	w[Pos{4, 0, 0}] = Cell{Name: "minecraft:dirt"}  // another block beside the patch
	w[Pos{5, 0, 0}] = Cell{Name: "minecraft:stone"} // not connected
	got := ExtendCells(Pos{}, 1, 100, w.at)
	if len(got) != 11 || got[0].Pos != (Pos{Y: 1}) || got[0].Name != "minecraft:stone" {
		t.Fatalf("%d %v", len(got), got)
	}
	for _, c := range got {
		if c.Pos.Y != 1 || c.Pos.X > 3 || c.Pos == (Pos{1, 1, 1}) {
			t.Errorf("wrong cell %v", c.Pos)
		}
	}
	if side := ExtendCells(Pos{}, 4, 100, w.at); len(side) != 3 || side[0].Pos.X != -1 {
		t.Errorf("west side: %v", side)
	}
	if got := ExtendCells(Pos{}, 1, 4, w.at); len(got) != 4 {
		t.Errorf("limit: %d", len(got))
	}
	for name, got := range map[string][]Cell{
		"air":      ExtendCells(Pos{Y: 9}, 1, 10, w.at),
		"unloaded": ExtendCells(Pos{X: 100}, 1, 10, w.at),
		"no face":  ExtendCells(Pos{}, 6, 10, w.at),
		"no limit": ExtendCells(Pos{}, 1, 0, w.at),
	} {
		if got != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestReplaceAndCopyCells(t *testing.T) {
	upside := map[string]any{"weirdo_direction": int32(2), "upside_down_bit": true, "minecraft:corner": "none"}
	w := testWorld{
		{0, 0, 0}: {Name: "minecraft:oak_stairs", States: upside},
		{1, 0, 0}: {Name: "minecraft:oak_log", States: map[string]any{"pillar_axis": "z"}},
		{2, 0, 0}: {Name: "minecraft:stone"},
	}
	got, err := ReplaceCells(Pos{2, 0, 0}, Pos{}, "oak_stairs", "spruce_stairs", w.at)
	if err != nil || len(got) != 1 || got[0].Name != "minecraft:spruce_stairs" || !reflect.DeepEqual(got[0].States, upside) {
		t.Fatalf("stairs: %v %v", got, err)
	}
	got, err = ReplaceCells(Pos{}, Pos{2, 0, 0}, "minecraft:oak_log", "minecraft:spruce_log", w.at)
	if err != nil || len(got) != 1 || got[0].States["pillar_axis"] != "z" {
		t.Fatalf("log: %v %v", got, err)
	}
	for _, bad := range [][4]any{
		{Pos{}, Pos{2, 0, 0}, "stone", "no_such_block"},
		{Pos{}, Pos{2, 0, 0}, "no_such_block", "stone"},
		{Pos{99, 0, 0}, Pos{100, 0, 0}, "stone", "dirt"}, // partly not loaded
		{Pos{}, Pos{256, 0, 0}, "stone", "dirt"},
	} {
		if got, err := ReplaceCells(bad[0].(Pos), bad[1].(Pos), bad[2].(string), bad[3].(string), w.at); err == nil || got != nil {
			t.Errorf("%v accepted: %v", bad, got)
		}
	}

	cells, missing, err := CopyCells(Pos{}, Pos{2, 1, 0}, w.at)
	if err != nil || missing != 0 || len(cells) != 6 || byPos(cells)[Pos{0, 1, 0}].Name != "minecraft:air" || !reflect.DeepEqual(cells[0].States, upside) {
		t.Fatalf("copy: %v %d %v", cells, missing, err)
	}
	if cells, missing, err = CopyCells(Pos{98, 0, 0}, Pos{101, 0, 0}, w.at); err != nil || missing != 2 || len(cells) != 2 {
		t.Errorf("copy past the loaded area: %v %d %v", cells, missing, err)
	}
	if _, _, err = CopyCells(Pos{}, Pos{99, 99, 10}, w.at); err != errTooMany {
		t.Errorf("too big a copy: %v", err)
	}
}

func TestLevelCells(t *testing.T) {
	w := testWorld{
		{0, 2, 0}: {Name: "minecraft:dirt"},
		{1, 2, 0}: {Name: "minecraft:chest"}, // stays, with what is in it
		{0, 1, 0}: {Name: "minecraft:stone"},
		{1, 1, 0}: {Name: "minecraft:water"},
		{2, 1, 0}: {Name: "minecraft:poppy"},
	}
	got, err := LevelCells(Pos{}, Pos{2, 2, 0}, 1, "dirt", w.at)
	if err != nil {
		t.Fatal(err)
	}
	want := map[Pos]string{{0, 2, 0}: "minecraft:air", {1, 1, 0}: "minecraft:dirt", {2, 1, 0}: "minecraft:dirt",
		{0, 0, 0}: "minecraft:dirt", {1, 0, 0}: "minecraft:dirt", {2, 0, 0}: "minecraft:dirt"}
	names := map[Pos]string{}
	for _, c := range got {
		names[c.Pos] = c.Name
	}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("level: %v", names)
	}
	if _, err := LevelCells(Pos{99, 0, 0}, Pos{100, 2, 0}, 1, "dirt", w.at); err != errNotLoaded {
		t.Errorf("not loaded: %v", err)
	}
	if _, err := LevelCells(Pos{}, Pos{99, 99, 10}, 99, "dirt", w.at); err != errTooMany {
		t.Errorf("too much: %v", err)
	}
	read := 0
	count := func(Pos) (string, map[string]any, bool) { read++; return "minecraft:air", nil, true }
	if _, err := ReplaceCells(Pos{}, Pos{255, 255, 255}, "stone", "dirt", count); err != errTooWide || read != 0 {
		t.Errorf("a box that takes seconds to look through: %v after %d blocks", err, read)
	}
	if _, err := ReplaceCells(Pos{}, Pos{99, 99, 49}, "stone", "dirt", count); err != nil || read != maxLook {
		t.Errorf("exactly the limit: %v after %d blocks", err, read)
	}
	if _, err := LevelCells(Pos{}, Pos{}, 0, "nope", w.at); err == nil {
		t.Error("unknown fill accepted")
	}
}
