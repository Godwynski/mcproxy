package hack

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderStorage struct {
	opening bool
	owned   bool
	pos     mcstructure.Pos
	window  byte
	kind    byte
	until   uint64
	failed  map[mcstructure.Pos]uint64
	moved   bool                          // this visit moved something
	refused int                           // moves the server refused during this visit
	seen    map[mcstructure.Pos]seenStock // what the containers held at the last visit
}

type seenStock struct {
	until uint64
	items map[string]bool
}

// builderSeenTicks is how long AutoBuild trusts what it saw in a container before it looks again.
const builderSeenTicks = 600

func (b *AutoBuilder) interactionFace(w *World, eye mgl32.Vec3, pos mcstructure.Pos) (mcstructure.PlacementPlan, bool) {
	_, _, name := b.blockInfoAt(w, pos)
	if name == "" || mcstructure.IsReplaceableBlock(name) || builderHazard(name) {
		return mcstructure.PlacementPlan{}, false
	}
	for face, normal := range builderFaceNormal {
		hit := normal.Mul(0.5).Add(mgl32.Vec3{0.5, 0.5, 0.5})
		plan := mcstructure.PlacementPlan{Support: pos, Face: int32(face), Clicked: hit}
		if b.canClick(w, eye, plan, math.Min(b.reach.Value, maxBlockReach)) {
			return plan, true
		}
	}
	return mcstructure.PlacementPlan{}, false
}

func (b *AutoBuilder) designatedStorage(pos mcstructure.Pos) bool {
	return b.job != nil && b.job.State == "running" && (b.isBox(pos) || b.job.Config.usesStorage() && slices.Contains(b.job.Config.Storage, pos))
}

func (b *AutoBuilder) designatedSupply(pos mcstructure.Pos, kind byte) bool {
	if kind == protocol.ContainerTypeFurnace {
		return b.job != nil && b.job.State == "running" && b.job.Config.usesFurnace() && *b.job.Config.Furnace == pos
	}
	if kind == protocol.ContainerTypeWorkbench {
		return b.job != nil && b.job.State == "running" && b.job.Config.usesCrafting() &&
			b.job.Config.Workbench != nil && *b.job.Config.Workbench == pos
	}
	return kind == protocol.ContainerTypeContainer && b.designatedStorage(pos)
}

// builderStorageRadius is how far around the player AutoBuild looks for containers it could use.
const builderStorageRadius = 16

// BuilderStorageNear lists the chests, barrels and shulker boxes around the player, nearest first.
func (m *Manager) BuilderStorageNear() []mcstructure.Pos {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []mcstructure.Pos{}
	if w := m.world; w != nil && !m.stopped && w.ScanBlocksNear != nil {
		eye := w.Self.Pos
		hits := w.ScanBlocksNear(w.Self.Dimension, eye.X(), eye.Y(), eye.Z(), builderStorageRadius, func(id uint32) bool {
			name, known := xray.BlockName(id)
			return known && builderStorageBlock(name)
		})
		for _, hit := range hits {
			out = append(out, mcstructure.Pos{X: hit.X, Y: hit.Y, Z: hit.Z})
		}
		from := mcstructure.Pos{X: int32(math.Floor(float64(eye.X()))), Y: int32(math.Floor(float64(eye.Y()))), Z: int32(math.Floor(float64(eye.Z())))}
		away := func(p mcstructure.Pos) int32 {
			dx, dy, dz := p.X-from.X, p.Y-from.Y, p.Z-from.Z
			return dx*dx + dy*dy + dz*dz
		}
		slices.SortFunc(out, func(a, b mcstructure.Pos) int {
			return cmp.Or(cmp.Compare(away(a), away(b)), cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y), cmp.Compare(a.Z, b.Z))
		})
	}
	return out[:min(len(out), builderMaxStorage)]
}

func builderStorageBlock(name string) bool {
	switch name {
	case "minecraft:chest", "minecraft:trapped_chest", "minecraft:barrel", "minecraft:undyed_shulker_box", "minecraft:shulker_box":
		return true
	}
	return strings.HasSuffix(name, "_shulker_box")
}

