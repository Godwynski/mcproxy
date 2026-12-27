package hack

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/mcstructure"
)

// ghostGame is a session whose game knows the see-through blocks. The player stands at 0.5 64 0.5.
type ghostGame struct {
	*testing.T
	m    *Manager
	ctx  *fakeCtx
	w    *World
	grid *builderWorldGrid
}

func newGhostGame(t *testing.T) ghostGame {
	t.Helper()
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	w.allowGhosts(true)
	return ghostGame{t, NewManager(ctx, w, "", nil), ctx, w, grid}
}

func (g ghostGame) ticks(n int) {
	for range n {
		g.m.tickOnce()
	}
}

// screen is what the game shows at pos: the last block it was sent.
func (g ghostGame) screen(pos mcstructure.Pos) uint32 {
	got, _ := sentBlocks(g.ctx)
	if id, ok := got[pos]; ok {
		return id
	}
	real, _ := g.w.BlockIDAt(pos.X, pos.Y, pos.Z)
	return real
}

func (g ghostGame) wantScreen(when string, pos mcstructure.Pos, id uint32) {
	g.Helper()
	if got := g.screen(pos); got != id {
		g.Fatalf("%s: the game shows %d at %v, want %d", when, got, pos, id)
	}
}

// fromServer passes a server packet through the way a session does.
func (g ghostGame) fromServer(pk packet.Packet) {
	g.Helper()
	if ub, ok := pk.(*packet.UpdateBlock); ok {
		g.grid.blocks[cellOf(ub.Position)] = ub.NewBlockRuntimeID
	}
	out, drop := g.m.HandleServer(pk)
	if drop {
		g.Fatalf("%T was dropped", pk)
	}
	_ = g.ctx.SendToClient(out)
}

func at(x, y, z int32) mcstructure.Pos { return mcstructure.Pos{X: x, Y: y, Z: z} }

func TestGhostsShowTheNearestCellsOnly(t *testing.T) {
	g := newGhostGame(t)
	var cells []ghostCell
	for x := int32(-20); x <= 20; x++ {
		for z := int32(-20); z <= 20; z++ {
			cells = append(cells, ghostCell{at(x, 64, z), clientpack.GhostPlace})
		}
	}
	cells = append(cells, ghostCell{at(40, 64, 0), clientpack.GhostPlace})
	if !g.w.showGhosts("test", cells) {
		t.Fatal("refused")
	}
	g.ticks(1)
	got, n := sentBlocks(g.ctx)
	if n != ghostLimit || len(got) != ghostLimit {
		t.Fatalf("%d updates for %d cells, want %d", n, len(got), ghostLimit)
	}
	g.wantScreen("in the body", at(0, 64, 0), builderAirHash)
	g.wantScreen("next to it", at(3, 64, 0), clientpack.GhostPlace.ID())
	g.wantScreen("over the limit", at(20, 64, 20), builderAirHash)
	g.wantScreen("too far", at(40, 64, 0), builderAirHash)
	if real, _ := g.w.BlockIDAt(3, 64, 0); real != builderAirHash {
		t.Fatalf("the proxy's world holds %d where the ghost is", real)
	}

	g.ticks(20)
	if _, again := sentBlocks(g.ctx); again != n {
		t.Fatalf("%d more updates while nothing changed", again-n)
	}

	g.w.Self.Pos = mgl32.Vec3{3.5, 64 + EyeHeight, 0.5} // step into one
	g.ticks(1)
	g.wantScreen("walked into", at(3, 64, 0), builderAirHash)
	g.ticks(ghostCadence)
	g.wantScreen("left behind", at(0, 64, 0), clientpack.GhostPlace.ID())

	g.w.clearGhosts("test")
	g.ticks(1)
	got, _ = sentBlocks(g.ctx)
	for pos, id := range got {
		if id != builderAirHash {
			t.Fatalf("%v still shows %d after the preview ended", pos, id)
		}
	}
}

// A ghost cannot be clicked or stood on, so a real block must be back before the player gets to it.
func TestGhostOverARealBlockGivesWayToThePlayer(t *testing.T) {
	g := newGhostGame(t)
	far, near := at(15, 64, 0), at(5, 64, 0)
	stone := g.grid.set(15, 64, 0, "minecraft:stone", nil)
	g.grid.set(5, 64, 0, "minecraft:stone", nil)
	g.w.showGhosts("test", []ghostCell{{far, clientpack.GhostWrong}, {near, clientpack.GhostClear}, {at(16, 64, 0), clientpack.GhostClear}})
	g.ticks(1)
	g.wantScreen("far", far, clientpack.GhostWrong.ID())
	g.wantScreen("near", near, stone)
	g.wantScreen("nothing to clear", at(16, 64, 0), builderAirHash)
	g.w.Self.Pos = mgl32.Vec3{6, 64 + EyeHeight, 0.5}
	g.ticks(1)
	g.wantScreen("came closer", far, stone)
}

