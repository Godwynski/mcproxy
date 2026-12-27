package organize

import (
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/helix-bedrock/helix-data/data"
)

func it(name string, count int) Item {
	size := 64
	switch {
	case strings.HasSuffix(name, "_sword") || strings.HasSuffix(name, "shulker_box") || name == "enchanted_book":
		size = 1
	case name == "ender_pearl" || name == "egg":
		size = 16
	}
	return Item{Key: name, Name: "minecraft:" + name, Count: count, Max: size}
}

func chest(id string, x int, n int, items ...Item) Container {
	slots := make([]Item, n)
	copy(slots, items)
	return Container{ID: id, Kind: "chest", Pos: [3]int32{int32(x), 0, 0}, Slots: slots}
}

func ruled(c Container, mode string, want ...string) Container {
	c.Rule = Rule{Mode: mode, Want: want}
	return c
}

func totals(lists ...[]Item) map[string]int {
	n := map[string]int{}
	for _, l := range lists {
		for _, s := range l {
			if s.Count > 0 {
				n[s.Key] += s.Count
			}
		}
	}
	return n
}

func roomTotals(cs []Container, inv []Item) map[string]int {
	lists := [][]Item{inv}
	for _, c := range cs {
		lists = append(lists, c.Slots)
	}
	return totals(lists...)
}

// run plays the haul to the end against the room, the way an executor would.
func run(t *testing.T, cs []Container, plan Plan, inv []Item, free []int) []string {
	t.Helper()
	before := roomTotals(cs, inv)
	var notes []string
	at := [3]int32{}
	for trip := 0; ; trip++ {
		h := NextHaul(cs, plan, inv, free, at)
		if h.Note != "" {
			notes = append(notes, h.Note)
		}
		if h.Done {
			return notes
		}
		if trip > 3000 {
			t.Fatal("never done")
		}
		id := h.From + ""
		if id == "" {
			id = h.To
		}
		if h.From != "" && h.To != "" && h.From != h.To {
			t.Fatalf("two containers in one visit: %q %q", h.From, h.To)
		}
		n := slices.IndexFunc(cs, func(c Container) bool { return c.ID == id })
		if n < 0 || (len(h.Take) == 0) != (h.From == "") || (len(h.Put) == 0) != (h.To == "") {
			t.Fatalf("bad haul %+v", h)
		}
		if cs[n].Rule.Mode == "ignore" {
			t.Fatalf("visited an ignored chest %q", id)
		}
		at = cs[n].Pos
		boxes := map[string][]Item{"inv": inv, "box": cs[n].Slots}
		for _, m := range append(slices.Clone(h.Put), h.Take...) {
			for _, ref := range []Ref{m.From, m.To} {
				if ref.Container == "inv" && !slices.Contains(free, ref.Slot) {
					t.Fatalf("used a slot that is not free: %d", ref.Slot)
				}
			}
			if err := step(boxes, m); err != nil {
				t.Fatalf("trip %d, %+v: %v", trip, m, err)
			}
		}
		if after := roomTotals(cs, inv); !maps.Equal(before, after) {
			t.Fatalf("counts changed: %v then %v", before, after)
		}
	}
}

