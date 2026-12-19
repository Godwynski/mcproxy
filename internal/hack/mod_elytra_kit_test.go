package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestElytraSwapsInASpareBeforeItBreaks(t *testing.T) {
	r := newElytraRig(t)
	openTestUserInventory(r.w)
	r.w.Armour[1] = damagedItem(idElElytra, 425) // 7 of 432 left
	r.w.Inventory[12] = damagedItem(idElElytra, 30)
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	reqs := sentTo[*packet.ItemStackRequest](r.ctx.toServer)
	if len(reqs) != 1 || itemDamage(r.w.Armour[1]) != 30 || itemDamage(r.w.Inventory[12]) != 425 {
		t.Fatalf("want one swap putting the fresh elytra on: %d requests, worn damage %d", len(reqs), itemDamage(r.w.Armour[1]))
	}
	if !r.said("fresh elytra") {
		t.Fatal("the swap should be announced")
	}

	r = newElytraRig(t)
	openTestUserInventory(r.w)
	r.m.spare.Value = false
	r.w.Armour[1] = damagedItem(idElElytra, 425)
	r.w.Inventory[12] = damagedItem(idElElytra, 30)
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	if len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)) != 0 {
		t.Fatal("swapped with the setting off")
	}
}

func TestElytraPutsTheChestplateBackAfterLanding(t *testing.T) {
	r := groundRig(t)
	openTestUserInventory(r.w)
	r.m.swapChest.Value = true
	r.w.Armour[1] = item(idElChestplate, 1)
	r.w.Inventory[5] = item(idElElytra, 1)
	r.cmd("up") // dresses for the flight
	if !elytraWorn(r.w) {
		t.Fatal(".efly up should put the elytra on first")
	}
	r.m.kit.busy = 0 // the server accepted
	r.cmd("stop")
	for range elytraBackOnAfter + 2 {
		r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	}
	if !strings.Contains(r.w.ItemName(r.w.Armour[1]), "chestplate") {
		t.Fatalf("after landing the chestplate should be back on, wearing %q", r.w.ItemName(r.w.Armour[1]))
	}
}

func TestElytraKeepsTheElytraOnWhenItDidNotPutItOn(t *testing.T) {
	r := groundRig(t)
	openTestUserInventory(r.w)
	r.m.swapChest.Value = true
	r.w.Inventory[5] = item(idElChestplate, 1)
	for range elytraBackOnAfter + 2 {
		r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	}
	if !elytraWorn(r.w) {
		t.Fatal("an elytra the player put on must stay on")
	}
}

func TestElytraUndoesARefusedSwap(t *testing.T) {
	r := newElytraRig(t)
	openTestUserInventory(r.w)
	r.w.Armour[1] = item(idElChestplate, 1)
	r.w.Inventory[5] = item(idElElytra, 1)
	r.m.kit.wearElytra(r.ctx, r.w)
	req := sentTo[*packet.ItemStackRequest](r.ctx.toServer)[0].Requests[0]
	serverInv(r.ctx, r.w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: 1, RequestID: req.RequestID}}})
	if elytraWorn(r.w) || !r.said("refused") {
		t.Fatal("a refused swap must be undone and reported")
	}
}

func TestElytraStatusLine(t *testing.T) {
	r := newElytraRig(t)
	if got := r.m.statusLine(r.w); got != "" {
		t.Fatalf("standing still: %q, want nothing", got)
	}
	r.input(mgl32.Vec3{0.5, 99, 0.5}, 0)
	r.serverGlide(true)
	r.w.Armour[1] = damagedItem(idElElytra, 216)
	r.glide(2, mgl32.Vec3{1, 0, 0}, 3)
	got := r.m.statusLine(r.w)
	for _, want := range []string{"Gliding", "20 blocks/s", "Y 99", "nose 3° down (best glide)", "16 rockets", "elytra 50%"} {
		if !strings.Contains(got, want) {
			t.Errorf("status %q lacks %q", got, want)
		}
	}
	for pitch, want := range map[float32]string{30: "nose 30° down", -10: "nose 10° up"} {
		r.glide(1, mgl32.Vec3{1, 0, 0}, pitch)
		if got := r.m.statusLine(r.w); !strings.Contains(got, want) || strings.Contains(got, "best glide") {
			t.Errorf("looking at %v: %q, want %q and no best-glide mark", pitch, got, want)
		}
	}
}

// chestRig: a diamond chestplate worn, the elytra in inventory slot 5, standing on the ground.
func chestRig(t *testing.T) *elytraRig {
	r := newElytraRig(t)
	r.m.swapChest.Value = true
	r.w.Armour[1] = item(idElChestplate, 1)
	r.w.Inventory[5] = item(idElElytra, 1)
	openTestUserInventory(r.w)
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	return r
}

// Jump flags as the client sends them: a press carries JumpPressedRaw (plus StartJumping when it
// starts a jump from the ground), holding carries JumpCurrentRaw, and Jumping is set while rising.
var (
	pressOnGround = []int{packet.InputFlagStartJumping, packet.InputFlagJumping, packet.InputFlagJumpDown, packet.InputFlagJumpPressedRaw, packet.InputFlagJumpCurrentRaw}
	holdRising    = []int{packet.InputFlagJumping, packet.InputFlagJumpDown, packet.InputFlagJumpCurrentRaw}
	pressInAir    = []int{packet.InputFlagJumpDown, packet.InputFlagJumpPressedRaw, packet.InputFlagJumpCurrentRaw}
)

