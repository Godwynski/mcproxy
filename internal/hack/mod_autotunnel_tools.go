package hack

import (
	"fmt"
	"math"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Which hotbar slot digs or bridges.

func tunnelBridgeSlot(w *World) int {
	if w == nil {
		return -1
	}
	best, bestCount := -1, 0
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count <= 0 {
			continue
		}
		b := strings.TrimPrefix(w.ItemName(it), "minecraft:")
		if tunnelPlaceBlocks[b] && int(it.Stack.Count) > bestCount {
			best, bestCount = i, int(it.Stack.Count)
		}
	}
	return best
}

// tunnelToolFor picks the fastest usable hotbar tool for blockName while honoring pickReserve on
// pickaxes (plus minPickaxeTier so diamond/ancient debris are never broken with too-weak picks).
func tunnelToolFor(w *World, blockName string, pickReserve int) (slot int, failReason string) {
	if w == nil {
		return -1, "world unavailable"
	}
	b := strings.TrimPrefix(blockName, "minecraft:")
	if !blockBreakable(b) {
		return -1, fmt.Sprintf("%s can't be broken", b)
	}
	preferred := preferredTools(blockName)
	minTier := 0
	needPick := len(preferred) > 0 && preferred[0] == "pickaxe"
	if needPick {
		minTier = minPickaxeTier(b)
	}

	limit := min(9, len(w.Inventory))
	bestSlot := -1
	bestTicks := math.MaxInt
	sawPickaxe := false
	sawLowDurabilityPick := false
	sawInsufficientTier := false

	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		name := w.ItemName(it)
		if needPick {
			tier := toolRank(name, "pickaxe")
			if tier <= 0 {
				continue
			}
			sawPickaxe = true
			if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < pickReserve {
				sawLowDurabilityPick = true
				continue
			}
			if tier < minTier {
				sawInsufficientTier = true
				continue
			}
		} else if len(preferred) > 0 {
			matched := false
			for _, kind := range preferred {
				if toolRank(name, kind) > 0 {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		ticks, known := breakTicksFor(w, blockName, it)
		if !known {
			continue
		}
		if bestSlot < 0 || ticks < bestTicks || (ticks == bestTicks && i == w.Self.HeldSlot) {
			bestSlot = i
			bestTicks = ticks
		}
	}

	if bestSlot >= 0 {
		return bestSlot, ""
	}
	if needPick {
		switch {
		case sawInsufficientTier:
			return -1, fmt.Sprintf("need better pickaxe tier for %s", b)
		case sawLowDurabilityPick:
			return -1, fmt.Sprintf("pickaxe durability below reserve (%d)", pickReserve)
		case !sawPickaxe:
			return -1, "no pickaxe on hotbar"
		}
		return -1, fmt.Sprintf("no usable pickaxe for %s", b)
	}
	// Shovel/axe/hoe/shears preferred: never sacrifice pickaxe durability on non-pick blocks
	// if an empty or non-durability hotbar slot is available.
	cur := w.Self.HeldSlot
	if cur < 0 || cur >= 9 {
		cur = 0
	}
	nonToolSlot := func(it protocol.ItemInstance) bool {
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return true
		}
		name := w.ItemName(it)
		if _, _, hasDur := itemDurabilityLeft(w, it); hasDur {
			return false
		}
		for _, k := range []string{"pickaxe", "shovel", "axe", "hoe", "sword", "shears"} {
			if toolRank(name, k) > 0 {
				return false
			}
		}
		return true
	}
	if nonToolSlot(w.Inventory[cur]) {
		return cur, ""
	}
	for s := 0; s < 9; s++ {
		if w.Inventory[s].Stack.NetworkID == 0 || w.Inventory[s].Stack.Count == 0 {
			return s, ""
		}
	}
	for s := 0; s < 9; s++ {
		if nonToolSlot(w.Inventory[s]) {
			return s, ""
		}
	}
	return cur, ""
}
