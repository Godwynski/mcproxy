package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	autototemItemName       = "minecraft:totem_of_undying"
	autototemPopQuitTimeout = 20 // 1.0s max wait for OpenInventory + ItemStackResponse before disconnecting
)

// AutoTotem moves a totem of undying from the inventory into an empty offhand, and can optionally
// react only on totem pop to replace the offhand totem and immediately quit and shut down.
type AutoTotem struct {
	*Base
	onlyOnPop *BoolSetting
	onPopQuit *BoolSetting

	cooldown    int
	pending     map[int32]func()
	quitPending bool
	quitTicks   int
	quitFired   bool
	shutdown    func()
}

func init() { Register(func() Module { return NewAutoTotem() }) }

// NewAutoTotem returns a disabled AutoTotem module.
func NewAutoTotem() *AutoTotem {
	b := NewBase("autototem", "AutoTotem", CatCombat, "Automatically moves a totem of undying into an empty offhand (or replaces on pop then quits).")
	return &AutoTotem{
		Base:      b,
		onlyOnPop: b.Bool("only_on_pop", "Only On Pop", false),
		onPopQuit: b.Bool("on_pop_quit", "On Pop: Replace, Quit & Shutdown", false),
		pending:   map[int32]func(){},
	}
}

// SetShutdown injects the proxy shutdown callback used when on_pop_quit triggers.
func (m *AutoTotem) SetShutdown(fn func()) { m.shutdown = fn }

func (m *AutoTotem) OnEnable(Ctx, *World) error {
	m.cooldown = 0
	m.quitPending = false
	m.quitTicks = 0
	m.quitFired = false
	return nil
}

func (m *AutoTotem) OnDisable(Ctx, *World) error {
	m.cooldown = 0
	m.quitPending = false
	m.quitTicks = 0
	m.quitFired = false
	return nil
}

func (m *AutoTotem) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	ev, ok := pk.(*packet.ActorEvent)
	if !ok || w.Self.Dead || ev.EntityRuntimeID != w.Self.RuntimeID || ev.EventType != packet.ActorEventTalismanActivate {
		return pk, false
	}
	// The offhand totem just popped: clear local cache and replace immediately.
	w.Offhand = protocol.ItemInstance{}
	m.cooldown = 0
	popQuit := m.onPopQuit != nil && m.onPopQuit.Value
	var onDone, onFail func()
	if popQuit {
		onDone = func() { m.finishPopQuit(ctx, "totem popped, replacement equipped") }
		onFail = func() { m.finishPopQuit(ctx, "totem popped (replace rejected)") }
	}
	sent, _ := m.equipTotem(ctx, w, onDone, onFail)
	if popQuit {
		if sent {
			m.quitPending = true
			m.quitTicks = autototemPopQuitTimeout
		} else {
			m.finishPopQuit(ctx, "totem popped (no spare totem)")
		}
	}
	return pk, false
}

func (m *AutoTotem) finishPopQuit(ctx Ctx, reason string) {
	m.quitPending = false
	m.quitTicks = 0
	if m.quitFired {
		return
	}
	m.quitFired = true
	if ctx != nil {
		_ = ctx.SendToClient(&packet.Disconnect{Message: "AutoTotem: " + reason + " — shutting down"})
	}
	if m.shutdown != nil {
		m.shutdown()
	}
}

func (m *AutoTotem) OnTick(ctx Ctx, w *World) error {
	if m.quitPending {
		m.quitTicks--
		if m.quitTicks <= 0 {
			m.finishPopQuit(ctx, "totem popped (replace timed out)")
		}
		return nil
	}
	if w.Self.Dead {
		return nil
	}
	if m.onlyOnPop != nil && m.onlyOnPop.Value {
		return nil
	}
	if m.cooldown > 0 {
		m.cooldown--
		return nil
	}
	if w.Offhand.Stack.Count > 0 && w.Offhand.Stack.NetworkID != 0 {
		return nil
	}
	_, err := m.equipTotem(ctx, w, nil, nil)
	return err
}

func (m *AutoTotem) equipTotem(ctx Ctx, w *World, onDone, onFail func()) (bool, error) {
	slot := -1
	var totem protocol.ItemInstance
	for i, it := range w.Inventory {
		if i >= 36 {
			break
		}
		if w.ItemName(it) == autototemItemName {
			slot = i
			totem = it
			break
		}
	}
	if slot < 0 {
		return false, nil
	}

	srcContainer := byte(protocol.ContainerInventory)
	if slot < 9 {
		srcContainer = protocol.ContainerHotBar
	}
	reqID := w.Inv.NextRequestID()
	if m.pending == nil {
		m.pending = map[int32]func(){}
	}
	m.cooldown = 9

	act := &protocol.PlaceStackRequestAction{}
	act.Count = byte(totem.Stack.Count)
	act.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: srcContainer},
		Slot:           byte(slot),
		StackNetworkID: totem.StackNetworkID,
	}
	act.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerOffhand},
		Slot:      1,
	}

	undo := func() {
		delete(m.pending, reqID)
		w.Inventory[slot], w.Offhand = totem, protocol.ItemInstance{}
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: totem})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDOffHand, Slot: 0})
		if onFail != nil {
			onFail()
		}
	}
	m.pending[reqID] = undo
	done := func(r protocol.ItemStackResponse) {
		if _, mine := m.pending[reqID]; !mine {
			return
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		delete(m.pending, reqID)
		w.applyStackSlots(ctx, r)
		if onDone != nil {
			onDone()
		}
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, undo, done); err != nil {
		delete(m.pending, reqID)
		return false, err
	}

	w.Inventory[slot] = protocol.ItemInstance{}
	w.Offhand = totem

	if err := ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDInventory,
		Slot:     uint32(slot),
		NewItem:  protocol.ItemInstance{},
	}); err != nil {
		return true, err
	}
	return true, ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDOffHand,
		Slot:     0,
		NewItem:  totem,
	})
}
