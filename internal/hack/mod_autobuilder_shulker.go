package hack

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Blocks for a big build do not fit in the inventory, so players carry them in shulker boxes. When the loose
// ones run out, AutoBuild puts a box down next to the player, takes what comes next, breaks the box and picks
// it up again. It builds on only when the box is back.

// builderBox is a shulker box of the player's that stands on the ground, or lies there to be picked up.
type builderBox struct {
	Pos  mcstructure.Pos  `json:"pos"`
	Name string           `json:"name"`
	From *mcstructure.Pos `json:"from,omitempty"` // the chest it goes back to
}

// lentBox is a shulker box in the inventory that came out of a chest: it is put down, used and put back
// before the build goes on, so the chest stays the way the player sorted it.
type lentBox struct {
	from  mcstructure.Pos
	id    int32 // its stack ID
	used  bool
	until uint64 // when AutoBuild gives up on the current step
}

type boxPhase int

const (
	boxFound   boxPhase = iota // it stands there, as far as the job knows
	boxPlacing                 // clicked; the server has not shown it yet
	boxTaken                   // nothing more to take: break it and pick it up
)

type boxWork struct {
	phase  boxPhase
	until  uint64 // when the current wait is over
	retry  uint64 // when a box may be put down again
	opened bool
	opens  int     // clicks on it that did not open it
	before int     // boxes carried before it was put down
	id     int32   // stack ID of the box that was put down
	others []int32 // stack IDs of the boxes carried while this one stands
	lying  uint64  // since when it lies on the ground, broken
}

const (
	builderBoxRetry = 200 // ticks before another try after the server refused a box or no spot was found
	builderBoxLost  = 100 // ticks without a trace of a broken box before AutoBuild goes on without it
	builderBoxSpot  = 60  // ticks to find flat ground for a box from a chest before it goes back unused
	builderBoxBack  = 1200
	builderBoxLies  = 200 // ticks to pick up a broken box before the player is asked to
)

func isShulkerBox(name string) bool { return strings.HasSuffix(name, "shulker_box") }

// boxItems counts what a carried shulker box holds, by item name.
func boxItems(w *World, stack protocol.ItemInstance) map[string]int {
	if stack.Stack.Count == 0 || !isShulkerBox(w.ItemName(stack)) {
		return nil
	}
	items, _ := stack.Stack.NBTData["Items"].([]any)
	out := make(map[string]int, len(items))
	for _, it := range items {
		if tag, ok := it.(map[string]any); ok {
			name, _ := tag["Name"].(string)
			count, _ := tag["Count"].(uint8)
			out[name] += int(count)
		}
	}
	return out
}

// boxedItems counts what all carried shulker boxes hold.
func boxedItems(w *World) map[string]int {
	out := map[string]int{}
	for _, stack := range w.Inventory[:min(36, len(w.Inventory))] {
		for name, count := range boxItems(w, stack) {
			out[name] += count
		}
	}
	return out
}

func carriedBoxes(w *World) (n int) {
	for _, stack := range w.Inventory[:min(36, len(w.Inventory))] {
		if stack.Stack.Count > 0 && isShulkerBox(w.ItemName(stack)) {
			n++
		}
	}
	return n
}

func freeSlots(w *World) (n int) {
	for _, stack := range w.Inventory[:min(36, len(w.Inventory))] {
		if stack.Stack.Count == 0 {
			n++
		}
	}
	return n
}

// isBox reports whether pos holds the box that the job put down.
func (b *AutoBuilder) isBox(pos mcstructure.Pos) bool {
	return b.job != nil && b.job.Box != nil && b.job.Box.Pos == pos
}

// setBox records the box on the ground, so that a restart does not forget it.
func (b *AutoBuilder) setBox(box *builderBox) bool {
	next := *b.job
	next.Box = box
	if err := b.persistJob(&next); err != nil {
		b.addJobEvent("Could not save where the shulker box is: " + err.Error())
		return false
	}
	b.job = &next
	return true
}

