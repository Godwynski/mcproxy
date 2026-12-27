package organize

import "slices"

// Planning a room again after things were added: the groups stay in the containers they live in, and
// only what lies in the wrong one is carried.

const stayRounds = 6 // looks until a layout plans itself again

// carried is how many stacks leave their container for loads, load i being for bin i.
func carried(bins []*store, loads []map[string]int, info map[string]Item) (n int) {
	for i, b := range bins {
		for k, have := range b.held {
			if have > loads[i][k] {
				n += stacksFor(have-loads[i][k], info[k].max())
			}
		}
	}
	return n
}

// stay lays the pool out around where the groups are now, load i for bin i. It reports false when the room
// is not in order yet or has no place left, so that it needs a new layout.
func stay(bins []*store, keys []string, pool map[string]int, info map[string]Item) ([]map[string]int, bool) {
	held, stacks := make([]map[string]int, len(bins)), 0
	for i, b := range bins {
		held[i] = b.held
		for k, n := range b.held {
			stacks += stacksFor(n, info[k].max())
		}
	}
	for range stayRounds {
		loads, ok := settle(bins, held, keys, pool, info)
		if !ok {
			return nil, false
		}
		if slices.EqualFunc(loads, held, sameLoad) {
			return loads, 2*carried(bins, loads, info) <= stacks
		}
		held = loads
	}
	return nil, false
}

func sameLoad(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, n := range a {
		if b[k] != n {
			return false
		}
	}
	return true
}

// settle finds the homes of every group and puts the pool there.
func settle(bins []*store, held []map[string]int, keys []string, pool map[string]int, info map[string]Item) ([]map[string]int, bool) {
	group := make(map[string]string, len(keys))
	need := map[string]int{} // slots of a group
	var groups []string
	for _, k := range keys {
		if pool[k] <= 0 {
			continue
		}
		g := CategoryOf(info[k].Name)
		if group[k] = g; need[g] == 0 {
			groups = append(groups, g)
		}
		need[g] += stacksFor(pool[k], info[k].max())
	}
	// amount[i][g] is how much of group g lies in bin i, in full stacks.
	amount, used := make([]map[string]float64, len(bins)), make([]float64, len(bins))
	for i := range bins {
		amount[i] = map[string]float64{}
		for _, k := range keys { // in order: float sums must not depend on the map
			if n := held[i][k]; n > 0 {
				v := float64(n) / float64(info[k].max())
				amount[i][CategoryOf(info[k].Name)] += v
				used[i] += v
			}
		}
	}
	// A group is most at home where there is much of it and little else.
	score := func(i int, g string) float64 {
		if used[i] == 0 {
			return 0
		}
		return amount[i][g] * amount[i][g] / used[i]
	}
	homes := map[string][]int{}
	owners := make([]int, len(bins))
	main := map[int]string{} // the group that is most at home in a bin
	var guests []string      // groups whose first home is another group's
	for _, g := range groups {
		var at []int
		for i, b := range bins {
			if amount[i][g] > 0 && b.cap > 0 {
				at = append(at, i)
			}
		}
		slices.SortStableFunc(at, func(a, b int) int {
			switch x, y := score(a, g), score(b, g); {
			case x > y:
				return -1
			case x < y:
				return 1
			}
			return 0
		})
		room := 0
		for n, i := range at {
			if room >= need[g] && 2*amount[i][g] < float64(bins[i].cap) {
				continue
			}
			room += bins[i].cap
			homes[g] = append(homes[g], i)
			owners[i]++
			if n > 0 {
				continue
			}
			if other, taken := main[i]; !taken {
				main[i] = g
			} else if score(i, g) > score(i, other) {
				main[i] = g
				guests = append(guests, other)
			} else {
				guests = append(guests, g)
			}
		}
	}
	var free []int
	for i, b := range bins {
		if owners[i] == 0 && b.cap > 0 {
			free = append(free, i)
		}
	}
	// claim gives group g the free bin that holds most of it already.
	claim := func(g string) (int, bool) {
		if len(free) == 0 {
			return 0, false
		}
		best := 0
		for n, i := range free {
			if amount[i][g] > amount[free[best]][g] {
				best = n
			}
		}
		i := free[best]
		free = slices.Delete(free, best, best+1)
		return i, true
	}
	if len(free) > 0 {
		if len(free) < len(guests) {
			return nil, false // some must share and some need not: that takes a new layout
		}
		for _, g := range guests {
			homes[g][0], _ = claim(g)
		}
	}

	loads, slots := make([]map[string]int, len(bins)), make([]int, len(bins))
	for i := range loads {
		loads[i] = map[string]int{}
	}
	left := make(map[string]int, len(pool))
	for k, n := range pool {
		left[k] = n
	}
	put := func(i int, k string, n int) {
		size, have := info[k].max(), loads[i][k]
		n = min(n, left[k], (bins[i].cap-slots[i]+stacksFor(have, size))*size-have)
		if n <= 0 || bins[i].shulker && isBox(info[k].Name) {
			return
		}
		slots[i] += stacksFor(have+n, size) - stacksFor(have, size)
		loads[i][k] += n
		left[k] -= n
	}
	for _, k := range keys { // what is at home stays
		for _, i := range homes[group[k]] {
			put(i, k, held[i][k])
		}
	}
	for _, sameItem := range []bool{true, false} { // the rest joins its like, then its group
		for _, k := range keys {
			for _, i := range homes[group[k]] {
				if !sameItem || loads[i][k] > 0 {
					put(i, k, left[k])
				}
			}
		}
	}
	for _, k := range keys { // no room at home
		g := group[k]
		for _, i := range homes[g] { // one that another item of the group has just claimed
			put(i, k, left[k])
		}
		for left[k] > 0 {
			i, ok := claim(g)
			if !ok {
				break
			}
			homes[g] = append(homes[g], i)
			before := left[k]
			if put(i, k, left[k]); left[k] == before {
				break // a box that does not go into a box
			}
		}
		for i := range bins { // stay where it is
			put(i, k, held[i][k]-loads[i][k])
		}
		for _, near := range []bool{true, false} {
			for i := range bins {
				if !near || slices.ContainsFunc(related, func(p [2]string) bool {
					return p[0] == g && amount[i][p[1]] > 0 || p[1] == g && amount[i][p[0]] > 0
				}) {
					put(i, k, left[k])
				}
			}
		}
		if left[k] > 0 {
			return nil, false
		}
	}
	return loads, true
}
