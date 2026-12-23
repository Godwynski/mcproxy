package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	tBread      = 62
	tRotten     = 63
	tSpiderEye  = 64
	tGoldApple  = 65
	tIronPick   = 66
	tCobbledDsl = 67
)

func registerSupplyItems(w *World) {
	w.ItemNames[tBread] = "minecraft:bread"
	w.ItemNames[tRotten] = "minecraft:rotten_flesh"
	w.ItemNames[tSpiderEye] = "minecraft:spider_eye"
	w.ItemNames[tGoldApple] = "minecraft:golden_apple"
	w.ItemNames[tIronPick] = "minecraft:iron_pickaxe"
	w.ItemNames[tCobbledDsl] = "minecraft:cobbled_deepslate"
}

// newSupplyEnv is a packet-mode miner in a deepslate box with an ore 6 blocks south.
func newSupplyEnv(t *testing.T) (*minerTestEnv, miner.Pos) {
	env := newPacketMinerEnv(t)
	registerSupplyItems(env.w)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	return env, ore
}

func startMiner(t *testing.T, env *minerTestEnv) {
	t.Helper()
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
}

// serve plays the server's side of the inventory screen for packets sent since index from: it opens the
// inventory on Interact(OpenInventory) and acknowledges ContainerClose. Neither answer may reach the client.
func (e *minerTestEnv) serve(from int) {
	for i := from; i < len(e.ctx.toServer); i++ {
		var answer packet.Packet
		switch p := e.ctx.toServer[i].(type) {
		case *packet.Interact:
			if p.ActionType == packet.InteractActionOpenInventory {
				if e.invRefuse {
					continue
				}
				answer = &packet.ContainerOpen{WindowID: 2, ContainerType: 0xff} // as BDS 1.26 answers
			}
		case *packet.ContainerClose:
			answer = &packet.ContainerClose{WindowID: p.WindowID, ContainerType: p.ContainerType}
		}
		if answer == nil {
			continue
		}
		if out, drop := e.mgr.HandleServer(answer); !drop || out != nil {
			e.t.Fatalf("%T for the miner's hidden inventory reached the client", answer)
		}
	}
}

// stepCollect runs one tick (with the server answering) and returns what was sent to the server.
func stepCollect(env *minerTestEnv) []packet.Packet {
	n := len(env.ctx.toServer)
	env.step()
	env.serve(n)
	return append([]packet.Packet(nil), env.ctx.toServer[n:]...)
}

// respond delivers the server's ItemStackResponse and answers the inventory close that follows.
func respond(env *minerTestEnv, pk *packet.ItemStackResponse) (packet.Packet, bool) {
	n := len(env.ctx.toServer)
	out, drop := env.mgr.HandleServer(pk)
	env.serve(n)
	return out, drop
}

func eatStart(p *packet.PlayerAuthInput) (protocol.UseItemTransactionData, bool) {
	d, ok := p.ItemInteractionData.Value()
	if !ok || !p.InputData.Load(packet.InputFlagStartUsingItem) || d.ActionType != protocol.UseItemActionClickAir {
		return d, false
	}
	return d, true
}

func consumeOf(pks []packet.Packet) (*protocol.ReleaseItemTransactionData, bool) {
	for _, tx := range sentTo[*packet.InventoryTransaction](pks) {
		if r, ok := tx.TransactionData.(*protocol.ReleaseItemTransactionData); ok && r.ActionType == protocol.ReleaseItemActionConsume {
			return r, true
		}
	}
	return nil, false
}

func stackRequests(pks []packet.Packet) []protocol.ItemStackRequest {
	var out []protocol.ItemStackRequest
	for _, r := range sentTo[*packet.ItemStackRequest](pks) {
		out = append(out, r.Requests...)
	}
	return out
}

