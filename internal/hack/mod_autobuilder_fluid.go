package hack

import (
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	builderWaterBucket = "minecraft:water_bucket"
	builderPoolTicks   = 10 // how long a look at a pool is good for while nothing gets placed
)

// builderPool is planned water or lava that is connected at one height.
type builderPool struct {
	held    bool // a floor and walls keep it in, or it runs out where the plan has it run
	open    bool // it runs out where the plan has nothing to stop it
	falls   bool // the plan has some of it run out
	size    int  // cells that a bucket or the water beside them can still fill, and the full ones
	sources int  // cells that are full already
	tick    uint64
	placed  int
}

type builderPools struct {
	plan     *mcstructure.Blueprint
	cells    []int                      // planned water and lava and waterlogged blocks, as indexes into plan.Blocks
	linked   map[mcstructure.Pos]string // upper halves of doors and the like
	endless  bool                       // some water of it refills itself
	at       map[mcstructure.Pos]*builderPool
	refillAt uint64
	waits    map[int32]bool // answers of poolWaits for this tick
	waitsAt  uint64
	settled  map[int32]bool // answers of settled for settledAt
	settleAt [2]uint64
}

func (b *AutoBuilder) fluids() *builderPools {
	f := &b.poolState
	if f.plan != b.blueprint {
		*f = builderPools{plan: b.blueprint, at: map[mcstructure.Pos]*builderPool{}, linked: map[mcstructure.Pos]string{}}
		var water []mcstructure.Pos
		for i, block := range b.blueprint.Blocks {
			fluid := mcstructure.Fluid(block.Name)
			if fluid == "water" || block.Waterlogged {
				water = append(water, block.Pos)
			}
			if fluid != "" || block.Waterlogged {
				f.cells = append(f.cells, i)
			}
		}
		for _, block := range b.blueprint.Linked {
			f.linked[block.Pos] = block.Name
		}
		f.endless = mcstructure.WaterBuckets(water) < len(water)
	}
	return f
}

func beside(pos, side mcstructure.Pos) mcstructure.Pos {
	return mcstructure.Pos{X: pos.X + side.X, Y: pos.Y + side.Y, Z: pos.Z + side.Z}
}

// sourceAt is the fluid that has its source at pos. A waterlogged block is one like any water.
func (b *AutoBuilder) sourceAt(w *World, pos mcstructure.Pos) string {
	_, rid, name := b.blockInfoAt(w, pos)
	if fluid := mcstructure.FluidSource(rid); fluid != "" {
		return fluid
	}
	if w.WaterloggedAt != nil && xray.HoldsWater(name) && w.WaterloggedAt(pos.X, pos.Y, pos.Z) {
		return "water"
	}
	return ""
}

// plannedFluid is the fluid that the build still puts, or has put, at pos.
func (b *AutoBuilder) plannedFluid(w *World, pos mcstructure.Pos) string {
	i, ok := b.blueprint.ByPos[pos]
	if !ok || b.skipCells[pos] || !b.scoped(b.blueprint.Blocks[i]) {
		return ""
	}
	if block := b.blueprint.Blocks[i]; !block.Waterlogged {
		return mcstructure.Fluid(block.Name)
	}
	if _, _, name := b.blockInfoAt(w, pos); mcstructure.IsReplaceableBlock(name) || b.sourceAt(w, pos) == "water" {
		return "water"
	}
	return "" // it stands there dry
}

// now is what goes into block's cell next: the water that a waterlogged block stands in goes first. Where
// that water would run out, the block is built dry.
func (b *AutoBuilder) now(w *World, block mcstructure.PlacedBlock) mcstructure.PlacedBlock {
	if !block.Waterlogged || b.plannedFluid(w, block.Pos) == "" || b.sourceAt(w, block.Pos) == "water" || b.pool(w, block.Pos).open {
		return block
	}
	return block.Water()
}

