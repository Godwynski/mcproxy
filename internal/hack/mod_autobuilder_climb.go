package hack

import (
	"fmt"
	"math"
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Full auto reaches walls and roofs that are too high from the ground by climbing on its Temporary
// support block: place what is in reach, jump, put one underfoot, and at the end dig the pillar away
// on the way down. What no pillar reaches, such as the middle of a wide roof, it builds from on top: it
// climbs a pillar right beside the build, steps over, and comes back to the pillar for the way down. Every block of it is in the job's scaffold list, so an interrupted climb is still
// cleaned up.

const (
	builderClimbMax   = 40   // blocks
	builderClimbSide  = 6    // columns away a block may be from the pillar
	builderClimbTries = 4    // climbs in a row that place nothing
	builderFloodCells = 4000 // cells looked at to see where the player can walk
)

type builderClimb struct {
	on     bool
	base   int32 // feet height on the ground
	board  bool  // go up to goal, to step onto the build there
	goal   int32
	col    miner.Pos // cell the player stands in
	phase  areaClimbPhase
	ticks  int
	fails  int
	tried  map[miner.Pos]bool // ground cells climbed from, or out of reach, since a block was last placed
	tries  int                // climbs since then
	placed int
}

// builderPose is what a placement needs the server to know about the player beforehand.
type builderPose struct {
	aim, sneak bool
	yaw, pitch float32
}

// climbHeight is the lowest feet height from which a player in column x, z can place target.
func (b *AutoBuilder) climbHeight(target mcstructure.Pos, x, z int32) (int32, bool) {
	dx, dz, reach := float64(target.X-x), float64(target.Z-z), min(b.reach.Value-0.2, builderServerReach)
	up := reach*reach - dx*dx - dz*dz
	if up < 0 {
		return 0, false
	}
	block := b.blueprint.Blocks[b.blueprint.ByPos[target]]
	low, high := float64(target.Y)+0.5-math.Sqrt(up)-EyeHeight, float64(target.Y)+0.5+math.Sqrt(up)-EyeHeight
	for feet := math.Ceil(low); feet <= high; feet++ {
		if mcstructure.TurnsRight(block, [3]float32{float32(x) + 0.5, float32(feet + EyeHeight), float32(z) + 0.5}) {
			return int32(feet), true
		}
	}
	return 0, false
}

// climbOpen reports whether a pillar may pass through pos: air that the build does not need.
func (b *AutoBuilder) climbOpen(w *World, pos miner.Pos) bool {
	return b.scaffoldSpace(w, mgl32.Vec3{0, math.MaxInt16, 0}, mcstructure.Pos(pos))
}

// climbTargets are the blocks still to place that the player carries, nearest first.
func (b *AutoBuilder) climbTargets(w *World, feet miner.Pos) []mcstructure.Pos {
	var out []mcstructure.Pos
	dist := func(p mcstructure.Pos) int32 {
		return absInt32(p.X-feet.X) + absInt32(p.Y-feet.Y) + absInt32(p.Z-feet.Z)
	}
	for _, block := range b.blueprint.Blocks {
		if dist(block.Pos) > int32(b.travelLimit())+builderClimbMax || !b.scoped(block) || b.skipCells[block.Pos] ||
			b.attempts[block.Pos] >= b.maxAttempts.Value ||
			findHotbarItemForBlock(w, block) < 0 && findMainInvItemForBlock(w, block) < 0 {
			continue
		}
		if state, _, _ := b.classifyWorldCell(w, block); state == cellEmpty || state == cellNeedsMore {
			out = append(out, block.Pos)
		}
	}
	slices.SortStableFunc(out, func(a, c mcstructure.Pos) int { return int(dist(a) - dist(c)) })
	return out[:min(len(out), 64)]
}

// climbLeft is how many more support blocks may be placed: allowed by the job and carried.
func (b *AutoBuilder) climbLeft(w *World) int32 {
	carried := 0
	for _, it := range w.Inventory[:min(36, len(w.Inventory))] {
		if w.ItemName(it) == b.job.Config.Scaffold {
			carried += int(it.Stack.Count)
		}
	}
	return int32(min(carried, b.job.Config.MaxScaffold-len(b.job.Scaffolds), builderClimbMax))
}

// supportsUsed reports that Maximum supports is what stands in the way of another support.
func (b *AutoBuilder) supportsUsed() bool { return len(b.job.Scaffolds) >= b.job.Config.MaxScaffold }

// eachClimbCell calls visit with every cell to stand in from where a pillar gets a block into reach, and how
// high the feet must get there.
func (b *AutoBuilder) eachClimbCell(w *World, feet miner.Pos, visit func(s miner.Pos, top int32)) {
	grid, blocks, seen := builderWalkGrid{builder: b, world: w}, b.climbLeft(w), map[miner.Pos]bool{}
	for _, t := range b.climbTargets(w, feet) {
		for x := t.X - builderClimbSide; x <= t.X+builderClimbSide; x++ {
			for z := t.Z - builderClimbSide; z <= t.Z+builderClimbSide; z++ {
				top, near := b.climbHeight(t, x, z)
				at := miner.Pos{X: x, Y: top, Z: z}
				if !near || seen[at] {
					continue
				}
				seen[at] = true
				if !b.climbOpen(w, miner.Pos{X: x, Y: top + 1, Z: z}) {
					continue
				}
				if s, ok := b.pillarFoot(w, grid, at, blocks); ok {
					visit(s, top)
				}
			}
		}
	}
}

// pillarFoot is the cell to stand in for a pillar that lifts the player to top, if blocks are enough.
func (b *AutoBuilder) pillarFoot(w *World, grid builderWalkGrid, top miner.Pos, blocks int32) (miner.Pos, bool) {
	for s := top; top.Y-s.Y <= blocks && b.climbOpen(w, s); s.Y-- {
		if grid.standing(s) && levelFloor(w, s) {
			return s, s.Y < top.Y
		}
	}
	return miner.Pos{}, false
}

func climbCost(feet, s miner.Pos, top int32) int32 {
	return absInt32(s.X-feet.X) + absInt32(s.Z-feet.Z) + absInt32(s.Y-feet.Y) + 2*(top-s.Y)
}

// climbSpot finds the cell, among those the player can walk to, whose pillar gets a block into reach for the
// least walking and climbing.
func (b *AutoBuilder) climbSpot(w *World, feet miner.Pos, near map[miner.Pos]bool) (spot miner.Pos, best int32, ok bool) {
	best = math.MaxInt32
	b.eachClimbCell(w, feet, func(s miner.Pos, top int32) {
		if cost := climbCost(feet, s, top); cost < best && near[s] && !b.climb.tried[s] {
			spot, best, ok = s, cost, true
		}
	})
	return spot, best, ok
}

// flood adds to queue every cell that can be walked to from the cells in it, at most most cells.
func (b *AutoBuilder) flood(w *World, queue []miner.Pos, most int) (cells []miner.Pos, seen map[miner.Pos]bool) {
	return builderWalkGrid{builder: b, world: w}.flood(queue, most)
}

func (grid builderWalkGrid) flood(queue []miner.Pos, most int) (cells []miner.Pos, seen map[miner.Pos]bool) {
	cells, _, seen = grid.floodFar(queue, most)
	return cells, seen
}

// floodFar is flood that also tells how many steps away from queue each cell is.
func (grid builderWalkGrid) floodFar(queue []miner.Pos, most int) (cells []miner.Pos, far []int, seen map[miner.Pos]bool) {
	steep := tooSteep(grid.world)
	open := func(p miner.Pos) bool { c := grid.Class(p); return c == miner.Air || c == miner.Passable }
	seen = make(map[miner.Pos]bool, len(queue))
	for _, p := range queue {
		seen[p] = true
	}
	far = make([]int, len(queue))
	for i := 0; i < len(queue) && len(queue) < most && (grid.steps == 0 || far[i] < grid.steps); i++ {
		at := queue[i]
		for _, d := range builderSides {
			for dy := int32(-1); dy <= 1; dy++ {
				next, low := miner.Pos{X: at.X + d.X, Y: at.Y + dy, Z: at.Z + d.Z}, at
				if dy < 0 {
					low = next
				}
				// A step up or down needs room above the lower of the two cells.
				if !seen[next] && grid.standing(next) && !steep(at, next) && (dy == 0 || open(miner.Pos{X: low.X, Y: low.Y + 2, Z: low.Z})) {
					seen[next] = true
					queue, far = append(queue, next), append(far, far[i]+1)
				}
			}
		}
	}
	return queue, far, seen
}

var builderSides = [...]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}}

