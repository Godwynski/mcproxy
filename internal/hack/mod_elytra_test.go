package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	idElElytra     = 150
	idElRocket     = 151
	idElChestplate = 152
	idElSword      = 11 // testWorld's diamond_sword
)

type elytraRig struct {
	t      *testing.T
	w      *World
	m      *Elytra
	ctx    *fakeCtx
	tick   uint64
	feet   mgl32.Vec3
	blocks map[[3]int32]string
}

// newElytraRig: elytra worn, sword in hand (slot 0), 16 rockets in slot 3, standing at feet
// (0, 100, 0) on ground; every block is known air unless set.
func newElytraRig(t *testing.T) *elytraRig {
	w := testWorld()
	w.ItemNames[idElElytra] = "minecraft:elytra"
	w.ItemNames[idElRocket] = "minecraft:firework_rocket"
	w.ItemNames[idElChestplate] = "minecraft:diamond_chestplate"
	w.Armour[1] = item(idElElytra, 1)
	w.Inventory[0] = item(idElSword, 1)
	w.Inventory[3] = item(idElRocket, 16)
	r := &elytraRig{t: t, w: w, m: NewElytra(), ctx: &fakeCtx{}, feet: mgl32.Vec3{0.5, 100, 0.5}, blocks: map[[3]int32]string{}}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := r.blocks[[3]int32{x, y, z}]; ok {
			return b, true
		}
		return "minecraft:air", true
	}
	r.m.setEnabled(true)
	if err := r.m.OnEnable(r.ctx, w); err != nil {
		t.Fatal(err)
	}
	return r
}

// input sends one client input at feet (looking at pitch, facing +X) and runs a tick. A changed
// height counts as airborne, like the client's own flags.
func (r *elytraRig) input(feet mgl32.Vec3, pitch float32, flags ...int) *packet.PlayerAuthInput {
	r.tick++
	in := authInput(feet.Add(mgl32.Vec3{0, EyeHeight, 0}), r.tick, flags...)
	in.Pitch, in.Yaw = pitch, -90
	in.Delta = feet.Sub(r.feet)
	r.feet = feet
	r.w.ObserveClient(in)
	out, drop := r.m.OnClientPacket(r.ctx, r.w, in)
	if drop {
		r.t.Fatal("Elytra must never drop the player's input")
	}
	if err := r.m.OnTick(r.ctx, r.w); err != nil {
		r.t.Fatal(err)
	}
	return out.(*packet.PlayerAuthInput)
}

// glide sends n inputs moving by step each, from the rig's position, and returns them.
func (r *elytraRig) glide(n int, step mgl32.Vec3, pitch float32) []*packet.PlayerAuthInput {
	var out []*packet.PlayerAuthInput
	for range n {
		out = append(out, r.input(r.feet.Add(step), pitch))
	}
	return out
}

func (r *elytraRig) serverGlide(on bool) {
	md := protocol.NewEntityMetadata()
	if on {
		md.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	}
	pk := &packet.SetActorData{EntityRuntimeID: r.w.Self.RuntimeID, EntityMetadata: md}
	r.w.ObserveServer(pk)
	r.m.OnServerPacket(r.ctx, r.w, pk)
}

