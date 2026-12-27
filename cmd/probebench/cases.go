package main

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func cases() []probeCase {
	return []probeCase{
		{"info: what the server sent at join", (*bench).info},
		{"mine-speed: finish a break early (wooden pickaxe on stone)", (*bench).mineSpeed},
		{"mine-burst: send the break inputs faster than real time", (*bench).mineBurst},
		{"mine-sustain: 20 blocks in a row, no pauses", (*bench).mineSustain},
		{"mine-parallel: several blocks at once", (*bench).mineParallel},
		{"auto-mine: 200 marked blocks through the proxy, three times", (*bench).autoMine},
		{"organizer: sort, unload and a whole storage through the proxy", (*bench).organizer},
		{"builder: a wall, undo, redo and replace through the proxy", (*bench).builder},
		{"mine-reach: break distance and through walls", (*bench).mineReach},
		{"click-reach: open a chest from far away / through a wall", (*bench).clickReach},
		{"chest-carry: keep a chest open while walking away", (*bench).chestCarry},
		{"chest-limits: what closes a chest left open", (*bench).chestLimits},
		{"craft-anywhere: 3x3 recipe with no crafting table", (*bench).craftAnywhere},
		{"attack-reach: hit distance, through walls, behind you, many at once", (*bench).attackReach},
		{"strict-attack: which attack packets pass enforced validation", (*bench).strictAttack},
		{"boat: mount from far away, then claim boat positions", (*bench).boat},
		{"fall: fall damage with the NoFall tricks", (*bench).fall},
		{"knockback: ignore it and stand still", (*bench).knockback},
		{"eat: finish eating early", (*bench).eat},
		{"throws: how every throwable flies", (*bench).throws},
		{"bow: release early at full power", (*bench).bow},
		{"water: place a water bucket standing still", (*bench).water},
		{"gapple-spam: golden apples back to back", (*bench).gappleSpam},
		{"enchant: who controls the enchanting table", (*bench).enchanting},
		{"fly: claim flight without the ability", (*bench).fly},
	}
}

// look returns the yaw and pitch from the eye to p.
func look(eye, p mgl32.Vec3) (yaw, pitch float32) {
	d := p.Sub(eye)
	yaw = float32(math.Atan2(float64(-d[0]), float64(d[2])) * 180 / math.Pi)
	pitch = float32(-math.Atan2(float64(d[1]), math.Hypot(float64(d[0]), float64(d[2]))) * 180 / math.Pi)
	return
}

func center(p protocol.BlockPos) mgl32.Vec3 {
	return mgl32.Vec3{float32(p[0]) + 0.5, float32(p[1]) + 0.5, float32(p[2]) + 0.5}
}

func blockActs(action int32, face int32, ps ...protocol.BlockPos) []protocol.PlayerBlockAction {
	out := make([]protocol.PlayerBlockAction, len(ps))
	for i, p := range ps {
		out[i] = protocol.PlayerBlockAction{Action: action, BlockPos: p, Face: face}
	}
	return out
}

// breakTicks breaks blocks the way the vanilla client does: StartBreak, CrackBreak each tick,
// then PredictDestroyBlock + StopBreak after ticks ticks. start lists the blocks that get a
// StartBreak; all of ps are cracked and finished. It reports how many became air.
func (b *bench) breakTicks(ps, start []protocol.BlockPos, ticks int) int {
	b.breakRun(ps, start, ticks)
	b.idle(6)
	return b.countAir(ps)
}

func (b *bench) countAir(ps []protocol.BlockPos) int {
	broke := 0
	for _, p := range ps {
		if b.isBlock(p, "air") {
			broke++
		}
	}
	return broke
}

// breakRun sends the break inputs without waiting for or checking the result.
func (b *bench) breakRun(ps, start []protocol.BlockPos, ticks int) {
	yaw, pitch := look(b.eye, center(ps[0]))
	for t := 0; t <= ticks; t++ {
		in := b.input()
		in.Yaw, in.HeadYaw, in.Pitch = yaw, yaw, pitch
		var acts []protocol.PlayerBlockAction
		switch {
		case t == 0:
			acts = blockActs(protocol.PlayerActionStartBreak, 4, start...)
		case t < ticks:
			acts = blockActs(protocol.PlayerActionCrackBreak, 4, ps...)
		default:
			acts = append(blockActs(protocol.PlayerActionPredictDestroyBlock, 4, ps...), blockActs(protocol.PlayerActionStopBreak, 4, ps...)...)
		}
		if len(acts) > 0 {
			in.InputData.Set(packet.InputFlagPerformBlockActions)
			in.BlockActions = protocol.Option(acts)
		}
		if b.burst > 0 && t > 0 && t%b.burst != 0 {
			_ = b.conn.WritePacket(in) // several inputs in one real tick
			continue
		}
		b.send(in)
	}
}

func (b *bench) mineSpeed() {
	target := protocol.BlockPos{2, 150, 0}
	for _, n := range []int{1, 2, 3, 4, 5, 6, 8, 23} {
		b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 wooden_pickaxe", b.name), "setblock 2 150 0 stone")
		got := b.breakTicks([]protocol.BlockPos{target}, []protocol.BlockPos{target}, n)
		fmt.Printf("  finish after %2d ticks: broke %v\n", n, got == 1)
	}
}

