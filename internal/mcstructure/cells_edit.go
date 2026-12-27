package mcstructure

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// TurnCells mirrors the cells ("x", "z" or "none") and then turns them clockwise about pivot, blocks
// facing along.
func TurnCells(cells []Cell, pivot Pos, rotation int, mirror string) []Cell {
	rot, mir := NormalizeRotation(rotation), NormalizeMirror(mirror)
	out := make([]Cell, len(cells))
	type look struct {
		name   string
		states uintptr
	}
	turned := map[look]map[string]any{} // cells of a shape share their states: turn those once
	for i, c := range cells {
		key := look{c.Name, reflect.ValueOf(c.States).Pointer()}
		states, ok := turned[key]
		if !ok {
			states = transformStates(c.Name, c.States, rot, mir)
			turned[key] = states
		}
		x, z := transformVecXZ(c.Pos.X-pivot.X, c.Pos.Z-pivot.Z, rot, mir)
		out[i] = Cell{Pos: Pos{pivot.X + x, c.Pos.Y, pivot.Z + z}, Name: c.Name, States: states}
	}
	return out
}

// uniqueCells joins the groups, keeping the first cell of every place.
func uniqueCells(groups ...[]Cell) []Cell {
	var out []Cell
	seen := map[Pos]bool{}
	for _, group := range groups {
		for _, c := range group {
			if !seen[c.Pos] {
				seen[c.Pos] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// RepeatCells gives times copies in all, the first where the cells are and each next one step further.
func RepeatCells(cells []Cell, step Pos, times int) ([]Cell, error) {
	if times < 1 {
		return nil, errors.New("repeat it at least once")
	}
	if times > maxCells || int64(len(cells))*int64(times) > maxCells {
		return nil, errTooMany
	}
	copies := make([][]Cell, times)
	for i := range copies {
		moved := make([]Cell, len(cells))
		for j, c := range cells {
			c.Pos = Pos{c.Pos.X + step.X*int32(i), c.Pos.Y + step.Y*int32(i), c.Pos.Z + step.Z*int32(i)}
			moved[j] = c
		}
		copies[i] = moved
	}
	return uniqueCells(copies...), nil
}

// MirrorCells gives the cells and their mirror images through pivot along "x", "z" or "both".
func MirrorCells(cells []Cell, pivot Pos, axis string) ([]Cell, error) {
	n := 2
	switch axis {
	case "x", "z":
	case "both":
		n = 4
	default:
		return nil, errors.New("choose which way to mirror: x, z or both")
	}
	if len(cells) > maxCells/n {
		return nil, errTooMany
	}
	if n == 2 {
		return uniqueCells(cells, TurnCells(cells, pivot, 0, axis)), nil
	}
	return uniqueCells(cells, TurnCells(cells, pivot, 0, "x"), TurnCells(cells, pivot, 0, "z"), TurnCells(cells, pivot, 180, "none")), nil
}

// RadialCells gives the cells at all four quarter turns about pivot.
func RadialCells(cells []Cell, pivot Pos) ([]Cell, error) {
	if len(cells) > maxCells/4 {
		return nil, errTooMany
	}
	return uniqueCells(cells, TurnCells(cells, pivot, 90, "none"), TurnCells(cells, pivot, 180, "none"), TurnCells(cells, pivot, 270, "none")), nil
}

// faceSteps are the neighbours by clicked face: down, up, north, south, west, east.
var faceSteps = [6]Pos{{Y: -1}, {Y: 1}, {Z: -1}, {Z: 1}, {X: -1}, {X: 1}}

// ExtendCells is the builder's wand: it follows the flat patch of blocks like the one at from whose side
// "face" is free, and gives the free cells in front of it, nearest first, at most limit of them.
func ExtendCells(from Pos, face int32, limit int, blockAt func(Pos) (name string, states map[string]any, loaded bool)) []Cell {
	name, states, loaded := blockAt(from)
	if !loaded || face < 0 || face > 5 || limit <= 0 || isAirName(strings.TrimPrefix(name, "minecraft:")) || isPair(name) {
		return nil
	}
	states = normalizeStates(states)
	like := func(p Pos) bool {
		got, gotStates, ok := blockAt(p)
		if !ok || got != name {
			return false
		}
		gotStates = normalizeStates(gotStates)
		for k, v := range states {
			if chosen(name, k) && stateValueKey(gotStates[k]) != stateValueKey(v) {
				return false
			}
		}
		return true
	}
	front := faceSteps[face]
	add := func(a, b Pos) Pos { return Pos{a.X + b.X, a.Y + b.Y, a.Z + b.Z} }
	var out []Cell
	seen := map[Pos]bool{from: true}
	for queue := []Pos{from}; len(queue) > 0 && len(out) < min(limit, maxCells); queue = queue[1:] {
		at := queue[0]
		free := add(at, front)
		if got, _, ok := blockAt(free); !ok || !IsReplaceableBlock(got) {
			continue
		}
		out = append(out, Cell{Pos: free, Name: name, States: states})
		for _, side := range faceSteps {
			next := add(at, side)
			if side.X*front.X+side.Y*front.Y+side.Z*front.Z == 0 && !seen[next] {
				seen[next] = true
				if like(next) {
					queue = append(queue, next)
				}
			}
		}
	}
	return out
}

var errNotLoaded = errors.New("part of the area is not loaded yet, go closer and try again")

// knownBlock is the full name of a block of this version.
func knownBlock(name string) (string, error) {
	full := normalizeBlockName(name)
	if len(vanillaByName()[full]) == 0 {
		return "", fmt.Errorf("there is no block called %q", strings.TrimPrefix(name, "minecraft:"))
	}
	return full, nil
}

// scanBox visits every loaded cell of the box from the bottom up until visit returns false, and counts
// the cells that are not loaded.
func scanBox(a, b Pos, blockAt func(Pos) (string, map[string]any, bool), visit func(p Pos, name string, states map[string]any) bool) (missing int, err error) {
	lo, hi, err := sides(a, b)
	if err != nil {
		return 0, err
	}
	if (span(lo.X, hi.X)+1)*(span(lo.Y, hi.Y)+1)*(span(lo.Z, hi.Z)+1) > maxLook {
		return 0, errTooWide
	}
	// Like blocks share their states, so that a big area takes no longer than it must. The raw map stays
	// referenced: its address is the key.
	type looks struct{ raw, clean map[string]any }
	seen := map[uintptr]looks{}
	for y := int(lo.Y); y <= int(hi.Y); y++ {
		for z := int(lo.Z); z <= int(hi.Z); z++ {
			for x := int(lo.X); x <= int(hi.X); x++ {
				p := Pos{int32(x), int32(y), int32(z)}
				name, states, loaded := blockAt(p)
				if !loaded {
					missing++
					continue
				}
				key := reflect.ValueOf(states).Pointer()
				look, ok := seen[key]
				if !ok {
					look = looks{states, normalizeStates(states)}
					seen[key] = look
				}
				if !visit(p, normalizeBlockName(name), look.clean) {
					return missing, nil
				}
			}
		}
	}
	return missing, nil
}

// changedCells collects the cells that change gives a new block, and refuses a box not fully loaded.
func changedCells(a, b Pos, blockAt func(Pos) (string, map[string]any, bool), change func(p Pos, name string, states map[string]any) (Cell, bool)) ([]Cell, error) {
	var out []Cell
	missing, err := scanBox(a, b, blockAt, func(p Pos, name string, states map[string]any) bool {
		if c, ok := change(p, name, states); ok {
			out = append(out, c)
		}
		return len(out) <= maxCells
	})
	switch {
	case err != nil:
		return nil, err
	case len(out) > maxCells:
		return nil, errTooMany
	case missing > 0:
		return nil, errNotLoaded
	}
	return out, nil
}

// ReplaceCells turns every block "from" in the box into "to", which keeps the states it also has: the
// way stairs face, the half of a slab, the axis of a log.
func ReplaceCells(min, max Pos, from, to string, blockAt func(Pos) (name string, states map[string]any, loaded bool)) ([]Cell, error) {
	from, err := knownBlock(from)
	if err != nil {
		return nil, err
	}
	if to, err = knownBlock(to); err != nil {
		return nil, err
	}
	kept := map[uintptr]map[string]any{} // scanBox gives like blocks one map
	return changedCells(min, max, blockAt, func(p Pos, name string, states map[string]any) (Cell, bool) {
		if name != from || from == to {
			return Cell{}, false
		}
		key := reflect.ValueOf(states).Pointer()
		out, ok := kept[key]
		if !ok {
			_, out = UpgradeBlockState(to, states)
			out = normalizeStates(out)
			kept[key] = out
		}
		return Cell{Pos: p, Name: to, States: out}, true
	})
}

// CopyCells reads the box out of the world, air included. missing counts the cells that are not loaded
// and so are not in the copy.
func CopyCells(min, max Pos, blockAt func(Pos) (name string, states map[string]any, loaded bool)) (cells []Cell, missing int, err error) {
	lo, hi, err := sides(min, max)
	if err != nil {
		return nil, 0, err
	}
	if (span(lo.X, hi.X)+1)*(span(lo.Y, hi.Y)+1)*(span(lo.Z, hi.Z)+1) > maxCells {
		return nil, 0, errTooMany
	}
	missing, err = scanBox(lo, hi, blockAt, func(p Pos, name string, states map[string]any) bool {
		cells = append(cells, Cell{Pos: p, Name: name, States: states})
		return true
	})
	return cells, missing, err
}

// LevelCells clears the box above floorY and fills it with "fill" at and below floorY where there is
// only air, a liquid or a plant. Blocks that hold items are left standing, so nothing spills.
func LevelCells(min, max Pos, floorY int32, fill string, blockAt func(Pos) (name string, states map[string]any, loaded bool)) ([]Cell, error) {
	fill, err := knownBlock(fill)
	if err != nil {
		return nil, err
	}
	_, fillStates := UpgradeBlockState(fill, nil)
	fillStates = normalizeStates(fillStates)
	return changedCells(min, max, blockAt, func(p Pos, name string, _ map[string]any) (Cell, bool) {
		base := strings.TrimPrefix(name, "minecraft:")
		if p.Y > floorY {
			return Cell{Pos: p, Name: "minecraft:air"}, !isAirName(base) && !holdsItems(base) && base != "bedrock"
		}
		open := isAirName(base) || Fluid(name) != "" || IsReplaceableBlock(name) || isPlant(base)
		return Cell{Pos: p, Name: fill, States: fillStates}, open
	})
}

func holdsItems(base string) bool {
	switch base {
	case "barrel", "hopper", "dispenser", "dropper", "crafter", "furnace", "lit_furnace", "blast_furnace",
		"lit_blast_furnace", "smoker", "lit_smoker", "brewing_stand", "jukebox", "lectern", "decorated_pot",
		"chiseled_bookshelf", "campfire", "soul_campfire", "frame", "glow_frame":
		return true
	}
	return strings.HasSuffix(base, "chest") || strings.HasSuffix(base, "shulker_box") || strings.HasSuffix(base, "_shelf")
}

func isPlant(base string) bool {
	switch base {
	case "short_grass", "tall_grass", "short_dry_grass", "tall_dry_grass", "bush", "firefly_bush", "leaf_litter",
		"wildflowers", "pink_petals", "dandelion", "poppy", "blue_orchid", "allium", "azure_bluet", "oxeye_daisy",
		"cornflower", "lily_of_the_valley", "wither_rose", "torchflower", "sunflower", "lilac", "rose_bush", "peony",
		"brown_mushroom", "red_mushroom", "sweet_berry_bush", "kelp", "waterlily", "reeds", "large_fern":
		return true
	}
	return strings.HasSuffix(base, "_tulip") || strings.HasSuffix(base, "_sapling")
}