func saidContains(env *minerTestEnv, s string) bool {
	for _, l := range env.ctx.said {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

func TestMinerEatsHotbarFoodStandingStillThenResumes(t *testing.T) {
	env, ore := newSupplyEnv(t)
	env.w.Inventory[4] = item(tBread, 3)
	startMiner(t, env)
	// Get hungry mid-stride, so eating has to wait for the puppet to stop.
	walking := func() bool {
		v := env.mod.pup.body.vel
		return mgl32.Vec2{v[0], v[2]}.Len() > 0.05
	}
	for i := 0; i < 300 && (env.mod.pup == nil || !walking()); i++ {
		env.step()
	}
	if env.mod.pup == nil || !env.mod.pup.engaged || !walking() {
		t.Fatalf("puppet never walked")
	}

	env.w.Self.Hunger = 10
	var equipped bool
	var startTick int
	var startPos mgl32.Vec3
	for i := 0; i < 60 && startTick == 0; i++ {
		prevPos := env.lastInput.Position
		sent := stepCollect(env)
		for _, eq := range sentTo[*packet.MobEquipment](sent) {
			equipped = equipped || eq.HotBarSlot == 4
		}
		if d, ok := eatStart(env.lastInput); ok {
			if d.HotBarSlot != 4 || env.w.ItemName(d.HeldItem) != "minecraft:bread" {
				t.Fatalf("eating slot %d item %s, want bread in slot 4", d.HotBarSlot, env.w.ItemName(d.HeldItem))
			}
			if d := env.lastInput.Position.Sub(prevPos); (mgl32.Vec2{d[0], d[2]}).Len() > 1e-3 {
				t.Fatalf("started eating while still moving %.3f blocks/tick", (mgl32.Vec2{d[0], d[2]}).Len())
			}
			startTick, startPos = i+1, env.lastInput.Position
		}
	}
	if startTick == 0 || !equipped {
		t.Fatalf("never started eating (equipped slot 4: %v); state=%s reason=%q", equipped, env.mod.state, env.mod.pauseReason)
	}
	if env.mod.state != minerStatePaused || env.mod.pauseReason != "eating" {
		t.Fatalf("state %s/%q while eating, want paused/eating", env.mod.state, env.mod.pauseReason)
	}

	ticks := 0
	for ; ticks < 60; ticks++ {
		sent := stepCollect(env)
		if env.lastInput.Position != startPos {
			t.Fatalf("moved while eating: %v -> %v (the server slows a player using an item)", startPos, env.lastInput.Position)
		}
		if r, ok := consumeOf(sent); ok {
			if r.HotBarSlot != 4 {
				t.Fatalf("consumed slot %d, want 4", r.HotBarSlot)
			}
			break
		}
	}
	if ticks < 32 || ticks >= 60 {
		t.Fatalf("consumed after %d ticks, want 32-59 (bread takes 32)", ticks+1)
	}

	// The server applies the food; the miner goes back to work.
	env.w.Self.Hunger = 15
	env.w.Inventory[4] = item(tBread, 2)
	for i := 0; i < 500 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("did not resume mining after eating; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
}

func TestMinerMovesFoodFromInventoryIntoHotbar(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[20] = item(tBread, 5)
	startMiner(t, env)
	env.step()
	env.w.Self.Hunger = 12

	var reqs []protocol.ItemStackRequest
	for i := 0; i < 5 && len(reqs) == 0; i++ {
		reqs = stackRequests(stepCollect(env))
	}
	if len(reqs) != 1 || len(reqs[0].Actions) != 1 {
		t.Fatalf("stack requests %+v, want one move", reqs)
	}
	place, ok := reqs[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok || place.Source.Slot != 20 || place.Source.Container.ContainerID != protocol.ContainerInventory ||
		place.Destination.Slot != 2 || place.Destination.Container.ContainerID != protocol.ContainerHotBar || place.Count != 5 {
		t.Fatalf("move = %#v, want 5 bread from inventory 20 to empty hotbar 2", reqs[0].Actions[0])
	}
	if env.w.ItemName(env.w.Inventory[2]) != "minecraft:bread" || env.w.Inventory[20].Stack.Count != 0 {
		t.Fatalf("local inventory not updated: hotbar2=%s inv20=%d", env.w.ItemName(env.w.Inventory[2]), env.w.Inventory[20].Stack.Count)
	}

	// The server's answer is the miner's own: consumed, and it fixes the stack ID.
	out, drop := respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status: protocol.ItemStackResponseStatusOK, RequestID: reqs[0].RequestID,
		ContainerInfo: []protocol.StackResponseContainerInfo{{
			Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
			SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: 2, HotbarSlot: 2, Count: 5, StackNetworkID: 777}},
		}},
	}}})
	if !drop || out != nil {
		t.Fatalf("miner's stack response reached the client: %v %v", out, drop)
	}
	if env.w.Inventory[2].StackNetworkID != 777 {
		t.Fatalf("stack id = %d, want 777 from the response", env.w.Inventory[2].StackNetworkID)
	}
	for i := 0; i < 60; i++ {
		env.step()
		if d, ok := eatStart(env.lastInput); ok {
			if d.HotBarSlot != 2 || d.HeldItem.StackNetworkID != 777 {
				t.Fatalf("eating slot %d stack %d, want slot 2 stack 777", d.HotBarSlot, d.HeldItem.StackNetworkID)
			}
			return
		}
	}
	t.Fatalf("never ate the moved bread; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
}

