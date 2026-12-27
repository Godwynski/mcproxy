package hack

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
	"mcproxy/internal/xray"
)

// From points and options to the cells that AutoBuild gets.

const (
	toolLiveVolume = 16_384 // cells around a shape that is worked out again while the player aims
	toolLiveClip   = 4096   // cells of a copy that follows the aim in full
	toolLevelClear = 5      // how far Level clears above the floor when nothing else is said
)

type toolPlan struct {
	cells  []mcstructure.Cell // the design, to save by name
	job    []mcstructure.Cell // what is left to do and can be done
	lo, hi mcstructure.Pos

	blocks, done int // cells to place, and cells that are right already
	breaks       int // blocks that go, in the way or to be cleared
	replace      bool
	terrain      bool
	materials    []mcstructure.MaterialSummary
	warnings     []string
	rough        bool // only the outline: the rest comes with the last point
	err          error
}

type toolKey struct {
	a, b  toolPoint
	two   bool
	tool  string
	rev   int
	rough bool
}

type blockReader func(mcstructure.Pos) (name string, states map[string]any, loaded bool)

func worldBlocks(w *World) blockReader {
	if w.BlockIDAt == nil {
		return func(p mcstructure.Pos) (string, map[string]any, bool) { return w.BlockState(p.X, p.Y, p.Z) }
	}
	return func(p mcstructure.Pos) (string, map[string]any, bool) {
		rid, loaded := w.BlockIDAt(p.X, p.Y, p.Z)
		if !loaded {
			return "", nil, false
		}
		name, states, known := mcstructure.VanillaState(rid)
		if !known {
			if name, known = xray.BlockName(rid); !known {
				name = "minecraft:unknown"
			}
		}
		return name, states, true
	}
}

// toolGrid shows the world the way AutoBuild's digging sees it, once the cells in gone are dug.
type toolGrid struct {
	at   blockReader
	gone map[mcstructure.Pos]bool
	seen map[string]miner.Class // by block name
}

func (g toolGrid) Class(p miner.Pos) miner.Class {
	name, _, loaded := g.at(mcstructure.Pos(p))
	if !loaded {
		return miner.Unknown
	}
	c, ok := g.seen[name]
	if !ok {
		switch {
		case builderWater(name) || strings.HasSuffix(name, "lava"):
			c = miner.Lava
		case builderHazard(name):
			c = miner.Avoid
		default:
			c = miner.Classify(name)
		}
		g.seen[name] = c
	}
	if c == miner.Falling && g.gone[mcstructure.Pos(p)] {
		return miner.Solid // it is taken away first
	}
	return c
}

func (g toolGrid) BreakTicks(miner.Pos) int { return 0 }

// canDig reports whether AutoBuild will break the block at p, so that a job never waits for one it leaves.
func (g toolGrid) canDig(p mcstructure.Pos, name string) bool {
	return !mcstructure.IsInteractiveBlock(name) && !builderStorageBlock(name) && miner.SafeToDig(g, miner.Pos(p))
}

func cellBounds(cells []mcstructure.Cell) (lo, hi mcstructure.Pos) {
	if len(cells) == 0 {
		return
	}
	lo, hi = cells[0].Pos, cells[0].Pos
	for _, c := range cells {
		lo = mcstructure.Pos{X: min(lo.X, c.Pos.X), Y: min(lo.Y, c.Pos.Y), Z: min(lo.Z, c.Pos.Z)}
		hi = mcstructure.Pos{X: max(hi.X, c.Pos.X), Y: max(hi.Y, c.Pos.Y), Z: max(hi.Z, c.Pos.Z)}
	}
	return lo, hi
}

func sizeText(lo, hi mcstructure.Pos) string {
	return fmt.Sprintf("%d x %d x %d", hi.X-lo.X+1, hi.Y-lo.Y+1, hi.Z-lo.Z+1)
}

// follow keeps the plan in step with the points, the aim, the options and the world. It works a plan out
// only when one of them changed, and never spends more than a tenth of the time on it.
func (m *BuildTool) follow(w *World) {
	a, b := m.a, m.b
	m.ghost = false
	if one := toolNeedsOnePoint(m.tool); a == nil && one || a != nil && b == nil && !one {
		m.ghost = true
		if p, hit := m.aimed(w); !one {
			b = &p
		} else if hit {
			a = &p
		}
	}
	if a == nil || m.building() || w.Self.Dead {
		m.planned = false
		return
	}
	key := toolKey{a: *a, tool: m.tool, rev: m.rev}
	if b != nil {
		key.b, key.two = *b, true
	}
	key.rough = m.ghost && m.tooBigToFollow(*a, b)
	if m.tick < m.replan || m.planned && key == m.planKey && (!m.stale || m.replan > m.lastPlan+1) {
		return
	}
	started := time.Now()
	if key.rough {
		m.plan = m.roughPlan(*a, b)
	} else {
		m.plan = m.makePlan(w, *a, b)
	}
	m.planned, m.planKey, m.stale = true, key, false
	m.replanned++
	m.lastPlan = m.tick
	m.replan = m.tick + uint64(time.Since(started)/(5*time.Millisecond))
}

