package miner

import (
	"cmp"
	"slices"
)

// OreIndex is a set of known ore cells. Its zero value is ready to use.
type OreIndex struct{ cells map[Pos]struct{} }

func (i *OreIndex) Add(p Pos) {
	if i.cells == nil {
		i.cells = make(map[Pos]struct{})
	}
	i.cells[p] = struct{}{}
}

func (i *OreIndex) Remove(p Pos) { delete(i.cells, p) }

// Len returns the number of indexed cells.
func (i *OreIndex) Len() int { return len(i.cells) }

// MaxY returns the highest Y among cells that skip does not exclude.
func (i *OreIndex) MaxY(skip func(Pos) bool) (int32, bool) {
	var top int32
	found := false
	for p := range i.cells {
		if (skip == nil || !skip(p)) && (!found || p.Y > top) {
			top, found = p.Y, true
		}
	}
	return top, found
}

// MinY returns the lowest Y among cells that skip does not exclude.
func (i *OreIndex) MinY(skip func(Pos) bool) (int32, bool) {
	var bot int32
	found := false
	for p := range i.cells {
		if (skip == nil || !skip(p)) && (!found || p.Y < bot) {
			bot, found = p.Y, true
		}
	}
	return bot, found
}

// ForEach invokes fn for every indexed cell that skip does not exclude.
func (i *OreIndex) ForEach(skip func(Pos) bool, fn func(Pos)) {
	for p := range i.cells {
		if skip == nil || !skip(p) {
			fn(p)
		}
	}
}

func comparePos(a, b Pos) int {
	if n := cmp.Compare(a.X, b.X); n != 0 {
		return n
	}
	if n := cmp.Compare(a.Y, b.Y); n != 0 {
		return n
	}
	return cmp.Compare(a.Z, b.Z)
}

func axisDistance(a, b int32) int64 {
	d := int64(a) - int64(b)
	if d < 0 {
		return -d
	}
	return d
}

// Nearest orders cells by Euclidean distance within the inclusive radius.
// Equal distances are ordered by X, Y, then Z.
func (i *OreIndex) Nearest(from Pos, k int, maxDist int32, skip func(Pos) bool) []Pos {
	if k <= 0 || maxDist < 0 {
		return nil
	}
	type candidate struct {
		pos  Pos
		dist uint64
	}
	var nearby []candidate
	limit := int64(maxDist)
	for p := range i.cells {
		dx, dy, dz := axisDistance(p.X, from.X), axisDistance(p.Y, from.Y), axisDistance(p.Z, from.Z)
		if dx > limit || dy > limit || dz > limit {
			continue
		}
		dist := uint64(dx*dx) + uint64(dy*dy) + uint64(dz*dz)
		if dist <= uint64(limit*limit) && (skip == nil || !skip(p)) {
			nearby = append(nearby, candidate{p, dist})
		}
	}
	slices.SortFunc(nearby, func(a, b candidate) int {
		if n := cmp.Compare(a.dist, b.dist); n != 0 {
			return n
		}
		return comparePos(a.pos, b.pos)
	})
	result := make([]Pos, min(k, len(nearby)))
	for j := range result {
		result[j] = nearby[j].pos
	}
	return result
}

// Veins returns connected components, including blocks that touch at a corner.
// Cells and components are ordered by their first X, Y, Z coordinates.
func (i *OreIndex) Veins() [][]Pos {
	var veins [][]Pos
	seen := make(map[Pos]bool, len(i.cells))
	for p := range i.cells {
		if seen[p] {
			continue
		}
		vein := []Pos{p}
		seen[p] = true
		for j := 0; j < len(vein); j++ {
			for dx := int32(-1); dx <= 1; dx++ {
				for dy := int32(-1); dy <= 1; dy++ {
					for dz := int32(-1); dz <= 1; dz++ {
						q := vein[j].add(Pos{dx, dy, dz})
						if _, ok := i.cells[q]; ok && !seen[q] {
							seen[q] = true
							vein = append(vein, q)
						}
					}
				}
			}
		}
		slices.SortFunc(vein, comparePos)
		veins = append(veins, vein)
	}
	slices.SortFunc(veins, func(a, b []Pos) int { return comparePos(a[0], b[0]) })
	return veins
}

const breadcrumbCap = 4096

// Breadcrumbs retains the latest distinct consecutive feet positions.
type Breadcrumbs struct {
	path []Pos
	next int
}

func (b *Breadcrumbs) Push(feet Pos) {
	if n := len(b.path); n > 0 && b.path[(b.next+n-1)%n] == feet {
		return
	}
	if len(b.path) < breadcrumbCap {
		b.path = append(b.path, feet)
	} else {
		b.path[b.next] = feet
		b.next = (b.next + 1) % breadcrumbCap
	}
}

func (b *Breadcrumbs) ReversePath() []Pos {
	n := len(b.path)
	path := make([]Pos, n)
	for i := range path {
		path[i] = b.path[(b.next+n-1-i)%n]
	}
	return path
}
