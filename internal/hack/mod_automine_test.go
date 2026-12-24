package hack

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// mineServer is a stand-in for the Bedrock server's block breaking: it times each break itself from the
// player's inputs and refuses one that comes early, from too far away or without a start.
type mineServer struct {
	t       *testing.T
	w       *World
	blocks  map[protocol.BlockPos]string
	lag     int // inputs before the client hears about a broken block
	refuse  map[protocol.BlockPos]int
	target  protocol.BlockPos
	digging bool
	done    float64
	news    []mineNews
	broken  []protocol.BlockPos
	early   int
}

type mineNews struct {
	pos protocol.BlockPos
	due int
}

func (s *mineServer) input(p *packet.PlayerAuthInput) {
	if s.digging {
		if ticks, ok := breakTicksFor(s.w, s.blocks[s.target], s.w.HeldItem()); ok {
			s.done += 1 / float64(ticks)
		}
	}
	actions, _ := p.BlockActions.Value()
	for _, a := range actions {
		switch a.Action {
		case protocol.PlayerActionStartBreak:
			s.target, s.digging, s.done = a.BlockPos, true, 0
			if ticks, ok := breakTicksFor(s.w, s.blocks[a.BlockPos], s.w.HeldItem()); ok && ticks == 1 {
				s.done = 1
			}
		case protocol.PlayerActionAbortBreak:
			s.digging = false
		case protocol.PlayerActionPredictDestroyBlock:
			if !s.digging || a.BlockPos != s.target || s.done < 1-1e-6 || blockCenterDist(p.Position, a.BlockPos) > maxBlockReach {
				s.early++
				continue
			}
			s.digging = false
			if s.refuse[a.BlockPos] > 0 {
				s.refuse[a.BlockPos]--
				continue
			}
			s.broken = append(s.broken, a.BlockPos)
			s.news = append(s.news, mineNews{a.BlockPos, s.lag})
		}
	}
	kept := s.news[:0]
	for _, n := range s.news {
		if n.due--; n.due > 0 {
			kept = append(kept, n)
			continue
		}
		s.blocks[n.pos] = "minecraft:air"
	}
	s.news = kept
}

type mineRig struct {
	*mineServer
	ctx  *fakeCtx
	m    *Manager
	am   *AutoMine
	tick uint64
	eye  mgl32.Vec3
	air  bool // jumping
}

func newMineRig(t *testing.T, blocks map[protocol.BlockPos]string) *mineRig {
	t.Helper()
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1, EntityUniqueID: 1,
		PlayerPosition: mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 1},
			{Name: "minecraft:stone_pickaxe", RuntimeID: 2},
			{Name: "minecraft:diamond_shovel", RuntimeID: 3},
			{Name: "minecraft:torch", RuntimeID: 4},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if name, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return name, true
		}
		return "minecraft:air", true
	}
	w.Inventory[0] = item(4, 64) // torches in hand
	w.Inventory[1] = item(1, 1)
	w.Inventory[2] = item(3, 1)
	r := &mineRig{mineServer: &mineServer{t: t, w: w, blocks: blocks, lag: 3, refuse: map[protocol.BlockPos]int{}}, ctx: &fakeCtx{}, am: NewAutoMine(), eye: w.Self.Pos}
	r.m = NewManager(r.ctx, w, "", []Module{r.am})
	return r
}

func (r *mineRig) do(line string) {
	r.t.Helper()
	if handled, err := r.m.Command(line); !handled || err != nil {
		r.t.Fatalf("%s: handled=%v err=%v", line, handled, err)
	}
}

func (r *mineRig) step(edit func(*packet.PlayerAuthInput)) *packet.PlayerAuthInput {
	r.tick++
	in := authInput(r.eye, r.tick)
	in.Yaw, in.Pitch = r.w.Self.Yaw, r.w.Self.Pitch
	if r.air {
		in.InputData.Set(packet.InputFlagJumping)
	} else { // a client standing on the ground reports the floor it touches
		in.InputData.Set(packet.InputFlagVerticalCollision)
	}
	if edit != nil {
		edit(in)
	}
	pk, _ := r.m.HandleClient(in)
	out := pk.(*packet.PlayerAuthInput)
	r.input(out)
	return out
}

