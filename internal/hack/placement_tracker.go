package hack

import (
	"math"

	"mcproxy/internal/miner"
)

// prunePosSet deletes entries from m whose Euclidean distance from center exceeds maxDist.
func prunePosSet(m map[miner.Pos]bool, center miner.Pos, maxDist int64) {
	if len(m) == 0 {
		return
	}
	maxD2 := maxDist * maxDist
	for p := range m {
		if dist2(p, center) > maxD2 {
			delete(m, p)
		}
	}
}

// prunePosMapUntil deletes entries from m that have expired at tick (unless permanently marked
// with math.MaxUint64) or whose Euclidean distance from center exceeds maxDist.
func prunePosMapUntil(m map[miner.Pos]uint64, center miner.Pos, maxDist int64, tick uint64) {
	if len(m) == 0 {
		return
	}
	maxD2 := maxDist * maxDist
	for p, until := range m {
		if (until != math.MaxUint64 && tick >= until) || dist2(p, center) > maxD2 {
			delete(m, p)
		}
	}
}

// inFlightPlacement records one sent block placement awaiting server confirmation or refusal.
type inFlightPlacement[M any] struct {
	sentTick  uint64
	refusedAt uint64 // input tick after which a re-sent unchanged cell counts as refused; 0 if none
	slot      int    // hotbar slot the placement came from
	meta      M
}

// placementTracker tracks in-flight block placements, per-cell send/failure retry counters,
// skip/backoff deadlines, and pending hotbar item counts across AutoBuilder, AutoPlacer,
// AutoTunnel (bore), and DiamondMiner (area fill).
type placementTracker[K comparable, M any] struct {
	inFlight  map[K]inFlightPlacement[M]
	uses      builderUses
	fails     map[K]int
	sends     map[K]int
	skipUntil map[K]uint64
}

func (t *placementTracker[K, M]) reset() {
	t.inFlight = make(map[K]inFlightPlacement[M])
	t.uses = builderUses{}
	t.fails = make(map[K]int)
	t.sends = make(map[K]int)
	t.skipUntil = make(map[K]uint64)
}

func (t *placementTracker[K, M]) ensureInit() {
	if t.inFlight == nil {
		t.inFlight = make(map[K]inFlightPlacement[M])
	}
	if t.fails == nil {
		t.fails = make(map[K]int)
	}
	if t.sends == nil {
		t.sends = make(map[K]int)
	}
	if t.skipUntil == nil {
		t.skipUntil = make(map[K]uint64)
	}
}

func (t *placementTracker[K, M]) len() int {
	return len(t.inFlight)
}

func (t *placementTracker[K, M]) busy(pos K) bool {
	_, ok := t.inFlight[pos]
	return ok
}

func (t *placementTracker[K, M]) get(pos K) (inFlightPlacement[M], bool) {
	inf, ok := t.inFlight[pos]
	return inf, ok
}

func (t *placementTracker[K, M]) send(pos K, tick uint64, slot int, meta M) {
	if t.inFlight == nil {
		t.inFlight = make(map[K]inFlightPlacement[M])
	}
	t.inFlight[pos] = inFlightPlacement[M]{sentTick: tick, slot: slot, meta: meta}
}

func (t *placementTracker[K, M]) remove(pos K) {
	delete(t.inFlight, pos)
}

// markRefused arms the refusal deadline for an in-flight cell if not already armed.
// It returns true if the cell is in flight and was updated.
func (t *placementTracker[K, M]) markRefused(pos K, curTick, minDelay, window uint64) bool {
	inf, ok := t.inFlight[pos]
	if !ok || inf.refusedAt != 0 {
		return false
	}
	inf.refusedAt = max(curTick, inf.sentTick+minDelay) + window
	t.inFlight[pos] = inf
	return true
}

func (t *placementTracker[K, M]) skipped(pos K, tick uint64) bool {
	until, ok := t.skipUntil[pos]
	return ok && tick < until
}

func (t *placementTracker[K, M]) skip(pos K, until uint64) {
	if t.skipUntil == nil {
		t.skipUntil = make(map[K]uint64)
	}
	t.skipUntil[pos] = until
}

func (t *placementTracker[K, M]) clearSkip(pos K) {
	delete(t.skipUntil, pos)
}

// clearConfirmed removes pos from inFlight and fails, and clears skipUntil when clearSkipNow is true.
func (t *placementTracker[K, M]) clearConfirmed(pos K, clearSkipNow bool) {
	delete(t.inFlight, pos)
	delete(t.fails, pos)
	if clearSkipNow {
		delete(t.skipUntil, pos)
	}
}

