package clientpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"mcproxy/internal/xray"
)

// Ghost is one of the see-through blocks for a building preview. Only the player's own game knows them: the
// proxy adds them to what it tells the game about the world, and the pack holds their pictures.
type Ghost uint8

const (
	GhostPlace Ghost = iota // blue: a block goes here
	GhostWrong              // red, with a cross: another block stands here
	GhostClear              // yellow, with a bar: this block has to go
)

type ghostLook struct {
	name, texture string
	color         color.NRGBA
	mark          func(x, y int) bool // drawn on top, so the colour is not the only difference
}

const (
	ghostSize      = 16
	ghostFill      = 64 // of 255: light enough to look through a few in a row
	ghostLine      = 200
	firstBlockID   = 10000 // where blocks that are not the game's own start
	ghostMolang    = 13    // what a 1.26.70 server sends
	ghostAtlasFile = "textures/terrain_texture.json"
)

var ghostLooks = [...]ghostLook{
	GhostPlace: {"mcproxy:ghost", "mcproxy_ghost", color.NRGBA{70, 160, 255, 0}, func(int, int) bool { return false }},
	GhostWrong: {"mcproxy:ghost_wrong", "mcproxy_ghost_wrong", color.NRGBA{255, 60, 60, 0}, func(x, y int) bool { return x == y || x == ghostSize-1-y }},
	GhostClear: {"mcproxy:ghost_clear", "mcproxy_ghost_clear", color.NRGBA{255, 210, 50, 0}, func(x, y int) bool { return x > 3 && x < 12 && (y == 7 || y == 8) }},
}

// ghostIDs are the blocks' network IDs. A game told to use hashed IDs works out the same numbers from the
// names, so nothing has to be agreed on.
var ghostIDs = func() (ids [len(ghostLooks)]uint32) {
	for g, look := range ghostLooks {
		ids[g] = xray.Hash(look.name, nil)
	}
	return ids
}()

// ID is the network ID the game knows the ghost by. It must never reach the server.
func (g Ghost) ID() uint32 { return ghostIDs[g] }

// IsGhost reports whether a network block ID is one of ours.
func IsGhost(id uint32) bool { return slices.Contains(ghostIDs[:], id) }

// Why a server's world cannot get the ghosts.
var (
	ErrNumberedBlocks = errors.New("this server numbers its blocks, and extra ones would shift all the others")
	ErrGhostsTaken    = errors.New("this server has blocks of its own that clash with ours")
)

// AddGhosts returns a copy of gd that also defines the ghosts, for the player's game only. gd itself is what
// the server said and stays as it is.
func AddGhosts(gd minecraft.GameData) (minecraft.GameData, error) {
	if !gd.UseBlockNetworkIDHashes {
		return gd, ErrNumberedBlocks
	}
	next := int32(firstBlockID)
	for _, b := range gd.CustomBlocks {
		if IsGhost(xray.Hash(b.Name, nil)) {
			return gd, fmt.Errorf("%w (%s)", ErrGhostsTaken, b.Name)
		}
		data, _ := b.Properties["vanilla_block_data"].(map[string]any)
		if id, _ := data["block_id"].(int32); id >= next {
			if id > math.MaxInt32-int32(len(ghostLooks)) {
				return gd, fmt.Errorf("%w (%s)", ErrGhostsTaken, b.Name)
			}
			next = id + 1
		}
	}
	blocks := slices.Clone(gd.CustomBlocks)
	for i, look := range ghostLooks {
		blocks = append(blocks, protocol.BlockEntry{Name: look.name, Properties: look.definition(next + int32(i))})
	}
	gd.CustomBlocks = blocks
	gd.ServerBlockStateChecksum = 0 // the server's sum does not count our blocks; 0 means do not compare
	return gd, nil
}

// definition is the block the way a 1.26.70 server describes one: the names and types follow the game's own
// red shrub, which can be walked through and built over too.
func (l ghostLook) definition(blockID int32) map[string]any {
	return map[string]any{
		"components": map[string]any{
			"minecraft:geometry": map[string]any{
				"identifier": "minecraft:geometry.full_block", "bone_visibility": map[string]any{},
				"culling": "", "culling_layer": "minecraft:culling_layer.undefined", "culling_shape": "",
				"ignoreGeometryForIsSolid": false, "isV1Fullblock": false, "needsLegacyTopRotation": false,
				"useBlockTypeLightAbsorption": false, "uv_lock": false,
			},
			"minecraft:material_instances": map[string]any{
				"mappings": map[string]any{},
				"materials": map[string]any{"*": map[string]any{
					"texture": l.texture, "render_method": "blend", "tint_method": "none",
					"ambient_occlusion": float32(0), "packed_bools": uint8(0),
				}},
			},
			"minecraft:collision_box": map[string]any{"enabled": false, "boxes": []any{}, "shape": "", "useVoxelShapes": false},
			"minecraft:selection_box": map[string]any{
				"enabled": false, "origin": []float32{-8, 0, -8}, "size": []float32{16, 16, 16},
			},
			"minecraft:light_dampening":        map[string]any{"lightLevel": uint8(0)},
			"minecraft:light_emission":         map[string]any{"emission": uint8(0)},
			"minecraft:destructible_by_mining": map[string]any{"value": float32(-1)},
			"minecraft:replaceable":            map[string]any{}, // else the game would not let you build there by hand
		},
		"menu_category":      map[string]any{"category": "none", "group": "", "is_hidden_in_commands": true},
		"molangVersion":      int32(ghostMolang),
		"vanilla_block_data": map[string]any{"block_id": blockID},
	}
}

// ghostFiles are the ghosts' pictures and the list that gives them the names the definitions use.
func ghostFiles(o Options) ([]entry, error) {
	if !o.Ghosts {
		return nil, nil
	}
	var out []entry
	names := map[string]any{}
	for _, look := range ghostLooks {
		path := "textures/blocks/" + look.texture
		var buf bytes.Buffer
		if err := png.Encode(&buf, look.picture()); err != nil {
			return nil, fmt.Errorf("draw %s: %w", path, err)
		}
		out = append(out, entry{path + ".png", buf.Bytes()})
		names[look.texture] = map[string]any{"textures": path}
	}
	list, err := json.MarshalIndent(map[string]any{
		"resource_pack_name": "mcproxy", "texture_name": "atlas.terrain",
		"padding": 8, "num_mip_levels": 4, // as in the game's own list
		"texture_data": names,
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ghostAtlasFile, err)
	}
	return append(out, entry{ghostAtlasFile, list}), nil
}

// picture is a faint pane with a clear edge, so single blocks can be counted.
func (l ghostLook) picture() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, ghostSize, ghostSize))
	for y := range ghostSize {
		for x := range ghostSize {
			c := l.color
			c.A = ghostFill
			if x == 0 || y == 0 || x == ghostSize-1 || y == ghostSize-1 || l.mark(x, y) {
				c.A = ghostLine
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}
