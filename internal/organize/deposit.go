package organize

import (
	"maps"
	"slices"
	"strings"
)

// Keep is what stays with the player.
type Keep struct {
	Slots map[int]bool   // inventory slots never taken from
	Items map[string]int // item name ("minecraft:torch") to the number the player keeps
}

// wants says whether a rule list ("minecraft:torch" or "@ores") names the item.
func wants(want []string, name string) bool {
	return slices.ContainsFunc(want, func(w string) bool {
		if id, ok := strings.CutPrefix(w, "@"); ok {
			return CategoryOf(name) == id
		}
		return fullName(w) == fullName(name)
	})
}

func fullName(name string) string {
	if strings.Contains(name, ":") {
		return name
	}
	return "minecraft:" + name
}

// pour moves up to n items of one slot into dst, part stacks first and then empty slots.
func pour(boxes map[string][]Item, from Ref, dst string, n int) []Move {
	var moves []Move
	for _, wantEmpty := range []bool{false, true} {
		for i, it := range boxes[dst] {
			src := boxes[from.Container][from.Slot]
			if n <= 0 || src.empty() {
				return moves
			}
			if it.Fixed || it.empty() != wantEmpty || (!wantEmpty && it.Key != src.Key) {
				continue
			}
			room := src.max()
			if !wantEmpty {
				room -= it.Count
			}
			m := Move{From: from, To: Ref{dst, i}, Count: min(n, room, src.Count)}
			if m.Count > 0 && step(boxes, m) == nil {
				moves = append(moves, m)
				n -= m.Count
			}
		}
	}
	return moves
}

func send(inv, into []Item, keep Keep, ok func(Item) bool) []Move {
	boxes := map[string][]Item{"inv": slices.Clone(inv), "box": slices.Clone(into)}
	spare := map[string]int{}
	for _, it := range inv {
		if !it.empty() {
			spare[it.Name] += it.Count
		}
	}
	for name, n := range keep.Items {
		spare[fullName(name)] -= n
	}
	var moves []Move
	for i, it := range inv {
		if it.empty() || it.Fixed || keep.Slots[i] || spare[it.Name] <= 0 || !ok(it) {
			continue
		}
		done := pour(boxes, Ref{"inv", i}, "box", min(it.Count, spare[it.Name]))
		for _, m := range done {
			spare[it.Name] -= m.Count
		}
		moves = append(moves, done...)
	}
	return moves
}

func holds(slots []Item, name string) bool {
	return slices.ContainsFunc(slots, func(it Item) bool { return !it.empty() && it.Name == name })
}

// Matching puts into the container only items it already holds. Move containers are "inv" and "box".
// It does not know the container's kind: when into is a shulker box the caller must keep shulker
// boxes out of it.
func Matching(inv, into []Item, keep Keep) []Move {
	return send(inv, into, keep, func(it Item) bool { return holds(into, it.Name) })
}

// Deposit puts what the rule wants: "only" its list, "auto" its list or else what is already there,
// "overflow" everything, "take" and "ignore" nothing.
func Deposit(inv, into []Item, rule Rule, keep Keep) []Move {
	switch rule.Mode {
	case "take", "ignore":
		return nil
	case "overflow":
		return send(inv, into, keep, func(Item) bool { return true })
	case "only":
		return send(inv, into, keep, func(it Item) bool { return wants(rule.Want, it.Name) })
	}
	if len(rule.Want) > 0 {
		return send(inv, into, keep, func(it Item) bool { return wants(rule.Want, it.Name) })
	}
	return Matching(inv, into, keep)
}

// Restock takes from the container until the player has the wanted number of each item.
func Restock(inv, from []Item, want map[string]int) []Move {
	boxes := map[string][]Item{"inv": slices.Clone(inv), "box": slices.Clone(from)}
	var moves []Move
	for _, name := range slices.Sorted(maps.Keys(want)) {
		need := want[name]
		var src []int
		for _, it := range inv {
			if !it.empty() && it.Name == fullName(name) {
				need -= it.Count
			}
		}
		for i, it := range from {
			if !it.empty() && !it.Fixed && it.Name == fullName(name) {
				src = append(src, i)
			}
		}
		slices.SortStableFunc(src, func(a, b int) int { return from[a].Count - from[b].Count })
		for _, i := range src {
			if need <= 0 {
				break
			}
			done := pour(boxes, Ref{"box", i}, "inv", min(need, boxes["box"][i].Count))
			for _, m := range done {
				need -= m.Count
			}
			moves = append(moves, done...)
		}
	}
	return moves
}
