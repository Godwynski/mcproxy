package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The miner looks after the player on its own (docs/rd/miner-flexibility.md): it eats, moves picks and
// food from the main inventory into the hotbar, drops junk before the inventory fills, and pauses to heal
// only while healing is possible.

// minerFoodInfo is what one item of a food restores and how long it takes to eat (ticks).
type minerFoodInfo struct {
	hunger    int
	ticks     int
	emergency bool // golden apples: only to save the player's life
}

// minerFoods are the foods the miner eats by itself. Foods with side effects are left out on purpose:
// rotten flesh, spider eye, poisonous potato, raw chicken (Hunger), pufferfish, suspicious stew (random
// effect) and chorus fruit (random teleport).
var minerFoods = map[string]minerFoodInfo{
	"cooked_beef": {8, 32, false}, "cooked_porkchop": {8, 32, false}, "pumpkin_pie": {8, 32, false},
	"rabbit_stew": {10, 32, false}, "golden_carrot": {6, 32, false}, "cooked_mutton": {6, 32, false},
	"cooked_salmon": {6, 32, false}, "cooked_chicken": {6, 32, false}, "mushroom_stew": {6, 32, false},
	"beetroot_soup": {6, 32, false}, "baked_potato": {5, 32, false}, "bread": {5, 32, false},
	"cooked_rabbit": {5, 32, false}, "cooked_cod": {5, 32, false}, "apple": {4, 32, false},
	"beef": {3, 32, false}, "porkchop": {3, 32, false}, "rabbit": {3, 32, false}, "carrot": {3, 32, false},
	"mutton": {2, 32, false}, "cod": {2, 32, false}, "salmon": {2, 32, false}, "melon_slice": {2, 32, false},
	"sweet_berries": {2, 32, false}, "glow_berries": {2, 32, false}, "cookie": {2, 32, false},
	"tropical_fish": {1, 32, false}, "beetroot": {1, 32, false}, "potato": {1, 32, false},
	"dried_kelp":   {1, 16, false},
	"golden_apple": {4, 32, true}, // enchanted golden apples are too valuable to eat automatically
}

// minerJunk are mining drops the miner may throw away when the inventory is nearly full.
var minerJunk = setOf("cobbled_deepslate", "deepslate", "cobblestone", "stone", "tuff", "gravel", "flint",
	"granite", "diorite", "andesite", "dirt", "calcite", "smooth_basalt", "basalt", "blackstone", "netherrack",
	"dripstone_block", "clay", "redstone_ore", "deepslate_redstone_ore", "coal_ore", "deepslate_coal_ore",
	"copper_ore", "deepslate_copper_ore", "lapis_ore", "deepslate_lapis_ore", "redstone", "raw_copper", "coal", "lapis_lazuli")

// minerMobPlantJunk is the opt-in allowlist of mob drops and cave plants (dropMobJunk setting).
var minerMobPlantJunk = setOf("rotten_flesh", "bone", "arrow", "bow", "leather_helmet", "leather_chestplate",
	"leather_leggings", "leather_boots", "string", "spider_eye", "leaf_litter", "azalea", "flowering_azalea",
	"moss_block", "moss_carpet", "glow_lichen")

// minerFiller are junk blocks worth keeping one stack of (to block lava or bridge a gap by hand).
var minerFiller = setOf("cobbled_deepslate", "deepslate", "cobblestone", "stone")

const (
	minerEatHunger         = 14  // eat when hunger is at or below this
	minerRegenHunger       = 18  // natural regeneration needs at least this much hunger
	minerHurtHealth        = 16  // below this health, top hunger up so it regenerates
	minerEatStartTicks     = 60  // give up an eat that has not started by then
	minerHealWaitTicks     = 400 // paused for health this long without healing: stop waiting
	minerJunkFreeSlots     = 3   // drop junk when this few slots are free so diamonds always have room
	minerDropIntervalTicks = 100 // at most one junk drop per 5 s, in case a stack is picked up again
	minerInvRetryTicks     = 100 // wait after a rejected inventory request
	minerInvMaxFails       = 3   // stop moving items after this many rejections
)

