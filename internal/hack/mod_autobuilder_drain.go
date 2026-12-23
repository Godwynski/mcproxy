package hack

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	builderInWater     = "You stand in water. Step onto dry ground"
	builderSpringMax   = 8   // sources that touch each other; more are a pond, and that stays
	builderSpringTries = 3   // clicks on one source before the player is asked to take it away
	builderBridges     = 128 // stones and walks on the way to the last supports before the player is asked
	builderBridgeTries = 3   // to one support
	builderRefillWait  = 45  // ticks for water to run to where a support was: 5 for a block, 7 blocks at most
	builderDrainWait   = 80  // ticks for running water to dry up once its source is closed
)

// builderDrain is the work on water that runs over the site, see stopWater.
type builderDrain struct {
	spring *mcstructure.Pos // a source that the plan's own block closes, out of turn
	until  uint64           // until when the water gets to run off
	next   uint64           // when to look for water again
	tries  map[mcstructure.Pos]int
	walks  map[mcstructure.Pos]int // to a place near each source
	dug    *mcstructure.Pos        // a support that is being taken out of the water
	settle uint64                  // until when the water runs to where that stood

	home    *miner.Pos              // on the dry land that the last supports lead to
	goal    *mcstructure.Pos        // the one of them that a bridge is being laid to
	failed  map[mcstructure.Pos]int // bridges to each that led nowhere
	reused  int                     // blocks placed when the supports were last taken back to be used again, and one
	bridges int                     // stones laid, and walks to lay them, to get to those
	daring  bool                    // the water will run over all land near them: from there then, while it is dry
	air     int                     // ticks that the clean-up waited for the player to land
	left    int                     // supports still there when it last ran out of ideas
	leaned  [2]mcstructure.Pos      // where the player last leaned over an edge from, and for a step where
}

func (b *AutoBuilder) wet(w *World, pos mcstructure.Pos) bool {
	_, _, name := b.blockInfoAt(w, pos)
	return mcstructure.Fluid(name) == "water"
}