func TestGhostGivesWayToWhatTheServerSends(t *testing.T) {
	g := newGhostGame(t)
	cell, other := at(5, 64, 0), at(5, 65, 0)
	g.w.showGhosts("test", []ghostCell{{cell, clientpack.GhostPlace}, {other, clientpack.GhostPlace}})
	g.ticks(1)
	stone := mcstructure.HashBlockState("minecraft:stone", nil)
	g.fromServer(&packet.UpdateBlock{Position: protocol.BlockPos{5, 64, 0}, NewBlockRuntimeID: stone})
	g.ticks(12)
	g.wantScreen("built", cell, stone)
	g.wantScreen("not built", other, clientpack.GhostPlace.ID())

	g.fromServer(&packet.UpdateSubChunkBlocks{Blocks: []protocol.BlockChangeEntry{{BlockPos: protocol.BlockPos{5, 65, 0}, BlockRuntimeID: builderAirHash}}})
	_ = g.ctx.SendToClient(&packet.UpdateBlock{Position: protocol.BlockPos{5, 65, 0}, NewBlockRuntimeID: builderAirHash})
	g.ticks(ghostSettle + ghostCadence)
	g.wantScreen("air sent again", other, clientpack.GhostPlace.ID())
}

func TestGhostsComeBackAfterTheirChunkIsSentAgain(t *testing.T) {
	cell, elsewhere := at(5, 64, 0), at(-5, 64, 0)
	center := protocol.SubChunkPos{1, 4, 1}
	for name, send := range map[string]func(g ghostGame){
		"column": func(g ghostGame) { g.fromServer(&packet.LevelChunk{Position: protocol.ChunkPos{0, 0}}) },
		"part": func(g ghostGame) {
			g.fromServer(&packet.SubChunk{Position: center, SubChunkEntries: []protocol.SubChunkEntry{{Offset: protocol.SubChunkOffset{-1, 0, -1}}}})
		},
		"part from the proxy": func(g ghostGame) {
			g.m.GhostsCovered(&packet.SubChunk{Position: center, SubChunkEntries: []protocol.SubChunkEntry{{Offset: protocol.SubChunkOffset{-1, 0, -1}}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGhostGame(t)
			g.w.showGhosts("test", []ghostCell{{cell, clientpack.GhostPlace}, {elsewhere, clientpack.GhostPlace}})
			g.ticks(ghostCadence)
			send(g)
			g.ctx.toClient = nil
			g.ticks(1)
			if got, _ := sentBlocks(g.ctx); len(got) != 0 {
				t.Fatalf("drawn while the chunk may still be on its way: %v", got)
			}
			g.ticks(ghostSettle + ghostCadence)
			if got, n := sentBlocks(g.ctx); n != 1 || got[cell] != clientpack.GhostPlace.ID() {
				t.Fatalf("drawn again: %v", got)
			}
		})
	}
}

func TestGhostsEndWithTheSettingAndTheDimension(t *testing.T) {
	g := newGhostGame(t)
	cells := []ghostCell{{at(5, 64, 0), clientpack.GhostPlace}}
	g.w.showGhosts("test", cells)
	g.ticks(1)
	g.w.allowGhosts(false)
	g.ticks(1)
	g.wantScreen("switched off", cells[0].pos, builderAirHash)
	if g.w.showGhosts("test", cells) {
		t.Fatal("still says it can show ghosts")
	}
	g.w.allowGhosts(true)
	g.w.showGhosts("test", cells)
	g.ticks(1)
	g.wantScreen("on again", cells[0].pos, clientpack.GhostPlace.ID())

	g.fromServer(&packet.ChangeDimension{Dimension: 1})
	g.ctx.toClient = nil
	g.ticks(10)
	if _, n := sentBlocks(g.ctx); n != 0 {
		t.Fatalf("%d blocks of the old dimension sent to the new one", n)
	}
}

func TestNoGhostsInAGameThatDoesNotKnowThem(t *testing.T) {
	w, _ := builderTestWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", nil)
	if w.showGhosts("test", []ghostCell{{at(5, 64, 0), clientpack.GhostPlace}}) {
		t.Fatal("accepted")
	}
	for range 8 {
		m.tickOnce()
	}
	if len(ctx.toClient) != 0 {
		t.Fatalf("sent %v", ctx.toClient)
	}
}

func useOn(pos mcstructure.Pos, face int32, block uint32, held protocol.ItemInstance) protocol.UseItemTransactionData {
	return protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock, BlockRuntimeID: block,
		BlockPosition: protocol.BlockPos{pos.X, pos.Y, pos.Z}, BlockFace: face, HeldItem: held}
}

// guarded is a game with a ghost over air next to a stone block, and a red one over stone far away.
func guarded(t *testing.T) (g ghostGame, air, wrong mcstructure.Pos, stone uint32) {
	g = newGhostGame(t)
	air, wrong = at(5, 64, 0), at(15, 64, 0)
	stone = g.grid.set(15, 64, 0, "minecraft:stone", nil)
	g.grid.set(6, 64, 0, "minecraft:stone", nil)
	g.w.showGhosts("test", []ghostCell{{air, clientpack.GhostPlace}, {wrong, clientpack.GhostWrong}})
	g.ticks(1)
	g.w.Inventory[0] = item(10, 5)
	g.ctx.toClient = nil
	return g, air, wrong, stone
}

func TestClickOnAGhostNeverReachesTheServer(t *testing.T) {
	ghost := clientpack.GhostPlace.ID()
	g, air, wrong, stone := guarded(t)

	click := useOn(air, 5, ghost, item(10, 5))
	if _, drop := g.m.HandleClient(&packet.InventoryTransaction{TransactionData: &click}); !drop {
		t.Fatal("a click on a ghost over air went on")
	}
	// The game may have put its block there already: it hears what is true, and what the player still holds.
	got, _ := sentBlocks(g.ctx)
	slots := sentTo[*packet.InventorySlot](g.ctx.toClient)
	if got[air] != ghost || got[at(6, 64, 0)] != stone || len(slots) != 1 || slots[0].NewItem.Stack.Count != 5 {
		t.Fatalf("put right with %v and %v", got, slots)
	}

	click = useOn(wrong, 1, clientpack.GhostWrong.ID(), item(10, 5))
	click.HeldItem.Stack.BlockRuntimeID = int32(ghost)
	if _, drop := g.m.HandleClient(&packet.InventoryTransaction{TransactionData: &click}); drop {
		t.Fatal("a click on a real block was lost")
	}
	if click.BlockRuntimeID != stone || click.HeldItem.Stack.BlockRuntimeID != 0 {
		t.Fatalf("the server would hear of %d with %d in hand", click.BlockRuntimeID, click.HeldItem.Stack.BlockRuntimeID)
	}

	eat := protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir, BlockRuntimeID: ghost, HeldItem: item(17, 1)}
	if _, drop := g.m.HandleClient(&packet.InventoryTransaction{TransactionData: &eat}); drop || eat.BlockRuntimeID != 0 {
		t.Fatalf("using an item in the air: dropped %v, block %d", drop, eat.BlockRuntimeID)
	}
}

