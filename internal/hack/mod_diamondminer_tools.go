package hack

// minerPickFor chooses a hotbar pickaxe (slots 0-8) with at least minDurability uses left.
//
// For ore (forOre): only picks that can harvest diamond ore (iron or better). With preferFortune the
// highest Fortune wins (Fortune III ~2.2x diamonds per ore beats any speed gain), then tier, then
// Efficiency; Silk Touch (drops the ore block) only when nothing else can harvest.
// For stone: the fastest pick by real break time on deepslate, preferring a pick without Fortune on a
// tie so the Fortune pick's durability is saved for ore.
func minerPickFor(w *World, forOre, preferFortune bool, minDurability int) (int, bool) {
	return minerPickInWith(w, 0, 9, forOre, preferFortune, false, minDurability)
}

func minerPickForWith(w *World, forOre, preferFortune, preferSilk bool, minDurability int) (int, bool) {
	return minerPickInWith(w, 0, 9, forOre, preferFortune, preferSilk, minDurability)
}

// minerPickIn is minerPickFor over inventory slots [lo, hi).
func minerPickIn(w *World, lo, hi int, forOre, preferFortune bool, minDurability int) (int, bool) {
	return minerPickInWith(w, lo, hi, forOre, preferFortune, false, minDurability)
}

func minerPickInWith(w *World, lo, hi int, forOre, preferFortune, preferSilk bool, minDurability int) (int, bool) {
	if w == nil {
		return -1, false
	}
	type score [5]int
	better := func(a, b score) bool {
		for i := range a {
			if a[i] != b[i] {
				return a[i] > b[i]
			}
		}
		return false
	}
	best, bestScore := -1, score{}
	for i := lo; i < min(hi, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		tier := toolRank(w.ItemName(it), "pickaxe")
		if tier <= 0 {
			continue
		}
		if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < minDurability {
			continue
		}
		ench := itemEnchants(it)
		held := 0
		if i == w.Self.HeldSlot {
			held = 1
		}
		var sc score
		if forOre {
			if tier < minPickaxeTier("diamond_ore") {
				continue
			}
			if preferSilk {
				silk := 0
				if ench[enchantSilkTouch] > 0 {
					silk = 1
				}
				sc = score{silk, tier, int(ench[enchantEfficiency]), -int(ench[enchantFortune]), held}
			} else {
				notSilk := 1
				if ench[enchantSilkTouch] > 0 {
					notSilk = 0
				}
				fortune := 0
				if preferFortune {
					fortune = int(ench[enchantFortune])
				}
				sc = score{notSilk, fortune, tier, int(ench[enchantEfficiency]), held}
			}
		} else {
			ticks, ok := breakTicksFor(w, "minecraft:deepslate", it)
			if !ok {
				ticks = 1000
			}
			sc = score{-ticks, -int(ench[enchantFortune]), -int(ench[enchantSilkTouch]), tier, held}
		}
		if best < 0 || better(sc, bestScore) {
			best, bestScore = i, sc
		}
	}
	return best, best >= 0
}