type minerSlotUndo struct {
	slot int
	item protocol.ItemInstance
}

// minerSupplies is the miner's eating and inventory state.
type minerSupplies struct {
	eating     bool
	eatSlot    int
	eatItem    protocol.ItemInstance
	eatTicks   int // eating ticks left once started
	eatStarted bool
	eatWait    int // ticks since the eat was planned

	dropping  bool
	dropSlot  int
	dropPhase int
	dropWait  int // ticks before the next drop

	cooldown   int
	healWait   int
	lastHealth float32
	resume     minerState // state to return to after a supplies pause (0 = decide from the plan)

	pending  map[int32][]minerSlotUndo
	fails    int
	saidFail bool
}

// BDS only accepts moves out of the main inventory while the inventory screen is open on the server
// (otherwise FailedToValidateSrcSlot, live 2026-11-26); World.Inv opens it server-side around our requests.
func (s *minerSupplies) invBusy() bool {
	return len(s.pending) > 0
}

func (s *minerSupplies) reset(w *World) {
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowMiner, false)
	}
	pending, fails, said := s.pending, s.fails, s.saidFail
	*s = minerSupplies{pending: pending, fails: fails, saidFail: said}
}

func minerFoodOf(name string) (minerFoodInfo, bool) {
	f, ok := minerFoods[strings.TrimPrefix(name, "minecraft:")]
	return f, ok
}

// minerFindFood returns the best inventory slot (0-35) to eat now: golden apples first when critical
// (and only then), otherwise the food that fills the most hunger without wasting any, hotbar first.
func minerFindFood(w *World, critical bool) (int, minerFoodInfo, bool) {
	need := 20 - int(math.Ceil(float64(w.Self.Hunger)))
	best, bestInfo, bestScore := -1, minerFoodInfo{}, [4]int{}
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count == 0 {
			continue
		}
		f, ok := minerFoodOf(w.ItemName(it))
		if !ok || (f.emergency && !critical) || (need <= 0 && !f.emergency) {
			continue
		}
		var sc [4]int
		if f.emergency {
			sc[0] = 1
		}
		if f.hunger <= need {
			sc[1], sc[2] = 1, f.hunger
		} else {
			sc[2] = -f.hunger
		}
		if i < 9 {
			sc[3] = 1
		}
		if best < 0 || minerScoreBetter(sc[:], bestScore[:]) {
			best, bestInfo, bestScore = i, f, sc
		}
	}
	return best, bestInfo, best >= 0
}

func minerScoreBetter(a, b []int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func minerHasFood(w *World) bool {
	return minerFoodCount(w) > 0
}

// minerFoodCount returns the total count of non-emergency edible food items in the inventory.
func minerFoodCount(w *World) int {
	if w == nil {
		return 0
	}
	total := 0
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		if f, ok := minerFoodOf(w.ItemName(w.Inventory[i])); ok && !f.emergency && w.Inventory[i].Stack.Count > 0 {
			total += int(w.Inventory[i].Stack.Count)
		}
	}
	return total
}

// minerLowArmour reports any worn armour piece whose remaining durability is at or below minLeft.
func minerLowArmour(w *World, minLeft int) (string, int, bool) {
	if w == nil || minLeft <= 0 {
		return "", 0, false
	}
	for _, it := range w.Armour {
		if it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
			continue
		}
		name := w.ItemName(it)
		if rem, _, ok := itemDurabilityLeft(w, it); ok && rem <= minLeft {
			return name, rem, true
		}
	}
	return "", 0, false
}

// minerStoneBlocks are the plain stone-type blocks tunnelling fills the inventory with.
var minerStoneBlocks = setOf("cobbled_deepslate", "deepslate", "cobblestone", "stone", "tuff", "gravel",
	"granite", "diorite", "andesite", "dirt", "calcite", "smooth_basalt", "basalt", "blackstone", "netherrack",
	"dripstone_block", "clay")

