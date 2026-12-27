package hack

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type stacks = map[int]protocol.ItemInstance

func (s *orgSim) names(from, to int) (out []string) {
	for _, it := range s.inv[from:to] {
		out = append(out, strings.TrimPrefix(s.w.ItemName(it), "minecraft:"))
	}
	return out
}

func TestOrganizerSortsTheInventory(t *testing.T) {
	s := newOrgSim(t)
	s.command(OrganizerCommand{Action: "lock_slots", Slots: []int{20}})
	s.give(stacks{0: item(orgSword, 1), 3: item(orgStone, 5), 12: item(orgStone, 40), 20: item(orgStone, 7), 25: item(orgLog, 10), 30: item(orgStone, 30), 35: item(orgLog, 60)})
	before := s.total()
	s.do("sort_inventory")
	s.finish(400)
	s.sameTotal(before)
	if s.names(0, 1)[0] != "diamond_sword" || s.inv[3].Stack.Count != 5 || s.inv[20].Stack.Count != 7 {
		t.Fatalf("the hotbar or a locked slot changed: %v", s.names(0, 36))
	}
	used := 0
	for _, it := range s.inv[9:] {
		if it.Stack.Count > 0 {
			used++
		}
	}
	if used != 5 || s.inv[13].Stack.Count != 0 || s.refusals != 0 { // 70 stone, 70 logs, the locked slot
		t.Fatalf("%d slots used, slot 13 %v, %d refusals", used, s.inv[13], s.refusals)
	}
	if !s.said("Done") {
		t.Fatalf("said %q", s.ctx.said)
	}
	moves := s.requests
	s.do("sort_inventory")
	s.finish(100)
	if s.requests != moves || !s.said("in order") {
		t.Fatalf("a sorted inventory took %d more moves, said %q", s.requests-moves, s.ctx.said)
	}
	s.o.hotbar.Value = true
	s.do("sort_inventory")
	s.finish(400)
	if s.inv[3].Stack.Count == 5 {
		t.Fatal("the hotbar was left alone although the option is on")
	}
	s.sameTotal(before)
}

func TestOrganizerRestoresTheHotbar(t *testing.T) {
	s := newOrgSim(t)
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "restore_hotbar"}); err == nil {
		t.Fatal("restored a hotbar that was never saved")
	}
	sharp := item(orgSword, 1)
	sharp.Stack.NBTData = map[string]any{"ench": []any{map[string]any{"id": int16(9), "lvl": int16(5)}}}
	s.give(stacks{0: sharp, 1: item(orgStone, 64), 2: item(orgLog, 3)})
	s.run(2, nil)
	s.do("save_hotbar")
	s.inv[0], s.inv[1], s.inv[2], s.inv[8], s.inv[30], s.inv[31] = s.stack(item(orgBrick, 9)), protocol.ItemInstance{}, s.inv[1], s.stack(item(orgIron, 1)), s.inv[0], s.stack(item(orgSword, 1))
	s.inv[14] = s.stack(item(orgLog, 20))
	s.syncInventory()
	s.run(2, nil)
	before := s.total()
	s.do("restore_hotbar")
	s.finish(200)
	s.sameTotal(before)
	if got := s.names(0, 9); !slices.Equal(got, []string{"diamond_sword", "cobblestone", "oak_log", "", "", "", "", "", "iron_ingot"}) || len(s.inv[0].Stack.NBTData) == 0 {
		t.Fatalf("hotbar is %v, sword %v", got, s.inv[0].Stack.NBTData)
	}
}

func TestOrganizerWorksOnTheOpenChest(t *testing.T) {
	at := orgPos(2, 0)
	for _, kind := range []string{"chest", "barrel", "blue_shulker_box"} {
		s := newOrgSim(t)
		s.put(at, kind, item(orgStone, 60), protocol.ItemInstance{}, item(orgLog, 4), item(orgStone, 30))
		s.give(stacks{0: item(orgStone, 9), 10: item(orgStone, 64), 11: item(orgIron, 5), 12: s.boxItem(item(orgBrick, 3)), 13: item(orgLog, 1)})
		if err := s.m.OrganizerControl(OrganizerCommand{Action: "put_all"}); err == nil {
			t.Fatal("put things into a chest that is not open")
		}
		s.playerOpens(at)
		before := s.total()

		s.do("put_matching")
		s.finish(200)
		if got := s.in(at); got["minecraft:cobblestone"] != 154 || got["minecraft:oak_log"] != 5 || got["minecraft:iron_ingot"] != 0 {
			t.Fatalf("%s holds %v after matching", kind, got)
		}
		s.do("sort_open")
		s.finish(200)
		if c := *s.chests[at]; c[3].Stack.Count == 0 || c[4].Stack.Count != 0 {
			t.Fatalf("%s is not sorted: %v", kind, c[:6])
		}
		s.do("put_all")
		s.finish(200)
		if got := s.carried(); got["minecraft:iron_ingot"] != 0 || got["minecraft:cobblestone"] != 9 || (got["minecraft:blue_shulker_box"] == 1) != isShulkerBox(kind) {
			t.Fatalf("%s: carrying %v after putting everything in", kind, got)
		}
		s.do("take_all")
		s.finish(200)
		if got := s.in(at); len(got) != 0 {
			t.Fatalf("%s still holds %v", kind, got)
		}
		s.sameTotal(before)
		if s.refusals != 0 || s.shownOpen == 0 {
			t.Fatalf("%s: %d refusals, window %d on screen", kind, s.refusals, s.shownOpen)
		}
	}
}

