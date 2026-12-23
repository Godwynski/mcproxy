package mcstructure

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

type testPaletteEntry struct {
	Name    string         `nbt:"name"`
	States  map[string]any `nbt:"states"`
	Version int32          `nbt:"version"`
}

func encodeTestMCStructure(t *testing.T, sx, sy, sz int32, palette []testPaletteEntry, voxels map[[3]int32]int32, gzipped bool) []byte {
	t.Helper()
	vol := int(sx * sy * sz)
	indices := make([]int32, vol)
	for i := range indices {
		indices[i] = -1
	}
	for pos, pIdx := range voxels {
		idx := (pos[0]*sy+pos[1])*sz + pos[2]
		indices[idx] = pIdx
	}

	doc := map[string]any{
		"format_version":         int32(1),
		"size":                   []int32{sx, sy, sz},
		"structure_world_origin": []int32{10, 64, 20},
		"structure": map[string]any{
			"block_indices": [][]int32{indices, make([]int32, vol)},
			"palette": map[string]any{
				"default": map[string]any{
					"block_palette": palette,
				},
			},
		},
	}
	raw, err := nbt.MarshalEncoding(doc, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("MarshalEncoding: %v", err)
	}
	if !gzipped {
		return raw
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseAndLoadFileUncompressedAndGzipped(t *testing.T) {
	palette := []testPaletteEntry{
		{Name: "minecraft:air"},
		{Name: "minecraft:stone"},
		{Name: "minecraft:barrier"},
		{Name: "minecraft:water", States: map[string]any{"liquid_depth": int32(0)}},
		{Name: "minecraft:oak_door", States: map[string]any{"upper_block_bit": uint8(0), "direction": int32(1)}},
		{Name: "minecraft:oak_door", States: map[string]any{"upper_block_bit": uint8(1), "direction": int32(1)}},
		{Name: "minecraft:bed", States: map[string]any{"head_piece_bit": uint8(0), "direction": int32(2)}},
		{Name: "minecraft:bed", States: map[string]any{"head_piece_bit": uint8(1), "direction": int32(2)}},
		{Name: "minecraft:structure_block"},
		{Name: "minecraft:command_block"},
	}
	voxels := map[[3]int32]int32{
		{0, 0, 0}: 1, // stone
		{1, 0, 0}: 0, // air (ignored silently)
		{2, 0, 0}: 2, // barrier (skipped)
		{0, 1, 0}: 3, // water (skipped)
		{1, 1, 0}: 4, // oak_door bottom (kept, under its Bedrock name)
		{1, 2, 0}: 5, // oak_door upper (ignored silently)
		{2, 1, 0}: 6, // bed foot (kept)
		{2, 1, 1}: 7, // bed head (ignored silently)
		{0, 2, 1}: 8, // structure_block (skipped)
		{1, 0, 1}: 9, // command_block (skipped)
	}

	raw := encodeTestMCStructure(t, 3, 3, 2, palette, voxels, false)
	gzRaw := encodeTestMCStructure(t, 3, 3, 2, palette, voxels, true)

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"raw", raw},
		{"gzip", gzRaw},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.mcstructure")
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			st, err := LoadFile(path)
			if err != nil {
				t.Fatalf("LoadFile: %v", err)
			}
			if st.Size != [3]int32{3, 3, 2} {
				t.Fatalf("Size = %v, want [3 3 2]", st.Size)
			}
			if len(st.Blocks) != 3 {
				t.Fatalf("len(Blocks) = %d, want 3 (stone, oak_door bottom, bed foot)", len(st.Blocks))
			}
			if st.Skipped != 4 {
				t.Fatalf("Skipped = %d, want 4 (barrier, water, structure_block, command_block)", st.Skipped)
			}
			if st.Blocks[0].Name != "minecraft:stone" || st.Blocks[0].X != 0 || st.Blocks[0].Y != 0 || st.Blocks[0].Z != 0 {
				t.Fatalf("unexpected first block: %+v", st.Blocks[0])
			}
			if st.Blocks[1].Name != "minecraft:wooden_door" || st.Blocks[1].X != 1 || st.Blocks[1].Y != 1 || st.Blocks[1].Z != 0 {
				t.Fatalf("unexpected door block: %+v", st.Blocks[1])
			}
			if st.Blocks[2].Name != "minecraft:bed" || st.Blocks[2].X != 2 || st.Blocks[2].Y != 1 || st.Blocks[2].Z != 0 {
				t.Fatalf("unexpected bed block: %+v", st.Blocks[2])
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse(nil); err == nil {
		t.Fatal("expected error for empty data")
	}
	if _, err := Parse([]byte{0x1f, 0x8b, 0x00, 0x00}); err == nil {
		t.Fatal("expected error for invalid gzip")
	}

	// Volume mismatch.
	doc := map[string]any{
		"size": []int32{2, 2, 2},
		"structure": map[string]any{
			"block_indices": [][]int32{{0, 0}},
			"palette": map[string]any{
				"default": map[string]any{
					"block_palette": []testPaletteEntry{{Name: "minecraft:stone"}},
				},
			},
		},
	}
	raw, err := nbt.MarshalEncoding(doc, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(raw); err == nil {
		t.Fatal("expected error for block_indices length mismatch")
	}

	// Non-positive size.
	doc["size"] = []int32{0, 2, 2}
	raw, _ = nbt.MarshalEncoding(doc, nbt.LittleEndian)
	if _, err := Parse(raw); err == nil {
		t.Fatal("expected error for zero dimension")
	}
}

func TestHashBlockStateMatchesXrayAndHandlesNBTBytes(t *testing.T) {
	states := map[string]any{
		"pillar_axis":    "x",
		"growth":         int32(3),
		"persistent_bit": true,
	}
	if got, want := HashBlockState("minecraft:oak_log", states), xray.Hash("minecraft:oak_log", states); got != want {
		t.Fatalf("HashBlockState = %#x, xray.Hash = %#x", got, want)
	}

	// Must not panic on uint8/int8/int16/int64/int state values decoded from raw NBT.
	nbtStates := map[string]any{
		"persistent_bit": uint8(1),
		"update_bit":     int8(0),
		"growth":         int16(3),
		"age":            int64(2),
		"count":          int(5),
		"pillar_axis":    "x",
	}
	h := HashBlockState("minecraft:oak_leaves", nbtStates)
	want := xray.Hash("minecraft:oak_leaves", map[string]any{
		"persistent_bit": true,
		"update_bit":     false,
		"growth":         int32(3),
		"age":            int32(2),
		"count":          int32(5),
		"pillar_axis":    "x",
	})
	if h != want {
		t.Fatalf("HashBlockState with NBT integer/byte types = %#x, want %#x", h, want)
	}
}

func TestTransformRotationsAndMirrors(t *testing.T) {
	st := &Structure{
		Size: [3]int32{3, 2, 2}, // X: 0..2, Y: 0..1, Z: 0..1
		Blocks: []Block{
			{
				X: 0, Y: 0, Z: 0,
				Name:     "minecraft:oak_stairs",
				States:   map[string]any{"weirdo_direction": int32(0)}, // east (+X)
				ItemName: "minecraft:oak_stairs",
			},
			{
				X: 2, Y: 1, Z: 1,
				Name:     "minecraft:oak_log",
				States:   map[string]any{"pillar_axis": "x"},
				ItemName: "minecraft:oak_log",
			},
			{
				X: 1, Y: 0, Z: 1,
				Name:     "minecraft:chest",
				States:   map[string]any{"minecraft:cardinal_direction": "north"},
				ItemName: "minecraft:chest",
			},
			{
				X: 0, Y: 1, Z: 0,
				Name:     "minecraft:wall_torch",
				States:   map[string]any{"torch_facing_direction": "east"},
				ItemName: "minecraft:torch",
			},
		},
	}

	origin := Pos{100, 64, 200}

	// 90° CW: (x, z) -> (sz-1-z, x), new size = (2, 2, 3)
	bp90 := st.Transform("house", origin, 90, "none")
	if bp90.Size != [3]int32{2, 2, 3} {
		t.Fatalf("90 deg size = %v, want [2 2 3]", bp90.Size)
	}
	// Block 0: (0,0,0) -> (1,0,0); stairs east (+X) -> south (+Z = weirdo_direction 2)
	b0 := bp90.Blocks[0]
	if b0.Pos != (Pos{101, 64, 200}) || b0.States["weirdo_direction"] != int32(2) {
		t.Fatalf("rot 90 stairs = %+v", b0)
	}
	// Block 1: (2,1,1) -> (0,1,2); pillar_axis "x" -> "z"
	b1 := bp90.Blocks[1]
	if b1.Pos != (Pos{100, 65, 202}) || b1.States["pillar_axis"] != "z" {
		t.Fatalf("rot 90 log = %+v", b1)
	}
	// Block 2: chest north -> east
	if bp90.Blocks[2].States["minecraft:cardinal_direction"] != "east" {
		t.Fatalf("rot 90 chest facing = %v, want east", bp90.Blocks[2].States["minecraft:cardinal_direction"])
	}
	// Block 3: wall_torch east -> south
	if bp90.Blocks[3].States["torch_facing_direction"] != "south" {
		t.Fatalf("rot 90 torch facing = %v, want south", bp90.Blocks[3].States["torch_facing_direction"])
	}

	// 4 x 90° == 0° identity.
	bp0 := st.Transform("house", origin, 0, "none")
	bp360 := st.Transform("house", origin, 360, "none")
	for i := range bp0.Blocks {
		if bp0.Blocks[i].Pos != bp360.Blocks[i].Pos || bp0.Blocks[i].ExactHash != bp360.Blocks[i].ExactHash {
			t.Fatalf("360 deg mismatch at %d: %+v vs %+v", i, bp0.Blocks[i], bp360.Blocks[i])
		}
	}

	// Mirror X: (x, z) -> (sx-1-x, z); east (+X) flips to west (-X).
	bpMirX := st.Transform("house", origin, 0, "x")
	if bpMirX.Blocks[0].Pos != (Pos{102, 64, 200}) || bpMirX.Blocks[0].States["weirdo_direction"] != int32(1) {
		t.Fatalf("mirror X stairs = %+v", bpMirX.Blocks[0])
	}
	if bpMirX.Blocks[3].States["torch_facing_direction"] != "west" {
		t.Fatalf("mirror X torch = %v, want west", bpMirX.Blocks[3].States["torch_facing_direction"])
	}
}

func TestResolveSurvivalItemMappings(t *testing.T) {
	cases := []struct {
		name     string
		states   map[string]any
		wantItem string
		wantDbl  bool
		wantSkip bool
	}{
		{"minecraft:planks", map[string]any{"wood_type": "spruce"}, "minecraft:spruce_planks", false, false},
		{"minecraft:wool", map[string]any{"color": "silver"}, "minecraft:light_gray_wool", false, false},
		{"minecraft:concrete", map[string]any{"color": "cyan"}, "minecraft:cyan_concrete", false, false},
		{"minecraft:stained_hardened_clay", map[string]any{"color": "red"}, "minecraft:red_terracotta", false, false},
		{"minecraft:stonebrick", map[string]any{"stone_brick_type": "mossy"}, "minecraft:mossy_stone_bricks", false, false},
		{"minecraft:wooden_slab", map[string]any{"wood_type": "birch"}, "minecraft:birch_slab", false, false},
		{"minecraft:double_wooden_slab", map[string]any{"wood_type": "oak"}, "minecraft:oak_slab", true, false},
		{"minecraft:stone_brick_double_slab", nil, "minecraft:stone_brick_slab", true, false},
		{"minecraft:wall_torch", nil, "minecraft:torch", false, false},
		{"minecraft:redstone_wire", nil, "minecraft:redstone", false, false},
		{"minecraft:standing_sign", nil, "minecraft:oak_sign", false, false},
		{"minecraft:unpowered_repeater", nil, "minecraft:repeater", false, false},
		{"minecraft:lit_furnace", nil, "minecraft:furnace", false, false},
		{"minecraft:barrier", nil, "", false, true},
		{"minecraft:lava", nil, "", false, true},
	}
	for _, tc := range cases {
		item, _, dbl, skip := ResolveSurvivalItem(tc.name, tc.states)
		if item != tc.wantItem || dbl != tc.wantDbl || skip != tc.wantSkip {
			t.Errorf("ResolveSurvivalItem(%q, %v) = (%q, dbl=%v, skip=%v), want (%q, dbl=%v, skip=%v)",
				tc.name, tc.states, item, dbl, skip, tc.wantItem, tc.wantDbl, tc.wantSkip)
		}
	}
}

func TestPlanPlacementSmartOrientationAndSneak(t *testing.T) {
	// Top slab requires ceiling or upper side hit (y=0.85), never bottom floor face 1.
	topSlab := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:oak_slab",
		States: map[string]any{"top_slot_bit": true},
	}
	plan, ok := PlanPlacement(topSlab, func(p Pos) (bool, string) {
		if p == (Pos{0, 64, 0}) {
			return true, "minecraft:stone" // floor only -> invalid for top slab!
		}
		if p == (Pos{1, 65, 0}) {
			return true, "minecraft:chest" // side interactive block -> valid with y=0.85 + sneak!
		}
		return false, ""
	}, false)
	if !ok {
		t.Fatal("expected valid top slab placement against side chest")
	}
	if plan.Face != 4 || plan.Clicked[1] != 0.85 || !plan.NeedSneak {
		t.Fatalf("unexpected top slab plan: %+v", plan)
	}

	// Bottom slab against side block uses y=0.15.
	botSlab := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:oak_slab",
		States: map[string]any{"top_slot_bit": false},
	}
	plan, ok = PlanPlacement(botSlab, func(p Pos) (bool, string) {
		if p == (Pos{-1, 65, 0}) {
			return true, "minecraft:cobblestone"
		}
		return false, ""
	}, false)
	if !ok || plan.Face != 5 || plan.Clicked[1] != 0.15 || plan.NeedSneak {
		t.Fatalf("unexpected bottom slab plan: ok=%v %+v", ok, plan)
	}

	// Upside-down stairs set silent aim yaw and top hit.
	stairs := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:oak_stairs",
		States: map[string]any{"weirdo_direction": int32(3), "upside_down_bit": true},
	}
	plan, ok = PlanPlacement(stairs, func(p Pos) (bool, string) {
		if p == (Pos{0, 66, 0}) {
			return true, "minecraft:stone"
		}
		return false, ""
	}, false)
	if !ok || plan.Face != 0 || !plan.HasAim || plan.AimYaw != 180 {
		t.Fatalf("unexpected stairs plan: ok=%v %+v", ok, plan)
	}

	// Pillar axis "x" prefers east/west support over floor support when both exist.
	logBlock := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:oak_log",
		States: map[string]any{"pillar_axis": "x"},
	}
	plan, ok = PlanPlacement(logBlock, func(p Pos) (bool, string) {
		if p == (Pos{0, 64, 0}) || p == (Pos{1, 65, 0}) {
			return true, "minecraft:stone"
		}
		return false, ""
	}, false)
	if !ok || plan.Face != 4 {
		t.Fatalf("expected pillar_axis=x to pick face 4 over floor face 1, got ok=%v %+v", ok, plan)
	}

	// Wall torch requires matching wall face.
	wallTorch := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:wall_torch",
		States: map[string]any{"torch_facing_direction": "north"},
	}
	if _, ok := PlanPlacement(wallTorch, func(p Pos) (bool, string) {
		return p == (Pos{0, 64, 0}), "minecraft:stone" // floor only -> must fail for north wall torch
	}, false); ok {
		t.Fatal("wall torch should not place on floor")
	}
	plan, ok = PlanPlacement(wallTorch, func(p Pos) (bool, string) {
		return p == (Pos{0, 65, -1}), "minecraft:furnace" // its state names the side the wall is on
	}, false)
	if !ok || plan.Face != 3 || !plan.NeedSneak {
		t.Fatalf("unexpected wall torch plan: ok=%v %+v", ok, plan)
	}

	// Floor-only block rejects side wall support.
	carpet := PlacedBlock{Pos: Pos{0, 65, 0}, Name: "minecraft:white_carpet"}
	if _, ok := PlanPlacement(carpet, func(p Pos) (bool, string) {
		return p == (Pos{1, 65, 0}), "minecraft:stone"
	}, false); ok {
		t.Fatal("carpet should reject side wall support")
	}

	// Double-slab second click targets itself (top face preferred, bottom face fallback).
	dblPlan, ok := PlanPlacement(PlacedBlock{Pos: Pos{5, 65, 5}, Name: "minecraft:oak_double_slab", DoublePlace: true}, nil, true)
	if !ok || dblPlan.Support != (Pos{5, 65, 5}) || dblPlan.Face != 1 || dblPlan.NeedSneak {
		t.Fatalf("unexpected double-slab 2nd plan: ok=%v %+v", ok, dblPlan)
	}
	dblBottomPlan, ok := PlanPlacementWhere(PlacedBlock{Pos: Pos{5, 65, 5}, Name: "minecraft:oak_double_slab", DoublePlace: true}, nil, true, func(p PlacementPlan) bool {
		return p.Face == 0
	})
	if !ok || dblBottomPlan.Face != 0 || dblBottomPlan.Support != (Pos{5, 65, 5}) {
		t.Fatalf("expected double-slab bottom-face fallback, got ok=%v %+v", ok, dblBottomPlan)
	}

	// Modern minecraft:facing_direction string on 6-way block (barrel) and hopper pointing into support.
	barrel := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:barrel",
		States: map[string]any{"minecraft:facing_direction": "up"},
	}
	plan, ok = PlanPlacement(barrel, func(p Pos) (bool, string) {
		return p == (Pos{0, 64, 0}), "minecraft:stone"
	}, false)
	if !ok || !plan.HasAim || plan.AimPitch != 90 {
		t.Fatalf("unexpected modern barrel aim: ok=%v %+v", ok, plan)
	}

	hopper := PlacedBlock{
		Pos:    Pos{0, 65, 0},
		Name:   "minecraft:hopper",
		States: map[string]any{"facing_direction": int32(2)}, // north -> click north neighbor's south face (face 3)
	}
	if _, ok := PlanPlacement(hopper, func(p Pos) (bool, string) {
		return p == (Pos{0, 64, 0}), "minecraft:stone"
	}, false); ok {
		t.Fatal("north-facing hopper should not click floor below")
	}
	plan, ok = PlanPlacement(hopper, func(p Pos) (bool, string) {
		return p == (Pos{0, 65, -1}), "minecraft:chest"
	}, false)
	if !ok || plan.Face != 3 || !plan.NeedSneak {
		t.Fatalf("unexpected hopper plan: ok=%v %+v", ok, plan)
	}
}