// mineBurst sends a full 23-tick break with several inputs per real 50 ms tick.
func (b *bench) mineBurst() {
	target := protocol.BlockPos{2, 150, 0}
	for _, per := range []int{2, 3, 6, 24} {
		for _, idle := range []int{0, 60} {
			b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 wooden_pickaxe", b.name), "setblock 2 150 0 stone")
			b.idle(idle) // standing still first may bank ticks
			b.burst = per
			start := time.Now()
			got := b.breakTicks([]protocol.BlockPos{target}, []protocol.BlockPos{target}, 23)
			b.burst = 0
			fmt.Printf("  %2d inputs per tick, idle %2d ticks first: broke %v (break took %.2fs of wall time incl. 0.3s check wait)\n", per, idle, got == 1, time.Since(start).Seconds())
		}
	}
}

// mineSustain breaks a 20-block wall back to back after draining any banked ticks.
func (b *bench) mineSustain() {
	var wall []protocol.BlockPos
	for y := int32(150); y <= 153; y++ {
		for z := int32(-2); z <= 2; z++ {
			wall = append(wall, protocol.BlockPos{2, y, z})
		}
	}
	for _, run := range []struct{ ticks, per int }{{23, 0}, {6, 0}, {4, 0}, {23, 24}, {6, 7}, {23, 4}} {
		b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 wooden_pickaxe", b.name), "fill 2 150 -2 2 153 2 stone")
		for i := 0; i < 400; i++ { // drain the tick bank: 400 inputs as fast as we can
			_ = b.conn.WritePacket(b.input())
		}
		b.idle(40)
		b.burst = run.per
		start := time.Now()
		for _, p := range wall {
			b.breakRun([]protocol.BlockPos{p}, []protocol.BlockPos{p}, run.ticks)
		}
		took := time.Since(start).Seconds()
		b.burst = 0
		b.idle(6)
		fmt.Printf("  %2d ticks per block, %2d inputs per real tick: broke %2d/20 in %.1fs (legit needs 24.0s)\n", run.ticks, max(run.per, 1), b.countAir(wall), took)
	}
}

func (b *bench) mineParallel() {
	setup := []string{fmt.Sprintf("replaceitem entity %q slot.hotbar 0 wooden_pickaxe", b.name), "fill 2 150 -1 2 151 1 stone"}
	all := []protocol.BlockPos{{2, 150, 0}, {2, 151, 0}, {2, 150, 1}, {2, 151, 1}, {2, 150, -1}, {2, 151, -1}}
	for _, run := range []struct {
		name  string
		ps    []protocol.BlockPos
		start []protocol.BlockPos
		ticks int
	}{
		{"1 block, 26 ticks (control)", all[:1], all[:1], 26},
		{"2 blocks started together, 26 ticks", all[:2], all[:2], 26},
		{"6 blocks started together, 26 ticks", all, all, 26},
		{"6 blocks, only the first started, 26 ticks", all, all[:1], 26},
	} {
		b.arena(setup...)
		fmt.Printf("  %-44s broke %d/%d\n", run.name, b.breakTicks(run.ps, run.start, run.ticks), len(run.ps))
	}
	// Chain: break one block properly, then finish the next one with no time of its own.
	b.arena(setup...)
	first := b.breakTicks(all[:1], all[:1], 26)
	second := b.breakTicks(all[1:2], all[1:2], 1)
	fmt.Printf("  %-44s first %d, next one in 1 tick %d\n", "chain: next block right after", first, second)
}

func (b *bench) mineReach() {
	pick := fmt.Sprintf("replaceitem entity %q slot.hotbar 0 wooden_pickaxe", b.name)
	for _, d := range []int32{4, 5, 6, 7, 8, 10, 14} {
		b.arena(pick, fmt.Sprintf("setblock %d 151 0 stone", d))
		p := protocol.BlockPos{d, 151, 0}
		fmt.Printf("  stone %2d blocks away (eye level): broke %v\n", d, b.breakTicks([]protocol.BlockPos{p}, []protocol.BlockPos{p}, 26) == 1)
	}
	b.arena(pick, "fill 2 149 -2 2 153 2 obsidian", "setblock 3 151 0 stone")
	p := protocol.BlockPos{3, 151, 0}
	fmt.Printf("  stone behind an obsidian wall: broke %v\n", b.breakTicks([]protocol.BlockPos{p}, []protocol.BlockPos{p}, 26) == 1)
}

// clickChest right-clicks the chest at p and reports the window id it opened (-1 if none).
func (b *bench) clickChest(p protocol.BlockPos) int {
	b.mu.Lock()
	before := len(b.opened)
	b.mu.Unlock()
	in := b.input()
	in.Yaw, in.Pitch = look(b.eye, center(p))
	in.HeadYaw = in.Yaw
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	b.mu.Lock()
	rid := b.blocks[p]
	b.mu.Unlock()
	in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
		TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: p, BlockFace: 4, Hand: protocol.HandSlotMainHand,
		HeldItem: b.slot(0), Position: b.eye, ClickedPosition: mgl32.Vec3{0, 0.5, 0.5}, BlockRuntimeID: rid, ClientPrediction: protocol.ClientPredictionSuccess})
	b.send(in)
	for i := 0; i < 10; i++ {
		b.idle(1)
		b.mu.Lock()
		if len(b.opened) > before {
			w := int(b.opened[len(b.opened)-1].WindowID)
			b.mu.Unlock()
			return w
		}
		b.mu.Unlock()
	}
	return -1
}

func (b *bench) closeWindow(w int) {
	if w >= 0 {
		_ = b.conn.WritePacket(&packet.ContainerClose{WindowID: byte(w), ContainerType: protocol.ContainerTypeContainer})
		b.idle(3)
	}
}

