package hack

import (
	"cmp"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/mcstructure"
)

// See-through blocks in the player's own game, for any building preview. The server never hears of them and
// the proxy's own picture of the world never holds them.

// ghostCell is one cell of a preview.
type ghostCell struct {
	pos  mcstructure.Pos
	kind clientpack.Ghost
}

const (
	ghostDist  = 32
	ghostLimit = 1000
	// A ghost has nothing to click or to bump into, so a real block is only covered while it is out of reach.
	// It is back at ghostUncover, with room for a tick of fast flight.
	ghostCover, ghostUncover = 12, 10

	ghostCadence = 4  // ticks between two looks at the whole preview
	ghostSettle  = 2  // ticks a server packet gets to reach the game first
	ghostPlacing = 40 // ticks a block the player just put down gets to be confirmed
)

// ghostState is the one owner of the ghosts in the game.
type ghostState struct {
	known  bool // the game was told about the blocks on this join
	on     bool // and the player wants them
	wanted map[string][]ghostCell
	shown  map[mcstructure.Pos]shownGhost
	held   map[mcstructure.Pos]heldGhost // cells to leave alone for a moment
	cols   map[[2]int32]int              // chunk columns to leave alone until this tick
	tick   int
	dirty  bool
}

type shownGhost struct{ ghost, real uint32 }

type heldGhost struct {
	until   int
	covered bool // the game may still have a ghost here
}

// allowGhosts says whether the player wants ghosts. Only call it with true if the game knows the blocks.
func (w *World) allowGhosts(on bool) {
	g := &w.ghosts
	g.dirty = g.dirty || g.on != on
	g.on, g.known = on, g.known || on
}

// showGhosts makes cells the preview of owner, in place of its last one. They are drawn at the end of the tick,
// the nearest first, and follow the player until clearGhosts. It returns false when this game has no ghosts.
// The caller must not change cells afterwards. A change of dimension drops the preview.
func (w *World) showGhosts(owner string, cells []ghostCell) bool {
	g := &w.ghosts
	if !g.on {
		w.clearGhosts(owner)
		return false
	}
	if slices.Equal(g.wanted[owner], cells) {
		return true
	}
	if g.wanted == nil {
		g.wanted = map[string][]ghostCell{}
	}
	g.wanted[owner], g.dirty = cells, true
	return true
}

// clearGhosts takes the preview of owner away at the end of the tick.
func (w *World) clearGhosts(owner string) {
	g := &w.ghosts
	if _, has := g.wanted[owner]; has {
		delete(g.wanted, owner)
		g.dirty = true
	}
}

// hideGhosts takes the preview of owner away at once, for a caller that draws its own blocks there.
func (w *World) hideGhosts(ctx Ctx, owner string) error {
	w.clearGhosts(owner)
	for pos, h := range w.ghosts.held {
		h.until = w.ghosts.tick
		w.ghosts.held[pos] = h
	}
	return w.drawGhosts(ctx)
}

func (w *World) tickGhosts(ctx Ctx) error {
	g := &w.ghosts
	if !g.known {
		return nil
	}
	g.tick++
	for pos, s := range g.shown {
		if w.ghostInTheWay(pos, s.real != builderAirHash, true) {
			if err := w.uncover(ctx, pos); err != nil {
				return err
			}
		}
	}
	if !g.dirty && g.tick%ghostCadence != 0 {
		return nil
	}
	return w.drawGhosts(ctx)
}

// drawGhosts makes the game show the wanted cells and nothing else.
func (w *World) drawGhosts(ctx Ctx) error {
	g := &w.ghosts
	if !g.known || len(g.wanted)+len(g.shown)+len(g.held)+len(g.cols) == 0 {
		g.dirty = false
		return nil
	}
	for col, until := range g.cols {
		if g.tick >= until {
			delete(g.cols, col)
		}
	}
	want := w.pickGhosts()
	for pos, h := range g.held {
		if g.tick < h.until {
			continue
		}
		if _, again := want[pos]; h.covered && !again {
			if real, ok := w.realBlock(pos); ok {
				if err := sendBlock(ctx, pos, real); err != nil {
					return err
				}
			}
		}
		delete(g.held, pos)
	}
	for pos := range g.shown {
		if _, keep := want[pos]; !keep {
			if err := w.uncover(ctx, pos); err != nil {
				return err
			}
		}
	}
	if g.shown == nil {
		g.shown = map[mcstructure.Pos]shownGhost{}
	}
	for pos, s := range want {
		if g.shown[pos].ghost != s.ghost {
			if err := sendBlock(ctx, pos, s.ghost); err != nil {
				return err
			}
		}
		g.shown[pos] = s
	}
	g.dirty = false
	return nil
}