// minerFullStoneSlot returns a full stack of stone-type blocks to throw away: never the held slot, a
// customised stack, or the last stack of filler blocks (kept for plugging lava and sealing).
func minerFullStoneSlot(w *World) (int, bool) {
	fillers := 0
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		if minerFiller[strings.TrimPrefix(w.ItemName(w.Inventory[i]), "minecraft:")] {
			fillers++
		}
	}
	best := -1
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		name := strings.TrimPrefix(w.ItemName(it), "minecraft:")
		if it.Stack.Count < 64 || !minerStoneBlocks[name] || i == w.Self.HeldSlot || len(it.Stack.NBTData) > 0 ||
			(minerFiller[name] && fillers <= 1) {
			continue
		}
		if best < 0 || (best < 9 && i >= 9) { // main inventory before the hotbar
			best = i
		}
	}
	return best, best >= 0
}

// minerJunkSlotWith picks the junk stack to drop: the biggest, main inventory before hotbar, never the held
// slot and never the last stack of filler blocks. allowMobPlant adds the opt-in mob/plant drops.
func minerJunkSlotWith(w *World, allowMobPlant bool) (int, bool) {
	fillers := 0
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		if minerFiller[strings.TrimPrefix(w.ItemName(w.Inventory[i]), "minecraft:")] {
			fillers++
		}
	}
	best, bestScore := -1, [2]int{}
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		name := strings.TrimPrefix(w.ItemName(it), "minecraft:")
		isJunk := minerJunk[name] || (allowMobPlant && minerMobPlantJunk[name])
		if it.Stack.Count == 0 || !isJunk || i == w.Self.HeldSlot || (minerFiller[name] && fillers <= 1) ||
			len(it.Stack.NBTData) > 0 { // named or otherwise customised stacks are never thrown away

			continue
		}
		sc := [2]int{0, int(it.Stack.Count)}
		if i >= 9 {
			sc[0] = 1
		}
		if best < 0 || minerScoreBetter(sc[:], bestScore[:]) {
			best, bestScore = i, sc
		}
	}
	return best, best >= 0
}

// canMakeRoom reports whether the miner can still free a slot by dropping junk or merging stacks.
func (m *DiamondMiner) canMakeRoom(w *World) bool {
	if m.sup.fails >= minerInvMaxFails {
		return false
	}
	if _, ok := minerJunkSlotWith(w, m.dropMobJunk != nil && m.dropMobJunk.Value); ok {
		return true
	}
	_, _, _, ok := minerConsolidatePair(w)
	return ok
}

// minerStackable reports whether an item name can be merged up to a 64-stack. Filled maps differ by number.
func minerStackable(name string) bool {
	return itemMaxStack(name) == 64 && !strings.HasSuffix(name, "filled_map")
}

// minerConsolidatePair finds two partial stacks of the same stackable item where moving src into dst
// frees a slot (or compacts partial stacks). Prefers full-slot frees and main inventory sources.
func minerConsolidatePair(w *World) (src, dst int, moveCount uint16, ok bool) {
	limit := min(36, len(w.Inventory))
	bestScore := [3]int{}
	for i := 0; i < limit; i++ {
		if i == w.Self.HeldSlot {
			continue
		}
		a := w.Inventory[i]
		if a.Stack.Count == 0 || a.Stack.Count >= 64 || a.Stack.NetworkID == 0 || len(a.Stack.NBTData) > 0 {
			continue
		}
		name := w.ItemName(a)
		if !minerStackable(name) {
			continue
		}
		for j := 0; j < limit; j++ {
			if i == j {
				continue
			}
			b := w.Inventory[j]
			if b.Stack.Count == 0 || b.Stack.Count >= 64 || b.Stack.NetworkID != a.Stack.NetworkID ||
				b.Stack.MetadataValue != a.Stack.MetadataValue || len(b.Stack.NBTData) > 0 {
				continue
			}
			room := 64 - b.Stack.Count
			if room == 0 {
				continue
			}
			move := a.Stack.Count
			freesSlot := 1
			if move > room {
				move = room
				freesSlot = 0
			}
			mainSrc := 0
			if i >= 9 {
				mainSrc = 1
			}
			sc := [3]int{freesSlot, mainSrc, int(move)}
			if !ok || minerScoreBetter(sc[:], bestScore[:]) {
				src, dst, moveCount, ok, bestScore = i, j, move, true, sc
			}
		}
	}
	return src, dst, moveCount, ok
}

