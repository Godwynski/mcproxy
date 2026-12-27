package mcstructure

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

type paletteEntry struct {
	Name    string         `nbt:"name"`
	States  map[string]any `nbt:"states"`
	Version int32          `nbt:"version"`
}

// EncodeCells writes the cells as a .mcstructure file and returns the lowest corner, where it belongs in
// the world. Places without a cell are left out of the plan; air cells are part of it. Of two cells at one
// place the first counts, except that a later water source
// fills the block that came first.
func EncodeCells(cells []Cell) (raw []byte, origin Pos, err error) {
	if len(cells) == 0 {
		return nil, Pos{}, errors.New("there is nothing to save")
	}
	lo, hi := cells[0].Pos, cells[0].Pos
	for _, c := range cells {
		lo = Pos{min(lo.X, c.Pos.X), min(lo.Y, c.Pos.Y), min(lo.Z, c.Pos.Z)}
		hi = Pos{max(hi.X, c.Pos.X), max(hi.Y, c.Pos.Y), max(hi.Z, c.Pos.Z)}
	}
	sx, sy, sz := int64(hi.X)-int64(lo.X)+1, int64(hi.Y)-int64(lo.Y)+1, int64(hi.Z)-int64(lo.Z)+1
	if sx > maxVolume || sy > 512 || sz > maxVolume || sx*sy > maxVolume || sx*sy*sz > maxVolume {
		return nil, Pos{}, errors.New("that is too far apart to save as one build")
	}
	indices, second := make([]int32, sx*sy*sz), make([]int32, sx*sy*sz)
	for i := range indices {
		indices[i], second[i] = -1, -1
	}
	var palette []paletteEntry
	known := map[string]int32{}
	solid := 0
	for _, c := range cells {
		at := (int64(c.Pos.X-lo.X)*sy+int64(c.Pos.Y-lo.Y))*sz + int64(c.Pos.Z-lo.Z)
		name := normalizeBlockName(c.Name)
		// Water listed after a block at the same place stands in it: the second layer.
		into := indices
		if indices[at] >= 0 {
			if name != "minecraft:water" || palette[indices[at]].Name == name {
				continue
			}
			into = second
		}
		states := map[string]any{}
		for k, v := range normalizeStates(c.States) {
			if b, ok := v.(bool); ok { // a byte in the file
				v = uint8(0)
				if b {
					v = uint8(1)
				}
			}
			states[k] = v
		}
		key := fmt.Sprint(name, states) // fmt prints map keys in order
		i, ok := known[key]
		if !ok {
			i = int32(len(palette))
			known[key] = i
			palette = append(palette, paletteEntry{Name: name, States: states, Version: blockVersion})
		}
		into[at] = i
		if into[at] == indices[at] && !isAirName(strings.TrimPrefix(name, "minecraft:")) {
			solid++
		}
	}
	if solid > maxBlocks || len(palette) > 65_536 {
		return nil, Pos{}, errTooMany
	}
	raw, err = nbt.MarshalEncoding(map[string]any{
		"format_version":         int32(1),
		"size":                   []int32{int32(sx), int32(sy), int32(sz)},
		"structure_world_origin": []int32{lo.X, lo.Y, lo.Z},
		"structure": map[string]any{
			"block_indices": [][]int32{indices, second},
			"entities":      []map[string]any{},
			"palette": map[string]any{"default": map[string]any{
				"block_palette":       palette,
				"block_position_data": map[string]any{},
			}},
		},
	}, nbt.LittleEndian)
	if err != nil {
		return nil, Pos{}, fmt.Errorf("could not save the build: %w", err)
	}
	return raw, lo, nil
}

// blockVersion marks the palette as written by game version 1.26.70.
const blockVersion int32 = 1<<24 | 26<<16 | 70<<8