func (r *mineRig) run(n int) {
	for range n {
		r.step(nil)
	}
}

func (r *mineRig) said() string { return strings.Join(r.ctx.saidCopy(), "\n") }

func bp(x, y, z int32) protocol.BlockPos { return protocol.BlockPos{x, y, z} }

func TestAutoMineMinesAMarkOnceInReachWithTheRightToolAndGivesTheSlotBack(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(8, 65, 0): "minecraft:stone", bp(2, 65, 0): "minecraft:stone"})
	r.do(".mark at 8 65 0")
	if !r.am.Enabled() {
		t.Fatal("marking a block must switch Auto Mine on")
	}
	r.run(60)
	if len(r.broken) != 0 {
		t.Fatalf("broke %v while the mark was out of reach", r.broken)
	}
	r.eye = mgl32.Vec3{5.5, 64 + EyeHeight, 0.5}
	r.run(60)
	if len(r.broken) != 1 || r.broken[0] != bp(8, 65, 0) {
		t.Fatalf("broken = %v, want only the marked block", r.broken)
	}
	if len(r.am.marks) != 0 || r.am.mined != 1 {
		t.Fatalf("marks=%d mined=%d after the server confirmed", len(r.am.marks), r.am.mined)
	}
	if r.w.Self.HeldSlot != 0 {
		t.Fatalf("held slot = %d, want the player's own slot 0 back", r.w.Self.HeldSlot)
	}
	if r.early != 0 {
		t.Fatalf("%d breaks came early", r.early)
	}
}

func TestAutoMineTriesARefusedBlockAgainAndNeverDropsIt(t *testing.T) {
	at := bp(2, 65, 0)
	r := newMineRig(t, map[protocol.BlockPos]string{at: "minecraft:stone"})
	r.refuse[at] = 8 // more than Area Mine's own limit of 6
	r.do(".mark at 2 65 0")
	sawHeld := false
	for range 2500 {
		r.step(nil)
		if state, why := r.am.cellState(miner.Pos{X: 2, Y: 65}); state == "held" && strings.Contains(why, "put it back") {
			sawHeld = true
		}
	}
	if !sawHeld {
		t.Error("a block the server keeps refusing must be shown as held back")
	}
	if len(r.broken) != 1 || len(r.am.marks) != 0 {
		t.Fatalf("broken=%v marks=%d, want it mined in the end", r.broken, len(r.am.marks))
	}
}

func TestAutoMineKeepsMiningWhileTheServerIsSlowToAnswer(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:stone", bp(-2, 65, 0): "minecraft:stone"})
	r.lag = 8
	r.do(".mark at 2 65 0")
	r.do(".mark at -2 65 0")
	r.run(80)
	if len(r.broken) != 2 || len(r.am.marks) != 0 {
		t.Fatalf("broken=%v marks=%d", r.broken, len(r.am.marks))
	}
}

func TestAutoMineCountsTicksInTheAirLikeTheServer(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:obsidian"})
	r.do(".mark at 2 65 0")
	for i := range 900 {
		r.air = i%20 < 9 // jump, jump, jump
		r.step(nil)
	}
	if r.early != 0 {
		t.Fatalf("%d breaks came before the server was done", r.early)
	}
	if len(r.broken) != 1 {
		t.Fatalf("broken = %v", r.broken)
	}
}

func TestAutoMineStopsCleanlyWhenThePlayerWalksOffAndComesBack(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:obsidian"})
	home := r.eye
	r.do(".mark at 2 65 0")
	r.run(20)
	if !r.digging {
		t.Fatal("not digging")
	}
	r.eye = mgl32.Vec3{-6.5, 64 + EyeHeight, 0.5}
	r.run(5)
	if r.digging {
		t.Fatal("walked off, but the server was never told to stop the break")
	}
	if len(r.am.marks) != 1 {
		t.Fatal("the mark must stay")
	}
	r.eye = home
	r.run(300)
	if len(r.broken) != 1 || r.early != 0 {
		t.Fatalf("broken=%v early=%d", r.broken, r.early)
	}
}