func TestPlanAirPlacementClicksTheEmptyCellItself(t *testing.T) {
	stone := PlacedBlock{Pos: Pos{3, 70, -2}, Name: "minecraft:stone"}
	plan, ok := PlanAirPlacement(stone, nil)
	if !ok || plan.Support != stone.Pos || plan.Face != 1 || plan.Clicked != [3]float32{0.5, 1, 0.5} || plan.NeedSneak {
		t.Fatalf("stone air plan = %+v ok=%v, want the target cell's top face", plan, ok)
	}

	// The server fills the cell as if its floor had been clicked, whatever the face, so what needs
	// another face waits for a real neighbour.
	for _, tc := range []struct {
		name   string
		states map[string]any
		want   bool
	}{
		{"oak_slab", map[string]any{"minecraft:vertical_half": "top"}, false},
		{"oak_slab", map[string]any{"minecraft:vertical_half": "bottom"}, true},
		{"oak_stairs", map[string]any{"weirdo_direction": int32(1), "upside_down_bit": true}, false},
		{"oak_stairs", map[string]any{"weirdo_direction": int32(1), "upside_down_bit": false}, true},
		{"oak_log", map[string]any{"pillar_axis": "x"}, false},
		{"oak_log", map[string]any{"pillar_axis": "z"}, false},
		{"oak_log", map[string]any{"pillar_axis": "y"}, true},
		{"trapdoor", map[string]any{"direction": int32(0), "upside_down_bit": true}, false},
	} {
		if _, ok := PlanAirPlacement(PlacedBlock{Pos: Pos{0, 65, 0}, Name: "minecraft:" + tc.name, States: tc.states}, nil); ok != tc.want {
			t.Errorf("%s %v placed in the air: %v, want %v", tc.name, tc.states, ok, tc.want)
		}
	}

	// The click filter sees the in-place plan, so a rejected face falls through to the next one.
	var seen []Pos
	side, ok := PlanAirPlacement(stone, func(p PlacementPlan) bool {
		seen = append(seen, p.Support)
		return p.Face != 1
	})
	if !ok || side.Face == 1 || side.Support != stone.Pos {
		t.Fatalf("filtered air plan = %+v ok=%v", side, ok)
	}
	for _, s := range seen {
		if s != stone.Pos {
			t.Fatalf("filter saw support %+v, want only the target cell", s)
		}
	}
	if _, ok := PlanAirPlacement(stone, func(PlacementPlan) bool { return false }); ok {
		t.Fatal("air plan ignored a filter that rejects every face")
	}

	// Blocks that hang off or stand on a neighbour, and blocks that fall, are never air-placed.
	for _, b := range []PlacedBlock{
		{Name: "minecraft:torch", States: map[string]any{"torch_facing_direction": "top"}},
		{Name: "minecraft:ladder", States: map[string]any{"facing_direction": int32(2)}},
		{Name: "minecraft:stone_button"},
		{Name: "minecraft:sand"},
		{Name: "minecraft:gravel"},
		{Name: "minecraft:red_concrete_powder"},
		{Name: "minecraft:white_carpet"},
		{Name: "minecraft:rail"},
		{Name: "minecraft:oak_door"},
		{Name: "minecraft:poppy"},
	} {
		if plan, ok := PlanAirPlacement(b, nil); ok {
			t.Errorf("%s was air-placed: %+v", b.Name, plan)
		}
	}
}
