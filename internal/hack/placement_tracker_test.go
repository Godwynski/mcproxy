package hack

import (
	"errors"
	"math"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDiamondMinerWalkedPrunedOnReplan(t *testing.T) {
	w := NewWorld(minecraft.GameData{})
	m := NewDiamondMiner()
	m.tunnelOnly.Value = true
	start := miner.Pos{X: 0, Y: -58, Z: 0}
	near := miner.Pos{X: 60, Y: -58, Z: 0}
	edge := miner.Pos{X: 128, Y: -58, Z: 0}
	far := miner.Pos{X: 129, Y: -58, Z: 0}
	veryFar := miner.Pos{X: 500, Y: -58, Z: 500}
	m.walked = map[miner.Pos]bool{
		start:   true,
		near:    true,
		edge:    true,
		far:     true,
		veryFar: true,
	}

	req := m.buildPlanRequest(w, minerPlanExplore, start, nil, miner.Pos{})
	for _, keep := range []miner.Pos{start, near, edge} {
		if !m.walked[keep] || !req.opts.Walked[keep] {
			t.Fatalf("expected nearby walked entry %v preserved (live=%v snap=%v)", keep, m.walked[keep], req.opts.Walked[keep])
		}
	}
	for _, drop := range []miner.Pos{far, veryFar} {
		if m.walked[drop] || req.opts.Walked[drop] {
			t.Fatalf("expected distant walked entry %v pruned (live=%v snap=%v)", drop, m.walked[drop], req.opts.Walked[drop])
		}
	}
}

func TestAutoTunnelWalkedAndDebrisMapsPruned(t *testing.T) {
	w := NewWorld(minecraft.GameData{})
	w.Self.Pos = mgl32.Vec3{0.5, 15 + EyeHeight, 0.5}
	w.ScanBlocksNear = func(_ int32, _, _, _, _ float32, _ func(uint32) bool) []BlockHit { return nil }

	m := NewAutoTunnel()
	m.tickCount = 100
	m.lavaIdxOn = true
	cur := miner.Pos{X: 0, Y: 15, Z: 0}
	near := miner.Pos{X: 30, Y: 15, Z: 0}
	far := miner.Pos{X: 150, Y: 15, Z: 0}

	m.walked = map[miner.Pos]bool{cur: true, near: true, far: true}
	s := m.planSearch(w)
	if !m.walked[cur] || !m.walked[near] || !s.walked[near] {
		t.Fatalf("expected nearby walked entries preserved, live=%v snap=%v", m.walked, s.walked)
	}
	if m.walked[far] || s.walked[far] {
		t.Fatalf("expected distant walked entry pruned, live=%v snap=%v", m.walked, s.walked)
	}

	expiredNear := miner.Pos{X: 10, Y: 15, Z: 0}
	activeNear := miner.Pos{X: 20, Y: 15, Z: 0}
	permNear := miner.Pos{X: 25, Y: 15, Z: 0}
	permFar := miner.Pos{X: 200, Y: 15, Z: 0}
	m.debrisSeen = map[miner.Pos]bool{near: true, far: true}
	m.debrisSkip = map[miner.Pos]uint64{
		expiredNear: 100, // expired at tickCount=100
		activeNear:  150, // still active and near
		permNear:    math.MaxUint64,
		permFar:     math.MaxUint64,
	}

	m.rescanDebris(w, cur)
	if !m.debrisSeen[near] || m.debrisSeen[far] {
		t.Fatalf("unexpected debrisSeen after rescan: %v", m.debrisSeen)
	}
	if _, ok := m.debrisSkip[expiredNear]; ok {
		t.Fatalf("expected expired debrisSkip %v removed", expiredNear)
	}
	if _, ok := m.debrisSkip[permFar]; ok {
		t.Fatalf("expected distant permanent debrisSkip %v removed", permFar)
	}
	if _, ok := m.debrisSkip[activeNear]; !ok {
		t.Fatalf("expected active nearby debrisSkip %v preserved", activeNear)
	}
	if _, ok := m.debrisSkip[permNear]; !ok {
		t.Fatalf("expected permanent nearby debrisSkip %v preserved", permNear)
	}
}

func TestAutoTunnelBoreCarvedPrunedBehindTail(t *testing.T) {
	cfg := (boreConfig{Width: 3, Height: 3}).normalized()
	var eng boreEngine
	eng.reset(nil, miner.Pos{X: 0, Y: 64, Z: 0}, miner.Pos{X: 1, Z: 0}, -90)

	// Record 40 slices ahead and advance current slice to 35.
	eng.curSlice = 35
	eng.recordCarvedRange(cfg, 0, 35)

	oldCell := miner.Pos{X: 0, Y: 64, Z: 0}
	justBehindCut := miner.Pos{X: 35 - boreCarvedTail - 1, Y: 64, Z: 0}
	tailCell := miner.Pos{X: 35 - boreCarvedTail, Y: 64, Z: 0}
	curCell := miner.Pos{X: 35, Y: 64, Z: 0}
	if eng.carved[oldCell] || eng.carved[justBehindCut] {
		t.Fatalf("expected cells behind tail pruned, old=%v cut=%v total=%d", eng.carved[oldCell], eng.carved[justBehindCut], len(eng.carved))
	}
	if !eng.carved[tailCell] || !eng.carved[curCell] {
		t.Fatalf("expected tail and current cells preserved, tail=%v cur=%v", eng.carved[tailCell], eng.carved[curCell])
	}
	if maxWant := (boreCarvedTail + 1) * cfg.Width * cfg.Height; len(eng.carved) > maxWant {
		t.Fatalf("expected carved map bounded by %d entries, got %d", maxWant, len(eng.carved))
	}
}

func TestPlacementTrackerLifecycle(t *testing.T) {
	w := NewWorld(minecraft.GameData{})
	w.Inventory = make([]protocol.ItemInstance, 36)
	w.Inventory[0] = protocol.ItemInstance{StackNetworkID: 1, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 10}, Count: 10}}

	var tr placementTracker[protocol.BlockPos, string]
	tr.reset()

	p1 := protocol.BlockPos{1, 64, 0}
	p2 := protocol.BlockPos{2, 64, 0}
	tr.send(p1, 5, 0, "first")
	tr.send(p2, 5, 0, "second")
	tr.uses.note(w, 0, 2, 5)
	if tr.len() != 2 || !tr.busy(p1) || tr.uses.held(w, 0).Stack.Count != 8 {
		t.Fatalf("unexpected initial tracker state: len=%d held=%d", tr.len(), tr.uses.held(w, 0).Stack.Count)
	}

	// Refusal arms refusedAt once; second refusal call does not push it forward.
	_, confirmed := tr.onBlockUpdate(p1, 5, 1, 2, 5, func(string) (bool, bool) { return false, true })
	if confirmed {
		t.Fatalf("expected refusal, not confirmation")
	}
	inf1, _ := tr.get(p1)
	if inf1.refusedAt != 8 {
		t.Fatalf("refusedAt = %d, want 8", inf1.refusedAt)
	}
	if tr.markRefused(p1, 20, 1, 5) {
		t.Fatalf("already-armed refusedAt must not be overwritten")
	}

	// dropRefused drops p1 at tick 8, sets backoff, and returns 1 use to slot 0.
	var dropped []protocol.BlockPos
	tr.dropRefused(8, 12, func(pos protocol.BlockPos, _ inFlightPlacement[string]) {
		dropped = append(dropped, pos)
	})
	if len(dropped) != 1 || dropped[0] != p1 || tr.busy(p1) {
		t.Fatalf("dropRefused unexpected: dropped=%v busy=%v", dropped, tr.busy(p1))
	}
	if !tr.skipped(p1, 11) || tr.skipped(p1, 12) {
		t.Fatalf("expected p1 skipped until tick 12")
	}
	if tr.uses.held(w, 0).Stack.Count != 9 {
		t.Fatalf("expected refused use restored to 9, got %d", tr.uses.held(w, 0).Stack.Count)
	}

	// Confirmation clears p2, fails, and expired skipUntil.
	tr.fails[p2] = 2
	tr.skip(p2, 10)
	_, confirmed = tr.onBlockUpdate(p2, 10, 1, 2, 10, func(string) (bool, bool) { return true, false })
	if !confirmed || tr.busy(p2) || tr.fails[p2] != 0 || tr.skipped(p2, 5) {
		t.Fatalf("expected confirmation to clear p2 state")
	}

	// reap with refuseOnExpire=false leaves slot count untouched; recordFail backs off on threshold.
	p3 := protocol.BlockPos{3, 64, 0}
	tr.send(p3, 10, 0, "third")
	expired := 0
	tr.reap(25, 10, false, nil, func(pos protocol.BlockPos, _ inFlightPlacement[string]) bool {
		expired++
		return tr.recordFail(pos, 2, 40) == false
	})
	if expired != 1 || tr.busy(p3) || tr.uses.held(w, 0).Stack.Count != 9 {
		t.Fatalf("reap unexpected: expired=%d busy=%v held=%d", expired, tr.busy(p3), tr.uses.held(w, 0).Stack.Count)
	}
	if !tr.recordFail(p3, 2, 40) || !tr.skipped(p3, 39) {
		t.Fatalf("expected recordFail to skip p3 on second failure")
	}

	// settleUses clears stale pending count even when idle timer begins at tick 0.
	tr.uses.slots[0].pending = 1
	tr.uses.slots[0].idle = 0
	tr.settleUses(0)
	if tr.uses.slots[0].idle != 1 {
		t.Fatalf("expected idle marker set to tick+1=1 at tick 0, got %d", tr.uses.slots[0].idle)
	}
	tr.settleUses(builderUsesGraceTicks)
	if tr.uses.slots[0].pending != 0 {
		t.Fatalf("expected pending cleared after grace ticks, got %d", tr.uses.slots[0].pending)
	}
}

