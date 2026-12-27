package organize

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
)

// Options steer PlanStorage.
type Options struct {
	Shulkers   bool     // add a note about bulk items that could be packed (see PlanBoxes)
	KeepLayout bool     // leave the groups in the containers they live in, and prefer those that hold most of a load
	Origin     [3]int32 // where neighbour order starts; pass the same point each run
}

// Plan is what every container should hold. Make it once with PlanStorage, then hand the same
// value to NextHaul until Done: it carries the exact target counts and the trip bookkeeping.
type Plan struct {
	Rules     map[string]Rule // container id to what it should hold
	Misplaced int             // stacks lying where they do not belong
	Moves     int             // stacks to carry
	Notes     []string        // plain-word problems

	target map[string]map[string]int // container id, item key, count
	state  *haulState
}

// store is a container the planner may use.
type store struct {
	id, mode string
	cap      int            // slots that may be used
	shulker  bool           // the container is a shulker box, which cannot hold other boxes
	held     map[string]int // movable items by key
}

// takesPart says whether the planner may look into a container at all.
func takesPart(c Container) bool {
	switch {
	case c.Kind == "inventory" || c.Rule.Mode == "ignore":
		return false
	case c.Kind == "ender":
		return c.Rule.Mode != "" && c.Rule.Mode != "auto"
	}
	return true
}

func countByKey(slots []Item) map[string]int {
	n := map[string]int{}
	for _, it := range slots {
		if !it.empty() && !it.Fixed {
			n[it.Key] += it.Count
		}
	}
	return n
}

// neighbours orders containers as a walk: the nearest to origin, then the nearest to that, and so on.
func neighbours(cs []Container, origin [3]int32) []Container {
	left := slices.Clone(cs)
	slices.SortFunc(left, func(a, b Container) int { return cmp.Compare(a.ID, b.ID) })
	out := make([]Container, 0, len(left))
	for at := origin; len(left) > 0; {
		best := 0
		for i := range left {
			if distance(left[i].Pos, at) < distance(left[best].Pos, at) {
				best = i
			}
		}
		out = append(out, left[best])
		at = left[best].Pos
		left = slices.Delete(left, best, best+1)
	}
	return out
}

func distance(a, b [3]int32) int64 {
	var d int64
	for i := range a {
		v := int64(a[i]) - int64(b[i])
		d += v * v
	}
	return d
}

// related are the groups that may share a container, the closest first.
var related = [][2]string{
	{"building", "wood"}, {"tools", "combat"}, {"food", "farming"}, {"nether", "end"},
	{"building", "natural"}, {"colour", "decoration"}, {"ores", "redstone"}, {"brewing", "books"},
	{"drops", "brewing"}, {"decoration", "music"}, {"music", "other"},
}

// cluster is one or more groups that share their containers.
type cluster struct {
	groups []string
	keys   []string
	stacks int
}

// clusters makes one cluster per group of the pool; keys come ordered by group.
func clusters(keys []string, pool map[string]int, info map[string]Item) []cluster {
	var out []cluster
	for _, k := range keys {
		if pool[k] <= 0 {
			continue
		}
		g := CategoryOf(info[k].Name)
		if len(out) == 0 || out[len(out)-1].groups[0] != g {
			out = append(out, cluster{groups: []string{g}})
		}
		c := &out[len(out)-1]
		c.keys = append(c.keys, k)
		c.stacks += stacksFor(pool[k], info[k].max())
	}
	return out
}

// join makes two clusters into one: the first related pair, else the two smallest.
func join(cs []cluster) []cluster {
	at := func(g string) int {
		return slices.IndexFunc(cs, func(c cluster) bool { return slices.Contains(c.groups, g) })
	}
	x, y := -1, -1
	for _, pair := range related {
		if i, j := at(pair[0]), at(pair[1]); i >= 0 && j >= 0 && i != j {
			x, y = i, j
			break
		}
	}
	if x < 0 {
		order := make([]int, len(cs))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int { return cs[a].stacks - cs[b].stacks })
		x, y = order[0], order[1]
	}
	x, y = min(x, y), max(x, y)
	out := slices.Clone(cs)
	out[x] = cluster{slices.Concat(cs[x].groups, cs[y].groups), slices.Concat(cs[x].keys, cs[y].keys), cs[x].stacks + cs[y].stacks}
	return slices.Delete(out, y, y+1)
}