// boardSpot finds the cell for a pillar that ends beside the top of the build, from where the player can walk
// on to a place to go on building or to climb further; with land, to one on ground that is not of the build,
// like the rock or the platform that it stands on. top is how high the feet must get.
func (b *AutoBuilder) boardSpot(w *World, feet miner.Pos, near map[miner.Pos]bool, land bool) (spot miner.Pos, top, best int32, ok bool) {
	goals := b.workSpots(w, feet, b.climbTargets(w, feet), walkPlace, 3)
	if !land {
		b.eachClimbCell(w, feet, func(s miner.Pos, _ int32) { goals = append(goals, s) })
	}
	goals = slices.DeleteFunc(goals, func(p miner.Pos) bool {
		floor := mcstructure.Pos{X: p.X, Y: p.Y - 1, Z: p.Z}
		_, planned := b.blueprint.ByPos[floor]
		return near[p] || land && (planned || b.ownsSupport(floor))
	})
	grid, blocks := builderWalkGrid{builder: b, world: w, steps: b.travelLimit()}, b.climbLeft(w)
	cells, far, _ := grid.floodFar(goals, builderFloodCells)
	best = math.MaxInt32
	for i, at := range cells {
		for _, d := range builderSides {
			beside := miner.Pos{X: at.X + d.X, Y: at.Y, Z: at.Z + d.Z}
			if !b.climbOpen(w, miner.Pos{X: beside.X, Y: beside.Y + 1, Z: beside.Z}) {
				continue
			}
			s, found := b.pillarFoot(w, grid, beside, blocks)
			if cost := climbCost(feet, s, at.Y) + int32(far[i]); found && cost < best && near[s] && !b.climb.tried[s] {
				spot, top, best, ok = s, at.Y, cost, true
			}
		}
	}
	return spot, top, best, ok
}