// pickGhosts chooses the nearest wanted cells that may show a ghost now.
func (w *World) pickGhosts() map[mcstructure.Pos]shownGhost {
	g := &w.ghosts
	if !g.on {
		return nil
	}
	type pick struct {
		pos  mcstructure.Pos
		dist float32
		shownGhost
	}
	var picks []pick
	for _, cells := range g.wanted {
		for _, c := range cells {
			dist := w.ghostDistance(c.pos)
			if dist > ghostDist || g.tick < g.held[c.pos].until || g.tick < g.cols[columnOf(c.pos)] {
				continue
			}
			real, ok := w.realBlock(c.pos)
			_, shown := g.shown[c.pos]
			if !ok || real == builderAirHash && c.kind != clientpack.GhostPlace {
				continue // nothing there to take away any more
			}
			if !w.ghostInTheWay(c.pos, real != builderAirHash, shown) {
				picks = append(picks, pick{c.pos, dist, shownGhost{c.kind.ID(), real}})
			}
		}
	}
	slices.SortFunc(picks, func(a, b pick) int {
		return cmp.Or(cmp.Compare(a.dist, b.dist), cmp.Compare(a.pos.X, b.pos.X), cmp.Compare(a.pos.Y, b.pos.Y),
			cmp.Compare(a.pos.Z, b.pos.Z), cmp.Compare(b.ghost, a.ghost))
	})
	out := map[mcstructure.Pos]shownGhost{}
	for _, p := range picks {
		if _, twice := out[p.pos]; !twice {
			out[p.pos] = p.shownGhost
		}
		if len(out) == ghostLimit {
			break
		}
	}
	return out
}

// ghostInTheWay reports whether a ghost must not be at pos: in the player's body, or over a real block they
// could soon reach or run into. What is shown already may stay a little longer, so nothing flickers.
func (w *World) ghostInTheWay(pos mcstructure.Pos, overBlock, shown bool) bool {
	room, cover := float32(0.5), float32(ghostCover)
	if shown {
		room, cover = 0.2, ghostUncover
	}
	if overBlock && w.ghostDistance(pos) < cover {
		return true
	}
	eye, side := w.Self.Pos, 0.3+room
	x, y, z := float32(pos.X), float32(pos.Y), float32(pos.Z)
	return x < eye[0]+side && x+1 > eye[0]-side && z < eye[2]+side && z+1 > eye[2]-side &&
		y < eye[1]+0.2+room && y+1 > eye[1]-EyeHeight
}

func (w *World) ghostDistance(pos mcstructure.Pos) float32 {
	return mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5}.Sub(w.Self.Pos).Len()
}

func (w *World) realBlock(pos mcstructure.Pos) (uint32, bool) {
	if w.BlockIDAt == nil {
		return 0, false
	}
	return w.BlockIDAt(pos.X, pos.Y, pos.Z)
}

// uncover puts the real block back in the game.
func (w *World) uncover(ctx Ctx, pos mcstructure.Pos) error {
	real, ok := w.realBlock(pos)
	if !ok {
		real = w.ghosts.shown[pos].real // the chunk is gone from the proxy, maybe not from the game
	}
	if err := sendBlock(ctx, pos, real); err != nil {
		return err
	}
	delete(w.ghosts.shown, pos)
	return nil
}

func sendBlock(ctx Ctx, pos mcstructure.Pos, id uint32) error {
	return ctx.SendToClient(&packet.UpdateBlock{
		Position: protocol.BlockPos{pos.X, pos.Y, pos.Z}, NewBlockRuntimeID: id, Flags: packet.BlockUpdateNetwork,
	})
}

func columnOf(pos mcstructure.Pos) [2]int32 { return [2]int32{pos.X >> 4, pos.Z >> 4} }

// holdGhost keeps ghosts away from pos for a number of ticks, because something else is being drawn there.
// covered says that the game may keep the ghost it has.
func (w *World) holdGhost(pos mcstructure.Pos, ticks int, covered bool) {
	g := &w.ghosts
	if g.held == nil {
		g.held = map[mcstructure.Pos]heldGhost{}
	}
	delete(g.shown, pos)
	g.held[pos] = heldGhost{g.tick + ticks, covered}
}