type failingCtx struct {
	fakeCtx
	sendErr error
}

func (c *failingCtx) SendToServer(pk packet.Packet) error {
	if c.sendErr != nil {
		return c.sendErr
	}
	return c.fakeCtx.SendToServer(pk)
}

func TestMoveToHotbarWithCustomDestAndCallbacks(t *testing.T) {
	newWorld := func(dstItem protocol.ItemInstance) (*World, *fakeCtx) {
		w := NewWorld(minecraft.GameData{})
		w.Self.RuntimeID = 1
		w.ItemNames[10] = "minecraft:cobblestone"
		w.ItemNames[11] = "minecraft:dirt"
		w.Inventory = make([]protocol.ItemInstance, 36)
		w.Inventory[5] = dstItem
		w.Inventory[12] = protocol.ItemInstance{StackNetworkID: 77, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 10}, Count: 32}}
		w.Inv.state = 2
		return w, &fakeCtx{}
	}

	// 1. Place into custom empty slot + OK callback.
	w, ctx := newWorld(protocol.ItemInstance{})
	var okID int32
	dst, reqID, err := w.moveToHotbarWith(ctx, 12, "Test", hotbarMoveOpts{
		pickDest: func(*World) (int, bool) { return 5, true },
		quiet:    true,
		onOK:     func(id int32, _ protocol.ItemStackResponse) { okID = id },
	})
	if err != nil || dst != 5 || w.Inventory[5].Stack.Count != 32 || w.Inventory[12].Stack.Count != 0 {
		t.Fatalf("place failed: err=%v dst=%d hotbar=%+v main=%+v", err, dst, w.Inventory[5], w.Inventory[12])
	}
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || len(reqs[0].Requests) != 1 || len(reqs[0].Requests[0].Actions) != 1 {
		t.Fatalf("expected 1 ItemStackRequest, got %+v", reqs)
	}
	if _, ok := reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction); !ok {
		t.Fatalf("expected PlaceStackRequestAction for empty dst, got %T", reqs[0].Requests[0].Actions[0])
	}
	w.Inv.ObserveServer(ctx, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status:    protocol.ItemStackResponseStatusOK,
		RequestID: reqID,
	}}})
	if okID != reqID {
		t.Fatalf("onOK got %d, want %d", okID, reqID)
	}

	// 2. Swap into occupied custom slot + rejection rollback + client sync + onFail.
	dirt := protocol.ItemInstance{StackNetworkID: 55, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 11}, Count: 4}}
	w, ctx = newWorld(dirt)
	var failID int32
	_, reqID, err = w.moveToHotbarWith(ctx, 12, "Test", hotbarMoveOpts{
		pickDest: func(*World) (int, bool) { return 5, true },
		quiet:    true,
		onFail:   func(id int32, _ string) { failID = id },
	})
	if err != nil {
		t.Fatalf("swap failed: %v", err)
	}
	reqs = sentTo[*packet.ItemStackRequest](ctx.toServer)
	if _, ok := reqs[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction); !ok {
		t.Fatalf("expected SwapStackRequestAction for occupied dst, got %T", reqs[0].Requests[0].Actions[0])
	}
	w.Inv.ObserveServer(ctx, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status:    protocol.ItemStackResponseStatusError,
		RequestID: reqID,
	}}})
	if failID != reqID || w.Inventory[5].StackNetworkID != 55 || w.Inventory[12].StackNetworkID != 77 {
		t.Fatalf("rejection rollback failed: failID=%d hotbar=%+v main=%+v", failID, w.Inventory[5], w.Inventory[12])
	}

	// 3. Send failure leaves inventory untouched and calls onFail.
	w, _ = newWorld(dirt)
	fctx := &failingCtx{sendErr: errors.New("offline")}
	failCalled := false
	if _, _, err := w.moveToHotbarWith(fctx, 12, "Test", hotbarMoveOpts{
		pickDest: func(*World) (int, bool) { return 5, true },
		quiet:    true,
		onFail:   func(_ int32, _ string) { failCalled = true },
	}); err == nil || !failCalled || w.Inventory[5].StackNetworkID != 55 || w.Inventory[12].StackNetworkID != 77 {
		t.Fatalf("send failure unexpected: err=%v failCalled=%v hotbar=%+v main=%+v", err, failCalled, w.Inventory[5], w.Inventory[12])
	}
}