func TestOrganizerSortsAChestWhenItIsOpened(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(2, 0)
	s.put(at, "chest", item(orgStone, 6), protocol.ItemInstance{}, item(orgLog, 4), item(orgStone, 30))
	s.playerOpens(at)
	s.settle()
	if s.requests != 0 {
		t.Fatal("sorted a chest without being asked")
	}
	s.playerCloses()
	s.o.openSort.Value = true
	if err := s.m.SetEnabled("organizer", true); err != nil {
		t.Fatal(err)
	}
	s.run(5, nil)
	said := len(s.ctx.said)
	s.playerOpens(at)
	s.finish(200)
	if c := *s.chests[at]; c[1].Stack.Count == 0 || c[2].Stack.Count != 0 {
		t.Fatalf("not sorted: %v", c[:4])
	}
	n := s.requests
	s.run(60, nil)
	if s.requests != n || len(s.ctx.said) != said {
		t.Fatalf("kept going: %d requests more, said %q", s.requests-n, s.ctx.said)
	}
}

func TestOrganizerStopsWhenThePlayerClosesTheChest(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(2, 0)
	s.lag = 3
	s.put(at, "chest")
	s.give(stacks{10: item(orgStone, 64), 11: item(orgIron, 5), 12: item(orgLog, 64), 13: item(orgBrick, 1)})
	s.playerOpens(at)
	before := s.total()
	s.do("put_all")
	s.run(100, func() bool { return s.requests == 2 }) // the second is on its way
	s.playerCloses()
	s.finish(200)
	s.sameTotal(before)
	if len(s.in(at)) != 2 || !s.said("the chest was closed") {
		t.Fatalf("the chest holds %v, said %q", s.in(at), s.ctx.said)
	}
}

func (s *orgSim) rule(p mcstructure.Pos, mode string, want ...string) {
	s.t.Helper()
	s.command(OrganizerCommand{Action: "set_rule", Container: chestindexKey(0, p.X, p.Y, p.Z), Rule: &organize.Rule{Mode: mode, Want: want}})
}

func TestOrganizerPutsThingsAwayAround(t *testing.T) {
	s := newOrgSim(t)
	near, far, only, never, rest := orgPos(2, 0), orgPos(11, 0), orgPos(-9, 3), orgPos(0, 3), orgPos(3, 9)
	s.put(near, "chest", item(orgStone, 10))
	s.put(far, "barrel", item(orgIron, 1))
	s.put(only, "chest")
	s.put(never, "chest", item(orgStone, 1), item(orgLog, 1))
	s.put(rest, "chest")
	s.rule(only, "only", "oak_log")
	s.rule(never, "ignore")
	s.rule(rest, "overflow")
	s.command(OrganizerCommand{Action: "set_kit", Kit: map[string]int{"cobblestone": 20}})
	s.give(stacks{0: item(orgSword, 1), 10: item(orgStone, 64), 11: item(orgIron, 5), 12: item(orgLog, 33), 13: item(orgBrick, 2)})
	before := s.total()
	s.do("unload")
	s.finish(3000)
	s.sameTotal(before)
	if s.in(near)["minecraft:cobblestone"] != 54 || s.in(far)["minecraft:iron_ingot"] != 6 || s.in(only)["minecraft:oak_log"] != 33 || s.in(rest)["minecraft:brick_block"] != 2 {
		t.Fatalf("near %v, far %v, only %v, rest %v; notes %q", s.in(near), s.in(far), s.in(only), s.in(rest), s.o.notes)
	}
	if got := s.carried(); got["minecraft:cobblestone"] != 20 || got["minecraft:diamond_sword"] != 1 || len(got) != 2 {
		t.Fatalf("carrying %v", got)
	}
	if slices.Contains(s.opens, never) || !s.said("put away") {
		t.Fatalf("opened %v, said %q", s.opens, s.ctx.said)
	}

	s.command(OrganizerCommand{Action: "set_kit", Kit: map[string]int{"minecraft:cobblestone": 40, "oak_log": 8, "torch": 4}})
	s.do("restock")
	s.finish(3000)
	s.sameTotal(before)
	if got := s.carried(); got["minecraft:cobblestone"] != 40 || got["minecraft:oak_log"] != 8 || !s.said("Still missing: 4 Torch") && !s.said("Still missing: 4 torch") {
		t.Fatalf("carrying %v, said %q", got, s.ctx.said)
	}
}

