package worldmap

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"mcproxy/internal/xray"
)

func writeStorageLayer(buf *bytes.Buffer, bits int, indices []int, palette []uint32) {
	buf.WriteByte(byte((bits << 1) | 1))
	if bits == 0 {
		var tmp [8]byte
		n := binary.PutVarint(tmp[:], int64(int32(palette[0])))
		buf.Write(tmp[:n])
		return
	}
	perWord := 32 / bits
	words := (4096 + perWord - 1) / perWord
	for w := 0; w < words; w++ {
		var word uint32
		for j := 0; j < perWord; j++ {
			idx := w*perWord + j
			if idx >= 4096 {
				break
			}
			word |= uint32(indices[idx]) << uint(j*bits)
		}
		var raw [4]byte
		binary.LittleEndian.PutUint32(raw[:], word)
		buf.Write(raw[:])
	}
	var tmp [8]byte
	n := binary.PutVarint(tmp[:], int64(len(palette)))
	buf.Write(tmp[:n])
	for _, id := range palette {
		n = binary.PutVarint(tmp[:], int64(int32(id)))
		buf.Write(tmp[:n])
	}
}

func TestDecodeSubChunkTops_VersionsAndMultiLayer(t *testing.T) {
	air := xray.Hash("minecraft:air", nil)
	stone := xray.Hash("minecraft:stone", nil)
	water := xray.Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)})
	isAir := func(id uint32) bool { return id == air }

	indices := make([]int, 4096)
	// Put stone at (x=1, z=2, y=3)
	indices[(1<<8)|(2<<4)|3] = 1
	palette := []uint32{air, stone}

	t.Run("v1", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteByte(1) // v1: 1 layer, fallbackSubY
		writeStorageLayer(&buf, 1, indices, palette)
		subY, tops, err := decodeSubChunkTops(&buf, 2, false, isAir)
		if err != nil {
			t.Fatalf("v1 decode error: %v", err)
		}
		if subY != 2 {
			t.Fatalf("subY = %d, want 2", subY)
		}
		ct := tops[(2<<4)|1]
		if !ct.found || ct.blockID != stone || ct.y != 2*16+3 {
			t.Fatalf("unexpected columnTop: %+v", ct)
		}
	})

	t.Run("v8_multilayer", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteByte(8) // v8
		buf.WriteByte(2) // 2 layers
		writeStorageLayer(&buf, 1, indices, palette)
		// Layer 1 is water everywhere; must be consumed but NOT overwrite layer 0 tops.
		writeStorageLayer(&buf, 0, nil, []uint32{water})
		subY, tops, err := decodeSubChunkTops(&buf, 3, false, isAir)
		if err != nil {
			t.Fatalf("v8 multilayer decode error: %v", err)
		}
		if subY != 3 {
			t.Fatalf("subY = %d, want 3", subY)
		}
		if buf.Len() != 0 {
			t.Fatalf("leftover bytes after multilayer decode: %d", buf.Len())
		}
		if ct := tops[(2<<4)|1]; !ct.found || ct.blockID != stone || ct.y != 3*16+3 {
			t.Fatalf("layer 0 stone lost/overwritten: %+v", ct)
		}
		if ct := tops[0]; ct.found {
			t.Fatalf("layer 1 water leaked into layer 0 tops: %+v", ct)
		}
	})

	t.Run("v9_header_and_forceSubY", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteByte(9) // v9
		buf.WriteByte(1) // 1 layer
		subYNeg := int8(-2)
		buf.WriteByte(byte(subYNeg))
		writeStorageLayer(&buf, 1, indices, palette)

		subY, tops, err := decodeSubChunkTops(bytes.NewBuffer(buf.Bytes()), 5, false, isAir)
		if err != nil {
			t.Fatalf("v9 decode error: %v", err)
		}
		if subY != -2 || tops[(2<<4)|1].y != -2*16+3 {
			t.Fatalf("v9 subY=%d y=%d, want -2 and %d", subY, tops[(2<<4)|1].y, -2*16+3)
		}
		subYForced, topsForced, err := decodeSubChunkTops(bytes.NewBuffer(buf.Bytes()), 5, true, isAir)
		if err != nil {
			t.Fatalf("v9 forceSubY error: %v", err)
		}
		if subYForced != 5 || topsForced[(2<<4)|1].y != 5*16+3 {
			t.Fatalf("v9 forced subY=%d y=%d, want 5 and %d", subYForced, topsForced[(2<<4)|1].y, 5*16+3)
		}
	})

	t.Run("v9_zero_layers", func(t *testing.T) {
		var buf bytes.Buffer
		buf.Write([]byte{9, 0, 4})
		subY, tops, err := decodeSubChunkTops(&buf, 0, false, isAir)
		if err != nil || subY != 4 {
			t.Fatalf("zero-layer v9: subY=%d err=%v", subY, err)
		}
		for i, ct := range tops {
			if ct.found {
				t.Fatalf("column %d unexpectedly found in 0-layer sub-chunk", i)
			}
		}
	})
}

