package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var toolMaterialRank = map[string]int{
	"netherite": 6,
	"diamond":   5,
	"iron":      4,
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

// preferredTools returns tool kinds in priority order for blockName.
func preferredTools(blockName string) []string {
	b := strings.TrimPrefix(blockName, "minecraft:")
	switch {
	case b == "" || b == "air" || b == "cave_air" || b == "void_air" || b == "bedrock":
		return nil
	case strings.HasSuffix(b, "_leaves") || strings.Contains(b, "leaves"):
		return []string{"shears", "hoe"}
	case b == "wool" || strings.HasSuffix(b, "_wool") || b == "web" || b == "cobweb":
		return []string{"shears"}
	case b == "hay_block" || strings.Contains(b, "hay") || b == "moss_block" ||
		b == "nether_wart_block" || b == "warped_wart_block" || b == "shroomlight" ||
		b == "sponge" || b == "sculk" || b == "target":
		return []string{"hoe"}
	case b == "dirt" || b == "coarse_dirt" || b == "dirt_with_roots" || b == "grass_block" ||
		b == "grass_path" || b == "podzol" || b == "mycelium" || b == "mud" || b == "packed_mud" ||
		b == "clay" || b == "gravel" || b == "sand" || b == "red_sand" || b == "snow" ||
		b == "snow_layer" || b == "soul_sand" || b == "soul_soil" || b == "farmland" ||
		b == "concrete_powder" || strings.HasSuffix(b, "_concrete_powder"):
		return []string{"shovel"}
	case strings.HasSuffix(b, "_log") || strings.HasSuffix(b, "_wood") ||
		strings.HasSuffix(b, "_planks") || b == "planks" ||
		strings.HasSuffix(b, "_stem") || strings.HasSuffix(b, "_hyphae") ||
		b == "crafting_table" || b == "bookshelf" || b == "chest" ||
		b == "trapped_chest" || b == "barrel":
		return []string{"axe"}
	case strings.Contains(b, "ore") || strings.Contains(b, "stone") || strings.Contains(b, "deepslate") ||
		b == "netherrack" || b == "crimson_nylium" || b == "warped_nylium" ||
		b == "granite" || b == "diorite" || b == "andesite" ||
		b == "tuff" || b == "calcite" || b == "basalt" || b == "smooth_basalt" || b == "polished_basalt" ||
		b == "blackstone" || b == "polished_blackstone" || b == "gilded_blackstone" ||
		b == "magma" || b == "magma_block" || b == "bone_block" ||
		b == "dripstone_block" || b == "terracotta" || strings.HasSuffix(b, "_terracotta") ||
		b == "obsidian" || b == "crying_obsidian" || b == "ancient_debris" ||
		b == "ice" || b == "packed_ice" || b == "blue_ice" ||
		b == "mob_spawner" || b == "trial_spawner" || b == "ender_chest" ||
		strings.Contains(b, "furnace") || b == "smoker" || b == "lit_smoker" ||
		b == "amethyst_block" || b == "budding_amethyst" ||
		strings.HasSuffix(b, "_bricks") || b == "nether_brick" || b == "red_nether_brick" || b == "brick_block" ||
		b == "prismarine" || b == "quartz_block" || b == "anvil" || b == "hopper" ||
		b == "dispenser" || b == "dropper" || strings.Contains(b, "shulker_box") ||
		strings.Contains(b, "copper_chest") || strings.HasPrefix(b, "raw_") ||
		b == "diamond_block" || b == "emerald_block" || b == "gold_block" ||
		b == "iron_block" || b == "netherite_block" || b == "lapis_block" ||
		b == "redstone_block" || b == "coal_block" || b == "copper_block":
		return []string{"pickaxe"}
	default:
		return nil
	}
}