func TestAutoMineLeavesThePlayersHandsAlone(t *testing.T) {
	cases := map[string]func(r *mineRig) func(*packet.PlayerAuthInput){
		"digging by hand": func(*mineRig) func(*packet.PlayerAuthInput) {
			return func(p *packet.PlayerAuthInput) {
				injectBlockActions(p, protocol.PlayerBlockAction{Action: protocol.PlayerActionCrackBreak, BlockPos: bp(0, 63, 2)})
			}
		},
		"using an item": func(*mineRig) func(*packet.PlayerAuthInput) {
			return func(p *packet.PlayerAuthInput) { p.InputData.Set(packet.InputFlagStartUsingItem) }
		},
		"open chest": func(r *mineRig) func(*packet.PlayerAuthInput) { r.w.Container = &OpenContainer{}; return nil },
		"eating": func(r *mineRig) func(*packet.PlayerAuthInput) {
			r.w.Self.setSlotBorrow(slotBorrowAutoEat, true)
			return nil
		},
		"area mine": func(r *mineRig) func(*packet.PlayerAuthInput) { r.w.Self.setToolJob(toolJobMiner, true); return nil },
		"dead":      func(r *mineRig) func(*packet.PlayerAuthInput) { r.w.Self.Dead = true; return nil },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:stone"})
			r.do(".mark at 2 65 0")
			edit := setup(r)
			for range 30 {
				if out := r.step(edit); hasAction(out, protocol.PlayerActionStartBreak, bp(2, 65, 0)) {
					t.Fatal("started a break while the player or another job was busy")
				}
			}
			if r.w.Self.HeldSlot != 0 {
				t.Fatal("switched the slot while busy")
			}
		})
	}
}

func TestAutoMinePausesAfterThePlayerPicksASlotAndDoesNotSwitchBackOverIt(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:stone"})
	r.do(".mark at 2 65 0")
	r.run(3)
	r.m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, WindowID: protocol.WindowIDInventory, InventorySlot: 5, HotBarSlot: 5})
	for range 15 {
		if out := r.step(nil); hasAction(out, protocol.PlayerActionStartBreak, bp(2, 65, 0)) {
			t.Fatal("dug again right after the player chose a slot")
		}
	}
	r.run(80)
	if len(r.broken) != 1 {
		t.Fatalf("broken = %v", r.broken)
	}
	if r.w.Self.HeldSlot != 5 {
		t.Fatalf("held slot = %d, want the player's new choice 5", r.w.Self.HeldSlot)
	}
}

func TestAutoMineHoldsBackWhatItShouldNotBreakAndSaysWhy(t *testing.T) {
	at := bp(2, 65, 0)
	cases := []struct {
		name, block, why string
		around           map[protocol.BlockPos]string
		edit             func(*mineRig)
	}{
		{"lava", "minecraft:stone", "lava", map[protocol.BlockPos]string{bp(3, 65, 0): "minecraft:lava"}, nil},
		{"buried", "minecraft:stone", "covered", map[protocol.BlockPos]string{bp(3, 65, 0): "minecraft:dirt", bp(1, 65, 0): "minecraft:dirt", bp(2, 66, 0): "minecraft:dirt", bp(2, 64, 0): "minecraft:dirt", bp(2, 65, 1): "minecraft:dirt", bp(2, 65, -1): "minecraft:dirt"}, nil},
		{"weak tool", "minecraft:diamond_ore", "no tool", nil, func(r *mineRig) { r.w.Inventory[1] = item(2, 1) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			blocks := map[protocol.BlockPos]string{at: c.block}
			for p, n := range c.around {
				blocks[p] = n
			}
			r := newMineRig(t, blocks)
			if c.edit != nil {
				c.edit(r)
			}
			r.do(".mark at 2 65 0")
			r.run(60)
			state, why := r.am.cellState(miner.Pos{X: 2, Y: 65})
			if len(r.broken) != 0 || state != "held" || !strings.Contains(why, c.why) {
				t.Fatalf("broken=%v state=%q why=%q", r.broken, state, why)
			}
		})
	}
	t.Run("under the feet", func(t *testing.T) {
		r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 63, 0): "minecraft:stone"})
		r.do(".mark at 0 63 0")
		r.run(60)
		if len(r.broken) != 0 {
			t.Fatal("dug the floor away under the player")
		}
	})
	t.Run("lava with hazards ignored", func(t *testing.T) {
		r := newMineRig(t, map[protocol.BlockPos]string{at: "minecraft:stone", bp(3, 65, 0): "minecraft:lava"})
		r.am.hazards.Value = true
		r.do(".mark at 2 65 0")
		r.run(60)
		if len(r.broken) != 1 {
			t.Fatal("ignoring hazards must allow it")
		}
	})
}