func (b *AutoBuilder) observeStorage(w *World, pk packet.Packet) {
	state := &b.storage
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		if state.opening && p.ContainerType == state.kind &&
			(protocol.BlockPos{state.pos.X, state.pos.Y, state.pos.Z}) == p.ContainerPosition &&
			w.Self.Dimension == b.originDim && b.designatedSupply(state.pos, state.kind) {
			state.opening, state.owned, state.window, state.until = false, true, p.WindowID, b.tick+80
			b.box.opened = b.box.opened || b.isBox(state.pos)
		}
	case *packet.ContainerClose:
		if state.owned && state.window == p.WindowID {
			state.owned = false
		}
	case *packet.ChangeDimension, *packet.Respawn:
		state.opening, state.owned = false, false
	}
}

func (b *AutoBuilder) closeBuilderStorage(ctx Ctx, w *World) {
	state := &b.storage
	state.opening = false
	if !state.owned {
		return
	}
	b.noteVisit(w)
	state.owned = false
	if ctx == nil || w == nil || w.Container == nil || w.Container.WindowID != state.window ||
		w.Container.Pos != (protocol.BlockPos{state.pos.X, state.pos.Y, state.pos.Z}) {
		return
	}
	closeWindow := packet.ContainerClose{WindowID: state.window, ContainerType: w.Container.Type}
	if ctx.SendToServer(&closeWindow) == nil {
		w.Container = nil
		closeWindow.ServerSide = true
		_ = ctx.SendToClient(&closeWindow)
	}
}

// noteVisit remembers what the open container holds, and leaves one that brought nothing alone for a while.
func (b *AutoBuilder) noteVisit(w *World) {
	state := &b.storage
	if w == nil || w.Container == nil || !w.Container.ContentLoaded || w.Container.WindowID != state.window || state.kind != protocol.ContainerTypeContainer {
		return
	}
	stock := seenStock{until: b.tick + builderSeenTicks, items: map[string]bool{}}
	for _, stack := range w.Container.Content {
		if stack.Stack.Count > 0 {
			stock.items[w.ItemName(stack)] = true
			for name := range boxItems(w, stack) {
				stock.items[name] = true
			}
		}
	}
	if state.seen == nil {
		state.seen = map[mcstructure.Pos]seenStock{}
	}
	state.seen[state.pos] = stock
	if !state.moved && !b.isBox(state.pos) {
		b.storageFailed(state.pos, b.activity)
	}
}

// seenIn returns a container that held item, loose or in a shulker box, at the last visit.
func (b *AutoBuilder) seenIn(item string) (mcstructure.Pos, bool) {
	if b.job != nil && b.job.Config.usesStorage() {
		for _, pos := range b.job.Config.Storage {
			if b.storage.seen[pos].items[item] {
				return pos, true
			}
		}
	}
	return mcstructure.Pos{}, false
}

// runway counts the next blocks, in building order, that the carried ones cover. At 0 it is time to fetch.
func (b *AutoBuilder) runway(w *World) (n int) {
	stock := map[string]int{}
	for _, row := range b.computeMaterialSummaries(w) {
		stock[row.ItemName] = row.Have
	}
	for _, layer := range b.blueprint.Layers {
		for _, i := range layer {
			block := b.blueprint.Blocks[i]
			if !b.scoped(block) || b.skipCells[block.Pos] {
				continue
			}
			block = b.now(w, block)
			if state, _, _ := b.classifyWorldCell(w, block); state == cellDone {
				continue
			}
			left := b.itemsLeft(w, block)
			if stock[block.ItemName] < left {
				return n
			}
			stock[block.ItemName] -= left
			n++
		}
	}
	return n
}

// fetch gets more blocks from carried shulker boxes or designated storage: when the next block is not carried,
// or, with waited set, when the carried ones cannot be placed yet. Until then the build goes on with what it has.
func (b *AutoBuilder) fetch(ctx Ctx, w *World, p *packet.PlayerAuthInput, waited bool) bool {
	if b.job == nil || !b.job.Config.automatic() || !waited && b.runway(w) > 0 {
		return false
	}
	return b.useShulker(ctx, w, p) || b.supplyFromStorage(ctx, w, p)
}

