package hack

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func enchantedItem(id int32, dmg int32, ench ...[2]int16) protocol.ItemInstance {
	it := item(id, 1)
	comp := nbt.Compound{}
	if dmg != 0 {
		comp["Damage"] = dmg
	}
	if len(ench) > 0 {
		list := make([]any, 0, len(ench))
		for _, e := range ench {
			list = append(list, map[string]any{"id": e[0], "lvl": e[1]})
		}
		comp["ench"] = list
	}
	if len(comp) > 0 {
		it.Stack.NBTData = comp
	}
	return it
}

func TestItemEnchants(t *testing.T) {
	// Nil/absent NBT returns empty map.
	if got := itemEnchants(item(11, 1)); len(got) != 0 {
		t.Fatalf("unenchanted itemEnchants = %v, want empty", got)
	}

	// Mixed integer types in []any of map[string]any and nbt.Compound.
	it := item(11, 1)
	it.Stack.NBTData = nbt.Compound{
		"ench": []any{
			map[string]any{"id": int16(enchantEfficiency), "lvl": int16(5)},
			map[string]any{"id": int32(enchantUnbreaking), "lvl": int32(3)},
			map[string]any{"id": int64(enchantFortune), "lvl": uint8(3)},
			nbt.Compound{"id": uint8(enchantSilkTouch), "lvl": int64(1)},
			map[string]any{"id": int16(enchantEfficiency), "lvl": int16(2)}, // lower duplicate ignored
			map[string]any{"id": int16(99), "lvl": int16(0)},                // lvl <= 0 ignored
			"not-a-map",
		},
	}
	got := itemEnchants(it)
	want := map[int16]int16{
		enchantEfficiency: 5,
		enchantUnbreaking: 3,
		enchantFortune:    3,
		enchantSilkTouch:  1,
	}
	if len(got) != len(want) {
		t.Fatalf("itemEnchants len=%d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for id, wl := range want {
		if got[id] != wl {
			t.Fatalf("enchant %d = %d, want %d", id, got[id], wl)
		}
	}

	// Also tolerates []nbt.Compound directly.
	it2 := item(11, 1)
	it2.Stack.NBTData = nbt.Compound{
		"ench": []nbt.Compound{
			{"id": int16(enchantFortune), "lvl": int16(2)},
		},
	}
	if g2 := itemEnchants(it2); g2[enchantFortune] != 2 {
		t.Fatalf("[]nbt.Compound fortune = %d, want 2", g2[enchantFortune])
	}
}

func TestWorldEffectsMobEffectLifecycle(t *testing.T) {
	w := testWorld()
	w.ObserveClient(authInput(w.Self.Pos, 100))

	// Add Haste I (amp=0) for 50 ticks (expires at tick 150).
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectHaste,
		Amplifier:       0,
		Duration:        50,
		Tick:            100,
	})
	st, ok := w.Effect(packet.EffectHaste)
	if !ok || st.Amplifier != 0 || st.ExpiryTick != 150 {
		t.Fatalf("after Add: st=%+v ok=%v, want amp=0 expiry=150", st, ok)
	}

	// Effect on another entity is ignored.
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: 999,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectMiningFatigue,
		Amplifier:       2,
		Duration:        200,
	})
	if _, ok := w.Effect(packet.EffectMiningFatigue); ok {
		t.Fatalf("other entity's effect leaked into World.Effects")
	}

	// Modify upgrades to Haste II (amp=1) for 20 ticks from current tick 110 (p.Tick==0 uses Self.Tick).
	w.ObserveClient(authInput(w.Self.Pos, 110))
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectModify,
		EffectType:      packet.EffectHaste,
		Amplifier:       1,
		Duration:        20,
	})
	st, ok = w.Effect(packet.EffectHaste)
	if !ok || st.Amplifier != 1 || st.ExpiryTick != 130 {
		t.Fatalf("after Modify: st=%+v ok=%v, want amp=1 expiry=130", st, ok)
	}

	// Still active at tick 129, expired and pruned at tick 130.
	w.ObserveClient(authInput(w.Self.Pos, 129))
	if _, ok := w.Effect(packet.EffectHaste); !ok {
		t.Fatalf("effect expired early at tick 129")
	}
	w.ObserveClient(authInput(w.Self.Pos, 130))
	if _, ok := w.Effect(packet.EffectHaste); ok {
		t.Fatalf("effect still active at expiry tick 130")
	}
	if _, raw := w.Effects[packet.EffectHaste]; raw {
		t.Fatalf("expired effect was not pruned from World.Effects")
	}

	// Negative duration = infinite; Remove deletes it.
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectMiningFatigue,
		Amplifier:       1,
		Duration:        -1,
	})
	w.ObserveClient(authInput(w.Self.Pos, 999999))
	if st, ok := w.Effect(packet.EffectMiningFatigue); !ok || st.Amplifier != 1 {
		t.Fatalf("infinite effect lost: st=%+v ok=%v", st, ok)
	}
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectRemove,
		EffectType:      packet.EffectMiningFatigue,
	})
	if _, ok := w.Effect(packet.EffectMiningFatigue); ok {
		t.Fatalf("effect persisted after MobEffectRemove")
	}

	// Respawn clears active effects.
	w.ObserveServer(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectHaste,
		Amplifier:       1,
		Duration:        500,
	})
	w.ObserveServer(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: w.Self.Pos})
	if len(w.Effects) != 0 {
		t.Fatalf("Respawn did not clear World.Effects: %+v", w.Effects)
	}
}

