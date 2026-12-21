package hack

import (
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

type builderNavigator struct {
	walker    ConfiguredWalker
	route     []miner.Step
	keys      string
	lastMove  uint64
	waitUntil uint64
	lastPlan  uint64
	ref       mgl32.Vec3
	failures  int
	retreat   bool
	mu        sync.Mutex
	io        sync.Mutex
	seq       uint64
	done      chan struct{}
	errors    chan error
}

func (b *AutoBuilder) SetWalker(w Walker) {
	if device, ok := w.(ConfiguredWalker); ok {
		b.navigator = &builderNavigator{walker: device, errors: make(chan error, 1)}
	}
}

func (n *builderNavigator) hold(keys string) {
	if n.keys == keys {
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
				if err != nil {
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
	if n := b.navigator; n != nil {
		n.route = nil
		n.retreat = false
		n.waitUntil = 0
		n.hold("")
	}
}

func (b *AutoBuilder) sessionClose() {
	if n := b.navigator; n != nil {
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
}

func (b *AutoBuilder) movementOwned(w *World) bool {
	if w.Self.Moving() || w.Self.MinerActive() || w.Self.AutoTunnelActive() {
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
}

func (g builderWalkGrid) Class(p miner.Pos) miner.Class {
	loaded, _, name := g.builder.blockInfoAt(g.world, mcstructure.Pos(p))
	if !loaded || name == "" {
		return miner.Unknown
	}
	if builderHazard(name) {
		if name == "minecraft:water" || name == "minecraft:flowing_water" {
			return miner.Water
		}
		return miner.Lava
	}
	for _, shape := range []string{"_door", "_trapdoor", "_slab", "_stairs", "_fence", "_wall", "_pane", "_bed", "_gate"} {
		if strings.HasSuffix(name, shape) {
			return miner.Avoid
		}
	}
	c := miner.Classify(name)
	if c == miner.Solid || c == miner.Ore {
		return miner.Unbreakable
	}
	return c
}

func (g builderWalkGrid) BreakTicks(miner.Pos) int { return 0 }

func (g builderWalkGrid) standing(pos miner.Pos) bool {
	feet, head := g.Class(pos), g.Class(miner.Pos{X: pos.X, Y: pos.Y + 1, Z: pos.Z})
	return (feet == miner.Air || feet == miner.Passable) && (head == miner.Air || head == miner.Passable) &&
		g.Class(miner.Pos{X: pos.X, Y: pos.Y - 1, Z: pos.Z}) == miner.Unbreakable
}

func (b *AutoBuilder) planMovement(w *World, eye mgl32.Vec3, targets []mcstructure.Pos, interact bool) bool {
	n := b.navigator
	if n == nil || b.job == nil || !b.job.Config.automatic() || b.movementOwned(w) ||
		w.Self.Tick < n.lastPlan || !w.Self.OnGround {
		return false
	}
	n.lastPlan = w.Self.Tick + 30
	start := miner.Pos(builderFloor(eye.Sub(mgl32.Vec3{0, EyeHeight, 0})))
	grid := builderWalkGrid{builder: b, world: w}
	if !grid.standing(start) {
		return false
	}
	type choice struct {
		pos  mcstructure.Pos
		dist float64
	}
	closest := make([]choice, 0, 12)
	add := func(pos mcstructure.Pos) {
		distance := blockCenterDist(eye, [3]int32{pos.X, pos.Y, pos.Z})
		if distance > float64(b.job.Config.MaxTravel)+b.reach.Value {
			return
		}
		index := len(closest)
		for i, candidate := range closest {
			if distance < candidate.dist {
				index = i
				break
			}
		}
		if index >= 12 {
			return
		}
		closest = slices.Insert(closest, index, choice{pos, distance})
		if len(closest) > 12 {
			closest = closest[:12]
		}
	}
	if interact {
		for _, pos := range targets {
			add(pos)
		}
	} else {
		for _, block := range b.blueprint.Blocks {
			if !b.scoped(block) || b.skipCells[block.Pos] || b.attempts[block.Pos] >= b.maxAttempts.Value {
				continue
			}
			if findHotbarItemForBlock(w, block) < 0 && findMainInvItemForBlock(w, block) < 0 {
				continue
			}
			state, _, _ := b.classifyWorldCell(w, block)
			if state == cellEmpty || state == cellNeedsSecondSlab {
				add(block.Pos)
			}
		}
	}

	goals := []miner.Pos{}
	seen := map[miner.Pos]bool{}
	maxGoalChecks := 460
	for _, next := range closest {
		for dy := int32(0); dy >= -3 && maxGoalChecks > 0; dy-- {
			for dz := int32(-3); dz <= 3 && maxGoalChecks > 0; dz++ {
				for dx := int32(-3); dx <= 3 && maxGoalChecks > 0; dx++ {
					pos := miner.Pos{X: next.pos.X + dx, Y: next.pos.Y + dy, Z: next.pos.Z + dz}
					if pos == start || seen[pos] || !grid.standing(pos) {
						continue
					}
					seen[pos] = true
					maxGoalChecks--
					from := mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + EyeHeight, float32(pos.Z) + 0.5}
					if interact {
						if _, ok := b.interactionFace(w, from, next.pos); ok {
							goals = append(goals, pos)
						}
					} else if _, ok := b.pickNextCandidate(w, from, w.Self.Tick); ok {
						goals = append(goals, pos)
					}
				}
			}
		}
	}
	if len(goals) == 0 {
		return false
	}
	options := miner.DefaultOptions()
	options.MaxExpansions = 1200
	options.MinY, options.MaxY = start.Y-int32(b.job.Config.MaxTravel), start.Y+int32(b.job.Config.MaxTravel)
	plan, ok := miner.PlanToAny(grid, start, miner.Pos{Z: 1}, goals, options)
	if !ok || len(plan.Steps) == 0 || len(plan.Steps) > b.job.Config.MaxTravel {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures = plan.Steps, eye, w.Self.Tick, 0
	b.activity = "Walking to a reachable work position"
	return true
}

func (b *AutoBuilder) planPickup(w *World, p *packet.PlayerAuthInput, drop mcstructure.Pos) bool {
	n := b.navigator
	if n == nil || b.movementOwned(w) || p.Tick < n.lastPlan {
		return false
	}
	n.lastPlan = p.Tick + 10
	grid := builderWalkGrid{builder: b, world: w}
	start := miner.Pos(builderFloor(p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})))
	var goals []miner.Pos
	for dy := int32(0); dy <= 1; dy++ {
		for dx := int32(-1); dx <= 1; dx++ {
			for dz := int32(-1); dz <= 1; dz++ {
				pos := miner.Pos{X: drop.X + dx, Y: drop.Y + dy, Z: drop.Z + dz}
				if pos != start && grid.standing(pos) {
					goals = append(goals, pos)
				}
			}
		}
	}
	options := miner.DefaultOptions()
	options.MaxExpansions = 200
	options.MinY, options.MaxY = start.Y-3, start.Y+3
	plan, ok := miner.PlanToAny(grid, start, miner.Pos{Z: 1}, goals, options)
	if !ok || len(plan.Steps) == 0 || len(plan.Steps) > b.job.Config.MaxTravel {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures = plan.Steps, p.Position, p.Tick, 0
	return true
}

func (b *AutoBuilder) retreatFromThreat(w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	if n == nil || b.job == nil || !b.job.Config.automatic() || b.movementOwned(w) {
		return false
	}
	if n.retreat && len(n.route) != 0 {
		return b.driveMovement(w, p)
	}
	enemy := b.nearbyThreat(w, p.Position)
	if enemy == nil || !w.Self.OnGround {
		return false
	}
	grid := builderWalkGrid{builder: b, world: w}
	feet := miner.Pos(builderFloor(p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})))
	best := p.Position.Sub(enemy.Pos).LenSqr()
	var step miner.Step
	for _, dir := range [...]miner.Pos{{X: -1}, {Z: -1}, {X: 1}, {Z: 1}} {
		next := miner.Pos{X: feet.X + dir.X, Y: feet.Y, Z: feet.Z + dir.Z}
		pose := builderCenter(mcstructure.Pos(next)).Add(mgl32.Vec3{0, EyeHeight - 0.5, 0})
		if d := pose.Sub(enemy.Pos).LenSqr(); d > best && grid.standing(next) && miner.Standable(grid, next) {
			best, step = d, miner.Step{Feet: next, Dir: dir}
		}
	}
	if step.Dir == (miner.Pos{}) {
		return false
	}
	n.route, n.ref, n.lastMove, n.failures, n.retreat = []miner.Step{step}, p.Position, p.Tick, 0, true
	return b.driveMovement(w, p)
}

// driveMovement only presses normal device keys. Server/client position remains authoritative.
func (b *AutoBuilder) driveMovement(w *World, p *packet.PlayerAuthInput) bool {
	n := b.navigator
	if n == nil || len(n.route) == 0 {
		return false
	}
	select {
	case err := <-n.errors:
		b.stopNavigation()
		b.addJobEvent("Movement device: " + err.Error())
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
	if !(builderWalkGrid{builder: b, world: w}).standing(step.Feet) {
		b.stopNavigation()
		b.addJobEvent("The walking route changed")
		return false
	}
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	dx := float32(step.Feet.X) + 0.5 - feet.X()
	dz := float32(step.Feet.Z) + 0.5 - feet.Z()
	dy := float32(step.Feet.Y) - feet.Y()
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
		b.stopNavigation()
		b.addJobEvent("Movement stalled. Reposition the player or recalculate.")
		return false
	}
	wanted := float32(math.Atan2(float64(-dx), float64(dz)) * 180 / math.Pi)
	keys := keysForWorldYaw(p.Yaw, wanted)
	if step.Kind == miner.Up && w.Self.OnGround && dy > 0.2 {
		keys += "J"
	}
	n.hold(keys)
	if n.retreat {
		b.activity = "Retreating from a nearby hostile"
	} else {
		b.activity = fmt.Sprintf("Walking to %d %d %d", step.Feet.X, step.Feet.Y, step.Feet.Z)
	}
	return true
}
