package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	idRescueElytra = 140
	idRescueRocket = 141
)

// rescueWorld: End dimension, elytra worn, nothing known below (pure void).
func rescueWorld() *World {
	w := testWorld()
	w.ItemNames[idRescueElytra] = "minecraft:elytra"
	w.ItemNames[idRescueRocket] = "minecraft:firework_rocket"
	w.Armour[1] = item(idRescueElytra, 1)
	w.Self.Dimension = 2
	w.Self.OnGround = false
	return w
}

type rescueRig struct {
	t    *testing.T
	w    *World
	m    *VoidRescue
	ctx  *fakeCtx
	tick uint64
	last *packet.PlayerAuthInput
}

func newRescueRig(t *testing.T, w *World) *rescueRig {
	r := &rescueRig{t: t, w: w, m: NewVoidRescue(), ctx: &fakeCtx{}}
	if err := r.m.OnEnable(r.ctx, w); err != nil {
		t.Fatal(err)
	}
	return r
}

// step sends one client input at feet height y (like the client would), then runs a tick.
func (r *rescueRig) step(feetY float32) *packet.PlayerAuthInput {
	r.tick++
	in := authInput(mgl32.Vec3{0.5, feetY + EyeHeight, 0.5}, r.tick)
	in.Pitch = 10
	r.w.ObserveClient(in)
	out, drop := r.m.OnClientPacket(r.ctx, r.w, in)
	if drop {
		r.t.Fatal("VoidRescue must never drop the player's input")
	}
	r.last = out.(*packet.PlayerAuthInput)
	if err := r.m.OnTick(r.ctx, r.w); err != nil {
		r.t.Fatal(err)
	}
	return r.last
}

// fall feeds n inputs falling 1 block per tick from y; returns the final height.
func (r *rescueRig) fall(y float32, n int) float32 {
	for i := 0; i < n; i++ {
		r.step(y)
		y--
	}
	return y
}

// serverGlide delivers the server's glide flag for the player, as the proxy does.
func (r *rescueRig) serverGlide(on bool) {
	md := protocol.NewEntityMetadata()
	if on {
		md.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	}
	pk := &packet.SetActorData{EntityRuntimeID: r.w.Self.RuntimeID, EntityMetadata: md}
	r.w.ObserveServer(pk)
	r.m.OnServerPacket(r.ctx, r.w, pk)
}

