package mcstructure

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// The limits of every plan made in the game.
const (
	maxCells = 100_000
	maxSide  = 256
	maxLook  = 500_000 // places to look through in the world: more would hold up the game
)

var (
	errTooLong = fmt.Errorf("that is too big: at most %d blocks along a side", maxSide)
	errTooMany = fmt.Errorf("that is too big: at most %d blocks at once", maxCells)
	errTooWide = fmt.Errorf("that is too big: at most %d places between the points", maxLook)
)

// ShapeCells lists the cells of a shape between two picked points, from the bottom up (by Y, then Z,
// then X), each once. Both points are inside every size count.
//
// A hollow box and sphere are closed. A hollow cylinder is a tube, a hollow dome and pyramid have no
// floor. A roof is its two slopes, without the gable ends.
func ShapeCells(s Shape) ([]Pos, error) {
	lo, hi, has, err := shapeBody(s)
	if err != nil {
		return nil, err
	}
	if has == nil {
		return thinCells(s, lo, hi), nil
	}
	var out []Pos
	for y := int(lo.Y); y <= int(hi.Y); y++ {
		for z := int(lo.Z); z <= int(hi.Z); z++ {
			for x := int(lo.X); x <= int(hi.X); x++ {
				if p := (Pos{int32(x), int32(y), int32(z)}); has(p) {
					if len(out) == maxCells {
						return nil, errTooMany
					}
					out = append(out, p)
				}
			}
		}
	}
	return out, nil
}

// thinCells lists the shapes that fill next to nothing of their box, which would take long to search. None
// has more cells than the largest floor.
func thinCells(s Shape, lo, hi Pos) (out []Pos) {
	a, b := s.A, s.B
	if s.Kind == "line" {
		n := max(span(a.X, b.X), span(a.Y, b.Y), span(a.Z, b.Z))
		step := func(from, to int32, i int) int32 {
			return from + int32(math.Round(float64(int(to)-int(from))*float64(i)/float64(max(n, 1))))
		}
		for i := range n + 1 {
			out = append(out, Pos{step(a.X, b.X, i), step(a.Y, b.Y, i), step(a.Z, b.Z, i)})
		}
	} else {
		for z := int(lo.Z); z <= int(hi.Z); z++ {
			for x := int(lo.X); x <= int(hi.X); x++ {
				c, first, from, to := int32(z), a.Z, lo.Z, hi.Z
				if alongX(s) == (s.Kind == "stairs") {
					c, first, from, to = int32(x), a.X, lo.X, hi.X
				}
				up := int32(span(first, c))
				if s.Kind == "roof" {
					up = min(c-from, to-c)
				}
				out = append(out, Pos{int32(x), a.Y + up, int32(z)})
			}
		}
	}
	sortCells(out)
	return out
}

func sortCells(cells []Pos) {
	slices.SortFunc(cells, func(a, b Pos) int {
		return cmp.Or(cmp.Compare(a.Y, b.Y), cmp.Compare(a.Z, b.Z), cmp.Compare(a.X, b.X))
	})
}

func span(a, b int32) int { return abs(int(b) - int(a)) }

func abs(v int) int { return max(v, -v) }

// sides checks that no side of the box from a to b is longer than maxSide, and orders its corners.
func sides(a, b Pos) (lo, hi Pos, err error) {
	if max(span(a.X, b.X), span(a.Y, b.Y), span(a.Z, b.Z)) >= maxSide {
		return lo, hi, errTooLong
	}
	return Pos{min(a.X, b.X), min(a.Y, b.Y), min(a.Z, b.Z)}, Pos{max(a.X, b.X), max(a.Y, b.Y), max(a.Z, b.Z)}, nil
}

// alongX reports whether the longer horizontal side of the shape runs along X.
func alongX(s Shape) bool { return span(s.A.X, s.B.X) >= span(s.A.Z, s.B.Z) }