func TestMinerUndoesARejectedInventoryMove(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[20] = item(tBread, 5)
	startMiner(t, env)
	env.w.Self.Hunger = 12
	var reqs []protocol.ItemStackRequest
	for i := 0; i < 5 && len(reqs) == 0; i++ {
		reqs = stackRequests(stepCollect(env))
	}
	if len(reqs) != 1 {
		t.Fatalf("want one move, got %d", len(reqs))
	}
	nClient := len(env.ctx.toClient)
	_, drop := respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: 1, RequestID: reqs[0].RequestID}}})
	if !drop {
		t.Fatalf("rejection forwarded to the client")
	}
	if env.w.ItemName(env.w.Inventory[20]) != "minecraft:bread" || env.w.Inventory[2].Stack.Count != 0 {
		t.Fatalf("not undone: inv20=%s hotbar2 count=%d", env.w.ItemName(env.w.Inventory[20]), env.w.Inventory[2].Stack.Count)
	}
	restored := map[uint32]bool{}
	for _, s := range sentTo[*packet.InventorySlot](env.ctx.toClient[nClient:]) {
		restored[s.Slot] = true
	}
	if !restored[2] || !restored[20] {
		t.Fatalf("client not told about the undo: %v", restored)
	}
	// It waits before trying again instead of spamming the server.
	for i := 0; i < 20; i++ {
		if r := stackRequests(stepCollect(env)); len(r) != 0 {
			t.Fatalf("retried %d ticks after a rejection", i+1)
		}
	}
}

func TestMinerNeverEatsPoisonAndStopsWhenOutOfFood(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[3] = item(tRotten, 10)
	env.w.Inventory[4] = item(tSpiderEye, 4)
	env.w.Inventory[5] = item(tGoldApple, 1) // only for emergencies
	startMiner(t, env)
	env.w.Self.Hunger = 6 // below minHunger (8)
	for i := 0; i < 5; i++ {
		sent := stepCollect(env)
		if _, ok := eatStart(env.lastInput); ok {
			t.Fatalf("ate something with only rotten flesh / spider eye / golden apple at full health")
		}
		if len(stackRequests(sent)) != 0 {
			t.Fatalf("moved items looking for food")
		}
	}
	if env.mod.state != minerStateHalted || !saidContains(env, "out of food") {
		t.Fatalf("state %s said %v, want halted 'out of food'", env.mod.state, env.ctx.said)
	}
}

func TestMinerGoesHomeWhenOutOfFood(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	env.mod.home, env.mod.hasHome = miner.Pos{X: 0, Y: -58, Z: -1}, true
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: -1}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: -1}, "minecraft:air")
	env.w.Self.Hunger = 6
	env.step()
	if env.mod.state != minerStateReturn || !saidContains(env, "out of food") {
		t.Fatalf("state %s said %v, want return 'out of food'", env.mod.state, env.ctx.said)
	}
	for i := 0; i < 200 && env.mod.state != minerStateHalted; i++ {
		env.step()
	}
	if env.feet != env.mod.home || !saidContains(env, "returned home") {
		t.Fatalf("feet %v (home %v) said %v", env.feet, env.mod.home, env.ctx.said)
	}
}