// onBlockUpdate processes a server block update for pos when it is in flight.
// classify returns whether the block now confirms the placement or indicates refusal.
// It returns the tracked entry and true when the placement was confirmed and removed.
func (t *placementTracker[K, M]) onBlockUpdate(
	pos K,
	curTick, minDelay, refusalWindow uint64,
	backoffTick uint64,
	classify func(meta M) (confirmed, refused bool),
) (inFlightPlacement[M], bool) {
	inf, ok := t.inFlight[pos]
	if !ok {
		return inFlightPlacement[M]{}, false
	}
	confirmed, refused := classify(inf.meta)
	if confirmed {
		clearExpired := backoffTick >= t.skipUntil[pos]
		t.clearConfirmed(pos, clearExpired)
		return inf, true
	}
	if refused {
		t.markRefused(pos, curTick, minDelay, refusalWindow)
	}
	return inf, false
}

// reap confirms entries matched by confirm and expires entries past refusedAt or sentTick+timeoutTicks.
// When refuseOnExpire is true, expired entries return their hotbar slot count via uses.refused.
// Returning false from onExpire stops reaping early (e.g. fatal halt condition).
func (t *placementTracker[K, M]) reap(
	tick, timeoutTicks uint64,
	refuseOnExpire bool,
	confirm func(pos K, inf inFlightPlacement[M]) bool,
	onExpire func(pos K, inf inFlightPlacement[M]) bool,
) bool {
	for pos, inf := range t.inFlight {
		if confirm != nil && confirm(pos, inf) {
			t.clearConfirmed(pos, true)
			continue
		}
		if (refuseOnExpire && inf.refusedAt != 0 && tick >= inf.refusedAt) || tick >= inf.sentTick+timeoutTicks {
			delete(t.inFlight, pos)
			if refuseOnExpire {
				t.uses.refused(inf.slot)
			}
			if onExpire != nil && !onExpire(pos, inf) {
				return false
			}
		}
	}
	return true
}

// dropRefused drops all in-flight entries whose refusal window has elapsed, returns their slot
// counts via uses.refused, sets skipUntil to backoffUntil, and invokes onDrop if non-nil.
func (t *placementTracker[K, M]) dropRefused(tick, backoffUntil uint64, onDrop func(pos K, inf inFlightPlacement[M])) {
	for pos, inf := range t.inFlight {
		if inf.refusedAt != 0 && tick >= inf.refusedAt {
			delete(t.inFlight, pos)
			t.skip(pos, backoffUntil)
			t.uses.refused(inf.slot)
			if onDrop != nil {
				onDrop(pos, inf)
			}
		}
	}
}

// recordFail increments the failure count for pos; once it reaches maxRetries it skips pos until
// backoffUntil, resets the counter, and returns true.
func (t *placementTracker[K, M]) recordFail(pos K, maxRetries int, backoffUntil uint64) bool {
	if t.fails == nil {
		t.fails = make(map[K]int)
	}
	t.fails[pos]++
	if t.fails[pos] >= maxRetries {
		t.skip(pos, backoffUntil)
		t.fails[pos] = 0
		return true
	}
	return false
}

// noteSend increments the per-cell send count and returns the updated count.
// When maxRetries > 0 and the count reaches maxRetries, it skips pos until backoffUntil and resets the count.
func (t *placementTracker[K, M]) noteSend(pos K, maxRetries int, backoffUntil uint64) int {
	if t.sends == nil {
		t.sends = make(map[K]int)
	}
	t.sends[pos]++
	n := t.sends[pos]
	if maxRetries > 0 && n >= maxRetries {
		t.skip(pos, backoffUntil)
		t.sends[pos] = 0
	}
	return n
}

// settleUses clears stale pending item counts on hotbar slots that have had no in-flight
// placements for builderUsesGraceTicks.
func (t *placementTracker[K, M]) settleUses(tick uint64) {
	var live [len(builderUses{}.slots)]bool
	for _, inf := range t.inFlight {
		if inf.slot >= 0 && inf.slot < len(live) {
			live[inf.slot] = true
		}
	}
	// Use tick+1 as the non-zero marker so tick 0 still starts the grace timer.
	mark := tick + 1
	for i := range t.uses.slots {
		s := &t.uses.slots[i]
		switch {
		case s.pending == 0 || live[i]:
			s.idle = 0
		case s.idle == 0:
			s.idle = mark
		case mark >= s.idle+builderUsesGraceTicks:
			s.pending, s.idle = 0, 0
		}
	}
}