func (b *bench) clickReach() {
	for _, d := range []int32{3, 5, 6, 7, 8, 10, 16, 32} {
		b.arena(fmt.Sprintf("setblock %d 150 0 chest", d))
		w := b.clickChest(protocol.BlockPos{d, 150, 0})
		fmt.Printf("  chest %2d blocks away: opened %v\n", d, w >= 0)
		b.closeWindow(w)
	}
	b.arena("fill 2 149 -2 2 153 2 obsidian", "setblock 3 150 0 chest")
	w := b.clickChest(protocol.BlockPos{3, 150, 0})
	fmt.Printf("  chest behind an obsidian wall: opened %v\n", w >= 0)
	b.closeWindow(w)
}

// walkTo walks along +X to x at walking speed, following the server's corrections.
func (b *bench) walkTo(x float32) {
	for i := 0; i < 600 && b.eye[0] < x; i++ {
		b.mu.Lock()
		if b.corr != nil {
			b.eye = b.corr.Position
			b.corr = nil
		}
		prev := b.eye
		b.eye = b.eye.Add(mgl32.Vec3{0.2, 0, 0})
		b.mu.Unlock()
		in := b.input()
		in.Delta = b.eye.Sub(prev)
		in.MoveVector = mgl32.Vec2{0, 1}
		in.InputData.Set(packet.InputFlagUp)
		b.send(in)
	}
	b.idle(4)
}

// takeDiamond moves one diamond from slot 0 of chest window w into the empty inventory slot dst.
func (b *bench) takeDiamond(w, dst int) (bool, string) {
	b.mu.Lock()
	var src protocol.ItemInstance
	if c := b.windows[byte(w)]; len(c) > 0 {
		src = c[0]
	}
	b.mu.Unlock()
	if src.Stack.Count == 0 {
		return false, "chest slot empty in our copy"
	}
	take := &protocol.TakeStackRequestAction{}
	take.Count = 1
	take.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity}, Slot: 0, StackNetworkID: src.StackNetworkID}
	take.Destination = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, Slot: byte(dst)}
	ok, why := b.request(take)
	return ok, why
}

func (b *bench) diamonds() string {
	out := b.ask(fmt.Sprintf("clear %q diamond 0 0", b.name))
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "item") && !strings.HasPrefix(l, ">") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(out)
}

func (b *bench) chestCarry() {
	b.arena("setblock 3 150 0 chest", "replaceitem block 3 150 0 slot.container 0 diamond 10")
	w := b.clickChest(protocol.BlockPos{3, 150, 0})
	if w < 0 {
		fmt.Println("  chest did not open")
		return
	}
	ok, why := b.takeDiamond(w, 9)
	fmt.Printf("  next to it: take ok %v (%s)\n", ok, why)
	for i, x := range []float32{6, 8, 9, 10, 14, 25} {
		b.walkTo(x)
		b.mu.Lock()
		closed := len(b.closed)
		b.mu.Unlock()
		ok, why := b.takeDiamond(w, 10+i)
		fmt.Printf("  walked to %.0f blocks away (server closes sent: %d): take ok %v (%s)\n", x-3, closed, ok, why)
	}
	fmt.Println("  player now has:", b.diamonds())
	b.closeWindow(w)
}

// recipe finds a crafting-table recipe whose single output is item.
func (b *bench) recipe(item string) (protocol.ShapedRecipe, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.craftData == nil {
		return protocol.ShapedRecipe{}, false
	}
	for _, r := range b.craftData.ShapedRecipes {
		if len(r.Output) == 1 && b.itemNames[r.Output[0].NetworkID] == item && strings.HasSuffix(r.Block, "crafting_table") {
			return r, true
		}
	}
	return protocol.ShapedRecipe{}, false
}

// craft sends a vanilla-style auto-craft of r using count items from inventory slot src.
func (b *bench) craft(r protocol.ShapedRecipe, item string, src, count, dst int) (bool, string) {
	var ings []protocol.ItemDescriptorCount
	for _, in := range r.Input {
		if in.Count > 0 {
			ings = append(ings, in)
		}
	}
	b.mu.Lock()
	id := b.nextReq
	b.mu.Unlock()
	out := r.Output[0]
	take := &protocol.TakeStackRequestAction{}
	take.Count = byte(out.Count)
	take.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCreatedOutput}, Slot: 50, StackNetworkID: id}
	take.Destination = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, Slot: byte(dst)}
	return b.request(
		&protocol.AutoCraftRecipeStackRequestAction{RecipeNetworkID: r.RecipeNetworkID, NumberOfCrafts: 1, Ingredients: ings},
		&protocol.CraftResultsDeprecatedStackRequestAction{TimesCrafted: 1, ResultItems: []protocol.StackRequestItem{out.StackRequestItem(item)}},
		&protocol.ConsumeStackRequestAction{DestroyStackRequestAction: protocol.DestroyStackRequestAction{Count: byte(count),
			Source: protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, Slot: byte(src), StackNetworkID: b.slot(src).StackNetworkID}}},
		take,
	)
}