// followGhosts notes where a packet for the game is about to paint over ghosts.
func (w *World) followGhosts(pk packet.Packet) {
	g := &w.ghosts
	if !g.known {
		return
	}
	column := func(x, z int32) {
		if g.cols == nil {
			g.cols = map[[2]int32]int{}
		}
		g.cols[[2]int32{x, z}] = g.tick + ghostSettle
		for pos := range g.shown {
			if columnOf(pos) == [2]int32{x, z} {
				delete(g.shown, pos)
			}
		}
	}
	switch p := pk.(type) {
	case *packet.ChangeDimension:
		*g = ghostState{known: g.known, on: g.on, tick: g.tick}
	case *packet.UpdateBlock:
		if p.Layer == 0 {
			w.holdGhost(cellOf(p.Position), ghostSettle, false)
		}
	case *packet.UpdateSubChunkBlocks:
		for _, b := range p.Blocks {
			w.holdGhost(cellOf(b.BlockPos), ghostSettle, false)
		}
	case *packet.LevelChunk:
		column(p.Position[0], p.Position[1])
	case *packet.SubChunk:
		for _, e := range p.SubChunkEntries {
			column(p.Position[0]+int32(e.Offset[0]), p.Position[2]+int32(e.Offset[2]))
		}
	}
}

// GhostsCovered is for chunk data the proxy sends the game itself, which HandleServer never sees. Call it
// after sending pk.
func (m *Manager) GhostsCovered(pk packet.Packet) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.world.followGhosts(pk)
}

func cellOf(p protocol.BlockPos) mcstructure.Pos { return mcstructure.Pos{X: p[0], Y: p[1], Z: p[2]} }

// guardGhosts keeps every trace of a ghost out of what the player's game sends. It changes pk where the real
// block can be named instead, and returns true when all of pk has to go.
func (w *World) guardGhosts(ctx Ctx, pk packet.Packet) (drop bool) {
	if !w.ghosts.known {
		return false
	}
	switch p := pk.(type) {
	case *packet.InventoryTransaction:
		switch d := p.TransactionData.(type) {
		case *protocol.UseItemTransactionData:
			return !w.guardUse(ctx, d)
		case *protocol.UseItemOnEntityTransactionData:
			noGhostItem(&d.HeldItem)
		case *protocol.ReleaseItemTransactionData:
			noGhostItem(&d.HeldItem)
		}
	case *packet.PlayerAuthInput:
		if use, ok := p.ItemInteractionData.Value(); ok {
			if w.guardUse(ctx, &use) {
				p.ItemInteractionData = protocol.Option(use)
			} else {
				p.ItemInteractionData = protocol.Optional[protocol.UseItemTransactionData]{}
				p.InputData.Unset(packet.InputFlagPerformItemInteraction)
			}
		}
		if actions, ok := p.BlockActions.Value(); ok {
			kept := slices.DeleteFunc(slices.Clone(actions), func(a protocol.PlayerBlockAction) bool {
				return breaksBlock(a.Action) && w.onlyGhost(a.BlockPos)
			})
			switch {
			case len(kept) == len(actions):
			case len(kept) > 0:
				p.BlockActions = protocol.Option(kept)
			default:
				p.BlockActions = protocol.Optional[[]protocol.PlayerBlockAction]{}
				p.InputData.Unset(packet.InputFlagPerformBlockActions)
			}
		}
	case *packet.PlayerAction:
		return breaksBlock(p.ActionType) && w.onlyGhost(p.BlockPosition)
	case *packet.BlockPickRequest:
		return w.onlyGhost(p.Position)
	case *packet.LevelSoundEvent:
		return clientpack.IsGhost(uint32(p.ExtraData))
	case *packet.MobEquipment:
		noGhostItem(&p.NewItem)
	}
	return false
}

// breaksBlock leaves out stop and abort: they end what the server knows about and must always arrive.
func breaksBlock(action int32) bool {
	switch action {
	case protocol.PlayerActionStartBreak, protocol.PlayerActionCrackBreak, protocol.PlayerActionPredictDestroyBlock,
		protocol.PlayerActionContinueDestroyBlock, protocol.PlayerActionCreativePlayerDestroyBlock:
		return true
	}
	return false
}

// onlyGhost reports whether the game shows a ghost at p and the world has nothing there.
func (w *World) onlyGhost(p protocol.BlockPos) bool {
	_, shown := w.ghosts.shown[cellOf(p)]
	real, ok := w.realBlock(cellOf(p))
	return shown && (!ok || real == builderAirHash)
}

func noGhostItem(it *protocol.ItemInstance) {
	if clientpack.IsGhost(uint32(it.Stack.BlockRuntimeID)) {
		it.Stack.BlockRuntimeID = 0
	}
}