func TestMinerEatsGoldenAppleOnlyWhenCritical(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[5] = item(tGoldApple, 1)
	startMiner(t, env)
	env.w.Self.Health = 6 // below minHealth (10), hunger full: only a golden apple helps
	for i := 0; i < 40; i++ {
		env.step()
		if d, ok := eatStart(env.lastInput); ok {
			if d.HotBarSlot != 5 {
				t.Fatalf("ate slot %d, want the golden apple in 5", d.HotBarSlot)
			}
			return
		}
	}
	t.Fatalf("did not eat the golden apple at health 6; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
}

func TestMinerWaitsToHealOnlyWhileHealthRecovers(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	env.w.Self.Health = 6
	// Regenerating 1 HP every 80 ticks: keep waiting.
	for i := 1; i <= 500; i++ {
		if i%80 == 0 {
			env.w.Self.Health++
		}
		env.step()
		if env.mod.state != minerStatePaused || env.mod.pauseReason != "vitals" {
			t.Fatalf("tick %d: state %s/%q while healing (health %.0f), want paused/vitals", i, env.mod.state, env.mod.pauseReason, env.w.Self.Health)
		}
	}
	// No healing at all: stop waiting.
	for i := 0; i < minerHealWaitTicks+5 && env.mod.state != minerStateHalted; i++ {
		env.step()
	}
	if env.mod.state != minerStateHalted || !saidContains(env, "health is not recovering") {
		t.Fatalf("state %s said %v, want halted 'health is not recovering'", env.mod.state, env.ctx.said)
	}
}

func TestMinerMovesAPlainPickFromInventoryAndMinesWithIt(t *testing.T) {
	env, ore := newSupplyEnv(t)
	env.w.Inventory[0], env.w.Inventory[1] = protocol.ItemInstance{}, protocol.ItemInstance{}
	env.w.Inventory[15] = item(tIronPick, 1) // unenchanted, outside the hotbar
	startMiner(t, env)
	var reqs []protocol.ItemStackRequest
	for i := 0; i < 5 && len(reqs) == 0; i++ {
		reqs = stackRequests(stepCollect(env))
	}
	if env.mod.state == minerStateHalted {
		t.Fatalf("halted instead of moving the pick: %v", env.ctx.said)
	}
	if len(reqs) != 1 {
		t.Fatalf("want one move, got %+v", reqs)
	}
	place, ok := reqs[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok || place.Source.Slot != 15 || place.Destination.Container.ContainerID != protocol.ContainerHotBar {
		t.Fatalf("move = %#v, want the iron pick from slot 15 into the hotbar", reqs[0].Actions[0])
	}
	respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: reqs[0].RequestID}}})
	for i := 0; i < 900 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" || env.brokenTools[ore] != "minecraft:iron_pickaxe" {
		t.Fatalf("ore %s broken with %q, want air via iron pickaxe; state=%s said=%v", env.block(ore), env.brokenTools[ore], env.mod.state, env.ctx.said)
	}
}

func TestMinerDropsJunkBehindItBeforeTheInventoryFills(t *testing.T) {
	env, ore := newSupplyEnv(t)
	for i := 2; i < 35; i++ {
		env.w.Inventory[i] = item(tCobbledDsl, 64)
	}
	env.w.Inventory[30] = item(tCobbledDsl, 12) // smaller stack: the 64s go first
	startMiner(t, env)
	var drop *protocol.DropStackRequestAction
	var dropID int32
	var before *packet.PlayerAuthInput
	for i := 0; i < 40 && drop == nil; i++ {
		prev := env.lastInput
		for _, r := range stackRequests(stepCollect(env)) {
			if d, ok := r.Actions[0].(*protocol.DropStackRequestAction); ok {
				drop, dropID, before = d, r.RequestID, prev
			}
		}
	}
	if drop == nil {
		t.Fatalf("never dropped junk with one free slot; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
	if drop.Source.Slot < 9 || drop.Count != 64 || drop.Source.Container.ContainerID != protocol.ContainerInventory {
		t.Fatalf("dropped %d from container %d slot %d, want a full 64 stack from the main inventory", drop.Count, drop.Source.Container.ContainerID, drop.Source.Slot)
	}
	// The input the server had when the drop arrived faced back along the tunnel (mining +Z) and a little
	// up, so the stack flies out of pickup range.
	if before == nil || before.Pitch > -5 || before.Pitch < -20 || (before.Yaw > -150 && before.Yaw < 150) {
		t.Fatalf("drop thrown facing yaw %.0f pitch %.0f, want back (|yaw|≈180) and 5-20° up", before.Yaw, before.Pitch)
	}
	respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: dropID}}})
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		if r := stackRequests(stepCollect(env)); len(r) != 0 {
			t.Fatalf("dropped again with two free slots: %+v", r)
		}
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("did not resume mining after dropping junk; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
}