// waterInTheWay names the source of the water that keeps the player from the ground around one of targets, if
// water does; without targets, of any water the player could walk into. Where the source is out of sight it
// names the water itself.
func (b *AutoBuilder) waterInTheWay(w *World, targets ...mcstructure.Pos) (source mcstructure.Pos, found bool) {
	start := standCell(w, w.Self.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	near := func(cells []miner.Pos, target mcstructure.Pos) bool {
		return slices.ContainsFunc(cells, func(p miner.Pos) bool { return absInt32(p.X-target.X) <= 3 && absInt32(p.Z-target.Z) <= 3 })
	}
	grid := builderWalkGrid{builder: b, world: w, steps: b.travelLimit()}
	cells, dry := grid.flood([]miner.Pos{start}, builderFloodCells)
	cut := slices.DeleteFunc(slices.Clone(targets), func(target mcstructure.Pos) bool { return near(cells, target) })
	if len(targets) > 0 && len(cut) == 0 {
		return source, false
	}
	grid.wade = true
	at := func(p miner.Pos) mcstructure.Pos { return mcstructure.Pos(p) }
	for {
		cells, _ = grid.flood([]miner.Pos{start}, builderFloodCells)
		if len(targets) == 0 || slices.ContainsFunc(cut, func(target mcstructure.Pos) bool { return near(cells, target) }) {
			break
		}
		if grid.over {
			return source, false
		}
		grid.over, at = true, under // from higher up
	}
	first := slices.IndexFunc(cells, func(p miner.Pos) bool { // a pool of the build may come before it
		return !dry[p] && b.wet(w, at(p)) && b.plannedFluid(w, at(p)) == ""
	})
	if first < 0 {
		return source, false
	}
	return b.springOf(w, at(cells[first]))
}

func under(p miner.Pos) mcstructure.Pos { return beside(mcstructure.Pos(p), mcstructure.Pos{Y: -1}) }

// springOf follows the water at from up to its source. It finds nothing where the plan has that water.
func (b *AutoBuilder) springOf(w *World, from mcstructure.Pos) (source mcstructure.Pos, found bool) {
	stream, seen := []mcstructure.Pos{from}, map[mcstructure.Pos]bool{from: true}
	for i := 0; i < len(stream) && len(stream) < builderFloodCells; i++ {
		if b.sourceAt(w, stream[i]) == "water" {
			return stream[i], b.plannedFluid(w, stream[i]) == ""
		}
		for _, d := range append(mcstructure.Sides[:], mcstructure.Pos{Y: 1}) {
			if next := beside(stream[i], d); !seen[next] && (b.wet(w, next) || b.sourceAt(w, next) == "water") {
				seen[next] = true
				stream = append(stream, next)
			}
		}
	}
	return from, true
}

// closable reports whether AutoBuild may close source when the settings let it: a few sources inside the build
// area, never a pond or a river, and never the water in a block that stands there.
func (b *AutoBuilder) closable(w *World, source mcstructure.Pos) bool {
	lo, hi := b.blueprint.BoundsMin, b.blueprint.BoundsMax
	if !b.within(miner.Pos(source)) || source.Y < lo.Y || source.Y > hi.Y || !b.wet(w, source) || b.sourceAt(w, source) != "water" {
		return false
	}
	pond, seen := []mcstructure.Pos{source}, map[mcstructure.Pos]bool{source: true}
	for i := 0; i < len(pond) && len(pond) <= builderSpringMax; i++ {
		for _, d := range append(mcstructure.Sides[:], mcstructure.Pos{Y: 1}, mcstructure.Pos{Y: -1}) {
			if next := beside(pond[i], d); !seen[next] && b.sourceAt(w, next) == "water" {
				seen[next] = true
				pond = append(pond, next)
			}
		}
	}
	return len(pond) <= builderSpringMax
}

// waterNeed is what the player can do about the water in the way.
func (b *AutoBuilder) waterNeed(w *World, source mcstructure.Pos) string {
	what := fmt.Sprintf("water is in the way, coming from %d %d %d. ", source.X, source.Y, source.Z)
	switch c := b.job.Config; {
	case c.Scaffold == "":
		return what + "Take it away, or pick a Temporary support block and AutoBuild gets over it"
	case b.supportsUsed():
		return what + fmt.Sprintf("Take it away, or raise Maximum supports (now %d)", c.MaxScaffold)
	case b.climbLeft(w) == 0:
		return what + "Take it away: there is no " + plainName(c.Scaffold) + " left to get over it"
	case !c.Replace && !c.Terrain && b.closable(w, source):
		return what + "Take it away, or allow breaking conflicting blocks and AutoBuild closes it"
	}
	return what + "Take it away, or walk closer yourself"
}

// springOpen reports whether the plan's own block is on its way into a source.
func (b *AutoBuilder) springOpen(w *World) bool {
	return b.drain.spring != nil && b.sourceAt(w, *b.drain.spring) == "water"
}

// mayDrain reports whether the job may close water sources: it changes the site, like breaking blocks there.
func (b *AutoBuilder) mayDrain() bool {
	return b.job != nil && b.job.Config.automatic() && (b.job.Config.Replace || b.job.Config.Terrain)
}

// stopWater deals with water that keeps the player from the next blocks, or that they stand in. If it may, it
// closes the source: with the block that the plan has there, else with a temporary support, which takes the
// water along when it goes. Other water it crosses on temporary supports, and leaves as it was.
func (b *AutoBuilder) stopWater(ctx Ctx, w *World, p *packet.PlayerAuthInput, inIt bool) bool {
	d, n := &b.drain, b.navigator
	if b.job == nil || !b.job.Config.automatic() || b.movementOwned(w) || !inIt && (!n.nowhere || len(n.missed) == 0 && !b.cleaning) {
		return false
	}
	if d.spring != nil && !b.springOpen(w) {
		d.spring, d.until = nil, b.tick+builderDrainWait
	}
	if b.tick < d.until {
		b.activity = "Waiting for the water to run off"
		return true
	}
	if b.tick < d.next {
		return false
	}
	var source mcstructure.Pos
	found, feet := false, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	if inIt {
		source, found = b.springOf(w, mcstructure.Pos(standCell(w, feet)))
	} else {
		source, found = b.waterInTheWay(w, n.missed...)
	}
	if found && b.mayClose(w, source) && !builderCellOccupied(w, feet, source) && b.closeSpring(ctx, w, p, source) {
		b.activity = fmt.Sprintf("Closing the water source at %d %d %d", source.X, source.Y, source.Z)
		return true
	}
	if found && !inIt && b.stepTo(ctx, w, p, around(n.missed...)) {
		b.activity = fmt.Sprintf("Making a way over the water from %d %d %d", source.X, source.Y, source.Z)
		return true
	}
	d.spring, d.next = nil, b.tick+builderPlanWait
	if found && !inIt && !b.cleaning && b.supportsUsed() && d.reused <= b.placedCount { // once for each block that got placed since
		d.reused, b.cleaning = b.placedCount+1, true
		b.addJobEvent("All supports are in use: taking them back to lay them where they are needed now.")
		return true
	}
	return false
}

func (b *AutoBuilder) mayClose(w *World, source mcstructure.Pos) bool {
	return b.mayDrain() && b.drain.tries[source] < builderSpringTries && b.closable(w, source)
}

func (b *AutoBuilder) closeSpring(ctx Ctx, w *World, p *packet.PlayerAuthInput, source mcstructure.Pos) bool {
	d := &b.drain
	if d.tries == nil {
		d.tries, d.walks = map[mcstructure.Pos]int{}, map[mcstructure.Pos]int{}
	}
	if _, planned := b.blueprint.ByPos[source]; planned {
		if d.spring == nil { // pickNextCandidate looks there next
			d.spring = &source
			d.tries[source]++
			return true
		}
		d.spring = nil // it cannot be placed from here
		return b.planMovement(w, p.Position, []mcstructure.Pos{source}, walkNear)
	}
	if !b.maySupport() {
		return false
	}
	slot, wait := b.supportSlot(ctx, w)
	if slot < 0 {
		return wait
	}
	plan, ok := b.supportPlan(w, p.Position, source, true)
	if !ok {
		b.navigator.nextPlan[walkNear] = 0
		// Near may still be out of sight. After some walks only stones lead on, or the two would pull to and fro.
		if d.walks[source] < builderSpringTries && b.planMovement(w, p.Position, []mcstructure.Pos{source}, walkNear) {
			d.walks[source]++
			return true
		}
		return b.stepTo(ctx, w, p, around(source))
	}
	if b.putSupport(ctx, w, p, source, plan, slot) && b.swapSettle == 0 {
		d.tries[source]++
		d.until = b.tick + builderDrainWait
	}
	return true
}

// around accepts the cells from which one of targets may be in reach.
func around(targets ...mcstructure.Pos) func(miner.Pos) bool {
	return func(p miner.Pos) bool {
		return slices.ContainsFunc(targets, func(t mcstructure.Pos) bool {
			return absInt32(p.X-t.X) <= 3 && absInt32(p.Z-t.Z) <= 3 && absInt32(p.Y-t.Y) <= builderMaxReach
		})
	}
}

// stepTo puts a support into the first wet cell on the way to a cell that goal accepts, to walk on. Where no such
// way leads on, as from the top of supports two blocks high, it looks for one down onto the water.
func (b *AutoBuilder) stepTo(ctx Ctx, w *World, p *packet.PlayerAuthInput, goal func(miner.Pos) bool) bool {
	start := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	if !b.maySupport() || b.wet(w, mcstructure.Pos(start)) { // out of the water the player steps by themselves
		return false
	}
	slot, wait := b.supportSlot(ctx, w)
	if slot < 0 {
		return wait
	}
	grid := builderWalkGrid{builder: b, world: w, steps: b.travelLimit()}
	if b.cleaning { // the way must hold until the last support is gone
		grid.floods = b.floods(w)
	}
	soaked := func(at mcstructure.Pos) bool { return b.wet(w, at) || grid.Class(miner.Pos(at)) == miner.Water }
	_, dry := grid.flood([]miner.Pos{start}, builderFloodCells)
	wade := grid
	wade.wade, wade.floods = true, nil
	o := b.walkOptions(w, start, int32(b.job.Config.MaxTravel), builderFloodCells)
	noFooting, steep := o.Blocked, o.Steep
	stone := func(p miner.Pos) mcstructure.Pos { return mcstructure.Pos(p) } // where a wet cell on the way gets one
	o.Blocked = func(p miner.Pos) bool {
		at := stone(p)
		if !soaked(at) || !wade.over && noFooting(p) {
			return noFooting(p)
		}
		_, planned := b.blueprint.ByPos[at] // a stone in deeper water would be under water, one in a source ends it
		return planned || b.wet(w, beside(at, mcstructure.Pos{Y: 1})) || b.sourceAt(w, at) == "water" && !b.mayClose(w, at)
	}
	o.Steep = func(from, to miner.Pos) bool {
		return steep(from, to) || wade.over && b.wet(w, stone(to)) && b.wet(w, beside(stone(to), mcstructure.Pos{Y: -1})) // no ground to put one on
	}
	find := func() (way miner.Plan, i int, ok bool) {
		cells, _ := wade.flood([]miner.Pos{start}, builderFloodCells)
		cells = slices.DeleteFunc(cells, func(p miner.Pos) bool { return dry[p] || !goal(p) })
		way, ok = miner.PlanToAny(wade, start, miner.Pos{Z: 1}, cells, o)
		i = -1
		stones := 0
		for k, s := range way.Steps {
			if soaked(stone(s.Feet)) {
				if stones++; i < 0 {
					i = k
				}
			}
		}
		return way, i, ok && i >= 0 && !(b.cleaning && stones > b.job.Config.MaxScaffold-len(b.job.Scaffolds)) // not half a way
	}
	way, i, ok := find()
	if !ok {
		wade.over, stone = true, under
		if way, i, ok = find(); !ok {
			return false
		}
	}
	at := stone(way.Steps[i].Feet)
	if plan, ok := b.supportPlan(w, p.Position, at, false); ok {
		b.drain.leaned = [2]mcstructure.Pos{}
		return b.putSupport(ctx, w, p, at, plan, slot)
	}
	n, up := b.navigator, way.Steps[:i] // out of sight, behind the last stone: go up to it
	if i == 0 {
		dx, dz := p.Position.X()-float32(start.X)-0.5, p.Position.Z()-float32(start.Z)-0.5
		up = []miner.Step{{Feet: start}} // or below the edge that the player stands on: to the middle
		look := [2]mcstructure.Pos{mcstructure.Pos(start), at}
		if b.drain.leaned == look {
			return false
		}
		if off := dx*dx + dz*dz; off < 0.04 || !n.packets && off < 0.12 { // or close to the wall: look over the edge
			if !n.packets {
				b.usePackets(ctx, "MuMu's keys cannot step up to an edge.")
			}
			b.drain.leaned, n.lean = look, mgl32.Vec2{float32(way.Steps[0].Feet.X - start.X), float32(way.Steps[0].Feet.Z - start.Z)}.Mul(0.45)
		}
	}
	n.route, n.ref, n.lastMove, n.failures = up, p.Position, p.Tick, 0
	return true
}

// refills is how many blocks further water runs once the support at pos is gone, or -1 where none comes in.
func (b *AutoBuilder) refills(w *World, pos mcstructure.Pos) int32 {
	if b.wet(w, beside(pos, mcstructure.Pos{Y: 1})) {
		return 7
	}
	far := int32(-1)
	for _, side := range mcstructure.Sides {
		at := beside(pos, side)
		if !b.wet(w, at) {
			continue
		}
		_, rid, _ := b.blockInfoAt(w, at)
		_, states, _ := mcstructure.VanillaState(rid)
		depth, _ := states["liquid_depth"].(int32)
		far = max(far, 0, 6-depth%8) // 8 and up is falling water, as strong as a source where it lands
	}
	return far
}

// floods are the cells that water runs to once every support is gone.
func (b *AutoBuilder) floods(w *World) map[mcstructure.Pos]bool {
	gone := make([]mcstructure.Pos, 0, len(b.job.Scaffolds))
	for _, s := range b.job.Scaffolds {
		gone = append(gone, s.Pos)
	}
	return b.floodsWithout(w, gone...)
}

// floodsWithout are the cells that water runs to once these supports are gone and the others still stand.
func (b *AutoBuilder) floodsWithout(w *World, gone ...mcstructure.Pos) map[mcstructure.Pos]bool {
	far := map[mcstructure.Pos]int32{}
	var open []mcstructure.Pos
	add := func(pos mcstructure.Pos, n int32) {
		if had, ok := far[pos]; n >= 0 && (!ok || n > had) {
			far[pos] = n
			open = append(open, pos)
		}
	}
	for _, pos := range gone {
		add(pos, b.refills(w, pos))
	}
	taken := make(map[mcstructure.Pos]bool, len(gone))
	for _, pos := range gone {
		taken[pos] = true
	}
	runs := func(pos mcstructure.Pos) bool {
		_, _, name := b.blockInfoAt(w, pos)
		return taken[pos] || name != "" && !xray.StopsFluid(name, "water")
	}
	for len(open) > 0 {
		pos := open[0]
		open = open[1:]
		if below := beside(pos, mcstructure.Pos{Y: -1}); runs(below) {
			if pos.Y > b.blueprint.BoundsMin.Y-builderMaxReach {
				add(below, 7)
			}
			continue
		}
		for _, side := range mcstructure.Sides {
			if at := beside(pos, side); runs(at) {
				add(at, far[pos]-1)
			}
		}
	}
	wet := make(map[mcstructure.Pos]bool, len(far))
	for pos := range far {
		wet[pos] = true
	}
	return wet
}

// takeStones takes the supports in running water away, the one furthest from dry land first: that way the rest
// still leads there, and the player stands on it or on land while the water comes back.
func (b *AutoBuilder) takeStones(ctx Ctx, w *World, p *packet.PlayerAuthInput, floods map[mcstructure.Pos]bool) bool {
	start, n := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})), b.navigator
	if b.drain.settle == 0 { // the last blocks may have turned the water
		b.drain.settle = b.tick + builderRefillWait
		return true
	}
	grid := builderWalkGrid{builder: b, world: w, steps: b.travelLimit()}
	open, _ := builderWalkGrid{builder: b, world: w, steps: grid.steps, wade: true}.flood([]miner.Pos{start}, builderFloodCells)
	var home miner.Pos // a cell of the largest piece of dry land
	most := 0
	grid.bare = true
	if !b.drain.daring {
		grid.floods = floods
	}
	seen := map[miner.Pos]bool{}
	if h := b.drain.home; h != nil && slices.Contains(open, *h) && grid.standing(*h) { // another one each time would be a walk to and fro
		home, most, open = *h, 1, nil
	}
	for _, cell := range open {
		if seen[cell] || !grid.standing(cell) {
			continue
		}
		land, near := grid.flood([]miner.Pos{cell}, builderFloodCells)
		maps.Copy(seen, near)
		if len(land) > most {
			home, most = cell, len(land)
		}
	}
	if most == 0 {
		return false
	}
	b.drain.home = &home
	grid.bare, grid.steps = false, 3*grid.steps
	spots, _ := grid.flood([]miner.Pos{home}, 2*builderFloodCells)
	top := func(s mcstructure.Pos) miner.Pos { return miner.Pos(beside(s, mcstructure.Pos{Y: 1})) }
	var stones []mcstructure.Pos
	for _, s := range b.job.Scaffolds {
		if floods[s.Pos] && s.Confirmed && b.excavation.tries[s.Pos] < b.maxAttempts.Value && b.drain.failed[s.Pos] < builderBridgeTries {
			stones = append(stones, s.Pos)
		}
	}
	away := func(s mcstructure.Pos) int { // spots come in the order of their distance from land
		if i := slices.Index(spots, top(s)); i >= 0 {
			return i
		}
		return len(spots)
	}
	failed := b.drain.failed
	slices.SortStableFunc(stones, func(a, b mcstructure.Pos) int {
		return cmp.Or(failed[a]-failed[b], away(b)-away(a))
	})
	if g := b.drain.goal; g != nil && slices.Contains(stones, *g) { // before the stones of the bridge to it
		stones = slices.Insert(slices.DeleteFunc(stones, func(s mcstructure.Pos) bool { return s == *g }), 0, *g)
	}
	walk := func(goals []miner.Pos) bool {
		if b.cleanWalks >= builderCleanWalks || b.movementOwned(w) || !b.job.Config.automatic() ||
			!b.walkOver(grid, p.Position, goals, 2*builderFloodCells) && !b.walkTo(w, p.Position, goals, builderFloodCells) {
			return false
		}
		b.activity = "Walking to a reachable work position"
		b.cleanWalks++
		n.nextPlan[walkTouch] = w.Self.Tick + 5
		return true
	}
	if b.takeEnd(ctx, w, p, home, slices.DeleteFunc(slices.Clone(stones), func(s mcstructure.Pos) bool { return away(s) < len(spots) }), walk) {
		return true
	}
	if !slices.Contains(spots, start) { // the water has cut the player off
		if w.Self.Tick < n.nextPlan[walkTouch] || walk(spots) {
			return true
		}
		if b.bridge(ctx, w, p, func(p miner.Pos) bool { return slices.Contains(spots, p) }) {
			return true
		}
		here, _ := grid.flood([]miner.Pos{start}, builderFloodCells)
		grid.bare = true
		if i := slices.IndexFunc(here, grid.standing); i >= 0 && !slices.Contains(here, home) { // no way back: at least the supports around here
			b.drain.home, b.cleanWalks = &here[i], 0
			return true
		}
		grid.bare = false
	}
	for _, s := range stones {
		near := spots[:away(s)] // the way there does not lead over s
		if slices.Contains(near, start) && b.startExcavation(ctx, w, p, s, "scaffold") {
			b.cleanWalks = 0
			b.drain.dug = &s
			return true
		}
		if w.Self.Tick < n.nextPlan[walkTouch] {
			return true
		}
		if walk(b.reaching(w, s, start, near)) {
			return true
		}
		if b.bridge(ctx, w, p, around(s)) {
			b.drain.goal = &s
			return true
		}
		if g := b.drain.goal; g != nil && *g == s { // no way there, or no stones left for it: after the others
			if failed == nil {
				failed = map[mcstructure.Pos]int{}
			}
			failed[s]++
			b.drain.failed, b.drain.goal = failed, nil
		}
	}
	if !b.drain.daring {
		b.drain.daring, b.drain.home, b.drain.failed, b.cleanWalks = true, nil, nil, 0
		b.drain.bridges = max(b.drain.bridges, builderBridges-8) // a stone laid there comes under water again
		return true
	}
	// The player stands on the last one, in the middle of the water: down with it, one block onto the ground.
	last := beside(mcstructure.Pos(start), mcstructure.Pos{Y: -1})
	return slices.Contains(stones, last) && b.startExcavation(ctx, w, p, last, "scaffold")
}