func TestAutoMineRefusesToMarkStorageBedrockAndAir(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{
		bp(1, 65, 0): "minecraft:chest", bp(2, 65, 0): "minecraft:bedrock", bp(3, 65, 0): "minecraft:water", bp(1, 65, 1): "minecraft:mob_spawner", bp(1, 65, 2): "minecraft:blue_shulker_box",
	})
	for _, at := range []string{"1 65 0", "2 65 0", "3 65 0", "1 65 1", "1 65 2", "9 65 9"} {
		r.do(".mark at " + at)
		if len(r.am.marks) != 0 {
			t.Fatalf("marked %s", at)
		}
	}
	for _, kind := range []string{"chest", "bedrock", "water", "no_such_block"} {
		r.do(".mark type add " + kind)
		if r.am.types.Value != "" {
			t.Fatalf("type %s was accepted", kind)
		}
	}
	if r.am.Enabled() {
		t.Error("a refused pick must not switch the module on")
	}
}

func TestAutoMineTypesTakeEveryBlockOfTheKindIncludingDeepslateAndGlowingRedstone(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{
		bp(2, 65, 0): "minecraft:redstone_ore", bp(-2, 65, 0): "minecraft:lit_deepslate_redstone_ore", bp(0, 65, 2): "minecraft:stone", bp(0, 65, -2): "minecraft:iron_ore",
	})
	r.do(".mark type add redstone_ore")
	r.run(150)
	if len(r.broken) != 2 {
		t.Fatalf("broken = %v, want both redstone ores only", r.broken)
	}
	r.do(".mark type remove redstone_ore")
	if r.am.types.Value != "" || r.am.active() {
		t.Fatal("type not removed")
	}
}

func TestAutoMineDropsAMarkWhoseBlockChanged(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(7, 65, 0): "minecraft:diamond_ore"})
	r.do(".mark at 7 65 0")
	r.blocks[bp(7, 65, 0)] = "minecraft:gravel"
	r.eye = mgl32.Vec3{5.5, 64 + EyeHeight, 0.5}
	r.run(40)
	if len(r.broken) != 0 || len(r.am.marks) != 0 {
		t.Fatalf("broken=%v marks=%d", r.broken, len(r.am.marks))
	}
	if !strings.Contains(r.said(), "is now gravel") {
		t.Errorf("the player was not told: %s", r.said())
	}
}

func TestAutoMineLookingMarksTheBlockUnderTheCrosshairAndOreBehindWalls(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 6): "minecraft:stone", bp(0, 65, 9): "minecraft:diamond_ore"})
	r.w.Self.Yaw, r.w.Self.Pitch = 0, 0 // south
	r.do(".mark look")
	if r.am.marks[autoMineKey{0, miner.Pos{Y: 65, Z: 6}}] == nil || len(r.am.marks) != 1 {
		t.Fatalf("marks = %v", r.am.marks)
	}
	r.do(".mark look")
	if len(r.am.marks) != 0 {
		t.Fatal("looking again must unmark")
	}
	r.do(".mark ore")
	if r.am.marks[autoMineKey{0, miner.Pos{Y: 65, Z: 9}}] == nil {
		t.Fatalf("ore behind the wall not marked: %v", r.am.marks)
	}
	r.w.Self.Yaw = 180
	r.do(".mark look")
	if !strings.Contains(r.said(), "look at a block") {
		t.Error("looking at nothing must say so")
	}
	r.do(".mark undo")
	if len(r.am.marks) != 0 {
		t.Fatal("undo left the mark")
	}
}