func (r *rescueRig) said(sub string) bool {
	for _, s := range r.ctx.saidCopy() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func rocketUses(in *packet.PlayerAuthInput) (protocol.UseItemTransactionData, bool) {
	d, ok := in.ItemInteractionData.Value()
	return d, ok && in.InputData.Load(packet.InputFlagPerformItemInteraction)
}

func TestInVoidDanger(t *testing.T) {
	cases := []struct {
		name                     string
		feet                     float32
		dim                      int32
		drop                     float32
		ground, glide, solid, jw bool
		want                     bool
	}{
		{"join window, falling over End void", 60, 2, 3, false, false, false, true, true},
		{"no window, high above End void", 60, 2, 3, false, false, false, false, false},
		{"no window, inside End void margin", 20, 2, 3, false, false, false, false, true},
		{"below the End floor", -30, 2, 3, false, false, false, false, true},
		{"overworld margin is relative to -64", -50, 0, 3, false, false, false, false, true},
		{"overworld above margin", -30, 0, 3, false, false, false, false, false},
		{"standing still", 20, 2, 0.2, false, false, false, true, false},
		{"slow glide into the void margin", 20, 2, 0.6, false, true, false, false, true},
		{"slow glide over the void after rejoining", 60, 2, 0.6, false, true, false, true, true},
		{"slow glide high above the void", 60, 2, 0.6, false, true, false, false, false},
		{"on ground", 20, 2, 3, true, false, false, true, false},
		{"solid block below", 20, 2, 3, false, false, true, true, false},
	}
	for _, c := range cases {
		if got := inVoidDanger(c.feet, c.dim, c.drop, c.ground, c.glide, c.solid, c.jw, 24); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSolidBelowScansTheColumnToTheFloor(t *testing.T) {
	w := rescueWorld()
	blocks := map[[3]int32]string{{0, 5, 0}: "minecraft:end_stone", {0, 40, 0}: "minecraft:air", {0, 30, 0}: "minecraft:water"}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[[3]int32{x, y, z}]
		return name, ok
	}
	if !solidBelow(w, 0.5, 60, 0.5) {
		t.Fatal("end stone at y=5 below the feet must count as solid")
	}
	if solidBelow(w, 0.5, 5, 0.5) {
		t.Fatal("the block the feet stand in (y=5) is not below them")
	}
	if solidBelow(w, 3.5, 60, 0.5) {
		t.Fatal("an unknown column is not solid")
	}
	delete(blocks, [3]int32{0, 5, 0})
	if solidBelow(w, 0.5, 60, 0.5) {
		t.Fatal("air and water are not ground")
	}
}

func TestRejoinMidAirOverTheVoidClimbsToSafety(t *testing.T) {
	w := rescueWorld()
	w.Inventory[3] = item(idRescueRocket, 8)
	w.Self.HeldSlot = 0
	r := newRescueRig(t, w)

	r.fall(60, voidRescueFallWindow) // the 5th falling input completes the fall window
	if r.m.state == voidRescueIdle {
		t.Fatal("a fall over the void right after joining must start a rescue")
	}
	if !r.said("opening elytra") {
		t.Fatalf("player should be told the rescue started; said %v", r.ctx.saidCopy())
	}
	equips := sentTo[*packet.MobEquipment](r.ctx.toServer)
	if len(equips) != 1 || equips[0].HotBarSlot != 3 || w.Self.HeldSlot != 3 {
		t.Fatalf("rockets in hotbar slot 3 must be taken in hand; equips %+v held %d", equips, w.Self.HeldSlot)
	}
	if !w.Self.SlotBorrowed() {
		t.Fatal("the rescue must borrow the held slot so other modules keep off it")
	}

	in := r.step(55)
	if !in.InputData.Load(packet.InputFlagStartGliding) || !in.InputData.Load(packet.InputFlagJumping) {
		t.Fatal("first input of the rescue must open the elytra (jump + start gliding)")
	}
	if in.Pitch != voidRescueClimbPitch || in.InteractPitch != voidRescueClimbPitch {
		t.Fatalf("rescue must look up; pitch %v", in.Pitch)
	}
	if _, used := rocketUses(in); used {
		t.Fatal("no rocket before the glide has had a chance to open")
	}

	// Server confirms the glide; the next inputs fire a rocket from slot 3 and never re-deploy.
	r.serverGlide(true)
	var use protocol.UseItemTransactionData
	fired := false
	for i := 0; i < 4 && !fired; i++ {
		use, fired = rocketUses(r.step(53))
	}
	if !fired {
		t.Fatal("a rocket must be fired once gliding")
	}
	if use.HotBarSlot != 3 || use.HeldItem.Stack.NetworkID != idRescueRocket || use.ActionType != protocol.UseItemActionClickAir {
		t.Fatalf("rocket use = %+v", use)
	}

	// Boosting: climbing 2 blocks/tick keeps the next rocket waiting for the max gap.
	y := float32(53)
	for i := 0; i < voidRescueMinGap+2; i++ {
		y += 2
		if _, again := rocketUses(r.step(y)); again {
			t.Fatal("no second rocket while the first is still climbing fast")
		}
	}
	// The boost wears off: climb stalls, so another rocket goes.
	refired := false
	for i := 0; i < voidRescueMaxGap && !refired; i++ {
		_, refired = rocketUses(r.step(y))
	}
	if !refired {
		t.Fatal("a stalled climb below the safe height must fire another rocket")
	}

	r.step(float32(r.m.safeY.Value) + 1)
	if r.m.state != voidRescueIdle || !r.said("safe at Y=") {
		t.Fatalf("reaching the safe height must end the rescue; said %v", r.ctx.saidCopy())
	}
	if w.Self.SlotBorrowed() {
		t.Fatal("the held slot must be released after the rescue")
	}
	after := r.step(float32(r.m.safeY.Value) - 1)
	if after.Pitch != 10 || after.InputData.Load(packet.InputFlagStartGliding) {
		t.Fatal("after the rescue the player's own input passes through untouched")
	}
}

func TestNoRescueWithoutElytraWarnsOnce(t *testing.T) {
	w := rescueWorld()
	w.Armour[1] = protocol.ItemInstance{}
	w.Inventory[0] = item(idRescueRocket, 8)
	r := newRescueRig(t, w)
	r.fall(60, 6)
	if r.m.state != voidRescueIdle || len(r.ctx.toServer) != 0 {
		t.Fatal("without an elytra nothing can be done")
	}
	if !r.said("no elytra") {
		t.Fatalf("player must be warned; said %v", r.ctx.saidCopy())
	}
	n := len(r.ctx.saidCopy())
	r.fall(54, 40)
	if len(r.ctx.saidCopy()) != n {
		t.Fatal("the warning must not repeat every tick")
	}
	if r.last.Pitch != 10 {
		t.Fatal("inputs must pass through untouched")
	}
}

func TestNoRescueWithoutRockets(t *testing.T) {
	w := rescueWorld()
	r := newRescueRig(t, w)
	r.fall(60, 6)
	if r.m.state != voidRescueIdle || !r.said("no firework rockets") {
		t.Fatalf("missing rockets must be reported; said %v", r.ctx.saidCopy())
	}
}

func TestRocketsFetchedFromMainInventory(t *testing.T) {
	t.Run("into an empty hotbar slot", func(t *testing.T) {
		w := rescueWorld()
		openTestUserInventory(w)
		for i := 0; i < 9; i++ {
			w.Inventory[i] = item(13, 1)
		}
		w.Inventory[5] = protocol.ItemInstance{}
		w.Inventory[20] = item(idRescueRocket, 16)
		r := newRescueRig(t, w)
		r.fall(60, 6)
		reqs := sentTo[*packet.ItemStackRequest](r.ctx.toServer)
		if len(reqs) != 1 {
			t.Fatalf("want one stack request, got %d", len(reqs))
		}
		act, ok := reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction)
		if !ok || act.Source.Slot != 20 || act.Destination.Slot != 5 || act.Count != 16 ||
			act.Destination.Container.ContainerID != protocol.ContainerHotBar {
			t.Fatalf("action = %#v", reqs[0].Requests[0].Actions[0])
		}
		if w.ItemName(w.Inventory[5]) != "minecraft:firework_rocket" || w.Self.HeldSlot != 5 {
			t.Fatal("rockets must land in slot 5 and be held")
		}
	})
	t.Run("swapped into a full hotbar", func(t *testing.T) {
		w := rescueWorld()
		openTestUserInventory(w)
		for i := 0; i < 9; i++ {
			w.Inventory[i] = item(13, 1)
		}
		w.Inventory[20] = item(idRescueRocket, 16)
		r := newRescueRig(t, w)
		r.fall(60, 6)
		reqs := sentTo[*packet.ItemStackRequest](r.ctx.toServer)
		if len(reqs) != 1 {
			t.Fatalf("want one stack request, got %d", len(reqs))
		}
		act, ok := reqs[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction)
		if !ok || act.Source.Slot != 20 || act.Destination.Slot != 8 {
			t.Fatalf("action = %#v", reqs[0].Requests[0].Actions[0])
		}
		if w.ItemName(w.Inventory[8]) != "minecraft:firework_rocket" || w.ItemName(w.Inventory[20]) != "minecraft:cobblestone" {
			t.Fatal("the swap must be mirrored locally")
		}
	})
}

func TestNoRescueWhenFallingOntoKnownGround(t *testing.T) {
	w := rescueWorld()
	w.Self.Dimension = 0
	w.Inventory[0] = item(idRescueRocket, 8)
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if y == -60 {
			return "minecraft:deepslate", true
		}
		return "minecraft:air", true
	}
	r := newRescueRig(t, w)
	r.fall(-40, 15) // a cave drop inside the void margin
	if r.m.state != voidRescueIdle || len(r.ctx.toServer) != 0 {
		t.Fatal("falling onto known ground is not a void fall")
	}
}