// waysDown are the cells on top of support pillars that lead from up here, at feet, back to the ground.
func (b *AutoBuilder) waysDown(w *World, feet miner.Pos) []miner.Pos {
	grid := builderWalkGrid{builder: b, world: w}
	var tops []miner.Pos
	for _, s := range b.job.Scaffolds {
		top := miner.Pos{X: s.Pos.X, Y: s.Pos.Y + 1, Z: s.Pos.Z}
		if !s.Confirmed || !grid.standing(top) || b.refills(w, s.Pos) >= 0 { // in water it is no way down
			continue
		}
		foot := top
		for b.ownsSupport(mcstructure.Pos{X: foot.X, Y: foot.Y - 1, Z: foot.Z}) {
			foot.Y--
		}
		if foot.Y < feet.Y-1 && grid.Class(miner.Pos{X: foot.X, Y: foot.Y - 1, Z: foot.Z}) == miner.Unbreakable {
			tops = append(tops, top)
		}
	}
	return tops
}

// comeDown takes the player off a pillar, or off the build by way of the pillar that led up to it. It
// returns false when there is no such way, or nothing to come down from.
func (b *AutoBuilder) comeDown(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.takeLoose(ctx, w, p, true) || b.climbOffPillar(w, p) {
		return true
	}
	n := b.navigator
	if !b.job.Config.automatic() || b.movementOwned(w) || !w.Self.OnGround || w.Self.Tick < n.nextPlan[walkDown] {
		return false
	}
	n.nextPlan[walkDown] = w.Self.Tick + 10
	n.noDown = !b.walkTo(w, p.Position, b.waysDown(w, standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))), builderFloodCells)
	if n.noDown {
		return false
	}
	b.activity = "Going back down"
	b.climb.tried, n.tried = map[miner.Pos]bool{}, nil // the ground offers other ways again
	return true
}

// boardBuild steps from the top of the pillar onto the build when that leads to more work.
func (b *AutoBuilder) boardBuild(w *World) bool {
	at := b.climb.col
	_, near := b.flood(w, []miner.Pos{at}, builderFloodCells)
	if len(near) == 1 { // the pillar stands alone
		return false
	}
	b.navigator.nextPlan[walkPlace] = 0
	b.climb.on = !b.planMovement(w, w.Self.Pos, nil, walkPlace)
	if spot, _, ok := b.climbSpot(w, at, near); b.climb.on && ok && spot != at { // a chimney: up again from the roof
		b.climb.on = !b.walkTo(w, w.Self.Pos, []miner.Pos{spot}, builderFloodCells)
	}
	return !b.climb.on
}

