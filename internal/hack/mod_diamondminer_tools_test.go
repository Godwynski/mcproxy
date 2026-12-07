package hack

import (
	"mcproxy/internal/miner"

	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func pickWorld(slots map[int]protocol.ItemInstance) *World {
	w := testWorld()
	w.ItemNames[49] = "minecraft:stone_pickaxe"
	w.ItemNames[50] = "minecraft:wooden_pickaxe"
	w.ItemNames[51] = "minecraft:iron_pickaxe"
	w.ItemNames[52] = "minecraft:diamond_pickaxe"
	w.ItemNames[53] = "minecraft:netherite_pickaxe"
	for i := range w.Inventory {
		w.Inventory[i] = protocol.ItemInstance{}
	}
	for i, it := range slots {
		w.Inventory[i] = it
	}
	w.Self.HeldSlot = 8
	return w
}

func TestMinerPickForOrePrefersFortuneOverTier(t *testing.T) {
	w := pickWorld(map[int]protocol.ItemInstance{
		0: enchantedItem(53, 0, [2]int16{enchantEfficiency, 5}),                              // netherite Eff V
		1: enchantedItem(51, 0, [2]int16{enchantFortune, 3}),                                 // iron Fortune III
		2: enchantedItem(52, 0, [2]int16{enchantFortune, 2}, [2]int16{enchantEfficiency, 5}), // diamond Fortune II
	})
	if slot, ok := minerPickFor(w, true, true, 10); !ok || slot != 1 {
		t.Fatalf("ore pick = (%d,%v), want iron Fortune III in slot 1", slot, ok)
	}
	// Fortune disabled by setting: best tier wins.
	if slot, _ := minerPickFor(w, true, false, 10); slot != 0 {
		t.Fatalf("ore pick without fortune pref = %d, want netherite slot 0", slot)
	}
	// Stone: fastest pick (netherite Eff V), not the Fortune pick.
	if slot, _ := minerPickFor(w, false, false, 10); slot != 0 {
		t.Fatalf("stone pick = %d, want netherite Eff V slot 0", slot)
	}
}

func TestMinerPickForOreNeedsIronAndAvoidsSilkTouch(t *testing.T) {
	low := pickWorld(map[int]protocol.ItemInstance{0: item(49, 1), 1: item(50, 1)}) // stone + wooden
	if slot, ok := minerPickFor(low, true, true, 10); ok {
		t.Fatalf("stone/wooden picks accepted for diamond ore (slot %d)", slot)
	}
	if _, ok := minerPickFor(low, false, false, 10); !ok {
		t.Fatalf("stone pick refused for deepslate")
	}
	silk := pickWorld(map[int]protocol.ItemInstance{
		0: enchantedItem(53, 0, [2]int16{enchantSilkTouch, 1}, [2]int16{enchantEfficiency, 5}),
		1: item(51, 1),
	})
	if slot, _ := minerPickFor(silk, true, true, 10); slot != 1 {
		t.Fatalf("ore pick = %d, want plain iron over Silk Touch netherite", slot)
	}
	onlySilk := pickWorld(map[int]protocol.ItemInstance{0: enchantedItem(52, 0, [2]int16{enchantSilkTouch, 1})})
	if slot, ok := minerPickFor(onlySilk, true, true, 10); !ok || slot != 0 {
		t.Fatalf("only Silk Touch pick: got (%d,%v), want it used rather than nothing", slot, ok)
	}
}

func TestMinerPickForSkipsWornPicks(t *testing.T) {
	// Diamond pick max 1561: damage 1555 leaves 6 uses, under the 10 reserve.
	w := pickWorld(map[int]protocol.ItemInstance{
		0: enchantedItem(52, 1555, [2]int16{enchantFortune, 3}),
		1: item(51, 1),
	})
	if slot, _ := minerPickFor(w, true, true, 10); slot != 1 {
		t.Fatalf("ore pick = %d, want fresh iron slot 1 over worn Fortune diamond", slot)
	}
	if slot, _ := minerPickFor(w, true, true, 3); slot != 0 {
		t.Fatalf("with reserve 3 the worn Fortune pick (6 left) should be used, got %d", slot)
	}
}

func TestDiamondMinerRefusesWithoutIronPick(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	for i := range env.w.Inventory {
		env.w.Inventory[i] = protocol.ItemInstance{}
	}
	env.w.ItemNames[49] = "minecraft:stone_pickaxe"
	env.w.Inventory[0] = item(49, 1)
	env.w.Self.HeldSlot = 0
	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 5; i++ {
		env.step()
	}
	if env.mod.state != minerStateHalted || !hasSayContaining(env.ctx.said, "iron-or-better") {
		t.Fatalf("state=%s said=%v, want halt explaining an iron pick is needed", env.mod.state, env.ctx.said)
	}
	if len(env.broken) != 0 {
		t.Fatalf("broke %v with only a stone pick", env.broken)
	}
}
