package mcstructure

import (
	"bytes"
	"compress/zlib"
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func encodeImport(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, err := nbt.MarshalEncoding(doc, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestImportBedrockV2ArraysAndZlib(t *testing.T) {
	body := map[string]any{
		"block_indices": [][4]int32{{0, -1, 1, 2}, {-1, -1, -1, 3}},
		"entities":      []map[string]any{{"identifier": "minecraft:pig"}},
		"palette": map[string]any{"default": map[string]any{
			"block_palette": []testPaletteEntry{
				{Name: "minecraft:stone"}, {Name: "minecraft:air"},
				{Name: "minecraft:oak_slab", States: map[string]any{"minecraft:vertical_half": "bottom"}},
				{Name: "minecraft:water", States: map[string]any{"liquid_depth": int32(0)}},
			},
			"block_position_data": map[string]any{"0": map[string]any{"block_entity_data": map[string]any{"id": "test"}}},
		}},
	}
	for _, compression := range []int32{0, 1} {
		doc := map[string]any{"format_version": int32(2), "size": []int32{2, 1, 2}, "structure": any(body)}
		if compression == 1 {
			var buf bytes.Buffer
			z := zlib.NewWriter(&buf)
			if _, err := z.Write(encodeImport(t, body)); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			data := buf.Bytes()
			// TAG_Byte_Array has a different tag type from a byte list.
			array := reflect.New(reflect.ArrayOf(len(data), reflect.TypeFor[byte]())).Elem()
			reflect.Copy(array, reflect.ValueOf(data))
			doc["structure"] = array.Interface()
			doc["compression"] = compression
		}
		st, err := Parse(encodeImport(t, doc))
		if err != nil {
			t.Fatalf("compression %d: %v", compression, err)
		}
		if len(st.Blocks) != 2 || st.Blocks[1].X != 1 || st.Blocks[1].Z != 1 ||
			st.SkippedByName["extra layer: minecraft:water"] != 1 ||
			st.SkippedByName["entities"] != 1 || st.SkippedByName["block entity data"] != 1 {
			t.Fatalf("unexpected structure: %+v", st)
		}
	}
	body["block_indices"] = [][4]int32{{0, -1, 1, 2}}
	doc := map[string]any{"format_version": int32(2), "size": []int32{2, 1, 2}, "structure": body}
	if st, err := Parse(encodeImport(t, doc)); err != nil || st.SkippedByName["extra layer: minecraft:water"] != 0 {
		t.Fatalf("optional extra layer: %+v, %v", st, err)
	}
}

func TestImportRejectsInvalidVersionDimensionsAndPaletteIndexes(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		version, compression int32
		size                 []int32
		indices              [][]int32
	}{
		{"unknown format", 3, 0, []int32{1, 1, 1}, [][]int32{{0}}},
		{"unknown compression", 2, 7, []int32{1, 1, 1}, [][]int32{{0}}},
		{"size overflow", 1, 0, []int32{2147483647, 2147483647, 2147483647}, [][]int32{{0}}},
		{"bad palette index", 1, 0, []int32{1, 1, 1}, [][]int32{{1}}},
		{"bad negative index", 1, 0, []int32{1, 1, 1}, [][]int32{{-2}}},
		{"bad secondary length", 1, 0, []int32{1, 1, 1}, [][]int32{{0}, {0, 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := map[string]any{"format_version": tc.version, "compression": tc.compression, "size": tc.size,
				"structure": map[string]any{"block_indices": tc.indices, "palette": map[string]any{
					"default": map[string]any{"block_palette": []testPaletteEntry{{Name: "minecraft:air"}}},
				}},
			}
			if _, err := Parse(encodeImport(t, doc)); err == nil {
				t.Fatal("invalid import was accepted")
			}
		})
	}
}

func TestImportRetainsAuthoredAirWithoutTreatingVoidAsAir(t *testing.T) {
	raw := encodeTestMCStructure(t, 3, 1, 2, []testPaletteEntry{{Name: "minecraft:air"}, {Name: "minecraft:stone"}},
		map[[3]int32]int32{{0, 0, 1}: 0, {1, 0, 0}: 1}, false)
	st, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, rotation := range []int{0, 90, 180, 270} {
		for _, mirror := range []string{"none", "x", "z"} {
			air := st.TransformLocal(Pos{Z: 1}, rotation, mirror)
			void := st.TransformLocal(Pos{X: 2, Z: 1}, rotation, mirror)
			if !st.ExplicitAir(air, rotation, mirror) || st.ExplicitAir(void, rotation, mirror) {
				t.Fatalf("wrong transformed air or void for %d %s", rotation, mirror)
			}
		}
	}
	var cells []Pos
	st.ForEachAir(func(pos Pos) bool { cells = append(cells, pos); return true })
	if len(cells) != 1 || cells[0] != (Pos{Z: 1}) {
		t.Fatalf("wrong air cells: %v", cells)
	}
}
