package hack

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *orgSim) key(action string) {
	s.t.Helper()
	if err := s.o.HandleCommand(s.ctx, s.w, ".organize", []string{action}); err != nil {
		s.t.Fatal(err)
	}
	s.finish(300)
}

func TestOrganizerJunkKeyAsksFirst(t *testing.T) {
	s := newOrgSim(t)
	s.give(stacks{10: item(orgStone, 64), 11: item(orgStone, 9), 12: item(orgLog, 2), 13: item(orgBrick, 3)})
	s.command(OrganizerCommand{Action: "set_junk", Items: []string{"cobblestone", "oak_log"}})
	s.o.junk.Value = true
	s.run(3, nil)
	s.key("junk")
	if len(s.thrown) != 0 || !s.said("This throws away 2 ") || !s.said("73 ") || !s.said("Press again") {
		t.Fatalf("threw away %v, said %q", s.thrown, s.ctx.said)
	}
	s.o.askTill = time.Now().Add(-time.Second)
	s.key("junk")
	if len(s.thrown) != 0 {
		t.Fatalf("a press after the ten seconds threw away %v", s.thrown)
	}
	s.give(stacks{14: item(orgLog, 5)}) // more than what was asked about
	s.run(3, nil)
	s.key("junk")
	if len(s.thrown) != 0 || !s.said("7 ") {
		t.Fatalf("threw away %v, which was not asked about", s.thrown)
	}
	s.key("junk")
	if s.thrown["minecraft:cobblestone"] != 73 || s.thrown["minecraft:oak_log"] != 7 || s.inv[13].Stack.Count != 3 {
		t.Fatalf("threw away %v, carrying %v", s.thrown, s.carried())
	}
	s.key("junk") // nothing left: no question
	if !s.said("You carry no junk.") {
		t.Fatalf("said %q", s.ctx.said)
	}

	s.give(stacks{10: item(orgStone, 4)}) // the page has asked already
	s.do("drop_junk")
	s.finish(300)
	if s.thrown["minecraft:cobblestone"] != 77 {
		t.Fatalf("one confirmed press on the page threw away %v", s.thrown)
	}
	s.o.junk.Value = false
	if err := s.o.HandleCommand(s.ctx, s.w, ".organize", []string{"junk"}); err == nil {
		t.Fatal("the key works with the option off")
	}
}

func TestOrganizerJunkLeavesTheKit(t *testing.T) {
	s := newOrgSim(t)
	s.give(stacks{10: item(orgStone, 64), 11: item(orgStone, 20), 12: item(orgStone, 30)})
	s.command(OrganizerCommand{Action: "set_junk", Items: []string{"cobblestone"}})
	s.command(OrganizerCommand{Action: "set_kit", Kit: map[string]int{"cobblestone": 32}})
	s.o.junk.Value = true
	s.do("drop_junk")
	s.finish(300)
	if got := s.carried()["minecraft:cobblestone"]; got < 32 || s.thrown["minecraft:cobblestone"] == 0 {
		t.Fatalf("the kit asks for 32, %d are left", got)
	}
}

func TestOrganizerReportsAFinishedRun(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	s.scan()
	s.do("start")
	s.finish(20000)
	st := s.o.status(s.w)
	if st.State != "done" || st.Moved == 0 || st.Done != st.Moved || st.Job != "run" || st.Plan != nil {
		t.Fatalf("state %q, job %q, moved %d, done %d of %d, plan %v", st.State, st.Job, st.Moved, st.Done, st.Total, st.Plan)
	}
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "start"}); err == nil {
		t.Fatal("started a plan that is used up")
	}
	s.rule(orgPos(8, 0), "overflow") // a changed rule gives a new plan, as before the run
	if st = s.o.status(s.w); st.State != "planned" || st.Plan == nil || st.Moved != 0 {
		t.Fatalf("state %q, moved %d, plan %v after a new rule", st.State, st.Moved, st.Plan)
	}
}

func TestOrganizerSaysWhenARunGaveUp(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	s.scan()
	s.do("start")
	s.run(5, nil)
	s.o.job.replans = 10000 // the chests kept changing
	s.o.plan = nil
	s.finish(20000)
	if s.o.state() == "done" || s.said("is sorted") || !s.said("keeps changing") {
		t.Fatalf("state %q, said %q", s.o.state(), s.ctx.said)
	}
}

func TestOrganizerStatusShowsTheOpenChest(t *testing.T) {
	s := newOrgSim(t)
	at := orgPos(2, 0)
	s.put(at, "chest", item(orgStone, 6))
	chest := func() bool { return s.o.status(s.w).Chest }
	if chest() {
		t.Fatal("no chest is open")
	}
	s.playerOpens(at)
	if !chest() {
		t.Fatal("the open chest is missing")
	}
	s.w.Container.ContentLoaded = false
	if chest() {
		t.Fatal("what is in the chest has not come yet")
	}
	s.w.Container.ContentLoaded = true
	s.playerCloses()
	s.settle()
	if chest() {
		t.Fatal("the chest is closed again")
	}
}

