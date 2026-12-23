package hack

import (
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// itemMaxDurabilityTable maps base item names (without "minecraft:") to Bedrock max durability.
var itemMaxDurabilityTable = map[string]int{
	// Wooden tools
	"wooden_sword": 60, "wooden_pickaxe": 60, "wooden_axe": 60, "wooden_shovel": 60, "wooden_hoe": 60,
	// Stone tools
	"stone_sword": 132, "stone_pickaxe": 132, "stone_axe": 132, "stone_shovel": 132, "stone_hoe": 132,
	// Copper tools
	"copper_sword": 190, "copper_pickaxe": 190, "copper_axe": 190, "copper_shovel": 190, "copper_hoe": 190,
	// Iron tools
	"iron_sword": 251, "iron_pickaxe": 251, "iron_axe": 251, "iron_shovel": 251, "iron_hoe": 251,
	// Golden tools
	"golden_sword": 33, "golden_pickaxe": 33, "golden_axe": 33, "golden_shovel": 33, "golden_hoe": 33,
	// Diamond tools
	"diamond_sword": 1562, "diamond_pickaxe": 1562, "diamond_axe": 1562, "diamond_shovel": 1562, "diamond_hoe": 1562,
	// Netherite tools
	"netherite_sword": 2032, "netherite_pickaxe": 2032, "netherite_axe": 2032, "netherite_shovel": 2032, "netherite_hoe": 2032,

	// Spears
	"wooden_spear": 60, "stone_spear": 130, "copper_spear": 190, "iron_spear": 250, "golden_spear": 30,
	"diamond_spear": 1560, "netherite_spear": 2030,

	// Armour
	"leather_helmet": 55, "leather_chestplate": 80, "leather_leggings": 75, "leather_boots": 65,
	"copper_helmet": 121, "copper_chestplate": 176, "copper_leggings": 165, "copper_boots": 143,
	"golden_helmet": 77, "golden_chestplate": 112, "golden_leggings": 105, "golden_boots": 91,
	"chainmail_helmet": 165, "chainmail_chestplate": 240, "chainmail_leggings": 225, "chainmail_boots": 195,
	"iron_helmet": 165, "iron_chestplate": 240, "iron_leggings": 225, "iron_boots": 195,
	"diamond_helmet": 363, "diamond_chestplate": 528, "diamond_leggings": 495, "diamond_boots": 429,
	"netherite_helmet": 407, "netherite_chestplate": 592, "netherite_leggings": 555, "netherite_boots": 481,
	"turtle_helmet": 275,

	// Special gear
	"fishing_rod": 384, "shears": 238, "flint_and_steel": 64, "brush": 64, "carrot_on_a_stick": 25,
	"elytra":   432,
	"shield":   336,
	"trident":  250,
	"bow":      384,
	"crossbow": 465,
	"mace":     500,
}

func itemMaxDurability(name string) int {
	return itemMaxDurabilityTable[strings.TrimPrefix(name, "minecraft:")]
}

func itemDamage(it protocol.ItemInstance) int {
	if it.Stack.NBTData == nil {
		return 0
	}
	v, ok := it.Stack.NBTData["Damage"]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case int32:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case int16:
		return int(n)
	case uint32:
		return int(n)
	case uint16:
		return int(n)
	default:
		return 0
	}
}

type durabilityKey struct {
	slot    int
	netID   int32
	stackID int32
}

// Durability warns when held tools/weapons or worn armour drop below a durability threshold,
// and optionally swaps the held item to a safe hotbar slot.
type Durability struct {
	*Base
	percent *IntSetting
	swap    *BoolSetting

	warnedHeld   durabilityKey
	hasHeldWarn  bool
	warnedArmour [4]bool
}

func init() { Register(func() Module { return NewDurability() }) }

// NewDurability returns a disabled Durability module.
func NewDurability() *Durability {
	b := NewBase("durability", "Durability", CatPlayer, "Warns when held gear or armour is low and swaps away from nearly broken tools.")
	return &Durability{
		Base:    b,
		percent: b.Int("percent", "Min %", 10, 1, 50),
		swap:    b.Bool("swap", "Swap", true),
	}
}

func (m *Durability) OnEnable(Ctx, *World) error {
	m.reset()
	return nil
}

func (m *Durability) OnDisable(Ctx, *World) error {
	m.reset()
	return nil
}

func (m *Durability) reset() {
	m.hasHeldWarn = false
	m.warnedHeld = durabilityKey{}
	m.warnedArmour = [4]bool{}
}

// itemDurabilityLeft returns remaining and maximum durability for it, or (0, 0, false)
// when it is empty or not a damageable item.
func itemDurabilityLeft(w *World, it protocol.ItemInstance) (left, maxDur int, ok bool) {
	if w == nil {
		return 0, 0, false
	}
	maxDur = itemMaxDurability(w.ItemName(it))
	if maxDur <= 0 {
		return 0, 0, false
	}
	rem := maxDur - itemDamage(it)
	if rem < 0 {
		rem = 0
	} else if rem > maxDur {
		rem = maxDur
	}
	return rem, maxDur, true
}

func (m *Durability) isLow(w *World, it protocol.ItemInstance) (name string, pct int, low bool) {
	rem, maxDur, ok := itemDurabilityLeft(w, it)
	if !ok {
		return "", 0, false
	}
	name = w.ItemName(it)
	if rem*100 >= m.percent.Value*maxDur {
		return name, rem * 100 / maxDur, false
	}
	return strings.TrimPrefix(name, "minecraft:"), rem * 100 / maxDur, true
}

func (m *Durability) findSafeSlot(w *World) int {
	fallback := -1
	limit := min(9, len(w.Inventory))
	for i := 0; i < limit; i++ {
		if i == w.Self.HeldSlot {
			continue
		}
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return i
		}
		if fallback < 0 && itemMaxDurability(w.ItemName(it)) == 0 {
			fallback = i
		}
	}
	return fallback
}

func (m *Durability) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		return nil
	}

	// Held item check.
	held := w.HeldItem()
	if name, pct, low := m.isLow(w, held); low {
		key := durabilityKey{slot: w.Self.HeldSlot, netID: held.Stack.NetworkID, stackID: held.StackNetworkID}
		if !m.hasHeldWarn || m.warnedHeld != key {
			m.hasHeldWarn = true
			m.warnedHeld = key
			if err := ctx.Say(fmt.Sprintf("Durability low: %s (%d%%)", name, pct)); err != nil {
				return err
			}
		}
		// A module running a tool job (DiamondMiner, VeinMiner, TreeChop) manages its own tool wear.
		if m.swap.Value && !w.Self.ToolJobActive() {
			if safe := m.findSafeSlot(w); safe >= 0 {
				equipHotbarSlot(ctx, w, safe)
				m.hasHeldWarn = false
				m.warnedHeld = durabilityKey{}
			}
		}
	} else {
		m.hasHeldWarn = false
		m.warnedHeld = durabilityKey{}
	}

	// Worn armour check (warn only, never swap).
	for i := 0; i < min(4, len(w.Armour)); i++ {
		if name, pct, low := m.isLow(w, w.Armour[i]); low {
			if !m.warnedArmour[i] {
				m.warnedArmour[i] = true
				if err := ctx.Say(fmt.Sprintf("Armour durability low: %s (%d%%)", name, pct)); err != nil {
					return err
				}
			}
		} else {
			m.warnedArmour[i] = false
		}
	}
	return nil
}