// takeEnd takes stones that lead only over ground which floods once other supports are gone, the furthest one
// first, as long as that ground is dry. Afterwards it would take a new way over the water to get at them.
func (b *AutoBuilder) takeEnd(ctx Ctx, w *World, p *packet.PlayerAuthInput, home miner.Pos, stones []mcstructure.Pos, walk func([]miner.Pos) bool) bool {
	start := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	now := builderWalkGrid{builder: b, world: w, steps: 3 * b.travelLimit(), bare: true}
	way, _ := now.flood([]miner.Pos{home}, 2*builderFloodCells)
	if len(stones) == 0 || !slices.Contains(way, start) {
		return false
	}
	at := func(s mcstructure.Pos) int { return slices.Index(way, miner.Pos(beside(s, mcstructure.Pos{Y: 1}))) }
	stones = slices.DeleteFunc(stones, func(s mcstructure.Pos) bool { return at(s) < 0 })
	slices.SortStableFunc(stones, func(a, b mcstructure.Pos) int { return at(b) - at(a) })
	for _, s := range stones {
		then := now
		then.floods = b.floodsWithout(w, s)
		then.floods[s] = true
		left, dry := then.flood([]miner.Pos{home}, 2*builderFloodCells)
		if slices.ContainsFunc(stones, func(o mcstructure.Pos) bool { return o != s && !dry[miner.Pos(beside(o, mcstructure.Pos{Y: 1}))] }) {
			continue // it holds the water off the way to another one
		}
		if dry[start] && b.startExcavation(ctx, w, p, s, "scaffold") {
			b.cleanWalks, b.drain.dug = 0, &s
			return true
		}
		if w.Self.Tick < b.navigator.nextPlan[walkTouch] || walk(b.reaching(w, s, start, left)) {
			return true
		}
	}
	return false
}