func TestOrganizerStopCannotBeResumed(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	s.scan()
	s.do("start")
	s.run(20000, func() bool { return s.requests >= 2 })
	s.do("stop")
	s.settle()
	if s.o.state() == "paused" || !s.said("Stopped: you stopped it") || s.said("Paused") {
		t.Fatalf("state %q, said %q", s.o.state(), s.ctx.said)
	}
}

// The Builder takes taps for its points. The clicks of the Organizer are none.
func TestOrganizerWorksWhileTheBuilderIsOn(t *testing.T) {
	tool := NewBuildTool()
	s := newOrgSim(t, NewAutoBuilder(), tool)
	at := orgPos(3, 0)
	s.put(at, "chest", item(orgStone, 1))
	s.give(stacks{12: item(orgStone, 30)})
	if err := s.m.BuildToolControl(BuildToolCommand{Action: "on"}); err != nil {
		t.Fatal(err)
	}
	s.do("unload")
	s.finish(2000)
	if s.in(at)["minecraft:cobblestone"] != 31 || tool.a != nil {
		t.Fatalf("the chest holds %v, point %v, notes %q", s.in(at), tool.a, s.o.notes)
	}
}

func TestOrganizerWaitsForAutoBuildToCleanUp(t *testing.T) {
	b := NewAutoBuilder()
	s := newOrgSim(t, b)
	b.job = &builderJob{Config: DefaultBuilderConfig(), State: "cleanup"}
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "unload"}); err == nil || !strings.Contains(err.Error(), "supports") {
		t.Fatalf("next to AutoBuild taking its supports away: %v", err)
	}
}

func TestOrganizerScanFromAfarKeepsWhatItKnows(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	s.scan()
	known, near := len(s.o.saved.Containers), s.w.ScanBlocksNear
	s.w.ScanBlocksNear = func(int32, float32, float32, float32, float32, func(uint32) bool) []BlockHit { return nil }
	if err := s.m.OrganizerControl(OrganizerCommand{Action: "scan"}); err == nil {
		t.Fatal("scanned without a chest in sight")
	}
	if len(s.o.saved.Containers) != known || !s.o.saved.Scanned || s.o.plan == nil {
		t.Fatalf("%d of %d containers are left, plan %v", len(s.o.saved.Containers), known, s.o.plan)
	}
	s.w.ScanBlocksNear = near
}

func TestOrganizerNeedsRoomToGoOn(t *testing.T) {
	s := newOrgSim(t)
	s.room()
	s.scan()
	s.do("start")
	s.run(1, nil)
	s.do("pause")
	s.settle()
	full := stacks{}
	for i := 9; i < 36; i++ {
		if s.inv[i].Stack.Count == 0 {
			full[i] = item(orgSword, 1)
		}
	}
	s.give(full)
	s.run(5, nil)
	before := s.total()
	s.do("resume")
	s.finish(20000)
	if s.o.state() != "paused" || s.said("is sorted") || !s.said("your inventory is full") {
		t.Fatalf("state %q, said %q", s.o.state(), s.ctx.said)
	}
	for i := 20; i < 30; i++ { // the player makes room
		s.inv[i] = protocol.ItemInstance{}
		before["minecraft:diamond_sword"]--
	}
	s.syncInventory()
	s.run(5, nil)
	s.do("resume")
	s.finish(20000)
	s.sameTotal(before)
	s.sorted()
}

// The player keeps some of the very item that is packed in the hotbar slot the box is put down from.
func TestOrganizerLeavesTheHotbarItemItMovedAside(t *testing.T) {
	s := newOrgSim(t)
	bulk := orgPos(4, 0)
	s.double(bulk)
	for i := range 20 {
		(*s.chests[bulk])[i] = s.stack(item(orgStone, 64))
	}
	s.put(orgPos(8, 0), "chest", s.boxItem(), s.boxItem())
	hot := stacks{8: item(orgStone, 7)}
	for i := range 8 {
		hot[i] = item(orgSword, 1)
	}
	s.give(hot)
	before := s.total()
	s.o.pack.Value = true
	s.scan()
	s.do("start")
	s.finish(30000)
	s.sameTotal(before)
	if s.boxesDown == 0 || s.w.ItemName(s.inv[8]) != "minecraft:cobblestone" || s.inv[8].Stack.Count != 7 {
		t.Fatalf("%d boxes put down, slot 9 holds %v, notes %q", s.boxesDown, s.inv[8], s.o.notes)
	}
}