// dry counts the blocks of the plan that should stand in water and do not.
func (b *AutoBuilder) dry(w *World) (n int) {
	for _, i := range b.fluids().cells {
		block := b.blueprint.Blocks[i]
		if state, _, _ := b.classifyWorldCell(w, block); block.Waterlogged && state == cellDone && b.scoped(block) && b.sourceAt(w, block.Pos) != "water" {
			n++
		}
	}
	return n
}

// stops reports whether the block at pos keeps fluid in for good.
func (b *AutoBuilder) stops(w *World, pos mcstructure.Pos, fluid string) bool {
	_, _, name := b.blockInfoAt(w, pos)
	return xray.StopsFluid(name, fluid) && !(b.job != nil && slices.ContainsFunc(b.job.Scaffolds, func(s builderScaffold) bool { return s.Pos == pos }))
}

// willStop reports whether the plan still puts a block at pos that keeps fluid in.
func (b *AutoBuilder) willStop(w *World, pos mcstructure.Pos, fluid string) bool {
	if loaded, _, _ := b.blockInfoAt(w, pos); !loaded {
		return true // nobody knows yet
	}
	if name := b.fluids().linked[pos]; name != "" {
		return xray.StopsFluid(name, fluid)
	}
	i, ok := b.blueprint.ByPos[pos]
	return ok && !b.skipCells[pos] && b.scoped(b.blueprint.Blocks[i]) &&
		(xray.StopsFluid(b.blueprint.Blocks[i].Name, fluid) || b.plannedFluid(w, pos) == fluid)
}

// pool looks at the planned pool that pos is part of.
func (b *AutoBuilder) pool(w *World, pos mcstructure.Pos) *builderPool {
	f, fluid := b.fluids(), b.plannedFluid(w, pos)
	if p := f.at[pos]; p != nil && p.placed == b.placedCount && b.tick < p.tick+builderPoolTicks {
		return p
	}
	p := &builderPool{held: true, tick: b.tick, placed: b.placedCount}
	border := func(at mcstructure.Pos) {
		switch {
		case b.stops(w, at, fluid) || b.sourceAt(w, at) == fluid:
		case fluid == "water" && b.blueprint.Flows[at]:
			p.falls = true
		default:
			p.held = false
			p.open = p.open || !b.willStop(w, at, fluid)
		}
	}
	f.at[pos] = p
	for cells := []mcstructure.Pos{pos}; len(cells) > 0; cells = cells[1:] {
		if b.sourceAt(w, cells[0]) == fluid {
			p.sources++
			p.size++
		} else if b.attempts[cells[0]] < b.maxAttempts.Value {
			p.size++
		}
		border(beside(cells[0], mcstructure.Pos{Y: -1}))
		for _, side := range mcstructure.Sides {
			next := beside(cells[0], side)
			switch {
			case f.at[next] == p:
			case b.plannedFluid(w, next) == fluid:
				f.at[next] = p
				cells = append(cells, next)
			default:
				border(next)
			}
		}
	}
	return p
}

// fullSides counts the sources of fluid beside pos. With sent, buckets on their way count too.
func (b *AutoBuilder) fullSides(w *World, pos mcstructure.Pos, fluid string, sent bool) (n int) {
	for _, side := range mcstructure.Sides {
		next := beside(pos, side)
		if b.sourceAt(w, next) == fluid || sent && b.plannedFluid(w, next) == fluid && b.places.busy(next) {
			n++
		}
	}
	return n
}

// fillsItself reports whether water is about to become a source at pos without a bucket.
func (b *AutoBuilder) fillsItself(w *World, pos mcstructure.Pos) bool {
	below := beside(pos, mcstructure.Pos{Y: -1})
	return b.plannedFluid(w, pos) == "water" && b.sourceAt(w, pos) != "water" && b.fullSides(w, pos, "water", false) >= 2 && b.pool(w, pos).held &&
		(b.stops(w, below, "water") || b.sourceAt(w, below) == "water")
}