// hop jumps from the ground and holds jump for two inputs, then lets go: a normal jump.
func (r *elytraRig) hop() []*packet.PlayerAuthInput {
	up := func(dy float32) mgl32.Vec3 { return r.feet.Add(mgl32.Vec3{0, dy, 0}) }
	return []*packet.PlayerAuthInput{
		r.input(up(0.42), 0, pressOnGround...),
		r.input(up(0.33), 0, holdRising...),
		r.input(up(0.25), 0, packet.InputFlagJumping, packet.InputFlagJumpReleasedRaw),
	}
}

func TestElytraJumpTwiceSwapsTheElytraOnAndTakesOff(t *testing.T) {
	r := chestRig(t)
	ins := r.hop()
	if n := len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)); n != 0 {
		t.Fatalf("%d swaps on a normal jump, want none", n)
	}
	ins = append(ins, r.input(r.feet.Add(mgl32.Vec3{0, 0.1, 0}), 0, pressInAir...)) // jump again in the air
	if n := len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)); n != 1 || !elytraWorn(r.w) {
		t.Fatalf("second press: %d swaps, elytra worn %v; want the elytra on at once", n, elytraWorn(r.w))
	}
	ins = append(ins, r.glide(1, mgl32.Vec3{0, -0.05, 0}, 0)...)
	if countOpens(ins) != 0 {
		t.Fatal("asked for the glide before the server answered the swap")
	}
	req := sentTo[*packet.ItemStackRequest](r.ctx.toServer)[0].Requests[0]
	serverInv(r.ctx, r.w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: req.RequestID}}})
	ins = append(ins, r.glide(4, mgl32.Vec3{0, -0.1, 0}, 0)...)
	if countOpens(ins) != 1 || !opens(ins[5]) {
		t.Fatalf("glide requested %d times (first at the input after the answer: %v), want exactly once", countOpens(ins), opens(ins[5]))
	}

	// A refused swap leaves the chestplate on and asks for no glide.
	r = chestRig(t)
	r.hop()
	r.input(r.feet.Add(mgl32.Vec3{0, 0.1, 0}), 0, pressInAir...)
	req = sentTo[*packet.ItemStackRequest](r.ctx.toServer)[0].Requests[0]
	serverInv(r.ctx, r.w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: 1, RequestID: req.RequestID}}})
	if n := countOpens(r.glide(4, mgl32.Vec3{0, -0.1, 0}, 0)); n != 0 || elytraWorn(r.w) {
		t.Fatalf("refused swap: %d glide requests, elytra worn %v", n, elytraWorn(r.w))
	}
}

func TestElytraJumpingWithRocketsInHandPutsTheElytraOn(t *testing.T) {
	r := chestRig(t)
	r.w.Self.HeldSlot = 3 // the rockets
	ins := r.hop()
	if n := len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)); n != 1 || !elytraWorn(r.w) {
		t.Fatalf("jump with rockets in hand: %d swaps, elytra worn %v; want it on at the jump", n, elytraWorn(r.w))
	}
	if countOpens(ins) != 0 {
		t.Fatal("asked for the glide itself: the player's second press opens it, and a second open would close it")
	}
	// Landed and stayed down: the chestplate goes back on.
	for range elytraBackOnAfter + 2 {
		r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	}
	req := sentTo[*packet.ItemStackRequest](r.ctx.toServer)
	serverInv(r.ctx, r.w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: req[0].Requests[0].RequestID}}})
	for range elytraBackOnAfter + 2 {
		r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	}
	if elytraWorn(r.w) {
		t.Fatal("the chestplate should be back on after standing on the ground")
	}
}

func TestElytraPlainJumpingKeepsTheChestplateOn(t *testing.T) {
	r := chestRig(t)
	for range 3 {
		r.hop()
		r.input(r.feet.Add(mgl32.Vec3{0, -0.6, 0}), 0)
		r.input(r.feet.Add(mgl32.Vec3{0, -0.4, 0}), 0, packet.InputFlagVerticalCollision) // landed
	}
	// Holding jump to bunny-hop: Jumping comes and goes, but there is no new press in the air.
	r.input(r.feet.Add(mgl32.Vec3{0, 0.42, 0}), 0, pressOnGround...)
	for range 3 {
		r.input(r.feet.Add(mgl32.Vec3{0, 0.33, 0}), 0, holdRising...)
		r.input(r.feet.Add(mgl32.Vec3{0, -0.2, 0}), 0, packet.InputFlagJumpDown, packet.InputFlagJumpCurrentRaw)
		r.input(r.feet.Add(mgl32.Vec3{0, -0.55, 0}), 0, packet.InputFlagJumpDown, packet.InputFlagJumpCurrentRaw, packet.InputFlagVerticalCollision)
		r.input(r.feet.Add(mgl32.Vec3{0, 0.42, 0}), 0, packet.InputFlagStartJumping, packet.InputFlagJumping, packet.InputFlagJumpDown, packet.InputFlagJumpCurrentRaw)
	}
	if n := len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)); n != 0 || elytraWorn(r.w) {
		t.Fatalf("plain jumping swapped %d times", n)
	}

	r = chestRig(t)
	r.m.swapChest.Value = false
	r.hop()
	r.input(r.feet.Add(mgl32.Vec3{0, 0.1, 0}), 0, pressInAir...)
	if n := len(sentTo[*packet.ItemStackRequest](r.ctx.toServer)); n != 0 {
		t.Fatalf("swapped %d times with the setting off", n)
	}
}