func TestAutoMineTapMarksAndASecondTapUnmarks(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 9): "minecraft:stone"})
	tap := func() {
		r.step(func(p *packet.PlayerAuthInput) {
			injectBlockActions(p, protocol.PlayerBlockAction{Action: protocol.PlayerActionStartBreak, BlockPos: bp(0, 65, 9)})
		})
		r.run(6)
	}
	tap()
	if len(r.am.marks) != 0 {
		t.Fatal("a tap marked a block while tapping was off")
	}
	r.do(".mark tap on")
	tap() // the module is still off here: the manager's passive hook must see it
	if len(r.am.marks) != 1 || !r.am.Enabled() {
		t.Fatalf("marks=%d enabled=%v", len(r.am.marks), r.am.Enabled())
	}
	tap()
	if len(r.am.marks) != 0 {
		t.Fatal("second tap must unmark")
	}
}

func TestAutoMineVeinMarksTouchingBlocksUpToTheLimit(t *testing.T) {
	blocks := map[protocol.BlockPos]string{bp(0, 65, 20): "minecraft:coal_ore", bp(1, 66, 21): "minecraft:deepslate_coal_ore", bp(5, 65, 20): "minecraft:coal_ore"}
	r := newMineRig(t, blocks)
	r.do(".mark vein")
	if len(r.am.marks) != 2 {
		t.Fatalf("marked %d, want the two touching ores", len(r.am.marks))
	}
	big := map[protocol.BlockPos]string{}
	for x := int32(-6); x <= 6; x++ {
		for z := int32(10); z < 25; z++ {
			big[bp(x, 65, z)] = "minecraft:stone"
		}
	}
	r = newMineRig(t, big)
	r.do(".mark vein")
	if len(r.am.marks) != autoMineVeinMax {
		t.Fatalf("marked %d, want the limit %d", len(r.am.marks), autoMineVeinMax)
	}
}

func TestAutoMineStaysOffAfterThePlayerStopsItAndStopsTheBreakUnderWay(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:obsidian", bp(0, 65, 9): "minecraft:stone"})
	r.do(".mark at 2 65 0")
	r.run(20)
	if err := r.m.SetEnabled("automine", false); err != nil {
		t.Fatal(err)
	}
	r.run(2)
	if r.digging {
		t.Fatal("the server still thinks the player is digging")
	}
	r.do(".mark at 0 65 9")
	if r.am.Enabled() || len(r.am.marks) != 2 {
		t.Fatalf("enabled=%v marks=%d, want the pick kept and the module still off", r.am.Enabled(), len(r.am.marks))
	}
}

func TestAutoMineSavesMarksPerWorldAndKeepsAnUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 9): "minecraft:stone", bp(0, 65, 8): "minecraft:iron_ore"})
	r.am.setConfigDir(dir)
	r.am.SetTarget("realm-1")
	r.do(".mark at 0 65 9")
	r.do(".mark at 0 65 8")

	again := NewAutoMine()
	again.setConfigDir(dir)
	again.SetTarget("realm-1")
	if len(again.marks) != 2 || again.marks[autoMineKey{0, miner.Pos{Y: 65, Z: 8}}].kind != "iron_ore" {
		t.Fatalf("loaded %v", again.marks)
	}
	again.SetTarget("realm-2")
	if len(again.marks) != 0 {
		t.Fatal("marks leaked into another world")
	}
	path := filepath.Join(dir, "automine_realm-3.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.am.SetTarget("realm-3")
	r.do(".mark at 0 65 9")
	if raw, _ := os.ReadFile(path + ".bad"); string(raw) != "{broken" {
		t.Fatalf("the unreadable file was not kept: %q", raw)
	}
}