// settled reports whether every other block of the build up to layer y stands, so that water let run there
// runs where the plan has it.
func (b *AutoBuilder) settled(w *World, y int32) bool {
	f := b.fluids()
	if now := [2]uint64{b.tick / builderPoolTicks, uint64(b.placedCount)}; f.settled == nil || f.settleAt != now {
		f.settled, f.settleAt = map[int32]bool{}, now
	}
	done, known := f.settled[y]
	if !known {
		done = !slices.ContainsFunc(b.blueprint.Blocks, func(block mcstructure.PlacedBlock) bool {
			if block.Layer > y || block.Waterlogged || mcstructure.Fluid(block.Name) != "" || !b.scoped(block) || b.skipCells[block.Pos] ||
				b.attempts[block.Pos] >= b.maxAttempts.Value {
				return false
			}
			state, _, _ := b.classifyWorldCell(w, block)
			return state != cellDone && (state != cellWrong || b.repairing) // something else that stays there
		})
		f.settled[y] = done
	}
	return done
}

// waitsForPool reports whether block has to wait: water and lava for a floor and walls, or for the water
// beside it that saves the bucket, a waterlogged block for the rest of its pool, which a bucket can only be
// filled from while it is open water, and any block for the water or lava planned right under it.
func (b *AutoBuilder) waitsForPool(w *World, block mcstructure.PlacedBlock) bool {
	f := b.fluids()
	if len(f.cells) == 0 {
		return false
	}
	fluid := mcstructure.Fluid(block.Name)
	if fluid == "" {
		if block.Waterlogged && b.plannedFluid(w, block.Pos) != "" {
			if p := b.pool(w, block.Pos); !p.open && p.sources < p.size {
				return true
			}
		}
		below := beside(block.Pos, mcstructure.Pos{Y: -1})
		fluid = b.plannedFluid(w, below)
		return fluid != "" && b.sourceAt(w, below) != fluid && b.attempts[below] < b.maxAttempts.Value &&
			!(b.blueprint.Blocks[b.blueprint.ByPos[below]].Waterlogged && b.pool(w, below).open)
	}
	p := b.pool(w, block.Pos)
	if !p.held || b.fillsItself(w, block.Pos) || p.falls && !b.settled(w, block.Layer) {
		return true
	}
	if fluid != "water" || b.fullSides(w, block.Pos, fluid, true) > 0 {
		return false
	}
	started := p.sources > 0 // then it grows from there: three in a row are the least that refills itself
	for pos := range b.places.inFlight {
		started = started || f.at[pos] == p
	}
	return started
}

// inPool reports whether water or lava poured at pos would run over a player at feet.
func (b *AutoBuilder) inPool(w *World, feet mgl32.Vec3, pos mcstructure.Pos) bool {
	p, cell := b.pool(w, pos), mcstructure.Pos(posFromVec3(feet))
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			for dy := int32(-1); dy <= 1; dy++ {
				if at := beside(cell, mcstructure.Pos{X: dx, Y: dy, Z: dz}); (b.fluids().at[at] == p || p.falls && b.blueprint.Flows[at]) && playerIntersectsBlock(feet, at) {
					return true
				}
			}
		}
	}
	return false
}

// poolWaits reports whether layer y has water or lava to pour first. The next layer would wall the player in.
func (b *AutoBuilder) poolWaits(w *World, y int32) bool {
	f := b.fluids()
	if len(f.cells) == 0 {
		return false
	}
	if f.waits == nil || f.waitsAt != b.tick {
		f.waits, f.waitsAt = map[int32]bool{}, b.tick
	}
	waits, known := f.waits[y]
	if !known {
		waits = b.layerPours(w, y)
		f.waits[y] = waits
	}
	return waits
}

