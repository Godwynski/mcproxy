package hack

import (
	"maps"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// tunableBlock reports whether the block rid in target's place becomes right by clicking it: a door to
// open, a repeater to set, dirt to till, a cake that gets its candle.
func (b *AutoBuilder) tunableBlock(target mcstructure.PlacedBlock, rid uint32) bool {
	actual, properties, known := mcstructure.VanillaState(rid)
	if !known || mcstructure.SameWhenPlaced(rid, target.Name, target.States) {
		return false
	}
	if mcstructure.Topping(target.Name) != "" {
		return actual == "minecraft:cake" && properties["bite_counter"] == int32(0)
	}
	if mcstructure.Tool(target.Name) != "" {
		return actual == "minecraft:dirt" || actual == "minecraft:grass_block"
	}
	if mcstructure.CanonicalBlockName(target.Name) == "minecraft:daylight_detector" {
		return mcstructure.CanonicalBlockName(actual) == "minecraft:daylight_detector"
	}
	key := mcstructure.ClickedState(target.Name)
	if key == "" || target.States[key] == nil || properties[key] == nil {
		return false
	}
	candidate := maps.Clone(properties)
	candidate[key] = target.States[key]
	return mcstructure.SameWhenPlaced(mcstructure.HashBlockState(actual, candidate), target.Name, target.States)
}

func isBuilderTool(item, tool string) bool {
	return item == "minecraft:"+tool || (tool == "hoe" || tool == "shovel") && strings.HasSuffix(item, "_"+tool)
}

// toolSlot is the hotbar slot with a hoe, shovel, candle (see mcstructure.Tool) or empty bucket, or -1. With a ctx it pulls
// the tool from the inventory; wait means that is under way.
func (b *AutoBuilder) toolSlot(ctx Ctx, w *World, tool string) (slot int, wait bool) {
	for i, it := range w.Inventory[:min(36, len(w.Inventory))] {
		if it.Stack.Count == 0 || !isBuilderTool(w.ItemName(it), tool) {
			continue
		}
		if i < 9 {
			return i, false
		}
		if ctx != nil && b.autoPull.Value && b.stageToHotbar(ctx, w, i) {
			b.invCooldown = builderInvCooldownTicks
		}
		return -1, b.autoPull.Value
	}
	return -1, false
}

// untilled reports whether the plan wants farmland or a path right under pos that is still to be made.
func (b *AutoBuilder) untilled(w *World, pos mcstructure.Pos) bool {
	i, ok := b.blueprint.ByPos[mcstructure.Pos{X: pos.X, Y: pos.Y - 1, Z: pos.Z}]
	if !ok || mcstructure.Tool(b.blueprint.Blocks[i].Name) == "" {
		return false
	}
	state, _, _ := b.classifyWorldCell(w, b.blueprint.Blocks[i])
	return state != cellDone
}

// hingeWaits reports whether a door has to wait for the blocks beside it, because the game would hang it
// on the wrong side now. It does not wait for a door on its right, so two doors never wait for each other.
func (b *AutoBuilder) hingeWaits(w *World, door mcstructure.PlacedBlock) bool {
	left, right, ok := mcstructure.DoorSides(door)
	if !ok {
		return false
	}
	solid := func(p mcstructure.Pos) bool { ok, _ := b.supportAt(w, p); return ok }
	isDoor := func(p mcstructure.Pos) bool {
		_, _, name := b.blockInfoAt(w, p)
		return strings.HasSuffix(name, "_door")
	}
	now := mcstructure.HingeRight(left, right, solid, isDoor)
	if now == door.HingeRight {
		return false
	}
	coming := func(p mcstructure.Pos) string { // what the build still puts there
		i, ok := b.blueprint.ByPos[p]
		if !ok || b.skipCells[p] || b.attempts[p] >= b.maxAttempts.Value || !b.scoped(b.blueprint.Blocks[i]) {
			return ""
		}
		return b.blueprint.Blocks[i].Name
	}
	return now != mcstructure.HingeRight(left, right,
		func(p mcstructure.Pos) bool {
			name := coming(p)
			return solid(p) || name != "" && !mcstructure.IsNonSolidBlock(name)
		},
		func(p mcstructure.Pos) bool {
			return isDoor(p) || p == left && strings.HasSuffix(coming(p), "_door")
		})
}

// toTune reports whether block stands there and only needs clicks. Doors and the like that stood there
// before the build are left alone unless the job may replace blocks.
func (b *AutoBuilder) toTune(w *World, block mcstructure.PlacedBlock) bool {
	if b.skipCells[block.Pos] || b.attempts[block.Pos] >= b.maxAttempts.Value || !b.scoped(block) ||
		!b.job.Config.Replace && !b.tuneOwned[block.Pos] && mcstructure.Tool(block.Name) == "" {
		return false
	}
	loaded, rid, _ := b.blockInfoAt(w, block.Pos)
	return loaded && b.tunableBlock(block, rid)
}

// walkToTune goes to the nearest block that only needs clicks.
func (b *AutoBuilder) walkToTune(w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.automatic() || w.Self.Tick < b.navigator.nextPlan[walkTouch] {
		return false
	}
	var targets []mcstructure.Pos
	for _, block := range b.blueprint.Blocks {
		if !b.toTune(w, block) {
			continue
		}
		if tool := mcstructure.Tool(block.Name); tool != "" {
			if slot, wait := b.toolSlot(nil, w, tool); slot < 0 && !wait {
				continue
			}
		}
		targets = append(targets, block.Pos)
	}
	return len(targets) > 0 && b.planMovement(w, p.Position, targets, walkTouch)
}

// missingTool names the tool that dirt in the plan is waiting for and the player does not carry.
func (b *AutoBuilder) missingTool(w *World) (tool string, at mcstructure.Pos) {
	for _, block := range b.blueprint.Blocks {
		if tool := mcstructure.Tool(block.Name); tool != "" && b.toTune(w, block) {
			if slot, wait := b.toolSlot(nil, w, tool); slot < 0 && !wait {
				return tool, block.Pos
			}
		}
	}
	return "", mcstructure.Pos{}
}

func (b *AutoBuilder) tryTuneState(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil {
		return false
	}
	held := w.Self.HeldSlot
	if held < 0 || held >= min(9, len(w.Inventory)) || p.InputData.Len() <= packet.InputFlagSneaking ||
		p.InputData.Load(packet.InputFlagSneaking) {
		return false
	}
	return b.eachNearby(p.Position, func(pos mcstructure.Pos) bool {
		i, exists := b.blueprint.ByPos[pos]
		if !exists || !b.toTune(w, b.blueprint.Blocks[i]) || b.places.skipped(pos, p.Tick) {
			return false
		}
		block := b.blueprint.Blocks[i]
		slot := held
		plan, ok := b.interactionFace(w, p.Position, pos)
		if tool := mcstructure.Tool(block.Name); tool != "" {
			var wait bool
			if slot, wait = b.toolSlot(ctx, w, tool); slot < 0 {
				return wait
			}
			plan = mcstructure.PlacementPlan{Target: pos, Support: pos, Face: 1, Clicked: [3]float32{0.5, 1, 0.5}}
			if mcstructure.Topping(block.Name) != "" {
				plan.Clicked[1] = 0.5
			}
			if above, _ := b.supportAt(w, mcstructure.Pos{X: pos.X, Y: pos.Y + 1, Z: pos.Z}); above || !b.canClick(w, p.Position, plan, b.reach.Value) {
				return false
			}
			if ok = true; slot != held {
				b.borrowBuilderSlot(ctx, w, slot)
				b.swapSettle = 1
				return true
			}
		}
		if !ok || !injectClickBlockFace(w, p, protocol.BlockPos{pos.X, pos.Y, pos.Z}, plan.Face,
			mgl32.Vec3(plan.Clicked), slot, w.Inventory[slot]) {
			return false
		}
		_, was, _ := b.blockInfoAt(w, pos)
		b.places.send(pos, p.Tick, slot, builderPlaceMeta{block: block, adjusting: true, was: was, before: was})
		b.attempts[pos]++
		b.activity = "Adjusting the state of " + block.Name
		return true
	})
}
