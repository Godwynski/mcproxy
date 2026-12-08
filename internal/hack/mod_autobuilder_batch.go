package hack

import (
	"fmt"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// builderUses counts, per hotbar slot, placements whose inventory echo has not arrived yet. BDS (and
// so Realms) refuses a placement whose HeldItem count differs from its own, then re-sends the whole
// inventory after each use it handles (both measured with cmd/placebench). The builder therefore
// sends each use with the count it predicts the server will have by then. Each slot keeps its own
// count, so a stack left with uses in flight is not mistaken for full while the next one is used.
type builderUses struct {
	slots [9]slotUses
}

type slotUses struct {
	id      int32
	server  uint16 // count the server last reported for the slot
	pending int
	last    uint64
	idle    uint64 // tick the slot was first seen with uses pending but none in flight
}

// note records n uses from slot sent at tick.
func (u *builderUses) note(w *World, slot, n int, tick uint64) {
	if slot < 0 || slot >= len(u.slots) || slot >= len(w.Inventory) {
		return
	}
	it, s := w.Inventory[slot], &u.slots[slot]
	if s.pending == 0 || s.id != it.Stack.NetworkID {
		*s = slotUses{id: it.Stack.NetworkID, server: it.Stack.Count}
	}
	s.pending += n
	s.last = tick
}

// observe settles pending uses against the server's latest view of each slot.
func (u *builderUses) observe(w *World) {
	for i := range u.slots {
		s := &u.slots[i]
		if s.pending == 0 || i >= len(w.Inventory) {
			continue
		}
		it := w.Inventory[i]
		switch {
		case it.Stack.NetworkID != s.id: // used up or swapped: the server's count is fresh again
			s.pending = 0
		case it.Stack.Count < s.server:
			s.pending = max(0, s.pending-int(s.server-it.Stack.Count))
		}
		s.server = it.Stack.Count
	}
}

// held is slot's item with the count the server will have once it handles the pending uses.
func (u *builderUses) held(w *World, slot int) protocol.ItemInstance {
	if slot < 0 || slot >= len(w.Inventory) {
		return protocol.ItemInstance{}
	}
	it := w.Inventory[slot]
	if slot < len(u.slots) {
		if s := u.slots[slot]; s.pending > 0 && s.id == it.Stack.NetworkID {
			it.Stack.Count -= uint16(min(s.pending, int(it.Stack.Count)))
		}
	}
	return it
}

// pending is the number of unanswered uses over all slots.
func (u *builderUses) pending() int {
	n := 0
	for _, s := range u.slots {
		n += s.pending
	}
	return n
}

// refused drops one use from slot that the server refused: it never lowers the count.
func (u *builderUses) refused(slot int) {
	if slot >= 0 && slot < len(u.slots) {
		u.slots[slot].pending = max(0, u.slots[slot].pending-1)
	}
}

// unrefuse takes back a refused() for a use that landed after all.
func (u *builderUses) unrefuse(slot int) {
	if slot >= 0 && slot < len(u.slots) && u.slots[slot].pending > 0 {
		u.slots[slot].pending++
	}
}

// busy reports unanswered uses; ones older than timeout ticks count as refused.
func (u *builderUses) busy(tick, timeout uint64) bool {
	waiting := false
	for i := range u.slots {
		s := &u.slots[i]
		if s.pending > 0 && tick >= s.last+timeout {
			s.pending = 0
		}
		waiting = waiting || s.pending > 0
	}
	return waiting
}

// builderUsesGraceTicks is how long a slot may keep pending uses with none of its placements in
// flight: the inventory echo travels with the block update, so this only covers packet order.
const builderUsesGraceTicks = 2

// settleUses forgets the pending uses of a slot that has nothing left in flight. Every unanswered
// use is a placement in flight, so a count left over (a refusal the server reported with no air
// refresh, a placement given up on at the timeout) would make every later use carry a wrong count,
// and each refused retry would keep it alive.
func (m *AutoBuilder) settleUses(tick uint64) {
	var live [len(builderUses{}.slots)]bool
	for _, inf := range m.inFlight {
		if inf.slot >= 0 && inf.slot < len(live) {
			live[inf.slot] = true
		}
	}
	for i := range m.uses.slots {
		s := &m.uses.slots[i]
		switch {
		case s.pending == 0 || live[i]:
			s.idle = 0
		case s.idle == 0:
			s.idle = tick
		case tick >= s.idle+builderUsesGraceTicks:
			s.pending, s.idle = 0, 0
		}
	}
}
// pipelineRoom is how many more placements may be sent before the server answers: one batch per
// tick of round trip plus one (at least two, at most builderMaxPipeline), so a Realm's lag does not
// idle the builder. A batch of one keeps the classic one-at-a-time pace.
func (m *AutoBuilder) pipelineRoom() int {
	if m.blocksPerTick.Value <= 1 {
		if len(m.inFlight) > 0 || m.uses.pending() > 0 {
			return 0
		}
		return 1
	}
	batches := min(max(2, int(m.roundTrip())+1), builderMaxPipeline)
	return max(0, batches*m.blocksPerTick.Value-len(m.inFlight))
}

// builderMaxPipeline bounds the batches in flight, and so what one stale count can waste.
const builderMaxPipeline = 6

// builderRealmRoundTripTicks is the round trip assumed on a Realm until a placement has landed.
const builderRealmRoundTripTicks = 4

// roundTrip is the measured placement round trip in input ticks.
func (m *AutoBuilder) roundTrip() uint64 {
	if !m.rttMeasured && m.realmSafe != nil && m.realmSafe.Value {
		return builderRealmRoundTripTicks
	}
	return m.rttTicks
}

// noteRoundTrip folds one send-to-landing time into rttTicks, rising at once and falling slowly so
// a lag spike does not turn late answers into refusals.
func (m *AutoBuilder) noteRoundTrip(ticks uint64) {
	if !m.rttMeasured || ticks >= m.rttTicks {
		m.rttMeasured = true
		m.rttTicks = ticks
		return
	}
	m.rttTicks = (m.rttTicks*7 + ticks) / 8
}

// dropRefused retries soon, instead of waiting out the timeout, the placements the server re-sent
// unchanged and did not fill by a later input tick.
func (m *AutoBuilder) dropRefused(tick uint64) {
	for pos, inf := range m.inFlight {
		if inf.refusedAt != 0 && tick >= inf.refusedAt {
			delete(m.inFlight, pos)
			m.backoff[pos] = tick + builderRefusedBackoffTicks
			m.uses.refused(inf.slot)
			if m.lateDrops == nil {
				m.lateDrops = make(map[mcstructure.Pos]builderInFlight)
			}
			inf.refusedAt = tick
			m.lateDrops[pos] = inf
			m.dirty = true
		}
	}
	for pos, inf := range m.lateDrops {
		if tick > inf.refusedAt+m.inFlightTimeoutTicks() {
			delete(m.lateDrops, pos)
		}
	}
}

// landedLate counts a cell dropped as refused that the server filled after all, and gives the use
// back to the ledger so the next batch's counts stay right.
func (m *AutoBuilder) landedLate(w *World, pos mcstructure.Pos, rid uint32) {
	inf, ok := m.lateDrops[pos]
	if !ok || m.blueprint == nil {
		return
	}
	i, ok := m.blueprint.ByPos[pos]
	if !ok || classifyBuilderBlock(m.blueprint.Blocks[i], rid, m.blockName(rid), true) != cellDone {
		return
	}
	delete(m.lateDrops, pos)
	delete(m.backoff, pos)
	delete(m.attempts, pos)
	m.placedCount++
	m.uses.unrefuse(inf.slot)
}

// batchable reports whether c can go out as a standalone transaction. Those reach the server before
// this tick's PlayerAuthInput, so anything needing this tick's sneak flag or aim rides the input.
func (m *AutoBuilder) batchable(c builderCandidate) bool {
	return c.hotbarSlot >= 0 && !c.plan.NeedSneak && !(m.smartOrient.Value && c.plan.HasAim)
}

// placeBatch sends up to blocksPerTick placements from first's hotbar slot as standalone
// InventoryTransactions, each with the held count the server will have when it handles it. It
// returns false, sending nothing, when fewer than two placements qualify.
func (m *AutoBuilder) placeBatch(ctx Ctx, w *World, p *packet.PlayerAuthInput, first builderCandidate) bool {
	slot := first.hotbarSlot
	if ctx == nil || !m.batchable(first) || slot >= len(w.Inventory) {
		return false
	}
	held := m.uses.held(w, slot)
	limit := min(m.blocksPerTick.Value, int(held.Stack.Count), m.pipelineRoom())
	if limit < 2 {
		return false
	}
	batch := []builderCandidate{first}
	m.inFlight[first.block.Pos] = builderInFlight{sentTick: p.Tick, block: first.block} // excluded from the next pick
	for len(batch) < limit {
		next, ok := m.pickNextCandidate(w, p.Position, p.Tick)
		if !ok || next.hotbarSlot != slot || !m.batchable(next) {
			break
		}
		m.inFlight[next.block.Pos] = builderInFlight{sentTick: p.Tick, block: next.block}
		batch = append(batch, next)
	}
	if len(batch) < 2 {
		delete(m.inFlight, first.block.Pos)
		return false
	}
	for i, c := range batch {
		item := held
		item.Stack.Count -= uint16(i)
		sup := protocol.BlockPos{c.plan.Support.X, c.plan.Support.Y, c.plan.Support.Z}
		clicked := mgl32.Vec3{c.plan.Clicked[0], c.plan.Clicked[1], c.plan.Clicked[2]}
		use := clickBlockUse(w, sup, c.plan.Face, clicked, slot, item, p.Position)
		_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &use})
		m.inFlight[c.block.Pos] = builderInFlight{sentTick: p.Tick, block: c.block, slot: slot,
			doubleSecond: c.plan.Support == c.block.Pos && c.block.DoublePlace}
		m.attempts[c.block.Pos]++
	}
	if m.realmSafe.Value {
		_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
	}
	m.uses.note(w, slot, len(batch), p.Tick)
	m.activity = fmt.Sprintf("Placed %d blocks; waiting for the server", len(batch))
	// On a Realm the next stack needs a settle tick after equipping: equip it now, behind this
	// batch, when the batch used the stack up.
	if m.realmSafe.Value && m.uses.held(w, slot).Stack.Count == 0 {
		if next := m.stockedHotbarSlot(w, first.block); next >= 0 && next != slot {
			m.borrowBuilderSlot(ctx, w, next)
			m.swapSettle = 1
		}
	}
	m.cooldown = max(0, m.delay.Value-1)
	m.dirty = true
	return true
}

