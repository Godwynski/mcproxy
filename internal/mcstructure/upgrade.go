package mcstructure

import (
	"fmt"
	"maps"
	"strings"
	"sync"

	"mcproxy/internal/xray"

	"github.com/helix-bedrock/helix-data/data"
)

// Structures exported from older Bedrock versions (or converted from Java) use block names
// and states the bundled version no longer has. Their hashes match no real block, so the
// client draws nothing for them and placed blocks never compare as done. UpgradeBlockState
// maps such a palette entry onto the closest real state.

var vanillaByName = sync.OnceValue(func() map[string][]map[string]any {
	states := xray.VanillaBlockStates()
	if states == nil {
		return nil
	}
	index := make(map[string][]map[string]any)
	for _, st := range states {
		index[st.Name] = append(index[st.Name], st.Properties)
	}
	return index
})

var vanillaDefaults = sync.OnceValue(func() map[string]map[string]any {
	defaults, _ := data.BlockDefaults()
	return defaults
})

var anvilByDamage = map[string]string{
	"undamaged":        "minecraft:anvil",
	"slightly_damaged": "minecraft:chipped_anvil",
	"very_damaged":     "minecraft:damaged_anvil",
	"broken":           "minecraft:damaged_anvil",
}

// Legacy integer "direction" values: doors count from east, everything else from south.
var (
	doorDirection    = [4]string{"east", "south", "west", "north"}
	legacyDirection  = [4]string{"south", "west", "north", "east"}
	facingToCardinal = map[int32]string{2: "north", 3: "south", 4: "west", 5: "east"}
)

// UpgradeBlockState returns name and states unchanged when they are a known block state of
// the bundled version, and otherwise the closest known state: renamed and flattened blocks
// get their current name, renamed properties are carried over, and properties the old
// format lacked take the block's defaults. Unknown blocks are returned unchanged.
func UpgradeBlockState(name string, states map[string]any) (string, map[string]any) {
	byName := vanillaByName()
	if byName == nil {
		return name, states
	}
	if _, _, ok := VanillaState(HashBlockState(name, states)); ok {
		return name, states
	}
	n := name
	if _, known := byName[n]; !known && javaNames[n] != "" {
		n = javaNames[n]
	}
	if n == "minecraft:anvil" {
		if to, ok := anvilByDamage[stateString(states, "damage", "undamaged")]; ok {
			n = to
		}
	}
	if _, known := byName[n]; !known {
		// Pre-flattening names (planks + wood_type, wool + color, ...): the survival item
		// resolver already knows the flattened name.
		if item, _, _, skip := ResolveSurvivalItem(n, states); !skip {
			if _, known := byName[item]; known {
				n = item
			}
		}
	}
	candidates := byName[n]
	if len(candidates) == 0 {
		return name, states
	}
	want := upgradeProperties(n, states, candidates[0])
	defaults := vanillaDefaults()[n]
	best, bestScore := candidates[0], -1
	for _, cand := range candidates {
		score := 0
		for k, v := range want {
			if cv, ok := cand[k]; ok && stateValueKey(cv) == stateValueKey(v) {
				score += 1000
			}
		}
		for k, v := range defaults {
			if _, given := want[k]; !given && stateValueKey(cand[k]) == stateValueKey(v) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = cand, score
		}
	}
	return n, maps.Clone(best)
}

// upgradeProperties renames old property keys to the ones sample (a current state of the block) uses.
func upgradeProperties(name string, states map[string]any, sample map[string]any) map[string]any {
	out := make(map[string]any, len(states))
	for k, v := range states {
		out[k] = v
	}
	if _, has := sample["minecraft:cardinal_direction"]; has {
		if v, ok := stateInt(out["direction"]); ok && v >= 0 && v <= 3 {
			table := legacyDirection
			if strings.HasSuffix(name, "_door") {
				table = doorDirection
			}
			out["minecraft:cardinal_direction"] = table[v]
			delete(out, "direction")
		}
		if _, keep := sample["facing_direction"]; !keep {
			if v, ok := stateInt(out["facing_direction"]); ok {
				if dir, ok := facingToCardinal[v]; ok {
					out["minecraft:cardinal_direction"] = dir
				}
				delete(out, "facing_direction")
			}
		}
	}
	if _, has := sample["minecraft:vertical_half"]; has {
		if _, ok := out["top_slot_bit"]; ok {
			half := "bottom"
			if stateBool(out, "top_slot_bit") {
				half = "top"
			}
			out["minecraft:vertical_half"] = half
			delete(out, "top_slot_bit")
		}
	}
	return out
}

// stateValueKey compares state values across types: bools and bytes as 0/1, numbers as integers.
func stateValueKey(v any) string {
	switch x := v.(type) {
	case nil:
		return "<nil>"
	case bool:
		if x {
			return "1"
		}
		return "0"
	case string:
		return "s:" + x
	case float64:
		return fmt.Sprint(int64(x))
	}
	if n, ok := stateInt(v); ok {
		return fmt.Sprint(n)
	}
	return fmt.Sprint(v)
}

var rust = [...]string{"exposed_", "weathered_", "oxidized_"}

// rusted reports whether got is the copper block want after some time in the open air.
func rusted(got, want string) bool {
	stage := func(name string) (int, string) {
		name = strings.TrimPrefix(name, "minecraft:")
		for i, prefix := range rust {
			if rest, ok := strings.CutPrefix(name, prefix); ok {
				return i + 1, rest
			}
		}
		if name == "copper_block" {
			name = "copper" // rusts into exposed_copper
		}
		return 0, name
	}
	gotStage, gotBase := stage(got)
	wantStage, wantBase := stage(want)
	return gotBase == wantBase && gotStage > wantStage
}

// SameWhenPlaced reports whether world block rid is the planned block apart from what a player cannot
// choose (see gameStates), its lit or powered twin, and copper that rusted since.
func SameWhenPlaced(rid uint32, name string, want map[string]any) bool {
	gotName, got, ok := VanillaState(rid)
	if !ok || gotName != name && !rusted(gotName, name) && !twins(gotName, name) {
		return false
	}
	if strings.HasSuffix(name, "_door") && stateBool(want, "upper_block_bit") {
		return stateBool(got, "upper_block_bit") // the lower half holds the rest; older files leave it out here
	}
	for k, v := range want {
		if chosen(name, k) && stateValueKey(got[k]) != stateValueKey(v) {
			return false
		}
	}
	for k := range got {
		if _, planned := want[k]; !planned && chosen(name, k) {
			return false
		}
	}
	return true
}

// twins reports whether a and b are one block in two conditions, such as a lit and an unlit lamp. A
// daylight detector is turned around by a click, so its two are not.
func twins(a, b string) bool {
	return CanonicalBlockName(a) == CanonicalBlockName(b) && CanonicalBlockName(a) != "minecraft:daylight_detector"
}