// arrange puts the biggest cluster first, each followed by those related to it.
func arrange(cs []cluster) []cluster {
	left := slices.Clone(cs)
	slices.SortStableFunc(left, func(a, b cluster) int { return b.stacks - a.stacks })
	var out []cluster
	for len(left) > 0 {
		out, left = append(out, left[0]), left[1:]
		for _, pair := range related {
			for g := range 2 {
				if !slices.Contains(out[len(out)-1].groups, pair[g]) {
					continue
				}
				if i := slices.IndexFunc(left, func(c cluster) bool { return slices.Contains(c.groups, pair[1-g]) }); i >= 0 {
					out, left = append(out, left[i]), slices.Delete(left, i, i+1)
				}
			}
		}
	}
	return out
}

// fill is a layout: what goes into every bin and which cluster each bin belongs to (-1 for none).
type fill struct {
	loads []map[string]int
	owner []int
	end   int // bins used, from the front
}

// layout fills bins cluster by cluster, each starting a new bin and followed by extra[i] empty
// ones. neat keeps items whole and gives one that fills a bin its own.
func layout(bins []*store, cs []cluster, pool map[string]int, info map[string]Item, neat bool, extra []int) (fill, bool) {
	f := fill{loads: make([]map[string]int, len(bins)), owner: make([]int, len(bins))}
	for i := range f.loads {
		f.loads[i], f.owner[i] = map[string]int{}, -1
	}
	at, used := 0, 0
	next := func() { at, used = at+1, 0 }
	ok := true
	for c, cl := range cs {
		if used > 0 {
			next()
		}
		for _, k := range cl.keys {
			n, size := pool[k], info[k].max()
			if neat && used > 0 && at < len(bins) {
				if s := stacksFor(n, size); s >= bins[at].cap || s > bins[at].cap-used {
					next()
				}
			}
			for n > 0 {
				if at >= len(bins) {
					ok = false
					break
				}
				if bins[at].shulker && isBox(info[k].Name) {
					next()
					continue
				}
				if put := min(n, (bins[at].cap-used)*size); put > 0 {
					f.loads[at][k] += put
					f.owner[at] = c
					f.end = max(f.end, at+1)
					used += stacksFor(put, size)
					n -= put
				}
				if used >= bins[at].cap {
					next()
				}
			}
		}
		if extra != nil && extra[c] > 0 {
			if used > 0 {
				next()
			}
			for range extra[c] {
				if at >= len(bins) {
					return f, false
				}
				f.owner[at] = c
				next()
				f.end = max(f.end, at)
			}
		}
	}
	return f, ok
}

// spares says how many empty bins each cluster gets: while some are free, the fullest cluster that
// is more than three quarters full gets one.
func spares(bins []*store, cs []cluster, f fill) []int {
	room := make([]int, len(cs))
	for i, c := range f.owner {
		if c >= 0 {
			room[c] += bins[i].cap
		}
	}
	extra := make([]int, len(cs))
	for _, b := range bins[f.end:] {
		best := -1
		for c := range cs {
			if 4*cs[c].stacks > 3*room[c] && (best < 0 || cs[c].stacks*room[best] > cs[best].stacks*room[c]) {
				best = c
			}
		}
		if best < 0 {
			break
		}
		extra[best]++
		room[best] += b.cap
	}
	return extra
}

// grouped gives every group its own containers, joining groups only when there are too few. It
// reports false when the items cannot be laid out in these bins at all.
func grouped(bins []*store, keys []string, pool map[string]int, info map[string]Item) (fill, []cluster, bool) {
	usable := 0
	for _, b := range bins {
		if b.cap > 0 {
			usable++
		}
	}
	for cs := clusters(keys, pool, info); ; cs = join(cs) {
		if len(cs) <= usable {
			order := arrange(cs)
			for _, neat := range []bool{true, false} {
				f, ok := layout(bins, order, pool, info, neat, nil)
				if !ok {
					continue
				}
				extra := spares(bins, order, f)
				if spaced, ok := layout(bins, order, pool, info, neat, extra); ok {
					return spaced, order, true
				}
				return f, order, true
			}
		}
		if len(cs) <= 1 {
			return fill{}, nil, len(cs) == 0
		}
	}
}