// minerKeepInHotbar reports items the hotbar should keep when a pick or food is moved in.
func minerKeepInHotbar(w *World, it protocol.ItemInstance) bool {
	name := w.ItemName(it)
	if _, food := minerFoodOf(name); food {
		return true
	}
	for _, s := range []string{"_pickaxe", "_sword", "_axe", "_shovel", "_hoe", "torch", "totem", "bucket", "bow", "shield", "trident", "mace"} {
		if strings.Contains(name, s) {
			return true
		}
	}
	return false
}

// minerHotbarDest picks the hotbar slot to receive an item: empty first, then junk, then anything the
// player is unlikely to need at hand.
func minerHotbarDest(w *World) (int, bool) {
	best, bestRank := -1, 99
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		rank := 2
		switch {
		case it.Stack.Count == 0 || it.Stack.NetworkID == 0:
			rank = 0
		case minerJunk[strings.TrimPrefix(w.ItemName(it), "minecraft:")]:
			rank = 1
		case minerKeepInHotbar(w, it):
			continue
		}
		if rank < bestRank {
			best, bestRank = i, rank
		}
	}
	return best, best >= 0
}

func minerSlotInfo(slot int, it protocol.ItemInstance) protocol.StackRequestSlotInfo {
	c := byte(protocol.ContainerInventory)
	if slot < 9 {
		c = protocol.ContainerHotBar
	}
	return protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: c}, Slot: byte(slot), StackNetworkID: it.StackNetworkID}
}

// pauseFor stops moving and breaking for a supplies or vitals reason, remembering what to resume.
func (m *DiamondMiner) pauseFor(ctx Ctx, w *World, reason string) {
	if m.state != minerStatePaused && m.state != minerStateRetreat && m.state != minerStateHalted {
		m.sup.resume = m.state
	}
	m.state = minerStatePaused
	m.pauseReason = reason
	m.breaker.abort()
	m.setForward(ctx, w, false)
	m.lastProgressTick = m.tickCount
}

// giveUp handles a need the miner cannot meet: go home when a home is set, otherwise stop. It reports
// whether the caller should stop this tick.
func (m *DiamondMiner) giveUp(ctx Ctx, w *World, reason string) bool {
	if !m.hasHome {
		m.halt(ctx, w, reason)
		return true
	}
	if m.state != minerStateReturn {
		m.stopPlan(ctx, w)
		m.state = minerStateReturn
		m.sup.resume = 0
		m.lastProgressTick = m.tickCount
		if ctx != nil {
			_ = ctx.Say("Diamond Miner: " + reason + ", returning home.")
		}
	}
	return false
}

func (m *DiamondMiner) wantEat(w *World, critical bool) bool {
	h := w.Self.Hunger
	if critical && h >= 20 {
		return true // only a golden apple can help; minerFindFood allows nothing else
	}
	return h <= float32(max(minerEatHunger, m.minHunger.Value)) || (h < minerRegenHunger && w.Self.Health < minerHurtHealth)
}