func TestMoveOwnerCoordination(t *testing.T) {
	w := NewWorld(minecraft.GameData{})
	if w.Self.Moving() || w.Self.MoveConflictName(moveOwnerMiner) != "" {
		t.Fatalf("fresh Self should not be moving")
	}
	w.Self.setMoveOwner(moveOwnerPacketMove, true)
	if !w.Self.Moving() || w.Self.MovingByOther(moveOwnerPacketMove) || !w.Self.MovingByOther(moveOwnerAutoTunnel) {
		t.Fatalf("unexpected moveOwner flags for packetmove")
	}
	if got := w.Self.MoveConflictName(moveOwnerElytra); got != "PacketMove" {
		t.Fatalf("MoveConflictName = %q, want PacketMove", got)
	}

	at := NewAutoTunnel()
	if got := at.movementConflict(w); got != "PacketMove" {
		t.Fatalf("AutoTunnel.movementConflict = %q, want PacketMove", got)
	}
	sf := NewSurface()
	if got := sf.movementConflict(w); got != "PacketMove" {
		t.Fatalf("Surface.movementConflict = %q, want PacketMove", got)
	}
	pm := NewPacketMove()
	if pm.minerMoving(w) {
		t.Fatalf("PacketMove should not conflict with itself")
	}
	el := NewElytra()
	if got := el.otherMover(w); got != "PacketMove" {
		t.Fatalf("Elytra.otherMover = %q, want PacketMove", got)
	}
	ab := NewAutoBuilder()
	if !ab.movementOwned(w) {
		t.Fatalf("AutoBuilder.movementOwned should report true while PacketMove owns movement")
	}

	w.Self.clearModuleClaims()
	if w.Self.Moving() {
		t.Fatalf("clearModuleClaims must clear activeMoves")
	}
}