func TestMinerKeepsTheLastFillerStack(t *testing.T) {
	w := testWorld()
	registerSupplyItems(w)
	w.Inventory[10] = item(tCobbledDsl, 64)
	if _, ok := minerJunkSlotWith(w, false); ok {
		t.Fatalf("would drop the only filler stack")
	}
	w.Inventory[11] = item(tCobbledDsl, 30)
	if s, ok := minerJunkSlotWith(w, false); !ok || s != 10 {
		t.Fatalf("junk slot %d %v, want the bigger stack 10", s, ok)
	}
}

func TestMinerFindFoodRanksWithoutWaste(t *testing.T) {
	w := testWorld()
	registerSupplyItems(w)
	w.Inventory[2] = item(12, 4)      // cooked beef: 8
	w.Inventory[20] = item(tBread, 4) // bread: 5
	w.Inventory[6] = item(tGoldApple, 1)
	w.Self.Hunger = 15 // needs 5: bread fits, beef wastes 3
	if s, _, ok := minerFindFood(w, false); !ok || s != 20 {
		t.Fatalf("hunger 15: slot %d, want bread (20)", s)
	}
	w.Self.Hunger = 8 // needs 12: beef fills more
	if s, _, ok := minerFindFood(w, false); !ok || s != 2 {
		t.Fatalf("hunger 8: slot %d, want beef (2)", s)
	}
	if s, f, ok := minerFindFood(w, true); !ok || s != 6 || !f.emergency {
		t.Fatalf("critical: slot %d, want the golden apple (6)", s)
	}
	w.Self.Hunger = 20
	w.Inventory[6] = protocol.ItemInstance{}
	if s, _, ok := minerFindFood(w, true); ok {
		t.Fatalf("full hunger: picked slot %d, but only golden apples can be eaten", s)
	}
}

func TestMinerStandsStillWhileAutoEatEats(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	for i := 0; i < 20; i++ {
		env.step()
	}
	env.w.Self.setSlotBorrow(slotBorrowAutoEat, true)
	for i := 0; i < 12; i++ {
		env.step()
	}
	p0 := env.lastInput.Position
	env.step()
	if env.mod.pauseReason != "eating" || env.lastInput.Position != p0 {
		t.Fatalf("reason %q moved %v -> %v while AutoEat eats", env.mod.pauseReason, p0, env.lastInput.Position)
	}
}

func TestMinerUsesAWornPickOnlyOnTheWayHome(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[1] = protocol.ItemInstance{}
	env.w.Inventory[0] = enchantedItem(60, 1561-5) // 5 uses left
	if _, ok := env.mod.pickSlot(env.w, true); ok {
		t.Fatalf("mining with a 5-use pick (reserve is 10)")
	}
	env.mod.state = minerStateReturn
	if s, ok := env.mod.pickSlot(env.w, true); !ok || s != 0 {
		t.Fatalf("returning home: pick %d %v, want the worn pick", s, ok)
	}
}