// climbNeed reports whether going further up the same column brings another block into reach.
func (b *AutoBuilder) climbNeed(w *World) bool {
	c, left := &b.climb, b.climbLeft(w)
	if c.board {
		return c.col.Y < c.goal && left > 0 && b.climbOpen(w, miner.Pos{X: c.col.X, Y: c.col.Y + 2, Z: c.col.Z})
	}
	for _, t := range b.climbTargets(w, c.col) {
		if absInt32(t.X-c.col.X) > builderClimbSide || absInt32(t.Z-c.col.Z) > builderClimbSide {
			continue
		}
		top, near := b.climbHeight(t, c.col.X, c.col.Z)
		if !near || top <= c.col.Y || top-c.col.Y > left {
			continue
		}
		open := true
		for y := c.col.Y + 2; open && y <= top+1; y++ {
			open = b.climbOpen(w, miner.Pos{X: c.col.X, Y: y, Z: c.col.Z})
		}
		if open {
			return true
		}
	}
	return false
}

// startClimb walks to a climbing spot, or starts climbing when already there. It returns false when
// climbing is off or brings nothing into reach.
func (b *AutoBuilder) startClimb(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	n, c := b.navigator, &b.climb
	if b.job == nil || !b.job.Config.automatic() || b.job.Config.Scaffold == "" || b.movementOwned(w) || !w.Self.OnGround {
		return false
	}
	if b.placedCount != c.placed || c.tried == nil {
		c.tried, c.tries, c.placed = map[miner.Pos]bool{}, 0, b.placedCount
	}
	feet := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	if c.tries >= builderClimbTries || b.climbLeft(w) <= 0 {
		if b.tick >= b.supportWanted && builderItemCount(w, b.job.Config.Scaffold) == 0 && w.Self.Tick >= n.nextPlan[walkClimb] {
			n.nextPlan[walkClimb] = w.Self.Tick + 20
			if len(b.climbTargets(w, feet)) > 0 {
				b.supportWanted = b.tick + builderSupportWanted
			}
		}
		return b.comeDown(ctx, w, p)
	}
	if w.Self.Tick < n.nextPlan[walkClimb] {
		return false
	}
	n.nextPlan[walkClimb] = w.Self.Tick + 10
	_, near := builderWalkGrid{builder: b, world: w, steps: b.travelLimit()}.flood([]miner.Pos{feet}, builderFloodCells)
	spot, cost, ok := b.climbSpot(w, feet, near)
	board, top := false, int32(0)
	if ok { // one climb onto the land up there beats several beside it, and one that placed nothing
		if s, t, c2, found := b.boardSpot(w, feet, near, c.tries == 0); found && (c.tries > 0 || c2 <= 2*cost) {
			spot, top, board = s, t, true
		}
	} else {
		if b.comeDown(ctx, w, p) {
			return true
		}
		if spot, top, _, board = b.boardSpot(w, feet, near, false); !board {
			return false
		}
	}
	if spot != feet {
		if !b.walkTo(w, p.Position, []miner.Pos{spot}, builderFloodCells) {
			c.tried[spot] = true
			return false
		}
		n.nextPlan[walkClimb] = 0 // up as soon as it is there
		return true
	}
	b.beginClimb(w, p, feet)
	c.board, c.goal = board, top
	return true
}

// climbOffPillar takes a player down who was left standing on support blocks, as after Stop during a
// climb: no route leads off a pillar. It returns false when there is none underfoot, or it was tried.
func (b *AutoBuilder) climbOffPillar(w *World, p *packet.PlayerAuthInput) bool {
	feet := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	if b.climb.on || b.climb.tried[feet] || !b.job.Config.automatic() || b.movementOwned(w) || !w.Self.OnGround ||
		!b.ownsSupport(mcstructure.Pos{X: feet.X, Y: feet.Y - 1, Z: feet.Z}) || b.refills(w, mcstructure.Pos{X: feet.X, Y: feet.Y - 1, Z: feet.Z}) >= 0 {
		return false
	}
	b.beginClimb(w, p, feet)
	b.climb.phase = areaClimbDown
	return true
}