func (b *AutoBuilder) supplyFromStorage(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	state := &b.storage
	if state.opening || state.owned {
		if b.tick >= state.until {
			b.storageFailed(state.pos, "Storage window did not respond")
			b.closeBuilderStorage(ctx, w)
			return true
		}
		if state.opening {
			b.activity = "Waiting for designated storage to open"
			return true
		}
		if w.Container == nil || w.Container.WindowID != state.window ||
			w.Container.Pos != (protocol.BlockPos{state.pos.X, state.pos.Y, state.pos.Z}) || !b.designatedSupply(state.pos, state.kind) {
			b.closeBuilderStorage(ctx, w)
			return true
		}
		if state.kind == protocol.ContainerTypeWorkbench {
			b.serviceWorkbench(ctx, w)
			return true
		}
		if state.kind == protocol.ContainerTypeFurnace {
			b.serviceFurnace(ctx, w)
			return true
		}
		if !w.Container.ContentLoaded {
			b.activity = "Reading designated storage slots"
			return true
		}
		if b.exchangeStorage(ctx, w) {
			state.until = b.tick + 80
			return true
		}
		b.closeBuilderStorage(ctx, w)
		return true
	}
	if b.job == nil || !b.job.Config.usesStorage() || len(b.job.Config.Storage) == 0 {
		return false
	}

	if w.Container != nil {
		return false
	}
	load, deposit := b.nextLoad(w, freeSlots(w)), freeSlots(w) == 0 && len(b.depositCandidates(w, false)) > 0
	var targets []mcstructure.Pos
	for _, pos := range b.job.Config.Storage {
		seen := state.seen[pos]
		useful := b.tick >= seen.until && len(load) > 0 || slices.ContainsFunc(load, func(row mcstructure.MaterialSummary) bool { return seen.items[row.ItemName] })
		if b.tick < state.failed[pos] || !useful && !deposit {
			continue
		}
		loaded, _, name := b.blockInfoAt(w, pos)
		if !loaded || !builderStorageBlock(name) {
			continue
		}
		plan, reachable := b.interactionFace(w, p.Position, pos)
		if !reachable {
			targets = append(targets, pos)
			continue
		}
		if b.requestSupplyWindow(w, p, plan, protocol.ContainerTypeContainer) {
			b.activity = "Opening designated storage"
			return true
		}
	}
	return len(targets) > 0 && b.planMovement(w, p.Position, targets, walkTouch)
}

func (b *AutoBuilder) requestSupplyWindow(w *World, p *packet.PlayerAuthInput, plan mcstructure.PlacementPlan, kind byte) bool {
	slot := w.Self.HeldSlot
	if slot < 0 || slot >= min(9, len(w.Inventory)) ||
		(p.InputData.Len() > packet.InputFlagSneaking && p.InputData.Load(packet.InputFlagSneaking)) {
		return false
	}
	pos := plan.Support
	click := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	if !injectClickBlockFace(w, p, click, plan.Face, mgl32.Vec3(plan.Clicked), slot, w.Inventory[slot]) {
		return false
	}
	b.storage.opening, b.storage.moved, b.storage.refused, b.storage.pos, b.storage.kind, b.storage.until = true, false, 0, pos, kind, b.tick+40
	return true
}

func (b *AutoBuilder) storageFailed(pos mcstructure.Pos, reason string) {
	if b.storage.failed == nil {
		b.storage.failed = make(map[mcstructure.Pos]uint64)
	}
	b.storage.failed[pos] = b.tick + 100
	b.activity = reason
}