func TestWorldTracksTheMovementAttribute(t *testing.T) {
	w := testWorld()
	w.ObserveServer(&packet.UpdateAttributes{EntityRuntimeID: 1, Attributes: []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:movement", Value: 0.07}}}})
	w.ObserveServer(&packet.UpdateAttributes{EntityRuntimeID: 99, Attributes: []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:movement", Value: 0.3}}}})
	if w.Self.MoveSpeed != 0.07 {
		t.Fatalf("move speed %v, want 0.07 (and others' attributes ignored)", w.Self.MoveSpeed)
	}
}

func TestDurabilityLeavesToolJobsAlone(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDurability()
	_ = m.OnEnable(ctx, w)
	w.ItemNames[21] = "minecraft:mace"
	w.Inventory[0] = damagedItem(21, 451)
	w.Self.setToolJob(toolJobMiner, true)
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.MobEquipment](ctx.toServer)) != 0 || w.Self.HeldSlot != 0 {
		t.Fatalf("swapped the tool away from a running miner")
	}
	if len(ctx.said) != 1 {
		t.Fatalf("still warns: said=%v", ctx.said)
	}
}

func TestMinerStartsEatingOnlyOnceThePuppetHasStopped(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[4] = item(tBread, 3)
	m := env.mod
	m.pup = newPuppet()
	m.pup.engage(env.w, env.w.Self.Pos, 0)
	m.startEat(env.ctx, env.w, 4, minerFoods["bread"])
	m.pup.body.vel = mgl32.Vec3{0, -0.0784, 0.08}
	in := authInput(env.w.Self.Pos, 1)
	m.supplyInput(env.ctx, env.w, in)
	if _, ok := eatStart(in); ok || m.sup.eatStarted {
		t.Fatalf("started using food while the server-side player still moves")
	}
	m.pup.body.vel = mgl32.Vec3{0, -0.0784, 0}
	in = authInput(env.w.Self.Pos, 2)
	m.supplyInput(env.ctx, env.w, in)
	if d, ok := eatStart(in); !ok || d.HotBarSlot != 4 {
		t.Fatalf("did not start eating once stopped: %+v", in.ItemInteractionData)
	}
}

func TestMinerOpensTheInventoryServerSideAroundAMove(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[0], env.w.Inventory[1] = protocol.ItemInstance{}, protocol.ItemInstance{}
	env.w.Inventory[15] = item(tIronPick, 1)
	startMiner(t, env)
	var sent []packet.Packet
	for i := 0; i < 5 && len(stackRequests(sent)) == 0; i++ {
		sent = append(sent, stepCollect(env)...)
	}
	order := ""
	var reqID int32
	for _, pk := range sent {
		switch p := pk.(type) {
		case *packet.Interact:
			if p.ActionType == packet.InteractActionOpenInventory && p.TargetEntityRuntimeID == env.w.Self.RuntimeID {
				order += "open,"
			}
		case *packet.ItemStackRequest:
			order += "move,"
			reqID = p.Requests[0].RequestID
		case *packet.ContainerClose:
			order += "close,"
		}
	}
	if order != "open,move," {
		t.Fatalf("sent %q before the answer, want open then move (and no close yet)", order)
	}
	n := len(env.ctx.toServer)
	respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: reqID}}})
	closes := sentTo[*packet.ContainerClose](env.ctx.toServer[n:])
	if len(closes) != 1 || closes[0].WindowID != 2 || closes[0].ContainerType != 0xf7 {
		t.Fatalf("closes after the answer = %+v, want one for the inventory", closes)
	}
	// The player's own inventory close afterwards still reaches the client.
	if out, drop := env.mgr.HandleServer(&packet.ContainerClose{WindowID: 2, ContainerType: 0xf7}); drop || out == nil {
		t.Fatalf("swallowed a ContainerClose the miner did not cause")
	}
}

func TestMinerGivesUpWhenTheServerNeverOpensTheInventory(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.invRefuse = true
	env.w.Inventory[0], env.w.Inventory[1] = protocol.ItemInstance{}, protocol.ItemInstance{}
	env.w.Inventory[15] = item(tIronPick, 1)
	startMiner(t, env)
	opens := 0
	for i := 0; i < 600 && env.mod.state != minerStateHalted; i++ {
		sent := stepCollect(env)
		if len(stackRequests(sent)) != 0 {
			t.Fatalf("sent a move without an open inventory")
		}
		for _, in := range sentTo[*packet.Interact](sent) {
			if in.ActionType == packet.InteractActionOpenInventory {
				opens++
			}
		}
	}
	if opens != minerInvMaxFails || env.mod.state != minerStateHalted || !saidContains(env, "no usable pickaxe") {
		t.Fatalf("opens=%d state=%s said=%v, want %d tries then halt 'no usable pickaxe'", opens, env.mod.state, env.ctx.said, minerInvMaxFails)
	}
}

func TestMinerRetriesARejectedPickMoveBeforeGivingUp(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[0], env.w.Inventory[1] = protocol.ItemInstance{}, protocol.ItemInstance{}
	env.w.Inventory[15] = item(tIronPick, 1)
	startMiner(t, env)
	tries := 0
	for i := 0; i < 600 && env.mod.state != minerStateHalted; i++ {
		for _, r := range stackRequests(stepCollect(env)) {
			tries++
			respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: 49, RequestID: r.RequestID}}})
		}
		if tries == 1 && env.mod.state == minerStateHalted {
			t.Fatalf("halted after the first rejection")
		}
	}
	if tries != minerInvMaxFails || env.mod.state != minerStateHalted || !saidContains(env, "keeps rejecting") {
		t.Fatalf("tries=%d state=%s said=%v, want %d tries then halt", tries, env.mod.state, env.ctx.said, minerInvMaxFails)
	}
}