func TestBreakTicksFor(t *testing.T) {
	newPickWorld := func() *World {
		w := testWorld()
		w.ItemNames[30] = "minecraft:diamond_pickaxe"
		w.ItemNames[31] = "minecraft:diamond_shovel"
		w.ItemNames[32] = "minecraft:diamond_helmet"
		return w
	}

	// Table test: diamond pick on deepslate (hardness 3) unenchanted vs Efficiency V vs Haste II,
	// plus Efficiency V + Haste II, instant stone break, wrong tool, Mining Fatigue, underwater, airborne.
	tests := []struct {
		name      string
		block     string
		held      protocol.ItemInstance
		setup     func(w *World)
		wantTicks int
		wantOK    bool
	}{
		{
			name:      "deepslate diamond pick unenchanted",
			block:     "minecraft:deepslate",
			held:      enchantedItem(30, 0),
			wantTicks: 12, // speed=8, dmg=8/3/30=8/90, ceil(11.25)=12
			wantOK:    true,
		},
		{
			name:      "deepslate diamond pick Efficiency V",
			block:     "minecraft:deepslate",
			held:      enchantedItem(30, 0, [2]int16{enchantEfficiency, 5}),
			wantTicks: 3, // speed=8+26=34, dmg=34/90, ceil(90/34)=3
			wantOK:    true,
		},
		{
			name:  "deepslate diamond pick Haste II",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.ObserveServer(&packet.MobEffect{
					EntityRuntimeID: w.Self.RuntimeID,
					Operation:       packet.MobEffectAdd,
					EffectType:      packet.EffectHaste,
					Amplifier:       1, // Haste II -> x1.4
					Duration:        200,
				})
			},
			wantTicks: 9, // speed=8*1.4=11.2, ceil(90/11.2)=ceil(8.0357)=9
			wantOK:    true,
		},
		{
			name:  "deepslate diamond pick Efficiency V + Haste II",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0, [2]int16{enchantEfficiency, 5}),
			setup: func(w *World) {
				w.ObserveServer(&packet.MobEffect{
					EntityRuntimeID: w.Self.RuntimeID,
					Operation:       packet.MobEffectAdd,
					EffectType:      packet.EffectHaste,
					Amplifier:       1,
					Duration:        200,
				})
			},
			wantTicks: 2, // speed=34*1.4=47.6, ceil(90/47.6)=ceil(1.89)=2
			wantOK:    true,
		},
		{
			name:  "stone diamond pick Efficiency V + Haste II instant",
			block: "minecraft:stone",
			held:  enchantedItem(30, 0, [2]int16{enchantEfficiency, 5}),
			setup: func(w *World) {
				w.ObserveServer(&packet.MobEffect{
					EntityRuntimeID: w.Self.RuntimeID,
					Operation:       packet.MobEffectAdd,
					EffectType:      packet.EffectHaste,
					Amplifier:       1,
					Duration:        200,
				})
			},
			wantTicks: 1, // speed=47.6, dmg=47.6/1.5/30=1.057>1 -> 1 tick
			wantOK:    true,
		},
		{
			name:      "wrong tool ignores Efficiency",
			block:     "minecraft:deepslate",
			held:      enchantedItem(31, 0, [2]int16{enchantEfficiency, 5}), // shovel on deepslate
			wantTicks: 300,                                                  // speed=1, canHarvest=false, dmg=1/3/100 -> 300
			wantOK:    true,
		},
		{
			name:  "deepslate diamond pick Mining Fatigue I",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.ObserveServer(&packet.MobEffect{
					EntityRuntimeID: w.Self.RuntimeID,
					Operation:       packet.MobEffectAdd,
					EffectType:      packet.EffectMiningFatigue,
					Amplifier:       0, // 0.3^1 = 0.3
					Duration:        200,
				})
			},
			wantTicks: 38, // speed=2.4, ceil(90/2.4)=ceil(37.5)=38
			wantOK:    true,
		},
		{
			name:  "Mining Fatigue capped at amp+1=4",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.ObserveServer(&packet.MobEffect{
					EntityRuntimeID: w.Self.RuntimeID,
					Operation:       packet.MobEffectAdd,
					EffectType:      packet.EffectMiningFatigue,
					Amplifier:       5, // capped at 0.3^4 = 0.0081
					Duration:        200,
				})
			},
			wantTicks: int(math.Ceil(90.0 / (8.0 * math.Pow(0.3, 4)))), // 1389
			wantOK:    true,
		},
		{
			name:  "underwater without Aqua Affinity",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.BlockAt = func(x, y, z int32) (string, bool) {
					return "minecraft:water", true
				}
			},
			wantTicks: 57, // speed=8*0.2=1.6, ceil(90/1.6)=ceil(56.25)=57
			wantOK:    true,
		},
		{
			name:  "underwater with Aqua Affinity helmet",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.BlockAt = func(x, y, z int32) (string, bool) {
					return "minecraft:water", true
				}
				w.Armour[0] = enchantedItem(32, 0, [2]int16{enchantAquaAffinity, 1})
			},
			wantTicks: 12,
			wantOK:    true,
		},
		{
			name:  "airborne via InputFlagJumping",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.ObserveClient(authInput(w.Self.Pos, 1, packet.InputFlagJumping))
			},
			wantTicks: 57, // speed=1.6 -> 57
			wantOK:    true,
		},
		{
			name:  "airborne via MovePlayer OnGround=false",
			block: "minecraft:deepslate",
			held:  enchantedItem(30, 0),
			setup: func(w *World) {
				w.ObserveServer(&packet.MovePlayer{
					EntityRuntimeID: w.Self.RuntimeID,
					Position:        w.Self.Pos,
					OnGround:        false,
				})
			},
			wantTicks: 57,
			wantOK:    true,
		},
		{
			name:      "unknown block returns false",
			block:     "minecraft:totally_unknown_block",
			held:      enchantedItem(30, 0),
			wantTicks: 0,
			wantOK:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newPickWorld()
			if tc.setup != nil {
				tc.setup(w)
			}
			got, ok := breakTicksFor(w, tc.block, tc.held)
			if ok != tc.wantOK || got != tc.wantTicks {
				t.Fatalf("breakTicksFor(%q) = (%d, %v), want (%d, %v)", tc.block, got, ok, tc.wantTicks, tc.wantOK)
			}
		})
	}

	// Verify vanillaBreakTicks matches unenchanted breakTicksFor.
	w := newPickWorld()
	for _, blk := range []string{"minecraft:stone", "minecraft:deepslate", "minecraft:deepslate_diamond_ore", "minecraft:obsidian"} {
		vt, vok := vanillaBreakTicks(blk, "minecraft:diamond_pickaxe")
		bt, bok := breakTicksFor(w, blk, enchantedItem(30, 0))
		if vt != bt || vok != bok {
			t.Fatalf("%s: vanillaBreakTicks=(%d,%v) != breakTicksFor=(%d,%v)", blk, vt, vok, bt, bok)
		}
	}
}