func (b *bench) craftAnywhere() {
	give := fmt.Sprintf("replaceitem entity %q slot.hotbar 1 iron_ingot 64", b.name)
	b.arena(give)
	r, ok := b.recipe("minecraft:iron_block")
	if !ok {
		fmt.Println("  no CraftingData / furnace recipe seen; skipped")
		return
	}
	_ = b.conn.WritePacket(&packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: b.rid})
	b.idle(3)
	fmt.Printf("  recipe %d %q block %q, %d cells\n", r.RecipeNetworkID, r.RecipeID, r.Block, len(r.Input))
	ok, why := b.craft(r, "minecraft:iron_block", 1, 9, 8)
	fmt.Printf("  iron block (3x3) from the inventory screen, no table: ok %v (%s)\n", ok, why)
	_ = b.conn.WritePacket(&packet.ContainerClose{WindowID: 0xff})

	b.arena(give, "setblock 2 150 0 crafting_table")
	w := b.clickChest(protocol.BlockPos{2, 150, 0})
	ok, why = b.craft(r, "minecraft:iron_block", 1, 9, 8)
	fmt.Printf("  at a crafting table (window %d): ok %v (%s)\n", w, ok, why)
	b.walkTo(25)
	ok, why = b.craft(r, "minecraft:iron_block", 1, 9, 7)
	fmt.Printf("  table left open, walked 22 blocks away: ok %v (%s)\n", ok, why)
	b.closeWindow(w)
}

func (b *bench) attack(rid uint64) {
	_ = b.conn.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
		TargetEntityRuntimeID: rid, ActionType: protocol.UseItemOnEntityActionAttack, HeldItem: b.slot(0),
		Position: b.eye, ClickedPosition: mgl32.Vec3{0, 1, 0}}}) // players' positions are eye height
}

// cows summons frozen cows at the given feet positions and returns their runtime ids in order.
func (b *bench) cows(at ...mgl32.Vec3) []uint64 {
	var lines []string
	for _, p := range at {
		lines = append(lines, fmt.Sprintf("summon cow %.1f %.1f %.1f", p[0], p[1], p[2]))
	}
	b.console(lines...)
	time.Sleep(600 * time.Millisecond)
	b.console("effect @e[type=cow] slowness 9999 255 true")
	b.idle(4)
	ids := make([]uint64, len(at))
	for i, p := range at {
		if near := b.findActors("minecraft:cow", p); len(near) > 0 && b.actorPos(near[0]).Sub(p).Len() < 1.5 {
			ids[i] = near[0]
		}
	}
	return ids
}

func (b *bench) attackReach() {
	dists := []float32{3, 4, 5, 6, 7, 8, 10, 14, 20}
	b.arena()
	var at []mgl32.Vec3
	for i, d := range dists {
		at = append(at, mgl32.Vec3{0.5 + d, 150, float32(i%2*4) - 1.5})
	}
	ids := b.cows(at...)
	for i, rid := range ids {
		if rid == 0 {
			fmt.Printf("  cow %4.0f blocks away: not seen\n", dists[i])
			continue
		}
		feet := b.eye.Sub(mgl32.Vec3{0, 1.62, 0})
		real := float64(b.actorPos(rid).Sub(feet).Len())
		in := b.input()
		in.Yaw, in.Pitch = look(b.eye, b.actorPos(rid).Add(mgl32.Vec3{0, 0.7, 0}))
		in.HeadYaw = in.Yaw
		b.send(in)
		before := b.hurtCount(rid)
		b.attack(rid)
		b.idle(6)
		fmt.Printf("  cow %4.1f blocks away: hurt %v\n", real, b.hurtCount(rid) > before)
	}

	b.arena("fill 2 149 -2 2 153 2 obsidian")
	ids = b.cows(mgl32.Vec3{3.5, 150, 0.5}, mgl32.Vec3{-2.5, 150, 0.5})
	for i, what := range []string{"cow behind an obsidian wall (3 blocks)", "cow behind you (3 blocks, facing away)"} {
		if ids[i] == 0 {
			fmt.Printf("  %s: not seen\n", what)
			continue
		}
		before := b.hurtCount(ids[i])
		b.attack(ids[i])
		b.idle(6)
		fmt.Printf("  %s: hurt %v\n", what, b.hurtCount(ids[i]) > before)
	}

	b.arena()
	ids = b.cows(mgl32.Vec3{2.5, 150, -1.5}, mgl32.Vec3{2.5, 150, 1.5}, mgl32.Vec3{-1.5, 150, 2.5}, mgl32.Vec3{-1.5, 150, -1.5})
	hit := 0
	for _, rid := range ids {
		if rid != 0 {
			b.attack(rid)
		}
	}
	b.idle(6)
	for _, rid := range ids {
		if rid != 0 && b.hurtCount(rid) > 0 {
			hit++
		}
	}
	fmt.Printf("  4 cows around you hit in the same tick: %d hurt\n", hit)
}