func TestMinerDropsJunkAtMostOncePerInterval(t *testing.T) {
	env, _ := newSupplyEnv(t)
	// A long tunnel to a far ore keeps the miner busy for the whole interval.
	env.fillBox(-6, -60, -2, 6, -54, 70, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 40}, "minecraft:deepslate_diamond_ore")
	for i := 2; i < 35; i++ {
		env.w.Inventory[i] = item(tCobbledDsl, 64)
	}
	startMiner(t, env)
	drops := func(pks []packet.Packet) (n int, id int32, slot int) {
		for _, r := range stackRequests(pks) {
			if d, ok := r.Actions[0].(*protocol.DropStackRequestAction); ok {
				n, id, slot = n+1, r.RequestID, int(d.Source.Slot)
			}
		}
		return
	}
	var id int32
	var slot int
	for i := 0; i < 40 && id == 0; i++ {
		_, id, slot = drops(stepCollect(env))
	}
	if id == 0 {
		t.Fatalf("never dropped")
	}
	respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: id}}})
	env.w.Inventory[slot] = item(tCobbledDsl, 64) // the stack was picked up again
	for i := 0; i < minerDropIntervalTicks-20; i++ {
		if n, _, _ := drops(stepCollect(env)); n != 0 {
			t.Fatalf("dropped again %d ticks after the last drop", i+1)
		}
	}
	got := false
	for i := 0; i < 80 && !got; i++ {
		n, _, _ := drops(stepCollect(env))
		got = n > 0
	}
	if !got {
		t.Fatalf("never dropped again after the interval with one free slot; state=%s reason=%q free=%d said=%v", env.mod.state, env.mod.pauseReason, env.w.FreeSlots(), env.ctx.said)
	}
}

// In packet mode the camera never turns, so explore must not keep heading where the user looks: a
// blocked direction is swapped for the next one instead of failing until the miner halts.
func TestMinerExploresAroundABlockedDirection(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.fillBox(-30, -62, -3, 30, -53, 10, "minecraft:deepslate")
	env.fillBox(-6, -62, 1, 6, -53, 3, "minecraft:bedrock") // a wall the camera (+Z) faces
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	startMiner(t, env)
	start := env.feet
	for i := 0; i < 400; i++ {
		env.step()
		if env.mod.state == minerStateHalted {
			t.Fatalf("halted at %v: %v", env.feet, env.ctx.said)
		}
	}
	if d := env.feet.X - start.X; d < 4 && d > -4 {
		t.Fatalf("feet %v: did not explore sideways past the wall (start %v)", env.feet, start)
	}
}

func TestMinerNeverThrowsAwayNamedStacks(t *testing.T) {
	w := testWorld()
	registerSupplyItems(w)
	named := item(tCobbledDsl, 64)
	named.Stack.NBTData = map[string]any{"display": map[string]any{"Name": "base marker"}}
	w.Inventory[10] = named
	w.Inventory[11] = item(tCobbledDsl, 20)
	w.Inventory[12] = item(tCobbledDsl, 10)
	if s, ok := minerJunkSlotWith(w, false); !ok || s != 11 {
		t.Fatalf("junk slot %d %v, want the biggest plain stack 11, never the named 64", s, ok)
	}
}

func TestMinerNeverEatsEnchantedGoldenApples(t *testing.T) {
	w := testWorld()
	registerSupplyItems(w)
	w.ItemNames[68] = "minecraft:enchanted_golden_apple"
	w.Inventory[3] = item(68, 2)
	w.Self.Hunger = 4
	if s, _, ok := minerFindFood(w, true); ok {
		t.Fatalf("picked slot %d: an enchanted golden apple even when critical", s)
	}
	w.Inventory[5] = item(tGoldApple, 1)
	if s, _, ok := minerFindFood(w, true); !ok || s != 5 {
		t.Fatalf("critical with a plain golden apple: slot %d %v, want 5", s, ok)
	}
}