func TestFaceTowardAndBlockBreakerFace(t *testing.T) {
	pos := protocol.BlockPos{10, 20, 30} // center = (10.5, 20.5, 30.5)
	faceTests := []struct {
		name string
		eye  mgl32.Vec3
		want int32
	}{
		{"down (-Y)", mgl32.Vec3{10.6, 18.0, 30.4}, 0},
		{"up (+Y)", mgl32.Vec3{10.6, 23.0, 30.4}, 1},
		{"north (-Z)", mgl32.Vec3{10.5, 20.6, 28.0}, 2},
		{"south (+Z)", mgl32.Vec3{10.5, 20.6, 33.0}, 3},
		{"west (-X)", mgl32.Vec3{8.0, 20.6, 30.5}, 4},
		{"east (+X)", mgl32.Vec3{13.0, 20.6, 30.5}, 5},
	}
	for _, tc := range faceTests {
		if got := faceToward(tc.eye, pos); got != tc.want {
			t.Errorf("faceToward(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Multi-tick break with explicit face 0 (down) — tests zero-value face isn't clobbered to 1.
	var b blockBreaker
	p1 := authInput(mgl32.Vec3{10.5, 18.5, 30.5}, 1)
	if inst := b.start(p1, pos, 3, 0); inst {
		t.Fatalf("expected non-instant start for 3 ticks")
	}
	acts, _ := p1.BlockActions.Value()
	if len(acts) != 1 || acts[0].Action != protocol.PlayerActionStartBreak || acts[0].Face != 0 {
		t.Fatalf("tick 1 actions = %+v, want StartBreak face 0", acts)
	}

	p2 := authInput(mgl32.Vec3{10.5, 18.5, 30.5}, 2)
	fin, dest := b.step(p2, false)
	acts, _ = p2.BlockActions.Value()
	if fin || dest || len(acts) != 1 || acts[0].Action != protocol.PlayerActionCrackBreak || acts[0].Face != 0 {
		t.Fatalf("tick 2: fin=%v dest=%v acts=%+v, want CrackBreak face 0", fin, dest, acts)
	}

	p3 := authInput(mgl32.Vec3{10.5, 18.5, 30.5}, 3)
	fin, dest = b.step(p3, false)
	acts, _ = p3.BlockActions.Value()
	if !fin || !dest || len(acts) != 2 || acts[0].Face != 0 || acts[1].Face != 0 {
		t.Fatalf("tick 3: fin=%v dest=%v acts=%+v, want PredictDestroy+StopBreak face 0", fin, dest, acts)
	}

	// Abort + flushAbort preserves face 0.
	p4 := authInput(mgl32.Vec3{10.5, 18.5, 30.5}, 4)
	b.start(p4, pos, 5, 0)
	b.abort()
	p5 := authInput(mgl32.Vec3{10.5, 18.5, 30.5}, 5)
	if !b.flushAbort(p5) {
		t.Fatalf("expected flushAbort=true")
	}
	acts, _ = p5.BlockActions.Value()
	if len(acts) != 1 || acts[0].Action != protocol.PlayerActionAbortBreak || acts[0].Face != 0 {
		t.Fatalf("flushAbort actions = %+v, want AbortBreak face 0", acts)
	}

	// Step with invalid=true preserves face 4 (west).
	p6 := authInput(mgl32.Vec3{8.5, 20.5, 30.5}, 6)
	b.start(p6, pos, 5, 4)
	p7 := authInput(mgl32.Vec3{8.5, 20.5, 30.5}, 7)
	fin, dest = b.step(p7, true)
	acts, _ = p7.BlockActions.Value()
	if !fin || dest || len(acts) != 1 || acts[0].Action != protocol.PlayerActionAbortBreak || acts[0].Face != 4 {
		t.Fatalf("invalid step: fin=%v dest=%v acts=%+v, want AbortBreak face 4", fin, dest, acts)
	}

	// Instant break with explicit face 2 (north) also clears any previously active break.
	b.start(authInput(mgl32.Vec3{10.5, 20.5, 28.5}, 7), pos, 5, 3)
	p8 := authInput(mgl32.Vec3{10.5, 20.5, 28.5}, 8)
	if !b.start(p8, pos, 1, 2) {
		t.Fatalf("expected instant break for ticks=1")
	}
	if b.active {
		t.Fatalf("instant break left blockBreaker.active=true")
	}
	acts, _ = p8.BlockActions.Value()
	if len(acts) != 3 || acts[0].Face != 2 || acts[1].Face != 2 || acts[2].Face != 2 {
		t.Fatalf("instant break actions = %+v, want 3 actions with face 2", acts)
	}

	// Default face (omitted) stays 1 for backwards compatibility.
	p9 := authInput(mgl32.Vec3{10.5, 20.5, 28.5}, 9)
	b.start(p9, pos, 2)
	acts, _ = p9.BlockActions.Value()
	if len(acts) != 1 || acts[0].Face != 1 {
		t.Fatalf("default start face = %+v, want face 1", acts)
	}
	p10 := authInput(mgl32.Vec3{10.5, 20.5, 28.5}, 10)
	b.step(p10, false)
	acts, _ = p10.BlockActions.Value()
	if len(acts) != 2 || acts[0].Face != 1 || acts[1].Face != 1 {
		t.Fatalf("default finish face = %+v, want face 1", acts)
	}
}

func TestWorldItemDropsNearCountItemFreeSlots(t *testing.T) {
	w := testWorld()
	w.ItemNames[40] = "minecraft:diamond"

	// Spawn two dropped diamonds, one far diamond, one zombie, and one player.
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 10, EntityUniqueID: 10,
		Position: mgl32.Vec3{10, 12, 10}, Item: item(40, 1),
	})
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 11, EntityUniqueID: 11,
		Position: mgl32.Vec3{12, 12, 10}, Item: item(40, 2),
	})
	w.ObserveServer(&packet.AddItemActor{
		EntityRuntimeID: 12, EntityUniqueID: 12,
		Position: mgl32.Vec3{25, 12, 10}, Item: item(13, 1),
	})
	spawnMob(w, 20, "minecraft:zombie", mgl32.Vec3{10.5, 12, 10})
	spawnPlayer(w, 21, "steve", mgl32.Vec3{10.2, 13.62, 10})

	// Custom nametag metadata update must not clobber ItemName.
	w.ObserveServer(&packet.SetActorData{
		EntityRuntimeID: 10,
		EntityMetadata:  protocol.EntityMetadata{protocol.EntityDataKeyName: "shiny"},
	})

	drops := w.ItemDropsNear(mgl32.Vec3{11.5, 12, 10}, 3.0)
	if len(drops) != 2 {
		t.Fatalf("ItemDropsNear len=%d, want 2", len(drops))
	}
	// Closest to x=11.5 is rt 11 (x=12, dist 0.5), then rt 10 (x=10, dist 1.5).
	if drops[0].RuntimeID != 11 || drops[1].RuntimeID != 10 {
		t.Fatalf("ItemDropsNear order = [%d, %d], want [11, 10]", drops[0].RuntimeID, drops[1].RuntimeID)
	}
	if drops[0].ItemName != "minecraft:diamond" || drops[0].Name != "minecraft:diamond" {
		t.Fatalf("drop 0 item name = (%q, %q), want minecraft:diamond", drops[0].ItemName, drops[0].Name)
	}
	if drops[1].ItemName != "minecraft:diamond" {
		t.Fatalf("drop 1 ItemName = %q, want minecraft:diamond even after SetActorData", drops[1].ItemName)
	}

	// CountItem and FreeSlots over 36-slot Inventory.
	if got := w.FreeSlots(); got != 36 {
		t.Fatalf("empty inventory FreeSlots = %d, want 36", got)
	}
	w.Inventory[0] = item(40, 5)  // 5 diamonds in hotbar
	w.Inventory[15] = item(40, 7) // 7 diamonds in main inv
	w.Inventory[1] = item(13, 64) // 64 cobblestone
	w.Inventory[2] = item(40, 0)  // zero-count counts as free and 0 items
	if got := w.CountItem("diamond"); got != 12 {
		t.Fatalf("CountItem(diamond) = %d, want 12", got)
	}
	if got := w.CountItem("cobblestone"); got != 64 {
		t.Fatalf("CountItem(cobblestone) = %d, want 64", got)
	}
	if got := w.CountItem(""); got != 0 {
		t.Fatalf("CountItem(\"\") = %d, want 0", got)
	}
	if got := w.FreeSlots(); got != 33 {
		t.Fatalf("FreeSlots = %d, want 33", got)
	}
}