// supplies runs before everything else in OnTick. It reports true when the miner must stand still
// this tick (eating, moving items, or waiting to heal).
func (m *DiamondMiner) supplies(ctx Ctx, w *World) bool {
	s := &m.sup
	if s.cooldown > 0 {
		s.cooldown--
	}
	if s.eating {
		s.eatWait++
		if (!s.eatStarted && s.eatWait > minerEatStartTicks) || s.eatWait > minerEatStartTicks+s.eatTicks+40 {
			s.reset(w)
			s.cooldown = minerInvRetryTicks
			if ctx != nil {
				_ = ctx.Say("Diamond Miner: eating did not start, trying again later")
			}
			return false
		}
		m.pauseFor(ctx, w, "eating")
		return true
	}
	if s.dropping || s.invBusy() {
		m.pauseFor(ctx, w, "sorting inventory")
		return true
	}
	if w.Self.Eating {
		// AutoEat is eating: stand still, the server slows a player using an item.
		m.pauseFor(ctx, w, "eating")
		return true
	}
	_, threatened := m.nearbyThreat(w)
	health, hunger := w.Self.Health, w.Self.Hunger
	critical := health <= float32(m.minHealth.Value)
	if critical && m.haltOnLowHealth != nil && m.haltOnLowHealth.Value {
		m.sv.recoveryReason = "low-health"
		m.halt(ctx, w, fmt.Sprintf("low health: %.0f of 20, and Min Health is %d", health, m.minHealth.Value))
		return true
	}
	canMove := s.fails < minerInvMaxFails

	if (!threatened || critical) && s.cooldown == 0 && m.wantEat(w, critical) {
		if slot, f, ok := minerFindFood(w, critical); ok {
			if slot < 9 {
				m.startEat(ctx, w, slot, f)
				return true
			}
			if canMove && m.stageToHotbar(ctx, w, slot) {
				m.pauseFor(ctx, w, "sorting inventory")
				return true
			}
		}
	}
	if hunger < float32(m.minHunger.Value) && !minerHasFood(w) {
		if m.giveUp(ctx, w, fmt.Sprintf("out of food (hunger %.0f)", hunger)) {
			return true
		}
	}
	if m.area.active && canMove && s.cooldown == 0 {
		if src, ok := m.areaNeedsFillerRestock(w); ok && m.stageToHotbar(ctx, w, src) {
			m.pauseFor(ctx, w, "sorting inventory")
			return true
		}
	}
	if s.dropWait > 0 {
		s.dropWait--
	}
	// The interval stops a re-picked stack being thrown again and again, but a completely full
	// inventory cannot wait for it: the miner would stop with junk still on hand.
	if !m.ignoringInventory() && !threatened && canMove && s.cooldown == 0 && (s.dropWait == 0 || w.FreeSlots() == 0) && w.FreeSlots() <= minerJunkFreeSlots {
		if src, dst, moveCount, ok := minerConsolidatePair(w); ok {
			if m.consolidateStack(ctx, w, src, dst, moveCount) {
				m.sv.recoveryReason = "consolidate-inv"
				m.sv.dropVerifyPending = true
				m.sv.dropFreeBefore = w.FreeSlots()
				m.pauseFor(ctx, w, "sorting inventory")
				return true
			}
		}
		allowMob := m.dropMobJunk != nil && m.dropMobJunk.Value
		if slot, ok := minerJunkSlotWith(w, allowMob); ok {
			s.dropping, s.dropSlot, s.dropPhase = true, slot, 0
			m.sv.recoveryReason = "drop-junk"
			m.sv.dropVerifyPending = true
			m.sv.dropFreeBefore = w.FreeSlots()
			m.pauseFor(ctx, w, "sorting inventory")
			return true
		}
	}

	// Stone-type blocks are thrown as soon as a stack fills up, so the inventory never fills with them.
	if !m.ignoringInventory() && !threatened && canMove && s.cooldown == 0 && s.dropWait == 0 {
		if slot, ok := minerFullStoneSlot(w); ok {
			s.dropping, s.dropSlot, s.dropPhase = true, slot, 0
			m.sv.recoveryReason = "drop-junk"
			m.pauseFor(ctx, w, "sorting inventory")
			return true
		}
	}

	resumeAt := float32(min(20, m.minHealth.Value+4))
	healing := critical || (m.state == minerStatePaused && m.pauseReason == "vitals" && health < resumeAt)
	if !healing || threatened || m.state == minerStateReturn {
		s.healWait, s.lastHealth = 0, health
		return false
	}
	if health > s.lastHealth {
		s.healWait = 0
	}
	s.lastHealth = health
	s.healWait++
	if s.healWait > minerHealWaitTicks {
		return m.giveUp(ctx, w, fmt.Sprintf("health is not recovering (%.0f)", health))
	}
	m.pauseFor(ctx, w, "vitals")
	return true
}