func TestOrganizerStaysPutWithoutADistance(t *testing.T) {
	s := newOrgSim(t)
	near, far := orgPos(2, 0), orgPos(11, 0)
	s.put(near, "chest", item(orgStone, 10))
	s.put(far, "chest", item(orgIron, 1))
	s.give(stacks{10: item(orgStone, 5), 11: item(orgIron, 5)})
	s.o.distance.Value = 0
	start := s.client
	s.do("unload")
	s.finish(1000)
	if s.client != start || s.in(near)["minecraft:cobblestone"] != 15 || s.carried()["minecraft:iron_ingot"] != 5 || !s.said("Found no chest for") {
		t.Fatalf("at %v, near %v, carrying %v, said %q", s.client, s.in(near), s.carried(), s.ctx.said)
	}
}

// room is a mixed-up storage: six containers, one of them a double chest, with everything everywhere.
func (s *orgSim) room() []mcstructure.Pos {
	all := []mcstructure.Pos{orgPos(4, 0), orgPos(8, 0), orgPos(4, 5), orgPos(8, 5), orgPos(-6, 2)}
	s.double(all[0], item(orgStone, 64), item(orgIron, 10), item(orgLog, 64), item(orgStone, 3))
	s.put(all[1], "chest", item(orgLog, 12), item(orgStone, 64), item(orgBrick, 64), item(orgIron, 64))
	s.put(all[2], "barrel", item(orgIron, 7), item(orgStone, 20), item(orgPlanks, 32))
	s.put(all[3], "blue_shulker_box", item(orgBrick, 5), item(orgLog, 1))
	s.put(all[4], "trapped_chest", item(orgPlanks, 64), item(orgIron, 2), item(orgStone, 64), item(orgBrick, 1))
	return all
}

func (s *orgSim) scan() {
	s.t.Helper()
	s.area()
	s.do("scan")
	s.finish(8000)
	if s.o.state() != "planned" {
		s.t.Fatalf("state %q after the scan, notes %q", s.o.state(), s.o.notes)
	}
}

func TestOrganizerScansAndPlansWithoutMovingAnything(t *testing.T) {
	s := newOrgSim(t)
	all := s.room()
	stuck, ender := orgPos(-6, -5), orgPos(0, 5)
	s.put(stuck, "chest", item(orgIron, 3))
	s.blocked[stuck] = true
	s.put(ender, "ender_chest", item(orgIron, 9))
	s.scan()
	if s.requests != 0 || s.boxesDown != 0 {
		t.Fatalf("%d moves during the scan", s.requests)
	}
	st, ok := s.m.OrganizerStatus()
	if !ok || len(st.Containers) != len(all)+1 || st.Plan == nil || st.Plan.Misplaced == 0 || st.Plan.Moves == 0 {
		t.Fatalf("%d containers, plan %+v", len(st.Containers), st.Plan)
	}
	for _, c := range st.Containers {
		switch at := (mcstructure.Pos{X: c.Pos[0], Y: c.Pos[1], Z: c.Pos[2]}); {
		case at == stuck:
			if c.Looked || c.Problem == "" {
				t.Fatalf("the blocked chest: %+v", c)
			}
		case c.Slots == 54:
			if c.Pair == nil || c.Used != 4 || c.Items[0].Name != "minecraft:cobblestone" || c.Items[0].Count != 67 {
				t.Fatalf("the double chest: %+v", c)
			}
		case !c.Looked || c.Pair != nil || c.Problem != "":
			t.Fatalf("%+v", c)
		}
	}
	if slices.Contains(s.opens, ender) || !s.said("1 could not be opened") || !slices.ContainsFunc(st.Notes, func(n string) bool { return strings.Contains(n, "-6 64 -5") }) {
		t.Fatalf("opened %v, said %q, notes %q", s.opens, s.ctx.said, st.Notes)
	}
	raw, err := json.Marshal(st)
	if err != nil || !strings.Contains(string(raw), `"state":"planned"`) || !strings.Contains(string(raw), `"sort_opened":false`) {
		t.Fatalf("%v %s", err, raw)
	}
	s.do("undo_plan")
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "start"}); err == nil {
		t.Fatal("started without a plan")
	}
	s.do("plan")
	if s.o.state() != "planned" {
		t.Fatalf("state %q", s.o.state())
	}
}