func TestInputLosesOnlyWhatIsAboutAGhost(t *testing.T) {
	g, air, wrong, stone := guarded(t)
	pos := protocol.BlockPos{air.X, air.Y, air.Z}
	in := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount), Position: g.w.Self.Pos,
		ItemInteractionData: protocol.Option(useOn(air, 1, clientpack.GhostPlace.ID(), item(10, 5))),
		BlockActions: protocol.Option([]protocol.PlayerBlockAction{
			{Action: protocol.PlayerActionStartBreak, BlockPos: pos},
			{Action: protocol.PlayerActionAbortBreak, BlockPos: pos},
			{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{6, 64, 0}},
		})}
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	in.InputData.Set(packet.InputFlagPerformBlockActions)
	in.InputData.Set(packet.InputFlagSprinting)
	if _, drop := g.m.HandleClient(in); drop {
		t.Fatal("the movement was lost")
	}
	if _, has := in.ItemInteractionData.Value(); has || in.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatal("the click is still in the input")
	}
	left, _ := in.BlockActions.Value()
	if len(left) != 2 || left[0].Action != protocol.PlayerActionAbortBreak || left[1].BlockPos.X() != 6 || !in.InputData.Load(packet.InputFlagPerformBlockActions) {
		t.Fatalf("block actions left: %+v", left)
	}
	if !in.InputData.Load(packet.InputFlagSprinting) {
		t.Fatal("another flag was lost")
	}

	in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionPredictDestroyBlock, BlockPos: pos}})
	in.ItemInteractionData = protocol.Option(useOn(wrong, 1, clientpack.GhostWrong.ID(), item(10, 5)))
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	g.m.HandleClient(in)
	if _, has := in.BlockActions.Value(); has || in.InputData.Load(packet.InputFlagPerformBlockActions) {
		t.Fatal("an empty list of block actions is still announced")
	}
	if use, _ := in.ItemInteractionData.Value(); use.BlockRuntimeID != stone {
		t.Fatalf("the click names %d, want the real block", use.BlockRuntimeID)
	}
}

