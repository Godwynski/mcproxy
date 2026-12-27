package hack

import (
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	orgOpenTicks   = 40 // how long the server gets to open a container and to send what is in it
	orgLateTicks   = 200
	orgMaxTries    = 3  // clicks and walks per container
	orgSteerTicks  = 40 // the player walking this long takes over
	orgLeadTicks   = 10 // wait for the server to name the half that stands for a double chest
	orgWalkSearch  = 8000
	orgWalkClimb   = 48
	orgSpotSide    = 3
	orgSpotSideFar = 5
)

type orgPhase int

const (
	orgClosed orgPhase = iota
	orgOpening
	orgOpen
)

// orgWindow is the container the job itself opened. The player never sees it.
type orgWindow struct {
	phase  orgPhase
	pos    protocol.BlockPos
	id     byte
	until  uint64
	clicks []orgClick        // those the server has not answered yet
	lead   protocol.BlockPos // the half that stands for a double chest
	led    bool
	opens  int // clicks and walks for the current container
}

type orgClick struct {
	pos  protocol.BlockPos
	tick uint64
}

// playerClicks notes a click of the player: a chest they open themselves is theirs to see.
func (m *Organizer) playerClicks(use protocol.UseItemTransactionData) {
	if use.ActionType == protocol.UseItemActionClickBlock {
		m.win.clicks = slices.DeleteFunc(m.win.clicks, func(c orgClick) bool { return c.pos == use.BlockPosition })
	}
}

// observeWindow follows the job's own window. It returns true for packets the player must not see.
func (m *Organizer) observeWindow(ctx Ctx, w *World, pk packet.Packet) bool {
	x := &m.win
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		x.clicks = slices.DeleteFunc(x.clicks, func(c orgClick) bool { return m.tick > c.tick+orgLateTicks })
		i := slices.IndexFunc(x.clicks, func(c orgClick) bool { return c.pos == p.ContainerPosition })
		if i < 0 || p.ContainerType != protocol.ContainerTypeContainer {
			return false
		}
		x.clicks = slices.Delete(x.clicks, i, i+1)
		x.id = p.WindowID
		if was := x.phase; p.ContainerPosition != x.pos || was == orgClosed { // too late: nobody waits for it any more
			x.phase = orgOpen
			m.closeWindow(ctx, w)
			if was == orgOpening {
				x.phase = was
			}
			return true
		}
		x.phase, x.until, x.led = orgOpen, m.tick+orgOpenTicks, false
		return true
	case *packet.InventoryContent:
		return m.ownWindow(w, p.WindowID)
	case *packet.InventorySlot:
		return m.ownWindow(w, p.WindowID)
	case *packet.ContainerSetData:
		return m.ownWindow(w, uint32(p.WindowID))
	case *packet.BlockEvent:
		if x.phase == orgOpen && p.EventType == packet.BlockEventChangeChestState && p.EventData == 1 && !x.led && nextTo(p.Position, x.pos) {
			x.lead, x.led = p.Position, true
		}
	case *packet.ContainerClose:
		if x.phase == orgOpen && p.WindowID == x.id {
			x.phase = orgClosed
			return true
		}
	}
	return false
}

// ownWindow reports whether a window is the job's, also just after it was closed.
func (m *Organizer) ownWindow(w *World, id uint32) bool {
	x := &m.win
	return x.id != 0 && id == uint32(x.id) && (x.phase == orgOpen || w.Container == nil)
}

func nextTo(a, b protocol.BlockPos) bool {
	dx, dz := a[0]-b[0], a[2]-b[2]
	return a[1] == b[1] && dx*dx+dz*dz <= 1
}

// closeWindow closes the job's own container.
func (m *Organizer) closeWindow(ctx Ctx, w *World) {
	x := &m.win
	if x.phase == orgOpen && ctx != nil && w.Container != nil && w.Container.WindowID == x.id {
		if m.mgr != nil && w.Container.ContentLoaded {
			if ci, ok := m.mgr.byID["chestindex"].(*ChestIndex); ok && ci.Enabled() {
				ci.record(w, w.Container)
			}
		}
		if ctx.SendToServer(&packet.ContainerClose{WindowID: x.id, ContainerType: w.Container.Type}) == nil {
			if w.Inv.closeAcks == nil { // InvScreen keeps the server's answer from the client
				w.Inv.closeAcks = map[byte]int{}
			}
			w.Inv.closeAcks[x.id]++
			w.Container = nil
		}
	}
	x.phase = orgClosed
}

