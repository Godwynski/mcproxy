package mcstructure

import (
	"maps"
	"testing"
)

// state is a real state of name with some values changed.
func state(t *testing.T, name string, change map[string]any) uint32 {
	t.Helper()
	_, states := UpgradeBlockState(name, nil)
	states = maps.Clone(states)
	if states == nil {
		states = map[string]any{}
	}
	maps.Copy(states, change)
	rid := HashBlockState(name, states)
	if _, _, ok := VanillaState(rid); !ok {
		t.Fatalf("%s %v is not a real block state", name, states)
	}
	return rid
}

// What the game decides by itself must not count as wrong; what the player decides must.
func TestSameWhenPlacedKnowsWhoDecides(t *testing.T) {
	for _, tc := range []struct {
		desc        string
		world, plan string
		got, want   map[string]any
		same        bool
	}{
		{"a crop is planted young", "minecraft:wheat", "minecraft:wheat", map[string]any{"growth": int32(0)}, map[string]any{"growth": int32(7)}, true},
		{"petals are placed one by one", "minecraft:pink_petals", "minecraft:pink_petals", map[string]any{"growth": int32(0)}, map[string]any{"growth": int32(3)}, false},
		{"a wire gets its power from the circuit", "minecraft:redstone_wire", "minecraft:redstone_wire", map[string]any{"redstone_signal": int32(0)}, map[string]any{"redstone_signal": int32(9)}, true},
		{"a lamp is lit by the circuit", "minecraft:redstone_lamp", "minecraft:lit_redstone_lamp", nil, nil, true},
		{"a repeater is powered by the circuit", "minecraft:unpowered_repeater", "minecraft:powered_repeater", nil, nil, true},
		{"its delay is the player's", "minecraft:unpowered_repeater", "minecraft:unpowered_repeater", map[string]any{"repeater_delay": int32(1)}, map[string]any{"repeater_delay": int32(3)}, false},
		{"a player turns a detector around", "minecraft:daylight_detector", "minecraft:daylight_detector_inverted", nil, nil, false},
		{"a player opens a wooden trapdoor", "minecraft:trapdoor", "minecraft:trapdoor", map[string]any{"open_bit": false}, map[string]any{"open_bit": true}, false},
		{"only power opens an iron one", "minecraft:iron_trapdoor", "minecraft:iron_trapdoor", map[string]any{"open_bit": false}, map[string]any{"open_bit": true}, true},
		{"a melon stem turns to its melon", "minecraft:melon_stem", "minecraft:melon_stem", map[string]any{"facing_direction": int32(0)}, map[string]any{"facing_direction": int32(3)}, true},
		{"a barrel faces where it was put", "minecraft:barrel", "minecraft:barrel", map[string]any{"facing_direction": int32(0)}, map[string]any{"facing_direction": int32(3)}, false},
	} {
		_, plan, _ := VanillaState(state(t, tc.plan, tc.want))
		if got := SameWhenPlaced(state(t, tc.world, tc.got), tc.plan, plan); got != tc.same {
			t.Errorf("%s: %v, want %v", tc.desc, got, tc.same)
		}
	}
}