// useShulker puts down the carried box that holds the block needed soonest.
func (b *AutoBuilder) useShulker(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.automatic() || b.tick < b.box.retry || w.Container != nil || !w.Self.OnGround || carriedBoxes(w) == 0 {
		return false
	}
	slot := -1
	for _, row := range b.nextLoad(w, freeSlots(w)) { // the slot of the box itself is kept free for its return
		slot = slices.IndexFunc(w.Inventory[:min(36, len(w.Inventory))], func(it protocol.ItemInstance) bool {
			return boxItems(w, it)[row.ItemName] > 0
		})
		if slot >= 0 {
			break
		}
	}
	return slot >= 0 && b.putDownBox(ctx, w, p, slot, nil)
}

// putDownBox places the box in slot next to the player; from is the chest it came out of, if any.
func (b *AutoBuilder) putDownBox(ctx Ctx, w *World, p *packet.PlayerAuthInput, slot int, from *mcstructure.Pos) bool {
	pos, plan, ok := b.boxSpot(w, p.Position)
	if !ok {
		b.box.retry = b.tick + 20
		return false
	}
	name := w.ItemName(w.Inventory[slot])
	b.activity = "Putting down " + plainName(name)
	if slot >= 9 {
		if !b.stageToHotbar(ctx, w, slot) {
			return false
		}
		b.invCooldown = builderInvCooldownTicks
		return true
	}
	if w.Self.HeldSlot != slot {
		b.borrowBuilderSlot(ctx, w, slot)
		if b.realmSafe.Value {
			b.swapSettle = 1
			return true
		}
	}
	if !b.setBox(&builderBox{Pos: pos, Name: name, From: from}) {
		b.box.retry = b.tick + builderBoxRetry
		return false
	}
	click := protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}
	if !injectClickBlockFace(w, p, click, plan.Face, mgl32.Vec3(plan.Clicked), slot, w.Inventory[slot]) {
		b.setBox(nil)
		return false
	}
	b.box = boxWork{phase: boxPlacing, until: b.tick + 40, before: carriedBoxes(w), id: w.Inventory[slot].StackNetworkID}
	b.lent = nil
	return true
}

func boxIDs(w *World) (ids []int32) {
	for _, stack := range w.Inventory[:min(36, len(w.Inventory))] {
		if stack.Stack.Count > 0 && isShulkerBox(w.ItemName(stack)) {
			ids = append(ids, stack.StackNetworkID)
		}
	}
	return ids
}

// boxWanted returns the slot of the open chest with a shulker box that holds the block needed soonest, or -1.
func (b *AutoBuilder) boxWanted(w *World) int {
	if b.lent != nil || b.job.Box != nil || b.tick < b.box.retry || w.Container == nil {
		return -1
	}
	for _, row := range b.nextLoad(w, freeSlots(w)-1) { // the box itself takes a slot
		if slot := slices.IndexFunc(w.Container.Content[:min(128, len(w.Container.Content))], func(it protocol.ItemInstance) bool {
			return it.StackNetworkID != 0 && boxItems(w, it)[row.ItemName] > 0
		}); slot >= 0 {
			return slot
		}
	}
	return -1
}

// borrowBox takes a shulker box out of the open chest, once the chest has no loose blocks left to take.
func (b *AutoBuilder) borrowBox(ctx Ctx, w *World) bool {
	src, dst := b.boxWanted(w), builderFreeSlot(w)
	if src < 0 || dst < 0 {
		return false
	}
	c, from := w.Container, b.storage.pos
	stack := c.Content[src]
	action := &protocol.PlaceStackRequestAction{}
	action.Count = 1
	action.Source = protocol.StackRequestSlotInfo{Container: c.StackContainer(), Slot: byte(src), StackNetworkID: stack.StackNetworkID}
	action.Destination = minerSlotInfo(dst, w.Inventory[dst])
	move := &builderInventoryMove{id: w.Inv.NextRequestID(), deadline: b.tick + 80, window: c.WindowID,
		inventory: map[byte]protocol.ItemInstance{byte(dst): stack}, container: map[byte]protocol.ItemInstance{byte(src): stack},
		finished: func(ok bool) {
			if ok {
				b.lent = &lentBox{from: from, id: w.Inventory[dst].StackNetworkID, until: b.tick + builderBoxSpot}
			}
		}}
	if !b.sendBuilderTransfer(ctx, w, move, action) {
		return false
	}
	b.storage.moved = true
	b.activity = "Taking a shulker box out of " + b.containerName(from)
	return true
}