// shapeAt is the shape between the points with the options.
func (m *BuildTool) shapeAt(a, b toolPoint) mcstructure.Shape {
	s := mcstructure.Shape{Kind: m.tool, A: a.beside, B: b.beside, Hollow: m.opts.Hollow, Thickness: m.opts.Thickness}
	if m.opts.Inside {
		s.A, s.B = a.block, b.block
	}
	if m.opts.Height > 0 && (m.tool == "wall" || m.tool == "box" || m.tool == "cylinder") {
		s.B.Y = s.A.Y + int32(m.opts.Height) - 1
	}
	return s
}

func (m *BuildTool) pasteAt(a toolPoint) mcstructure.Pos {
	if m.opts.Inside {
		return a.block
	}
	return a.beside
}

// levelBox is the box Level works in, and its floor.
func (m *BuildTool) levelBox(a, b mcstructure.Pos) (lo, hi mcstructure.Pos, floor int32) {
	floor = a.Y
	if m.opts.Level != nil {
		floor = *m.opts.Level
	}
	up := int32(m.opts.Height)
	if up == 0 {
		up = toolLevelClear
	}
	a.Y, b.Y = min(a.Y, b.Y, floor), max(a.Y, b.Y, floor+up)
	return a, b, floor
}

// roughBounds is a box that holds the plan before turning and repeating it.
func (m *BuildTool) roughBounds(a toolPoint, b *toolPoint) (lo, hi mcstructure.Pos) {
	switch {
	case m.tool == toolPaste:
		lo, hi = cellBounds(m.clip)
		at := m.pasteAt(a)
		return addPos(lo, at), addPos(hi, at)
	case m.tool == toolExtend || b == nil:
		return a.block, a.block
	case !toolIsShape(m.tool):
		p, q := a.block, b.block
		if m.tool == toolLevel {
			p, q, _ = m.levelBox(p, q)
		}
		return cellBounds([]mcstructure.Cell{{Pos: p}, {Pos: q}})
	}
	s := m.shapeAt(a, *b)
	lo, hi = cellBounds([]mcstructure.Cell{{Pos: s.A}, {Pos: s.B}})
	switch m.tool {
	case "circle", "cylinder", "sphere", "dome":
		r := max(absInt32(s.B.X-s.A.X), absInt32(s.B.Z-s.A.Z))
		if m.tool == "sphere" || m.tool == "dome" {
			r = max(r, absInt32(s.B.Y-s.A.Y))
			lo.Y, hi.Y = s.A.Y, s.A.Y+r
			if m.tool == "sphere" {
				lo.Y = s.A.Y - r
			}
		}
		lo.X, lo.Z, hi.X, hi.Z = s.A.X-r, s.A.Z-r, s.A.X+r, s.A.Z+r
	}
	return lo, hi
}

func (m *BuildTool) tooBigToFollow(a toolPoint, b *toolPoint) bool {
	if m.tool == toolPaste {
		return len(m.clip) > toolLiveClip
	}
	lo, hi := m.roughBounds(a, b)
	volume := int64(hi.X-lo.X+1) * int64(hi.Y-lo.Y+1) * int64(hi.Z-lo.Z+1)
	copies := int64(max(m.opts.RepeatTimes, 1))
	if m.opts.Symmetry != "none" {
		copies *= 4
	}
	return volume*copies > toolLiveVolume
}

func (m *BuildTool) roughPlan(a toolPoint, b *toolPoint) toolPlan {
	lo, hi := m.roughBounds(a, b)
	return toolPlan{lo: lo, hi: hi, rough: true}
}

func (m *BuildTool) makePlan(w *World, a toolPoint, b *toolPoint) toolPlan {
	cells, dig, err := m.design(w, a, b)
	if err != nil {
		p := m.roughPlan(a, b)
		p.err = err
		return p
	}
	return finishPlan(w, cells, dig || m.opts.Clear)
}