func (b *AutoBuilder) layerPours(w *World, y int32) bool {
	for _, i := range b.fluids().cells {
		block := b.blueprint.Blocks[i]
		if block.Layer != y || !b.scoped(block) || b.skipCells[block.Pos] || b.attempts[block.Pos] >= b.maxAttempts.Value {
			continue
		}
		fluid := b.plannedFluid(w, block.Pos)
		if fluid == "" || b.sourceAt(w, block.Pos) == fluid || !b.pool(w, block.Pos).held || b.pool(w, block.Pos).falls && !b.settled(w, y) {
			continue
		}
		block = b.now(w, block)
		if findHotbarItemForBlock(w, block) >= 0 || findMainInvItemForBlock(w, block) >= 0 || b.fillsItself(w, block.Pos) ||
			fluid == "water" && builderItemCount(w, "minecraft:bucket") > 0 && len(b.springs(w)) > 0 {
			return true
		}
	}
	return false
}

// springs are the cells of the build that are full of water and fill up again when a bucket empties them.
func (b *AutoBuilder) springs(w *World) (out []mcstructure.Pos) {
	f := b.fluids()
	if !f.endless {
		return nil
	}
	for _, i := range f.cells {
		pos := b.blueprint.Blocks[i].Pos
		if _, rid, _ := b.blockInfoAt(w, pos); mcstructure.FluidSource(rid) != "water" || b.fullSides(w, pos, "water", false) < 2 ||
			!b.stops(w, beside(pos, mcstructure.Pos{Y: -1}), "water") && b.sourceAt(w, beside(pos, mcstructure.Pos{Y: -1})) != "water" {
			continue
		}
		if covered, _ := b.supportAt(w, beside(pos, mcstructure.Pos{Y: 1})); !covered {
			out = append(out, pos)
		}
	}
	return out
}

// waterBuckets is how many full buckets the last n water cells take, and how many of the empty ones carried
// can be filled again.
func (b *AutoBuilder) waterBuckets(w *World, n int) (need, refills int) {
	if !b.fluids().endless {
		return n, 0
	}
	if len(b.springs(w)) > 0 {
		return min(n, 1), min(n, 1, builderItemCount(w, "minecraft:bucket"))
	}
	most := 0
	for _, i := range b.fluids().cells {
		if pos := b.blueprint.Blocks[i].Pos; b.plannedFluid(w, pos) == "water" {
			most = max(most, b.pool(w, pos).sources)
		}
	}
	return min(n, max(1, mcstructure.EndlessWater-most)), 0
}

// refill takes a bucket of water out of the pool where the water comes back, to fill the rest with it.
func (b *AutoBuilder) refill(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	f := b.fluids()
	if !f.endless || builderItemCount(w, builderWaterBucket) > 0 || builderItemCount(w, "minecraft:bucket") == 0 {
		return false
	}
	wanted := false
	for _, i := range f.cells {
		block := b.blueprint.Blocks[i]
		wanted = wanted || b.plannedFluid(w, block.Pos) == "water" && b.sourceAt(w, block.Pos) != "water" && !b.fillsItself(w, block.Pos) &&
			b.pool(w, block.Pos).held && (!b.pool(w, block.Pos).falls || b.settled(w, block.Layer))
	}
	if !wanted {
		return false
	}
	springs := b.springs(w)
	for _, pos := range springs {
		plan := mcstructure.PlacementPlan{Target: pos, Support: pos, Face: 1, Clicked: [3]float32{0.5, 0.875, 0.5}}
		if !b.reachable(w, p.Position, plan, b.reach.Value) {
			continue
		}
		slot, wait := b.toolSlot(ctx, w, "bucket")
		if slot < 0 {
			return wait
		}
		if slot != w.Self.HeldSlot {
			b.borrowBuilderSlot(ctx, w, slot)
			b.swapSettle = 1
			return true
		}
		b.activity = "Filling a bucket from the pool"
		if p.Tick >= f.refillAt && injectClickBlockFace(w, p, protocol.BlockPos{pos.X, pos.Y, pos.Z}, plan.Face, plan.Clicked, slot, w.Inventory[slot]) {
			f.refillAt = p.Tick + 20
		}
		return true
	}
	return b.planMovement(w, p.Position, springs, walkNear)
}
