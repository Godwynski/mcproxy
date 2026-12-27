package mcstructure

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func javaFile(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, err := nbt.MarshalEncoding(doc, nbt.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	z.Write(raw)
	z.Close()
	return out.Bytes()
}

// nbtArray makes a slice into the Go array the encoder writes as a byte or long array.
func nbtArray[T byte | int64](values []T) any {
	a := reflect.New(reflect.ArrayOf(len(values), reflect.TypeFor[T]())).Elem()
	reflect.Copy(a, reflect.ValueOf(values))
	return a.Interface()
}

func schemFile(t *testing.T, version int, size [3]int16, palette []string, indices []int) []byte {
	names := map[string]any{}
	for i, n := range palette {
		names[n] = int32(i)
	}
	var data []byte
	for _, i := range indices {
		data = binary.AppendUvarint(data, uint64(i))
	}
	doc := map[string]any{"Version": int32(version), "Width": size[0], "Height": size[1], "Length": size[2]}
	if version == 2 {
		doc["Palette"], doc["BlockData"] = names, nbtArray(data)
		return javaFile(t, doc)
	}
	doc["Blocks"] = map[string]any{"Palette": names, "Data": nbtArray(data)}
	return javaFile(t, map[string]any{"Schematic": doc})
}

// region packs indices as Litematica does: entries run across the longs.
func region(position, size [3]int32, palette []string, indices []int) map[string]any {
	width := 2
	for 1<<width < len(palette) {
		width++
	}
	longs := make([]int64, (len(indices)*width+63)/64)
	for i, v := range indices {
		for bit := range width {
			if v>>bit&1 != 0 {
				at := i*width + bit
				longs[at/64] |= 1 << (at % 64)
			}
		}
	}
	entries := make([]map[string]any, len(palette))
	for i, key := range palette {
		name, rest, _ := strings.Cut(key, "[")
		props := map[string]any{}
		for _, pair := range strings.Split(strings.TrimSuffix(rest, "]"), ",") {
			if k, v, ok := strings.Cut(pair, "="); ok {
				props[k] = v
			}
		}
		entries[i] = map[string]any{"Name": name, "Properties": props}
	}
	xyz := func(v [3]int32) map[string]any { return map[string]any{"x": v[0], "y": v[1], "z": v[2]} }
	return map[string]any{"Position": xyz(position), "Size": xyz(size), "BlockStatePalette": entries, "BlockStates": nbtArray(longs)}
}

func litematicFile(t *testing.T, regions map[string]any) []byte {
	return javaFile(t, map[string]any{"Version": int32(6), "Regions": regions})
}

// importJava goes the whole way a player's file goes and returns block names by position.
func importJava(t *testing.T, name string, raw []byte) (*Structure, map[Pos]Block) {
	t.Helper()
	lib := Library{Dir: t.TempDir()}
	entry, err := lib.Import(name, raw)
	if err != nil {
		t.Fatalf("import %s: %v", name, err)
	}
	if entry.Name != name {
		t.Fatalf("name %q, want %q", entry.Name, name)
	}
	_, st, err := lib.Open(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	at := map[Pos]Block{}
	for _, b := range append(st.Blocks, st.Linked...) {
		at[Pos{b.X, b.Y, b.Z}] = b
	}
	return st, at
}

func TestSchemImportsBothVersions(t *testing.T) {
	// 3 wide, 2 high, 2 long: index is x + z*3 + y*6.
	palette := []string{"minecraft:air", "minecraft:stone", "minecraft:oak_stairs[facing=north,half=top,shape=straight,waterlogged=true]", "modname:gear"}
	indices := make([]int, 12)
	indices[1], indices[3], indices[6+5] = 1, 2, 3
	for _, version := range []int{2, 3} {
		st, at := importJava(t, "House.schem", schemFile(t, version, [3]int16{3, 2, 2}, palette, indices))
		if st.Size != [3]int32{3, 2, 2} || st.Imported != 3 {
			t.Fatalf("v%d: size %v, %d blocks", version, st.Size, st.Imported)
		}
		stairs := at[Pos{0, 0, 1}]
		if at[Pos{1, 0, 0}].Name != "minecraft:stone" || stairs.Name != "minecraft:oak_stairs" ||
			stateKey(stairs, "weirdo_direction") != "3" || stateKey(stairs, "upside_down_bit") != "1" {
			t.Fatalf("v%d: %+v", version, at)
		}
		if st.SkippedByName[skipWaterlogged] != 1 || at[Pos{2, 1, 1}].Name != "modname:gear" {
			t.Fatalf("v%d: waterlogged %v, unknown %+v", version, st.SkippedByName, at[Pos{2, 1, 1}])
		}
	}
}

func stateKey(b Block, key string) string { return stateValueKey(b.States[key]) }

func TestUnknownBlocksAreCounted(t *testing.T) {
	st, _ := importJava(t, "New.schem", schemFile(t, 2, [3]int16{2, 1, 1}, []string{"minecraft:block_from_the_future", "minecraft:stone"}, []int{0, 1}))
	if st.SkippedByName["minecraft:block_from_the_future"] != 1 || st.Skipped != 1 {
		t.Fatalf("skipped %v", st.SkippedByName)
	}
}

func TestLitematicPackedEntriesAndNegativeSizes(t *testing.T) {
	// Five entries need 3 bits, so entry 21 runs across the first two longs.
	palette := []string{"minecraft:air", "minecraft:stone", "minecraft:dirt", "minecraft:cobblestone", "minecraft:glass"}
	indices := make([]int, 30)
	for i := range indices {
		indices[i] = 1 + i%4
	}
	st, at := importJava(t, "Line.litematic", litematicFile(t, map[string]any{
		// Runs from x=29 down to 0.
		"main": region([3]int32{29, 0, 0}, [3]int32{-30, 1, 1}, palette, indices),
	}))
	want := []string{"minecraft:stone", "minecraft:dirt", "minecraft:cobblestone", "minecraft:glass"}
	for x := range int32(30) {
		if got := at[Pos{x, 0, 0}].Name; got != want[x%4] {
			t.Fatalf("x=%d is %q, want %q", x, got, want[x%4])
		}
	}
	if st.Size != [3]int32{30, 1, 1} {
		t.Fatalf("size %v", st.Size)
	}
}

func TestLitematicRegionsMergeAndAirDoesNotErase(t *testing.T) {
	palette := []string{"minecraft:air", "minecraft:stone", "minecraft:dirt"}
	st, at := importJava(t, "Two.litematic", litematicFile(t, map[string]any{
		"a": region([3]int32{0, 0, 0}, [3]int32{2, 1, 1}, palette, []int{1, 1}),
		"b": region([3]int32{1, 0, 0}, [3]int32{3, 1, 1}, palette, []int{0, 0, 2}),
	}))
	if st.Imported != 3 || at[Pos{1, 0, 0}].Name != "minecraft:stone" || at[Pos{3, 0, 0}].Name != "minecraft:dirt" {
		t.Fatalf("%d blocks %+v", st.Imported, at)
	}
}

func TestWaterloggedCellsOfRegionsThatOverlap(t *testing.T) {
	b := &javaBuild{at: map[Pos]int{}}
	start := time.Now()
	for _, s := range []javaState{{name: "minecraft:oak_stairs", wet: true}, {name: "minecraft:oak_stairs", wet: true}, {name: "minecraft:stone"}} {
		n := int64(60_000)
		if !s.wet {
			n = 10 // these are dry in the end
		}
		for i := range n {
			if err := b.add(i%60, i/3600, i/60%60, s); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(b.wet) != 60_000-10 || b.blocks != 60_000 {
		t.Errorf("%d wet of %d blocks", len(b.wet), b.blocks)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestVanillaStructure(t *testing.T) {
	entry := func(name string, props map[string]any) map[string]any {
		return map[string]any{"Name": name, "Properties": props}
	}
	block := func(state int32, x, y, z int32) map[string]any {
		return map[string]any{"pos": []int32{x, y, z}, "state": state}
	}
	st, at := importJava(t, "Hut.nbt", javaFile(t, map[string]any{
		"size": []int32{2, 2, 1},
		"palette": []map[string]any{
			entry("minecraft:oak_door", map[string]any{"facing": "north", "half": "lower", "hinge": "right", "open": "false"}),
			entry("minecraft:oak_door", map[string]any{"facing": "north", "half": "upper", "hinge": "right", "open": "false"}),
			entry("minecraft:structure_void", nil),
		},
		"blocks": []map[string]any{block(0, 0, 0, 0), block(1, 0, 1, 0), block(2, 1, 0, 0)},
	}))
	door := at[Pos{0, 0, 0}]
	if door.Name != "minecraft:wooden_door" || stateKey(door, "minecraft:cardinal_direction") != "s:east" || len(st.Linked) != 1 {
		t.Fatalf("door %+v, linked %+v", door, st.Linked)
	}
}

func TestJavaStatesBecomeBedrockStates(t *testing.T) {
	for java, want := range map[string]string{
		"oak_slab[type=top]":                                 "oak_slab minecraft:vertical_half=s:top",
		"oak_slab[type=double]":                              "oak_double_slab",
		"stone_slab[type=double]":                            "normal_stone_double_slab",
		"waxed_exposed_cut_copper_slab[type=double]":         "waxed_exposed_double_cut_copper_slab",
		"oak_log[axis=x]":                                    "oak_log pillar_axis=s:x",
		"torch":                                              "torch torch_facing_direction=s:top",
		"wall_torch[facing=east]":                            "torch torch_facing_direction=s:west",
		"redstone_wall_torch[facing=north,lit=false]":        "unlit_redstone_torch torch_facing_direction=s:south",
		"chest[facing=west]":                                 "chest minecraft:cardinal_direction=s:west",
		"furnace[facing=south,lit=true]":                     "lit_furnace minecraft:cardinal_direction=s:south",
		"oak_trapdoor[facing=south,half=top,open=true]":      "trapdoor direction=2 upside_down_bit=1 open_bit=1",
		"oak_fence_gate[facing=east]":                        "fence_gate minecraft:cardinal_direction=s:west",
		"red_bed[facing=west,part=head]":                     "bed direction=1 head_piece_bit=1",
		"ladder[facing=north]":                               "ladder facing_direction=2",
		"stone_button[face=wall,facing=west]":                "stone_button facing_direction=4",
		"stone_button[face=ceiling,facing=west]":             "stone_button facing_direction=0",
		"lever[face=floor,facing=south]":                     "lever lever_direction=s:up_north_south",
		"lever[face=wall,facing=south,powered=true]":         "lever lever_direction=s:south open_bit=1",
		"rail[shape=south_east]":                             "rail rail_direction=6",
		"powered_rail[shape=ascending_north,powered=true]":   "golden_rail rail_direction=4 rail_data_bit=1",
		"cobblestone_wall[up=false,east=low]":                "cobblestone_wall wall_post_bit=0 wall_connection_type_east=s:none",
		"oak_fence[east=true]":                               "oak_fence minecraft:connection_east=0",
		"repeater[facing=north,delay=3,powered=false]":       "unpowered_repeater repeater_delay=2 minecraft:cardinal_direction=s:north",
		"comparator[facing=east,mode=subtract,powered=true]": "powered_comparator output_subtract_bit=1",
		"hopper[facing=north,enabled=true]":                  "hopper facing_direction=2 toggle_bit=0",
		"piston[facing=north]":                               "piston facing_direction=3",
		"piston[facing=up]":                                  "piston facing_direction=1",
		"observer[facing=west]":                              "observer minecraft:facing_direction=s:west",
		"candle[candles=3,lit=true]":                         "candle candles=2 lit=1",
		"snow[layers=1]":                                     "snow_layer height=0",
		"snow[layers=8]":                                     "snow_layer height=7",
		"snow_block":                                         "snow",
		"farmland[moisture=7]":                               "farmland moisturized_amount=7",
		"oak_sign[rotation=5]":                               "standing_sign ground_sign_direction=5",
		"spruce_wall_sign[facing=south]":                     "spruce_wall_sign facing_direction=3",
		"red_wall_banner[facing=east]":                       "wall_banner facing_direction=5",
		"water[level=0]":                                     "water liquid_depth=0",
		"water_cauldron[level=2]":                            "cauldron fill_level=4",
		"skeleton_wall_skull[facing=west]":                   "skeleton_skull facing_direction=4",
		"wheat[age=7]":                                       "wheat growth=7",
		"grass":                                              "short_grass",
		"stone_stairs[facing=east]":                          "normal_stone_stairs weirdo_direction=0",
		"cobblestone_stairs[facing=west]":                    "stone_stairs weirdo_direction=1",
		"end_stone_brick_stairs":                             "end_brick_stairs",
		"frogspawn":                                          "frog_spawn",
		"light[level=7]":                                     "light_block_7",
	} {
		s := parseStateString("minecraft:" + java)
		fields := strings.Fields(want)
		if s.name != "minecraft:"+fields[0] {
			t.Errorf("%s became %s, want %s", java, s.name, fields[0])
			continue
		}
		if _, _, ok := VanillaState(HashBlockState(s.name, s.states)); !ok {
			t.Errorf("%s: %s %v is no real block state", java, s.name, s.states)
		}
		for _, f := range fields[1:] {
			k, v, _ := strings.Cut(f, "=")
			if got := stateValueKey(s.states[k]); got != v {
				t.Errorf("%s: %s is %s, want %s", java, k, got, v)
			}
		}
	}
}

func TestEverySlabHasARealDoubleSlab(t *testing.T) {
	for name := range vanillaByName() {
		base := strings.TrimPrefix(name, "minecraft:")
		if strings.HasSuffix(base, "_slab") && !strings.Contains(base, "double") {
			to := "minecraft:" + doubleSlab(base)
			if base == "normal_stone_slab" {
				continue // Java calls it stone_slab
			}
			if vanillaByName()[to] == nil {
				t.Errorf("%s doubles to %s, which does not exist", base, to)
			}
		}
	}
}

func TestJavaLimitsAndDamage(t *testing.T) {
	lib := Library{Dir: t.TempDir()}
	stone := []string{"minecraft:air", "minecraft:stone"}
	good := map[string][]byte{
		"a.schem":     schemFile(t, 3, [3]int16{2, 2, 2}, stone, []int{1, 1, 1, 1, 0, 0, 0, 1}),
		"a.litematic": litematicFile(t, map[string]any{"m": region([3]int32{}, [3]int32{2, 2, 2}, stone, []int{1, 1, 1, 1, 0, 0, 0, 1})}),
		"a.nbt": javaFile(t, map[string]any{"palette": []map[string]any{{"Name": "minecraft:stone"}},
			"blocks": []map[string]any{{"pos": []int32{0, 0, 0}, "state": int32(0)}}}),
	}
	huge := [3]int32{2000, 500, 2000}
	bad := map[string][]byte{
		"version.schem": schemFile(t, 1, [3]int16{1, 1, 1}, stone, []int{1}),
		"index.schem":   schemFile(t, 2, [3]int16{1, 1, 1}, stone, []int{9}),
		"short.schem":   schemFile(t, 2, [3]int16{2, 1, 1}, stone, []int{1}),
		"huge.schem":    schemFile(t, 2, [3]int16{-1, -1, -1}, stone, []int{1}),
		"air.schem":     schemFile(t, 2, [3]int16{1, 1, 1}, stone, []int{0}),
		"huge.litematic": litematicFile(t, map[string]any{"m": map[string]any{"Position": map[string]any{"x": int32(0), "y": int32(0), "z": int32(0)},
			"Size": map[string]any{"x": huge[0], "y": huge[1], "z": huge[2]}}}),
		"apart.litematic": litematicFile(t, map[string]any{"a": region([3]int32{}, [3]int32{1, 1, 1}, stone, []int{1}),
			"b": region([3]int32{1 << 23, 0, 1 << 23}, [3]int32{1, 1, 1}, stone, []int{1})}),
		"outside.nbt": javaFile(t, map[string]any{"palette": []map[string]any{{"Name": "minecraft:stone"}},
			"blocks": []map[string]any{{"pos": []int32{0, 0, 0}, "state": int32(4)}}}),
	}
	var bomb bytes.Buffer
	z := gzip.NewWriter(&bomb)
	z.Write(make([]byte, maxDecompressedSize+1))
	z.Close()
	bad["bomb.schem"] = bomb.Bytes()
	for name, raw := range bad {
		if _, err := lib.Import(name, raw); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if entries, _ := lib.List(); len(entries) != 0 {
		t.Fatalf("bad files left entries: %+v", entries)
	}
	random := rand.New(rand.NewPCG(1, 2))
	for name, raw := range good {
		ext := name[1:]
		if _, err := parseJava(ext, raw); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := readStructureBytes(z)
		if err != nil {
			t.Fatal(err)
		}
		for cut := range len(plain) - 1 {
			parseJava(ext, plain[:cut]) // must not panic
		}
		for range 3000 {
			damaged := bytes.Clone(plain)
			for range 1 + random.IntN(4) {
				damaged[random.IntN(len(damaged))] = byte(random.IntN(256))
			}
			parseJava(ext, damaged)
		}
	}
}