func TestItemDurabilityLeftAndBestPickaxe(t *testing.T) {
	w := testWorld()
	w.ItemNames[50] = "minecraft:wooden_pickaxe"
	w.ItemNames[51] = "minecraft:iron_pickaxe"
	w.ItemNames[52] = "minecraft:diamond_pickaxe"
	w.ItemNames[53] = "minecraft:netherite_pickaxe"

	// itemDurabilityLeft tests.
	left, maxD, ok := itemDurabilityLeft(w, enchantedItem(52, 0))
	if !ok || left != 1562 || maxD != 1562 {
		t.Fatalf("undamaged diamond pick = (%d,%d,%v), want (1562,1562,true)", left, maxD, ok)
	}
	left, maxD, ok = itemDurabilityLeft(w, enchantedItem(52, 1553))
	if !ok || left != 9 || maxD != 1562 {
		t.Fatalf("damaged diamond pick = (%d,%d,%v), want (9,1562,true)", left, maxD, ok)
	}
	left, maxD, ok = itemDurabilityLeft(w, enchantedItem(52, 9999))
	if !ok || left != 0 || maxD != 1562 {
		t.Fatalf("over-damaged diamond pick = (%d,%d,%v), want (0,1562,true)", left, maxD, ok)
	}
	if _, _, ok := itemDurabilityLeft(w, item(13, 10)); ok {
		t.Fatalf("cobblestone should not have durability")
	}
	if _, _, ok := itemDurabilityLeft(w, protocol.ItemInstance{}); ok {
		t.Fatalf("empty item should not have durability")
	}

	// bestPickaxe: empty hotbar -> false (even with pickaxe in slot 10).
	w.Inventory[10] = enchantedItem(53, 0, [2]int16{enchantFortune, 3}, [2]int16{enchantEfficiency, 5})
	if slot, ok := bestPickaxe(w, true); ok || slot != -1 {
		t.Fatalf("non-hotbar pickaxe selected: slot=%d ok=%v", slot, ok)
	}

	// Hotbar setup:
	// slot 0: diamond pick Eff V + Silk Touch (ok for !wantFortune, forbidden for wantFortune)
	// slot 1: diamond pick Fortune III + Eff II (best for wantFortune)
	// slot 2: iron pick Fortune III + Eff V (lower tier than diamond)
	// slot 3: netherite pick Fortune III + Eff V with durability left = 9 (SKIPPED < 10)
	// slot 4: diamond pick unenchanted with durability left = 10 (eligible)
	w.Inventory[0] = enchantedItem(52, 0, [2]int16{enchantEfficiency, 5}, [2]int16{enchantSilkTouch, 1})
	w.Inventory[1] = enchantedItem(52, 0, [2]int16{enchantFortune, 3}, [2]int16{enchantEfficiency, 2})
	w.Inventory[2] = enchantedItem(51, 0, [2]int16{enchantFortune, 3}, [2]int16{enchantEfficiency, 5})
	w.Inventory[3] = enchantedItem(53, 2032-9, [2]int16{enchantFortune, 3}, [2]int16{enchantEfficiency, 5})
	w.Inventory[4] = enchantedItem(52, 1562-10)

	if slot, ok := bestPickaxe(w, true); !ok || slot != 1 {
		t.Fatalf("bestPickaxe(wantFortune=true) = (%d, %v), want (1, true)", slot, ok)
	}
	if slot, ok := bestPickaxe(w, false); !ok || slot != 0 {
		t.Fatalf("bestPickaxe(wantFortune=false) = (%d, %v), want (0, true)", slot, ok)
	}

	// Only silk touch in hotbar: wantFortune=true returns false; wantFortune=false returns slot 0.
	for i := 1; i < 9; i++ {
		w.Inventory[i] = protocol.ItemInstance{}
	}
	if slot, ok := bestPickaxe(w, true); ok || slot != -1 {
		t.Fatalf("silk touch selected when wantFortune=true: (%d, %v)", slot, ok)
	}
	if slot, ok := bestPickaxe(w, false); !ok || slot != 0 {
		t.Fatalf("silk touch skipped when wantFortune=false: (%d, %v)", slot, ok)
	}

	// Exact durability boundary: left == 10 is eligible, left == 9 is skipped.
	w.Inventory[0] = enchantedItem(52, 1562-10)
	if slot, ok := bestPickaxe(w, true); !ok || slot != 0 {
		t.Fatalf("durability left=10 skipped: (%d, %v)", slot, ok)
	}
	w.Inventory[0] = enchantedItem(52, 1562-9)
	if slot, ok := bestPickaxe(w, true); ok || slot != -1 {
		t.Fatalf("durability left=9 selected: (%d, %v)", slot, ok)
	}

	// Higher tier beats lower tier even when lower tier has Fortune III.
	w.Inventory[0] = enchantedItem(51, 0, [2]int16{enchantFortune, 3}) // iron Fortune III
	w.Inventory[1] = enchantedItem(52, 0)                              // diamond unenchanted
	if slot, ok := bestPickaxe(w, true); !ok || slot != 1 {
		t.Fatalf("higher tier should beat lower tier Fortune: got (%d, %v), want (1, true)", slot, ok)
	}
}