func (r *elytraRig) said(sub string) bool {
	for _, s := range r.ctx.saidCopy() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func (r *elytraRig) cmd(args ...string) {
	if err := r.m.HandleCommand(r.ctx, r.w, ".efly", args); err != nil {
		r.t.Fatal(err)
	}
}

func opens(in *packet.PlayerAuthInput) bool { return in.InputData.Load(packet.InputFlagStartGliding) }

func countOpens(ins []*packet.PlayerAuthInput) int {
	n := 0
	for _, in := range ins {
		if opens(in) {
			n++
		}
	}
	return n
}

func TestElytraOpensOnAFallOnlyWhenAskedAndOnlyOnce(t *testing.T) {
	r := newElytraRig(t)
	if n := countOpens(r.glide(12, mgl32.Vec3{0, -1, 0}, 10)); n != 0 {
		t.Fatalf("opened %d times with the setting at its default (off)", n)
	}

	r = newElytraRig(t)
	r.m.autoOpen.Value = true
	ins := r.glide(12, mgl32.Vec3{0, -1, 0}, 10)
	if countOpens(ins) != 1 {
		t.Fatalf("glide requested %d times in 12 inputs of falling, want once", countOpens(ins))
	}
	for i, in := range ins {
		if opens(in) && i+1 < 8 {
			t.Fatalf("opened after %d blocks, before the 8-block setting", i+1)
		}
	}
	// The server never answered: asking again in the same fall could close a glide the client
	// opened meanwhile, so it does not.
	if n := countOpens(r.glide(30, mgl32.Vec3{0, -1, 0}, 10)); n != 0 {
		t.Fatalf("asked %d more times in the same fall", n)
	}
	r.input(r.feet, 0, packet.InputFlagVerticalCollision) // landed
	if countOpens(r.glide(12, mgl32.Vec3{0, -1, 0}, 10)) != 1 {
		t.Fatal("a new fall should get one request again")
	}
}

func TestElytraLeavesOpeningToYouWhenYouPressJump(t *testing.T) {
	r := newElytraRig(t)
	r.m.autoOpen.Value = true
	r.glide(3, mgl32.Vec3{0, -1, 0}, 10)
	r.input(r.feet.Add(mgl32.Vec3{0, -1, 0}), 10, packet.InputFlagJumpDown, packet.InputFlagJumpPressedRaw) // the player taps jump
	if n := countOpens(r.glide(12, mgl32.Vec3{0, -1, 0}, 10)); n != 0 {
		t.Fatalf("asked %d times after the player pressed jump: a second open closes the glide", n)
	}
}

func TestElytraLeavesShortDropsWaterAndBareChestsAlone(t *testing.T) {
	r := newElytraRig(t)
	r.m.autoOpen.Value = true
	if countOpens(r.glide(6, mgl32.Vec3{0, -1, 0}, 10)) != 0 {
		t.Fatal("opened on a 6-block drop")
	}

	r = newElytraRig(t)
	r.m.autoOpen.Value = true
	for y := int32(80); y <= 100; y++ {
		r.blocks[[3]int32{0, y, 0}] = "minecraft:water"
	}
	if countOpens(r.glide(12, mgl32.Vec3{0, -1, 0}, 10)) != 0 {
		t.Fatal("opened while falling through water")
	}

	r = newElytraRig(t)
	r.m.autoOpen.Value = true
	r.w.Armour[1] = protocol.ItemInstance{}
	if countOpens(r.glide(12, mgl32.Vec3{0, -1, 0}, 10)) != 0 {
		t.Fatal("asked for a glide with no elytra on")
	}
}

func TestElytraPutsAnElytraOnToCatchAFallWhenAsked(t *testing.T) {
	r := newElytraRig(t)
	r.m.swapChest.Value = true
	r.w.Armour[1] = item(idElChestplate, 1)
	r.w.Inventory[5] = item(idElElytra, 1)
	openTestUserInventory(r.w)
	ins := r.glide(12, mgl32.Vec3{0, -1, 0}, 10)
	if reqs := sentTo[*packet.ItemStackRequest](r.ctx.toServer); len(reqs) != 1 {
		t.Fatalf("%d stack requests, want one chest swap", len(reqs))
	}
	if !elytraWorn(r.w) || !strings.Contains(r.w.ItemName(r.w.Inventory[5]), "chestplate") {
		t.Fatal("the elytra should be on and the chestplate where the elytra was")
	}
	if countOpens(ins) != 0 {
		t.Fatalf("glide requested %d times: opening is the player's unless open_on_fall is on", countOpens(ins))
	}
}

func rocketUse(in *packet.PlayerAuthInput) (protocol.UseItemTransactionData, bool) {
	d, ok := in.ItemInteractionData.Value()
	return d, ok && in.InputData.Load(packet.InputFlagPerformItemInteraction)
}

func countRockets(ins []*packet.PlayerAuthInput) int {
	n := 0
	for _, in := range ins {
		if _, ok := rocketUse(in); ok {
			n++
		}
	}
	return n
}

func TestElytraFiresARocketWhenSlowAndGivesTheHandBack(t *testing.T) {
	r := newElytraRig(t)
	r.m.autoRocket.Value = true
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 0)
	r.serverGlide(true)
	ins := r.glide(3, mgl32.Vec3{0.2, -0.05, 0}, 0) // 4 blocks/s: slow
	use, ok := rocketUse(ins[0])
	if !ok {
		ins = append(ins, r.glide(3, mgl32.Vec3{0.2, -0.05, 0}, 0)...)
		for _, in := range ins {
			if use, ok = rocketUse(in); ok {
				break
			}
		}
	}
	if !ok || use.HotBarSlot != 3 || use.HeldItem.Stack.NetworkID != idElRocket || use.ActionType != protocol.UseItemActionClickAir {
		t.Fatalf("want a rocket used from slot 3, got %+v (used %v)", use, ok)
	}
	equips := sentTo[*packet.MobEquipment](r.ctx.toServer)
	if len(equips) == 0 || equips[0].HotBarSlot != 3 {
		t.Fatal("the server must hear about the rocket slot before the use")
	}
	r.glide(5, mgl32.Vec3{2, -0.05, 0}, 0)
	equips = sentTo[*packet.MobEquipment](r.ctx.toServer)
	if last := equips[len(equips)-1]; last.HotBarSlot != 0 || r.w.Self.HeldSlot != 0 {
		t.Fatalf("should be back on the sword (slot 0), holding %d", r.w.Self.HeldSlot)
	}
	if r.w.Self.SlotBorrowed() {
		t.Fatal("the hotbar slot is still marked borrowed")
	}
}

