package xray

import (
	"bytes"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var (
	stone   = Hash("minecraft:stone", nil)
	diamond = Hash("minecraft:diamond_ore", nil)
	water   = Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)})
	glass   = Hash("minecraft:glass", nil)
)

// Known hash anchor: minecraft:air is -604749536 on servers using block network ID hashes.
func TestHashMatchesVanilla(t *testing.T) {
	if got, want := Hash("minecraft:air", nil), uint32(0xDBF44120); got != want {
		t.Fatalf("air hash = %#x (%d), want %#x (-604749536)", got, int32(got), want)
	}
}

func TestHashStateOrderIrrelevantAndDistinct(t *testing.T) {
	a := Hash("minecraft:x", map[string]any{"a": "1", "b": int32(2), "c": true})
	b := Hash("minecraft:x", map[string]any{"c": true, "b": int32(2), "a": "1"})
	if a != b {
		t.Fatal("hash depends on map order")
	}
	// Extended integer and byte NBT state types must hash identically to their canonical forms.
	if got := Hash("minecraft:x", map[string]any{"a": "1", "b": int64(2), "c": uint8(1)}); got != a {
		t.Fatalf("int64/uint8 hash = %#x, want %#x", got, a)
	}
	if got := Hash("minecraft:x", map[string]any{"a": "1", "b": int(2), "c": int8(1)}); got != a {
		t.Fatalf("int/int8 hash = %#x, want %#x", got, a)
	}
	if got := Hash("minecraft:x", map[string]any{"a": "1", "b": int16(2), "c": uint8(1)}); got != a {
		t.Fatalf("int16 hash = %#x, want %#x", got, a)
	}
	if got := Hash("minecraft:x", map[string]any{"a": "1", "b": uint16(2), "c": uint8(1)}); got != a {
		t.Fatalf("uint16 hash = %#x, want %#x", got, a)
	}
	if got := Hash("minecraft:x", map[string]any{"a": "1", "b": uint32(2), "c": uint8(1)}); got != a {
		t.Fatalf("uint32 hash = %#x, want %#x", got, a)
	}
	if Hash("minecraft:deepslate", map[string]any{"pillar_axis": "x"}) == Hash("minecraft:deepslate", map[string]any{"pillar_axis": "y"}) {
		t.Fatal("different states hashed equal")
	}
}

