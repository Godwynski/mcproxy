package organize

import (
	"fmt"
	"slices"
	"strings"
)

// Haul is one visit to one container. From is set when Take has moves, To when Put has moves; when
// both are set they are the same container. Run Put first, then Take, each in order. In moves the
// Container is "inv" (slot = inventory slot) or "box" (slot of that container). Put may hold "box"
// to "box" merges and swaps that trade a carried stack for a wrong one.
type Haul struct {
	From, To  string
	Take, Put []Move
	Done      bool
	GaveUp    bool   // Done, but not sorted: Note says why
	Note      string // plain words
}

// haulState is what NextHaul remembers between visits.
type haulState struct {
	trips, limit int
	delivering   bool
	dropped      map[string]bool // keys given up on: never taken or delivered again
}

func plainName(name string) string {
	s := strings.ReplaceAll(strings.TrimPrefix(name, "minecraft:"), "_", " ")
	if s == "" {
		return "Item"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// room is the store as NextHaul sees it on this call.
type room struct {
	id              string
	mode            string
	shulker         bool // takes no shulker boxes
	pos             [3]int32
	slots           []Item // merged copy
	merges          []Move
	excess, deficit map[string]int
}

// spare is how many slots stay free once everything the plan wants here has arrived.
func (r *room) spare(info map[string]Item) int {
	free := 0
	for _, it := range r.slots {
		if it.empty() && !it.Fixed {
			free++
		}
	}
	held := countByKey(r.slots)
	for k, n := range r.deficit {
		free -= stacksFor(held[k]+n, info[k].max()) - stacksFor(held[k], info[k].max())
	}
	return free
}

func hasRoom(slots []Item, key string) bool {
	return slices.ContainsFunc(slots, func(it Item) bool {
		return !it.Fixed && (it.empty() || it.Key == key && it.Count < it.max())
	})
}

// NextHaul returns the next visit. free lists the inventory slots the haul may use: pass the same
// list every time (slots that were empty when the run began); what is in them is the cargo.
func NextHaul(cs []Container, plan Plan, inv []Item, free []int, at [3]int32) Haul {
	st := plan.state
	if st == nil {
		return Haul{Done: true, GaveUp: true, Note: "There is no plan."}
	}
	if st.trips++; st.trips > st.limit {
		return Haul{Done: true, GaveUp: true, Note: "Stopped: the chests keep changing, so sorting did not finish."}
	}

	// The cargo, as a small container that only has the allowed slots usable.
	bag := slices.Clone(inv)
	for i := range bag {
		bag[i].Fixed = bag[i].Fixed || !slices.Contains(free, i)
	}
	info := map[string]Item{}
	var rooms []*room
	wanted := map[string]int{} // key to how many are still missing somewhere
	for _, c := range cs {
		target, ok := plan.target[c.ID]
		if !ok {
			continue
		}
		r := &room{id: c.ID, mode: c.Rule.Mode, shulker: c.Kind == "shulker", pos: c.Pos, slots: slices.Clone(c.Slots), excess: map[string]int{}, deficit: map[string]int{}}
		for _, it := range c.Slots {
			if !it.empty() {
				info[it.Key] = it
			}
		}
		held := countByKey(c.Slots)
		for k, n := range held {
			if n > target[k] {
				r.excess[k] = n - target[k]
			}
		}
		for k, n := range target {
			if n > held[k] {
				r.deficit[k] = n - held[k]
				wanted[k] += n - held[k]
			}
		}
		r.merges = compact(r.slots, "box")
		rooms = append(rooms, r)
	}
	slices.SortStableFunc(rooms, func(a, b *room) int {
		x, y := distance(a.pos, at), distance(b.pos, at)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return strings.Compare(a.id, b.id)
	})

	var cargo []int // bag slots that carry something not given up on
	carried := map[string]int{}
	for i, it := range bag {
		if !it.empty() && !it.Fixed && !st.dropped[it.Key] {
			cargo = append(cargo, i)
			carried[it.Key] += it.Count
			info[it.Key] = it
		}
	}
	// takeable is what is worth picking up here: too much here and missing somewhere.
	takeable := func(r *room, left map[string]int) []int {
		var idx []int
		for i, it := range r.slots {
			if !it.empty() && !it.Fixed && !st.dropped[it.Key] && r.excess[it.Key] > 0 && left[it.Key] > 0 && hasRoom(bag, it.Key) {
				idx = append(idx, i)
			}
		}
		slices.SortStableFunc(idx, func(a, b int) int { return r.slots[a].Count - r.slots[b].Count })
		return idx
	}
	left := map[string]int{}
	for k, n := range wanted {
		left[k] = n - carried[k]
	}
	var source *room
	for _, r := range rooms {
		if len(takeable(r, left)) > 0 {
			source = r
			break
		}
	}
	// swapSlot finds a wrong stack in r that can trade places with a stack of n cargo items of key.
	swapSlot := func(r *room, key string) int {
		best := -1
		for i, it := range r.slots {
			if it.empty() || it.Fixed || it.Key == key || it.Count > r.excess[it.Key] {
				continue
			}
			if best < 0 || (wanted[it.Key] > 0 && wanted[r.slots[best].Key] == 0) {
				best = i
			}
		}
		return best
	}
	fits := func(r *room, i int) bool {
		it := bag[i]
		return r.deficit[it.Key] > 0 && (hasRoom(r.slots, it.Key) || (it.Count <= r.deficit[it.Key] && swapSlot(r, it.Key) >= 0))
	}
	var dest *room
	for _, r := range rooms {
		if slices.ContainsFunc(cargo, func(i int) bool { return fits(r, i) }) {
			dest = r
			break
		}
	}

	if source == nil {
		st.delivering = true
	}
	if dest == nil && source != nil {
		st.delivering = false
	}
	boxes := func(r *room) map[string][]Item { return map[string][]Item{"inv": bag, "box": r.slots} }
	take := func(r *room) []Move {
		var moves []Move
		b := boxes(r)
		for _, i := range takeable(r, left) {
			k := r.slots[i].Key
			done := pour(b, Ref{"box", i}, "inv", min(r.slots[i].Count, r.excess[k], left[k]))
			for _, m := range done {
				r.excess[k] -= m.Count
				left[k] -= m.Count
			}
			moves = append(moves, done...)
		}
		return moves
	}

	if st.delivering && dest != nil {
		b := boxes(dest)
		put := slices.Clone(dest.merges)
		for _, i := range cargo {
			k := bag[i].Key
			if n := min(bag[i].Count, dest.deficit[k]); n > 0 {
				for _, m := range pour(b, Ref{"inv", i}, "box", n) {
					dest.deficit[k] -= m.Count
					put = append(put, m)
				}
			}
			// Full: trade this stack for a wrong one and carry that one off.
			if it := bag[i]; !it.empty() && it.Count <= dest.deficit[it.Key] && !hasRoom(dest.slots, it.Key) {
				if j := swapSlot(dest, it.Key); j >= 0 {
					m := Move{From: Ref{"inv", i}, To: Ref{"box", j}, Count: it.Count, Swap: true}
					out := dest.slots[j]
					if step(b, m) == nil {
						put = append(put, m)
						dest.deficit[it.Key] -= it.Count
						dest.excess[out.Key] -= out.Count
						left[out.Key] -= out.Count
						info[out.Key] = out
					}
				}
			}
		}
		h := Haul{To: dest.id, Put: put, Take: take(dest)}
		if len(h.Take) > 0 {
			h.From = dest.id
		}
		return h
	}
	if source != nil {
		b := take(source)
		if len(b) > 0 {
			return Haul{From: source.id, Take: append(slices.Clone(source.merges), b...)}
		}
	}

	if len(cargo) == 0 {
		return Haul{Done: true}
	}
	// Cargo with no place in the plan, or whose place is blocked: park it and give up on it.
	i := cargo[0]
	k := bag[i].Key
	st.dropped[k] = true
	note := fmt.Sprintf("%s: no room where it belongs.", plainName(info[k].Name))
	var park *room
	rank := func(r *room) int {
		switch r.mode {
		case "overflow":
			return 0
		case "take":
			return 1
		}
		return 2
	}
	for _, r := range rooms {
		if !(r.shulker && isBox(info[k].Name)) && hasRoom(r.slots, k) && r.spare(info) > 0 && (park == nil || rank(r) < rank(park)) {
			park = r
		}
	}
	if park == nil {
		h := NextHaul(cs, plan, inv, free, at)
		h.Note = strings.TrimSpace(note + " It stays with you. " + h.Note)
		return h
	}
	b := boxes(park)
	put := slices.Clone(park.merges)
	for _, i := range cargo {
		if bag[i].Key == k {
			put = append(put, pour(b, Ref{"inv", i}, "box", bag[i].Count)...)
		}
	}
	return Haul{To: park.id, Put: put, Note: note}
}