func TestElytraSavesRocketsWhenFastDivingOrOff(t *testing.T) {
	for name, set := range map[string]func(*elytraRig) (mgl32.Vec3, float32){
		"fast":   func(r *elytraRig) (mgl32.Vec3, float32) { return mgl32.Vec3{2, -0.05, 0}, 0 },
		"diving": func(r *elytraRig) (mgl32.Vec3, float32) { return mgl32.Vec3{0.2, -0.05, 0}, 40 },
		"off": func(r *elytraRig) (mgl32.Vec3, float32) {
			r.m.autoRocket.Value = false
			return mgl32.Vec3{0.2, -0.05, 0}, 0
		},
	} {
		r := newElytraRig(t)
		r.m.autoRocket.Value = true
		r.input(mgl32.Vec3{0.5, 99, 0.5}, 0)
		r.serverGlide(true)
		step, pitch := set(r)
		if n := countRockets(r.glide(40, step, pitch)); n != 0 {
			t.Errorf("%s: fired %d rockets", name, n)
		}
	}
}

func TestElytraRocketsComeFromTheInventoryWhenTheHotbarHasNone(t *testing.T) {
	r := newElytraRig(t)
	r.m.autoRocket.Value = true
	openTestUserInventory(r.w)
	r.w.Inventory[3] = protocol.ItemInstance{}
	r.w.Inventory[20] = item(idElRocket, 16)
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 0)
	r.serverGlide(true)
	ins := r.glide(30, mgl32.Vec3{0.2, -0.05, 0}, 0)
	if len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)) != 1 {
		t.Fatal("rockets should be moved to the hotbar once")
	}
	slot := findItem(r.w, "firework_rocket", 0, 9)
	if slot < 0 {
		t.Fatal("rockets not in the hotbar after the move")
	}
	for _, in := range ins {
		if use, ok := rocketUse(in); ok {
			if int(use.HotBarSlot) != slot {
				t.Fatalf("fired from slot %d, rockets are in %d", use.HotBarSlot, slot)
			}
			return
		}
	}
	t.Fatal("never fired once the rockets were in the hotbar")
}