// design turns the points into the wanted cells. dig is true for tools that break blocks by nature.
func (m *BuildTool) design(w *World, a toolPoint, b *toolPoint) (cells []mcstructure.Cell, dig bool, err error) {
	at := worldBlocks(w)
	if b == nil && !toolNeedsOnePoint(m.tool) {
		return nil, false, errors.New("set the second point")
	}
	target := m.opts.To
	if target == "" {
		target = m.block.name
	}
	switch m.tool {
	case toolExtend:
		cells = mcstructure.ExtendCells(a.block, a.face, m.opts.Limit, at)
		if len(cells) == 0 {
			return nil, false, errors.New("nothing can grow from that side")
		}
		return cells, false, nil
	case toolCopy:
		cells, _, err = mcstructure.CopyCells(a.block, b.block, at)
		return cells, false, err
	case toolReplace:
		from := m.opts.From
		if from == "" {
			from, _, _ = at(a.block)
		}
		if isAirBlock(from) || mcstructure.Fluid(from) != "" {
			return nil, true, errors.New("choose the block to replace")
		}
		if target == "" {
			return nil, true, errors.New("hold the new block or choose one")
		}
		if cells, err = mcstructure.ReplaceCells(a.block, b.block, from, target, at); err == nil && len(cells) == 0 {
			err = fmt.Errorf("there is no %s between the points", plainName(from))
		}
		return cells, true, err
	case toolLevel:
		if target == "" {
			return nil, true, errors.New("hold the block for the floor or choose one")
		}
		lo, hi, floor := m.levelBox(a.block, b.block)
		if cells, err = mcstructure.LevelCells(lo, hi, floor, target, at); err == nil && len(cells) == 0 {
			err = errors.New("it is level already")
		}
		return cells, true, err
	case toolPaste:
		if len(m.clip) == 0 {
			return nil, false, errors.New("nothing is copied yet")
		}
		to := m.pasteAt(a)
		cells = make([]mcstructure.Cell, 0, len(m.clip))
		for _, c := range m.clip {
			if m.opts.Clear || !isAirBlock(c.Name) {
				c.Pos = addPos(c.Pos, to)
				cells = append(cells, c)
			}
		}
		cells, err = m.arrange(cells, to)
		return cells, false, err
	}
	if m.block.name == "" && len(m.opts.Mix) == 0 {
		return nil, false, errors.New("hold the block to build with")
	}
	shape := m.shapeAt(a, *b)
	spots, err := mcstructure.ShapeCells(shape)
	if err != nil {
		return nil, false, err
	}
	lo, hi := shape.A.Y, shape.A.Y
	for _, p := range spots {
		lo, hi = min(lo, p.Y), max(hi, p.Y)
	}
	cells = make([]mcstructure.Cell, len(spots))
	for i, p := range spots {
		block := m.block
		if len(m.opts.Mix) > 0 {
			part := mcstructure.MixPart{}
			if m.opts.Gradient {
				part = mcstructure.Gradient(m.opts.Mix, lo, hi, uint64(m.opts.Seed), p)
			} else {
				part = mcstructure.Mix(m.opts.Mix, uint64(m.opts.Seed), p)
			}
			block = toolBlock{part.Name, part.States}
		}
		if climb := mcstructure.ShapeStates(shape, p, block.name); climb != nil {
			block.states = climb
		}
		cells[i] = mcstructure.Cell{Pos: p, Name: block.name, States: block.states}
	}
	cells, err = m.arrange(cells, shape.A)
	return cells, false, err
}

// arrange turns, mirrors, multiplies and repeats the cells.
func (m *BuildTool) arrange(cells []mcstructure.Cell, first mcstructure.Pos) ([]mcstructure.Cell, error) {
	o, err := m.opts, error(nil)
	if o.Rotation != 0 || o.Mirror != "none" {
		cells = mcstructure.TurnCells(cells, first, o.Rotation, o.Mirror)
	}
	middle := first
	if o.Middle != nil {
		middle = *o.Middle
	}
	switch o.Symmetry {
	case "none":
	case "radial":
		cells, err = mcstructure.RadialCells(cells, middle)
	default:
		cells, err = mcstructure.MirrorCells(cells, middle, o.Symmetry)
	}
	if err == nil && o.RepeatTimes > 1 {
		cells, err = mcstructure.RepeatCells(cells, o.RepeatStep, o.RepeatTimes)
	}
	return cells, err
}