// sorted checks that no item is spread over containers that have room, by asking for a new plan.
func (s *orgSim) sorted() {
	s.t.Helper()
	s.do("plan")
	if s.o.plan.Misplaced != 0 {
		s.t.Fatalf("%d stacks are still out of place; notes %q", s.o.plan.Misplaced, s.o.notes)
	}
}

func TestOrganizerSortsAStorage(t *testing.T) {
	for _, lag := range []uint64{0, 4} {
		s := newOrgSim(t)
		s.lag = lag
		s.room()
		s.give(stacks{0: item(orgSword, 1), 15: item(orgStone, 11)})
		before := s.total()
		s.scan()
		s.do("start")
		if err := s.m.OrganizerControl(OrganizerCommand{Action: "sort_inventory"}); err == nil {
			t.Fatal("two jobs at once")
		}
		s.finish(20000)
		s.sameTotal(before)
		if got := s.carried(); got["minecraft:cobblestone"] != 11 || len(got) != 2 || !s.said("The storage is sorted") {
			t.Fatalf("carrying %v, said %q", got, s.ctx.said)
		}
		if s.refusals != 0 {
			t.Fatalf("%d refusals", s.refusals)
		}
		s.sorted()
	}
}

func TestOrganizerFollowsRules(t *testing.T) {
	s := newOrgSim(t)
	all := s.room()
	before := s.total()
	s.scan()
	untouched := s.in(all[1])
	s.rule(all[1], "ignore")
	s.rule(orgPos(5, 0), "only", "@"+organize.CategoryOf("minecraft:iron_ingot")) // the other half of the double chest
	s.rule(all[4], "take")
	s.do("start")
	s.finish(20000)
	s.sameTotal(before)
	if got := s.in(all[1]); got["minecraft:oak_log"] != untouched["minecraft:oak_log"] || got["minecraft:iron_ingot"] != 64 {
		t.Fatalf("the ignored chest changed: %v", got)
	}
	if got := s.in(all[0]); got["minecraft:iron_ingot"] != 19 || got["minecraft:cobblestone"] != 0 || len(s.in(all[4])) != 0 {
		t.Fatalf("iron chest %v, emptied chest %v", got, s.in(all[4]))
	}
}

func TestOrganizerPausesAndResumes(t *testing.T) {
	for stopAt := 1; stopAt < 12; stopAt += 2 {
		s := newOrgSim(t)
		s.lag = 3
		s.room()
		before := s.total()
		s.scan()
		s.do("start")
		s.run(20000, func() bool { return s.requests >= stopAt })
		s.do("pause")
		if s.o.state() != "paused" {
			t.Fatalf("state %q", s.o.state())
		}
		s.settle()
		s.sameTotal(before)
		s.give(stacks{20: item(orgSword, 1)}) // the player goes on playing in the meantime
		before["minecraft:diamond_sword"]++
		s.run(10, nil)
		s.do("resume")
		s.finish(20000)
		s.sameTotal(before)
		if got := s.carried(); len(got) != 1 || got["minecraft:diamond_sword"] != 1 {
			t.Fatalf("paused after %d requests: carrying %v, notes %q", stopAt, got, s.o.notes)
		}
		s.sorted()
	}
}

func TestOrganizerStopsSafely(t *testing.T) {
	flags := func(f ...int) []int { return f }
	for name, c := range map[string]struct {
		do   func(*orgSim)
		hold []int
		say  string
	}{
		"hurt":      {func(s *orgSim) { s.w.Self.Health = 12 }, nil, "you were hurt"},
		"dead":      {func(s *orgSim) { s.w.Self.Dead = true }, nil, "you are dead"},
		"steering":  {func(*orgSim) {}, flags(packet.InputFlagUp), "you walked away"},
		"inventory": {func(s *orgSim) { s.m.HandleClient(&packet.Interact{ActionType: packet.InteractActionOpenInventory}) }, nil, "you opened your inventory"},
		"stop":      {func(s *orgSim) { s.do("stop") }, nil, "you stopped it"},
		"off":       {func(s *orgSim) { _ = s.m.SetEnabled("organizer", false) }, nil, "switched off"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newOrgSim(t)
			s.lag = 2
			s.room()
			before := s.total()
			s.scan()
			s.do("start")
			s.run(20000, func() bool { return s.requests >= 3 })
			s.w.Self.OnGround = true
			c.do(s)
			s.run(90, func() bool { return s.o.job == nil }, c.hold...)
			if s.o.job != nil || !s.said(c.say) {
				t.Fatalf("state %s, said %q", s.o.state(), s.ctx.said)
			}
			n := s.requests
			s.settle()
			s.run(100, nil)
			if s.requests != n {
				t.Fatal("kept moving items")
			}
			s.sameTotal(before)
		})
	}
}

