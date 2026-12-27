package clientpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"math"
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"mcproxy/internal/xray"
)

func serverBlock(name string, id int32) protocol.BlockEntry {
	return protocol.BlockEntry{Name: name, Properties: map[string]any{"vanilla_block_data": map[string]any{"block_id": id}}}
}

func TestAddGhostsOnlyChangesTheCopy(t *testing.T) {
	theirs := make([]protocol.BlockEntry, 0, 8) // spare room: appending in place would write into the server's list
	theirs = append(theirs, serverBlock("minecraft:red_shrub", 1403), serverBlock("shop:sign", 10007))
	gd := minecraft.GameData{UseBlockNetworkIDHashes: true, ServerBlockStateChecksum: 99, CustomBlocks: theirs}
	got, err := AddGhosts(gd)
	if err != nil {
		t.Fatal(err)
	}
	if len(gd.CustomBlocks) != 2 || gd.ServerBlockStateChecksum != 99 || theirs[:3][2].Name != "" {
		t.Fatalf("the server's own data changed: %+v", gd)
	}
	if got.ServerBlockStateChecksum != 0 || !reflect.DeepEqual(got.CustomBlocks[:2], gd.CustomBlocks) {
		t.Fatalf("the game's copy lost something: %+v", got)
	}
	seen := map[int32]bool{1403: true, 10007: true}
	for _, b := range got.CustomBlocks[2:] {
		if !IsGhost(xray.Hash(b.Name, nil)) {
			t.Errorf("%s is not known as a ghost", b.Name)
		}
		id := b.Properties["vanilla_block_data"].(map[string]any)["block_id"].(int32)
		if id < 10000 || seen[id] {
			t.Errorf("%s has number %d, which is taken or the game's own", b.Name, id)
		}
		seen[id] = true
	}
	if len(got.CustomBlocks) != 5 {
		t.Fatalf("%d blocks, want the server's two and three ghosts", len(got.CustomBlocks))
	}
}

func TestAddGhostsRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		gd   minecraft.GameData
		want error
	}{
		"numbered":       {minecraft.GameData{}, ErrNumberedBlocks},
		"name taken":     {minecraft.GameData{UseBlockNetworkIDHashes: true, CustomBlocks: []protocol.BlockEntry{{Name: "mcproxy:ghost_wrong"}}}, ErrGhostsTaken},
		"no number left": {minecraft.GameData{UseBlockNetworkIDHashes: true, CustomBlocks: []protocol.BlockEntry{serverBlock("a:b", math.MaxInt32)}}, ErrGhostsTaken},
	} {
		got, err := AddGhosts(c.gd)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if !reflect.DeepEqual(got, c.gd) {
			t.Errorf("%s: the world was changed all the same", name)
		}
	}
}

func TestGhostIDsAreNobodyElses(t *testing.T) {
	ids := map[uint32]bool{}
	for g := range Ghost(len(ghostLooks)) {
		if ids[g.ID()] || !IsGhost(g.ID()) {
			t.Fatalf("ghost %d shares its ID or is not recognised", g)
		}
		ids[g.ID()] = true
		if name, known := xray.BlockName(g.ID()); known {
			t.Errorf("ghost %d has the ID of %s", g, name)
		}
	}
	if IsGhost(0) || IsGhost(xray.Hash("minecraft:air", nil)) {
		t.Fatal("air counts as a ghost")
	}
}

// The game reads the definition as network NBT, where a wrong type is a wrong block.
func TestGhostDefinitionOnTheWire(t *testing.T) {
	gd, err := AddGhosts(minecraft.GameData{UseBlockNetworkIDHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range gd.CustomBlocks {
		raw, err := nbt.Marshal(b.Properties)
		if err != nil {
			t.Fatalf("%s: %v", b.Name, err)
		}
		var def map[string]any
		if err := nbt.Unmarshal(raw, &def); err != nil {
			t.Fatalf("%s: %v", b.Name, err)
		}
		c := def["components"].(map[string]any)
		field := func(component, name string) any { return c["minecraft:"+component].(map[string]any)[name] }
		if field("collision_box", "enabled") != uint8(0) || field("selection_box", "enabled") != uint8(0) ||
			field("light_dampening", "lightLevel") != uint8(0) || c["minecraft:replaceable"] == nil {
			t.Errorf("%s can be bumped into, clicked, darkens or cannot be built over: %+v", b.Name, c)
		}
		all := field("material_instances", "materials").(map[string]any)["*"].(map[string]any)
		if _, isFloat := all["ambient_occlusion"].(float32); !isFloat || all["render_method"] != "blend" {
			t.Errorf("%s has material %+v", b.Name, all)
		}
	}
}

func TestGhostPicturesBelongToTheDefinitions(t *testing.T) {
	entries := unpack(t, Options{Ghosts: true})
	var atlas struct {
		Name string `json:"texture_name"`
		Data map[string]struct {
			Textures string `json:"textures"`
		} `json:"texture_data"`
	}
	if err := json.Unmarshal(entries["textures/terrain_texture.json"], &atlas); err != nil {
		t.Fatal(err)
	}
	if atlas.Name != "atlas.terrain" || len(atlas.Data) != 3 {
		t.Fatalf("list = %+v", atlas)
	}
	gd, _ := AddGhosts(minecraft.GameData{UseBlockNetworkIDHashes: true})
	pictures := map[string]bool{}
	for _, b := range gd.CustomBlocks {
		materials := b.Properties["components"].(map[string]any)["minecraft:material_instances"].(map[string]any)["materials"].(map[string]any)
		texture := materials["*"].(map[string]any)["texture"].(string)
		raw := entries[atlas.Data[texture].Textures+".png"]
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s has no picture: %v", b.Name, err)
		}
		if size := img.Bounds().Size(); size.X != 16 || size.Y != 16 {
			t.Errorf("%s is %v", b.Name, size)
		}
		if _, _, _, a := img.At(5, 3).RGBA(); a == 0 || a > 0x8000 {
			t.Errorf("%s: the pane has alpha %#x, want faint but there", b.Name, a)
		}
		if pictures[string(raw)] {
			t.Errorf("%s looks like another ghost", b.Name)
		}
		pictures[string(raw)] = true
	}
	// The file to install by hand cannot bring the blocks, so it must not count as something chosen.
	if _, err := File(Options{Ghosts: true}); !errors.Is(err, ErrNothingChosen) {
		t.Errorf("a file with nothing but pictures for blocks that are not there: %v", err)
	}
}