func TestAfterJoinWindowOnlyTheVoidMarginTriggers(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 8)
	r := newRescueRig(t, w)
	r.m.joinTicks = 0
	y := r.fall(60, 30) // 60 -> 30: still above the 24-block margin
	if r.m.state != voidRescueIdle {
		t.Fatal("a fall high above the void margin is left alone once the join window is over")
	}
	r.fall(y, 8)
	if r.m.state == voidRescueIdle {
		t.Fatal("falling into the void margin must start a rescue")
	}
}

func TestOutOfRocketsMidClimbEndsTheRescue(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 1)
	r := newRescueRig(t, w)
	r.fall(60, 6)
	r.serverGlide(true)
	fired := false
	for i := 0; i < 10 && !fired; i++ {
		_, fired = rocketUses(r.step(50))
	}
	if !fired {
		t.Fatal("the only rocket must be used")
	}
	w.Inventory[0] = protocol.ItemInstance{} // server consumed it
	r.step(55)
	if r.m.state != voidRescueIdle || !r.said("out of rockets") {
		t.Fatalf("running dry must end the rescue with a warning; said %v", r.ctx.saidCopy())
	}
}

func TestRocketLimit(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 64)
	r := newRescueRig(t, w)
	_ = r.m.maxRockets.Set("2")
	r.fall(60, 6)
	uses := 0
	for i := 0; i < 200 && r.m.state != voidRescueIdle; i++ {
		if _, used := rocketUses(r.step(50)); used { // never climbs
			uses++
		}
	}
	if uses != 2 || !r.said("2-rocket limit") {
		t.Fatalf("the rescue must stop at the rocket limit; said %v", r.ctx.saidCopy())
	}
}