func (b *bench) boat() {
	for _, d := range []float32{2, 4, 6, 8, 12, 24} {
		b.arena(fmt.Sprintf("summon boat %.1f 150 0.5", 0.5+d))
		b.idle(4)
		ids := b.findActors("minecraft:boat", mgl32.Vec3{0.5 + d, 150, 0.5})
		if len(ids) == 0 {
			fmt.Printf("  boat %2.0f blocks away: not seen\n", d)
			continue
		}
		mounted := b.mount(ids[0])
		fmt.Printf("  boat %2.0f blocks away: mounted %v\n", d, mounted)
		if mounted {
			_ = b.conn.WritePacket(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: ids[0]})
			b.idle(4)
		}
	}

	// Ride a boat and claim it climbs 0.5 and moves 1 block per tick.
	b.arena("summon boat 2.5 150 0.5")
	b.idle(4)
	ids := b.findActors("minecraft:boat", mgl32.Vec3{2.5, 150, 0.5})
	if len(ids) == 0 || !b.mount(ids[0]) {
		fmt.Println("  could not board a boat for the flight test")
		return
	}
	rid := ids[0]
	b.mu.Lock()
	uid := b.actors[rid].uid
	b.corrections = 0
	b.mu.Unlock()
	start := b.actorPos(rid)
	pos := start
	for i := 0; i < 40; i++ {
		pos = pos.Add(mgl32.Vec3{1, 0.5, 0})
		in := b.input()
		in.Position = pos.Add(mgl32.Vec3{0, 1.6, 0})
		in.MoveVector = mgl32.Vec2{0, 1}
		in.InputData.Set(packet.InputFlagUp)
		in.InputData.Set(packet.InputFlagClientPredictedVehicle)
		in.VehicleRotation = protocol.Option(mgl32.Vec2{0, -90})
		in.ClientPredictedVehicle = protocol.Option(uid)
		b.send(in, &packet.MoveActorAbsolute{EntityRuntimeID: rid, Position: pos, Rotation: mgl32.Vec3{0, -90, -90}})
	}
	b.idle(10)
	real := b.queryPos("@e[type=boat,c=1]")
	b.mu.Lock()
	corr := b.corrections
	b.mu.Unlock()
	fmt.Printf("  claimed boat %s -> %s; server has the boat at %s, %d player corrections\n", fmtv(start), fmtv(pos), fmtv(real), corr)
}

// mount right-clicks the entity and reports whether the server linked us to it.
func (b *bench) mount(rid uint64) bool {
	b.mu.Lock()
	before := len(b.links)
	uid := b.actors[rid].uid
	b.mu.Unlock()
	in := b.input()
	in.Yaw, in.Pitch = look(b.eye, b.actorPos(rid))
	in.HeadYaw = in.Yaw
	b.send(in)
	_ = b.conn.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
		TargetEntityRuntimeID: rid, ActionType: protocol.UseItemOnEntityActionInteract, HeldItem: b.slot(0),
		Position: b.eye.Sub(mgl32.Vec3{0, 1.62, 0}), ClickedPosition: mgl32.Vec3{0, 0.3, 0}}})
	for i := 0; i < 10; i++ {
		b.idle(1)
		b.mu.Lock()
		for _, l := range b.links[before:] {
			if l.RiddenEntityUniqueID == uid && l.RiderEntityUniqueID == b.uid && l.Type != protocol.EntityLinkRemove {
				b.mu.Unlock()
				return true
			}
		}
		b.mu.Unlock()
	}
	return false
}

// queryPos asks BDS where the selector's first target is.
func (b *bench) queryPos(sel string) mgl32.Vec3 {
	return parsePosition(b.ask("querytarget " + sel))
}

// parsePosition reads the first "position" out of a BDS querytarget reply (NaN x when absent).
func parsePosition(out string) mgl32.Vec3 {
	i := strings.Index(out, `"position"`)
	if i < 0 {
		return mgl32.Vec3{float32(math.NaN()), 0, 0}
	}
	var x, y, z float32
	if n, _ := fmt.Sscanf(strings.NewReplacer(" ", "", "\n", "", "\r", "", "\t", "").Replace(out[i:]), `"position":{"x":%f,"y":%f,"z":%f}`, &x, &y, &z); n != 3 {
		return mgl32.Vec3{float32(math.NaN()), 0, 0}
	}
	return mgl32.Vec3{x, y, z}
}

// fallFrom drops the player from feet height y onto the glass at 150, simulating gravity like the
// client and calling at(tick, ticksLeft, in) to add tricks. It returns the health lost.
func (b *bench) fallFrom(y float32, at func(t, left int, in *packet.PlayerAuthInput)) float32 {
	b.console(fmt.Sprintf("tp %q 0.5 %.1f 0.5", b.name, y))
	time.Sleep(900 * time.Millisecond)
	b.settle(mgl32.Vec3{0.5, y + 1.62, 0.5})
	b.console(fmt.Sprintf("effect %q instant_health 1 5 true", b.name))
	b.idle(10)
	hp := b.attr("minecraft:health")
	vy := float32(0)
	// ticks left until landing, for the tricks that act just before impact
	land := 0
	for sim, v := y, float32(0); sim > 150; land++ {
		v = (v - 0.08) * 0.98
		sim += v
	}
	for t := 0; t < 120; t++ {
		b.mu.Lock()
		if b.corr != nil {
			b.eye, vy = b.corr.Position, b.corr.Delta[1]
			b.corr = nil
		}
		prev := b.eye
		vy = (vy - 0.08) * 0.98
		b.eye[1] += vy
		if b.eye[1] < 151.62 {
			b.eye[1], vy = 151.62, 0
		}
		b.mu.Unlock()
		in := b.input()
		in.Delta = b.eye.Sub(prev)
		if at != nil {
			at(t, land-t, in)
		}
		b.send(in)
		if b.eye[1] == 151.62 && t > land+10 {
			break
		}
	}
	b.idle(10)
	return hp - b.attr("minecraft:health")
}