func TestOrganizerLetsGoWhenTheServerChangesTheWorld(t *testing.T) {
	for _, pk := range []packet.Packet{&packet.ChangeDimension{Dimension: 1}, &packet.Respawn{}} {
		s := newOrgSim(t)
		s.room()
		s.scan()
		s.do("start")
		s.run(20000, func() bool { return s.o.win.phase == orgOpen })
		s.open = nil // the server closes it by itself
		s.send(pk)
		s.run(5, nil)
		if s.o.job != nil || s.o.win.phase != orgClosed || s.w.Container != nil && s.w.Container.WindowID == s.window {
			t.Fatalf("%T: state %s, window %v, container %v", pk, s.o.state(), s.o.win.phase, s.w.Container)
		}
	}
}

func TestOrganizerGivesUpOnAChestThatRefuses(t *testing.T) {
	s := newOrgSim(t)
	all := s.room()
	before := s.total()
	s.scan()
	bad := all[1]
	refused := 0
	s.refuse = func(protocol.ItemStackRequest) bool {
		if s.open != nil && *s.open == bad {
			refused++
			return true
		}
		return false
	}
	s.do("start")
	s.finish(20000)
	s.sameTotal(before)
	if refused == 0 || refused > orgMaxRefusals {
		t.Fatalf("%d refusals at one chest", refused)
	}
	if !slices.ContainsFunc(s.o.notes, func(n string) bool { return strings.Contains(n, "8 64 0") && strings.Contains(n, "refuses") }) {
		t.Fatalf("notes %q", s.o.notes)
	}
	if len(s.carried()) != 0 {
		t.Fatalf("carrying %v", s.carried())
	}
}

func TestOrganizerSurvivesMissingAnswers(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	before := s.total()
	s.scan()
	s.silent = func(protocol.ItemStackRequest) bool { return s.requests == 4 }
	s.do("start")
	s.run(20000, func() bool { return s.idle() })
	if s.o.job != nil {
		t.Fatalf("stuck: %s", s.o.activity)
	}
	s.sameTotal(before)
}

func TestOrganizerBooksLateAnswers(t *testing.T) {
	for _, lag := range []uint64{15, 30, 60, 120} { // the longer ones come after the job stopped waiting
		s := newOrgSim(t)
		s.give(stacks{12: item(orgStone, 5), 20: item(orgStone, 6), 30: item(orgLog, 6)})
		s.run(2, nil)
		before := s.total()
		s.do("sort_inventory")
		s.run(20, func() bool { return s.invOpen && len(s.mail) == 0 })
		s.lag = lag
		s.finish(3000)
		s.sameTotal(before)
	}
}

func TestOrganizerGivesWayToThePlayer(t *testing.T) {
	s := newOrgSim(t)
	all := s.room()
	before := s.total()
	s.scan()
	s.do("start")
	s.run(20000, func() bool { return s.requests >= 2 && s.o.win.phase == orgOpen })
	mine := all[0]
	s.owned[uint32(s.window+1)] = true
	click := &packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
		BlockPosition: protocol.BlockPos{mine.X, mine.Y, mine.Z}, Position: builderCenter(mine), HotBarSlot: 0}}
	out, _ := s.m.HandleClient(click)
	sent := s.ctx.toServer
	s.ctx.toServer = nil
	for _, pk := range append(sent, out) { // the job closes its chest before the player's click goes out
		s.receive(pk)
	}
	s.settle()
	s.sameTotal(before)
	if s.o.state() != "paused" || s.open == nil || *s.open != mine || s.shownOpen != s.window || !s.said("you opened something") {
		t.Fatalf("state %s, open %v, window %d on screen, said %q", s.o.state(), s.open, s.shownOpen, s.ctx.said)
	}
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "resume"}); err == nil {
		t.Fatal("went on while the player has a chest open")
	}
	s.playerCloses()
	s.run(5, nil)
	s.do("resume")
	s.finish(20000)
	s.sameTotal(before)
	s.sorted()
}

func TestOrganizerUsesOneEnderChestWhenAsked(t *testing.T) {
	s := newOrgSim(t)
	s.put(orgPos(3, 0), "chest", item(orgStone, 4))
	s.put(orgPos(-3, 0), "ender_chest", item(orgIron, 9))
	s.put(orgPos(-3, 4), "ender_chest", item(orgIron, 9))
	s.o.ender.Value = true
	s.scan()
	if len(s.opens) != 2 || len(s.o.saved.Containers) != 2 {
		t.Fatalf("opened %v", s.opens)
	}
}