// shapeBody gives the box that holds the shape and which of its cells belong to it; has is nil for a shape
// that thinCells lists.
func shapeBody(s Shape) (lo, hi Pos, has func(Pos) bool, err error) {
	a, b, t := s.A, s.B, max(s.Thickness, 1)
	switch s.Kind {
	case "circle", "cylinder", "sphere", "dome":
		return roundBody(s, t)
	}
	if lo, hi, err = sides(a, b); err != nil {
		return
	}
	all := func(Pos) bool { return true }
	edge := func(v, from, to int32) bool { return int(v)-int(from) < t || int(to)-int(v) < t }
	switch s.Kind {
	case "line", "stairs", "roof":
	case "wall":
		if alongX(s) {
			lo.Z, hi.Z = a.Z, a.Z
		} else {
			lo.X, hi.X = a.X, a.X
		}
		has = all
	case "floor":
		lo.Y, hi.Y = a.Y, a.Y
		has = all
		if s.Hollow {
			has = func(p Pos) bool { return edge(p.X, lo.X, hi.X) || edge(p.Z, lo.Z, hi.Z) }
		}
	case "box":
		has = all
		if s.Hollow {
			has = func(p Pos) bool { return edge(p.X, lo.X, hi.X) || edge(p.Y, lo.Y, hi.Y) || edge(p.Z, lo.Z, hi.Z) }
		}
	case "pyramid":
		side := max(span(a.X, b.X), span(a.Z, b.Z))
		towards := func(from, to int32) (int32, int32) {
			if to < from {
				return from - int32(side), from
			}
			return from, from + int32(side)
		}
		lo.X, hi.X = towards(a.X, b.X)
		lo.Z, hi.Z = towards(a.Z, b.Z)
		lo.Y, hi.Y = a.Y, a.Y+int32(side/2)
		has = func(p Pos) bool {
			// How many rings in from the edge of the base, less the rings the layer has already given up.
			in := min(int(p.X-lo.X), int(hi.X-p.X), int(p.Z-lo.Z), int(hi.Z-p.Z)) - int(p.Y-a.Y)
			return in >= 0 && (!s.Hollow || in < t)
		}
	default:
		err = errors.New("there is no such shape")
	}
	return
}

// roundBody is shapeBody for the shapes around the centre A, which all use one measure of roundness.
func roundBody(s Shape, t int) (lo, hi Pos, has func(Pos) bool, err error) {
	a, b := s.A, s.B
	ball := s.Kind == "sphere" || s.Kind == "dome"
	dx, dy, dz := float64(b.X)-float64(a.X), float64(b.Y)-float64(a.Y), float64(b.Z)-float64(a.Z)
	if !ball {
		dy = 0
	}
	radius := math.Round(math.Sqrt(dx*dx + dy*dy + dz*dz))
	if 2*radius+1 > maxSide || s.Kind == "cylinder" && span(a.Y, b.Y) >= maxSide {
		return lo, hi, nil, errTooLong
	}
	r := int(radius)
	lo, hi = Pos{a.X - int32(r), a.Y, a.Z - int32(r)}, Pos{a.X + int32(r), a.Y, a.Z + int32(r)}
	switch s.Kind {
	case "cylinder":
		lo.Y, hi.Y = min(a.Y, b.Y), max(a.Y, b.Y)
	case "sphere":
		lo.Y, hi.Y = a.Y-int32(r), a.Y+int32(r)
	case "dome":
		hi.Y = a.Y + int32(r)
	}
	inside := func(x, y, z int) bool { return x*x+y*y+z*z <= r*r+r }
	has = func(p Pos) bool {
		x, y, z := int(p.X-a.X), int(p.Y-a.Y), int(p.Z-a.Z)
		if !ball {
			y = 0
		}
		if !inside(x, y, z) {
			return false
		}
		// The shell is what has the outside within t blocks in a straight line, so it has no holes.
		return !s.Hollow || !inside(abs(x)+t, y, z) || !inside(x, y, abs(z)+t) || ball && !inside(x, abs(y)+t, z)
	}
	return
}

// ShapeStates turns the stairs blocks of a "stairs" or "roof" shape so that they climb the way the
// shape does. It is nil for every other block and shape. The ridge of a roof of odd width has a slope
// on both sides, so its stairs face like the lower side's.
func ShapeStates(s Shape, p Pos, block string) map[string]any {
	if !strings.HasSuffix(block, "_stairs") {
		return nil
	}
	x := alongX(s)
	up := true // climbs towards the higher coordinate
	switch s.Kind {
	case "stairs":
		if x {
			up = s.B.X >= s.A.X
		} else {
			up = s.B.Z >= s.A.Z
		}
	case "roof":
		x = !x // the slopes climb across the ridge
		c, from, to := p.Z, s.A.Z, s.B.Z
		if x {
			c, from, to = p.X, s.A.X, s.B.X
		}
		up = c-min(from, to) <= max(from, to)-c
	default:
		return nil
	}
	dir := int32(0) // 0 east, 1 west, 2 south, 3 north
	if !x {
		dir = 2
	}
	if !up {
		dir++
	}
	return map[string]any{"weirdo_direction": dir, "upside_down_bit": false, "minecraft:corner": "none"}
}