func TestRotateClientAndCardinalYaw(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{12.5, -58 + EyeHeight, -4.5}
	w.Self.Tick = 420
	ctx := &fakeCtx{}

	if err := rotateClient(ctx, w, 90, 15); err != nil {
		t.Fatalf("rotateClient error: %v", err)
	}
	// The client only applies part of a Reset turn, so the World keeps the last observed yaw.
	if w.Self.Yaw != 0 || w.Self.Pitch != 0 {
		t.Fatalf("Self.Yaw/Pitch = (%v, %v), want unchanged (0, 0)", w.Self.Yaw, w.Self.Pitch)
	}
	moves := sentTo[*packet.MovePlayer](ctx.toClient)
	if len(moves) != 1 {
		t.Fatalf("sent %d MovePlayer packets, want 1", len(moves))
	}
	mp := moves[0]
	if mp.EntityRuntimeID != w.Self.RuntimeID ||
		mp.Position != w.Self.Pos ||
		mp.Yaw != 90 || mp.HeadYaw != 90 || mp.Pitch != 15 ||
		mp.Mode != packet.MoveModeReset ||
		!mp.OnGround ||
		mp.Tick != 420 {
		t.Fatalf("unexpected MovePlayer packet: %+v", mp)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("rotateClient must not send to server, got %d packets", len(ctx.toServer))
	}

	// Cardinal yaw values and round-trip agreement with cardinalForward & LookVector.
	dirs := []struct {
		dx, dz  int32
		wantYaw float32
	}{
		{0, 1, 0},    // +Z south
		{-1, 0, 90},  // -X west
		{0, -1, 180}, // -Z north
		{1, 0, -90},  // +X east
	}
	for _, d := range dirs {
		yaw := cardinalYaw(d.dx, d.dz)
		if yaw != d.wantYaw {
			t.Errorf("cardinalYaw(%d, %d) = %v, want %v", d.dx, d.dz, yaw, d.wantYaw)
		}
		fx, fz := cardinalForward(yaw)
		if fx != d.dx || fz != d.dz {
			t.Errorf("round-trip cardinalForward(cardinalYaw(%d,%d)) = (%d,%d)", d.dx, d.dz, fx, fz)
		}
		lv := LookVector(yaw, 0)
		if math.Abs(float64(lv.X()-float32(d.dx))) > 1e-5 || math.Abs(float64(lv.Z()-float32(d.dz))) > 1e-5 {
			t.Errorf("LookVector(%v, 0) = %v, want (%d, 0, %d)", yaw, lv, d.dx, d.dz)
		}
	}
}
