package hack

import (
	"fmt"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Without a rocket a flight needs height to begin with. From the ground it gets that from a tower: jump,
// place a block underfoot, again and again, then jump off the top and open the elytra.

const (
	elytraTowerHigh = 48 // blocks above the highest land ahead
	elytraTowerLow  = 40 // still enough when the last blocks cannot be placed
	elytraTowerWait = 20 // ticks for the server to show a placed block
	elytraTowerOff  = 0.9
)

type elytraTower struct {
	base, top int32     // feet height on the ground and on the finished tower
	land      int32     // the highest land ahead
	col       miner.Pos // cell the player stands in
	phase     areaClimbPhase
	ticks     int
	fails     int // in a row
}

// towerFor is the tower for the flight pl from feet. It goes on with one begun here before.
func (m *Elytra) towerFor(w *World, pl *elytraPilot, feet miner.Pos) elytraTower {
	t, base := m.tower, feet.Y
	if t.col.X == feet.X && t.col.Z == feet.Z && feet.Y > t.base && feet.Y <= t.top {
		base = t.base
	}
	at := mgl32.Vec3{float32(feet.X) + 0.5, float32(feet.Y), float32(feet.Z) + 0.5}
	pl.pup.body.feet = at
	yaw := w.Self.Yaw
	if !pl.free {
		yaw = pl.wantYaw()
	}
	pl.pup.body.feet = at.Add(lookVector(yaw, 0).Mul(3)) // past the tower, or that would count as land
	t = elytraTower{base: base, land: base}
	for _, off := range [...]float32{-8, 0, 8} { // the flight does not keep to the line
		t.land = max(t.land, int32(pl.highest(w, yaw+off, pilotAhead)))
	}
	t.top = max(feet.Y, t.land+elytraTowerHigh)
	t.col, t.phase, t.ticks, t.fails = feet, areaClimbAim, 0, 0
	return t
}

// noTower says why no tower can be built from feet, or "".
func (m *Elytra) noTower(w *World, pl *elytraPilot, feet miner.Pos) string {
	t, have := m.towerFor(w, pl, feet), 0
	for _, it := range w.Inventory {
		have += areaFillerCount(w, it)
	}
	need := int(t.top - feet.Y)
	name, loaded := w.Block(feet.X, feet.Y-1, feet.Z)
	under := miner.Classify(name) // not on what a click opens, such as a chest
	switch {
	case have < need:
		return fmt.Sprintf("it takes one firework rocket to get up from the ground, or %d blocks of stone, cobblestone, dirt or netherrack for a tower to jump off (you have %d). After that it needs neither. From a place about 40 blocks high you can also jump, open the elytra, and start then.", need, have)
	case need > 0 && !loaded:
		return "the ground here has not loaded yet. Try again in a moment."
	case need > 0 && (!levelFloor(w, feet) || under != miner.Solid && under != miner.Ore && under != miner.Falling):
		return "without a rocket it builds a tower to jump off, and that cannot start here. Stand on a full block, such as grass or stone."
	}
	return ""
}

func (m *Elytra) sayTower(ctx Ctx) {
	_ = ctx.Say(fmt.Sprintf("Elytra: no rocket, so it first builds a tower to jump off, %d blocks up. The tower stays there.", m.tower.top-m.tower.col.Y))
}

// landedShort begins the tower for a flight that was asked for in the middle of a jump or a fall and came down
// before the elytra opened. It returns why that cannot be, or "".
func (m *Elytra) landedShort(ctx Ctx, w *World) string {
	pl := m.pilot
	if pl.towering || pl.down || pl.tower != nil || pl.phase != pilotTakeoff || pl.jumps > 0 || !pl.pup.body.onGround || countItem(w, "firework_rocket") > 0 {
		return ""
	}
	body := pl.pup.body // towerFor moves it to look around
	feet := footCell(w, body.feet)
	why := m.noTower(w, pl, feet)
	if why == "" {
		m.tower, pl.towering = m.towerFor(w, pl, feet), true
		m.sayTower(ctx)
	}
	pl.pup.body = body
	return why
}

// climbTower makes one input of the climb. It returns nil once the player is off the tower and may open
// the elytra; end is why the flight is over instead.
func (m *Elytra) climbTower(ctx Ctx, w *World, p *packet.PlayerAuthInput) (out *packet.PlayerAuthInput, end string) {
	t, pl := &m.tower, m.pilot
	pl.client = p
	body := &pl.pup.body
	feet := posFromVec3(body.feet)
	at := mgl32.Vec2{float32(t.col.X) + 0.5, float32(t.col.Z) + 0.5}
	off := at.Sub(mgl32.Vec2{body.feet[0], body.feet[2]})
	if !body.onGround && off.Len() > elytraTowerOff || body.onGround && feet.Y < t.col.Y-1 { // off it, on purpose or not
		pl.towering = false
		pl.tower = &[2]int32{t.col.X, t.col.Z}
		delete(pl.columns, *pl.tower) // looked up before the tower stood
		pl.crest, pl.hold, pl.yaw = body.feet[1], max(pl.hold, body.feet[1]), pl.wantYaw()
		m.returnSlot(ctx, w)
		return nil, ""
	}
	if body.onGround && feet.Y > t.col.Y { // one up
		t.col, t.phase, t.ticks, t.fails = feet, areaClimbAim, 0, 0
	}
	t.ticks++
	goal := puppetGoal{active: true, stop: true, target: at}
	switch t.phase {
	case areaClimbAim:
		slot := areaFillerSlot(w, nil)
		switch {
		case t.col.Y >= t.top || t.fails >= areaClimbMaxFails && t.col.Y-t.land >= elytraTowerLow:
			t.phase = areaClimbDown
		case t.fails >= areaClimbMaxFails || t.ticks > 10*elytraTowerWait:
			return nil, fmt.Sprintf("Elytra: no block can be placed here, stopped %s up. You have the controls.", Count(int(t.col.Y-t.base), "block"))
		case !body.onGround || off.Len() > 0.12 || (mgl32.Vec2{body.vel[0], body.vel[2]}).Len() > 0.003 || w.Self.SlotBorrowedByOther(slotBorrowElytra):
		case slot < 0:
			if t.ticks%elytraTowerWait == 1 {
				if src := areaMainFillerSlot(w); src >= 0 {
					_, _ = w.moveToHotbar(ctx, src, "Elytra") // refused: tried again until the time is up
				}
			}
		case w.Self.HeldSlot != slot:
			if m.backSlot < 0 {
				m.backSlot = w.Self.HeldSlot
			}
			w.Self.setSlotBorrow(slotBorrowElytra, true)
			equipHotbarSlot(ctx, w, slot)
		default:
			t.phase, t.ticks = areaClimbJump, 0
		}
	case areaClimbJump:
		slot := w.Self.HeldSlot
		if body.feet[1] >= float32(t.col.Y)+1.05 && body.vel[1] > 0 && areaFillerCount(w, w.Inventory[slot]) > 0 &&
			injectClickBlock(w, p, protocol.BlockPos{t.col.X, t.col.Y - 1, t.col.Z}, slot, w.Inventory[slot]) {
			t.phase, t.ticks = areaClimbPlaced, 0
		} else if t.ticks > elytraTowerWait {
			t.phase, t.ticks = areaClimbAim, 0
			t.fails++
		}
	case areaClimbPlaced:
		if t.ticks > elytraTowerWait { // refused: still standing where the jump began
			t.phase, t.ticks = areaClimbAim, 0
			t.fails++
		}
	case areaClimbDown: // off the edge, the way the flight goes
		ahead := lookVector(pl.wantYaw(), 0)
		goal = puppetGoal{active: true, target: at.Add(mgl32.Vec2{ahead[0], ahead[2]}.Mul(4)), jumpNow: true}
	}
	if t.phase == areaClimbJump || t.phase == areaClimbPlaced {
		goal.jumpNow = t.phase == areaClimbJump
		goal.look = protocol.Option(mgl32.Vec3{at[0], float32(t.col.Y), at[1]})
	}
	return pl.pup.apply(ctx, w, p, goal), ""
}