// Live 2026-12-15: a slot freed by a drop filled again before the drop interval ended, and the
// miner stopped with "inventory full" while three netherrack stacks were still on the hotbar.
func TestMinerFullInventoryDropsJunkInsteadOfStopping(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.fillBox(-6, -60, -2, 6, -54, 70, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 40}, "minecraft:deepslate_diamond_ore")
	for i := 2; i < 36; i++ {
		env.w.Inventory[i] = item(tCobbledDsl, 64)
	}
	startMiner(t, env)
	drops := 0
	for i := 0; i < 120 && drops < 2; i++ {
		for _, r := range stackRequests(stepCollect(env)) {
			d, ok := r.Actions[0].(*protocol.DropStackRequestAction)
			if !ok {
				continue
			}
			drops++
			respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: r.RequestID}}})
			env.w.Inventory[d.Source.Slot] = item(tCobbledDsl, 64) // filled again: still no free slot
		}
		if env.mod.state == minerStateHalted {
			t.Fatalf("stopped with junk left to drop: said=%v", env.ctx.said)
		}
	}
	if drops < 2 {
		t.Fatalf("dropped %d times with a full inventory inside the drop interval, want 2", drops)
	}

	// Nothing left to throw away: now "inventory full" is right.
	for i := 2; i < 36; i++ {
		env.w.Inventory[i] = item(tIronPick, 1) // keepers that cannot be merged either
	}
	for i := 0; i < 40 && env.mod.state != minerStateHalted; i++ {
		stepCollect(env)
	}
	if env.mod.state != minerStateHalted || !saidContains(env, "inventory full") {
		t.Fatalf("full of keepers: state=%s said=%v", env.mod.state, env.ctx.said)
	}
}

// A run that would end at its first tick is refused with the reason, instead of "started" and then "stopped",
// and Quit On Stop does not throw the player out for it.
func TestDiamondMinerRefusesAStartThatCannotLast(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(m *DiamondMiner, w *World)
		miner, box string // the reason said, "" when it starts
	}{
		{"all there", func(*DiamondMiner, *World) {}, "", ""},
		{"food at the reserve", func(m *DiamondMiner, w *World) { m.foodReserve.Value = 5 }, "low food: 5 left", "low food: 5 left"},
		{"one more than the reserve", func(m *DiamondMiner, w *World) { m.foodReserve.Value = 4 }, "", ""},
		{"no pickaxe", func(m *DiamondMiner, w *World) { w.Inventory[0] = item(0, 0) }, "no usable pickaxe", "no usable pickaxe"},
		{"pickaxe in the backpack", func(m *DiamondMiner, w *World) { w.Inventory[20], w.Inventory[0] = w.Inventory[0], item(0, 0) }, "", ""},
		{"stone pickaxe", func(m *DiamondMiner, w *World) { w.ItemNames[100] = "minecraft:stone_pickaxe" }, "no iron-or-better pickaxe", ""},
		{"dead", func(m *DiamondMiner, w *World) { w.Self.Dead = true }, "you are dead", "you are dead"},
	} {
		for line, want := range map[string]string{"start": tc.miner, "area start": tc.box, "area down 2": tc.box} {
			t.Run(tc.name+"/"+line, func(t *testing.T) {
				w := minerSafetyWorld()
				m := NewDiamondMiner()
				m.syncTest = true
				m.quitOnStop.Value = true
				m.area.setCorners(miner.Pos{X: 0, Y: 0, Z: 0}, miner.Pos{X: 2, Y: 1, Z: 2}, w.Self.Dimension)
				tc.setup(m, w)
				ctx := &fakeCtx{}
				if err := m.HandleCommand(ctx, w, ".miner", strings.Fields(line)); err != nil {
					t.Fatal(err)
				}
				said := strings.Join(ctx.saidCopy(), " | ")
				if m.Enabled() != (want == "") || !strings.Contains(said, want) || (want != "") != strings.Contains(said, "not started") {
					t.Fatalf("enabled=%v said=%q, want reason %q", m.Enabled(), said, want)
				}
				if shifted := m.area.min.Y != 0; shifted != (line == "area down 2" && want == "") {
					t.Errorf("the box starts at Y %d", m.area.min.Y)
				}
				if n := len(sentTo[*packet.Disconnect](ctx.toClient)); n != 0 {
					t.Errorf("a refused start disconnected the player")
				}
			})
		}
	}
}
