package hack

import (
	"math"
	"slices"
	"strings"

	"mcproxy/internal/mcstructure"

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
}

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
	return b.job != nil && b.job.State == "running" && b.job.Config.usesStorage() && slices.Contains(b.job.Config.Storage, pos)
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
		b.storageFailed(state.pos, "No transferable required material in this storage")
		b.closeBuilderStorage(ctx, w)
		return true
	}
	if b.job == nil || !b.job.Config.usesStorage() || len(b.job.Config.Storage) == 0 {
		return false
	}

	needsMaterials := false
	for _, row := range b.supplyNeeds(w) {
		if row.Missing > 0 {
			needsMaterials = true
			break
		}
	}
	if !needsMaterials || w.Container != nil {
		return false
	}
	var targets []mcstructure.Pos
	for _, pos := range b.job.Config.Storage {
		if b.tick < state.failed[pos] {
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
	return len(targets) > 0 && b.planMovement(w, p.Position, targets, true)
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
	b.storage.opening, b.storage.pos, b.storage.kind, b.storage.until = true, pos, kind, b.tick+40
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

func (b *AutoBuilder) exchangeStorage(ctx Ctx, w *World) bool {
	if !b.returning && b.transferStorage(ctx, w) {
		return true
	}
	return (b.returning || builderFreeSlot(w) < 0) && b.depositIntoStorage(ctx, w)
}

func (b *AutoBuilder) transferStorage(ctx Ctx, w *World) bool {
	c := w.Container
	if c == nil || !b.storage.owned || b.pendingInv != nil {
		return false
	}
	needs := b.supplyNeeds(w)
	for _, material := range needs {
		if material.Missing == 0 {
			continue
		}
		for i, stack := range c.Content {
			name := w.ItemName(stack)
			if i > 127 || name != material.ItemName || isProtectedHotbarItem(name) || stack.StackNetworkID == 0 {
				continue
			}
			count := min(material.Missing, int(stack.Stack.Count), 64)
			if count <= 0 {
				continue
			}
			dst, count := builderInventoryDestination(w, stack, count)
			if b.job.Config.ReturnUnused {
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
			if b.job.Config.ReturnUnused && w.Inventory[dst].Stack.Count == 0 {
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
			b.activity = "Restocking " + material.ItemName
			return true
		}
	}
	return false
}

func builderSlots(start, end int) []int {
	slots := make([]int, 0, max(0, end-start))
	for i := start; i < end; i++ {
		slots = append(slots, i)
	}
	return slots
}
