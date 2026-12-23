package hack

import (
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Which blocks the bore builds with, and where it can place them.

// boreCanPlaceInto reports blocks that Bedrock replaces directly when clicked with a solid block.
func boreCanPlaceInto(name string) bool {
	if isAirBlock(name) {
		return true
	}
	cls := miner.Classify(name)
	if cls == miner.Air || cls == miner.Lava || cls == miner.Water {
		return true
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "fire", "soul_fire", "snow_layer", "lava", "flowing_lava", "water", "flowing_water", "bubble_column",
		"short_grass", "tallgrass", "tall_grass", "fern", "large_fern", "deadbush", "dead_bush",
		"vine", "glow_lichen", "seagrass", "tall_seagrass", "crimson_roots", "warped_roots", "nether_sprouts":
		return true
	}
	return false
}

// boreNeedsBreakBeforePlace reports passable blocks (e.g. twisting_vines, warped_fungus, torches)
// that Bedrock does NOT overwrite on placement and must be broken first.
func boreNeedsBreakBeforePlace(name string) bool {
	return miner.Classify(name) == miner.Passable && !boreCanPlaceInto(name)
}

// boreCanSupportPlace reports whether a block can remain as an enclosed shell block or serve as a
// solid adjacent face to place against.
func boreCanSupportPlace(name string) bool {
	return !boreCanPlaceInto(name) && !boreNeedsBreakBeforePlace(name) && miner.Classify(name) != miner.Passable
}

func boreIsReplaceable(name string) bool {
	return boreCanPlaceInto(name)
}

func boreIsFluidOrFire(name string) bool {
	if isLava(name) || miner.Classify(name) == miner.Water {
		return true
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "fire", "soul_fire":
		return true
	}
	return false
}

// boreSupportFor prefers an adjacent solid (or virtually solid in-batch) neighbor via
// placerNeighborFaces, falling back to AirPlace only when airPlace is true.
func boreSupportFor(w *World, pos protocol.BlockPos, airPlace bool, virtualSolid map[protocol.BlockPos]bool) (protocol.BlockPos, int32, mgl32.Vec3, bool, bool) {
	for _, nb := range placerNeighborFaces {
		s := protocol.BlockPos{pos[0] + nb.dx, pos[1] + nb.dy, pos[2] + nb.dz}
		if name, ok := w.Block(s[0], s[1], s[2]); ok && boreCanSupportPlace(name) {
			return s, nb.face, nb.clicked, false, true
		}
		if virtualSolid[s] {
			return s, nb.face, nb.clicked, true, true
		}
	}
	if airPlace {
		return pos, 1, mgl32.Vec3{0.5, 0.5, 0.5}, false, true
	}
	return protocol.BlockPos{}, 0, mgl32.Vec3{}, false, false
}

func boreEquipSlot(ctx Ctx, w *World, slot int) {
	if ctx != nil {
		equipHotbarSlot(ctx, w, slot)
		return
	}
	if w != nil && slot >= 0 && slot < 9 && slot < len(w.Inventory) {
		w.Self.HeldSlot = slot
	}
}

func boreClickPoint(support protocol.BlockPos, clicked mgl32.Vec3) mgl32.Vec3 {
	return mgl32.Vec3{
		float32(support[0]) + clicked[0],
		float32(support[1]) + clicked[1],
		float32(support[2]) + clicked[2],
	}
}

func borePlaceableName(w *World, it protocol.ItemInstance) string {
	if w == nil || it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
		return ""
	}
	name := w.ItemName(it)
	if name == "" {
		return ""
	}
	short := strings.TrimPrefix(name, "minecraft:")
	if boreCanPlaceInto(name) || boreNeedsBreakBeforePlace(name) || boreIsNonFullBlockName(short) {
		return ""
	}
	if it.Stack.BlockRuntimeID != 0 || tunnelPlaceBlocks[short] {
		return name
	}
	if blockBreakable(short) && miner.Classify(name) == miner.Solid {
		return name
	}
	return ""
}

func boreIsNonFullBlockName(short string) bool {
	for _, suf := range []string{"_slab", "_stairs", "_fence", "_wall", "_door", "_trapdoor", "_button", "_pressure_plate", "_carpet", "_torch"} {
		if strings.HasSuffix(short, suf) {
			return true
		}
	}
	return false
}