type orgReach int

const (
	orgWaiting orgReach = iota
	orgReady
	orgFailed
)

// open brings the player to a container and opens it. With orgFailed comes the reason.
func (m *Organizer) open(ctx Ctx, w *World, p *packet.PlayerAuthInput, c *orgContainer) (orgReach, string) {
	x := &m.win
	switch {
	case x.phase == orgOpen && c.at(x.pos):
		if w.Container == nil || w.Container.WindowID != x.id {
			x.phase = orgClosed
			return orgWaiting, ""
		}
		if !w.Container.ContentLoaded {
			if m.tick >= x.until {
				m.closeWindow(ctx, w)
			}
			return orgWaiting, ""
		}
		if len(w.Container.Content) == doubleChestSlots && c.Kind == "chest" && !x.led && c.Pair == nil && m.tick < x.until-orgOpenTicks+orgLeadTicks {
			return orgWaiting, ""
		}
		return orgReady, ""
	case x.phase == orgOpen:
		if m.pending == nil {
			m.closeWindow(ctx, w)
		}
		return orgWaiting, ""
	case x.phase == orgOpening:
		if m.tick >= x.until {
			x.phase = orgClosed
		}
		return orgWaiting, ""
	case w.Container != nil:
		return orgFailed, "another container is open"
	case x.opens >= orgMaxTries:
		return orgFailed, "it did not open"
	}
	if name, ok := w.Block(c.Pos[0], c.Pos[1], c.Pos[2]); !ok {
		return orgFailed, "it is too far away to see"
	} else if orgKind(name) != c.Kind {
		return orgFailed, "it is gone"
	}
	if p.InputData.Present() && p.InputData.Len() > packet.InputFlagSneaking && p.InputData.Load(packet.InputFlagSneaking) {
		m.activity = "Stop sneaking: a chest does not open while you sneak"
		return orgWaiting, ""
	}
	halves := c.halves()
	for _, pos := range halves {
		at := mcstructure.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
		face, ok := m.hands.interactionFace(w, p.Position, at)
		if !ok {
			continue
		}
		slot := w.Self.HeldSlot
		if slot < 0 || slot >= min(9, len(w.Inventory)) || !injectClickBlockFace(w, p, pos, face.Face, mgl32.Vec3(face.Clicked), slot, w.Inventory[slot]) {
			return orgWaiting, "" // the player is using something: next tick
		}
		x.phase, x.pos, x.until, x.clicks, x.led = orgOpening, pos, m.tick+orgOpenTicks, append(x.clicks, orgClick{pos, m.tick}), false
		x.opens++
		return orgWaiting, ""
	}
	if m.job.stay {
		return orgFailed, "it is out of reach"
	}
	if !w.Self.OnGround {
		m.activity = "Waiting until you stand on the ground"
		return orgWaiting, ""
	}
	x.opens++
	start := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	for _, side := range []int32{orgSpotSide, orgSpotSideFar} {
		var goals []miner.Pos
		for _, pos := range halves {
			goals = append(goals, m.hands.workSpots(w, start, []mcstructure.Pos{{X: pos[0], Y: pos[1], Z: pos[2]}}, walkTouch, side)...)
		}
		if m.walkTo(w, start, goals) {
			return orgWaiting, ""
		}
	}
	return orgFailed, "there is no way to it"
}

// walkTo sets out for the nearest of goals, on foot and by packets, as Move does.
func (m *Organizer) walkTo(w *World, start miner.Pos, goals []miner.Pos) bool {
	if len(goals) == 0 {
		return false
	}
	plan, ok := miner.PlanToAny(builderWalkGrid{builder: m.hands, world: w}, start, miner.Pos{Z: 1}, goals, m.hands.walkOptions(w, start, orgWalkClimb, orgWalkSearch))
	return ok && len(plan.Steps) > 0 && m.follow(w, plan.Steps)
}

func (m *Organizer) follow(w *World, route []miner.Step) bool {
	k := m.walker
	k.route, k.idx, k.line, k.label = route, 0, false, "walk"
	k.bestDist, k.bestIdx, k.stuckTicks = 1e9, -1, 0
	k.setEnabled(true)
	k.syncWorldState(w)
	return true
}