func TestRescueCommandAndStop(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 8)
	r := newRescueRig(t, w)
	if err := r.m.HandleCommand(r.ctx, w, ".rescue", nil); err != nil {
		t.Fatal(err)
	}
	if r.m.state != voidRescueDeploy {
		t.Fatal(".rescue must start a rescue immediately")
	}
	_ = r.m.HandleCommand(r.ctx, w, ".rescue", []string{"stop"})
	if r.m.state != voidRescueIdle || !r.said("stopped") || w.Self.SlotBorrowed() {
		t.Fatal(".rescue stop must end it and release the slot")
	}
	w.Armour[1] = protocol.ItemInstance{}
	_ = r.m.HandleCommand(r.ctx, w, ".rescue", nil)
	if r.m.state != voidRescueIdle || !r.said("no elytra") {
		t.Fatal(".rescue without an elytra must explain why")
	}
}

func TestRespawnAbortsTheRescue(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 8)
	r := newRescueRig(t, w)
	r.fall(60, 6)
	r.m.OnServerPacket(r.ctx, w, &packet.Respawn{})
	if r.m.state != voidRescueIdle || w.Self.SlotBorrowed() {
		t.Fatal("a respawn must abort the rescue")
	}
}

func TestWorldTracksTheServerGlideFlag(t *testing.T) {
	r := newRescueRig(t, rescueWorld())
	r.serverGlide(true)
	if !r.w.Self.Gliding {
		t.Fatal("SetActorData with the glide flag must mark the player gliding")
	}
	other := protocol.NewEntityMetadata()
	other.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	r.w.ObserveServer(&packet.SetActorData{EntityRuntimeID: 99, EntityMetadata: other})
	r.serverGlide(false)
	if r.w.Self.Gliding {
		t.Fatal("the flag clearing must end the glide; other entities' flags must not count")
	}
}

// Rejoining mid-glide: the server restores the glide. A deploy input now would end it (measured
// on BDS), so the rescue must go straight to rockets and never send one.
func TestRejoinMidGlideNeverSendsTheDeploy(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 8)
	r := newRescueRig(t, w)
	r.serverGlide(true)
	y := float32(60)
	fired := false
	for i := 0; i < 40 && !fired; i++ {
		in := r.step(y)
		y -= 0.12 // a slow glide, far below the falling threshold
		if in.InputData.Load(packet.InputFlagStartGliding) || in.InputData.Load(packet.InputFlagStartJumping) {
			t.Fatalf("input %d sent the deploy while the server says gliding", i)
		}
		_, fired = rocketUses(in)
	}
	if !fired {
		t.Fatal("a slow glide over the void after rejoining must still be rescued with rockets")
	}
}