func checkSorted(t *testing.T, cs []Container, plan Plan, inv []Item, o Options) {
	t.Helper()
	for _, c := range cs {
		if target, ok := plan.target[c.ID]; ok && !maps.Equal(countByKey(c.Slots), target) {
			t.Errorf("%s holds %v, planned %v", c.ID, countByKey(c.Slots), target)
		}
	}
	if len(totals(inv)) > 0 {
		t.Errorf("still carrying %v", totals(inv))
	}
	if again := PlanStorage(cs, o); again.Moves != 0 || again.Misplaced != 0 {
		t.Errorf("a sorted room plans %d more moves (%d misplaced)", again.Moves, again.Misplaced)
	}
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func TestCategories(t *testing.T) {
	for name, want := range map[string]string{
		"minecraft:cobblestone": "building", "stone_brick_stairs": "building", "mossy_cobblestone": "building", "mud_brick_slab": "building",
		"waxed_cut_copper": "building", "obsidian": "building", "oak_log": "wood", "stripped_warped_stem": "wood", "bamboo_door": "wood",
		"chest": "wood", "stick": "wood", "glass_pane": "colour", "red_wool": "colour", "blue_concrete_powder": "colour", "lime_dye": "colour",
		"dirt": "natural", "sand": "natural", "oak_leaves": "natural", "poppy": "natural", "iron_ingot": "ores", "deepslate_diamond_ore": "ores",
		"raw_gold_block": "ores", "redstone": "redstone", "redstone_torch": "redstone", "powered_rail": "redstone", "piston": "redstone",
		"iron_pickaxe": "tools", "water_bucket": "tools", "oak_boat": "tools", "diamond_sword": "combat", "netherite_boots": "combat",
		"arrow": "combat", "bread": "food", "cooked_beef": "food", "golden_carrot": "food", "wheat_seeds": "farming", "bone_meal": "farming",
		"oak_sapling": "farming", "rotten_flesh": "drops", "gunpowder": "drops", "potion": "brewing", "blaze_powder": "brewing",
		"enchanted_book": "books", "bookshelf": "books", "torch": "decoration", "lantern": "decoration", "netherrack": "nether",
		"soul_sand": "nether", "end_stone": "end", "purpur_stairs": "end", "music_disc_cat": "music", "zombie_spawn_egg": "other",
		"red_shulker_box": "other", "something_new": "other",
	} {
		if got := CategoryOf(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	items, err := data.Items()
	if err != nil {
		t.Fatal(err)
	}
	other := 0
	for _, i := range items {
		id := CategoryOf(i.Name)
		if categoryIndex(id) < 0 {
			t.Errorf("%s is in unknown group %q", i.Name, id)
		}
		if id == "other" && !strings.HasSuffix(i.Name, "_spawn_egg") && !strings.HasSuffix(i.Name, "_shulker_box") {
			other++
		}
	}
	if other > 45 {
		t.Errorf("%d vanilla items are in no group", other)
	}
}

func TestSort(t *testing.T) {
	locked := it("dirt", 5)
	locked.Fixed = true
	slots := []Item{{}, it("oak_log", 10), locked, it("cobblestone", 60), it("oak_log", 60), it("diamond_sword", 1), it("cobblestone", 40), {}}
	moves := Sort(slots, ByCategory)
	got, err := Apply(slots, moves)
	if err != nil {
		t.Fatal(err)
	}
	want := []Item{it("cobblestone", 64), it("cobblestone", 36), locked, it("oak_log", 64), it("oak_log", 6), it("diamond_sword", 1), {}, {}}
	if !slices.EqualFunc(got, want, equal) {
		t.Fatalf("got %v", got)
	}
	if len(Sort(got, ByCategory)) != 0 {
		t.Error("sorting a sorted chest moved something")
	}
	for _, c := range []struct {
		by    SortBy
		first string
	}{{ByName, "cobblestone"}, {ByCount, "cobblestone"}} {
		got, err := Apply(slots, Sort(slots, c.by))
		if err != nil || got[0].Key != c.first || !maps.Equal(totals(got), totals(slots)) {
			t.Errorf("%s: %v %v", c.by, got, err)
		}
	}
	// Two stacks in each other's place take one swap.
	if m := Sort([]Item{it("oak_log", 64), it("cobblestone", 64)}, ByName); len(m) != 1 || !m[0].Swap {
		t.Errorf("moves %v", m)
	}
}

func TestSortRandom(t *testing.T) {
	names := []string{"cobblestone", "dirt", "oak_log", "diamond_sword", "ender_pearl", "torch"}
	for seed := range 300 {
		r := rand.New(rand.NewPCG(uint64(seed), 1))
		slots := make([]Item, 1+r.IntN(54))
		for i := range slots {
			if r.IntN(3) > 0 {
				s := it(names[r.IntN(len(names))], 1)
				s.Count = 1 + r.IntN(s.Max)
				s.Fixed = r.IntN(10) == 0
				slots[i] = s
			}
		}
		by := []SortBy{ByCategory, ByName, ByCount}[seed%3]
		got, err := Apply(slots, Sort(slots, by))
		if err != nil {
			t.Fatal(seed, err)
		}
		if !maps.Equal(totals(got), totals(slots)) {
			t.Fatal(seed, "counts changed")
		}
		if again := Sort(got, by); len(again) != 0 {
			t.Fatal(seed, "not settled", again)
		}
		for i := range slots {
			if slots[i].Fixed && !equal(slots[i], got[i]) {
				t.Fatal(seed, "moved a fixed slot")
			}
		}
	}
}

func TestApplyRefuses(t *testing.T) {
	locked := it("dirt", 5)
	locked.Fixed = true
	slots := []Item{it("oak_log", 60), it("dirt", 1), locked, {}}
	for name, m := range map[string]Move{
		"too many":      {From: Ref{Slot: 0}, To: Ref{Slot: 3}, Count: 61},
		"other item":    {From: Ref{Slot: 0}, To: Ref{Slot: 1}, Count: 1},
		"fixed":         {From: Ref{Slot: 2}, To: Ref{Slot: 3}, Count: 1},
		"nothing":       {From: Ref{Slot: 3}, To: Ref{Slot: 0}, Count: 1},
		"outside":       {From: Ref{Slot: 0}, To: Ref{Slot: 9}, Count: 1},
		"same slot":     {From: Ref{Slot: 0}, To: Ref{Slot: 0}, Count: 1},
		"empty swap":    {From: Ref{Slot: 0}, To: Ref{Slot: 3}, Swap: true},
		"wrong chest":   {From: Ref{"box", 0}, To: Ref{Slot: 3}, Count: 1},
		"nothing moved": {From: Ref{Slot: 0}, To: Ref{Slot: 3}},
	} {
		if _, err := Apply(slots, []Move{m}); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

func carry(t *testing.T, inv, into []Item, moves []Move) ([]Item, []Item) {
	t.Helper()
	boxes := map[string][]Item{"inv": slices.Clone(inv), "box": slices.Clone(into)}
	for _, m := range moves {
		if err := step(boxes, m); err != nil {
			t.Fatal(m, err)
		}
	}
	if !maps.Equal(totals(inv, into), totals(boxes["inv"], boxes["box"])) {
		t.Fatal("counts changed")
	}
	return boxes["inv"], boxes["box"]
}

func TestDeposit(t *testing.T) {
	inv := []Item{it("torch", 64), it("cobblestone", 30), it("torch", 64), it("iron_ingot", 5), it("diamond_sword", 1)}
	box := []Item{it("torch", 60), it("cobblestone", 1), {}, {}}
	keep := Keep{Slots: map[int]bool{4: true}, Items: map[string]int{"torch": 64}}

	got, into := carry(t, inv, box, Matching(inv, box, keep))
	if totals(got)["torch"] != 64 || totals(got)["cobblestone"] != 0 || totals(got)["iron_ingot"] != 5 || totals(into)["torch"] != 124 {
		t.Errorf("matching: %v %v", got, into)
	}
	got, _ = carry(t, inv, box, Deposit(inv, box, Rule{Mode: "only", Want: []string{"@ores"}}, keep))
	if totals(got)["iron_ingot"] != 0 || totals(got)["cobblestone"] != 30 {
		t.Errorf("only: %v", got)
	}
	got, into = carry(t, inv, box, Deposit(inv, box, Rule{Mode: "overflow"}, keep))
	// Only two empty slots and a few part stacks: what does not fit stays with the player.
	if totals(got)["diamond_sword"] != 1 || totals(into)["torch"] <= 60 {
		t.Errorf("overflow: %v %v", got, into)
	}
	for _, mode := range []string{"take", "ignore"} {
		if m := Deposit(inv, box, Rule{Mode: mode}, keep); m != nil {
			t.Errorf("%s got %v", mode, m)
		}
	}
	if m := Matching(inv, []Item{it("torch", 64)}, Keep{}); m != nil {
		t.Errorf("a full chest got %v", m)
	}
}

func TestRestock(t *testing.T) {
	inv := []Item{it("torch", 10), {}, {}}
	box := []Item{it("torch", 64), it("torch", 20), it("bread", 3)}
	got, _ := carry(t, inv, box, Restock(inv, box, map[string]int{"torch": 64, "minecraft:bread": 16, "arrow": 5}))
	if totals(got)["torch"] != 64 || totals(got)["bread"] != 3 {
		t.Errorf("got %v", got)
	}
	if m := Restock(got, box, map[string]int{"torch": 64}); m != nil {
		t.Errorf("already stocked: %v", m)
	}
}

func TestPlanStorage(t *testing.T) {
	cs := []Container{
		chest("a", 0, 27, it("oak_log", 20), it("cobblestone", 64), it("bread", 4)),
		chest("b", 1, 27, it("cobblestone", 10), it("oak_log", 64), it("iron_ingot", 3)),
		chest("c", 2, 27),
		chest("d", 3, 27),
		ruled(chest("food", 4, 27, it("dirt", 2)), "only", "@food"),
		ruled(chest("in", 5, 27, it("bread", 9), it("oak_log", 1)), "take"),
		ruled(chest("no", 6, 27, it("cobblestone", 50)), "ignore"),
		{ID: "ender", Kind: "ender", Pos: [3]int32{7, 0, 0}, Slots: make([]Item, 27)},
	}
	plan := PlanStorage(cs, Options{})
	for _, id := range []string{"no", "ender"} {
		if _, ok := plan.target[id]; ok {
			t.Errorf("%s was planned for", id)
		}
	}
	inv := make([]Item, 36)
	free := []int{9, 10}
	if notes := run(t, cs, plan, inv, free); len(notes) > 0 {
		t.Error(notes)
	}
	checkSorted(t, cs, plan, inv, Options{})
	if totals(cs[4].Slots)["bread"] != 13 || len(totals(cs[5].Slots)) != 0 || totals(cs[6].Slots)["cobblestone"] != 50 {
		t.Error("rules not followed", cs[4].Slots, cs[5].Slots)
	}
}

func TestKeepLayout(t *testing.T) {
	cs := []Container{chest("a", 0, 27, it("oak_log", 64)), chest("b", 9, 27, it("cobblestone", 64))}
	if p := PlanStorage(cs, Options{KeepLayout: true}); p.Moves != 0 {
		t.Errorf("already fine, plans %d moves", p.Moves)
	}
	cs = []Container{chest("a", 0, 27, it("oak_log", 64), it("cobblestone", 1)), chest("b", 9, 27, it("cobblestone", 64), it("oak_log", 1))}
	if p := PlanStorage(cs, Options{KeepLayout: true}); p.Moves != 2 {
		t.Errorf("plans %d moves: %v", p.Moves, p.Rules)
	}
}

// stock is a random room of n chests that hold what belongs to a storage of many groups.
func stock(r *rand.Rand, n int) []Container {
	names := []string{"cobblestone", "stone", "dirt", "sand", "oak_log", "oak_planks", "iron_ingot", "diamond", "redstone", "torch", "bread", "wheat", "bone", "glass"}
	var cs []Container
	for i := range n {
		c := chest("c"+strconv.Itoa(i), i*2, 27)
		if i%4 == 3 {
			c = chest("c"+strconv.Itoa(i), i*2, 54)
		}
		for j := range len(c.Slots) / 2 {
			c.Slots[j] = it(names[r.IntN(len(names))], 1+r.IntN(64))
		}
		cs = append(cs, c)
	}
	return cs
}

// Things are added to a sorted room, enough to make another group the largest: only they may move.
func TestKeepLayoutLeavesTheGroupsWhereTheyAre(t *testing.T) {
	for seed := range 60 {
		r := rand.New(rand.NewPCG(uint64(seed), 3))
		cs, o := stock(r, 6+r.IntN(6)), Options{KeepLayout: true}
		run(t, cs, PlanStorage(cs, o), make([]Item, 36), seq(27))
		before := make([]map[string]int, len(cs))
		for i, c := range cs {
			before[i] = totals(c.Slots)
		}
		added, more := 0, []string{"bread", "oak_log", "redstone"}[seed%3]
		for i := range cs { // into whatever chest has a free slot
			for range 3 {
				if j := slices.IndexFunc(cs[i].Slots, func(s Item) bool { return s.Count == 0 }); j >= 0 && added < 14 {
					cs[i].Slots[j] = it(more, 64)
					added++
				}
			}
		}
		plan := PlanStorage(cs, o)
		if plan.Moves > 3*added {
			t.Errorf("seed %d: %d stacks were added, and %d moves are planned", seed, added, plan.Moves)
		}
		inv := make([]Item, 36)
		run(t, cs, plan, inv, seq(27))
		checkSorted(t, cs, plan, inv, o)
		for i, c := range cs {
			now := totals(c.Slots)
			for k, n := range before[i] {
				if k != more && now[k] < n {
					t.Errorf("seed %d: %s lost %d %s", seed, c.ID, n-now[k], k)
				}
			}
		}
		if t.Failed() {
			t.Fatal("seed", seed)
		}
	}
}

func TestNotesCountBoxesInWords(t *testing.T) {
	bulk := make([]Item, 54)
	for i := range bulk {
		bulk[i] = it("cobblestone", 64)
	}
	for need, want := range map[int]string{27: "can be packed into 1 shulker box.", 54: "can be packed into 2 shulker boxes."} {
		plan := PlanStorage([]Container{chest("a", 0, 54, bulk[:need]...), chest("b", 3, 27, box(map[string]int{}), box(map[string]int{}))}, Options{Shulkers: true})
		if text := strings.Join(plan.Notes, " "); !strings.Contains(text, want) {
			t.Errorf("%d stacks: %q", need, text)
		}
	}
}

// where maps each group to the containers that hold some of it.
func where(cs []Container) map[string][]string {
	out := map[string][]string{}
	for _, c := range cs {
		for _, s := range c.Slots {
			if g := CategoryOf(s.Name); s.Count > 0 && !slices.Contains(out[g], c.ID) {
				out[g] = append(out[g], c.ID)
			}
		}
	}
	return out
}

func sortRoom(t *testing.T, cs []Container) Plan {
	t.Helper()
	plan := PlanStorage(cs, Options{})
	inv := make([]Item, 36)
	if notes := run(t, cs, plan, inv, seq(36)); len(notes) > 0 {
		t.Fatal(notes)
	}
	checkSorted(t, cs, plan, inv, Options{})
	return plan
}

var mixed = []Item{it("stone", 40), it("oak_log", 30), it("bread", 5), it("wheat_seeds", 9), it("iron_ingot", 12),
	it("rotten_flesh", 3), it("iron_pickaxe", 1), it("diamond_sword", 1), it("netherrack", 20), it("end_stone", 8)}

func TestGroupsApartWhenThereIsRoom(t *testing.T) {
	cs := []Container{chest("c0", 0, 27, mixed...)}
	for i := 1; i < 12; i++ {
		cs = append(cs, chest("c"+strconv.Itoa(i), i, 27))
	}
	plan := sortRoom(t, cs)
	at := where(cs)
	used := map[string]string{}
	for g, ids := range at {
		if len(ids) != 1 || used[ids[0]] != "" {
			t.Fatalf("%s is in %v, shared with %q", g, ids, used[ids[0]])
		}
		used[ids[0]] = g
		if want := plan.Rules[ids[0]].Want; !slices.Equal(want, []string{"@" + g}) {
			t.Errorf("%s chest says %v", g, want)
		}
	}
}

func TestRelatedGroupsShare(t *testing.T) {
	// Ten groups, six chests: the four related pairs share.
	cs := []Container{chest("c0", 0, 27, mixed...)}
	for i := 1; i < 6; i++ {
		cs = append(cs, chest("c"+strconv.Itoa(i), i, 27))
	}
	plan := sortRoom(t, cs)
	at := where(cs)
	for _, pair := range related[:4] {
		if !slices.Equal(at[pair[0]], at[pair[1]]) || len(at[pair[0]]) != 1 {
			t.Errorf("%v apart: %v %v", pair, at[pair[0]], at[pair[1]])
		}
		if want := plan.Rules[at[pair[0]][0]].Want; !slices.Contains(want, "@"+pair[0]) || !slices.Contains(want, "@"+pair[1]) || len(want) != 2 {
			t.Errorf("%v chest says %v", pair, want)
		}
	}
	if slices.Equal(at["ores"], at["drops"]) {
		t.Error("unrelated groups joined while related ones could")
	}
}

func TestSpareChestAndOwnChest(t *testing.T) {
	var stacks []Item
	for range 24 {
		stacks = append(stacks, it("oak_log", 64))
	}
	for range 30 {
		stacks = append(stacks, it("cobblestone", 64))
	}
	stacks = append(stacks, it("stone", 5))
	cs := []Container{chest("c0", 0, 27, stacks[:27]...), chest("c1", 1, 27, stacks[27:54]...), chest("c2", 2, 27, stacks[54:]...), chest("c3", 3, 27), chest("c4", 4, 27), chest("c5", 5, 27)}
	plan := sortRoom(t, cs)
	said := map[string]int{}
	for _, c := range cs {
		said[strings.Join(plan.Rules[c.ID].Want, " ")]++
	}
	// Wood is 24 of 27 slots, so it has a second chest. Cobblestone fills one by itself.
	if said["@wood"] != 2 || said["minecraft:cobblestone"] != 1 || said["@building"] != 1 {
		t.Error(said)
	}
}

func TestSwapInFullRoom(t *testing.T) {
	// Both chests full, one inventory slot.
	var a, b []Item
	for i := range 27 {
		x, y := it("cobblestone", 64), it("oak_log", 64)
		if i%2 == 0 {
			x, y = y, x
		}
		a, b = append(a, x), append(b, y)
	}
	cs := []Container{chest("a", 0, 27, a...), chest("b", 1, 27, b...)}
	plan := PlanStorage(cs, Options{})
	inv := make([]Item, 1)
	// No free slot anywhere in the chests: the first carried stack has to trade places.
	if notes := run(t, cs, plan, inv, []int{0}); len(notes) > 0 {
		t.Error(notes)
	}
	checkSorted(t, cs, plan, inv, Options{})
}

func TestNotEnoughRoom(t *testing.T) {
	var junk []Item
	for i := range 27 {
		junk = append(junk, it("item"+strconv.Itoa(i), 64))
	}
	cs := []Container{chest("a", 0, 27, junk...), ruled(chest("in", 1, 27, it("dirt", 64), it("torch", 64)), "take")}
	plan := PlanStorage(cs, Options{})
	if len(plan.Notes) != 1 || plan.Moves != 0 {
		t.Fatal(plan.Notes, plan.Moves)
	}
	inv := make([]Item, 4)
	run(t, cs, plan, inv, seq(4))
	if totals(cs[1].Slots)["dirt"] != 64 || len(totals(inv)) != 0 {
		t.Error("the unload chest should keep what has no place")
	}
}

func TestChangesAfterPlanning(t *testing.T) {
	cs := []Container{chest("a", 0, 27, it("oak_log", 1)), chest("b", 1, 27, it("cobblestone", 1), it("oak_log", 2))}
	plan := PlanStorage(cs, Options{})
	// The player fills the destination completely before the first trip.
	for i := range cs[0].Slots {
		if cs[0].Slots[i].empty() {
			cs[0].Slots[i] = it("dirt", 64)
		}
	}
	cs[0].Slots[0] = it("dirt", 64)
	inv := make([]Item, 2)
	run(t, cs, plan, inv, seq(2))
	if len(totals(inv)) != 0 {
		t.Error("left carrying", totals(inv))
	}
	if h := NextHaul(cs, Plan{}, inv, nil, [3]int32{}); !h.Done || h.Note == "" {
		t.Error("an empty plan must stop", h)
	}
}

func TestRandomRooms(t *testing.T) {
	names := []string{"cobblestone", "stone", "dirt", "sand", "oak_log", "oak_planks", "iron_ingot", "diamond", "redstone", "torch",
		"bread", "diamond_sword", "ender_pearl", "rotten_flesh", "bone", "glass", "wheat", "enchanted_book"}
	noted := 0
	const rooms = 600
	for seed := range rooms {
		r := rand.New(rand.NewPCG(uint64(seed), 7))
		var cs []Container
		fill := r.Float64()
		if seed%3 == 0 {
			fill = 0.95
		}
		for c := range 2 + r.IntN(9) {
			size := []int{27, 27, 54}[r.IntN(3)]
			box := chest("c"+strconv.Itoa(c), c*3, size)
			for i := range box.Slots {
				if r.Float64() < fill {
					s := it(names[r.IntN(2+seed%(len(names)-2))], 1)
					s.Count = 1 + r.IntN(s.Max)
					if r.IntN(2) == 0 {
						s.Count = s.Max
					}
					s.Fixed = r.IntN(40) == 0
					box.Slots[i] = s
				}
			}
			switch r.IntN(12) {
			case 0:
				box = ruled(box, "only", "@building", "torch")
			case 1:
				box = ruled(box, "overflow")
			case 2:
				box = ruled(box, "take")
			case 3:
				box = ruled(box, "ignore")
			}
			cs = append(cs, box)
		}
		o := Options{KeepLayout: seed%2 == 0, Origin: [3]int32{int32(r.IntN(30)), 0, 0}}
		plan := PlanStorage(cs, o)
		inv := make([]Item, 36)
		free := seq(1 + r.IntN(36))
		notes := run(t, cs, plan, inv, free)
		if strings.Contains(strings.Join(notes, " "), "did not finish") {
			t.Fatal(seed, "hit the trip limit", notes)
		}
		if strings.Contains(strings.Join(plan.Notes, " "), "Not enough room") {
			noted++
			continue
		}
		if len(notes) > 0 {
			t.Fatal(seed, "gave up although there was room", notes)
		}
		checkSorted(t, cs, plan, inv, o)
		if t.Failed() {
			t.Fatal("seed", seed)
		}
	}
	// Rooms with room must sort cleanly; only crowded ones may give up.
	t.Logf("%d of %d rooms had notes", noted, rooms)
	if noted > rooms/5 {
		t.Error("too many rooms give up")
	}
}

func box(inside map[string]int) Item {
	b := it("undyed_shulker_box", 1)
	b.Inside = inside
	return b
}

func TestBoxesStayOutOfShulkers(t *testing.T) {
	placed := chest("s", 0, 27)
	placed.Kind = "shulker"
	cs := []Container{placed, ruled(chest("in", 1, 27, box(map[string]int{}), it("dirt", 3)), "take"), chest("z", 2, 27)}
	plan := PlanStorage(cs, Options{})
	inv := make([]Item, 3)
	run(t, cs, plan, inv, seq(3))
	checkSorted(t, cs, plan, inv, Options{})
	if len(totals(cs[0].Slots)) == 0 || totals(cs[0].Slots)["undyed_shulker_box"] != 0 || totals(cs[2].Slots)["undyed_shulker_box"] != 1 {
		t.Error("the box belongs in the chest", cs[0].Slots, cs[2].Slots)
	}
}

func TestPlanBoxes(t *testing.T) {
	var stacks []Item
	for range 40 {
		stacks = append(stacks, it("cobblestone", 64))
	}
	stacks = append(stacks, it("bread", 64), it("diamond_sword", 1))
	cs := []Container{
		chest("a", 0, 54, stacks...),
		chest("boxes", 1, 27, box(map[string]int{}), box(map[string]int{"minecraft:cobblestone": 64}), box(map[string]int{}),
			box(map[string]int{"minecraft:dirt": 64}), box(nil)),
	}
	jobs := PlanBoxes(cs, []Item{it("cobblestone", 32)})
	if len(jobs) != 1 || jobs[0].Item != "minecraft:cobblestone" || jobs[0].Need != 2 {
		t.Fatalf("jobs %+v", jobs)
	}
	// The part-filled box first; what is left after it is not enough for more than one more.
	p := jobs[0].Boxes
	if p[0].Box != (Ref{"boxes", 1}) || p[0].Count != 26*64 || p[1].Box != (Ref{"boxes", 0}) || p[1].Count != 40*64+32-26*64 || p[0].Store != "boxes" {
		t.Errorf("boxes %+v", p)
	}
	used := map[Ref]int{}
	for _, b := range p {
		sum := 0
		for _, s := range b.Sources {
			used[s.Ref] += s.Count
			sum += s.Count
		}
		if sum != b.Count {
			t.Error("sources do not add up", sum, b.Count)
		}
	}
	for ref, n := range used {
		if ref.Container == "a" && n > cs[0].Slots[ref.Slot].Count || ref.Container == "inv" && n > 32 {
			t.Error("slot promised twice", ref, n)
		}
	}
	if j := PlanBoxes([]Container{chest("a", 0, 27, it("cobblestone", 64), box(map[string]int{}))}, nil); j != nil {
		t.Errorf("one stack is not worth a box: %v", j)
	}
	if j := PlanBoxes([]Container{ruled(chest("a", 0, 54, stacks...), "only", "@building"), cs[1]}, nil); j != nil {
		t.Errorf("packed from the player's own chest: %v", j)
	}
	if notes := PlanStorage(cs, Options{Shulkers: true}).Notes; !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "shulker") }) {
		t.Error("no shulker note", notes)
	}
}

func TestUnpackPlan(t *testing.T) {
	mixed := box(map[string]int{"minecraft:cobblestone": 130, "minecraft:diamond_sword": 2})
	jobs := UnpackPlan([]Container{chest("a", 0, 27, box(map[string]int{"minecraft:dirt": 5}), mixed, box(nil))}, []Item{mixed})
	if len(jobs) != 2 || jobs[0].Box != (Ref{"a", 1}) || jobs[0].Slots != 5 || jobs[0].Store != "a" || jobs[1].Box != (Ref{"inv", 0}) {
		t.Errorf("jobs %+v", jobs)
	}
}
