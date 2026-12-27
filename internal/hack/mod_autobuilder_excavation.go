package hack

import (
	"fmt"
	"math"
	"strings"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderExcavation struct {
	breaker     blockBreaker
	active      bool
	rid         uint32
	slot        int
	kind        string
	tries       map[mcstructure.Pos]int
	until       uint64
	pickupSince uint64
	pickupPos   mcstructure.Pos
}

type builderDigGrid struct {
	builderWalkGrid
	wet bool // water may take the place of the block
}

func (g builderDigGrid) Class(p miner.Pos) miner.Class {
	loaded, _, name := g.builder.blockInfoAt(g.world, mcstructure.Pos(p))
	if !loaded {
		return miner.Unknown
	}
	if builderHazard(name) {
		if g.wet && builderWater(name) {
			return miner.Air
		}
		if builderWater(name) || strings.HasSuffix(name, "lava") {
			return miner.Lava
		}
		return miner.Avoid
	}
	if g.builder.isBox(mcstructure.Pos(p)) {
		return miner.Solid // containers are never dug, but this one is the player's own
	}
	return miner.Classify(name)
}

func (b *AutoBuilder) canExcavate(w *World, pos mcstructure.Pos, eye mgl32.Vec3) bool {
	feet := standCell(w, eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	support := mcstructure.Pos{X: feet.X, Y: feet.Y - 1, Z: feet.Z}
	grid := builderDigGrid{builderWalkGrid{builder: b, world: w}, b.ownsSupport(pos)} // cutsOff looks after the player
	if pos == support {                                                               // only our own pillar may go from under the player, one block at a time
		below := grid.Class(miner.Pos{X: pos.X, Y: pos.Y - 1, Z: pos.Z})
		if !b.ownsSupport(pos) || below != miner.Solid && below != miner.Ore && below != miner.Unbreakable {
			return false
		}
	}
	return !builderCellOccupied(w, eye.Sub(mgl32.Vec3{0, EyeHeight, 0}), pos) &&
		miner.SafeToDig(grid, miner.Pos(pos))
}

// stopExcavation gives up the block being broken. The abort waits for the next PlayerAuthInput: BDS kicks
// "for exploiting" when it comes as a PlayerAction packet (measured on 1.26.70).
func (b *AutoBuilder) stopExcavation(w *World) {
	x := &b.excavation
	x.breaker.abort()
	x.active = false
	if w != nil {
		w.Self.setBreaking(breakOwnerAutoBuilder, false)
	}
}

func (b *AutoBuilder) startExcavation(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos mcstructure.Pos, kind string) bool {
	x := &b.excavation
	if x.tries[pos] >= b.maxAttempts.Value || !b.canExcavate(w, pos, p.Position) {
		return false
	}
	_, rid, name := b.blockInfoAt(w, pos)
	if kind != "box" && (mcstructure.IsInteractiveBlock(name) || builderStorageBlock(name)) || !strings.HasPrefix(name, "minecraft:") {
		return false
	}
	plan, ok := b.interactionFace(w, p.Position, pos)
	if !ok {
		return false
	}
	bestSlot, bestTicks := -1, math.MaxInt
	kinds := preferredTools(name)
	for i, item := range w.Inventory[:min(9, len(w.Inventory))] {
		itemName := w.ItemName(item)
		if left, _, known := itemDurabilityLeft(w, item); known && left <= b.job.Config.MinTool {
			continue
		}
		if itemName != "" && isProtectedHotbarItem(itemName) {
			usable := false
			for _, tool := range kinds {
				if toolRank(itemName, tool) > 0 {
					usable = true
					break
				}
			}
			if !usable {
				continue
			}
		}
		if kind == "gather" && builderGatherDrop(name, item) == "" {
			continue
		}
		ticks, known := breakTicksFor(w, name, item)
		if known && ticks < bestTicks {
			bestSlot, bestTicks = i, ticks
		}
	}
	if bestSlot < 0 && kind != "gather" && w.Self.HeldSlot >= 0 && w.Self.HeldSlot < min(9, len(w.Inventory)) {
		held := w.Inventory[w.Self.HeldSlot]
		if left, _, known := itemDurabilityLeft(w, held); !known || left > b.job.Config.MinTool {
			if ticks, known := breakTicksFor(w, name, held); known {
				bestSlot, bestTicks = w.Self.HeldSlot, ticks
			}
		}
	}
	if bestSlot < 0 {
		return false
	}
	b.borrowBuilderSlot(ctx, w, bestSlot)
	x.active, x.rid, x.slot, x.kind, x.until = true, rid, bestSlot, kind, p.Tick+uint64(bestTicks)+24
	if x.tries == nil {
		x.tries = make(map[mcstructure.Pos]int)
	}
	x.tries[pos]++
	posPk := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	x.breaker.flushAbort(p)
	x.breaker.start(p, posPk, bestTicks, plan.Face)
	x.breaker.pos = posPk
	w.Self.setBreaking(breakOwnerAutoBuilder, true)
	b.activity = fmt.Sprintf("Breaking %s at %d %d %d", name, pos.X, pos.Y, pos.Z)
	return true
}

func (b *AutoBuilder) advanceExcavation(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	x := &b.excavation
	pos := mcstructure.Pos{X: x.breaker.pos[0], Y: x.breaker.pos[1], Z: x.breaker.pos[2]}
	loaded, rid, name := b.blockInfoAt(w, pos)
	confirmed := loaded && mcstructure.IsReplaceableBlock(name) && !builderHazard(name)
	if confirmed {
		delete(x.tries, pos)
		if x.kind == "repair" || x.kind == "terrain" {
			b.journalChange(pos, x.rid, rid)
		}
		if x.kind == "scaffold" {
			b.removeScaffoldRecord(pos)
		}
		if x.kind == "gather" {
			x.pickupSince, x.pickupPos = b.tick+1, pos
		}
		b.stopExcavation(w)
		b.releaseBorrowedSlot(ctx, w)
		return
	}
	_, visible := b.interactionFace(w, p.Position, pos)
	invalid := !loaded || rid != x.rid || w.Self.HeldSlot != x.slot || !visible || !b.canExcavate(w, pos, p.Position)
	if x.breaker.active {
		x.breaker.step(p, invalid)
	}
	if invalid || p.Tick >= x.until {
		b.stopExcavation(w)
		b.releaseBorrowedSlot(ctx, w)
		b.addJobEvent("Break was interrupted or the server did not confirm it")
	}
}

func (b *AutoBuilder) repairNearby(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.Replace || !b.repairing {
		return false
	}
	return b.eachNearby(p.Position, func(pos mcstructure.Pos) bool {
		i, ok := b.blueprint.ByPos[pos]
		if !ok {
			return false
		}
		block := b.blueprint.Blocks[i]
		state, id, _ := b.classifyWorldCell(w, block)
		return state == cellWrong && b.attempts[pos] < b.maxAttempts.Value && !b.tunableBlock(block, id) &&
			b.scoped(block) && !b.skipCells[pos] && b.startExcavation(ctx, w, p, pos, "repair")
	})
}

func (b *AutoBuilder) eachNearby(eye mgl32.Vec3, fn func(mcstructure.Pos) bool) bool {
	center, reach := builderFloor(eye), int32(math.Ceil(b.reach.Value))
	for y := center.Y - reach; y <= center.Y+reach; y++ {
		for x := center.X - reach; x <= center.X+reach; x++ {
			for z := center.Z - reach; z <= center.Z+reach; z++ {
				if fn(mcstructure.Pos{X: x, Y: y, Z: z}) {
					return true
				}
			}
		}
	}
	return false
}

func builderGatherDrop(name string, item protocol.ItemInstance) string {
	switch name {
	case "minecraft:grass", "minecraft:grass_block", "minecraft:dirt":
		return "minecraft:dirt"
	case "minecraft:stone":
		if itemEnchants(item)[enchantSilkTouch] > 0 {
			return "minecraft:stone"
		}
		return "minecraft:cobblestone"
	case "minecraft:deepslate":
		if itemEnchants(item)[enchantSilkTouch] > 0 {
			return "minecraft:deepslate"
		}
		return "minecraft:cobbled_deepslate"
	case "minecraft:coal_ore", "minecraft:deepslate_coal_ore":
		if itemEnchants(item)[enchantSilkTouch] == 0 {
			return "minecraft:coal"
		}
	case "minecraft:sand", "minecraft:red_sand", "minecraft:cobblestone", "minecraft:cobbled_deepslate",
		"minecraft:netherrack", "minecraft:granite", "minecraft:diorite", "minecraft:andesite":
		return name
	}
	if strings.HasPrefix(name, "minecraft:") && (strings.HasSuffix(name, "_log") || strings.HasSuffix(name, "_wood") ||
		strings.HasSuffix(name, "_stem") || strings.HasSuffix(name, "_hyphae")) {
		return name
	}
	return ""
}

func (b *AutoBuilder) gatherNearby(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.usesGathering() {
		return false
	}
	x := &b.excavation
	if x.pickupSince > 0 && b.tick < x.pickupSince+50 {
		b.activity = "Waiting for gathered items to enter inventory"
		for _, entity := range w.Entities {
			if entity.IsItem() && entity.Pos.Sub(p.Position).LenSqr() < 36 && entity.Pos.Sub(builderCenter(x.pickupPos)).LenSqr() < 9 {
				if b.planPickup(w, p, entity.Pos) {
					return true
				}
			}
		}
		return true
	}
	x.pickupSince = 0
	space := false
	for _, slot := range w.Inventory {
		if slot.Stack.Count == 0 {
			space = true
			break
		}
	}
	if !space {
		b.activity = "Free an inventory slot before gathering"
		return false
	}
	missing := make(map[string]bool)
	for _, material := range b.supplyNeeds(w) {
		if material.Missing > 0 {
			missing[material.ItemName] = true
		}
	}
	if len(missing) == 0 {
		return false
	}
	return b.eachNearby(p.Position, func(pos mcstructure.Pos) bool {
		if !b.job.Config.Gather.Contains(pos) {
			return false
		}
		if _, occupied := b.blueprint.ByPos[pos]; occupied {
			return false
		}
		loaded, _, name := b.blockInfoAt(w, pos)
		if !loaded {
			return false
		}
		drop := builderGatherDrop(name, protocol.ItemInstance{})
		if drop == "" || !missing[drop] {
			return false
		}
		if len(preferredTools(name)) > 0 && preferredTools(name)[0] == "pickaxe" {
			if slot, ok := minerPickFor(w, false, false, b.job.Config.MinTool); !ok || builderGatherDrop(name, w.Inventory[slot]) != drop {
				return false
			}
		}
		return b.startExcavation(ctx, w, p, pos, "gather")
	})
}

func builderCenter(pos mcstructure.Pos) mgl32.Vec3 {
	return mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5}
}