func TestDecodeSubChunkTops_BitWidths(t *testing.T) {
	air := xray.Hash("minecraft:air", nil)
	stone := xray.Hash("minecraft:stone", nil)
	gold := xray.Hash("minecraft:gold_ore", nil)
	isAir := func(id uint32) bool { return id == air }

	for _, bits := range []int{1, 2, 3, 5, 6, 8, 16} {
		t.Run("bits_"+string(rune('0'+bits/10))+string(rune('0'+bits%10)), func(t *testing.T) {
			indices := make([]int, 4096)
			palette := []uint32{air, stone, gold}
			// Ensure palette size fits in bits: bits=1 only holds 2 entries.
			targetID := gold
			targetIdx := 2
			if bits == 1 {
				palette = []uint32{air, stone}
				targetID = stone
				targetIdx = 1
			}
			// Place target block at (x=7, z=11, y=9) and an air-masked lower stone at (7, 11, 2).
			indices[(7<<8)|(11<<4)|2] = 1
			indices[(7<<8)|(11<<4)|9] = targetIdx

			var buf bytes.Buffer
			buf.Write([]byte{9, 1, 0})
			writeStorageLayer(&buf, bits, indices, palette)

			_, tops, err := decodeSubChunkTops(&buf, 0, false, isAir)
			if err != nil {
				t.Fatalf("bits=%d decode failed: %v", bits, err)
			}
			if buf.Len() != 0 {
				t.Fatalf("bits=%d leftover bytes: %d", bits, buf.Len())
			}
			ct := tops[(11<<4)|7]
			if !ct.found || ct.blockID != targetID || ct.y != 9 {
				t.Fatalf("bits=%d columnTop = %+v, want id=%d y=9", bits, ct, targetID)
			}
		})
	}
}

func TestDecodeSubChunkTops_Errors(t *testing.T) {
	isAir := func(uint32) bool { return false }

	var validPaletteBuf bytes.Buffer
	var tmp [8]byte
	n := binary.PutVarint(tmp[:], 1)
	validPaletteBuf.Write(tmp[:n])

	cases := []struct {
		name    string
		payload []byte
		wantErr string
	}{
		{"empty", nil, "EOF"},
		{"unknown_version", []byte{7, 1, 0}, "unknown version"},
		{"truncated_v8_header", []byte{8}, "truncated header"},
		{"truncated_v9_header", []byte{9, 1}, "truncated header"},
		{"nbt_palette_rejected", []byte{9, 1, 0, 0x02}, "NBT"},
		{"invalid_bits", []byte{9, 1, 0, (7 << 1) | 1}, "invalid bits per block"},
		{"truncated_block_data", []byte{9, 1, 0, (1 << 1) | 1, 0, 0, 0}, "truncated block data"},
		{"truncated_palette_size", append([]byte{9, 1, 0, (1 << 1) | 1}, make([]byte, 128*4)...), "palette size"},
		{
			"invalid_palette_size_zero",
			func() []byte {
				b := append([]byte{9, 1, 0, (1 << 1) | 1}, make([]byte, 128*4)...)
				return append(b, 0) // varint 0
			}(),
			"invalid palette size",
		},
		{
			"invalid_palette_size_too_large",
			func() []byte {
				b := append([]byte{9, 1, 0, (1 << 1) | 1}, make([]byte, 128*4)...)
				var p [8]byte
				k := binary.PutVarint(p[:], 4097)
				return append(b, p[:k]...)
			}(),
			"invalid palette size",
		},
		{
			"truncated_palette_entry",
			func() []byte {
				b := append([]byte{9, 1, 0, (1 << 1) | 1}, make([]byte, 128*4)...)
				return append(b, validPaletteBuf.Bytes()...)
			}(),
			"palette entry",
		},
		{
			"truncated_layer_1",
			func() []byte {
				var b bytes.Buffer
				b.Write([]byte{8, 2})
				writeStorageLayer(&b, 0, nil, []uint32{1})
				// missing layer 1 header byte
				return b.Bytes()
			}(),
			"layer 1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := decodeSubChunkTops(bytes.NewBuffer(tc.payload), 0, false, isAir); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}
