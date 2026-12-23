package hack

import (
	"strings"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// autoweaponDamage is the attack damage of each weapon. Spears are left out: they need a charge.
var autoweaponDamage = map[string]float64{
	"netherite_sword": 9, "mace": 8, "diamond_sword": 8, "iron_sword": 7, "copper_sword": 6, "stone_sword": 6,
	"golden_sword": 5, "wooden_sword": 5,
	"netherite_axe": 8, "diamond_axe": 7, "iron_axe": 6, "copper_axe": 5, "stone_axe": 5, "golden_axe": 4, "wooden_axe": 4,
}

// autoweaponScore is the damage of one hit, Sharpness included. An axe loses a tie: it wears twice as fast.
func autoweaponScore(w *World, it protocol.ItemInstance) float64 {
	name := strings.TrimPrefix(w.ItemName(it), "minecraft:")
	damage := autoweaponDamage[name]
	if damage == 0 {
		return 0
	}
	damage += 1.25 * float64(itemEnchants(it)[enchantSharpness])
	if strings.HasSuffix(name, "_axe") {
		damage -= 0.1
	}
	return damage
}

var activeAutoWeapon atomic.Pointer[AutoWeapon]

// prepareWeapon switches to the best weapon via the enabled AutoWeapon module, if any.
// Modules that send attacks themselves (KillAura, TriggerBot) call this before attacking.
func prepareWeapon(ctx Ctx, w *World) (int, protocol.ItemInstance, bool) {
	if m := activeAutoWeapon.Load(); m != nil {
		return m.prepare(ctx, w)
	}
	return w.Self.HeldSlot, w.HeldItem(), false
}

// AutoWeapon switches to the best hotbar weapon right before an attack.
type AutoWeapon struct {
	*Base
	switchback *BoolSetting
	prev       int
	equipped   int
}

func init() { Register(func() Module { return NewAutoWeapon() }) }

// NewAutoWeapon returns a disabled AutoWeapon module.
func NewAutoWeapon() *AutoWeapon {
	b := NewBase("autoweapon", "AutoWeapon", CatCombat, "Switches to the best hotbar weapon when attacking.")
	return &AutoWeapon{Base: b, switchback: b.Bool("switchback", "Switch back", false), prev: -1, equipped: -1}
}

func (m *AutoWeapon) clearPending(w *World) {
	m.prev = -1
	m.equipped = -1
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoWeapon, false)
	}
}

func (m *AutoWeapon) OnEnable(_ Ctx, w *World) error {
	m.clearPending(w)
	activeAutoWeapon.Store(m)
	return nil
}

func (m *AutoWeapon) OnDisable(ctx Ctx, w *World) error {
	slot, equipped := m.prev, m.equipped
	m.clearPending(w)
	if w != nil && !w.Self.Dead && m.switchback.Value && slot >= 0 && slot != w.Self.HeldSlot &&
		w.Self.HeldSlot == equipped && !w.Self.SlotBorrowed() && slot < 9 && slot < len(w.Inventory) {
		equipHotbarSlot(ctx, w, slot)
	}
	activeAutoWeapon.CompareAndSwap(m, nil)
	return nil
}

func (m *AutoWeapon) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.clearPending(w)
	}
	return pk, false
}

func (m *AutoWeapon) best(w *World) int {
	best, bestScore := -1, 0.0
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		s := autoweaponScore(w, w.Inventory[i])
		if s > bestScore || (s == bestScore && s > 0 && i == w.Self.HeldSlot) {
			best, bestScore = i, s
		}
	}
	return best
}

// prepare selects the best weapon; changed reports whether a switch was sent.
func (m *AutoWeapon) prepare(ctx Ctx, w *World) (slot int, it protocol.ItemInstance, changed bool) {
	slot, it = w.Self.HeldSlot, w.HeldItem()
	if w.Self.SlotBorrowedByOther(slotBorrowAutoWeapon) {
		return slot, it, false
	}
	b := m.best(w)
	if b < 0 || b == slot {
		return slot, it, false
	}
	if m.prev < 0 {
		m.prev = slot
	}
	m.equipped = b
	if m.switchback.Value {
		w.Self.setSlotBorrow(slotBorrowAutoWeapon, true)
	}
	equipHotbarSlot(ctx, w, b)
	return b, w.Inventory[b], true
}

func (m *AutoWeapon) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if eq, ok := pk.(*packet.MobEquipment); ok {
		if eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory {
			m.clearPending(w)
		}
		return pk, false
	}
	p, ok := pk.(*packet.InventoryTransaction)
	if !ok || w.Self.Dead {
		return pk, false
	}
	d, ok := p.TransactionData.(*protocol.UseItemOnEntityTransactionData)
	if !ok || d.ActionType != protocol.UseItemOnEntityActionAttack {
		return pk, false
	}
	if slot, it, changed := m.prepare(ctx, w); changed {
		d.HotBarSlot = int32(slot)
		d.HeldItem = it
	}
	return pk, false
}

func (m *AutoWeapon) OnTick(ctx Ctx, w *World) error {
	if m.prev < 0 {
		w.Self.setSlotBorrow(slotBorrowAutoWeapon, false)
		return nil
	}
	slot, equipped := m.prev, m.equipped
	m.clearPending(w)
	if !w.Self.Dead && m.switchback.Value && slot != w.Self.HeldSlot && w.Self.HeldSlot == equipped &&
		!w.Self.SlotBorrowed() && slot >= 0 && slot < 9 && slot < len(w.Inventory) {
		equipHotbarSlot(ctx, w, slot)
	}
	return nil
}