// guardUse puts the real block in a click on a ghost. It returns false when there is none: then the click has
// to go, and the game is told again what is there and what the player holds.
func (w *World) guardUse(ctx Ctx, d *protocol.UseItemTransactionData) bool {
	noGhostItem(&d.HeldItem)
	for i := range d.Actions {
		noGhostItem(&d.Actions[i].OldItem)
		noGhostItem(&d.Actions[i].NewItem)
	}
	cell := cellOf(d.BlockPosition)
	beyond := cell
	if d.BlockFace >= 0 && int(d.BlockFace) < len(builderFaceNormal) {
		n := builderFaceNormal[d.BlockFace]
		beyond = beside(cell, mcstructure.Pos{X: int32(n[0]), Y: int32(n[1]), Z: int32(n[2])})
	}
	if clientpack.IsGhost(d.BlockRuntimeID) {
		real, ok := w.realBlock(cell)
		switch {
		case d.ActionType == protocol.UseItemActionClickAir:
			real = 0
		case !ok || real == builderAirHash:
			for _, pos := range []mcstructure.Pos{cell, beyond} {
				if s, shown := w.ghosts.shown[pos]; shown {
					_ = sendBlock(ctx, pos, s.ghost)
				} else if real, ok := w.realBlock(pos); ok {
					_ = sendBlock(ctx, pos, real)
				}
			}
			if slot := int(d.HotBarSlot); slot >= 0 && slot < min(9, len(w.Inventory)) {
				_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: w.Inventory[slot]})
			}
			return false
		}
		d.BlockRuntimeID = real
	}
	if d.ActionType == protocol.UseItemActionClickBlock && d.HeldItem.Stack.NetworkID != 0 {
		// The game may already show the player's new block here. Leave it alone until the server answers.
		for _, pos := range []mcstructure.Pos{cell, beyond} {
			if _, shown := w.ghosts.shown[pos]; shown {
				w.holdGhost(pos, ghostPlacing, true)
			}
		}
	}
	return true
}

// clearingCells is the last look at what stands where the plan wants air.
type clearingCells struct {
	tick  uint64
	cells []ghostCell
}

// syncGhosts shows the cells the outlines mark as ghosts too. The solid preview draws its own blocks.
func (m *AutoBuilder) syncGhosts(w *World, marked []holoCand) {
	if m.peeking || !w.ghosts.on {
		w.clearGhosts(m.ID())
		return
	}
	cells := make([]ghostCell, 0, len(marked))
	for _, c := range marked {
		kind := clientpack.GhostPlace
		if c.state == cellWrong {
			kind = clientpack.GhostWrong
		}
		cells = append(cells, ghostCell{c.pos, kind})
	}
	w.showGhosts(m.ID(), append(cells, m.cellsToClear(w)...))
}

// cellsToClear lists the blocks nearby that the job has to take away. It looks only twice a second.
func (m *AutoBuilder) cellsToClear(w *World) []ghostCell {
	if m.structure == nil || m.blueprint == nil || m.job == nil || !m.job.Config.Terrain || normalizeBuilderFilter(m.filterBlock.Value) != "" {
		return nil
	}
	if m.clearing.tick != 0 && m.tick-m.clearing.tick < 10 {
		return m.clearing.cells
	}
	m.clearing = clearingCells{tick: m.tick}
	minY, maxY := m.activeLayerRange()
	centre, size := m.localAt(builderFloor(w.Self.Pos)), m.blueprint.Size
	for y := max(centre.Y-ghostDist, minY, 0); y <= min(centre.Y+ghostDist, maxY, size[1]-1); y++ {
		for x := max(centre.X-ghostDist, 0); x <= min(centre.X+ghostDist, size[0]-1); x++ {
			for z := max(centre.Z-ghostDist, 0); z <= min(centre.Z+ghostDist, size[2]-1); z++ {
				pos := beside(m.origin, mcstructure.Pos{X: x, Y: y, Z: z})
				if !m.plannedAir(pos) || w.ghostDistance(pos) > ghostDist || m.skipCells[pos] || m.isScaffoldPosition(pos) || m.airLayerSkipped(y) {
					continue
				}
				if ok, id, name := m.blockInfoAt(w, pos); ok && id != builderAirHash && !mcstructure.IsReplaceableBlock(name) {
					m.clearing.cells = append(m.clearing.cells, ghostCell{pos, clientpack.GhostClear})
				}
			}
		}
	}
	return m.clearing.cells
}