func (b *AutoBuilder) beginClimb(w *World, p *packet.PlayerAuthInput, feet miner.Pos) {
	n, c := b.navigator, &b.climb
	if c.tried == nil {
		c.tried = map[miner.Pos]bool{}
	}
	c.tried[feet] = true
	*c = builderClimb{on: true, base: feet.Y, col: feet, tried: c.tried, tries: c.tries + 1, placed: c.placed}
	for at := beside(mcstructure.Pos(feet), mcstructure.Pos{Y: -1}); b.ownsSupport(at) && b.refills(w, at) < 0; at.Y-- { // an earlier climb stopped up here
		c.base--
	}
	if !n.pup.engaged {
		n.clientEye = p.Position
		n.pup.engage(w, p.Position, p.Yaw)
		w.Self.setMoveOwner(moveOwnerAutoBuilder, true)
	}
}

func (b *AutoBuilder) ownsSupport(pos mcstructure.Pos) bool {
	return b.job != nil && slices.ContainsFunc(b.job.Scaffolds, func(s builderScaffold) bool { return s.Pos == pos && s.Confirmed })
}

// climbStopped ends a climb that the server did not let go on. A pillar that counts as tried would keep the
// player up there, so that is forgotten.
func (b *AutoBuilder) climbStopped() {
	b.climb.on = false
	clear(b.climb.tried)
	b.addJobEvent("The climb was interrupted. Trying again.")
}

// climbInput runs one tick of the climb. It returns false while the player stands still on the pillar
// and the build may place what is in reach.
func (b *AutoBuilder) climbInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	c, pup := &b.climb, b.navigator.pup
	if !c.on {
		return false
	}
	body := &pup.body
	feet := posFromVec3(body.feet)
	if b.movementOwned(w) || !pup.engaged || pup.failed != "" || feet.X != c.col.X || feet.Z != c.col.Z {
		b.climbStopped()
		return true
	}
	if body.onGround && feet.Y != c.col.Y && c.phase != areaClimbJump { // one up, or one down
		c.col, c.ticks, c.fails = feet, 0, 0
		if c.phase == areaClimbPlaced {
			c.phase = areaClimbAim
		}
	}
	c.ticks++
	switch c.phase {
	case areaClimbAim:
		off := mgl32.Vec2{float32(c.col.X) + 0.5 - body.feet[0], float32(c.col.Z) + 0.5 - body.feet[2]}
		if body.onGround && off.Len() <= 0.12 && (mgl32.Vec2{body.vel[0], body.vel[2]}).Len() <= 0.003 {
			return false
		}
		if c.ticks > 3*areaClimbWait {
			c.phase = areaClimbDown
		}
	case areaClimbJump:
		under := mcstructure.Pos{X: c.col.X, Y: c.col.Y - 1, Z: c.col.Z}
		if slot, _ := b.supportSlot(nil, w); slot >= 0 && body.feet[1] >= float32(c.col.Y)+1.05 && body.vel[1] > 0 {
			plan := mcstructure.PlacementPlan{Support: under, Face: 1, Clicked: [3]float32{0.5, 1, 0.5}}
			if b.clickSupport(ctx, w, p, mcstructure.Pos(c.col), plan, slot) {
				b.activity = fmt.Sprintf("Climbing at %d %d %d", c.col.X, c.col.Y, c.col.Z)
				c.phase, c.ticks = areaClimbPlaced, 0
				return true
			}
		}
		if c.ticks > areaClimbWait {
			c.phase, c.ticks = areaClimbAim, 0
			c.fails++
		}
	case areaClimbPlaced:
		if c.ticks > areaClimbWait { // refused: still standing where the jump began
			b.places.remove(mcstructure.Pos(c.col))
			b.removeScaffoldRecord(mcstructure.Pos(c.col))
			c.phase, c.ticks = areaClimbAim, 0
			c.fails++
		}
	case areaClimbDown:
		b.activity = "Taking the support blocks away"
		switch under := (mcstructure.Pos{X: feet.X, Y: feet.Y - 1, Z: feet.Z}); {
		case b.excavation.active:
			b.advanceExcavation(ctx, w, p)
		case !body.onGround:
		case b.takeLoose(ctx, w, p, false):
			c.ticks = 0
		case feet.Y <= c.base:
			c.on = false
		case b.ownsSupport(under) && b.startExcavation(ctx, w, p, under, "scaffold"):
			c.ticks = 0
		case c.ticks > 5*areaClimbWait:
			c.on = false
			b.addJobEvent(fmt.Sprintf("Could not take the support block at %d %d %d away.", under.X, under.Y, under.Z))
		}
	}
	return true
}