// reaching are the cells other than start from which the player can break the support at s.
func (b *AutoBuilder) reaching(w *World, s mcstructure.Pos, start miner.Pos, cells []miner.Pos) (goals []miner.Pos) {
	for _, at := range cells {
		if side := int32(b.reach.Value); at == start || absInt32(at.X-s.X) > side || absInt32(at.Z-s.Z) > side {
			continue
		}
		eye := mgl32.Vec3{float32(at.X) + 0.5, floorHeight(w, at) + EyeHeight, float32(at.Z) + 0.5}
		if _, ok := b.interactionFace(w, eye, s); ok {
			goals = append(goals, at)
		}
	}
	return goals
}

// bridge lays a way over water to get at the last supports.
func (b *AutoBuilder) bridge(ctx Ctx, w *World, p *packet.PlayerAuthInput, goal func(miner.Pos) bool) bool {
	laid, walking := len(b.job.Scaffolds), len(b.navigator.route) > 0
	if b.drain.bridges >= builderBridges || b.movementOwned(w) || !b.job.Config.automatic() || !b.stepTo(ctx, w, p, goal) {
		return false
	}
	if len(b.job.Scaffolds) > laid {
		b.drain.bridges, b.cleanWalks, b.drain.settle = b.drain.bridges+1, 0, b.tick+builderRefillWait // it turns the water
	}
	if !walking && len(b.navigator.route) > 0 { // up to the place for the next stone
		b.drain.bridges++
	}
	b.activity = "Making a way over the water to the last support blocks"
	return true
}
