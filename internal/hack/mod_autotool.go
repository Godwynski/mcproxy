package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var toolMaterialRank = map[string]int{
	"netherite": 7,
	"diamond":   6,
	"iron":      5,
	"copper":    4,
	"stone":     3,
	"golden":    2,
	"wooden":    1,
}

// AutoTool switches to the best hotbar tool when the player starts breaking a block.
type AutoTool struct {
	*Base
	switchback *BoolSetting
	prev       int
	equipped   int
}

func init() { Register(func() Module { return NewAutoTool() }) }

// NewAutoTool returns a disabled AutoTool module.
func NewAutoTool() *AutoTool {
	b := NewBase("autotool", "AutoTool", CatWorld, "Switches to the best hotbar tool when breaking a block.")
	return &AutoTool{Base: b, switchback: b.Bool("switchback", "Switch back", false), prev: -1, equipped: -1}
}

func (m *AutoTool) clearPending() {
	m.prev = -1
	m.equipped = -1
}

func (m *AutoTool) OnEnable(Ctx, *World) error  { m.clearPending(); return nil }
func (m *AutoTool) OnDisable(Ctx, *World) error { m.clearPending(); return nil }

func (m *AutoTool) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.clearPending()
	}
	return pk, false
}

func (m *AutoTool) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w.Self.Dead {
		m.clearPending()
		return pk, false
	}
	switch p := pk.(type) {
	case *packet.MobEquipment:
		if p.EntityRuntimeID == w.Self.RuntimeID && p.WindowID == protocol.WindowIDInventory {
			m.clearPending()
		}
	case *packet.PlayerAuthInput:
		if w.Self.isSyntheticBreak(p.Tick) {
			return pk, false
		}
		actions, ok := p.BlockActions.Value()
		if !ok || len(actions) == 0 {
			return pk, false
		}
		var startPos, crackPos protocol.BlockPos
		hasStart, hasCrack, hasStop := false, false, false
		for _, act := range actions {
			switch act.Action {
			case protocol.PlayerActionStartBreak:
				startPos, hasStart = act.BlockPos, true
			case protocol.PlayerActionCrackBreak:
				crackPos, hasCrack = act.BlockPos, true
			case protocol.PlayerActionStopBreak, protocol.PlayerActionAbortBreak, protocol.PlayerActionPredictDestroyBlock:
				hasStop = true
			}
		}
		if hasStart {
			m.switchForBlock(ctx, w, startPos)
		} else if hasCrack {
			m.switchForBlock(ctx, w, crackPos)
		} else if hasStop {
			m.maybeSwitchBack(ctx, w)
		}
	case *packet.PlayerAction:
		switch p.ActionType {
		case protocol.PlayerActionStartBreak, protocol.PlayerActionCrackBreak:
			m.switchForBlock(ctx, w, p.BlockPosition)
		case protocol.PlayerActionStopBreak, protocol.PlayerActionAbortBreak, protocol.PlayerActionPredictDestroyBlock:
			m.maybeSwitchBack(ctx, w)
		}
	}
	return pk, false
}

func (m *AutoTool) switchForBlock(ctx Ctx, w *World, pos protocol.BlockPos) {
	if w.Self.SlotBorrowed() {
		return
	}
	name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
	if !ok || name == "" {
		return
	}
	tools := preferredTools(name)
	if len(tools) == 0 {
		return
	}
	slot := bestHotbarTool(w, tools)
	if slot < 0 || slot == w.Self.HeldSlot {
		return
	}
	if m.prev < 0 {
		m.prev = w.Self.HeldSlot
	}
	m.equipped = slot
	equipHotbarSlot(ctx, w, slot)
}

func (m *AutoTool) maybeSwitchBack(ctx Ctx, w *World) {
	if m.prev < 0 {
		return
	}
	slot, equipped := m.prev, m.equipped
	m.clearPending()
	if !m.switchback.Value || slot == w.Self.HeldSlot || w.Self.HeldSlot != equipped {
		return
	}
	if w.Self.SlotBorrowed() || w.Self.ToolJobActive() {
		return
	}
	if slot >= 0 && slot < 9 && slot < len(w.Inventory) {
		equipHotbarSlot(ctx, w, slot)
	}
}

func bestHotbarTool(w *World, toolKinds []string) int {
	return bestDurableHotbarTool(w, toolKinds, 0)
}

func bestDurableHotbarTool(w *World, toolKinds []string, minDur int) int {
	limit := min(9, len(w.Inventory))
	for _, kind := range toolKinds {
		best, bestRank, bestEff := -1, 0, -1
		for i := 0; i < limit; i++ {
			it := w.Inventory[i]
			r := toolRank(w.ItemName(it), kind)
			if r <= 0 {
				continue
			}
			if minDur > 0 {
				if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < minDur {
					continue
				}
			}
			eff := int(itemEnchants(it)[enchantEfficiency])
			better := r > bestRank ||
				(r == bestRank && eff > bestEff) ||
				(r == bestRank && eff == bestEff && i == w.Self.HeldSlot)
			if better {
				best, bestRank, bestEff = i, r, eff
			}
		}
		if best >= 0 {
			return best
		}
	}
	return -1
}

func toolRank(itemName, kind string) int {
	n := strings.TrimPrefix(itemName, "minecraft:")
	if kind == "shears" {
		if n == "shears" {
			return 1
		}
		return 0
	}
	suffix := "_" + kind
	if !strings.HasSuffix(n, suffix) {
		return 0
	}
	return toolMaterialRank[strings.TrimSuffix(n, suffix)]
}