func TestOrganizerWaitsForASlowServerToPlaceTheBox(t *testing.T) {
	for _, slow := range []uint64{70, 400} {
		s := newOrgSim(t)
		at := orgPos(4, 0)
		s.put(at, "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30)))
		before := s.total()
		s.o.unpack.Value, s.slowPlace = true, slow
		s.scan()
		s.do("start")
		s.finish(20000)
		if slow == 400 { // too slow: the player hears where it is, and can go on
			if s.o.state() != "paused" || s.o.saved.Box == nil || !s.said("Your shulker box is at") {
				t.Fatalf("state %q, box %v, said %q", s.o.state(), s.o.saved.Box, s.ctx.said)
			}
			s.run(300, nil)
			s.slowPlace = 0
			s.do("resume")
			s.finish(20000)
		}
		s.sameTotal(before)
		if s.o.saved.Box != nil || s.in(at)["minecraft:blue_shulker_box"] != 1 || len(s.carried()) != 0 {
			t.Fatalf("%d ticks: the chest holds %v, carrying %v, box %v, notes %q", slow, s.in(at), s.carried(), s.o.saved.Box, s.o.notes)
		}
	}
}

// A box with a block of another name in every slot looks half empty, but takes nothing.
func TestOrganizerGivesUpOnABoxThatTakesNothing(t *testing.T) {
	s := newOrgSim(t)
	bulk := orgPos(4, 0)
	s.double(bulk)
	for i := range 40 {
		(*s.chests[bulk])[i] = s.stack(item(orgStone, 64))
	}
	inside := make([]protocol.ItemInstance, 27)
	for i := range inside {
		inside[i] = item(orgStone, 1)
		inside[i].Stack.NBTData = map[string]any{"display": map[string]any{"Name": fmt.Sprint("Marker ", i)}}
	}
	s.put(orgPos(8, 0), "chest", s.boxItem(inside...))
	before := s.total()
	s.o.pack.Value = true
	s.scan()
	s.do("start")
	s.finish(30000)
	s.sameTotal(before)
	if s.boxesDown != 1 || len(s.carried()) != 0 {
		t.Fatalf("%d boxes put down, carrying %v, notes %q", s.boxesDown, s.carried(), s.o.notes)
	}
}

func TestOrganizerTellsOfTheBoxLeftBehind(t *testing.T) {
	s := newOrgSim(t)
	s.put(orgPos(4, 0), "chest", s.boxItem(item(orgStone, 20), item(orgIron, 30)))
	s.o.unpack.Value = true
	s.scan()
	s.do("start")
	s.run(20000, func() bool { return s.o.job.box != nil && s.o.job.box.stage == orgBoxUse })
	s.do("pause")
	s.settle()
	next := NewOrganizer()
	next.setConfigDir(s.o.configDir)
	next.SetTarget("test")
	if text := strings.Join(next.status(nil).Notes, " "); !strings.Contains(text, "shulker box still stands at") {
		t.Fatalf("the next session says %q", text)
	}
	next.SetTarget("elsewhere")
	if notes := next.status(nil).Notes; len(notes) != 0 {
		t.Fatalf("another server shows %q", notes)
	}
}

// Two clicks may both be answered, and the answer for one chest may come while the next is being opened.
func TestOrganizerHidesLateWindows(t *testing.T) {
	s := newOrgSim(t)
	first, second := orgPos(3, 0), orgPos(3, 3)
	s.put(first, "chest", item(orgStone, 5))
	s.put(second, "chest", item(orgIron, 5))
	s.blocked[first], s.blocked[second] = true, true
	s.area()
	s.do("scan")
	opened := func(id byte, at mcstructure.Pos) {
		t.Helper()
		content := slices.Clone(*s.chests[at])
		for _, pk := range []packet.Packet{
			&packet.ContainerOpen{WindowID: id, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: protocol.BlockPos{at.X, at.Y, at.Z}},
			&packet.InventoryContent{WindowID: uint32(id), Content: content},
		} {
			if _, drop := s.m.HandleServer(pk); !drop {
				t.Fatalf("the player sees %T of window %d; said %q", pk, id, s.ctx.said)
			}
		}
	}
	at := func(pos mcstructure.Pos, clicks int) func() bool {
		return func() bool { return s.o.win.opens == clicks && s.o.win.phase == orgOpening && s.o.win.pos[2] == pos.Z }
	}
	s.run(400, at(first, 3))
	s.run(400, at(second, 1))
	if !at(second, 1)() {
		t.Fatalf("not at the second chest: %+v", s.o.win)
	}
	opened(21, first)
	if s.w.Container != nil || !at(second, 1)() {
		t.Fatalf("the late chest stayed open: %+v, window %+v", s.w.Container, s.o.win)
	}
	opened(22, second)
	if s.o.job == nil || s.w.Container == nil {
		t.Fatalf("the job is over: %q", s.ctx.said)
	}
	delete(s.blocked, first)
	s.finish(2000)
	if s.w.Container != nil {
		t.Fatal("a chest was left open")
	}
}