// assign says which load each bin gets, among containers of the same size: first where the room already is exactly
// that load (so a sorted room stays put), then, with keep, where most of it already lies.
func assign(bins []*store, loads []map[string]int, info map[string]Item, keep bool) []int {
	out := make([]int, len(bins))
	for i := range out {
		out[i] = -1
	}
	used := make([]bool, len(loads))
	give := func(bin, load int) { out[bin], used[load] = load, true }
	alike := func(a, b int) bool { return bins[a].cap == bins[b].cap && bins[a].shulker == bins[b].shulker }
	for i := range bins {
		for j := range loads {
			if out[i] < 0 && !used[j] && len(loads[j]) > 0 && alike(i, j) && maps.Equal(bins[i].held, loads[j]) {
				give(i, j)
			}
		}
	}
	if keep {
		type pair struct{ bin, load, overlap int }
		var pairs []pair
		with := map[string][]int{} // item key to the loads that hold it
		for j := range loads {
			for k := range loads[j] {
				with[k] = append(with[k], j)
			}
		}
		for i := range bins {
			overlap := make([]int, len(loads))
			for k, have := range bins[i].held {
				for _, j := range with[k] {
					overlap[j] += min(loads[j][k], have) * (64 / min(info[k].max(), 64))
				}
			}
			for j, n := range overlap {
				if n > 0 && alike(i, j) {
					pairs = append(pairs, pair{i, j, n})
				}
			}
		}
		slices.SortStableFunc(pairs, func(a, b pair) int { return b.overlap - a.overlap })
		for _, p := range pairs {
			if out[p.bin] < 0 && !used[p.load] {
				give(p.bin, p.load)
			}
		}
	}
	for i := range bins { // the rest keep their order
		for j := range loads {
			if out[i] < 0 && !used[j] && alike(i, j) {
				give(i, j)
			}
		}
	}
	return out
}

// label writes the planner's rule for every bin: its groups, so that new finds of a group are
// welcome, or the item's name for a container that one item fills.
func label(plan *Plan, bins []*store, f fill, cs []cluster, at []int, pool map[string]int, info map[string]Item) {
	own := map[int]string{} // load to the item that has it to itself
	for l, load := range f.loads {
		name := ""
		for k := range load {
			if stacksFor(pool[k], info[k].max()) < bins[l].cap || name != "" && name != info[k].Name {
				name = ""
				break
			}
			name = info[k].Name
		}
		if name != "" {
			own[l] = name
		}
	}
	want := make([][]string, len(f.loads))
	said := map[string]bool{}
	last := map[string]int{} // group to the last load that holds it
	for l, load := range f.loads {
		var groups []string
		for k := range load {
			groups = append(groups, CategoryOf(info[k].Name))
			last[groups[len(groups)-1]] = l
		}
		if len(load) == 0 && f.owner[l] >= 0 {
			groups = cs[f.owner[l]].groups
		}
		if own[l] != "" {
			want[l] = []string{own[l]}
			continue
		}
		for _, g := range groups {
			want[l], said[g] = append(want[l], "@"+g), true
		}
	}
	for _, c := range categories { // a group that only has one-item containers is still welcome somewhere
		if l, ok := last[c.ID]; ok && !said[c.ID] {
			want[l] = append(want[l], "@"+c.ID)
		}
	}
	for i, s := range bins {
		w := want[at[i]]
		slices.Sort(w)
		if w = slices.Compact(w); len(w) == 0 {
			plan.Rules[s.id] = Rule{Mode: "auto"}
		} else {
			plan.Rules[s.id] = Rule{Mode: "only", Want: w}
		}
	}
}