func (b *AutoBuilder) tickOwnedStorage(ctx Ctx, w *World) {
	if !b.storage.owned || b.pendingInv != nil || ctx == nil || w.Container == nil ||
		w.Container.WindowID != b.storage.window || w.Container.Pos != (protocol.BlockPos{b.storage.pos.X, b.storage.pos.Y, b.storage.pos.Z}) ||
		!b.designatedSupply(b.storage.pos, b.storage.kind) {
		return
	}
	if b.storage.kind == protocol.ContainerTypeFurnace {
		b.serviceFurnace(ctx, w)
		return
	}
	if b.builderDanger(w, w.Self.Pos) != "" {
		b.closeBuilderStorage(ctx, w)
		return
	}
	if b.storage.kind == protocol.ContainerTypeWorkbench {
		b.serviceWorkbench(ctx, w)
		return
	}
	if !w.Container.ContentLoaded {
		return
	}
	if !b.exchangeStorage(ctx, w) {
		b.closeBuilderStorage(ctx, w)
	}
}

func (b *AutoBuilder) containerName(pos mcstructure.Pos) string {
	if b.isBox(pos) {
		return "your shulker box"
	}
	return fmt.Sprintf("the container at %d %d %d", pos.X, pos.Y, pos.Z)
}

// builderMaxRefusals ends a visit to a container. One refusal can be lag: the stack changed under way.
const builderMaxRefusals = 3

func (b *AutoBuilder) exchangeStorage(ctx Ctx, w *World) bool {
	if b.storage.refused >= builderMaxRefusals {
		b.addJobEvent("The server refuses to move blocks out of " + b.containerName(b.storage.pos) + ". AutoBuild tries again soon.")
		b.storage.moved = false
		return false
	}
	if b.lent != nil {
		return b.lent.used && b.lent.from == b.storage.pos && b.returnLentBox(ctx, w)
	}
	if !b.returning && b.transferStorage(ctx, w) {
		return true
	}
	return !b.isBox(b.storage.pos) && (b.returning || builderFreeSlot(w) < 0) && b.depositIntoStorage(ctx, w)
}

func (b *AutoBuilder) transferStorage(ctx Ctx, w *World) bool {
	c := w.Container
	if c == nil || !b.storage.owned || b.pendingInv != nil {
		return false
	}
	free, lend := freeSlots(w), b.job.Config.ReturnUnused
	if b.isBox(b.storage.pos) {
		free, lend = free-1, false // the box itself needs a slot to come back to
	} else if b.boxWanted(w) >= 0 {
		free-- // for that box
	}
	for _, material := range b.nextLoad(w, free) {
		for i, stack := range c.Content {
			name := w.ItemName(stack)
			if i > 127 || name != material.ItemName || stack.StackNetworkID == 0 {
				continue
			}
			count := min(material.Missing, int(stack.Stack.Count), 64)
			if count <= 0 {
				continue
			}
			dst, count := builderInventoryDestination(w, stack, count)
			if lend {
				if free := builderFreeSlot(w); free >= 0 {
					dst = free
				}
			}
			if dst < 0 {
				b.activity = "Make space in inventory for restocking"
				continue
			}
			action := &protocol.PlaceStackRequestAction{}
			action.Count = byte(count)
			action.Source = protocol.StackRequestSlotInfo{Container: c.StackContainer(), Slot: byte(i), StackNetworkID: stack.StackNetworkID}
			action.Destination = minerSlotInfo(dst, w.Inventory[dst])
			move := &builderInventoryMove{
				id: w.Inv.NextRequestID(), deadline: b.tick + 80, inventory: map[byte]protocol.ItemInstance{byte(dst): stack},
				container: map[byte]protocol.ItemInstance{byte(i): stack}, window: c.WindowID,
			}
			if lend && w.Inventory[dst].Stack.Count == 0 {
				pos := b.storage.pos
				move.finished = func(ok bool) {
					if ok {
						b.recordStorageLoan(w, pos, dst, count)
					}
				}
			}
			if !b.sendBuilderTransfer(ctx, w, move, action) {
				return false
			}
			b.storage.moved = true
			b.activity = "Fetching " + plainName(material.ItemName)
			return true
		}
	}
	return !b.isBox(b.storage.pos) && b.borrowBox(ctx, w)
}

func builderSlots(start, end int) []int {
	slots := make([]int, 0, max(0, end-start))
	for i := start; i < end; i++ {
		slots = append(slots, i)
	}
	return slots
}