// finishPlan compares the wanted cells with the world. Cells that AutoBuild could never finish are left
// out of the job and counted in the warnings: something else stands there and must not go, or it cannot
// be broken safely.
func finishPlan(w *World, cells []mcstructure.Cell, dig bool) toolPlan {
	p := toolPlan{cells: cells}
	p.lo, p.hi = cellBounds(cells)
	low, high, _ := buildRange(w.Self.Dimension)
	at := worldBlocks(w)
	type palette struct {
		name   string
		states uintptr
	}
	known := map[palette]mcstructure.PlacedBlock{}
	grid := toolGrid{at: at, gone: map[mcstructure.Pos]bool{}, seen: map[string]miner.Class{}}
	type meeting struct {
		wanted palette
		found  uint32
	}
	met := map[meeting]builderCellState{} // the answer is the same for every like cell
	var digs []mcstructure.Cell
	need, sample := map[string]int{}, map[string]mcstructure.PlacedBlock{}
	taken, kept, unloaded, outside, byHand, falling := 0, 0, 0, 0, 0, false
	accept := func(c mcstructure.Cell, items int) {
		p.job = append(p.job, c)
		if isAirBlock(c.Name) {
			p.terrain = true
			return
		}
		p.blocks++
		if block := known[palette{c.Name, reflect.ValueOf(c.States).Pointer()}]; block.ItemName != "" {
			need[block.ItemName] += items
			sample[block.ItemName] = block
		}
	}
	for _, c := range cells {
		if c.Pos.Y < low || c.Pos.Y > high {
			outside++
			continue
		}
		found, foundStates, loaded := at(c.Pos)
		empty := loaded && mcstructure.IsReplaceableBlock(found)
		if isAirBlock(c.Name) {
			switch {
			case !loaded:
				unloaded++
				accept(c, 0)
			case !empty:
				digs = append(digs, c)
				grid.gone[c.Pos] = true
			}
			continue
		}
		key := palette{c.Name, reflect.ValueOf(c.States).Pointer()}
		block, ok := known[key]
		if !ok {
			block = mcstructure.PlacedBlock{Name: c.Name, States: c.States, ExactHash: mcstructure.HashBlockState(c.Name, c.States)}
			var skip bool
			if block.ItemName, block.AltItems, block.DoublePlace, skip = mcstructure.ResolveSurvivalItem(c.Name, c.States); skip {
				block.ItemName = ""
			}
			known[key] = block
			falling = falling || miner.Classify(c.Name) == miner.Falling
		}
		if block.ItemName == "" && c.States["upper_block_bit"] == nil && c.States["head_piece_bit"] == nil {
			byHand++
			continue
		}
		if !loaded {
			unloaded++
			p.replace = p.replace || dig // what stands there may have to go, or the job would never end
			accept(c, block.Items())
			continue
		}
		if empty {
			accept(c, block.Items())
			continue
		}
		var rid uint32
		if w.BlockIDAt != nil {
			rid, _ = w.BlockIDAt(c.Pos.X, c.Pos.Y, c.Pos.Z)
		} else {
			rid = mcstructure.HashBlockState(found, foundStates)
		}
		state, ok := met[meeting{key, rid}]
		if !ok {
			state = classifyBuilderBlock(block, rid, found, true)
			met[meeting{key, rid}] = state
		}
		switch state {
		case cellDone:
			p.done++
		case cellNeedsMore:
			accept(c, block.ItemsLeft(rid))
		case cellEmpty:
			accept(c, block.Items())
		default:
			if !dig {
				taken++
				continue
			}
			digs = append(digs, c)
			grid.gone[c.Pos] = true
		}
	}
	for _, c := range digs {
		if name, _, _ := at(c.Pos); !grid.canDig(c.Pos, name) {
			kept++
			continue
		}
		p.breaks++
		items := 0
		if !isAirBlock(c.Name) {
			p.replace = true
			items = known[palette{c.Name, reflect.ValueOf(c.States).Pointer()}].Items()
		}
		accept(c, items)
	}
	p.materials = carriedFor(w, need, sample)
	warn := func(n int, text string) {
		if n > 0 {
			p.warnings = append(p.warnings, Count(n, "place")+" "+text)
		}
	}
	warn(taken, "left out because another block is there. Turn on breaking what is in the way to use them too.")
	warn(kept, "left alone: a chest, door or the like, or water, lava or loose sand is beside it.")
	warn(unloaded, "too far away to check yet.")
	warn(outside, "above or below the world and left out.")
	warn(byHand, "left out because that block cannot be placed by hand, such as water.")
	if falling {
		p.warnings = append(p.warnings, "Sand, gravel and concrete powder fall where nothing is below them.")
	}
	return p
}

// carriedFor compares what a plan takes with what the player carries.
func carriedFor(w *World, need map[string]int, sample map[string]mcstructure.PlacedBlock) []mcstructure.MaterialSummary {
	out := []mcstructure.MaterialSummary{}
	boxed := map[string]int{}
	if len(need) > 0 {
		boxed = boxedItems(w)
	}
	for item, n := range need {
		row := mcstructure.MaterialSummary{ItemName: item, Needed: n, StackSize: mcstructure.StackSizeOr64(item)}
		for _, stack := range w.Inventory {
			if stack.Stack.Count > 0 && (w.ItemName(stack) == item || builderStackMatches(w, stack, sample[item])) {
				row.Have += int(stack.Stack.Count)
			}
		}
		row.Missing = max(0, n-row.Have)
		row.Boxed = min(row.Missing, boxed[item])
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemName < out[j].ItemName })
	return out
}