func (m *DiamondMiner) startEat(ctx Ctx, w *World, slot int, f minerFoodInfo) {
	s := &m.sup
	s.eating, s.eatSlot, s.eatItem = true, slot, w.Inventory[slot]
	s.eatTicks, s.eatStarted, s.eatWait = f.ticks+1, false, 0
	w.Self.setSlotBorrow(slotBorrowMiner, true)
	m.pauseFor(ctx, w, "eating")
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
	}
}

// stillForItemUse reports whether the server-side player has stopped, so using an item (which slows
// the player on the server) cannot cause a movement correction.
func (m *DiamondMiner) stillForItemUse() bool {
	if m.pup == nil || !m.pup.engaged {
		return true
	}
	v := m.pup.body.vel
	return m.pup.body.onGround && math.Hypot(float64(v[0]), float64(v[2])) < 0.003
}

// supplyInput performs the eat and drop actions on the paused miner's PlayerAuthInput.
func (m *DiamondMiner) supplyInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	s := &m.sup
	switch {
	case s.eating:
		if w.Self.HeldSlot != s.eatSlot && s.eatStarted {
			// The player switched slots mid-eat: respect it and retry later.
			s.reset(w)
			s.cooldown = 40
			return
		}
		if !s.eatStarted {
			if w.Self.HeldSlot != s.eatSlot || !m.stillForItemUse() || !p.InputData.Present() ||
				p.InputData.Len() <= packet.InputFlagStartUsingItem {
				return
			}
			if _, busy := p.ItemInteractionData.Value(); busy {
				return
			}
			p.InputData.Set(packet.InputFlagPerformItemInteraction)
			p.InputData.Set(packet.InputFlagStartUsingItem)
			p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
				ActionType:       protocol.UseItemActionClickAir,
				TriggerType:      protocol.TriggerTypePlayerInput,
				HotBarSlot:       int32(s.eatSlot),
				Hand:             protocol.HandSlotMainHand,
				HeldItem:         s.eatItem,
				Position:         w.Self.Pos,
				ClientPrediction: protocol.ClientPredictionSuccess,
			})
			s.eatStarted = true
			return
		}
		s.eatTicks--
		if s.eatTicks > 0 {
			return
		}
		if ctx != nil {
			_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &protocol.ReleaseItemTransactionData{
				ActionType:   protocol.ReleaseItemActionConsume,
				HotBarSlot:   int32(s.eatSlot),
				HeldItem:     s.eatItem,
				HeadPosition: w.Self.Pos,
				Hand:         protocol.HandSlotMainHand,
			}})
		}
		s.reset(w)
		s.cooldown = 10
	case s.dropping:
		// Tick 1 turns the player to face back down the tunnel (packet mode), tick 2 throws the stack
		// that way so the miner does not walk over it again.
		if s.dropPhase == 0 {
			if m.stillForItemUse() {
				s.dropPhase = 1
			}
			return
		}
		m.dropJunk(ctx, w, s.dropSlot)
		s.dropping = false
		s.cooldown = 10
		s.dropWait = minerDropIntervalTicks
	}
}