// serveLentBox puts the box from a chest down, or takes it back there after use. It returns false when there
// is nothing left to do for it.
func (b *AutoBuilder) serveLentBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	lent := b.lent
	slot := slices.IndexFunc(w.Inventory[:min(36, len(w.Inventory))], func(it protocol.ItemInstance) bool {
		return it.StackNetworkID == lent.id && isShulkerBox(w.ItemName(it))
	})
	chest := b.containerName(lent.from)
	_, _, name := b.blockInfoAt(w, lent.from)
	if slot < 0 || !b.designatedStorage(lent.from) || !builderStorageBlock(name) || lent.used && b.tick >= lent.until {
		b.lent = nil
		b.addJobEvent("A shulker box out of " + chest + " did not go back there. Look in your inventory.")
		return false
	}
	if !lent.used {
		b.activity = "Putting down a shulker box out of " + chest
		if !w.Self.OnGround && b.tick < lent.until || w.Self.OnGround && b.putDownBox(ctx, w, p, slot, &lent.from) {
			return true
		}
		if b.tick < lent.until {
			return true
		}
		lent.used, lent.until, b.box.retry = true, b.tick+builderBoxBack, b.tick+builderBoxRetry
		b.addJobEvent("There is no flat, free ground to put down a shulker box out of " + chest + ".")
	}
	b.activity = "Putting the shulker box back into " + chest
	if b.tick < b.storage.failed[lent.from] {
		return true
	}
	if plan, reachable := b.interactionFace(w, p.Position, lent.from); reachable {
		b.requestSupplyWindow(w, p, plan, protocol.ContainerTypeContainer)
	} else if !b.movementOwned(w) {
		b.planMovement(w, p.Position, []mcstructure.Pos{lent.from}, walkTouch)
	}
	return true
}

func (b *AutoBuilder) returnLentBox(ctx Ctx, w *World) bool {
	c, lent := w.Container, b.lent
	src := slices.IndexFunc(w.Inventory[:min(36, len(w.Inventory))], func(it protocol.ItemInstance) bool { return it.StackNetworkID == lent.id })
	dst := slices.IndexFunc(c.Content[:min(128, len(c.Content))], func(it protocol.ItemInstance) bool { return it.Stack.Count == 0 })
	if src < 0 || dst < 0 || b.pendingInv != nil {
		return false
	}
	stack := w.Inventory[src]
	action := &protocol.PlaceStackRequestAction{}
	action.Count = 1
	action.Source = minerSlotInfo(src, stack)
	action.Destination = protocol.StackRequestSlotInfo{Container: c.StackContainer(), Slot: byte(dst)}
	move := &builderInventoryMove{id: w.Inv.NextRequestID(), deadline: b.tick + 80, window: c.WindowID,
		inventory: map[byte]protocol.ItemInstance{byte(src): stack}, container: map[byte]protocol.ItemInstance{byte(dst): stack},
		finished: func(ok bool) {
			if ok {
				b.lent = nil
			}
		}}
	if !b.sendBuilderTransfer(ctx, w, move, action) {
		return false
	}
	b.storage.moved = true
	return true
}

// boxSpot finds a cell next to the player for a box: flat ground that the build does not need, with room for
// the lid, and with ground around it so that the broken box does not fall away.
func (b *AutoBuilder) boxSpot(w *World, eye mgl32.Vec3) (at mcstructure.Pos, plan mcstructure.PlacementPlan, ok bool) {
	feet := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})
	center := standCell(w, eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	grid := builderWalkGrid{builder: b, world: w}
	best := int32(math.MaxInt32)
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := int32(-2); dx <= 2; dx++ {
			for dz := int32(-2); dz <= 2; dz++ {
				cell := miner.Pos{X: center.X + dx, Y: center.Y + dy, Z: center.Z + dz}
				pos := mcstructure.Pos(cell)
				if !grid.standing(cell) || !levelFloor(w, cell) || !b.scaffoldSpace(w, feet, pos) {
					continue
				}
				ground := mcstructure.Pos{X: pos.X, Y: pos.Y - 1, Z: pos.Z}
				if solid, name := b.supportAt(w, ground); !solid || mcstructure.IsInteractiveBlock(name) {
					continue
				}
				try := mcstructure.PlacementPlan{Support: ground, Face: 1, Clicked: [3]float32{0.5, 1, 0.5}}
				if !b.canClick(w, eye, try, math.Min(b.reach.Value, maxBlockReach)) {
					continue
				}
				score, safe := 4*(absInt32(dx)+absInt32(dz)+2*absInt32(dy)), true
				for _, side := range [][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					if solid, _ := b.supportAt(w, mcstructure.Pos{X: ground.X + side[0], Y: ground.Y, Z: ground.Z + side[1]}); !solid {
						score += 40
					}
					for dy := int32(-1); dy <= 0; dy++ {
						_, _, name := b.blockInfoAt(w, mcstructure.Pos{X: pos.X + side[0], Y: pos.Y + dy, Z: pos.Z + side[1]})
						safe = safe && !builderHazard(name) // lava burns what is dropped
					}
				}
				if safe && score < best {
					at, plan, best, ok = pos, try, score, true
				}
			}
		}
	}
	return at, plan, ok
}