func TestAutoMineStopsAtTheMarkLimit(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 9): "minecraft:stone"})
	for i := range autoMineMaxMarks {
		r.am.marks[autoMineKey{1, miner.Pos{X: int32(i)}}] = &autoMineMark{kind: "stone", seq: i + 1}
	}
	r.do(".mark at 0 65 9")
	if len(r.am.marks) != autoMineMaxMarks || !strings.Contains(r.said(), "the most there can be") {
		t.Fatalf("marks=%d said=%s", len(r.am.marks), r.said())
	}
}

func TestAutoMineSurvivesDimensionChangeAndDeath(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(2, 65, 0): "minecraft:obsidian"})
	r.do(".mark at 2 65 0")
	r.run(20)
	r.m.HandleServer(&packet.ChangeDimension{Dimension: 1})
	r.run(60)
	if len(r.broken) != 0 || len(r.am.marks) != 1 {
		t.Fatalf("a mark of the Overworld was dug in the Nether: broken=%v marks=%d", r.broken, len(r.am.marks))
	}
	r.m.HandleServer(&packet.ChangeDimension{Dimension: 0})
	r.m.HandleServer(&packet.Respawn{State: packet.RespawnStateReadyToSpawn})
	r.w.Self.Dead = false
	r.run(300)
	if len(r.broken) != 1 {
		t.Fatalf("broken = %v after coming back", r.broken)
	}
}

func TestAutoMineOutlinesFollowTheStateAndAreRemoved(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 9): "minecraft:stone", bp(2, 65, 0): "minecraft:stone", bp(3, 65, 0): "minecraft:lava"})
	r.do(".mark at 0 65 9")
	r.do(".mark at 2 65 0")
	r.run(3)
	for range 4 {
		_ = r.am.OnTick(r.ctx, r.w)
	}
	colours := map[any]int{}
	labels := 0
	for _, s := range r.am.shapes {
		colours[s.col]++
		if strings.Contains(s.text, "lava") {
			labels++
		}
	}
	if colours[autoMineWaiting] == 0 || colours[autoMineHeld] == 0 || labels != 1 {
		t.Fatalf("shapes = %+v", r.am.shapes)
	}
	if err := r.m.SetEnabled("automine", false); err != nil {
		t.Fatal(err)
	}
	if len(r.am.shapes) != 0 {
		t.Fatal("outlines left behind after switching off")
	}
}

func TestAutoMineViewListsMarksNearbyKindsAndTheLayer(t *testing.T) {
	r := newMineRig(t, map[protocol.BlockPos]string{bp(0, 65, 9): "minecraft:stone", bp(2, 64, 0): "minecraft:diamond_ore", bp(3, 64, 0): "minecraft:dirt", bp(4, 64, 0): "minecraft:dirt", bp(1, 64, 1): "minecraft:chest"})
	r.am.stopped = true // leave the blocks where they are
	r.do(".mark at 0 65 9")
	r.do(".mark at 2 64 0")
	r.am.marks[autoMineKey{1, miner.Pos{X: 1}}] = &autoMineMark{kind: "stone", seq: 9}
	v, err := r.m.AutoMine(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Marks) != 2 || v.Marks[0].Block != "diamond_ore" || v.Other != 1 {
		t.Fatalf("marks = %+v other=%d", v.Marks, v.Other)
	}
	if v.Nearby[0].Block != "diamond_ore" {
		t.Errorf("ores must come first: %+v", v.Nearby)
	}
	for _, n := range v.Nearby {
		if n.Block == "chest" || n.Block == "air" {
			t.Errorf("%s cannot be mined and must not be offered", n.Block)
		}
	}
	l := v.Layer
	if l.Size != 17 || len(l.Cells) != 17*17 || l.Y != 64 {
		t.Fatalf("layer = %+v", l)
	}
	if i := l.Cells[int(0-l.Z)*l.Size+int(2-l.X)]; l.Names[i] != "minecraft:diamond_ore" {
		t.Errorf("cell at 2 64 0 is %s", l.Names[i])
	}
	if up, _ := r.m.AutoMine(1); up.Layer.Y != 65 {
		t.Errorf("one up is y %d", up.Layer.Y)
	}
}