// supplyLook is where the puppet faces while dropping junk: back along the tunnel, about 10° up, so the
// stack flies ~3 blocks, out of pickup range (thrown down at the floor it landed ~1 block away and was
// picked up again 2 s later, live 2026-11-26). The 2-high tunnel leaves room for the arc.
func (m *DiamondMiner) supplyLook() (mgl32.Vec3, bool) {
	if !m.sup.dropping || m.pup == nil || !m.pup.engaged {
		return mgl32.Vec3{}, false
	}
	yaw := float64(m.pup.yaw) * math.Pi / 180
	f := m.pup.body.feet
	return mgl32.Vec3{f[0] + float32(math.Sin(yaw))*4, f[1] + EyeHeight + 0.7, f[2] - float32(math.Cos(yaw))*4}, true
}

// sendStackRequest sends one inventory move through the shared server-side inventory screen, applies it
// locally and to the client, and remembers how to undo it.
func (m *DiamondMiner) sendStackRequest(ctx Ctx, w *World, act protocol.StackRequestAction, next map[int]protocol.ItemInstance) bool {
	if ctx == nil {
		return false
	}
	s := &m.sup
	if s.pending == nil {
		s.pending = map[int32][]minerSlotUndo{}
	}
	id := w.Inv.NextRequestID()
	var undo []minerSlotUndo
	for slot, it := range next {
		undo = append(undo, minerSlotUndo{slot, w.Inventory[slot]})
		w.Inventory[slot] = it
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: it})
	}
	s.pending[id] = undo
	req := protocol.ItemStackRequest{RequestID: id, Actions: []protocol.StackRequestAction{act}}
	done := func(r protocol.ItemStackResponse) {
		if r.Status != protocol.ItemStackResponseStatusOK {
			m.stackFailed(ctx, w, id, fmt.Sprintf("status %d", r.Status))
			return
		}
		if _, mine := s.pending[id]; mine {
			delete(s.pending, id)
			s.fails = 0
			w.applyStackSlots(ctx, r) // success fixes up the stack IDs
		}
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, func() { m.stackFailed(ctx, w, id, "inventory did not open") }, done); err != nil {
		m.stackFailed(ctx, w, id, "send failed")
		return false
	}
	slog.Debug("miner stack request", "id", id, "action", fmt.Sprintf("%T %+v", act, act))
	return true
}

// stackFailed undoes a rejected (or never sent) move and backs off before trying again.
func (m *DiamondMiner) stackFailed(ctx Ctx, w *World, id int32, why string) {
	s := &m.sup
	undo, ok := s.pending[id]
	if !ok {
		return
	}
	for _, u := range undo {
		w.Inventory[u.slot] = u.item
		if ctx != nil {
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(u.slot), NewItem: u.item})
		}
	}
	m.noteStackFail(ctx, id, why)
}

func (m *DiamondMiner) noteStackFail(ctx Ctx, id int32, why string) {
	s := &m.sup
	if _, ok := s.pending[id]; !ok {
		return
	}
	delete(s.pending, id)
	slog.Debug("miner stack request failed", "id", id, "why", why)
	s.fails++
	s.cooldown = minerInvRetryTicks
	if s.fails >= minerInvMaxFails && !s.saidFail && ctx != nil {
		s.saidFail = true
		_ = ctx.Say("Diamond Miner: the server keeps rejecting inventory moves; move picks/food to the hotbar yourself")
	}
}

// stageToHotbar moves an inventory item (slot 9-35) into the hotbar.
func (m *DiamondMiner) stageToHotbar(ctx Ctx, w *World, src int) bool {
	s := &m.sup
	_, _, err := w.moveToHotbarWith(ctx, src, "Diamond Miner", hotbarMoveOpts{
		pickDest: minerHotbarDest,
		quiet:    true,
		onSend: func(id int32) {
			if s.pending == nil {
				s.pending = map[int32][]minerSlotUndo{}
			}
			s.pending[id] = nil
		},
		active: func(id int32) bool {
			_, mine := s.pending[id]
			return mine
		},
		onOK: func(id int32, _ protocol.ItemStackResponse) {
			delete(s.pending, id)
			s.fails = 0
		},
		onFail: func(id int32, why string) {
			m.noteStackFail(ctx, id, why)
		},
	})
	return err == nil
}

