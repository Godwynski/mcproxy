package organize

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
)

// SortBy is the order inside one container.
type SortBy string

// The sort orders.
const (
	ByCategory SortBy = "category"
	ByName     SortBy = "name"
	ByCount    SortBy = "count"
)

func (it Item) empty() bool { return it.Count <= 0 }

func (it Item) max() int { return max(it.Max, 1) }

// same says two slots hold interchangeable things.
func same(a, b Item) bool { return a.Key == b.Key && maps.Equal(a.Inside, b.Inside) }

func equal(a, b Item) bool {
	if a.empty() || b.empty() {
		return a.empty() == b.empty()
	}
	return a.Count == b.Count && same(a, b)
}

func stacksFor(count, size int) int { return (count + size - 1) / size }

// step runs one move on the containers, refusing what the game would.
func step(boxes map[string][]Item, m Move) error {
	slot := func(r Ref) *Item {
		if s := boxes[r.Container]; r.Slot >= 0 && r.Slot < len(s) {
			return &s[r.Slot]
		}
		return nil
	}
	from, to := slot(m.From), slot(m.To)
	switch {
	case from == nil || to == nil || from == to:
		return errors.New("no such slot")
	case from.Fixed || to.Fixed:
		return errors.New("slot must stay")
	case from.empty():
		return errors.New("nothing to move")
	case m.Swap:
		if to.empty() {
			return errors.New("swap with an empty slot")
		}
		*from, *to = *to, *from
		return nil
	case m.Count < 1 || m.Count > from.Count:
		return errors.New("bad count")
	case !to.empty() && to.Key != from.Key:
		return errors.New("different item in the way")
	}
	have := 0
	if !to.empty() {
		have = to.Count
	}
	if have+m.Count > from.max() {
		return errors.New("stack too big")
	}
	*to = *from
	to.Count = have + m.Count
	from.Count -= m.Count
	if from.Count == 0 {
		*from = Item{}
	}
	return nil
}

// Apply runs moves on a copy of slots and refuses impossible ones.
func Apply(slots []Item, moves []Move) ([]Item, error) {
	boxes := map[string][]Item{"": slices.Clone(slots)}
	for i, m := range moves {
		if err := step(boxes, m); err != nil {
			return nil, fmt.Errorf("move %d: %w", i, err)
		}
	}
	return boxes[""], nil
}

// compact returns the moves that merge part stacks inside one container and applies them to slots.
func compact(slots []Item, container string) []Move {
	partial := map[string][]int{}
	var keys []string
	for i, it := range slots {
		if !it.empty() && !it.Fixed && it.Count < it.max() {
			if partial[it.Key] == nil {
				keys = append(keys, it.Key)
			}
			partial[it.Key] = append(partial[it.Key], i)
		}
	}
	var moves []Move
	boxes := map[string][]Item{container: slots}
	for _, k := range keys {
		idx := partial[k]
		sort.SliceStable(idx, func(a, b int) bool { return slots[idx[a]].Count > slots[idx[b]].Count })
		for hi, lo := 0, len(idx)-1; hi < lo; {
			n := min(slots[idx[hi]].max()-slots[idx[hi]].Count, slots[idx[lo]].Count)
			m := Move{From: Ref{container, idx[lo]}, To: Ref{container, idx[hi]}, Count: n}
			if step(boxes, m) != nil {
				break
			}
			moves = append(moves, m)
			if slots[idx[lo]].empty() {
				lo--
			}
			if slots[idx[hi]].Count >= slots[idx[hi]].max() {
				hi++
			}
		}
	}
	return moves
}

// Sort merges part stacks and orders the slots. Ref.Container is "" in the moves.
func Sort(slots []Item, by SortBy) []Move {
	cur := slices.Clone(slots)
	moves := compact(cur, "")

	var at []int
	var target []Item
	total := map[string]int{}
	for i, it := range cur {
		if it.Fixed {
			continue
		}
		at = append(at, i)
		if !it.empty() {
			target = append(target, it)
			total[it.Key] += it.Count
		}
	}
	slices.SortStableFunc(target, func(a, b Item) int {
		var first int
		switch by {
		case ByName:
		case ByCount:
			first = cmp.Compare(total[b.Key], total[a.Key])
		default:
			first = cmp.Compare(categoryIndex(CategoryOf(a.Name)), categoryIndex(CategoryOf(b.Name)))
		}
		return cmp.Or(first, cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key, b.Key), cmp.Compare(b.Count, a.Count),
			cmp.Compare(fmt.Sprint(a.Inside), fmt.Sprint(b.Inside)))
	})
	for len(target) < len(at) {
		target = append(target, Item{})
	}

	boxes := map[string][]Item{"": cur}
	do := func(from, to, count int, swap bool) {
		m := Move{From: Ref{Slot: from}, To: Ref{Slot: to}, Count: count, Swap: swap}
		if step(boxes, m) == nil {
			moves = append(moves, m)
		}
	}
	for n, i := range at {
		want := target[n]
		if equal(cur[i], want) {
			continue
		}
		// The slot holding what belongs here; best when what is here belongs there.
		j := -1
		for o := n + 1; o < len(at); o++ {
			p := at[o]
			if !equal(cur[p], want) || equal(cur[p], target[o]) {
				continue
			}
			if j < 0 || equal(cur[i], target[o]) {
				j = p
			}
			if equal(cur[i], target[o]) {
				break
			}
		}
		if j < 0 {
			continue
		}
		switch {
		case cur[i].empty():
			do(j, i, cur[j].Count, false)
		case same(cur[i], want) && cur[i].Count < want.Count: // same item: move the difference
			do(j, i, want.Count-cur[i].Count, false)
		case same(cur[i], want):
			do(i, j, cur[i].Count-want.Count, false)
		default:
			do(j, i, cur[j].Count, true)
		}
	}
	return moves
}