func TestOtherPacketsAboutAGhostAreStopped(t *testing.T) {
	g, air, wrong, _ := guarded(t)
	overAir, overStone := protocol.BlockPos{air.X, air.Y, air.Z}, protocol.BlockPos{wrong.X, wrong.Y, wrong.Z}
	for _, c := range []struct {
		pk   packet.Packet
		drop bool
	}{
		{&packet.PlayerAction{ActionType: protocol.PlayerActionStartBreak, BlockPosition: overAir}, true},
		{&packet.PlayerAction{ActionType: protocol.PlayerActionAbortBreak, BlockPosition: overAir}, false},
		{&packet.PlayerAction{ActionType: protocol.PlayerActionStartItemUseOn, BlockPosition: protocol.BlockPos{6, 64, 0}, ResultPosition: overAir}, false},
		{&packet.PlayerAction{ActionType: protocol.PlayerActionStartBreak, BlockPosition: overStone}, false},
		{&packet.BlockPickRequest{Position: overAir}, true},
		{&packet.BlockPickRequest{Position: overStone}, false},
		{&packet.LevelSoundEvent{SoundType: "hit", ExtraData: int32(clientpack.GhostPlace.ID())}, true},
		{&packet.LevelSoundEvent{SoundType: "hit", ExtraData: int32(builderAirHash)}, false},
	} {
		if _, drop := g.m.HandleClient(c.pk); drop != c.drop {
			t.Errorf("%T %+v: dropped %v, want %v", c.pk, c.pk, drop, c.drop)
		}
	}
	held := &packet.MobEquipment{NewItem: item(10, 5)}
	held.NewItem.Stack.BlockRuntimeID = int32(clientpack.GhostClear.ID())
	if _, drop := g.m.HandleClient(held); drop || held.NewItem.Stack.BlockRuntimeID != 0 {
		t.Errorf("held item: dropped %v, block %d", drop, held.NewItem.Stack.BlockRuntimeID)
	}
	// Switched off, a click that was already on its way must be caught too.
	g.w.allowGhosts(false)
	g.ticks(1)
	late := useOn(air, 1, clientpack.GhostPlace.ID(), item(10, 5))
	if _, drop := g.m.HandleClient(&packet.InventoryTransaction{TransactionData: &late}); !drop {
		t.Error("a late click went on")
	}
}

// The game shows a block the moment the player puts it down, long before the server says so.
func TestBuildingByHandIntoAGhost(t *testing.T) {
	for _, stillPlanned := range []bool{true, false} {
		t.Run(fmt.Sprintf("still planned %v", stillPlanned), func(t *testing.T) {
			g, air, _, stone := guarded(t)
			click := useOn(at(6, 64, 0), 4, stone, item(10, 5)) // west face: into the ghost
			if _, drop := g.m.HandleClient(&packet.InventoryTransaction{TransactionData: &click}); drop {
				t.Fatal("the player cannot build there")
			}
			if !stillPlanned {
				g.w.clearGhosts("test")
			}
			g.ticks(ghostPlacing - 1)
			if got, _ := sentBlocks(g.ctx); got[air] != 0 {
				t.Fatalf("%d was drawn over the player's new block", got[air])
			}
			g.ticks(1 + ghostCadence) // no answer: the server did not take it
			want := builderAirHash
			if stillPlanned {
				want = clientpack.GhostPlace.ID()
			}
			g.wantScreen("not confirmed", air, want)
		})
	}
}

func ghostJob(t *testing.T) (ghostGame, *AutoBuilder) {
	t.Helper()
	m, ctx, w, grid := peekJob(t, 4, 1, 1, map[[3]int32]int32{{0, 0, 0}: 1, {1, 0, 0}: 1, {2, 0, 0}: 0, {3, 0, 0}: 1},
		mcstructure.Pos{X: 14, Y: 64, Z: 0})
	mod, _ := m.Module("autobuilder")
	g := ghostGame{t, m, ctx, w, grid}
	g.grid.set(15, 64, 0, "minecraft:dirt", nil)
	g.grid.set(16, 64, 0, "minecraft:dirt", nil)
	g.grid.set(17, 64, 0, "minecraft:cobblestone", nil)
	w.allowGhosts(true)
	return g, mod.(*AutoBuilder)
}

