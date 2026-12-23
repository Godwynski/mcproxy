package hack

import (
	"fmt"
	"slices"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// builderSupportWanted is how many ticks AutoBuild looks for support blocks in storage and shulker boxes after
// it missed some.
const builderSupportWanted = 200

func (b *AutoBuilder) tryScaffold(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if !b.maySupport() {
		return false
	}
	name := b.job.Config.Scaffold
	slot, wait := b.supportSlot(ctx, w)
	if slot < 0 {
		if !wait && b.tick >= b.supportWanted {
			b.eachNearby(p.Position, func(target mcstructure.Pos) bool {
				i, ok := b.blueprint.ByPos[target]
				if ok = ok && b.needsSupport(w, b.blueprint.Blocks[i]); ok {
					b.supportWanted = b.tick + builderSupportWanted
				}
				return ok
			})
		}
		return wait
	}
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	return b.eachNearby(p.Position, func(target mcstructure.Pos) bool {
		i, ok := b.blueprint.ByPos[target]
		if !ok {
			return false
		}
		if !b.needsSupport(w, b.blueprint.Blocks[i]) {
			return false
		}
		// A cell next to the block that lets it be placed (not every one does: a top slab needs a side),
		// or else the highest cell below that one that can carry a column up to it. With nothing to build
		// on, Air place puts the support itself in the air.
		var candidates, besides []mcstructure.Pos
		for _, off := range [][3]int32{{0, -1, 0}, {1, 0, 0}, {-1, 0, 0}, {0, 0, 1}, {0, 0, -1}} {
			beside := mcstructure.Pos{X: target.X + off[0], Y: target.Y + off[1], Z: target.Z + off[2]}
			if _, helps := mcstructure.PlanPlacement(b.blueprint.Blocks[i], func(pos mcstructure.Pos) (bool, string) {
				if pos == beside {
					return true, name
				}
				return b.supportAt(w, pos)
			}, false); !helps {
				continue
			}
			besides = append(besides, beside)
			for depth := int32(0); depth < 4; depth++ {
				candidates = append(candidates, mcstructure.Pos{X: beside.X, Y: beside.Y - depth, Z: beside.Z})
			}
		}
		if b.airPlace.Value {
			candidates = append(candidates, besides...)
		}
		for i, pos := range candidates {
			if !b.scaffoldSpace(w, feet, pos) {
				continue
			}
			if plan, ok := b.supportPlan(w, p.Position, pos, i >= len(candidates)-len(besides)); ok {
				return b.putSupport(ctx, w, p, pos, plan, slot)
			}
		}
		return false
	})
}

// supportPlan is how a support block gets to pos from where the player stands. With air it may go there with
// nothing to click on, if the job places blocks that way.
func (b *AutoBuilder) supportPlan(w *World, eye mgl32.Vec3, pos mcstructure.Pos, air bool) (mcstructure.PlacementPlan, bool) {
	name := b.job.Config.Scaffold
	rid := mcstructure.HashBlockState(name, nil)
	block := mcstructure.PlacedBlock{Pos: pos, Name: name, ItemName: name, ExactHash: rid, DefaultHash: rid}
	plan, ok := mcstructure.PlanPlacementWhere(block, func(p mcstructure.Pos) (bool, string) { return b.supportAt(w, p) }, false,
		func(plan mcstructure.PlacementPlan) bool {
			return !plan.NeedSneak && b.canClick(w, eye, plan, b.reach.Value)
		})
	if !ok && air && b.airPlace.Value {
		return mcstructure.PlanAirPlacement(block, func(plan mcstructure.PlacementPlan) bool { return b.reachable(w, eye, plan, b.reach.Value) })
	}
	return plan, ok
}

// putSupport takes the support block in slot in hand and puts it down at pos.
func (b *AutoBuilder) putSupport(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos mcstructure.Pos, plan mcstructure.PlacementPlan, slot int) bool {
	if w.Self.HeldSlot != slot {
		b.borrowBuilderSlot(ctx, w, slot)
		if b.realmSafe.Value {
			b.swapSettle = 1
			b.activity = "Selecting temporary support slot"
			return true
		}
	}
	if !b.clickSupport(ctx, w, p, pos, plan, slot) {
		return false
	}
	b.activity = fmt.Sprintf("Placing temporary support at %d %d %d", pos.X, pos.Y, pos.Z)
	return true
}

func (b *AutoBuilder) maySupport() bool {
	return b.job != nil && b.job.Config.Mode != "manual" && b.job.Config.Scaffold != "" && len(b.job.Scaffolds) < b.job.Config.MaxScaffold
}

// needsSupport reports whether want is a block the player carries that can only be placed with a
// temporary support next to it.
func (b *AutoBuilder) needsSupport(w *World, want mcstructure.PlacedBlock) bool {
	if !b.scoped(want) || b.skipCells[want.Pos] || !b.matchesFilter(w, want) || !mcstructure.SupportCanBeRemoved(want) ||
		(findHotbarItemForBlock(w, want) < 0 && findMainInvItemForBlock(w, want) < 0) {
		return false
	}
	if state, _, _ := b.classifyWorldCell(w, want); state != cellEmpty {
		return false
	}
	if _, canPlace := mcstructure.PlanPlacement(want, func(pos mcstructure.Pos) (bool, string) {
		return b.supportAt(w, pos)
	}, false); canPlace {
		return false
	}
	_, inAir := mcstructure.PlanAirPlacement(want, nil)
	return !inAir || !b.airPlace.Value // else it needs another place to stand, not a support
}

func (b *AutoBuilder) scaffoldSpace(w *World, feet mgl32.Vec3, pos mcstructure.Pos) bool {
	if _, occupied := b.blueprint.ByPos[pos]; occupied || builderCellOccupied(w, feet, pos) {
		return false
	}
	for _, linked := range b.blueprint.Linked {
		if linked.Pos == pos {
			return false
		}
	}
	for _, scaffold := range b.job.Scaffolds {
		if scaffold.Pos == pos {
			return false
		}
	}
	loaded, _, name := b.blockInfoAt(w, pos)
	return loaded && (name == "minecraft:air" || name == "minecraft:cave_air" || name == "minecraft:void_air")
}

func (b *AutoBuilder) confirmScaffold(pos mcstructure.Pos, rid uint32) {
	if b.job == nil {
		return
	}
	for i := range b.job.Scaffolds {
		scaffold := &b.job.Scaffolds[i]
		if scaffold.Pos == pos {
			scaffold.ID = rid
			scaffold.Confirmed = true
			if err := b.checkpoint(); err != nil {
				b.addJobEvent("Could not save scaffold ownership: " + err.Error())
			}
			return
		}
	}
}

func (b *AutoBuilder) removeScaffoldRecord(pos mcstructure.Pos) {
	if b.job == nil {
		return
	}
	delete(b.looseSeen, pos)
	b.job.Scaffolds = slices.DeleteFunc(b.job.Scaffolds, func(scaffold builderScaffold) bool { return scaffold.Pos == pos })
	if err := b.checkpoint(); err != nil {
		b.addJobEvent("Could not save scaffold cleanup: " + err.Error())
	}
}

// checkSupports compares the support blocks on record with the world: it drops those that are gone or that
// someone put another block in place of, and confirms those whose answer came after Stop.
func (b *AutoBuilder) checkSupports(w *World) {
	if w == nil || w.Self.Dimension != b.originDim {
		return
	}
	for _, s := range slices.Clone(b.job.Scaffolds) {
		switch loaded, rid, _ := b.blockInfoAt(w, s.Pos); {
		case !loaded:
		case rid != s.ID:
			b.removeScaffoldRecord(s.Pos)
		case !s.Confirmed:
			b.confirmScaffold(s.Pos, rid)
		}
	}
}

// builderCleanWalks is how many walks in a row may bring no support block down before cleaning gives up.
const builderCleanWalks = 4

// takeLoose removes the support blocks that hang up on the build and are not needed any more. They go while the
// player is up there too: from the ground they are out of reach. With walk it goes to each of them once.
func (b *AutoBuilder) takeLoose(ctx Ctx, w *World, p *packet.PlayerAuthInput, walk bool) bool {
	var far []mcstructure.Pos
	for _, s := range b.job.Scaffolds {
		under := mcstructure.Pos{X: s.Pos.X, Y: s.Pos.Y - 1, Z: s.Pos.Z}
		if stands, _ := b.supportAt(w, under); stands || !s.Confirmed || b.holdsUp(w, s.Pos) {
			continue
		}
		if b.startExcavation(ctx, w, p, s.Pos, "scaffold") {
			return true
		}
		if walk && !b.looseSeen[s.Pos] {
			far = append(far, s.Pos)
		}
	}
	for _, pos := range far {
		if b.looseSeen == nil {
			b.looseSeen = map[mcstructure.Pos]bool{}
		}
		b.looseSeen[pos], b.navigator.nextPlan[walkTouch] = true, 0
		if b.planMovement(w, p.Position, []mcstructure.Pos{pos}, walkTouch) {
			return true
		}
	}
	return false
}

// holdsUp reports whether a block next to the support at pos is still to be placed.
func (b *AutoBuilder) holdsUp(w *World, pos mcstructure.Pos) bool {
	for _, n := range builderFaceNormal {
		i, ok := b.blueprint.ByPos[mcstructure.Pos{X: pos.X + int32(n[0]), Y: pos.Y + int32(n[1]), Z: pos.Z + int32(n[2])}]
		if ok && b.attempts[b.blueprint.Blocks[i].Pos] < b.maxAttempts.Value {
			if state, _, _ := b.classifyWorldCell(w, b.blueprint.Blocks[i]); state == cellEmpty {
				return true
			}
		}
	}
	return false
}

func (b *AutoBuilder) cleanScaffolding(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.cleaning {
		return false
	}
	if b.climb.on { // down first, taking the pillar along
		b.climb.phase, b.climb.ticks = areaClimbDown, 0
		return true
	}
	b.checkSupports(w)
	if d := &b.drain; d.dug != nil && !b.ownsSupport(*d.dug) {
		d.dug, d.settle = nil, b.tick+builderRefillWait
	}
	if b.tick < b.drain.settle || b.wadeOut(w, p) {
		return true
	}
	if d := &b.drain; d.goal != nil && !b.ownsSupport(*d.goal) {
		d.goal, d.failed = nil, nil // the bridge may lead to the others too
	}
	bridging := b.drain.goal != nil // the player stands on the way to it, not on a pillar to come down from
	if !bridging && b.comeDown(ctx, w, p) {
		return true
	}
	if !bridging && b.job.Config.automatic() && !b.movementOwned(w) && w.Self.Tick < b.navigator.nextPlan[walkDown] && !b.navigator.noDown &&
		len(b.waysDown(w, standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})))) > 0 {
		return true // do not dig away the only way down before looking for the way to it
	}
	// A stone laid on the way to a source can turn the water, and taking it back turns it again: not forever.
	if b.mayDrain() && b.drain.bridges < builderBridges/4 && slices.ContainsFunc(b.job.Scaffolds, func(s builderScaffold) bool { return b.refills(w, s.Pos) >= 0 }) {
		b.navigator.nowhere, b.navigator.missed = true, nil // or the water comes back where they go
		laid := len(b.job.Scaffolds)
		if b.stopWater(ctx, w, p, false) {
			b.drain.bridges += max(0, len(b.job.Scaffolds)-laid)
			return true
		}
	}
	var far []mcstructure.Pos
	floods := b.floods(w)
	for i := len(b.job.Scaffolds) - 1; i >= 0; i-- {
		scaffold := b.job.Scaffolds[i]
		loaded, _, name := b.blockInfoAt(w, scaffold.Pos)
		if !loaded {
			continue
		}
		if floods[scaffold.Pos] {
			continue
		}
		if scaffold.Confirmed && b.startExcavation(ctx, w, p, scaffold.Pos, "scaffold") {
			b.cleanWalks, b.drain.air = 0, 0
			return true
		}
		if b.excavation.tries[scaffold.Pos] < b.maxAttempts.Value && !builderHazard(name) {
			far = append(far, scaffold.Pos)
		}
	}
	if len(far) > 0 && b.cleanWalks < builderCleanWalks && b.job.Config.automatic() && !b.movementOwned(w) {
		if w.Self.Tick < b.navigator.nextPlan[walkTouch] {
			return true
		}
		if b.planMovement(w, p.Position, far, walkTouch) {
			b.cleanWalks++
			return true
		}
	}
	if len(floods) > 0 && (b.bridge(ctx, w, p, around(far...)) || b.takeStones(ctx, w, p, floods)) {
		b.drain.air = 0
		return true
	}
	// No way is found from the air, such as on a step down, nor while the last water is still running off.
	if d := &b.drain; (!w.Self.OnGround || len(b.job.Scaffolds) > 0) && d.air < builderDrainWait {
		wait := 1
		if w.Self.OnGround {
			wait = 10 // looking again takes time
		}
		d.air, d.settle = d.air+wait, b.tick+uint64(wait)
		return true
	}
	n, last, wet := len(b.job.Scaffolds), b.drain.left, b.drain.bridges > 0 || b.drain.daring
	b.cleanWalks, b.drain.bridges, b.drain.settle, b.drain.home, b.drain.goal, b.drain.failed, b.drain.air, b.drain.daring = 0, 0, 0, nil, nil, nil, 0, false
	if b.drain.left = n; n > 0 && wet && (last == 0 || n < last) {
		return true // the water runs differently now that others are gone: from the start with what is left
	}
	b.cleaning, b.drain.left = false, 0
	if b.cleanupOnly {
		b.cleanupOnly = false
		b.job.State = "paused"
		b.setEnabled(false)
		_ = b.OnDisable(ctx, w)
	}
	if n != 0 {
		at := b.job.Scaffolds[n-1].Pos
		left := fmt.Sprintf("%d support blocks are out of reach", n)
		if n == 1 {
			left = "1 support block is out of reach"
		}
		b.addJobEvent(fmt.Sprintf("%s. Stand near %d %d %d and press Remove scaffolding.", left, at.X, at.Y, at.Z))
	}
	return true
}