// untouched fails when Elytra changed the look or the glide/jump flags of a player-flown input.
func untouched(t *testing.T, ins []*packet.PlayerAuthInput, pitch float32) {
	t.Helper()
	for i, in := range ins {
		if in.Pitch != pitch || in.Yaw != -90 || opens(in) || in.InputData.Load(packet.InputFlagJumping) {
			t.Fatalf("input %d changed: pitch %v yaw %v open %v; the server would fly a path the client never predicted", i, in.Pitch, in.Yaw, opens(in))
		}
	}
}

func lastActionBar(r *elytraRig) string {
	titles := sentTo[*packet.SetTitle](r.ctx.toClient)
	for i := len(titles) - 1; i >= 0; i-- {
		if titles[i].ActionType == packet.TitleActionSetActionBar {
			return titles[i].Text
		}
	}
	return ""
}

func TestElytraWarnsBeforeAWallButLeavesTheLookToYou(t *testing.T) {
	r := newElytraRig(t)
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 5)
	r.serverGlide(true)
	ins := r.glide(3, mgl32.Vec3{1, -0.05, 0}, 5)
	if strings.Contains(lastActionBar(r), "PULL UP") {
		t.Fatal("warned with open sky ahead")
	}
	for y := int32(90); y <= 100; y++ {
		r.blocks[[3]int32{15, y, 0}] = "minecraft:stone"
	}
	ins = append(ins, r.glide(2, mgl32.Vec3{1, -0.05, 0}, 5)...)
	untouched(t, ins, 5)
	if got := lastActionBar(r); !strings.Contains(got, "PULL UP: wall in 0.5 s") {
		t.Fatalf("action bar %q, want the wall warning", got)
	}
	if n := len(sentTo[*packet.PlaySound](r.ctx.toClient)); n != 1 {
		t.Fatalf("%d warning sounds, want one", n)
	}
	r.glide(3, mgl32.Vec3{1, -0.05, 0}, 5)
	if n := len(sentTo[*packet.PlaySound](r.ctx.toClient)); n != 1 {
		t.Fatalf("the sound repeated (%d) for the same warning", n)
	}

	// Drifting slowly into a wall does not hurt: no warning.
	r = newElytraRig(t)
	r.blocks[[3]int32{3, 98, 0}] = "minecraft:stone"
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 5)
	r.serverGlide(true)
	r.glide(3, mgl32.Vec3{0.2, -0.05, 0}, 5)
	if strings.Contains(lastActionBar(r), "PULL UP") {
		t.Fatal("warned about a slow drift into a wall")
	}

	r = newElytraRig(t)
	r.m.warn.Value = false
	for y := int32(90); y <= 100; y++ {
		r.blocks[[3]int32{12, y, 0}] = "minecraft:stone"
	}
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 5)
	r.serverGlide(true)
	r.glide(3, mgl32.Vec3{1, -0.05, 0}, 5)
	if strings.Contains(lastActionBar(r), "PULL UP") || len(sentTo[*packet.PlaySound](r.ctx.toClient)) != 0 {
		t.Fatal("warned with the setting off")
	}
}