// serveBox deals with the box on the ground: open it, take from it, break it, pick it up. It returns false
// once the player has it back, or it is gone for good.
func (b *AutoBuilder) serveBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	box, x := b.job.Box, &b.box
	loaded, _, name := b.blockInfoAt(w, box.Pos)
	where := fmt.Sprintf("%d %d %d", box.Pos.X, box.Pos.Y, box.Pos.Z)
	switch {
	case !loaded:
		b.activity = "Going back to the shulker box at " + where
		if !b.planMovement(w, p.Position, []mcstructure.Pos{box.Pos}, walkTouch) {
			b.activity = "Go to the shulker box at " + where + ": it holds blocks for the build."
		}
		return true
	case !isShulkerBox(name) && x.phase == boxPlacing:
		if b.tick < x.until {
			return true
		}
		if box.From != nil {
			b.lent = &lentBox{from: *box.From, id: x.id, used: true, until: b.tick + builderBoxBack}
		}
		b.setBox(nil)
		b.box = boxWork{retry: b.tick + builderBoxRetry}
		b.addJobEvent("The server refused the shulker box at " + where + ". AutoBuild tries again soon.")
		return false
	case !isShulkerBox(name):
		return b.pickUpBox(w, p, where)
	}
	x.until, x.others = b.tick+builderBoxLost, boxIDs(w)
	if x.phase != boxTaken && (x.opened || x.opens >= 3 || !b.wantsFromBox(w)) {
		x.phase = boxTaken
	}
	if x.phase != boxTaken {
		x.phase = boxFound
		if b.tick < b.storage.failed[box.Pos] {
			return true
		}
		if plan, reachable := b.interactionFace(w, p.Position, box.Pos); reachable {
			if b.requestSupplyWindow(w, p, plan, protocol.ContainerTypeContainer) {
				x.opens++
				b.activity = "Opening your shulker box"
			}
			return true
		}
	} else {
		if freeSlots(w) == 0 {
			b.activity = "Free an inventory slot: AutoBuild wants to pick up your shulker box at " + where + "."
			return true
		}
		b.activity = "Taking your shulker box along"
		if b.startExcavation(ctx, w, p, box.Pos, "box") {
			return true
		}
		if b.excavation.tries[box.Pos] >= b.maxAttempts.Value {
			b.activity = "Take your shulker box at " + where + " along: AutoBuild could not break it."
			return true
		}
	}
	if !b.movementOwned(w) && !b.planMovement(w, p.Position, []mcstructure.Pos{box.Pos}, walkTouch) && w.Self.Tick >= b.navigator.nextPlan[walkTouch] {
		b.activity = "Go to your shulker box at " + where + ": AutoBuild can't get there."
	}
	return true
}

// wantsFromBox reports whether a box that is still closed is worth opening.
func (b *AutoBuilder) wantsFromBox(w *World) bool { return len(b.nextLoad(w, freeSlots(w)-1)) > 0 }