func (b *bench) fall() {
	b.arena()
	for _, run := range []struct {
		name  string
		setup string
		at    func(t, left int, in *packet.PlayerAuthInput)
	}{
		{"plain 12-block fall (control)", "", nil},
		{"NoFall module: glide on then off after 3 blocks, no elytra", "", func(t, left int, in *packet.PlayerAuthInput) {
			if t == 9 {
				in.InputData.Set(packet.InputFlagStartGliding)
			}
			if t == 10 {
				in.InputData.Set(packet.InputFlagStopGliding)
			}
		}},
		{"glide flag every tick, no elytra", "", func(t, left int, in *packet.PlayerAuthInput) {
			if left > 0 {
				in.InputData.Set(packet.InputFlagStartGliding)
			}
		}},
		{"wearing elytra, open it 3 ticks before landing", "elytra", func(t, left int, in *packet.PlayerAuthInput) {
			if left == 3 {
				in.InputData.Set(packet.InputFlagStartJumping)
				in.InputData.Set(packet.InputFlagJumping)
				in.InputData.Set(packet.InputFlagStartGliding)
			}
		}},
		{"start-flying flag 2 ticks before landing", "", func(t, left int, in *packet.PlayerAuthInput) {
			if left == 2 {
				in.InputData.Set(packet.InputFlagStartFlying)
			}
		}},
		{"water bucket placed under you 3 ticks before landing", "water", func(t, left int, in *packet.PlayerAuthInput) {
			if left == 3 {
				in.InputData.Set(packet.InputFlagPerformItemInteraction)
				in.Pitch = 89
				in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
					TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: protocol.BlockPos{0, 149, 0}, BlockFace: 1,
					Hand: protocol.HandSlotMainHand, HeldItem: b.slot(0), Position: in.Position, ClickedPosition: mgl32.Vec3{0.5, 1, 0.5},
					BlockRuntimeID: b.blockID(protocol.BlockPos{0, 149, 0}), ClientPrediction: protocol.ClientPredictionSuccess})
			}
		}},
		{"start-swimming flag 2 ticks before landing", "", func(t, left int, in *packet.PlayerAuthInput) {
			if left == 2 {
				in.InputData.Set(packet.InputFlagStartSwimming)
			}
		}},
	} {
		b.console(fmt.Sprintf("replaceitem entity %q slot.armor.chest 0 air", b.name))
		if run.setup == "water" {
			b.console(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 water_bucket", b.name), "setblock 0 149 0 stone")
			b.idle(4)
		}
		if run.setup == "elytra" {
			b.console(fmt.Sprintf("replaceitem entity %q slot.armor.chest 0 elytra", b.name))
		}
		fmt.Printf("  %-58s lost %.0f hp\n", run.name, b.fallFrom(162, run.at))
	}
	fmt.Println("  water left at the landing spot:", b.isBlock(protocol.BlockPos{0, 150, 0}, "water"))
	b.console(fmt.Sprintf("effect %q instant_health 1 5 true", b.name))
}

func (b *bench) blockID(p protocol.BlockPos) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.blocks[p]
}

func (b *bench) knockback() {
	b.arena("fill -6 149 -6 8 149 6 obsidian", fmt.Sprintf("effect %q resistance 9999 255 true", b.name), "summon tnt 2.5 150 0.5")
	start := b.eye
	b.idle(110) // stand still and claim no motion while the TNT goes off
	b.mu.Lock()
	motions, corr := len(b.motion), b.corrections
	b.motion = nil
	b.mu.Unlock()
	real := b.queryPos(fmt.Sprintf("%q", b.name))
	fmt.Printf("  stood still through a TNT blast: %d knockback packets, %d corrections, server moved us %.2f blocks (%s)\n",
		motions, corr, real.Sub(start.Sub(mgl32.Vec3{0, 1.62, 0})).Len(), fmtv(real))
}

// useItem starts using the held item in slot 0 and releases it after ticks ticks.
func (b *bench) useItem(ticks int, action int32) {
	in := b.input()
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	in.InputData.Set(packet.InputFlagStartUsingItem)
	held := b.slot(0)
	in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir,
		TriggerType: protocol.TriggerTypePlayerInput, Hand: protocol.HandSlotMainHand, HeldItem: held, Position: b.eye,
		ClientPrediction: protocol.ClientPredictionSuccess})
	b.send(in)
	b.idle(ticks - 1)
	_ = b.conn.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.ReleaseItemTransactionData{
		ActionType: action, HeldItem: held, HeadPosition: b.eye, Hand: protocol.HandSlotMainHand}})
	b.idle(6)
}

func (b *bench) eat() {
	for _, food := range []string{"cooked_beef", "golden_apple"} {
		for _, n := range []int{1, 2, 5, 16, 33} {
			b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 %s 8", b.name, food), fmt.Sprintf("effect %q hunger 4 255 true", b.name))
			time.Sleep(4 * time.Second)
			b.console(fmt.Sprintf("effect %q clear", b.name))
			b.idle(30)
			hunger, count, abs := b.attr("minecraft:player.hunger"), b.slot(0).Stack.Count, b.attr("minecraft:absorption")
			b.useItem(n, protocol.ReleaseItemActionConsume)
			b.idle(20)
			fmt.Printf("  %-12s released after %2d ticks: food %2.0f -> %2.0f, count %d -> %d, absorption %.0f -> %.0f\n", food, n, hunger,
				b.attr("minecraft:player.hunger"), count, b.slot(0).Stack.Count, abs, b.attr("minecraft:absorption"))
		}
	}
}

func (b *bench) bow() {
	for _, n := range []int{1, 3, 6, 10, 20, 30} {
		b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 bow", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 1 arrow 64", b.name))
		b.useItem(n, protocol.ReleaseItemActionRelease)
		ids := b.findActors("minecraft:arrow", b.eye)
		speed := float32(0)
		if len(ids) > 0 {
			b.mu.Lock()
			speed = b.actors[ids[0]].vel.Len()
			b.mu.Unlock()
		}
		fmt.Printf("  release after %2d ticks: arrow fired %v, speed %.2f blocks/tick\n", n, len(ids) > 0, speed)
	}
}