func TestOrganizerThrowsAwayOnlyPlainJunk(t *testing.T) {
	s := newOrgSim(t)
	named, worn := item(orgStone, 3), item(orgSword, 1)
	named.Stack.NBTData = map[string]any{"display": map[string]any{"Name": "Keepsake"}}
	worn.Stack.NBTData = map[string]any{"Damage": int32(4)}
	s.give(stacks{0: item(orgStone, 9), 10: item(orgStone, 64), 11: named, 12: worn, 13: item(orgLog, 2), 14: item(orgStone, 8)})
	s.command(OrganizerCommand{Action: "set_junk", Items: []string{"cobblestone", "diamond_sword"}})
	s.command(OrganizerCommand{Action: "lock_slots", Slots: []int{14}})
	before := s.total()
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "drop_junk"}); err == nil {
		t.Fatal("threw things away with the option off")
	}
	s.o.junk.Value = true
	s.do("drop_junk")
	s.finish(300)
	s.sameTotal(before)
	if len(s.thrown) != 1 || s.thrown["minecraft:cobblestone"] != 64 {
		t.Fatalf("threw away %v", s.thrown)
	}
}

func TestOrganizerPacksBulkItems(t *testing.T) {
	s := newOrgSim(t)
	bulk, boxes := orgPos(4, 0), orgPos(-4, 0)
	var stone []protocol.ItemInstance
	for range 20 {
		stone = append(stone, item(orgStone, 64))
	}
	s.put(bulk, "chest", stone...)
	s.put(boxes, "chest", s.boxItem(), s.boxItem())
	s.give(stacks{0: item(orgSword, 1), 1: item(orgSword, 1), 2: item(orgSword, 1), 3: item(orgSword, 1), 4: item(orgSword, 1), 5: item(orgSword, 1), 6: item(orgSword, 1), 7: item(orgSword, 1), 8: item(orgLog, 7)})
	before := s.total()
	s.o.pack.Value = true
	s.scan()
	s.do("start")
	s.finish(30000)
	s.sameTotal(before)
	full := 0
	for _, p := range []mcstructure.Pos{bulk, boxes} {
		for _, it := range *s.chests[p] {
			if n := boxItems(s.w, it)["minecraft:cobblestone"]; n > 0 {
				full += n
			}
		}
	}
	if full != 20*64 || s.boxesDown != 1 || s.refusals != 0 || s.o.saved.Box != nil {
		t.Fatalf("%d in boxes, %d put down, %d refusals, notes %q", full, s.boxesDown, s.refusals, s.o.notes)
	}
	if s.w.ItemName(s.inv[8]) != "minecraft:oak_log" || len(s.carried()) != 2 {
		t.Fatalf("carrying %v", s.names(0, 36))
	}
}

