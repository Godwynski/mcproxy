package mcstructure

import (
	"reflect"
	"testing"
)

func TestEncodeCellsReadsBack(t *testing.T) {
	stairs := map[string]any{"weirdo_direction": int32(3), "upside_down_bit": true, "minecraft:corner": "none"}
	cells := []Cell{
		{Pos: Pos{-3, 70, 8}, Name: "minecraft:oak_stairs", States: stairs},
		{Pos: Pos{-1, 71, 9}, Name: "stone"},
		{Pos: Pos{-2, 70, 8}, Name: "minecraft:air"},
		{Pos: Pos{-1, 71, 9}, Name: "minecraft:dirt"}, // the place is taken
	}
	raw, origin, err := EncodeCells(cells)
	if err != nil {
		t.Fatal(err)
	}
	if origin != (Pos{-3, 70, 8}) {
		t.Fatalf("origin %v", origin)
	}
	st, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size != [3]int32{3, 2, 2} || st.Origin != [3]int32{-3, 70, 8} || st.Skipped != 0 {
		t.Fatalf("%v %v %d", st.Size, st.Origin, st.Skipped)
	}
	bp := st.Transform("x", origin, 0, "none")
	got := map[Pos]PlacedBlock{}
	for _, b := range bp.Blocks {
		got[b.Pos] = b
	}
	if len(got) != 2 || got[cells[1].Pos].Name != "minecraft:stone" || got[cells[0].Pos].Name != "minecraft:oak_stairs" {
		t.Fatalf("%+v", bp.Blocks)
	}
	if back := normalizeStates(got[cells[0].Pos].States); !reflect.DeepEqual(back, stairs) {
		t.Fatalf("states %#v", back)
	}
	var air []Pos
	st.ForEachAir(func(p Pos) bool { air = append(air, p); return true })
	if !reflect.DeepEqual(air, []Pos{{X: 1}}) {
		t.Fatalf("air %v", air)
	}
}

func TestEncodeCellsLargeAndRefused(t *testing.T) {
	shape, err := ShapeCells(Shape{Kind: "box", B: Pos{99, 99, 9}})
	if err != nil {
		t.Fatal(err)
	}
	cells := make([]Cell, len(shape))
	for i, p := range shape {
		cells[i] = Cell{Pos: p, Name: "minecraft:stone"}
	}
	raw, _, err := EncodeCells(cells)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := Parse(raw); err != nil || len(st.Blocks) != maxCells {
		t.Fatal(err)
	}
	for _, bad := range [][]Cell{nil, {{Name: "stone"}, {Pos: Pos{Y: 600}, Name: "stone"}}, {{Name: "stone"}, {Pos: Pos{X: 3000, Z: 3000}, Name: "stone"}}} {
		if _, _, err := EncodeCells(bad); err == nil {
			t.Errorf("%v was saved", bad)
		}
	}
}
