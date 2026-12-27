package organize

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/mcstructure"
)

const (
	boxSlots  = 27
	wellStack = 14 // a box is only used when it ends up at least this full, in stacks
)

// Source is a number of items to take from one slot. Ref.Container is a container id, or "inv".
type Source struct {
	Ref   Ref
	Count int
}

// Packing fills one shulker box. Follow it in order: take the box item from Box, put it down,
// move every Source into it (Count items in total), break it, store the box item in Store
// ("inv" means keep it). Slots refer to the snapshot the plan was made from; no slot is promised to
// two packings, but a slot may be listed by two of them with part counts.
type Packing struct {
	Box     Ref
	Sources []Source
	Count   int
	Store   string
}

// BoxJob packs one bulk item into Need boxes.
type BoxJob struct {
	Item  string // item name
	Key   string // only stacks with this key go in
	Need  int    // boxes, len(Boxes)
	Boxes []Packing
}

// UnpackJob empties one shulker box that holds several different items: take the box item from
// Box, put it down, take everything out (Slots inventory slots are needed at most), break it and
// put the empty box back in Store.
type UnpackJob struct {
	Box   Ref
	Items map[string]int // what is inside, by item name
	Slots int
	Store string
}

func isBox(name string) bool { return strings.HasSuffix(name, "shulker_box") }

// boxSpot is a shulker box item with known contents, or a loose stack.
type boxSpot struct {
	ref  Ref
	item Item
	mode string
}

// spots lists every movable item the planner may use, containers first (by id), then the inventory.
func spots(cs []Container, inv []Item) []boxSpot {
	var out []boxSpot
	sorted := slices.Clone(cs)
	slices.SortFunc(sorted, func(a, b Container) int { return cmp.Compare(a.ID, b.ID) })
	add := func(id, mode string, slots []Item) {
		for i, it := range slots {
			if !it.empty() && !it.Fixed {
				out = append(out, boxSpot{Ref{id, i}, it, mode})
			}
		}
	}
	for _, c := range sorted {
		if takesPart(c) {
			add(c.ID, c.Rule.Mode, c.Slots)
		}
	}
	add("inv", "", inv)
	return out
}

// PlanBoxes says which bulk items to pack into which empty or part-filled boxes. A box counts only
// when its contents are known: an empty box has an empty, non-nil Inside. Items in "only"
// containers are left where the player wants them.
func PlanBoxes(cs []Container, inv []Item) []BoxJob {
	all := spots(cs, inv)
	var boxes []boxSpot
	loose := map[string][]boxSpot{}
	total := map[string]int{}
	for _, s := range all {
		switch {
		case isBox(s.item.Name):
			if s.item.Inside != nil && len(s.item.Inside) <= 1 {
				boxes = append(boxes, s)
			}
		case s.item.max() >= 16 && s.mode != "only":
			loose[s.item.Key] = append(loose[s.item.Key], s)
			total[s.item.Key] += s.item.Count
		}
	}
	keys := slices.SortedFunc(maps.Keys(total), func(a, b string) int {
		x, y := stacksFor(total[a], loose[a][0].item.max()), stacksFor(total[b], loose[b][0].item.max())
		return cmp.Or(cmp.Compare(y, x), cmp.Compare(a, b))
	})
	used := map[Ref]bool{}
	var jobs []BoxJob
	for _, k := range keys {
		name, size := loose[k][0].item.Name, loose[k][0].item.max()
		job := BoxJob{Item: name, Key: k}
		src, taken := loose[k], 0 // taken from src[0]
		for _, partFilled := range []bool{true, false} {
			for _, b := range boxes {
				have := b.item.Inside[name]
				if used[b.ref] || (have > 0) != partFilled || (!partFilled && len(b.item.Inside) > 0) {
					continue
				}
				n := min((boxSlots-stacksFor(have, size))*size, total[k])
				if n <= 0 || have+n < wellStack*size {
					continue
				}
				p := Packing{Box: b.ref, Count: n, Store: b.ref.Container}
				for n > 0 {
					m := min(n, src[0].item.Count-taken)
					p.Sources = append(p.Sources, Source{src[0].ref, m})
					n -= m
					if taken += m; taken == src[0].item.Count {
						src, taken = src[1:], 0
					}
				}
				total[k] -= p.Count
				used[b.ref] = true
				job.Boxes = append(job.Boxes, p)
			}
		}
		if job.Need = len(job.Boxes); job.Need > 0 {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

// UnpackPlan lists the mixed boxes to empty.
func UnpackPlan(cs []Container, inv []Item) []UnpackJob {
	var jobs []UnpackJob
	for _, s := range spots(cs, inv) {
		if !isBox(s.item.Name) || len(s.item.Inside) < 2 {
			continue
		}
		job := UnpackJob{Box: s.ref, Items: maps.Clone(s.item.Inside), Store: s.ref.Container}
		for name, n := range job.Items {
			job.Slots += stacksFor(n, mcstructure.StackSizeOr64(name))
		}
		job.Slots = min(job.Slots, boxSlots)
		jobs = append(jobs, job)
	}
	return jobs
}