// climbOn goes one block up when that brings more into reach, else back down. It is called when there
// is nothing left to place from here.
func (b *AutoBuilder) climbOn(ctx Ctx, w *World) {
	c := &b.climb
	c.phase, c.ticks = areaClimbDown, 0
	if c.fails >= areaClimbMaxFails || !b.climbNeed(w) {
		b.boardBuild(w)
		return
	}
	slot, wait := b.supportSlot(ctx, w)
	switch {
	case wait:
		c.phase = areaClimbAim
	case slot < 0:
	case w.Self.HeldSlot != slot && b.realmSafe.Value:
		b.borrowBuilderSlot(ctx, w, slot)
		b.swapSettle = 1
		c.phase = areaClimbAim
	default:
		c.phase = areaClimbJump
	}
}

// climbGoal keeps the player on the pillar's centre line and jumps when it is time to place.
func (b *AutoBuilder) climbGoal() puppetGoal {
	c := &b.climb
	at := mgl32.Vec2{float32(c.col.X) + 0.5, float32(c.col.Z) + 0.5}
	g := puppetGoal{active: true, stop: true, target: at, jumpNow: c.phase == areaClimbJump}
	if g.jumpNow || c.phase == areaClimbPlaced || c.phase == areaClimbDown {
		g.look = protocol.Option(mgl32.Vec3{at[0], float32(c.col.Y), at[1]})
	}
	return g
}

// supportSlot is the hotbar slot with the job's Temporary support block, or -1. With a ctx it pulls the
// block from the inventory; wait means that is under way.
func (b *AutoBuilder) supportSlot(ctx Ctx, w *World) (slot int, wait bool) {
	name := b.job.Config.Scaffold
	for i, it := range w.Inventory[:min(9, len(w.Inventory))] {
		if w.ItemName(it) == name && b.places.uses.held(w, i).Stack.Count > 0 {
			return i, false
		}
	}
	if ctx == nil || !b.autoPull.Value {
		return -1, false
	}
	for i := 9; i < min(36, len(w.Inventory)); i++ {
		if w.ItemName(w.Inventory[i]) == name && w.Inventory[i].Stack.Count > 0 {
			if b.stageToHotbar(ctx, w, i) {
				b.invCooldown = builderInvCooldownTicks
			}
			return -1, true
		}
	}
	return -1, false
}

// clickSupport places a support block at pos and writes down that it is ours before the server can answer.
func (b *AutoBuilder) clickSupport(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos mcstructure.Pos, plan mcstructure.PlacementPlan, slot int) bool {
	name := b.job.Config.Scaffold
	rid := mcstructure.HashBlockState(name, nil)
	if w.Self.HeldSlot != slot {
		b.borrowBuilderSlot(ctx, w, slot)
	}
	next := *b.job
	next.Scaffolds = append(slices.Clone(next.Scaffolds), builderScaffold{Pos: pos, ID: rid})
	if err := b.persistJob(&next); err != nil {
		b.addJobEvent("Could not save scaffold ownership: " + err.Error())
		return false
	}
	b.job = &next
	if !injectClickBlockFace(w, p, protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}, plan.Face, mgl32.Vec3(plan.Clicked), slot, b.places.uses.held(w, slot)) {
		b.removeScaffoldRecord(pos)
		return false
	}
	if b.realmSafe.Value && ctx != nil {
		_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
	}
	b.places.send(pos, p.Tick, slot, builderPlaceMeta{block: mcstructure.PlacedBlock{Pos: pos, Name: name, ItemName: name, ExactHash: rid, DefaultHash: rid}, scaffold: true})
	b.places.uses.note(w, slot, 1, p.Tick)
	return true
}