// layer encodes one network paletted storage with distinguishable block data.
func layer(bits int, palette ...uint32) []byte {
	var b bytes.Buffer
	b.WriteByte(byte(bits<<1 | 1))
	if bits != 0 {
		perWord := 32 / bits
		for i := 0; i < (4096+perWord-1)/perWord*4; i++ {
			b.WriteByte(byte(i))
		}
		protocol.WriteVarint32(&b, int32(len(palette)))
	}
	for _, id := range palette {
		protocol.WriteVarint32(&b, int32(id))
	}
	return b.Bytes()
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func TestCatalogAndPresetsMetadata(t *testing.T) {
	presets := Presets()
	wantPresets := []string{PresetAll, PresetOverworld, PresetNether}
	if len(presets) != len(wantPresets) {
		t.Fatalf("len(Presets()) = %d, want %d", len(presets), len(wantPresets))
	}
	for i, want := range wantPresets {
		if presets[i].ID != want || presets[i].Label == "" {
			t.Fatalf("preset[%d] = %+v, want ID=%q with non-empty Label", i, presets[i], want)
		}
	}

	cat := Catalog()
	if len(cat) < 11 {
		t.Fatalf("expected at least 11 ore groups in catalog, got %d", len(cat))
	}
	byID := make(map[string]OreGroup, len(cat))
	for _, g := range cat {
		if g.ID == "" || g.Label == "" || len(g.Hashes) == 0 || len(g.Presets) == 0 {
			t.Fatalf("incomplete ore group metadata: %+v", g)
		}
		byID[g.ID] = g
	}
	for _, id := range []string{
		"coal", "copper", "iron", "gold", "redstone", "lapis", "diamond", "emerald",
		"nether_quartz", "nether_gold", "ancient_debris",
	} {
		if _, ok := byID[id]; !ok {
			t.Errorf("missing ore group %q from catalog", id)
		}
	}

	// Mutating returned catalog must not affect package catalog.
	cat[0].Hashes[0] = 0
	if Catalog()[0].Hashes[0] == 0 {
		t.Fatal("Catalog() did not return a defensive copy")
	}
}

func TestPresetsAndCustomOreSelection(t *testing.T) {
	t.Run("preset all selects overworld and nether ores", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetAll})
		if err != nil {
			t.Fatal(err)
		}
		sel := f.SelectedOres()
		if !sel["diamond"] || !sel["coal"] || !sel["ancient_debris"] || !sel["nether_quartz"] {
			t.Fatalf("PresetAll missing expected ores: %+v", sel)
		}
	})

	t.Run("preset overworld", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetOverworld})
		if err != nil {
			t.Fatal(err)
		}
		sel := f.SelectedOres()
		if !sel["diamond"] || !sel["coal"] || sel["ancient_debris"] || sel["nether_gold"] {
			t.Fatalf("PresetOverworld selection mismatch: %+v", sel)
		}
	})

	t.Run("preset nether", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetNether})
		if err != nil {
			t.Fatal(err)
		}
		sel := f.SelectedOres()
		if !sel["ancient_debris"] || !sel["nether_quartz"] || sel["diamond"] || sel["coal"] {
			t.Fatalf("PresetNether selection mismatch: %+v", sel)
		}
	})

	t.Run("custom subset and overrides", func(t *testing.T) {
		f, err := NewFilter(Config{
			Preset: PresetOverworld,
			SelectedOres: map[string]bool{
				"coal":           false,
				"copper":         false,
				"ancient_debris": true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		sel := f.SelectedOres()
		if sel["coal"] || sel["copper"] || !sel["ancient_debris"] || !sel["diamond"] {
			t.Fatalf("override selection mismatch: %+v", sel)
		}
	})

	t.Run("unknown preset returns error", func(t *testing.T) {
		if _, err := NewFilter(Config{Preset: "end-only"}); err == nil {
			t.Fatal("expected error for unknown preset")
		}
	})

	t.Run("zero config defaults to all and empty selected map hides all ores", func(t *testing.T) {
		def, err := NewFilter(Config{})
		if err != nil {
			t.Fatal(err)
		}
		if def.Config().Preset != PresetAll {
			t.Fatalf("zero config preset = %q, want %q", def.Config().Preset, PresetAll)
		}
		if !def.SelectedOres()["ancient_debris"] {
			t.Fatal("zero config should select all ores")
		}

		none, err := NewFilter(Config{SelectedOres: map[string]bool{}})
		if err != nil {
			t.Fatal(err)
		}
		if none.Config().Preset != PresetCustom {
			t.Fatalf("empty SelectedOres preset = %q, want %q", none.Config().Preset, PresetCustom)
		}
		if none.SelectedOres()["diamond"] {
			t.Fatal("empty custom selection should leave diamond unselected")
		}

		// Defensive copy check on SelectedOres().
		sel := def.SelectedOres()
		sel["diamond"] = false
		if !def.SelectedOres()["diamond"] {
			t.Fatal("SelectedOres() did not return a defensive copy")
		}
	})
}

func TestBlockNameResolvesBedrockInfiniburnAndVanillaStates(t *testing.T) {
	for _, bit := range []bool{false, true} {
		id := Hash("minecraft:bedrock", map[string]any{"infiniburn_bit": bit})
		if name, ok := BlockName(id); !ok || name != "minecraft:bedrock" {
			t.Fatalf("BlockName(bedrock infiniburn_bit=%v) = (%q, %v), want (minecraft:bedrock, true)", bit, name, ok)
		}
	}
	// Vanilla fallback resolves stateful blocks not manually listed in xray.go (e.g. pointed_dripstone).
	drip := Hash("minecraft:pointed_dripstone", map[string]any{"dripstone_thickness": "tip", "hanging": false})
	if name, ok := BlockName(drip); !ok || name != "minecraft:pointed_dripstone" {
		t.Fatalf("BlockName(pointed_dripstone) = (%q, %v), want (minecraft:pointed_dripstone, true)", name, ok)
	}
	// States that 1.26.70 servers added, as read off one, and their older form.
	for id, want := range map[uint32]string{
		537649086: "minecraft:unpowered_repeater",
		Hash("minecraft:powered_repeater", map[string]any{"locked": true, "minecraft:cardinal_direction": "south", "repeater_delay": int32(3)}): "minecraft:powered_repeater",
		Hash("minecraft:scaffolding", map[string]any{"bottom": false, "stability": int32(0), "stability_check": true}):                          "minecraft:scaffolding",
		Hash("minecraft:unpowered_repeater", map[string]any{"minecraft:cardinal_direction": "north", "repeater_delay": int32(0)}):               "minecraft:unpowered_repeater",
	} {
		if name, ok := BlockName(id); !ok || name != want {
			t.Errorf("BlockName(%d) = (%q, %v), want %s", id, name, ok, want)
		}
	}
	// Exported VanillaBlockStates shares the single catalog.
	if st, ok := VanillaBlockStates()[drip]; !ok || st.Name != "minecraft:pointed_dripstone" {
		t.Fatalf("VanillaBlockStates()[pointed_dripstone] = (%+v, %v)", st, ok)
	}
	// ResolveBlockHashes still finds block families previously registered by glass keep/filler lists.
	for _, q := range []string{"furnace", "portal", "water", "obsidian", "amethyst"} {
		if len(ResolveBlockHashes(q)) == 0 {
			t.Errorf("ResolveBlockHashes(%q) returned empty set", q)
		}
	}
}

// A v9 sub-chunk with zero layers is empty: lookups read air.
func TestZeroLayerSubChunkIsAir(t *testing.T) {
	empty := []byte{9, 0, 0xFE} // version 9, 0 layers, y index -2
	y, layers, err := ReadSubChunkHeader(bytes.NewBuffer(empty), 5)
	if err != nil || layers != 0 || y != -2 {
		t.Fatalf("header = (%d, %d, %v), want (-2, 0, nil)", y, layers, err)
	}
	if _, id, err := readSubChunkBlock(bytes.NewBuffer(empty), 0, 0); err != nil || id != airBlockID {
		t.Fatalf("block = (%d, %v), want air", id, err)
	}
	ids := subChunkSource{raw: empty, baseY: 0, count: 1, exactY: true}.decode(-2, new([4096]bool))
	if ids == nil || ids[0] != airBlockID || ids[4095] != airBlockID {
		t.Fatal("decoded zero-layer sub-chunk is not all air")
	}
}
