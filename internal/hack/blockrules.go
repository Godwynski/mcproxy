package hack

import (
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/helix-bedrock/helix-data/data"
)

// blockRule is how the Bedrock server itself times the breaking of one block type.
type blockRule struct {
	hardness  float64  // negative: nobody can break it
	tools     []string // tool kinds that dig it faster, best first
	minTier   int      // toolMaterialRank the tool needs to count as the right one
	needsTool bool     // slower, and drops nothing, without the right tool
}

// blockRules holds every vanilla block, keyed without "minecraft:". It is read-only.
var blockRules = sync.OnceValue(func() map[string]blockRule {
	blocks, err := data.AllBlockProperties()
	if err != nil {
		slog.Error("bundled block hardness unreadable: no block can be timed", "err", err)
		return nil
	}
	mining, err := data.MiningData()
	if err != nil {
		slog.Error("bundled mining rules unreadable: no block can be timed", "err", err)
		return nil
	}
	tierRank := []int{toolMaterialRank["stone"], toolMaterialRank["iron"], toolMaterialRank["diamond"], toolMaterialRank["netherite"]}
	out := make(map[string]blockRule, len(blocks))
	for name, p := range blocks {
		m := mining.Blocks[name]
		r := blockRule{hardness: float64(p.DestroyTime.At(0)), needsTool: m.NeedsTool, minTier: toolMaterialRank["wooden"]}
		if slices.Contains(m.Tags, mining.Shears.Tag) || slices.Contains(mining.Shears.Plus15, name) || slices.Contains(mining.Shears.Plus5, name) {
			r.tools = append(r.tools, "shears")
		}
		for _, kind := range []string{"pickaxe", "axe", "shovel", "hoe"} {
			if slices.Contains(m.Tags, "minecraft:is_"+kind+"_item_destructible") {
				r.tools = append(r.tools, kind)
			}
		}
		for i, tag := range mining.TierTags {
			if i < len(tierRank) && slices.Contains(m.Tags, tag) {
				r.minTier = tierRank[i]
			}
		}
		out[strings.TrimPrefix(name, "minecraft:")] = r
	}
	return out
})

func blockRuleFor(blockName string) (blockRule, bool) {
	r, ok := blockRules()[strings.TrimPrefix(blockName, "minecraft:")]
	return r, ok
}

// blockBreakable reports whether a player can break blockName at all; unknown names count as no.
func blockBreakable(blockName string) bool {
	r, ok := blockRuleFor(blockName)
	return ok && r.hardness >= 0
}

// preferredTools returns the tool kinds that dig blockName faster, best first.
func preferredTools(blockName string) []string {
	r, _ := blockRuleFor(blockName)
	return r.tools
}

// minPickaxeTier is the toolMaterialRank a pickaxe needs before blockName drops anything.
func minPickaxeTier(blockName string) int {
	if r, ok := blockRuleFor(blockName); ok {
		return r.minTier
	}
	return toolMaterialRank["wooden"]
}