func boreFillerSlot(w *World, uses *builderUses, cfg boreConfig, lockedBlock *string) int {
	if w == nil {
		return -1
	}
	cfg = cfg.normalized()
	limit := min(9, len(w.Inventory))

	bestMatch := func(match func(slot int, it protocol.ItemInstance) bool) int {
		if h := w.Self.HeldSlot; h >= 0 && h < limit {
			if it := uses.held(w, h); it.Stack.Count > 0 && match(h, it) {
				return h
			}
		}
		best, bestCount := -1, 0
		for i := 0; i < limit; i++ {
			it := uses.held(w, i)
			if it.Stack.Count == 0 || !match(i, it) {
				continue
			}
			c := int(it.Stack.Count)
			if best < 0 || c > bestCount {
				best, bestCount = i, c
			}
		}
		return best
	}

	if cfg.CustomBlock != "" {
		want := cfg.CustomBlock
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return strings.ToLower(w.ItemName(it)) == want
		})
	}

	switch cfg.BlockSource {
	case "held":
		if h := w.Self.HeldSlot; h >= 0 && h < limit {
			it := uses.held(w, h)
			if name := borePlaceableName(w, it); name != "" {
				if lockedBlock != nil {
					*lockedBlock = name
				}
				return h
			}
		}
		if lockedBlock != nil && *lockedBlock != "" {
			want := *lockedBlock
			return bestMatch(func(_ int, it protocol.ItemInstance) bool {
				return w.ItemName(it) == want
			})
		}
		return -1
	case "netherrack", "blackstone", "basalt", "cobblestone":
		want := "minecraft:" + cfg.BlockSource
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return w.ItemName(it) == want
		})
	default: // "auto"
		if s := bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return strings.TrimPrefix(w.ItemName(it), "minecraft:") == "netherrack"
		}); s >= 0 {
			return s
		}
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")]
		})
	}
}

func boreMainFillerSlot(w *World, cfg boreConfig, lockedBlock string) int {
	if w == nil {
		return -1
	}
	cfg = cfg.normalized()
	limit := min(36, len(w.Inventory))

	bestMatch := func(match func(it protocol.ItemInstance) bool) int {
		best, bestCount := -1, 0
		for i := 9; i < limit; i++ {
			it := w.Inventory[i]
			if it.Stack.Count == 0 || !match(it) {
				continue
			}
			if int(it.Stack.Count) > bestCount {
				best, bestCount = i, int(it.Stack.Count)
			}
		}
		return best
	}

	if cfg.CustomBlock != "" {
		want := cfg.CustomBlock
		return bestMatch(func(it protocol.ItemInstance) bool {
			return strings.ToLower(w.ItemName(it)) == want
		})
	}

	switch cfg.BlockSource {
	case "held":
		if lockedBlock == "" {
			return -1
		}
		return bestMatch(func(it protocol.ItemInstance) bool {
			return w.ItemName(it) == lockedBlock
		})
	case "netherrack", "blackstone", "basalt", "cobblestone":
		want := "minecraft:" + cfg.BlockSource
		return bestMatch(func(it protocol.ItemInstance) bool {
			return w.ItemName(it) == want
		})
	default:
		if s := bestMatch(func(it protocol.ItemInstance) bool {
			return strings.TrimPrefix(w.ItemName(it), "minecraft:") == "netherrack"
		}); s >= 0 {
			return s
		}
		return bestMatch(func(it protocol.ItemInstance) bool {
			return tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")]
		})
	}
}

func boreTopFillerSlots(w *World, uses *builderUses, cfg boreConfig, lockedBlock string, maxSlots int) []int {
	if w == nil || maxSlots <= 0 {
		return nil
	}
	cfg = cfg.normalized()
	matches := func(it protocol.ItemInstance, tier int) bool {
		if it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
			return false
		}
		name := w.ItemName(it)
		short := strings.TrimPrefix(name, "minecraft:")
		if cfg.CustomBlock != "" {
			return tier == 0 && strings.ToLower(name) == cfg.CustomBlock
		}
		switch cfg.BlockSource {
		case "held":
			want := lockedBlock
			if want == "" && w.Self.HeldSlot >= 0 && w.Self.HeldSlot < min(9, len(w.Inventory)) {
				want = borePlaceableName(w, w.Inventory[w.Self.HeldSlot])
			}
			return tier == 0 && want != "" && name == want
		case "netherrack", "blackstone", "basalt", "cobblestone":
			return tier == 0 && name == "minecraft:"+cfg.BlockSource
		default:
			if tier == 0 {
				return short == "netherrack"
			}
			return tunnelPlaceBlocks[short] && short != "netherrack"
		}
	}

	var out []int
	used := make(map[int]bool)
	for tier := 0; tier < 2 && len(out) < maxSlots; tier++ {
		// Hotbar first, then main inventory.
		for _, loHi := range [2][2]int{{0, min(9, len(w.Inventory))}, {9, min(36, len(w.Inventory))}} {
			for len(out) < maxSlots {
				best, bestCount := -1, 0
				for i := loHi[0]; i < loHi[1]; i++ {
					if used[i] {
						continue
					}
					it := w.Inventory[i]
					if i < 9 && uses != nil {
						if h := uses.held(w, i); h.Stack.Count > 0 {
							it = h
						}
					}
					if matches(it, tier) && int(it.Stack.Count) > bestCount {
						best, bestCount = i, int(it.Stack.Count)
					}
				}
				if best < 0 {
					break
				}
				used[best] = true
				out = append(out, best)
			}
		}
	}
	return out
}
