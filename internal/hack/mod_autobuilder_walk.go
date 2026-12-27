package hack

import (
	"cmp"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
	"mcproxy/internal/supervise"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// builderNavigator walks a route to where the next blocks are in reach: by pressing keys in MuMu when
// there is one, else (or when the keys do not move the player) by packets like the other jobs.
type builderNavigator struct {
	walker    ConfiguredWalker
	packets   bool
	pup       *puppet
	clientEye mgl32.Vec3 // where the client thinks it is while the puppet walks
	stepped   bool       // the puppet moved during this input
	stalls    int        // walks in a row that got nowhere
	route     []miner.Step
	keys      string
	lean      mgl32.Vec2 // how far from the middle of its last cell the route ends
	lastMove  uint64
	waitUntil uint64
	nextPlan  [walkKinds]uint64        // tick of the next search of each kind
	nowhere   bool                     // the last search for a work spot found none,
	nowhereAt int                      // when this many blocks stood
	missed    []mcstructure.Pos        // the blocks it was for
	noDown    bool                     // the last search for a way down found none
	tried     map[mcstructure.Pos]bool // free-hanging blocks walked to since placement number triedAt
	triedAt   int
	ref       mgl32.Vec3
	failures  int
	retreat   bool
	wading    bool // the route leads through water, out of it
	mu        sync.Mutex
	io        sync.Mutex
	seq       uint64
	done      chan struct{}
	errors    chan error
	refused   int // key presses in a row the device did not take; guarded by mu
}

func newBuilderNavigator() *builderNavigator {
	return &builderNavigator{packets: true, pup: newPuppet(), errors: make(chan error, 1)}
}

func (b *AutoBuilder) SetWalker(w Walker) {
	if device, ok := w.(ConfiguredWalker); ok {
		b.navigator.walker, b.navigator.packets = device, false
	}
}

// usePackets gives up on the keys for the rest of the session.
func (b *AutoBuilder) usePackets(ctx Ctx, why string) {
	b.navigator.hold("")
	b.navigator.packets = true
	b.addJobEvent(why + " Walking by packets instead.")
	if ctx != nil {
		_ = ctx.Say("AutoBuild: " + why + " Walking by packets instead.")
	}
}

func (n *builderNavigator) hold(keys string) {
	if n.keys == keys || n.walker == nil {
		return
	}
	n.keys = keys
	done := make(chan struct{})
	n.mu.Lock()
	n.seq++
	seq := n.seq
	n.done = done
	n.mu.Unlock()
	go func() {
		defer close(done)
		_ = supervise.Run(slog.Default(), "autobuilder.walk", func() error {
			n.io.Lock()
			defer n.io.Unlock()
			n.mu.Lock()
			latest := seq == n.seq
			n.mu.Unlock()
			if latest {
				err := n.walker.HoldForwardWith(WalkRequest{On: keys != "", Mode: "keys", Keys: keys})
				n.mu.Lock()
				if err == nil {
					n.refused = 0
				} else if keys != "" {
					n.refused++
				}
				report := err != nil && (keys != "" || n.refused == 0) // letting go of a key that never went down cannot fail
				n.mu.Unlock()
				if report {
					select {
					case n.errors <- err:
					default:
					}
				}
			}
			return nil
		})
	}()
}

func (b *AutoBuilder) stopNavigation() {
	n := b.navigator
	n.route, n.lean = nil, mgl32.Vec2{}
	n.retreat, n.wading = false, false
	n.waitUntil = 0
	n.hold("")
}

func (b *AutoBuilder) sessionClose() {
	_ = b.journal.save(true)
	n := b.navigator
	n.mu.Lock()
	done := n.done
	n.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (b *AutoBuilder) movementOwned(w *World) bool {
	if w.Self.MovingByOther(moveOwnerAutoBuilder) || w.Self.MinerActive() || w.Self.AutoTunnelActive() {
		return true
	}
	if b.mgr != nil {
		for _, id := range []string{"autowalk", "freecam", "fly"} {
			if mod := b.mgr.byID[id]; mod != nil && mod.Enabled() {
				return true
			}
		}
	}
	return false
}

type builderWalkGrid struct {
	builder *AutoBuilder
	world   *World
	wade    bool                     // through water too: only to find out whether water is what stops a walk
	over    bool                     // on top of water, as if it were ground
	steps   int                      // how far flood goes, 0 for no limit, and walkOver, in stages
	floods  map[mcstructure.Pos]bool // cells to take for water already
	bare    bool                     // even where a support still stands
}

func (g builderWalkGrid) Class(p miner.Pos) miner.Class {
	if g.floods[mcstructure.Pos(p)] && (g.bare || !g.builder.ownsSupport(mcstructure.Pos(p))) {
		return miner.Water
	}
	loaded, _, name := g.builder.blockInfoAt(g.world, mcstructure.Pos(p))
	if !loaded || name == "" {
		return miner.Unknown
	}
	switch {
	case name == "minecraft:water" || name == "minecraft:flowing_water":
		if g.over {
			return miner.Unbreakable
		}
		if g.wade {
			return miner.Passable
		}
		return miner.Water
	case strings.HasSuffix(name, "lava"):
		return miner.Lava
	case builderHazard(name): // harmless beside the player, unlike lava
		return miner.Avoid
	}
	for _, shape := range []string{"_door", "_trapdoor", "_fence", "_wall", "_pane", "_bed", "_gate"} {
		if strings.HasSuffix(name, shape) {
			return miner.Avoid
		}
	}
	c := miner.Classify(name)
	if c == miner.Solid || c == miner.Ore || c == miner.Falling { // a floor or a wall, never something to dig
		return miner.Unbreakable
	}
	return c
}

func (g builderWalkGrid) BreakTicks(miner.Pos) int { return 0 }

func (g builderWalkGrid) standing(pos miner.Pos) bool {
	feet, head := g.Class(pos), g.Class(miner.Pos{X: pos.X, Y: pos.Y + 1, Z: pos.Z})
	return (feet == miner.Air || feet == miner.Passable) && (head == miner.Air || head == miner.Passable) &&
		g.Class(miner.Pos{X: pos.X, Y: pos.Y - 1, Z: pos.Z}) == miner.Unbreakable &&
		(g.over && g.builder.wet(g.world, under(pos)) || !noFooting(g.world)(pos))
}

// walkOptions are the route rules of every AutoBuild walk that starts at start: at most up blocks higher
// or lower, and never across a floor that standing refuses, or the walk would be planned again forever.
func (b *AutoBuilder) walkOptions(w *World, start miner.Pos, up int32, expansions int) miner.Options {
	o := miner.DefaultOptions()
	o.MaxExpansions, o.MinY, o.MaxY, o.Blocked, o.Steep = expansions, start.Y-up, start.Y+up, noFooting(w), tooSteep(w)
	return o
}

// What a walk is for decides where it may end.
type walkFor int

const (
	walkPlace  walkFor = iota // somewhere the build can go on
	walkTouch                 // a clear view of one of the targets
	walkNear                  // within reach of one of the targets
	walkPickup                // on top of a dropped item
	walkClimb                 // the foot of a pillar
	walkDown                  // the top of a pillar that leads back to the ground
	walkOut                   // dry ground, for a player who stands in water
	walkKinds
)

// builderPlanWait is the time between two searches of a kind. Each kind has its own, or the search for a
// place to build from would always come first and nobody would ever walk to the crafting table.
const builderPlanWait = 30 // ticks

func (b *AutoBuilder) planMovement(w *World, eye mgl32.Vec3, targets []mcstructure.Pos, why walkFor) bool {
	n := b.navigator
	if b.job == nil || !b.job.Config.automatic() || b.movementOwned(w) ||
		w.Self.Tick < n.nextPlan[why] || !w.Self.OnGround {
		return false
	}
	n.nextPlan[why] = w.Self.Tick + builderPlanWait
	if why == walkPlace {
		n.nowhere, n.nowhereAt, n.missed = true, b.placedCount, nil
	}
	start := standCell(w, eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	grid := builderWalkGrid{builder: b, world: w}
	if !grid.standing(start) {
		return false
	}
	type choice struct {
		pos  mcstructure.Pos
		dist float64
	}
	const most = 48
	closest := make([]choice, 0, most)
	add := func(pos mcstructure.Pos) {
		distance := blockCenterDist(eye, [3]int32{pos.X, pos.Y, pos.Z})
		if distance > float64(b.travelLimit())+b.reach.Value {
			return
		}
		index := len(closest)
		for i, candidate := range closest {
			if distance < candidate.dist {
				index = i
				break
			}
		}
		if index >= most {
			return
		}
		closest = slices.Insert(closest, index, choice{pos, distance})
		if len(closest) > most {
			closest = closest[:most]
		}
	}
	if why != walkPlace {
		for _, pos := range targets {
			add(pos)
		}
	} else {
		for _, block := range b.blueprint.Blocks {
			if !b.scoped(block) || b.skipCells[block.Pos] || b.attempts[block.Pos] >= b.maxAttempts.Value {
				continue
			}
			block = b.now(w, block)
			if findHotbarItemForBlock(w, block) < 0 && findMainInvItemForBlock(w, block) < 0 {
				continue
			}
			state, _, _ := b.classifyWorldCell(w, block)
			if (state == cellEmpty || state == cellNeedsMore) && !b.waitsForPool(w, block) {
				add(block.Pos)
			}
		}
	}

	spots := make([]mcstructure.Pos, len(closest))
	for i := range closest {
		spots[i] = closest[i].pos
	}
	if why == walkPlace {
		n.missed = spots
	}
	goals := b.workSpots(w, start, spots, why, 3)
	if b.left && why == walkPlace { // a build without a door would lock the player in
		if out := slices.DeleteFunc(slices.Clone(goals), b.within); b.walkTo(w, eye, out, 4000) {
			goals = nil
		}
	}
	found := goals == nil || b.walkTo(w, eye, goals, 4000)
	if !found && why == walkTouch { // water or a wall can keep the player further off
		found = b.walkTo(w, eye, b.workSpots(w, start, spots, why, int32(b.reach.Value)), 4000)
	}
	if found {
		b.activity = "Walking to a reachable work position"
		n.nextPlan[why] = w.Self.Tick + 5 // only a search that found nothing is worth a longer wait
		if why == walkPlace {
			n.nowhere = false
		}
		return true
	}
	return false
}

// mayWalkOn reports that a walk to the next work spot is still to be looked for: supports and climbs,
// which cost far more time, wait for that.
func (b *AutoBuilder) mayWalkOn(w *World) bool {
	n := b.navigator
	return b.job != nil && b.job.Config.automatic() && !b.movementOwned(w) && w.Self.Tick < n.nextPlan[walkPlace] &&
		(!n.nowhere || n.nowhereAt != b.placedCount)
}

// within reports whether pos is over the ground the build covers.
func (b *AutoBuilder) within(pos miner.Pos) bool {
	lo, hi := b.blueprint.BoundsMin, b.blueprint.BoundsMax
	return pos.X >= lo.X && pos.X <= hi.X && pos.Z >= lo.Z && pos.Z <= hi.Z
}

// walkOut leaves the build once its inside is done, while the walls are still low, and takes the supports
// outside away. A build without a door would lock the player in, away from those supports.
func (b *AutoBuilder) walkOut(w *World, p *packet.PlayerAuthInput) bool {
	n, start := b.navigator, standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	lo, hi := b.blueprint.BoundsMin, b.blueprint.BoundsMax
	switch {
	case b.climb.on:
		b.climb.phase, b.climb.ticks = areaClimbDown, 0
		return true
	case len(n.route) > 0:
		return true
	case !b.within(start):
		b.leave, b.left, b.cleaning = false, true, len(b.job.Scaffolds) > 0
		return b.cleaning
	case b.movementOwned(w) || !w.Self.OnGround:
		return true
	}
	grid, goals := builderWalkGrid{builder: b, world: w}, []miner.Pos(nil)
	for x := lo.X - 2; x <= hi.X+2; x++ {
		for z := lo.Z - 2; z <= hi.Z+2; z++ {
			if b.within(miner.Pos{X: x, Z: z}) {
				z = hi.Z // on to the far side
				continue
			}
			for y := start.Y - 5; y <= start.Y+2; y++ {
				if spot := (miner.Pos{X: x, Y: y, Z: z}); grid.standing(spot) {
					goals = append(goals, spot)
				}
			}
		}
	}
	b.activity = "Going out before the walls close"
	b.leave = b.walkTo(w, p.Position, goals, builderFloodCells)
	return b.leave
}

// travelLimit is the longest walk in steps. The way along the build comes on top of the setting: in a large
// build the next block, a support or the chest can be at the other end.
func (b *AutoBuilder) travelLimit() int {
	lo, hi := b.blueprint.BoundsMin, b.blueprint.BoundsMax
	return b.job.Config.MaxTravel + int(hi.X-lo.X) + int(hi.Z-lo.Z)
}

// longWalk reports whether only the travel limit keeps the player from walking up to target.
func (b *AutoBuilder) longWalk(w *World, target mcstructure.Pos) bool {
	start, limit := standCell(w, w.Self.Feet()), b.travelLimit()
	if absInt32(target.X-start.X)+absInt32(target.Z-start.Z) > int32(limit)+2*builderMaxReach {
		return true
	}
	leads := func(steps int) bool {
		cells, _ := builderWalkGrid{builder: b, world: w, steps: steps}.flood([]miner.Pos{start}, builderFloodCells)
		return slices.ContainsFunc(cells, func(p miner.Pos) bool { return absInt32(p.X-target.X) <= 3 && absInt32(p.Z-target.Z) <= 3 })
	}
	return !leads(limit) && leads(0)
}

// walkTo sets out for the nearest of goals.
func (b *AutoBuilder) walkTo(w *World, eye mgl32.Vec3, goals []miner.Pos, expansions int) bool {
	if len(goals) == 0 {
		return false
	}
	return b.walkOver(builderWalkGrid{builder: b, world: w}, eye, goals, expansions)
}

func (b *AutoBuilder) walkOver(grid builderWalkGrid, eye mgl32.Vec3, goals []miner.Pos, expansions int) bool {
	n, w := b.navigator, grid.world
	start := standCell(w, eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	o := b.walkOptions(w, start, int32(b.job.Config.MaxTravel), expansions)
	o.Unsafe = !miner.Standable(grid, start) // next to lava already: any way out is better than none
	plan, ok := miner.PlanToAny(grid, start, miner.Pos{Z: 1}, goals, o)
	limit := b.travelLimit()
	if !ok || len(plan.Steps) == 0 || len(plan.Steps) > max(limit, grid.steps) {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures = plan.Steps[:min(len(plan.Steps), limit)], eye, w.Self.Tick, 0
	return true
}

// wadeOut takes a player who stands in shallow water to the nearest dry ground, and one on the edge of a block,
// above water or air, onto that block: no route starts in the air.
func (b *AutoBuilder) wadeOut(w *World, p *packet.PlayerAuthInput) bool {
	n, feet := b.navigator, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	start := standCell(w, feet)
	edge := !b.wet(w, mcstructure.Pos(start))
	on := footCell(w, feet)
	if b.job == nil || !b.job.Config.automatic() || !b.job.Config.AutoRecover || b.movementOwned(w) || !w.Self.OnGround ||
		edge && on == start || w.Self.Tick < n.nextPlan[walkOut] {
		return false
	}
	n.nextPlan[walkOut] = w.Self.Tick + builderPlanWait
	grid := builderWalkGrid{builder: b, world: w, wade: true, steps: b.travelLimit()}
	var route []miner.Step
	if edge { // onto the block that holds the player
		if grid.standing(on) {
			dir := miner.Pos{X: on.X - start.X}
			if dir.X == 0 {
				dir.Z = on.Z - start.Z
			}
			route = []miner.Step{{Feet: on, Dir: dir}} // off a corner: along the edge first, a step has one direction
		}
	} else {
		cells, _ := grid.flood([]miner.Pos{start}, builderFloodCells)
		dry := slices.DeleteFunc(cells, func(c miner.Pos) bool { return b.wet(w, mcstructure.Pos(c)) })
		plan, _ := miner.PlanToAny(grid, start, miner.Pos{Z: 1}, dry, b.walkOptions(w, start, int32(b.job.Config.MaxTravel), builderFloodCells))
		route = plan.Steps
	}
	if len(route) == 0 {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures, n.wading = route, p.Position, w.Self.Tick, 0, true
	n.nextPlan[walkPlace] = 0 // the search from the edge found nothing: look again before climbing or bridging
	b.activity = "Stepping out of the water"
	if edge {
		b.activity = "Stepping back from the edge"
	}
	return true
}

// workSpots are the cells near targets, up to side blocks to each side and start aside, where a player can stand
// and do what why says.
func (b *AutoBuilder) workSpots(w *World, start miner.Pos, targets []mcstructure.Pos, why walkFor, side int32) []miner.Pos {
	grid := builderWalkGrid{builder: b, world: w}
	goals := []miner.Pos{}
	seen := map[miner.Pos]bool{}
	maxGoalChecks := 460
	lowest := int32(math.Ceil(b.reach.Value + 1)) // feet this far below a block still reach it
	for _, next := range targets {
		for dy := int32(1); dy >= -lowest && maxGoalChecks > 0; dy-- {
			for dz := -side; dz <= side && maxGoalChecks > 0; dz++ {
				for dx := -side; dx <= side && maxGoalChecks > 0; dx++ {
					pos := miner.Pos{X: next.X + dx, Y: next.Y + dy, Z: next.Z + dz}
					from := mgl32.Vec3{float32(pos.X) + 0.5, floorHeight(w, pos) + EyeHeight, float32(pos.Z) + 0.5}
					if pos == start || seen[pos] || blockCenterDist(from, [3]int32{next.X, next.Y, next.Z}) > b.reach.Value {
						continue
					}
					seen[pos] = true
					if !grid.standing(pos) {
						continue
					}
					maxGoalChecks--
					ok := why == walkNear
					switch why {
					case walkTouch:
						_, ok = b.interactionFace(w, from, next)
					case walkPlace:
						_, ok = b.pickNextCandidate(w, from, w.Self.Tick)
					}
					if ok {
						goals = append(goals, pos)
					}
				}
			}
		}
	}
	return goals
}

// walkToUnsupported goes to the nearest block that hangs free, for tryScaffold to put a support under or
// beside it. Each is tried once until something has been placed.
func (b *AutoBuilder) walkToUnsupported(w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	if !b.maySupport() || !b.job.Config.automatic() || w.Self.Tick < n.nextPlan[walkNear] || !w.Self.OnGround {
		return false
	}
	if n.tried == nil || n.triedAt != b.placedCount {
		n.tried, n.triedAt = map[mcstructure.Pos]bool{}, b.placedCount
	}
	best, found := math.Inf(1), mcstructure.Pos{}
	for _, block := range b.blueprint.Blocks {
		dist := blockCenterDist(p.Position, [3]int32{block.Pos.X, block.Pos.Y, block.Pos.Z})
		if dist > b.reach.Value && dist < best && !n.tried[block.Pos] && b.needsSupport(w, block) {
			best, found = dist, block.Pos
		}
	}
	if math.IsInf(best, 1) {
		return false
	}
	n.tried[found] = true
	return b.planMovement(w, p.Position, []mcstructure.Pos{found}, walkNear)
}

// planPickup walks to the cell closest to a dropped item. From a cell further off the item can stay just out of
// reach for good: on top of a chest, for one.
func (b *AutoBuilder) planPickup(w *World, p *packet.PlayerAuthInput, item mgl32.Vec3) bool {
	n := b.navigator
	if b.movementOwned(w) || p.Tick < n.nextPlan[walkPickup] {
		return false
	}
	n.nextPlan[walkPickup] = p.Tick + 10
	grid := builderWalkGrid{builder: b, world: w}
	start := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	drop := builderFloor(item)
	var goals []miner.Pos
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := int32(-1); dx <= 1; dx++ {
			for dz := int32(-1); dz <= 1; dz++ {
				pos := miner.Pos{X: drop.X + dx, Y: drop.Y + dy, Z: drop.Z + dz}
				if pos != start && grid.standing(pos) {
					goals = append(goals, pos)
				}
			}
		}
	}
	off := func(pos miner.Pos) float32 { return builderCenter(mcstructure.Pos(pos)).Sub(item).LenSqr() }
	slices.SortStableFunc(goals, func(a, b miner.Pos) int { return cmp.Compare(off(a), off(b)) })
	for i := range goals {
		plan, ok := miner.PlanToAny(grid, start, miner.Pos{Z: 1}, goals[i:i+1], b.walkOptions(w, start, 3, 200))
		if ok && len(plan.Steps) > 0 && len(plan.Steps) <= b.travelLimit() {
			n.route, n.ref, n.lastMove, n.failures = plan.Steps, p.Position, p.Tick, 0
			return true
		}
	}
	return false
}

func (b *AutoBuilder) retreatFromThreat(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	if b.job == nil || !b.job.Config.automatic() || b.movementOwned(w) {
		return false
	}
	if n.retreat && len(n.route) != 0 {
		return b.driveMovement(ctx, w, p)
	}
	enemy := b.nearbyThreat(w, p.Position)
	if enemy == nil || !w.Self.OnGround {
		return false
	}
	grid := builderWalkGrid{builder: b, world: w}
	feet := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	best := p.Position.Sub(enemy.Pos).LenSqr()
	var step miner.Step
	for _, dir := range [...]miner.Pos{{X: -1}, {Z: -1}, {X: 1}, {Z: 1}} {
		next := miner.Pos{X: feet.X + dir.X, Y: feet.Y, Z: feet.Z + dir.Z}
		pose := builderCenter(mcstructure.Pos(next)).Add(mgl32.Vec3{0, EyeHeight - 0.5, 0})
		if d := pose.Sub(enemy.Pos).LenSqr(); d > best && grid.standing(next) && !tooSteep(w)(feet, next) && miner.Standable(grid, next) {
			best, step = d, miner.Step{Feet: next, Dir: dir}
		}
	}
	if step.Dir == (miner.Pos{}) {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures, n.retreat = []miner.Step{step}, p.Position, p.Tick, 0, true
	return b.driveMovement(ctx, w, p)
}

// OnClientPacket lets the puppet stand in for the client while it walks a route: the client's own
// position must not reach the server until the puppet has handed back.
func (b *AutoBuilder) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	n := b.navigator
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !n.pup.engaged {
		out, drop := b.onClientPacket(ctx, w, pk)
		if q, ok := out.(*packet.PlayerAuthInput); ok {
			b.applyPose(q)
		}
		return out, drop
	}
	yaw, pitch := p.Yaw, p.Pitch
	n.clientEye, n.stepped = p.Position, false
	p.Position = n.pup.eye()
	w.Self.Pos, w.Self.OnGround = p.Position, n.pup.body.onGround
	out, drop := b.onClientPacket(ctx, w, p)
	q, ok := out.(*packet.PlayerAuthInput)
	if !ok || n.stepped {
		return out, drop
	}
	q.Position, q.Yaw, q.Pitch = n.clientEye, yaw, pitch
	if b.climb.on {
		q = n.pup.apply(ctx, w, q, b.climbGoal())
	} else { // the walk or climb is over
		q = n.pup.apply(ctx, w, q, puppetGoal{})
		if !n.packets || len(n.route) == 0 { // else it goes on, off the pillar and onto the build
			b.releasePuppet(ctx, w, yaw, pitch)
		}
	}
	b.applyPose(q)
	return q, drop
}

func (b *AutoBuilder) releasePuppet(ctx Ctx, w *World, yaw, pitch float32) {
	if w != nil && b.navigator.pup.engaged {
		b.navigator.pup.release(ctx, w, yaw, pitch)
		w.Self.setMoveOwner(moveOwnerAutoBuilder, false)
	}
}

// dropPuppet lets go without placing the client: the server has just put it somewhere else.
func (b *AutoBuilder) dropPuppet(w *World) {
	b.navigator.pup.engaged = false
	b.climb.on = false
	w.Self.setMoveOwner(moveOwnerAutoBuilder, false)
}

// walkByPackets moves the puppet one tick along the route and rewrites p to match.
func (b *AutoBuilder) walkByPackets(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	yaw, pitch := p.Yaw, p.Pitch
	if !n.pup.engaged {
		n.clientEye = p.Position
		n.pup.engage(w, p.Position, p.Yaw)
		w.Self.setMoveOwner(moveOwnerAutoBuilder, true)
	}
	body := &n.pup.body
	for len(n.route) > 1 && standCell(w, body.feet) == n.route[0].Feet {
		n.route, n.stalls = n.route[1:], 0
	}
	step := n.route[0]
	var next *miner.Step
	if len(n.route) > 1 {
		next = &n.route[1]
	}
	if n.pup.eye().Sub(n.ref).LenSqr() >= 0.02 {
		n.ref, n.lastMove = n.pup.eye(), p.Tick
	}
	p.Position = n.clientEye
	goal := routeGoal(body.feet, step, next)
	if next == nil {
		goal.target = goal.target.Add(n.lean)
	}
	*p = *n.pup.apply(ctx, w, p, goal)
	n.stepped = true
	w.Self.Pos, w.Self.OnGround = n.pup.eye(), body.onGround
	switch {
	case n.pup.failed != "":
		b.stalled("The server refused the walk")
	case p.Tick > n.lastMove+50:
		b.stalled("Movement stalled")
	case next == nil && body.onGround && standCell(w, body.feet) == step.Feet &&
		math.Hypot(float64(body.vel[0]), float64(body.vel[2])) < 0.01:
		n.stalls = 0
		b.stopNavigation()
	default:
		return true
	}
	b.releasePuppet(ctx, w, yaw, pitch)
	if n.stalls >= minerMaxWalkFails {
		n.stalls = 0
		_ = b.controlJob(ctx, w, BuilderCommand{Action: "pause"})
		b.addJobEvent(fmt.Sprintf("Stopped: cannot walk to %d %d %d. Clear the way, or pick Easy place and walk yourself.", step.Feet.X, step.Feet.Y, step.Feet.Z))
		_ = ctx.Say("AutoBuild stopped: cannot walk to " + fmt.Sprintf("%d %d %d.", step.Feet.X, step.Feet.Y, step.Feet.Z))
	}
	return true
}

func (b *AutoBuilder) stalled(why string) {
	b.navigator.stalls++
	b.stopNavigation()
	b.addJobEvent(why + ". Looking for another way.")
}

// driveMovement takes one tick of the route. It returns true when it used the tick.
func (b *AutoBuilder) driveMovement(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	if len(n.route) == 0 {
		return false
	}
	select {
	case err := <-n.errors:
		b.stopNavigation()
		n.mu.Lock()
		refused := n.refused
		n.mu.Unlock()
		if refused >= minerMaxWalkFails {
			b.usePackets(ctx, "Cannot press keys in MuMu: "+err.Error())
			return false
		}
		b.addJobEvent("Could not press keys in MuMu: " + err.Error())
		return false
	default:
	}
	if b.movementOwned(w) || n.failures >= 3 {
		b.stopNavigation()
		b.addJobEvent("Movement paused after a server correction or another movement command")
		return false
	}
	if p.Tick < n.waitUntil {
		return true
	}
	step := n.route[0]
	grid := builderWalkGrid{builder: b, world: w, wade: n.wading}
	if !grid.standing(step.Feet) {
		b.stopNavigation()
		b.addJobEvent("The walking route changed")
		return false
	}
	if n.retreat {
		b.activity = "Retreating from a nearby hostile"
	} else {
		b.activity = fmt.Sprintf("Walking to %d %d %d", step.Feet.X, step.Feet.Y, step.Feet.Z)
	}
	if n.packets {
		return b.walkByPackets(ctx, w, p)
	}
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	dx := float32(step.Feet.X) + 0.5 - feet.X()
	dz := float32(step.Feet.Z) + 0.5 - feet.Z()
	dy := floorHeight(w, step.Feet) - feet.Y()
	if dx*dx+dz*dz < 0.12 && math.Abs(float64(dy)) < 0.3 {
		n.route = n.route[1:]
		if len(n.route) == 0 {
			b.stopNavigation()
		} else if b.job.Config.StepPause > 0 && !n.retreat {
			n.hold("")
			n.waitUntil = p.Tick + uint64(b.job.Config.StepPause)
			n.lastMove = n.waitUntil
		}
		return true
	}
	if p.Position.Sub(n.ref).LenSqr() >= 0.02 {
		n.ref, n.lastMove = p.Position, p.Tick
	}
	if p.Tick > n.lastMove+50 {
		b.usePackets(ctx, "MuMu's keys do not move the player.")
		n.lastMove = p.Tick
		return true
	}
	wanted := float32(math.Atan2(float64(-dx), float64(dz)) * 180 / math.Pi)
	keys := keysForWorldYaw(p.Yaw, wanted)
	if step.Kind == miner.Up && w.Self.OnGround && dy > puppetAutoStep {
		keys += "J"
	}
	n.hold(keys)
	return true
}
