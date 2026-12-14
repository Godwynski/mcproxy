package xray

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var (
	stone   = Hash("minecraft:stone", nil)
	diamond = Hash("minecraft:diamond_ore", nil)
	water   = Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)})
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
	if Hash("minecraft:deepslate", map[string]any{"pillar_axis": "x"}) == Hash("minecraft:deepslate", map[string]any{"pillar_axis": "y"}) {
		t.Fatal("different states hashed equal")
	}
}

func TestBlock(t *testing.T) {
	if DefaultFilter().Block(stone) != glass {
		t.Error("stone not hidden")
	}
	if DefaultFilter().Block(Hash("minecraft:deepslate", map[string]any{"pillar_axis": "y"})) != glass {
		t.Error("deepslate not hidden")
	}
	for _, id := range []uint32{diamond, water, glass, Hash("minecraft:air", nil)} {
		if DefaultFilter().Block(id) != id {
			t.Errorf("block %#x should pass through", id)
		}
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

func TestSubChunksRewritesPalettes(t *testing.T) {
	trailer := []byte{0xAA, 0xBB, 0xCC} // biomes etc. must survive untouched
	in := join(
		[]byte{9, 2, 0xFC}, layer(1, stone, diamond), layer(0, water), // v9: 2 layers, y=-4
		[]byte{8, 1}, layer(0, stone), // all-stone sub-chunk
		[]byte{1}, layer(3, diamond, stone, water), // legacy single-layer, odd bit width
		trailer,
	)
	orig := bytes.Clone(in)
	want := join(
		[]byte{9, 2, 0xFC}, layer(1, glass, diamond), layer(0, water),
		[]byte{8, 1}, layer(0, glass),
		[]byte{1}, layer(3, diamond, glass, water),
		trailer,
	)
	got, err := DefaultFilter().SubChunks(in, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("rewritten payload mismatch\n got %x\nwant %x", got, want)
	}
	if !bytes.Equal(in, orig) {
		t.Fatal("input payload was modified")
	}
}

func TestSubChunksZeroCountIsCopy(t *testing.T) {
	in := []byte{1, 2, 3}
	got, err := DefaultFilter().SubChunks(in, 0)
	if err != nil || !bytes.Equal(got, in) {
		t.Fatalf("got %x, %v", got, err)
	}
	got[0] = 99
	if in[0] != 1 {
		t.Fatal("zero-count output aliased input slice")
	}
}

func TestSubChunksErrors(t *testing.T) {
	full := join([]byte{8, 1}, layer(2, stone, diamond))
	cases := map[string]struct {
		in    []byte
		count int
		want  string
	}{
		"empty":           {nil, 1, "sub-chunk 0"},
		"unknown version": {[]byte{7, 1}, 1, "unknown version 7"},
		"truncated v9":    {[]byte{9, 1}, 1, "truncated header"},
		"nbt palette":     {[]byte{8, 1, 2 << 1}, 1, "palette is NBT"},
		"bad bits":        {[]byte{8, 1, 7<<1 | 1}, 1, "invalid bits per block 7"},
		"truncated data":  {full[:100], 1, "truncated block data"},
		"no palette":      {full[:len(full)-2], 1, "palette"},
		"bad size":        {join([]byte{8, 1}, layer(1)), 1, "invalid palette size 0"},
		"count too high":  {full, 2, "sub-chunk 1"},
		"negative count":  {full, -1, "invalid sub-chunk count"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := DefaultFilter().SubChunks(tc.in, tc.count)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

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
	if MiningLimitationNote == "" {
		t.Fatal("MiningLimitationNote must be non-empty")
	}
}

func TestPresetsAndCustomOreFiltering(t *testing.T) {
	overworldOres := []uint32{
		Hash("minecraft:coal_ore", nil),
		Hash("minecraft:deepslate_coal_ore", nil),
		Hash("minecraft:copper_ore", nil),
		Hash("minecraft:deepslate_copper_ore", nil),
		Hash("minecraft:iron_ore", nil),
		Hash("minecraft:deepslate_iron_ore", nil),
		Hash("minecraft:gold_ore", nil),
		Hash("minecraft:deepslate_gold_ore", nil),
		Hash("minecraft:redstone_ore", nil),
		Hash("minecraft:lit_redstone_ore", nil),
		Hash("minecraft:deepslate_redstone_ore", nil),
		Hash("minecraft:lit_deepslate_redstone_ore", nil),
		Hash("minecraft:lapis_ore", nil),
		Hash("minecraft:deepslate_lapis_ore", nil),
		Hash("minecraft:diamond_ore", nil),
		Hash("minecraft:deepslate_diamond_ore", nil),
		Hash("minecraft:emerald_ore", nil),
		Hash("minecraft:deepslate_emerald_ore", nil),
	}
	netherOres := []uint32{
		Hash("minecraft:quartz_ore", nil),
		Hash("minecraft:nether_quartz_ore", nil),
		Hash("minecraft:nether_gold_ore", nil),
		Hash("minecraft:ancient_debris", nil),
	}
	allFillers := []uint32{
		Hash("minecraft:stone", nil),
		Hash("minecraft:deepslate", map[string]any{"pillar_axis": "x"}),
		Hash("minecraft:deepslate", map[string]any{"pillar_axis": "y"}),
		Hash("minecraft:deepslate", map[string]any{"pillar_axis": "z"}),
		Hash("minecraft:granite", nil),
		Hash("minecraft:diorite", nil),
		Hash("minecraft:andesite", nil),
		Hash("minecraft:tuff", nil),
		Hash("minecraft:calcite", nil),
		Hash("minecraft:dripstone_block", nil),
		Hash("minecraft:smooth_basalt", nil),
		Hash("minecraft:dirt", nil),
		Hash("minecraft:coarse_dirt", nil),
		Hash("minecraft:grass_block", nil),
		Hash("minecraft:gravel", nil),
		Hash("minecraft:sand", nil),
		Hash("minecraft:netherrack", nil),
		Hash("minecraft:blackstone", nil),
		Hash("minecraft:basalt", map[string]any{"pillar_axis": "x"}),
		Hash("minecraft:basalt", map[string]any{"pillar_axis": "y"}),
		Hash("minecraft:basalt", map[string]any{"pillar_axis": "z"}),
		Hash("minecraft:soul_sand", nil),
		Hash("minecraft:soul_soil", nil),
		Hash("minecraft:end_stone", nil),
	}

	var passthrough []uint32
	for depth := int32(0); depth <= 15; depth++ {
		passthrough = append(passthrough,
			Hash("minecraft:water", map[string]any{"liquid_depth": depth}),
			Hash("minecraft:flowing_water", map[string]any{"liquid_depth": depth}),
			Hash("minecraft:lava", map[string]any{"liquid_depth": depth}),
		)
	}
	passthrough = append(passthrough,
		Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"}),
		Hash("minecraft:trapped_chest", map[string]any{"minecraft:cardinal_direction": "south"}),
		Hash("minecraft:ender_chest", map[string]any{"minecraft:cardinal_direction": "east"}),
		Hash("minecraft:wooden_door", map[string]any{"direction": int32(0), "open_bit": false, "upper_block_bit": false, "door_hinge_bit": false}),
		Hash("minecraft:iron_door", map[string]any{"direction": int32(1), "open_bit": true, "upper_block_bit": false, "door_hinge_bit": false}),
		Hash("minecraft:air", nil),
		Hash("minecraft:glass", nil),
		Hash("custom:my_modded_block", map[string]any{"variant": int32(3)}),
		uint32(0xDEADBEEF),
	)

	t.Run("preset all", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetAll})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range allFillers {
			if got := f.Block(id); got != glass {
				t.Fatalf("filler %#x -> %#x, want glass %#x", id, got, glass)
			}
		}
		for _, id := range append(append([]uint32(nil), overworldOres...), netherOres...) {
			if got := f.Block(id); got != id {
				t.Fatalf("all preset hid ore %#x", id)
			}
		}
		for _, id := range passthrough {
			if got := f.Block(id); got != id {
				t.Fatalf("all preset altered pass-through block %#x", id)
			}
		}
	})

	t.Run("preset overworld", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetOverworld})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range overworldOres {
			if got := f.Block(id); got != id {
				t.Fatalf("overworld preset hid overworld ore %#x", id)
			}
		}
		for _, id := range netherOres {
			if got := f.Block(id); got != glass {
				t.Fatalf("overworld preset did not hide nether ore %#x", id)
			}
		}
		for _, id := range allFillers {
			if got := f.Block(id); got != glass {
				t.Fatalf("overworld preset did not hide filler %#x", id)
			}
		}
		for _, id := range passthrough {
			if got := f.Block(id); got != id {
				t.Fatalf("overworld preset altered pass-through block %#x", id)
			}
		}
	})

	t.Run("preset nether", func(t *testing.T) {
		f, err := NewFilter(Config{Preset: PresetNether})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range netherOres {
			if got := f.Block(id); got != id {
				t.Fatalf("nether preset hid nether ore %#x", id)
			}
		}
		for _, id := range overworldOres {
			if got := f.Block(id); got != glass {
				t.Fatalf("nether preset did not hide overworld ore %#x", id)
			}
		}
		for _, id := range passthrough {
			if got := f.Block(id); got != id {
				t.Fatalf("nether preset altered pass-through block %#x", id)
			}
		}
	})

	t.Run("custom subset diamond and ancient debris only", func(t *testing.T) {
		f, err := NewFilter(Config{
			Preset: PresetCustom,
			SelectedOres: map[string]bool{
				"diamond":        true,
				"ancient_debris": true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []uint32{
			Hash("minecraft:diamond_ore", nil),
			Hash("minecraft:deepslate_diamond_ore", nil),
			Hash("minecraft:ancient_debris", nil),
		} {
			if got := f.Block(id); got != id {
				t.Fatalf("selected ore %#x was hidden", id)
			}
		}
		for _, id := range []uint32{
			Hash("minecraft:coal_ore", nil),
			Hash("minecraft:iron_ore", nil),
			Hash("minecraft:deepslate_gold_ore", nil),
			Hash("minecraft:lit_redstone_ore", nil),
			Hash("minecraft:nether_gold_ore", nil),
			Hash("minecraft:quartz_ore", nil),
		} {
			if got := f.Block(id); got != glass {
				t.Fatalf("unselected ore %#x was not hidden", id)
			}
		}
		for _, id := range passthrough {
			if got := f.Block(id); got != id {
				t.Fatalf("custom filter altered pass-through block %#x", id)
			}
		}
	})

	t.Run("preset with per-ore overrides", func(t *testing.T) {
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
		if f.Block(Hash("minecraft:coal_ore", nil)) != glass {
			t.Fatal("overridden coal_ore should be hidden")
		}
		if f.Block(Hash("minecraft:deepslate_copper_ore", nil)) != glass {
			t.Fatal("overridden deepslate_copper_ore should be hidden")
		}
		if f.Block(Hash("minecraft:ancient_debris", nil)) != Hash("minecraft:ancient_debris", nil) {
			t.Fatal("overridden ancient_debris should be visible")
		}
		if f.Block(Hash("minecraft:diamond_ore", nil)) != Hash("minecraft:diamond_ore", nil) {
			t.Fatal("diamond_ore should remain visible under overworld preset")
		}
	})

	t.Run("unknown preset returns error", func(t *testing.T) {
		if _, err := NewFilter(Config{Preset: "end-only"}); err == nil {
			t.Fatal("expected error for unknown preset")
		}
	})

	t.Run("zero config defaults to all and empty selected map hides all cataloged ores", func(t *testing.T) {
		def, err := NewFilter(Config{})
		if err != nil {
			t.Fatal(err)
		}
		if def.Config().Preset != PresetAll {
			t.Fatalf("zero config preset = %q, want %q", def.Config().Preset, PresetAll)
		}
		if def.Block(Hash("minecraft:ancient_debris", nil)) != Hash("minecraft:ancient_debris", nil) {
			t.Fatal("zero config should keep all ores visible")
		}

		none, err := NewFilter(Config{SelectedOres: map[string]bool{}})
		if err != nil {
			t.Fatal(err)
		}
		if none.Config().Preset != PresetCustom {
			t.Fatalf("empty SelectedOres preset = %q, want %q", none.Config().Preset, PresetCustom)
		}
		if none.Block(Hash("minecraft:diamond_ore", nil)) != glass {
			t.Fatal("empty custom selection should hide diamond_ore")
		}
		if none.Block(water) != water {
			t.Fatal("empty custom selection must still pass through water")
		}

		// Defensive copy check on SelectedOres().
		sel := def.SelectedOres()
		sel["diamond"] = false
		if !def.SelectedOres()["diamond"] {
			t.Fatal("SelectedOres() did not return a defensive copy")
		}
	})
}

func TestSubChunksAllValidBitWidths(t *testing.T) {
	f, err := NewFilter(Config{
		Preset:       PresetCustom,
		SelectedOres: map[string]bool{"diamond": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	iron := Hash("minecraft:iron_ore", nil)
	custom := Hash("custom:crystal", nil)

	for _, bits := range []int{0, 1, 2, 3, 4, 5, 6, 8, 16} {
		t.Run("bits_"+string(rune('0'+bits/10))+string(rune('0'+bits%10)), func(t *testing.T) {
			var in, want []byte
			if bits == 0 {
				in = join([]byte{9, 1, 0x00}, layer(0, iron))
				want = join([]byte{9, 1, 0x00}, layer(0, glass))
			} else {
				in = join([]byte{9, 2, 0x01}, layer(bits, stone, iron, diamond, custom), layer(0, water))
				want = join([]byte{9, 2, 0x01}, layer(bits, glass, glass, diamond, custom), layer(0, water))
			}
			orig := bytes.Clone(in)
			got, err := f.SubChunks(in, 1)
			if err != nil {
				t.Fatalf("bits=%d: %v", bits, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("bits=%d: payload mismatch", bits)
			}
			if !bytes.Equal(in, orig) {
				t.Fatalf("bits=%d: input mutated", bits)
			}
		})
	}
}

func TestFilterPacketConsistency(t *testing.T) {
	f, err := NewFilter(Config{
		Preset:       PresetCustom,
		SelectedOres: map[string]bool{"diamond": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	coal := Hash("minecraft:coal_ore", nil)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})

	t.Run("level chunk inline and immutability", func(t *testing.T) {
		raw := join([]byte{9, 2, 0x00}, layer(2, stone, coal, diamond, chest), layer(0, water), []byte{0xDE, 0xAD})
		origRaw := bytes.Clone(raw)
		in := &packet.LevelChunk{
			Position:      protocol.ChunkPos{1, 2},
			Dimension:     packet.DimensionOverworld,
			SubChunkCount: 1,
			RawPayload:    raw,
		}
		outPk, err := f.FilterPacket(in)
		if err != nil {
			t.Fatal(err)
		}
		out := outPk.(*packet.LevelChunk)
		want := join([]byte{9, 2, 0x00}, layer(2, glass, glass, diamond, chest), layer(0, water), []byte{0xDE, 0xAD})
		if !bytes.Equal(out.RawPayload, want) {
			t.Fatal("filtered LevelChunk payload mismatch")
		}
		if !bytes.Equal(in.RawPayload, origRaw) {
			t.Fatal("input LevelChunk RawPayload was mutated")
		}
	})

	t.Run("level chunk blob cache passes through untouched", func(t *testing.T) {
		in := &packet.LevelChunk{
			CacheEnabled:  true,
			SubChunkCount: 4,
			BlobHashes:    []uint64{1, 2, 3, 4, 5},
			RawPayload:    []byte{0x00},
		}
		outPk, err := f.FilterPacket(in)
		if err != nil || outPk != in {
			t.Fatalf("blob-cached LevelChunk should pass through: out=%v err=%v", outPk, err)
		}
	})

	t.Run("level chunk request mode passes through without error", func(t *testing.T) {
		biomes := []byte{0x01, 0x02, 0x03}
		in := &packet.LevelChunk{
			Position:      protocol.ChunkPos{3, 4},
			Dimension:     packet.DimensionOverworld,
			SubChunkCount: 0,
			SubChunkLimit: protocol.Option[int32](24),
			RawPayload:    biomes,
		}
		outPk, err := f.FilterPacket(in)
		if err != nil {
			t.Fatal(err)
		}
		out := outPk.(*packet.LevelChunk)
		if !bytes.Equal(out.RawPayload, biomes) {
			t.Fatal("request-mode LevelChunk payload altered")
		}
	})

	t.Run("level chunk malformed passes through unchanged with error", func(t *testing.T) {
		bad := []byte{9, 1} // truncated v9 header
		in := &packet.LevelChunk{
			SubChunkCount: 1,
			RawPayload:    bad,
		}
		outPk, err := f.FilterPacket(in)
		if err == nil {
			t.Fatal("expected parse error for malformed LevelChunk")
		}
		if !bytes.Equal(outPk.(*packet.LevelChunk).RawPayload, bad) {
			t.Fatal("malformed LevelChunk was not preserved unchanged")
		}
	})

	t.Run("sub-chunk request response preserves bad entries and rewrites valid entries", func(t *testing.T) {
		validRaw := join([]byte{9, 1, 0x00}, layer(2, stone, coal, diamond, water))
		origValid := bytes.Clone(validRaw)
		badRaw := []byte{8, 1, 2 << 1} // NBT palette -> malformed for network ID mode
		in := &packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{0, 0, 0},
			SubChunkEntries: []protocol.SubChunkEntry{
				{
					Offset:     protocol.SubChunkOffset{0, 0, 0},
					Result:     protocol.SubChunkResultSuccess,
					RawPayload: protocol.Option(validRaw),
				},
				{
					Offset: protocol.SubChunkOffset{0, 1, 0},
					Result: protocol.SubChunkResultSuccessAllAir,
				},
				{
					Offset:     protocol.SubChunkOffset{0, 2, 0},
					Result:     protocol.SubChunkResultSuccess,
					RawPayload: protocol.Option(badRaw),
				},
			},
		}
		outPk, err := f.FilterPacket(in)
		if err == nil {
			t.Fatal("expected error due to malformed sub-chunk entry")
		}
		out := outPk.(*packet.SubChunk)
		got0, _ := out.SubChunkEntries[0].RawPayload.Value()
		want0 := join([]byte{9, 1, 0x00}, layer(2, glass, glass, diamond, water))
		if !bytes.Equal(got0, want0) {
			t.Fatal("valid sub-chunk entry was not rewritten")
		}
		got2, _ := out.SubChunkEntries[2].RawPayload.Value()
		if !bytes.Equal(got2, badRaw) {
			t.Fatal("malformed sub-chunk entry was altered instead of preserved")
		}
		origIn0, _ := in.SubChunkEntries[0].RawPayload.Value()
		if !bytes.Equal(origIn0, origValid) {
			t.Fatal("input SubChunk entry was mutated")
		}
	})

	t.Run("update block and update sub-chunk blocks stay consistent", func(t *testing.T) {
		ub := &packet.UpdateBlock{NewBlockRuntimeID: coal}
		outUB, err := f.FilterPacket(ub)
		if err != nil {
			t.Fatal(err)
		}
		if outUB.(*packet.UpdateBlock).NewBlockRuntimeID != glass {
			t.Fatal("UpdateBlock unselected ore not mapped to glass")
		}
		if ub.NewBlockRuntimeID != coal {
			t.Fatal("input UpdateBlock was mutated")
		}

		ubKeep := &packet.UpdateBlock{NewBlockRuntimeID: diamond}
		outKeep, _ := f.FilterPacket(ubKeep)
		if outKeep.(*packet.UpdateBlock).NewBlockRuntimeID != diamond {
			t.Fatal("UpdateBlock selected ore was hidden")
		}

		usb := &packet.UpdateSubChunkBlocks{
			Blocks: []protocol.BlockChangeEntry{
				{BlockRuntimeID: stone},
				{BlockRuntimeID: coal},
				{BlockRuntimeID: diamond},
				{BlockRuntimeID: chest},
			},
			Extra: []protocol.BlockChangeEntry{
				{BlockRuntimeID: water},
				{BlockRuntimeID: coal},
			},
		}
		outUSB, err := f.FilterPacket(usb)
		if err != nil {
			t.Fatal(err)
		}
		got := outUSB.(*packet.UpdateSubChunkBlocks)
		wantBlocks := []uint32{glass, glass, diamond, chest}
		for i, w := range wantBlocks {
			if got.Blocks[i].BlockRuntimeID != w {
				t.Fatalf("Blocks[%d] = %#x, want %#x", i, got.Blocks[i].BlockRuntimeID, w)
			}
		}
		if got.Extra[0].BlockRuntimeID != water || got.Extra[1].BlockRuntimeID != glass {
			t.Fatalf("Extra layer mismatch: %+v", got.Extra)
		}
		if usb.Blocks[0].BlockRuntimeID != stone || usb.Extra[1].BlockRuntimeID != coal {
			t.Fatal("input UpdateSubChunkBlocks was mutated")
		}
	})
}

func TestThroughWallsAllowlistMode(t *testing.T) {
	f, err := NewFilter(Config{
		Preset:       PresetCustom,
		SelectedOres: map[string]bool{"diamond": true, "iron": true, "ancient_debris": true},
		ThroughWalls: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !f.Config().ThroughWalls {
		t.Fatal("Config().ThroughWalls = false, want true")
	}

	hidden := []uint32{
		Hash("minecraft:cherry_planks", nil),
		Hash("minecraft:oak_planks", nil),
		Hash("minecraft:cobblestone", nil),
		Hash("minecraft:cobbled_deepslate", nil),
		Hash("minecraft:bedrock", nil),
		Hash("minecraft:stone", nil),
		Hash("minecraft:dirt", nil),
		Hash("minecraft:stone_bricks", nil),
		Hash("minecraft:white_concrete", nil),
		Hash("minecraft:coal_ore", nil),   // unselected ore
		Hash("minecraft:quartz_ore", nil), // unselected ore
		Hash("minecraft:copper_ore", nil), // unselected ore
		Hash("minecraft:raw_copper_block", nil),
	}
	for _, id := range hidden {
		if got := f.Block(id); got != glass {
			t.Fatalf("ThroughWalls should replace %#x with glass (%#x), got %#x", id, glass, got)
		}
	}

	kept := []uint32{
		Hash("minecraft:air", nil),
		Hash("minecraft:cave_air", nil),
		Hash("minecraft:void_air", nil),
		Hash("minecraft:glass", nil),
		Hash("minecraft:diamond_ore", nil),
		Hash("minecraft:deepslate_diamond_ore", nil),
		Hash("minecraft:iron_ore", nil),
		Hash("minecraft:deepslate_iron_ore", nil),
		Hash("minecraft:raw_iron_block", nil),
		Hash("minecraft:ancient_debris", nil),
		Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"}),
		Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "south"}),
		Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "east"}),
		Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "west"}),
		Hash("minecraft:trapped_chest", map[string]any{"minecraft:cardinal_direction": "north"}),
		Hash("minecraft:ender_chest", map[string]any{"minecraft:cardinal_direction": "south"}),
		Hash("minecraft:copper_chest", map[string]any{"minecraft:cardinal_direction": "east"}),
		Hash("minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": false}),
		Hash("minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": true}),
		Hash("minecraft:undyed_shulker_box", nil),
		Hash("minecraft:cyan_shulker_box", nil),
		Hash("minecraft:furnace", map[string]any{"minecraft:cardinal_direction": "west"}),
		Hash("minecraft:mob_spawner", nil),
		Hash("minecraft:trial_spawner", map[string]any{"trial_spawner_state": int32(1), "ominous": false}),
		Hash("minecraft:vault", map[string]any{"minecraft:cardinal_direction": "north", "vault_state": "active", "ominous": false}),
		Hash("minecraft:obsidian", nil),
		Hash("minecraft:end_portal_frame", map[string]any{"direction": int32(0), "end_portal_eye_bit": true}),
		Hash("minecraft:portal", map[string]any{"portal_axis": "x"}),
		Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)}),
		Hash("minecraft:lava", map[string]any{"liquid_depth": int32(7)}),
	}
	for _, id := range kept {
		if got := f.Block(id); got != id {
			t.Fatalf("ThroughWalls hid keep-listed block %#x -> %#x", id, got)
		}
	}

	// Blob-cached SubChunk packet must pass through untouched.
	cachedSub := &packet.SubChunk{
		CacheEnabled: true,
		SubChunkEntries: []protocol.SubChunkEntry{
			{Result: protocol.SubChunkResultSuccess, BlobHash: protocol.Option(uint64(12345))},
		},
	}
	out, err := f.FilterPacket(cachedSub)
	if err != nil || out != cachedSub {
		t.Fatalf("CacheEnabled SubChunk should pass through unchanged: out=%v err=%v", out, err)
	}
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
}

// A v9 sub-chunk with zero layers is empty: the filter passes it through and lookups read air.
func TestZeroLayerSubChunkIsAir(t *testing.T) {
	empty := []byte{9, 0, 0xFE} // version 9, 0 layers, y index -2
	y, layers, err := ReadSubChunkHeader(bytes.NewBuffer(empty), 5)
	if err != nil || layers != 0 || y != -2 {
		t.Fatalf("header = (%d, %d, %v), want (-2, 0, nil)", y, layers, err)
	}
	f, err := NewFilter(Config{Preset: PresetAll})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.SubChunks(empty, 1)
	if err != nil || !bytes.Equal(out, empty) {
		t.Fatalf("filter = (%x, %v), want unchanged %x", out, err, empty)
	}
	if _, id, err := readSubChunkBlock(bytes.NewBuffer(empty), 0, 0); err != nil || id != airBlockID {
		t.Fatalf("block = (%d, %v), want air", id, err)
	}
	ids := subChunkSource{raw: empty, baseY: 0, count: 1, exactY: true}.decode(-2)
	if ids == nil || ids[0] != airBlockID || ids[4095] != airBlockID {
		t.Fatal("decoded zero-layer sub-chunk is not all air")
	}
}