func TestBlocksOfSeveralItems(t *testing.T) {
	for _, tc := range []struct {
		name        string
		plan, world map[string]any
		items, left int
	}{
		{"minecraft:candle", map[string]any{"candles": int32(3)}, map[string]any{"candles": int32(1)}, 4, 2},
		{"minecraft:red_candle", map[string]any{"candles": int32(1)}, map[string]any{"candles": int32(1)}, 2, 0},
		{"minecraft:sea_pickle", map[string]any{"cluster_count": int32(2)}, map[string]any{"cluster_count": int32(0)}, 3, 2},
		{"minecraft:turtle_egg", map[string]any{"turtle_egg_count": "four_egg"}, map[string]any{"turtle_egg_count": "one_egg"}, 4, 3},
		{"minecraft:snow_layer", map[string]any{"height": int32(7)}, map[string]any{"height": int32(2)}, 8, 5},
		{"minecraft:pink_petals", map[string]any{"growth": int32(1)}, map[string]any{"growth": int32(3)}, 2, 0}, // more than planned: nothing to add
		{"minecraft:stone", nil, nil, 1, 0},
	} {
		_, plan, _ := VanillaState(state(t, tc.name, tc.plan))
		b := PlacedBlock{Name: tc.name, States: plan}
		if got := b.Items(); got != tc.items {
			t.Errorf("%s %v takes %d items, want %d", tc.name, tc.plan, got, tc.items)
		}
		if got := b.ItemsLeft(state(t, tc.name, tc.world)); got != tc.left {
			t.Errorf("%s %v on top of %v: %d left, want %d", tc.name, tc.plan, tc.world, got, tc.left)
		}
	}
	double := PlacedBlock{Name: "minecraft:oak_double_slab", ItemName: "minecraft:oak_slab", DoublePlace: true}
	if got := double.Items(); got != 2 {
		t.Errorf("a double slab takes %d items", got)
	}
	for name, left := range map[string]int{"minecraft:oak_slab": 1, "minecraft:birch_slab": 0, "minecraft:oak_double_slab": 0, "minecraft:stone": 0} {
		if got := double.ItemsLeft(state(t, name, nil)); got != left {
			t.Errorf("a double oak slab with %s there takes %d more, want %d", name, got, left)
		}
	}
	if got := double.ItemsLeft(0xdeadbeef); got != 0 {
		t.Errorf("an unknown block takes %d more", got)
	}
}

func TestToolAndClickedState(t *testing.T) {
	for name, want := range map[string]string{"minecraft:farmland": "hoe", "minecraft:grass_path": "shovel", "minecraft:dirt": ""} {
		if got := Tool(name); got != want {
			t.Errorf("Tool(%s) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"minecraft:lever": "open_bit", "minecraft:birch_fence_gate": "open_bit", "minecraft:wooden_door": "open_bit", "minecraft:iron_door": "",
		"minecraft:iron_trapdoor": "", "minecraft:powered_repeater": "repeater_delay", "minecraft:unpowered_comparator": "output_subtract_bit", "minecraft:stone": "",
	} {
		if got := ClickedState(name); got != want {
			t.Errorf("ClickedState(%s) = %q, want %q", name, got, want)
		}
	}
}

// Every Java name must lead to a block this version has, and must not be one itself: a real Bedrock block
// would silently become another.
func TestJavaNamesLeadToRealBlocks(t *testing.T) {
	for java, bedrock := range javaNames {
		name, states := UpgradeBlockState(java, nil)
		if _, _, ok := VanillaState(HashBlockState(name, states)); !ok {
			t.Errorf("%s became %s %v, which is no real block", java, name, states)
		}
		if _, _, real := VanillaState(HashBlockState(java, nil)); real && name != java {
			t.Errorf("%s exists on Bedrock but became %s", java, name)
		}
		if name == java {
			t.Errorf("%s was kept, want %s", java, bedrock)
		}
	}
}

func TestCandleCakesAndPowderSnowHaveItems(t *testing.T) {
	for _, tc := range []struct{ block, item, topping string }{
		{"minecraft:candle_cake", "minecraft:cake", "minecraft:candle"},
		{"minecraft:red_candle_cake", "minecraft:cake", "minecraft:red_candle"},
		{"minecraft:cake", "minecraft:cake", ""},
		{"minecraft:powder_snow", "minecraft:powder_snow_bucket", ""},
		{"minecraft:red_candle", "minecraft:red_candle", ""},
	} {
		item, _, double, skip := ResolveSurvivalItem(tc.block, nil)
		if item != tc.item || double || skip {
			t.Errorf("%s: item %q double %v skip %v, want %q", tc.block, item, double, skip, tc.item)
		}
		if got := Topping(tc.block); got != tc.topping {
			t.Errorf("%s: topping %q, want %q", tc.block, got, tc.topping)
		}
	}
}