// A long walk through scattered marks with jumps, lag and refusals: nothing may be left standing.
func TestAutoMineLeavesNothingBehindOnALongWalk(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	blocks := map[protocol.BlockPos]string{}
	kinds := []string{"minecraft:stone", "minecraft:deepslate", "minecraft:iron_ore", "minecraft:dirt", "minecraft:gravel", "minecraft:oak_log"}
	r := newMineRig(t, blocks)
	for x := int32(-20); x <= 60; x++ {
		blocks[bp(x, 63, 0)] = "minecraft:bedrock"
	}
	for len(r.am.marks) < 200 {
		p := bp(rng.Int31n(50), 64+rng.Int31n(4), []int32{-3, -2, -1, 1, 2, 3}[rng.Intn(6)])
		if _, taken := blocks[p]; taken {
			continue
		}
		blocks[p] = kinds[rng.Intn(len(kinds))]
		r.refuse[p] = rng.Intn(5) / 3
		r.do(fmt.Sprintf(".mark at %d %d %d", p[0], p[1], p[2]))
	}
	for pass := 0; pass < 6 && len(r.am.marks) > 0; pass++ {
		for x := float32(-3); x < 53; x += 0.02 {
			r.lag = 1 + rng.Intn(7)
			r.eye[0] = x
			r.air = rng.Intn(4) == 0
			r.step(nil)
		}
	}
	if n := len(r.am.marks); n != 0 {
		for k, mk := range r.am.marks {
			t.Logf("left: %v %s", k.Pos, mk.kind)
		}
		t.Fatalf("%d of 200 marked blocks left standing", n)
	}
	if r.early != 0 {
		t.Fatalf("%d breaks came early", r.early)
	}
}

func TestAutoMineCountsABlockTheServerFinishesBeforeItsOwnCount(t *testing.T) {
	at := bp(2, 65, 0)
	r := newMineRig(t, map[protocol.BlockPos]string{at: "minecraft:stone"})
	r.do(".mark at 2 65 0")
	for range 30 {
		if r.step(nil); r.am.breaker.active {
			break
		}
	}
	if !r.am.breaker.active {
		t.Fatal("never started digging")
	}
	r.blocks[at] = "minecraft:air"
	for range 2 { // BDS says it twice
		r.m.HandleServer(&packet.UpdateBlock{Position: at, NewBlockRuntimeID: mcstructure.HashBlockState("minecraft:air", nil)})
	}
	r.run(20)
	if len(r.am.marks) != 0 || r.am.mined != 1 {
		t.Fatalf("marks=%d mined=%d, want the block counted once", len(r.am.marks), r.am.mined)
	}
}

func TestAutoMineStartsTheBlockAheadOfAWalkingPlayer(t *testing.T) {
	ahead, behind := bp(4, 65, 2), bp(0, 65, 2)
	r := newMineRig(t, map[protocol.BlockPos]string{ahead: "minecraft:iron_ore", behind: "minecraft:iron_ore", bp(4, 65, 40): "minecraft:stone"})
	r.w.Inventory[1] = item(2, 1) // the slow stone pickaxe: there is time for one of them, if it is started first
	walk := func() { r.eye[0] += 0.216; r.step(nil) }
	r.do(".mark at 4 65 40") // out of reach: Auto Mine is on and sees the player walk
	walk()
	walk()
	r.do(".mark at 4 65 2")
	r.do(".mark at 0 65 2")
	for range 60 {
		walk()
	}
	if len(r.broken) != 1 || r.broken[0] != ahead {
		t.Fatalf("broke %v in passing, want the block ahead: the one behind leaves reach first", r.broken)
	}
	r.eye = mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	r.run(60)
	if len(r.broken) != 2 || len(r.am.marks) != 1 {
		t.Fatalf("broke %v, want the other one too once the player is back", r.broken)
	}
}