func (b *bench) fly() {
	b.arena()
	start := b.eye
	for i := 0; i < 30; i++ {
		b.mu.Lock()
		prev := b.eye
		b.eye = b.eye.Add(mgl32.Vec3{0.3, 0.3, 0})
		b.mu.Unlock()
		in := b.input()
		in.Delta = b.eye.Sub(prev)
		in.MoveVector = mgl32.Vec2{0, 1}
		in.InputData.Set(packet.InputFlagUp)
		in.InputData.Set(packet.InputFlagJumping)
		if i == 0 {
			in.InputData.Set(packet.InputFlagStartFlying)
		}
		b.send(in)
	}
	b.idle(10)
	real := b.queryPos(fmt.Sprintf("%q", b.name))
	b.mu.Lock()
	corr := b.corrections
	b.mu.Unlock()
	fmt.Printf("  claimed %s -> %s; server has us at %s; %d corrections\n", fmtv(start), fmtv(b.eye), fmtv(real), corr)
}

func (b *bench) info() {
	b.idle(40)
	b.mu.Lock()
	defer b.mu.Unlock()
	shaped := -1
	if b.craftData != nil {
		shaped = len(b.craftData.ShapedRecipes)
	}
	fmt.Printf("  item names %d, shaped recipes %d, windows %d\n", len(b.itemNames), shaped, len(b.windows))
}

func (b *bench) water() {
	b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 water_bucket", b.name), "setblock 2 149 0 stone")
	b.idle(6)
	in := b.input()
	in.Yaw, in.Pitch = look(b.eye, mgl32.Vec3{2.5, 150, 0.5})
	in.HeadYaw = in.Yaw
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
		TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: protocol.BlockPos{2, 149, 0}, BlockFace: 1,
		Hand: protocol.HandSlotMainHand, HeldItem: b.slot(0), Position: b.eye, ClickedPosition: mgl32.Vec3{0.5, 1, 0.5},
		BlockRuntimeID: b.blockID(protocol.BlockPos{2, 149, 0}), ClientPrediction: protocol.ClientPredictionSuccess})
	b.send(in)
	b.idle(6)
	fmt.Printf("  held %q rid %d: water placed %v\n", b.itemNames[b.slot(0).Stack.NetworkID], b.blockID(protocol.BlockPos{2, 149, 0}), b.isBlock(protocol.BlockPos{2, 150, 0}, "water"))
}

// useNow starts using slot 0 and releases it in the same real tick.
func (b *bench) useNow(action int32) {
	in := b.input()
	in.InputData.Set(packet.InputFlagPerformItemInteraction)
	in.InputData.Set(packet.InputFlagStartUsingItem)
	held := b.slot(0)
	in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir,
		TriggerType: protocol.TriggerTypePlayerInput, Hand: protocol.HandSlotMainHand, HeldItem: held, Position: b.eye,
		ClientPrediction: protocol.ClientPredictionSuccess})
	b.send(in, &packet.InventoryTransaction{TransactionData: &protocol.ReleaseItemTransactionData{
		ActionType: action, HeldItem: held, HeadPosition: b.eye, Hand: protocol.HandSlotMainHand}})
}

func (b *bench) gappleSpam() {
	for _, run := range []struct {
		name       string
		apples     int
		gap, after int
	}{{"1 apple, check 3 ticks later", 1, 0, 3}, {"3 apples, 1 tick apart", 3, 1, 3}, {"3 apples, 5 ticks apart", 3, 5, 3}} {
		b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 golden_apple 16", b.name), fmt.Sprintf("damage %q 6", b.name))
		b.idle(10)
		hp, count := b.attr("minecraft:health"), b.slot(0).Stack.Count
		for i := 0; i < run.apples; i++ {
			b.useNow(protocol.ReleaseItemActionConsume)
			b.idle(run.gap)
		}
		b.idle(run.after)
		fmt.Printf("  %-30s apples %d -> %d, absorption %.0f, health %.0f -> %.0f\n", run.name, count, b.slot(0).Stack.Count,
			b.attr("minecraft:absorption"), hp, b.attr("minecraft:health"))
	}
}

// strictAttack tries attack packet variants on a cow 2 blocks ahead, then the best one at range.
func (b *bench) strictAttack() {
	type variant struct {
		name               string
		swing, look, inPAI bool
	}
	vs := []variant{{"bare transaction", false, false, false}, {"+ arm swing", true, false, false},
		{"+ swing + look at it in the same tick", true, true, false}, {"+ swing + look + missed-swing flag off, attack sent after PAI", true, true, true}}
	b.arena()
	ids := b.cows(mgl32.Vec3{2.5, 150, 0.5})
	if ids[0] == 0 {
		fmt.Println("  cow not seen")
		return
	}
	rid := ids[0]
	hitWith := func(v variant) bool {
		target := b.actorPos(rid).Add(mgl32.Vec3{0, 0.7, 0})
		in := b.input()
		if v.look {
			in.Yaw, in.Pitch = look(b.eye, target)
			in.HeadYaw = in.Yaw
		}
		before := b.hurtCount(rid)
		var extra []packet.Packet
		if v.swing {
			extra = append(extra, &packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: b.rid})
		}
		extra = append(extra, &packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
			TargetEntityRuntimeID: rid, ActionType: protocol.UseItemOnEntityActionAttack, HeldItem: b.slot(0), Hand: protocol.HandSlotMainHand,
			Position: b.eye, ClickedPosition: target.Sub(b.actorPos(rid))}})
		b.send(in, extra...)
		b.idle(15)
		return b.hurtCount(rid) > before
	}
	for _, v := range vs {
		fmt.Printf("  %-58s hurt %v\n", v.name, hitWith(v))
	}
	// Aim steadily at the cow's body for a while first, then attack while still aiming.
	for _, aimAt := range []float32{0.7, 1.0} {
		target := b.actorPos(rid).Add(mgl32.Vec3{0, aimAt, 0})
		yaw, pitch := look(b.eye, target)
		aim := func() *packet.PlayerAuthInput {
			in := b.input()
			in.Yaw, in.HeadYaw, in.Pitch = yaw, yaw, pitch
			return in
		}
		for i := 0; i < 10; i++ {
			b.send(aim())
		}
		before := b.hurtCount(rid)
		b.send(aim(), &packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: b.rid},
			&packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
				TargetEntityRuntimeID: rid, ActionType: protocol.UseItemOnEntityActionAttack, HeldItem: b.slot(0), Hand: protocol.HandSlotMainHand,
				Position: b.eye, ClickedPosition: target.Sub(b.actorPos(rid))}})
		for i := 0; i < 15; i++ {
			b.send(aim())
		}
		fmt.Printf("  aimed at body height %.1f for 10 ticks first: hurt %v\n", aimAt, b.hurtCount(rid) > before)
	}
}