func TestClimbReRequestsTheGlideOnlyRarely(t *testing.T) {
	w := rescueWorld()
	w.Inventory[0] = item(idRescueRocket, 64)
	r := newRescueRig(t, w)
	r.fall(60, voidRescueFallWindow)
	deploys := 0
	for i := 0; i < 3*voidRescueRedeploy; i++ { // the server never confirms the glide
		if r.step(50).InputData.Load(packet.InputFlagStartGliding) {
			deploys++
		}
	}
	if deploys < 2 || deploys > 4 {
		t.Fatalf("glide requests over %d unconfirmed inputs = %d, want one at start plus one per %d inputs",
			3*voidRescueRedeploy, deploys, voidRescueRedeploy)
	}
}

func TestVoidRescueCommandWhileDisabledEnablesAndDeploys(t *testing.T) {
	w := rescueWorld()
	w.Inventory[2] = item(idRescueRocket, 8)
	w.Self.HeldSlot = 0
	ctx := &fakeCtx{}
	vr := NewVoidRescue()
	mgr := NewManager(ctx, w, "", []Module{vr})

	if vr.Enabled() {
		t.Fatal("VoidRescue should start disabled")
	}
	handled, err := mgr.Command(".rescue")
	if !handled || err != nil {
		t.Fatalf("Command(.rescue): handled=%v err=%v", handled, err)
	}
	if !vr.Enabled() || vr.state != voidRescueDeploy || !w.Self.SlotBorrowed() {
		t.Fatalf("expected module enabled and deploying with slot borrowed: enabled=%v state=%d borrowed=%v",
			vr.Enabled(), vr.state, w.Self.SlotBorrowed())
	}

	// First input through Manager must rewrite pitch and set StartGliding because module is now enabled.
	in := authInput(mgl32.Vec3{0.5, 50 + EyeHeight, 0.5}, 1)
	in.Pitch = 10
	out, drop := mgr.HandleClient(in)
	if drop {
		t.Fatal("input dropped")
	}
	p := out.(*packet.PlayerAuthInput)
	if !p.InputData.Load(packet.InputFlagStartGliding) || p.Pitch != voidRescueClimbPitch {
		t.Fatalf("expected deploy input with climb pitch, got gliding=%v pitch=%v",
			p.InputData.Load(packet.InputFlagStartGliding), p.Pitch)
	}
	mgr.tickOnce()

	// Confirm glide and advance ticks through Manager until a rocket fires.
	md := protocol.NewEntityMetadata()
	md.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	mgr.HandleServer(&packet.SetActorData{EntityRuntimeID: w.Self.RuntimeID, EntityMetadata: md})
	fired := false
	for tick := uint64(2); tick <= 8 && !fired; tick++ {
		next := authInput(mgl32.Vec3{0.5, 50 + EyeHeight, 0.5}, tick)
		res, _ := mgr.HandleClient(next)
		_, fired = rocketUses(res.(*packet.PlayerAuthInput))
		mgr.tickOnce()
	}
	if !fired {
		t.Fatal("expected rocket to fire via Manager after .rescue while disabled")
	}

	// Stopping releases slotBorrowVoidRescue.
	if handled, err := mgr.Command(".rescue stop"); !handled || err != nil {
		t.Fatalf("Command(.rescue stop): handled=%v err=%v", handled, err)
	}
	if w.Self.SlotBorrowed() {
		t.Fatal("slot borrow leaked after .rescue stop")
	}

	// Running .rescue while disabled without an elytra must leave the module disabled and slot unborrowed.
	vr2 := NewVoidRescue()
	w2 := rescueWorld()
	w2.Armour[1] = protocol.ItemInstance{}
	w2.Inventory[0] = item(idRescueRocket, 8)
	mgr2 := NewManager(&fakeCtx{}, w2, "", []Module{vr2})
	if handled, err := mgr2.Command(".rescue"); !handled || err != nil {
		t.Fatalf("Command(.rescue) without elytra: handled=%v err=%v", handled, err)
	}
	if vr2.Enabled() || w2.Self.SlotBorrowed() {
		t.Fatalf("failed .rescue enabled module or borrowed slot: enabled=%v borrowed=%v", vr2.Enabled(), w2.Self.SlotBorrowed())
	}
}