func TestElytraWarnsBeforeAHardLandingOnly(t *testing.T) {
	r := newElytraRig(t)
	for x := int32(-2); x <= 30; x++ {
		r.blocks[[3]int32{x, 90, 0}] = "minecraft:grass_block"
	}
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 40)
	r.serverGlide(true)
	ins := r.glide(6, mgl32.Vec3{0.5, -0.8, 0}, 40) // diving: sinking 16 blocks/s
	untouched(t, ins, 40)
	if got := lastActionBar(r); !strings.Contains(got, "Ground in") {
		t.Fatalf("action bar %q, want the ground warning", got)
	}

	// A shallow touchdown is how you land: no warning.
	r = newElytraRig(t)
	for x := int32(-2); x <= 60; x++ {
		r.blocks[[3]int32{x, 97, 0}] = "minecraft:grass_block"
	}
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 5)
	r.serverGlide(true)
	r.glide(8, mgl32.Vec3{1.2, -0.1, 0}, 5)
	if got := lastActionBar(r); strings.Contains(got, "⚠") {
		t.Fatalf("warned about a soft landing: %q", got)
	}
}

func TestElytraByDefaultNeverChangesAnInputYouFly(t *testing.T) {
	r := newElytraRig(t)
	ins := r.glide(14, mgl32.Vec3{0, -1, 0}, 10) // a long fall
	untouched(t, ins, 10)
	r.serverGlide(true)
	for y := int32(60); y <= 90; y++ {
		r.blocks[[3]int32{20, y, 0}] = "minecraft:stone" // a cliff ahead
	}
	for x := int32(-5); x <= 40; x++ {
		r.blocks[[3]int32{x, 79, 0}] = "minecraft:stone" // and the ground below
	}
	ins = append(r.glide(10, mgl32.Vec3{1.5, -0.3, 0}, 10), r.glide(5, mgl32.Vec3{0.5, -0.9, 0}, 10)...)
	untouched(t, ins, 10)
	if len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)) != 0 {
		t.Fatal("moved items without being asked")
	}
}

func TestElytraLeavesTheInputToVoidRescue(t *testing.T) {
	r := newElytraRig(t)
	vr := NewVoidRescue()
	NewManager(r.ctx, r.w, "", []Module{r.m, vr})
	vr.setEnabled(true)
	vr.state = voidRescueClimb
	r.m.autoRocket.Value = true
	r.m.autoOpen.Value = true
	ins := r.glide(10, mgl32.Vec3{0, -1, 0}, 10)
	if countOpens(ins) != 0 || countRockets(ins) != 0 {
		t.Fatal("Elytra acted while VoidRescue owned the flight")
	}
}

func TestElytraShowsFlightInfoWhileGliding(t *testing.T) {
	r := newElytraRig(t)
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 0)
	r.serverGlide(true)
	r.glide(3, mgl32.Vec3{1, -0.1, 0}, 0)
	titles := sentTo[*packet.SetTitle](r.ctx.toClient)
	if len(titles) == 0 || titles[0].ActionType != packet.TitleActionSetActionBar || !strings.Contains(titles[0].Text, "blocks/s") ||
		!strings.Contains(titles[0].Text, "16 rockets") {
		t.Fatalf("want the flight line on the action bar, got %+v", titles)
	}
	r.serverGlide(false)
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	titles = sentTo[*packet.SetTitle](r.ctx.toClient)
	if titles[len(titles)-1].ActionType != packet.TitleActionClear {
		t.Fatal("the flight line must clear after the glide")
	}
}

func TestElytraSettingsAreGroupedInTheUI(t *testing.T) {
	var el, plain Info
	for _, in := range DefaultInfos() {
		switch in.ID {
		case "elytra":
			el = in
		case "autosprint":
			plain = in
		}
	}
	groups := map[string]string{}
	for _, c := range el.Controls {
		groups[c.ID] = c.Group
	}
	for id, want := range map[string]string{"hud": "While you glide", "warn": "While you glide",
		"open_on_fall": "Done for you", "auto_rocket": "Done for you",
		"cruise_y": "Fly to (Jobs → Elytra flight)", "spare": "Elytra swap"} {
		if groups[id] != want {
			t.Errorf("%s is under %q, want %q", id, groups[id], want)
		}
	}
	for _, c := range plain.Controls {
		if c.Group != "" {
			t.Errorf("a module without sections got group %q", c.Group)
		}
	}
}