func (g ghostGame) control(action string) {
	g.Helper()
	if err := g.m.BuilderControl(BuilderCommand{Action: action}); err != nil {
		g.Fatalf("%s: %v", action, err)
	}
}

func TestAutoBuildPreviewShowsGhosts(t *testing.T) {
	g, b := ghostJob(t)
	dirt, _ := g.w.BlockIDAt(15, 64, 0)
	cobble, _ := g.w.BlockIDAt(17, 64, 0)
	g.control("preview")
	g.ticks(ghostCadence)
	g.wantScreen("to place", at(14, 64, 0), clientpack.GhostPlace.ID())
	g.wantScreen("wrong block", at(15, 64, 0), clientpack.GhostWrong.ID())
	g.wantScreen("the job leaves terrain alone", at(16, 64, 0), dirt)
	g.wantScreen("done", at(17, 64, 0), cobble)
	if len(sentTo[*packet.PrimitiveShapes](g.ctx.toClient)) == 0 {
		t.Fatal("the outlines are gone")
	}

	b.job.Config.Terrain = true
	g.ticks(12)
	g.wantScreen("to clear", at(16, 64, 0), clientpack.GhostClear.ID())

	g.control("peek_solid") // draws real-looking blocks instead
	g.ticks(12)
	g.wantScreen("solid preview", at(14, 64, 0), cobble)
	g.wantScreen("solid preview, cleared", at(16, 64, 0), builderAirHash)
	g.control("peek_solid")
	g.ticks(12)
	g.wantScreen("ghosts again", at(14, 64, 0), clientpack.GhostPlace.ID())

	if err := g.m.SetEnabled("autobuilder", false); err != nil {
		t.Fatal(err)
	}
	g.ticks(1)
	g.wantScreen("stopped", at(14, 64, 0), builderAirHash)
	g.wantScreen("stopped", at(15, 64, 0), dirt)
	g.wantScreen("stopped", at(16, 64, 0), dirt)
}

func TestAutoBuildWithoutGhostsDrawsNoBlocks(t *testing.T) {
	g, _ := ghostJob(t)
	g.w.allowGhosts(false)
	g.control("preview")
	g.ticks(12)
	if _, n := sentBlocks(g.ctx); n != 0 {
		t.Fatalf("%d blocks drawn with the setting off", n)
	}
	if len(sentTo[*packet.PrimitiveShapes](g.ctx.toClient)) == 0 {
		t.Fatal("the outlines are gone")
	}
}

func TestGameLookSwitchesTheGhosts(t *testing.T) {
	pack := wholeLook
	pack.Ghosts = true
	m, ctx, w := NewGameLook(), &fakeCtx{}, testWorld()
	if m.options().Ghosts {
		t.Fatal("on without being asked for")
	}
	_ = m.ghosts.Set("on")
	m.SetPack(wholeLook, "", nil) // switched on after the join
	if err := m.OnEnable(ctx, w); err != nil || w.ghosts.on {
		t.Fatalf("on without its pictures (%v)", err)
	}
	if !slices.Equal(ctx.said, []string{"Game Look: leave and rejoin to apply."}) {
		t.Fatalf("said %q", ctx.said)
	}

	m, ctx, w = NewGameLook(), &fakeCtx{}, testWorld()
	_ = m.ghosts.Set("on")
	m.SetPack(pack, "", nil)
	if err := m.OnEnable(ctx, w); err != nil || !w.ghosts.on || len(ctx.said) != 0 {
		t.Fatalf("on %v, said %q, %v", w.ghosts.on, ctx.said, err)
	}
	_ = m.ghosts.Set("off")
	if _ = m.OnTick(ctx, w); w.ghosts.on {
		t.Fatal("still on after the setting went off")
	}
	_ = m.ghosts.Set("on")
	_ = m.OnTick(ctx, w)
	if _ = m.OnDisable(ctx, w); w.ghosts.on {
		t.Fatal("still on after the module went off")
	}

	m, ctx, w = NewGameLook(), &fakeCtx{}, testWorld()
	_ = m.ghosts.Set("on")
	m.SetPack(pack, "", nil)
	m.SetNoGhosts(errors.New("this server is special"))
	if err := m.OnEnable(ctx, w); err != nil || w.ghosts.on {
		t.Fatalf("on in a world without the blocks (%v)", err)
	}
	if !slices.Equal(ctx.said, []string{"The see-through building preview is not available here: this server is special."}) {
		t.Fatalf("said %q", ctx.said)
	}
}
