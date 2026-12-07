package hack

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func applyBuilderSubstitutions(bp *mcstructure.Blueprint, mapping map[string]string) error {
	if len(mapping) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(mapping))
	ids := make(map[string]uint32, len(mapping))
	for _, from := range names {
		to := mapping[from]
		rid := mcstructure.HashBlockState(to, nil)
		name, _, known := mcstructure.VanillaState(rid)
		item, _, double, skip := mcstructure.ResolveSurvivalItem(to, nil)
		if !strings.HasPrefix(from, "minecraft:") || !known || name != to ||
			item != to || double || skip || mcstructure.IsNonSolidBlock(to) || !mcstructure.SupportCanBeRemoved(mcstructure.PlacedBlock{Name: to}) {
			return fmt.Errorf("substitution %s to %s must use a placeable full block with no directional state", from, to)
		}
		ids[to] = rid
	}
	used := make(map[string]bool, len(mapping))
	for i := range bp.Blocks {
		cell := &bp.Blocks[i]
		to, ok := mapping[cell.Name]
		if !ok {
			continue
		}
		if len(cell.States) != 0 || cell.DoublePlace || cell.NonSolid || !mcstructure.SupportCanBeRemoved(*cell) {
			return fmt.Errorf("substitution for %s would discard structural block states", cell.Name)
		}
		used[cell.Name] = true
		cell.Name, cell.ItemName, cell.AltItems = to, to, nil
		rid := ids[to]
		cell.ExactHash, cell.DefaultHash = rid, rid
		bp.PaletteHashToName[rid] = to
	}
	for _, from := range names {
		if !used[from] {
			return fmt.Errorf("there is no %s in this structure to substitute", from)
		}
	}
	return nil
}

func builderStackMatches(w *World, stack protocol.ItemInstance, block mcstructure.PlacedBlock) bool {
	name := w.ItemName(stack)
	if name == "" || (isProtectedHotbarItem(name) && name != "minecraft:water_bucket") {
		return false
	}
	// A legacy item ID can encode different plants, types of wood, or slab variants.
	if stack.Stack.BlockRuntimeID != 0 {
		if actual, states, known := mcstructure.VanillaState(uint32(stack.Stack.BlockRuntimeID)); known {
			item, aliases, _, skip := mcstructure.ResolveSurvivalItem(actual, states)
			if !skip && !strings.HasSuffix(block.Name, "_door") &&
				(item == name || matchesBlueprintItem(name, mcstructure.PlacedBlock{ItemName: item, AltItems: aliases})) {
				return item == block.ItemName || mcstructure.CanonicalBlockName(item) == mcstructure.CanonicalBlockName(block.ItemName)
			}
		}
	}
	switch name {
	case "minecraft:planks", "minecraft:log", "minecraft:log2", "minecraft:leaves", "minecraft:leaves2",
		"minecraft:wool", "minecraft:wooden_slab", "minecraft:stone_block_slab", "minecraft:stone_block_slab2",
		"minecraft:stone_block_slab3", "minecraft:stone_block_slab4", "minecraft:sand", "minecraft:dirt",
		"minecraft:fence", "minecraft:cobblestone_wall":
		return stack.Stack.MetadataValue == 0 && defaultBuilderItem(name) == block.ItemName
	}
	// Explicit flattening aliases do not represent a different material or variant.
	return matchesBlueprintItem(name, block)
}

func defaultBuilderItem(name string) string {
	item, _, _, _ := mcstructure.ResolveSurvivalItem(name, nil)
	return item
}