func TestOrganizerEmptiesMixedBoxes(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(4, 0)
	named := s.boxItem(item(orgStone, 1), item(orgIron, 1))
	named.Stack.NBTData["display"] = map[string]any{"Name": "Travel kit"}
	s.put(at, "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30), item(orgLog, 1)), named)
	s.put(orgPos(4, 4), "chest", item(orgIron, 1))
	before := s.total()
	s.o.unpack.Value = true
	s.scan()
	s.do("start")
	s.finish(30000)
	s.sameTotal(before)
	loose := 0
	for _, c := range s.chests {
		for _, it := range *c {
			if s.w.ItemName(it) == "minecraft:iron_ingot" {
				loose += int(it.Stack.Count)
			}
		}
	}
	if loose != 31 || s.boxesDown != 1 || len(s.carried()) != 0 {
		t.Fatalf("%d loose iron, %d boxes put down, carrying %v, notes %q", loose, s.boxesDown, s.carried(), s.o.notes)
	}
}

func TestOrganizerPutsTheBoxBackWhenItCannotUseIt(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(4, 0)
	s.put(at, "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30)))
	before := s.total()
	s.o.unpack.Value, s.noPlace = true, true
	s.scan()
	s.do("start")
	s.finish(30000)
	s.sameTotal(before)
	if s.in(at)["minecraft:blue_shulker_box"] != 1 || len(s.carried()) != 0 || s.o.saved.Box != nil {
		t.Fatalf("the chest holds %v, carrying %v, notes %q", s.in(at), s.carried(), s.o.notes)
	}
}

func TestOrganizerRemembersABoxOnTheGround(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(4, 0)
	s.put(at, "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30)))
	before := s.total()
	s.o.unpack.Value = true
	s.scan()
	s.do("start")
	s.run(20000, func() bool { return s.boxesDown == 1 && s.o.job.box != nil && s.o.job.box.stage == orgBoxUse })
	s.do("pause")
	s.settle()
	box := s.o.saved.Box
	if box == nil || !s.said("Your shulker box is at") {
		t.Fatalf("box %v, said %q", box, s.ctx.said)
	}
	raw, err := os.ReadFile(s.o.savePath())
	if err != nil || !strings.Contains(string(raw), `"box"`) {
		t.Fatalf("the box is not in the saved file: %v", err)
	}
	s.do("resume")
	s.finish(20000)
	s.sameTotal(before)
	if s.o.saved.Box != nil || s.in(at)["minecraft:blue_shulker_box"] != 1 || len(s.carried()) != 0 {
		t.Fatalf("box %v, chest %v, carrying %v, notes %q", s.o.saved.Box, s.in(at), s.carried(), s.o.notes)
	}
}

func TestOrganizerSaysWhenABoxDoesNotComeBack(t *testing.T) {
	s := newOrgSim(t)
	s.put(orgPos(4, 0), "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30)))
	before := s.total()
	s.o.unpack.Value, s.loseBox = true, true
	s.scan()
	s.do("start")
	s.finish(20000)
	s.sameTotal(before)
	if s.o.state() != "paused" || !s.said("did not come back") {
		t.Fatalf("state %s, said %q", s.o.state(), s.ctx.said)
	}
}

func TestOrganizerRefusesNextToOtherJobs(t *testing.T) {
	b := NewAutoBuilder()
	s := newOrgSim(t, b)
	s.give(stacks{10: item(orgStone, 5)})
	s.run(2, nil)
	b.job = &builderJob{Config: DefaultBuilderConfig(), State: "running"}
	for _, action := range []string{"sort_inventory", "unload"} {
		if err := s.m.OrganizerControl(OrganizerCommand{Action: action}); err == nil || !strings.Contains(err.Error(), "another job") {
			t.Fatalf("%s next to AutoBuild: %v", action, err)
		}
	}
	b.job = nil
	s.put(orgPos(4, 0), "chest", item(orgStone, 1))
	s.do("unload")
	if jobs := s.m.LiveState().Jobs; !slices.Contains(jobs, "organize") {
		t.Fatalf("running jobs %v", jobs)
	}
	s.finish(2000)
	if jobs := s.m.LiveState().Jobs; slices.Contains(jobs, "organize") {
		t.Fatalf("running jobs %v", jobs)
	}
}

func TestOrganizerChecksWhatThePlayerSets(t *testing.T) {
	s := newOrgSim(t)
	for _, bad := range []OrganizerCommand{
		{Action: "dance"},
		{Action: "set_area", Area: &OrganizerArea{Max: [3]int32{500, 1, 1}}},
		{Action: "set_rule", Container: "chest", Rule: &organize.Rule{Mode: "only", Want: []string{"dirt"}}},
		{Action: "set_rule", Container: "0:1:2:3", Rule: &organize.Rule{Mode: "only"}},
		{Action: "set_rule", Container: "0:1:2:3", Rule: &organize.Rule{Mode: "burn"}},
		{Action: "set_rule", Container: "0:1:2:3", Rule: &organize.Rule{Mode: "only", Want: []string{"@nonsense"}}},
		{Action: "set_kit", Kit: map[string]int{"dirt": 0}},
		{Action: "set_kit", Kit: map[string]int{"": 3}},
		{Action: "set_junk", Items: []string{"a b"}},
		{Action: "lock_slots", Slots: []int{36}},
		{Action: "scan"}, {Action: "start"}, {Action: "resume"}, {Action: "plan"}, {Action: "pause"}, {Action: "stop"}, {Action: "restock"}, {Action: "take_all"},
	} {
		if err := s.m.OrganizerControl(bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "set_area", Area: &OrganizerArea{Min: [3]int32{5, 70, 5}, Max: [3]int32{-5, 60, -5}}}); err != nil || s.o.saved.Area.Min != [3]int32{-5, 60, -5} {
		t.Fatalf("%v, area %v", err, s.o.saved.Area)
	}
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "scan"}); err == nil || !strings.Contains(err.Error(), "no chests") {
		t.Fatalf("scanned an empty area: %v", err)
	}
	if err := s.o.HandleCommand(s.ctx, s.w, ".organize", []string{"inventory"}); err != nil || s.o.job == nil {
		t.Fatalf("the action line: %v", err)
	}
}

func TestOrganizerSavesPerTarget(t *testing.T) {
	s := newOrgSim(t)
	all := s.room()
	s.scan()
	s.rule(all[1], "only", "oak_log")
	s.command(OrganizerCommand{Action: "set_kit", Kit: map[string]int{"torch": 64}})
	s.command(OrganizerCommand{Action: "set_junk", Items: []string{"dirt"}})
	s.command(OrganizerCommand{Action: "lock_slots", Slots: []int{9, 9, 3}})
	s.o.SetTarget("other")
	if s.o.saved.Area != nil || len(s.o.saved.Rules) != 0 || s.o.plan != nil {
		t.Fatalf("another world sees %+v", s.o.saved)
	}
	s.o.SetTarget("test")
	if f := s.o.saved; len(f.Containers) != len(all) || len(f.Rules) != 1 || f.Kit["minecraft:torch"] != 64 || !slices.Equal(f.Junk, []string{"minecraft:dirt"}) || !slices.Equal(f.Locked, []int{3, 9}) {
		t.Fatalf("read back %+v", f)
	}
	s.do("plan") // from the saved scan
	s.do("start")
	s.finish(20000)

	path := s.o.savePath()
	for name, content := range map[string]string{
		"too long": strings.Repeat(" ", orgMaxFile+1),
		"bad rule": `{"rules":{"0:1:2:3":{"mode":"burn"}}}`,
		"bad slot": `{"area":{"max":[1,1,1]},"containers":[{"id":"0:0:0:0","kind":"chest","slots":[{"Count":-4}]}]}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s.o.SetTarget("test")
		s.command(OrganizerCommand{Action: "set_junk", Items: []string{"dirt"}})
		if raw, _ := os.ReadFile(path); string(raw) != content {
			t.Fatalf("%s: the damaged file was overwritten", name)
		}
		if st, _ := s.m.OrganizerStatus(); !st.Unsaved {
			t.Fatalf("%s: the status does not tell", name)
		}
	}
	if err := os.WriteFile(path, []byte(`{"kit":{"minecraft:dirt":3},`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.o.SetTarget("test") // cut off in the middle: kept aside, and the player starts anew
	s.command(OrganizerCommand{Action: "set_junk", Items: []string{"dirt"}})
	if raw, err := os.ReadFile(path + ".bad"); err != nil || !strings.Contains(string(raw), "dirt") || len(s.o.saved.Kit) != 0 {
		t.Fatalf("%v, kit %v", err, s.o.saved.Kit)
	}
	if files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "organizer_*.json")); len(files) != 1 {
		t.Fatalf("files %v", files)
	}
}

// Whatever the server refuses, delays or never answers, and whenever the player stops: no item is lost,
// doubled or thrown away.
func TestOrganizerNeverLosesItems(t *testing.T) {
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 7))
		s := newOrgSim(t)
		s.lag = uint64(r.IntN(6))
		var places []mcstructure.Pos
		for i := range 6 {
			p := orgPos(int32(i%3)*5-6, int32(i/3)*6-3)
			var held []protocol.ItemInstance
			for range r.IntN(27) {
				switch id := []int32{orgStone, orgPlanks, orgBrick, orgLog, orgIron, orgSword, orgBoxID, 0}[r.IntN(8)]; id {
				case 0:
					held = append(held, protocol.ItemInstance{})
				case orgSword:
					held = append(held, item(id, 1))
				case orgBoxID:
					held = append(held, s.boxItem([][]protocol.ItemInstance{nil, {item(orgStone, 9)}, {item(orgIron, 9), item(orgLog, 3)}}[r.IntN(3)]...))
				default:
					held = append(held, item(id, uint16(1+r.IntN(64))))
				}
			}
			s.put(p, []string{"chest", "barrel", "trapped_chest"}[r.IntN(3)], held...)
			places = append(places, p)
		}
		s.give(stacks{0: item(orgSword, 1), 12: item(orgStone, uint16(1+r.IntN(64))), 30: item(orgLog, 5)})
		s.o.pack.Value, s.o.unpack.Value, s.o.keep.Value = r.IntN(2) == 0, r.IntN(2) == 0, r.IntN(2) == 0
		before := s.total()
		s.scan()
		if seed%2 == 1 {
			s.refuse = func(protocol.ItemStackRequest) bool { return r.IntN(12) == 0 }
		}
		if err := s.m.OrganizerControl(OrganizerCommand{Action: "start"}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			s.run(r.IntN(900), s.idle)
			if s.o.job == nil {
				break
			}
			s.do("pause")
			s.settle()
			s.sameTotal(before)
			s.do("resume")
		}
		s.run(60000, s.idle)
		if s.o.job != nil {
			t.Fatalf("seed %d: still busy: %s, notes %q", seed, s.o.activity, s.o.notes)
		}
		s.settle()
		s.sameTotal(before)
		if len(s.thrown) != 0 {
			t.Fatalf("seed %d: threw away %v", seed, s.thrown)
		}
		if seed%2 == 0 {
			if s.refusals != 0 {
				t.Fatalf("seed %d: the server turned down %d moves", seed, s.refusals)
			}
			s.sorted()
			if got := s.carried(); got["minecraft:diamond_sword"] != 1 || len(got) != 3 {
				t.Fatalf("seed %d: carrying %v, notes %q", seed, got, s.o.notes)
			}
		}
	}
}
