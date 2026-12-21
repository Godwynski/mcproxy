package mcstructure

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"io"
	"reflect"
	"strings"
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

func writeOversizedPayload(t *testing.T, w io.Writer) {
	t.Helper()
	chunk := make([]byte, 1<<20) // 1 MiB of zeros compresses densely
	remaining := maxDecompressedSize + 1
	for remaining > 0 {
		n := len(chunk)
		if n > remaining {
			n = remaining
		}
		if _, err := w.Write(chunk[:n]); err != nil {
			t.Fatal(err)
		}
		remaining -= n
	}
}

func TestImportRejectsOversizedDecompressedPayloads(t *testing.T) {
	t.Run("gzip", func(t *testing.T) {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		writeOversizedPayload(t, gw)
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := Parse(buf.Bytes())
		if err == nil {
			t.Fatal("oversized gzip payload was accepted")
		}
		if !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("unexpected error for oversized gzip: %v", err)
		}
	})

	t.Run("zlib", func(t *testing.T) {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		writeOversizedPayload(t, zw)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		data := zbuf.Bytes()
		arr := reflect.New(reflect.ArrayOf(len(data), reflect.TypeFor[byte]())).Elem()
		reflect.Copy(arr, reflect.ValueOf(data))
		doc := map[string]any{
			"format_version": int32(2),
			"compression":    int32(1),
			"size":           []int32{1, 1, 1},
			"structure":      arr.Interface(),
		}
		_, err := Parse(encodeImport(t, doc))
		if err == nil {
			t.Fatal("oversized zlib payload was accepted")
		}
		if !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("unexpected error for oversized zlib: %v", err)
		}
	})
}

func TestImportRejectsTrailingNBTData(t *testing.T) {
	validRoot := encodeTestMCStructure(t, 1, 1, 1, []testPaletteEntry{{Name: "minecraft:stone"}},
		map[[3]int32]int32{{0, 0, 0}: 0}, false)
	withGarbage := append(append([]byte{}, validRoot...), 0xde, 0xad, 0xbe)
	if _, err := Parse(withGarbage); err == nil {
		t.Fatal("root NBT with trailing garbage was accepted")
	} else if !strings.Contains(err.Error(), "trailing NBT data") {
		t.Fatalf("unexpected error for trailing root bytes: %v", err)
	}

	body := map[string]any{
		"block_indices": [][1]int32{{0}},
		"palette": map[string]any{
			"default": map[string]any{
				"block_palette": []testPaletteEntry{{Name: "minecraft:stone"}},
			},
		},
	}
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(append(encodeImport(t, body), 0x01, 0x02)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zdata := zbuf.Bytes()
	arr := reflect.New(reflect.ArrayOf(len(zdata), reflect.TypeFor[byte]())).Elem()
	reflect.Copy(arr, reflect.ValueOf(zdata))
	doc := map[string]any{
		"format_version": int32(2),
		"compression":    int32(1),
		"size":           []int32{1, 1, 1},
		"structure":      arr.Interface(),
	}
	if _, err := Parse(encodeImport(t, doc)); err == nil {
		t.Fatal("zlib inner NBT with trailing garbage was accepted")
	} else if !strings.Contains(err.Error(), "trailing NBT data") {
		t.Fatalf("unexpected error for trailing zlib body bytes: %v", err)
	}
}