// reachable is the placement click check: within reach of the hit point, and, only when line of
// sight is required, unobstructed. BDS accepts clicks through walls and on faces turned away.
func (m *AutoBuilder) reachable(w *World, eye mgl32.Vec3, plan mcstructure.PlacementPlan, reach float64) bool {
	if m.lineOfSight.Value {
		return m.canClick(w, eye, plan, reach)
	}
	hit := mgl32.Vec3{float32(plan.Support.X) + plan.Clicked[0], float32(plan.Support.Y) + plan.Clicked[1], float32(plan.Support.Z) + plan.Clicked[2]}
	return float64(hit.Sub(eye).LenSqr()) <= reach*reach
}

// stockedHotbarSlot is the first hotbar stack for b that the pending uses leave something in, so a
// pass moves on to the next stack without waiting for the server's echo.
func (m *AutoBuilder) stockedHotbarSlot(w *World, b mcstructure.PlacedBlock) int {
	for i := range min(9, len(w.Inventory)) {
		it := m.uses.held(w, i)
		if it.Stack.NetworkID != 0 && it.Stack.Count > 0 && builderStackMatches(w, it, b) {
			return i
		}
	}
	return -1
}
// BDS accepted clicks up to 7.6 blocks from where it has the player's eyes (cmd/placebench). While
// the server recently had the player somewhere else than the client claimed, a cell must also lie
// within builderServerReach of that estimate (the claim plus the measured offset, for
// builderDriftTicks after a correction): one refused click makes every later click from that stack
// carry a wrong count, so a click the server would refuse is worth skipping.
const (
	builderServerReach = 6.2 // to a cell's centre; its faces are within 0.9 of it
	builderDriftTicks  = 40
)

type builderClaim struct {
	tick uint64
	pos  mgl32.Vec3
}

// noteDrift records, from a server correction, where the server had the player at tick relative
// to where the client claimed to be.
func (m *AutoBuilder) noteDrift(now, tick uint64, server mgl32.Vec3) {
	c := m.claims[tick%uint64(len(m.claims))]
	if tick == 0 || c.tick != tick {
		return
	}
	m.drift, m.driftAt = server.Sub(c.pos), now
}

// serverEye estimates where the server has the player's eyes, when a recent correction says it
// differs from the claim.
func (m *AutoBuilder) serverEye(eye mgl32.Vec3, now uint64) (mgl32.Vec3, bool) {
	if m.driftAt == 0 || now >= m.driftAt+builderDriftTicks || m.drift.Len() < 0.5 {
		return eye, false
	}
	return eye.Add(m.drift), true
}