func (m *DiamondMiner) consolidateStack(ctx Ctx, w *World, src, dst int, moveCount uint16) bool {
	if src < 0 || src >= len(w.Inventory) || dst < 0 || dst >= len(w.Inventory) || moveCount == 0 {
		return false
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	if from.Stack.Count < moveCount {
		return false
	}
	place := &protocol.PlaceStackRequestAction{}
	place.Count = byte(moveCount)
	place.Source, place.Destination = minerSlotInfo(src, from), minerSlotInfo(dst, to)
	nextFrom := from
	nextFrom.Stack.Count -= moveCount
	if nextFrom.Stack.Count == 0 {
		nextFrom = protocol.ItemInstance{}
	}
	nextTo := to
	nextTo.Stack.Count += moveCount
	return m.sendStackRequest(ctx, w, place, map[int]protocol.ItemInstance{src: nextFrom, dst: nextTo})
}

func (m *DiamondMiner) dropJunk(ctx Ctx, w *World, slot int) {
	if slot < 0 || slot >= len(w.Inventory) || w.Inventory[slot].Stack.Count == 0 {
		return
	}
	it := w.Inventory[slot]
	act := &protocol.DropStackRequestAction{Count: byte(it.Stack.Count), Source: minerSlotInfo(slot, it)}
	m.sendStackRequest(ctx, w, act, map[int]protocol.ItemInstance{slot: {}})
}

// stagePick moves the best ore-capable pick from the main inventory into the hotbar. It reports whether
// the miner should wait (a move is in flight).
func (m *DiamondMiner) stagePick(ctx Ctx, w *World) bool {
	if m.sup.invBusy() {
		return true
	}
	if m.sup.fails >= minerInvMaxFails {
		return false
	}
	if m.sup.cooldown > 0 {
		return true // retry after a rejection, don't give up yet
	}
	slot, ok := minerPickIn(w, 9, 36, !m.area.active, m.fortuneOnOre.Value, m.pickMinDurability())
	if !ok {
		return false
	}
	return m.stageToHotbar(ctx, w, slot)
}

const minerNoOrePick = "no iron-or-better pickaxe with durability left (diamond ore drops nothing otherwise)"

// lowSupplies is the food or armour that ends a run, or "".
func (m *DiamondMiner) lowSupplies(w *World) string {
	if m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := minerFoodCount(w); n <= m.foodReserve.Value {
			return fmt.Sprintf("low food: %d left, and Keep food is %d", n, m.foodReserve.Value)
		}
	}
	if name, rem, low := minerLowArmour(w, m.pickMinDurability()); low {
		return fmt.Sprintf("low armour durability (%s: %d left)", strings.TrimPrefix(name, "minecraft:"), rem)
	}
	return ""
}

// cannotStart is what would end a run at its first tick, or "". Said before the start, it does not look like a
// run that broke off, and Quit On Stop does not disconnect the player for it.
func (m *DiamondMiner) cannotStart(w *World, area bool) string {
	if w == nil {
		return ""
	}
	if w.Self.Dead {
		return "you are dead"
	}
	if low := m.lowSupplies(w); low != "" {
		return low
	}
	pick := func(forOre bool) bool {
		_, hotbar := minerPickForWith(w, forOre, false, false, m.pickMinDurability())
		_, stowed := minerPickIn(w, 9, 36, forOre, false, m.pickMinDurability())
		return hotbar || stowed
	}
	switch {
	case !pick(false):
		return "no usable pickaxe"
	case !area && !pick(true):
		return minerNoOrePick
	}
	return ""
}
