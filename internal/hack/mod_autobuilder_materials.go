package hack

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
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
	if name == "" || isProtectedHotbarItem(name) && name != block.ItemName { // carrots and berries are planted too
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

func (m *AutoBuilder) computeMaterialSummaries(w *World) []mcstructure.MaterialSummary {
	if m.blueprint == nil {
		return nil
	}
	need := map[string]int{}
	targets := map[string]mcstructure.PlacedBlock{}
	for _, b := range m.blueprint.Blocks {
		if !m.scoped(b) || m.skipCells[b.Pos] {
			continue
		}
		cs, _, _ := m.classifyWorldCell(w, b)
		if cs == cellDone {
			continue
		}
		if b.ItemName == "" {
			continue
		}
		fills := m.fillsItself(w, b.Pos)
		if fills && !b.Waterlogged {
			continue
		}
		if water := m.now(w, b); water.ItemName != b.ItemName && !fills {
			need[water.ItemName]++
			targets[water.ItemName] = water
		}
		if top := mcstructure.Topping(b.Name); top != "" {
			need[top]++
			targets[top] = mcstructure.PlacedBlock{Name: top, ItemName: top}
		}
		if left := m.itemsLeft(w, b); left > 0 {
			need[b.ItemName] += left
			targets[b.ItemName] = b
		}
	}
	invCounts := map[string]int{}
	if n := need[builderWaterBucket]; n > 0 {
		need[builderWaterBucket], invCounts[builderWaterBucket] = m.waterBuckets(w, n)
	}
	names := make([]string, 0, len(need))
	for name := range need {
		names = append(names, name)
	}
	sort.Strings(names)
	if w != nil {
		for _, it := range w.Inventory {
			if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
				continue
			}
			name := w.ItemName(it)
			if target, ok := targets[name]; ok && builderStackMatches(w, it, target) {
				invCounts[name] += int(it.Stack.Count)
				continue
			}
			for _, candidate := range names {
				if builderStackMatches(w, it, targets[candidate]) {
					invCounts[candidate] += int(it.Stack.Count)
					break
				}
			}
		}
	}
	out := make([]mcstructure.MaterialSummary, 0, len(need))
	for itemName, n := range need {
		have := invCounts[itemName]
		miss := max(0, n-have)
		out = append(out, mcstructure.MaterialSummary{
			ItemName:  itemName,
			Needed:    n,
			Have:      have,
			Missing:   miss,
			StackSize: mcstructure.StackSizeOr64(itemName),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Missing != out[j].Missing {
			return out[i].Missing > out[j].Missing
		}
		if out[i].Needed != out[j].Needed {
			return out[i].Needed > out[j].Needed
		}
		return out[i].ItemName < out[j].ItemName
	})
	return out
}

func (m *AutoBuilder) chestHintFor(w *World, itemName string) string {
	if m.mgr == nil || w == nil {
		return ""
	}
	mod, ok := m.mgr.byID["chestindex"]
	if !ok {
		return ""
	}
	ci, ok := mod.(*ChestIndex)
	if !ok {
		return ""
	}
	short := strings.TrimPrefix(itemName, "minecraft:")
	dim := w.Self.Dimension
	matches := ci.Search(short, &dim)
	if len(matches) == 0 {
		return ""
	}
	best := matches[0]
	bestDist := math.MaxFloat64
	for _, cm := range matches {
		dx := float64(cm.X) + 0.5 - float64(w.Self.Pos.X())
		dy := float64(cm.Y) + 0.5 - float64(w.Self.Pos.Y())
		dz := float64(cm.Z) + 0.5 - float64(w.Self.Pos.Z())
		d := dx*dx + dy*dy + dz*dz
		if d < bestDist {
			bestDist = d
			best = cm
		}
	}
	return fmt.Sprintf(" [chest at %d %d %d x%d]", best.X, best.Y, best.Z, best.Count)
}
