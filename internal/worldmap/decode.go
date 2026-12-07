package worldmap

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

type columnTop struct {
	blockID uint32
	y       int16
	found   bool
}

// decodeSubChunkTops extracts the highest non-air layer-0 block per (x, z) column from a
// Bedrock v1/v8/v9 serialised sub-chunk payload.
func decodeSubChunkTops(r *bytes.Buffer, fallbackSubY int32, forceSubY bool, isAir func(uint32) bool) (int32, [256]columnTop, error) {
	var tops [256]columnTop
	ver, err := r.ReadByte()
	if err != nil {
		return fallbackSubY, tops, err
	}
	layers, subY := byte(1), fallbackSubY
	switch ver {
	case 1:
	case 8:
		if layers, err = r.ReadByte(); err != nil {
			return subY, tops, fmt.Errorf("truncated v8 header")
		}
	case 9:
		hdr := r.Next(2)
		if len(hdr) != 2 {
			return subY, tops, fmt.Errorf("truncated v9 header")
		}
		layers = hdr[0]
		if !forceSubY {
			subY = int32(int8(hdr[1]))
		}
	default:
		return subY, tops, fmt.Errorf("unknown sub-chunk version %d", ver)
	}
	for l := byte(0); l < layers; l++ {
		if err := decodeStorageTops(r, subY, l == 0, isAir, &tops); err != nil {
			return subY, tops, fmt.Errorf("layer %d: %w", l, err)
		}
	}
	return subY, tops, nil
}

func decodeStorageTops(r *bytes.Buffer, subY int32, collect bool, isAir func(uint32) bool, tops *[256]columnTop) error {
	head, err := r.ReadByte()
	if err != nil {
		return err
	}
	if head&1 == 0 {
		return fmt.Errorf("palette is NBT, not network IDs")
	}
	bits := int(head >> 1)
	words, perWord := 0, 0
	switch bits {
	case 0:
	case 1, 2, 3, 4, 5, 6, 8, 16:
		perWord = 32 / bits
		words = (4096 + perWord - 1) / perWord
	default:
		return fmt.Errorf("invalid bits per block %d", bits)
	}
	rawWords := r.Next(words * 4)
	if len(rawWords) != words*4 {
		return fmt.Errorf("truncated block data")
	}
	n := int32(1)
	if bits != 0 {
		if err := protocol.Varint32(r, &n); err != nil {
			return fmt.Errorf("palette size: %w", err)
		}
		if n <= 0 || n > 4096 {
			return fmt.Errorf("invalid palette size %d", n)
		}
	}
	palette := make([]uint32, n)
	hasNonAir := false
	for i := int32(0); i < n; i++ {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			return fmt.Errorf("palette entry: %w", err)
		}
		uid := uint32(id)
		palette[i] = uid
		if collect && !isAir(uid) {
			hasNonAir = true
		}
	}
	if !collect || !hasNonAir {
		return nil
	}
	baseY := subY << 4
	if bits == 0 {
		uid := palette[0]
		topY := int16(baseY + 15)
		for i := range tops {
			tops[i] = columnTop{blockID: uid, y: topY, found: true}
		}
		return nil
	}
	mask := uint32((1 << bits) - 1)
	for x := 0; x < 16; x++ {
		for z := 0; z < 16; z++ {
			baseIdx := (x << 8) | (z << 4)
			for y := 15; y >= 0; y-- {
				idx := baseIdx | y
				wIdx := idx / perWord
				shift := uint((idx % perWord) * bits)
				word := binary.LittleEndian.Uint32(rawWords[wIdx*4 : wIdx*4+4])
				pIdx := int((word >> shift) & mask)
				if pIdx >= len(palette) {
					continue
				}
				uid := palette[pIdx]
				if !isAir(uid) {
					tops[(z<<4)|x] = columnTop{
						blockID: uid,
						y:       int16(baseY + int32(y)),
						found:   true,
					}
					break
				}
			}
		}
	}
	return nil
}