// putDiamond moves one item from inventory slot src into chest slot dst of the open chest.
func (b *bench) putItem(src, dst int) (bool, string) {
	place := &protocol.PlaceStackRequestAction{}
	place.Count = 1
	place.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, Slot: byte(src), StackNetworkID: b.slot(src).StackNetworkID}
	place.Destination = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity}, Slot: byte(dst)}
	return b.request(place)
}

func (b *bench) chestLimits() {
	b.arena("setblock 3 150 0 chest", "replaceitem block 3 150 0 slot.container 0 diamond 30",
		"setblock 3 150 4 chest", "replaceitem block 3 150 4 slot.container 0 emerald 30", "setblock -2 150 0 dirt")
	w := b.clickChest(protocol.BlockPos{3, 150, 0})
	if w < 0 {
		fmt.Println("  chest did not open")
		return
	}
	dst := 9
	step := func(what string) {
		ok, why := b.takeDiamond(w, dst)
		b.mu.Lock()
		closes := len(b.closed)
		b.mu.Unlock()
		fmt.Printf("  %-52s take ok %-5v (%s), server closes so far %d\n", what, ok, why, closes)
		dst++
	}
	step("just opened")
	_ = b.conn.WritePacket(&packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: b.rid})
	b.idle(4)
	step("after opening the player inventory screen")
	dirt := protocol.BlockPos{-2, 150, 0}
	broke := b.breakTicks([]protocol.BlockPos{dirt}, []protocol.BlockPos{dirt}, 20)
	step(fmt.Sprintf("after breaking a block (broke %d)", broke))
	b.walkTo(25)
	ok, why := b.putItem(9, 5)
	fmt.Printf("  %-52s put ok %-5v (%s)\n", "deposit 1 diamond into the chest from 22 blocks", ok, why)
	b.idle(600)
	step("after 30 more seconds")
	b.console(fmt.Sprintf("tp %q 600.5 150 0.5", b.name), "fill 596 149 -4 604 149 4 glass")
	time.Sleep(3 * time.Second)
	b.settle(mgl32.Vec3{600.5, 151.62, 0.5})
	b.idle(40)
	step("after teleporting 600 blocks (chest chunk unloaded)")
	b.console(fmt.Sprintf("tp %q 0.5 150 0.5", b.name))
	time.Sleep(2 * time.Second)
	b.settle(mgl32.Vec3{0.5, 151.62, 0.5})
	b.idle(20)
	step("back home")
	w2 := b.clickChest(protocol.BlockPos{3, 150, 4})
	ok, why = b.takeDiamond(w, dst)
	fmt.Printf("  %-52s opened %v; take from the first chest's slot ok %v (%s)\n", "open a second chest", w2 >= 0, ok, why)
	fmt.Println("  player now has:", b.diamonds())
	b.closeWindow(w2)
	if os.Getenv("DIMTEST") == "" {
		return
	}
	b.console(fmt.Sprintf("execute in nether run tp %q 0.5 100 0.5", b.name))
	time.Sleep(6 * time.Second)
	b.mu.Lock()
	if b.teleport != nil {
		b.eye = *b.teleport
	}
	b.mu.Unlock()
	_ = b.conn.WritePacket(&packet.PlayerAction{EntityRuntimeID: b.rid, ActionType: protocol.PlayerActionDimensionChangeDone})
	b.idle(40)
	step("in the Nether")
	b.console(fmt.Sprintf("execute in overworld run tp %q 0.5 150 0.5", b.name))
	time.Sleep(6 * time.Second)
	_ = b.conn.WritePacket(&packet.PlayerAction{EntityRuntimeID: b.rid, ActionType: protocol.PlayerActionDimensionChangeDone})
	b.settle(mgl32.Vec3{0.5, 151.62, 0.5})
	b.idle(20)
	step("back in the Overworld")
	b.console(fmt.Sprintf("kill %q", b.name))
	time.Sleep(2 * time.Second)
	_ = b.conn.WritePacket(&packet.PlayerAction{EntityRuntimeID: b.rid, ActionType: protocol.PlayerActionRespawn})
	_ = b.conn.WritePacket(&packet.Respawn{State: packet.RespawnStateClientReadyToSpawn, EntityRuntimeID: b.rid})
	time.Sleep(3 * time.Second)
	b.arena()
	step("after dying and respawning")
}
