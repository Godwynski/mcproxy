package hack

import (
	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Taps that set points. While the tool takes them the server never hears of them, and the game gets its
// blocks and its held stack back, so nothing breaks and nothing appears.

const toolTapGap = 5 // ticks in which one press can be reported twice

type tapState struct {
	holding bool // a press on a block goes on: none of it reaches the server
	at      mcstructure.Pos
	tick    uint64 // of the last tap
	any     bool
}

// tapping reports whether taps set points now.
func (m *BuildTool) tapping(w *World) bool {
	return m.taps.Value && !w.Self.Dead && w.Container == nil && !m.building() &&
		!w.Self.Breaking() && !w.Self.MinerActive() && !w.Self.AutoTunnelActive()
}

func (m *BuildTool) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		m.takeInput(ctx, w, p)
	case *packet.InventoryTransaction:
		if use, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok && m.tapping(w) && m.takeUse(ctx, w, use, w.Self.Tick) {
			return nil, true
		}
	}
	return pk, false
}

func (m *BuildTool) takeInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	actions, _ := p.BlockActions.Value()
	if !m.tapping(w) || w.Self.isSyntheticBreak(p.Tick) {
		m.tap.holding = false
		return
	}
	if len(actions) == 0 {
		m.tap.holding = false
	}
	for _, act := range actions {
		at := mcstructure.Pos{X: act.BlockPos[0], Y: act.BlockPos[1], Z: act.BlockPos[2]}
		switch act.Action {
		case protocol.PlayerActionStartBreak:
			if !m.tap.holding {
				m.tapBlock(ctx, w, at, act.Face, p.Tick)
			}
			m.tap.holding = true
		case protocol.PlayerActionPredictDestroyBlock:
			if m.tap.holding {
				m.giveBack(ctx, w, at)
			}
		}
	}
	if m.tap.holding { // a break that began before the tool was on goes through
		p.BlockActions = protocol.Optional[[]protocol.PlayerBlockAction]{}
		p.InputData.Unset(packet.InputFlagPerformBlockActions)
	}
	if use, ok := p.ItemInteractionData.Value(); ok {
		if w.injected != p && m.takeUse(ctx, w, &use, p.Tick) {
			p.ItemInteractionData = protocol.Optional[protocol.UseItemTransactionData]{}
			p.InputData.Unset(packet.InputFlagPerformItemInteraction)
		}
	} else if len(actions) == 0 && hasInput(p, packet.InputFlagMissedSwing) {
		if _, ok := heldBlock(w, w.HeldItem()); ok {
			m.tapAir(ctx, w, p.Tick)
		}
	}
}

// takeUse handles a click with the held item and reports whether the server must not see it.
func (m *BuildTool) takeUse(ctx Ctx, w *World, use *protocol.UseItemTransactionData, tick uint64) bool {
	at := mcstructure.Pos{X: use.BlockPosition[0], Y: use.BlockPosition[1], Z: use.BlockPosition[2]}
	switch use.ActionType {
	case protocol.UseItemActionClickBlock:
		if use.TriggerType != protocol.TriggerTypeSimulationTick { // else the button is held down
			m.tapBlock(ctx, w, at, use.BlockFace, tick)
		}
		places := []mcstructure.Pos{at}
		if use.BlockFace >= 0 && int(use.BlockFace) < len(toolFaces) {
			beside := addPos(at, toolFaces[use.BlockFace])
			places = append(places, beside, addPos(beside, mcstructure.Pos{Y: 1}))
		}
		m.giveBack(ctx, w, places...)
	case protocol.UseItemActionBreakBlock:
		if !m.tap.holding {
			return false
		}
		m.giveBack(ctx, w, at)
	case protocol.UseItemActionClickAir:
		if _, ok := heldBlock(w, use.HeldItem); !ok {
			return false // food, a bow and the like still work
		}
		m.tapAir(ctx, w, tick)
	default:
		return false
	}
	if slot := int(use.HotBarSlot); slot >= 0 && slot < len(w.Inventory) { // the game took one off the stack already
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: w.Inventory[slot]})
	}
	return true
}

func (m *BuildTool) tapBlock(ctx Ctx, w *World, at mcstructure.Pos, face int32, tick uint64) {
	if m.tap.any && at == m.tap.at && tick-m.tap.tick < toolTapGap {
		return // one press reported twice
	}
	m.tap.any, m.tap.at, m.tap.tick = true, at, tick
	p := toolPoint{at, at, 1}
	if face >= 0 && int(face) < len(toolFaces) {
		p.face = face
		if name, _, _ := worldBlocks(w)(at); !mcstructure.IsReplaceableBlock(name) {
			p.beside = addPos(at, toolFaces[face])
		}
	}
	m.tapped(ctx, w, p)
}

func (m *BuildTool) tapAir(ctx Ctx, w *World, tick uint64) {
	if m.tap.any && tick-m.tap.tick < toolTapGap {
		return // the swing that goes with a tap on a block
	}
	p := m.airPoint(w)
	m.tap.any, m.tap.at, m.tap.tick = true, p.block, tick
	m.tapped(ctx, w, p)
}

func (m *BuildTool) tapped(ctx Ctx, w *World, p toolPoint) {
	if err := m.setPoint(w, 0, p); err != nil {
		m.message = err.Error() + "."
	}
	if m.message != "" {
		_ = ctx.Say("Builder: " + m.message)
	}
}

// giveBack shows the game what really stands in the places again.
func (m *BuildTool) giveBack(ctx Ctx, w *World, places ...mcstructure.Pos) {
	for _, at := range places {
		var rid uint32
		loaded := false
		if w.BlockIDAt != nil {
			rid, loaded = w.BlockIDAt(at.X, at.Y, at.Z)
		} else if name, states, ok := w.BlockState(at.X, at.Y, at.Z); ok {
			rid, loaded = mcstructure.HashBlockState(name, states), true
		}
		if loaded {
			_ = ctx.SendToClient(&packet.UpdateBlock{Position: protocol.BlockPos{at.X, at.Y, at.Z}, NewBlockRuntimeID: rid, Flags: packet.BlockUpdateNetwork})
		}
	}
}