// PlanStorage decides what every container should hold.
func PlanStorage(cs []Container, o Options) Plan {
	plan := Plan{Rules: map[string]Rule{}, target: map[string]map[string]int{}}
	var use []Container
	for _, c := range cs {
		if c.Rule.Mode == "ignore" {
			plan.Rules[c.ID] = c.Rule
		}
		if takesPart(c) {
			use = append(use, c)
		}
	}

	info, pool, rules := map[string]Item{}, map[string]int{}, map[string]Rule{}
	var all, only, autos, overflow []*store
	slots := 0
	for _, c := range neighbours(use, o.Origin) {
		s := &store{id: c.ID, mode: cmp.Or(c.Rule.Mode, "auto"), shulker: c.Kind == "shulker", held: countByKey(c.Slots)}
		slots += len(c.Slots)
		for _, it := range c.Slots {
			if !it.Fixed {
				s.cap++
				if !it.empty() {
					info[it.Key] = it
					pool[it.Key] += it.Count
				}
			}
		}
		all = append(all, s)
		plan.target[s.id] = map[string]int{}
		switch s.mode {
		case "only":
			only = append(only, s)
			plan.Rules[s.id] = c.Rule
		case "overflow":
			overflow = append(overflow, s)
			rules[s.id] = c.Rule
		case "take":
			plan.Rules[s.id] = c.Rule
		default:
			autos = append(autos, s)
		}
	}
	keys := slices.SortedFunc(maps.Keys(pool), func(a, b string) int {
		x, y := info[a], info[b]
		// Within a group the items that fill a chest come first, so the small ones can share.
		big := func(k string) int { return min(stacksFor(pool[k], info[k].max())/27, 1) }
		return cmp.Or(cmp.Compare(categoryIndex(CategoryOf(x.Name)), categoryIndex(CategoryOf(y.Name))),
			cmp.Compare(big(b), big(a)), cmp.Compare(x.Name, y.Name), cmp.Compare(a, b))
	})

	// The player's "only" containers come first: what they already hold, then more of it.
	usedSlots := map[string]int{}
	for _, onlyHeld := range []bool{true, false} {
		for _, s := range only {
			for _, k := range keys {
				if !wants(plan.Rules[s.id].Want, info[k].Name) || s.shulker && isBox(info[k].Name) {
					continue
				}
				size, have := info[k].max(), plan.target[s.id][k]
				n := min(pool[k], (s.cap-usedSlots[s.id]+stacksFor(have, size))*size-have)
				if onlyHeld {
					n = min(n, s.held[k])
				}
				if n > 0 {
					usedSlots[s.id] += stacksFor(have+n, size) - stacksFor(have, size)
					plan.target[s.id][k] += n
					pool[k] -= n
				}
			}
		}
	}

	// Too little room: what does not fit stays where it is, starting with what would have been
	// carried out of containers that are no destination.
	bins := slices.Clone(autos)
	slices.SortStableFunc(bins, func(a, b *store) int { return b.cap - a.cap })
	everywhere := append(slices.Clone(bins), overflow...)
	room := 0
	for _, s := range everywhere {
		room += s.cap
	}
	need := 0
	for k, n := range pool {
		need += stacksFor(n, info[k].max())
	}
	stuck := 0
	for i := len(keys) - 1; i >= 0 && need > room; i-- {
		k := keys[i]
		size := info[k].max()
		for _, s := range all {
			if s.mode != "take" && s.mode != "only" {
				continue
			}
			free := s.held[k] - plan.target[s.id][k]
			for free > 0 && need > room && pool[k] > 0 {
				before := stacksFor(pool[k], size)
				n := min(free, pool[k], pool[k]-(before-1)*size)
				pool[k] -= n
				free -= n
				plan.target[s.id][k] += n
				if stacksFor(pool[k], size) < before {
					need--
					stuck++
				}
			}
		}
	}

	targets := bins
	f, groups, fits := grouped(bins, keys, pool, info)
	if !fits {
		targets = everywhere
		all := []cluster{{}}
		for _, c := range clusters(keys, pool, info) {
			all[0].keys = append(all[0].keys, c.keys...)
		}
		f, _ = layout(targets, all, pool, info, false, nil)
		groups = nil
		for i := range f.owner {
			f.owner[i] = -1
		}
	}
	at := assign(targets, f.loads, info, o.KeepLayout)
	if o.KeepLayout && fits {
		fresh := make([]map[string]int, len(at))
		for i, l := range at {
			fresh[i] = f.loads[l]
		}
		if loads, ok := stay(bins, keys, pool, info); ok && carried(bins, loads, info) < carried(bins, fresh, info) {
			f, groups = fill{loads: loads, owner: slices.Repeat([]int{-1}, len(bins))}, nil
			for i := range at {
				at[i] = i
			}
		}
	}
	for i, l := range at {
		plan.target[targets[i].id] = f.loads[l]
	}
	label(&plan, targets, f, groups, at, pool, info)
	for _, s := range overflow { // the player's own rule stays
		plan.Rules[s.id] = rules[s.id]
	}

	spilled := false
	for _, s := range overflow {
		spilled = spilled || len(plan.target[s.id]) > 0
	}
	for _, c := range use {
		excess := map[string]int{}
		for k, n := range countByKey(c.Slots) {
			if n > plan.target[c.ID][k] {
				excess[k] = n - plan.target[c.ID][k]
				plan.Moves += stacksFor(excess[k], info[k].max())
			}
		}
		for _, it := range c.Slots {
			if !it.empty() && !it.Fixed && excess[it.Key] > 0 {
				plan.Misplaced++
				excess[it.Key] -= it.Count
			}
		}
	}

	if len(autos)+len(only)+len(overflow) == 0 && len(keys) > 0 {
		plan.Notes = append(plan.Notes, "There is no chest to put things in.")
	}
	if stuck > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("Not enough room: about %d stacks stay where they are. Add more chests.", stuck))
	}
	if spilled {
		plan.Notes = append(plan.Notes, "Some things go into the overflow chest because the others are full.")
	}
	if o.Shulkers {
		for _, job := range PlanBoxes(cs, nil) {
			boxes := "1 shulker box"
			if job.Need != 1 {
				boxes = fmt.Sprintf("%d shulker boxes", job.Need)
			}
			plan.Notes = append(plan.Notes, plainName(job.Item)+" can be packed into "+boxes+".")
		}
	}
	plan.state = &haulState{limit: 4*slots + 50, dropped: map[string]bool{}}
	return plan
}