func (b *AutoBuilder) pickUpBox(w *World, p *packet.PlayerAuthInput, where string) bool {
	b.activity = "Picking up your shulker box"
	for _, e := range w.Entities {
		if e.IsItem() && isShulkerBox(e.ItemName) && e.Pos.Sub(builderCenter(b.job.Box.Pos)).LenSqr() < 36 {
			b.box.until = b.tick + 10
			full := freeSlots(w) == 0
			if b.box.lying == 0 || full {
				b.box.lying = b.tick
			}
			at := builderFloor(e.Pos)
			switch {
			case b.tick > b.box.lying+builderBoxLies: // what is in it is gone after five minutes
				b.activity = fmt.Sprintf("Pick up your shulker box at %d %d %d: AutoBuild can't get to it.", at.X, at.Y, at.Z)
			case !b.planPickup(w, p, e.Pos) && full:
				b.activity = fmt.Sprintf("Free an inventory slot: your shulker box lies at %d %d %d.", at.X, at.Y, at.Z)
			}
			return true
		}
	}
	if b.tick < b.box.until && carriedBoxes(w) < b.box.before {
		return true // the drop or the inventory echo is still on its way
	}
	if carriedBoxes(w) < b.box.before {
		b.addJobEvent("Your shulker box did not come back to your inventory. It stood at " + where + ".")
	}
	if from := b.job.Box.From; from != nil {
		if back := slices.DeleteFunc(boxIDs(w), func(id int32) bool { return slices.Contains(b.box.others, id) }); len(back) == 1 {
			b.lent = &lentBox{from: *from, id: back[0], used: true, until: b.tick + builderBoxBack}
		}
	}
	b.setBox(nil)
	b.box = boxWork{}
	if b.storage.refused >= builderMaxRefusals {
		b.box.retry = b.tick + builderBoxRetry
	}
	return false
}

// nextLoad is what to fetch now: the missing items in the order the build uses them, as far as they fit into
// free slots. So every trip brings some of everything, and one block never fills the whole inventory.
func (b *AutoBuilder) nextLoad(w *World, free int) []mcstructure.MaterialSummary {
	var out []mcstructure.MaterialSummary
	index, stock, spare := map[string]int{}, map[string]int{}, map[string]int{}
	for _, row := range b.supplyNeeds(w) {
		stock[row.ItemName] = row.Have
		if row.Missing > 0 {
			index[row.ItemName] = len(out)
			row.StackSize = mcstructure.StackSizeOr64(row.ItemName)
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		return nil
	}
	for _, it := range w.Inventory[:min(36, len(w.Inventory))] {
		if it.Stack.Count > 0 {
			name := w.ItemName(it)
			spare[name] += max(0, mcstructure.StackSizeOr64(name)-int(it.Stack.Count))
		}
	}
	want, slots := make([]int, len(out)), 0
	add := func(i, n int) bool {
		size, room := out[i].StackSize, spare[out[i].ItemName]
		cost := func(n int) int { return (max(0, n-room) + size - 1) / size }
		if more := cost(want[i]+n) - cost(want[i]); slots+more > free {
			return false
		} else {
			slots += more
		}
		want[i] += n
		return true
	}
	planned := map[string]bool{}
	for _, block := range b.blueprint.Blocks {
		planned[block.ItemName] = true
		planned[builderWaterBucket] = planned[builderWaterBucket] || block.Waterlogged
	}
	for i, row := range out { // fuel, ingredients and support blocks: without them nothing goes on
		if !planned[row.ItemName] {
			add(i, min(row.Missing, row.StackSize))
		}
	}
layers:
	for _, layer := range b.blueprint.Layers {
		for _, j := range layer {
			block := b.blueprint.Blocks[j]
			if !b.scoped(block) || b.skipCells[block.Pos] {
				continue
			}
			state, _, _ := b.classifyWorldCell(w, block)
			if state == cellDone {
				continue
			}
			parts := []mcstructure.PlacedBlock{block}
			if water := b.now(w, block); water.ItemName != block.ItemName {
				parts = []mcstructure.PlacedBlock{water, block}
			}
			for _, part := range parts {
				i, missing := index[part.ItemName]
				if !missing {
					continue
				}
				n := b.itemsLeft(w, part)
				held := min(n, stock[part.ItemName])
				stock[part.ItemName] -= held
				if n > held && !add(i, n-held) {
					break layers
				}
			}
		}
	}
	for i := range out {
		out[i].Missing = min(out[i].Missing, want[i])
	}
	return slices.DeleteFunc(out, func(row mcstructure.MaterialSummary) bool { return row.Missing == 0 })
}
