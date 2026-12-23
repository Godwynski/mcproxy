package hack

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// simStorage is the server's side of chests and shulker boxes in a buildSim.
type simStorage struct {
	contents map[mcstructure.Pos][]protocol.ItemInstance
	open     *mcstructure.Pos
	stackID  int32
	opened   int               // containers opened
	boxesAt  []mcstructure.Pos // where shulker boxes were put down
	keepBox  bool              // a broken box does not come back
	noTakes  bool              // the server refuses every move out of a container
	drops    map[uint64]protocol.ItemInstance
	atBreak  int               // free slots when a box was broken
	landing  func() mgl32.Vec3 // where a broken box comes to lie, if not next to where it stood
}

const simWindow = 7

func (s *buildSim) isContainer(p mcstructure.Pos) bool {
	return builderStorageBlock("minecraft:" + s.at(p))
}

// chest puts a chest with stacks at p.
func (s *buildSim) chest(p mcstructure.Pos, stacks ...protocol.ItemInstance) {
	s.grid.set(p.X, p.Y, p.Z, "minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	s.fill(p, stacks)
}

func (s *buildSim) fill(p mcstructure.Pos, stacks []protocol.ItemInstance) {
	if s.contents == nil {
		s.contents, s.drops = map[mcstructure.Pos][]protocol.ItemInstance{}, map[uint64]protocol.ItemInstance{}
	}
	all := make([]protocol.ItemInstance, 27)
	for i, stack := range stacks {
		s.stackID++
		stack.StackNetworkID = 5000 + s.stackID
		all[i] = stack
	}
	s.contents[p] = all
}

// shulker is a carried box; its stacks are in the item's NBT as the server sends them.
func (s *buildSim) shulker(stacks ...protocol.ItemInstance) protocol.ItemInstance {
	s.w.ItemNames[60] = "minecraft:blue_shulker_box"
	var items []any
	for i, stack := range stacks {
		if stack.Stack.Count > 0 {
			items = append(items, map[string]any{"Name": s.w.ItemName(stack), "Count": uint8(stack.Stack.Count), "Damage": int16(0), "Slot": uint8(i), "WasPickedUp": uint8(0)})
		}
	}
	s.stackID++
	box := item(60, 1)
	box.StackNetworkID, box.Stack.NBTData = 5000+s.stackID, map[string]any{"Items": items}
	return box
}

// boxStacks turns a box item back into what it holds.
func (s *buildSim) boxStacks(box protocol.ItemInstance) (out []protocol.ItemInstance) {
	items, _ := box.Stack.NBTData["Items"].([]any)
	for _, it := range items {
		tag := it.(map[string]any)
		for id, name := range s.w.ItemNames {
			if name == tag["Name"] {
				out = append(out, item(id, uint16(tag["Count"].(uint8))))
				break
			}
		}
	}
	return out
}

func (s *buildSim) openAt(p mcstructure.Pos) bool {
	if !s.isContainer(p) || s.contents[p] == nil {
		return false
	}
	if above := (mcstructure.Pos{X: p.X, Y: p.Y + 1, Z: p.Z}); strings.HasSuffix(s.at(p), "shulker_box") && s.at(above) != "air" {
		return true // the lid is blocked
	}
	s.open = &p
	s.opened++
	at := protocol.BlockPos{p.X, p.Y, p.Z}
	s.m.HandleServer(&packet.ContainerOpen{WindowID: simWindow, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: at})
	s.m.HandleServer(&packet.InventoryContent{WindowID: simWindow, Content: slices.Clone(s.contents[p])}) // no container name, like the real server
	return true
}

func (s *buildSim) putDown(at mcstructure.Pos, stack protocol.ItemInstance) {
	if isShulkerBox(s.w.ItemName(stack)) {
		s.fill(at, s.boxStacks(stack))
		s.boxesAt = append(s.boxesAt, at)
	}
}

func (s *buildSim) breakBox(p mcstructure.Pos) {
	if !isShulkerBox(s.at(p)) {
		return
	}
	s.atBreak = freeSlots(s.w)
	if s.keepBox {
		return
	}
	id := uint64(900 + len(s.boxesAt))
	s.drops[id] = s.shulker(s.contents[p]...)
	delete(s.contents, p)
	at := mgl32.Vec3{float32(p.X) + 0.9, float32(p.Y) + 0.1, float32(p.Z) + 0.9}
	if s.landing != nil {
		at = s.landing()
	}
	s.w.Entities[id] = &Entity{RuntimeID: id, Type: "minecraft:item", ItemName: "minecraft:blue_shulker_box", ItemCount: 1, Pos: at}
}

// inPickupRange is what BDS 1.26.70 does (measured): the player's box, a block wider and half a block higher
// and lower, must touch the item's.
func inPickupRange(eye, item mgl32.Vec3) bool {
	feet := eye.Y() - EyeHeight
	return mgl32.Abs(eye.X()-item.X()) < 1.425 && mgl32.Abs(eye.Z()-item.Z()) < 1.425 && item.Y()+0.25 > feet-0.5 && item.Y() < feet+2.3
}

// serve answers what the proxy sent about windows and stacks, and lets the player pick up drops close by.
func (s *buildSim) serve(t *testing.T) {
	t.Helper()
	for i := 0; i < len(s.ctx.toServer); i++ {
		switch p := s.ctx.toServer[i].(type) {
		case *packet.Interact:
			if p.ActionType == packet.InteractActionOpenInventory {
				s.m.HandleServer(&packet.ContainerOpen{WindowID: 3, ContainerType: 0xff})
			}
		case *packet.ContainerClose:
			if p.WindowID == simWindow {
				s.open = nil
			}
		case *packet.ItemStackRequest:
			for _, req := range p.Requests {
				s.m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{s.move(t, req)}})
			}
		}
	}
	for id, box := range s.drops {
		e := s.w.Entities[id]
		if inPickupRange(s.client, e.Pos) {
			if free := slices.IndexFunc(s.w.Inventory[:36], func(it protocol.ItemInstance) bool { return it.Stack.Count == 0 }); free >= 0 {
				s.w.Inventory[free] = box
				delete(s.drops, id)
				delete(s.w.Entities, id)
				s.m.HandleServer(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.w.Inventory)})
			}
		}
	}
}

// move carries out one stack request as the server would: the stacks must be the ones named, and fit.
func (s *buildSim) move(t *testing.T, req protocol.ItemStackRequest) protocol.ItemStackResponse {
	t.Helper()
	no := protocol.ItemStackResponse{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusError}
	slot := func(info protocol.StackRequestSlotInfo) *protocol.ItemInstance {
		var it *protocol.ItemInstance
		if id := info.Container.ContainerID; id == protocol.ContainerHotBar || id == protocol.ContainerInventory || id == protocol.ContainerCombinedHotBarAndInventory {
			it = &s.w.Inventory[info.Slot]
		} else if s.open != nil && !s.noTakes && id == slotKind(s.at(*s.open)) {
			it = &s.contents[*s.open][info.Slot]
		}
		if it != nil && it.Stack.Count > 0 && it.StackNetworkID != info.StackNetworkID {
			return nil
		}
		return it
	}
	report := func(info protocol.StackRequestSlotInfo, it protocol.ItemInstance) protocol.StackResponseContainerInfo {
		return protocol.StackResponseContainerInfo{Container: info.Container, SlotInfo: []protocol.StackResponseSlotInfo{
			{Slot: info.Slot, HotbarSlot: info.Slot, Count: byte(it.Stack.Count), StackNetworkID: it.StackNetworkID}}}
	}
	var from, to protocol.StackRequestSlotInfo
	switch a := req.Actions[0].(type) {
	case *protocol.PlaceStackRequestAction:
		from, to = a.Source, a.Destination
		src, dst := slot(from), slot(to)
		if src == nil || dst == nil || int(a.Count) > int(src.Stack.Count) ||
			dst.Stack.Count > 0 && (dst.Stack.NetworkID != src.Stack.NetworkID || int(dst.Stack.Count)+int(a.Count) > 64) {
			s.refused++
			return no
		}
		if dst.Stack.Count == 0 {
			s.stackID++
			*dst = *src
			dst.StackNetworkID, dst.Stack.Count = 5000+s.stackID, 0
		}
		dst.Stack.Count += uint16(a.Count)
		if src.Stack.Count -= uint16(a.Count); src.Stack.Count == 0 {
			*src = protocol.ItemInstance{}
		}
	case *protocol.SwapStackRequestAction:
		from, to = a.Source, a.Destination
		src, dst := slot(from), slot(to)
		if src == nil || dst == nil {
			s.refused++
			return no
		}
		*src, *dst = *dst, *src
	default:
		t.Fatalf("unexpected stack action %T", a)
	}
	return protocol.ItemStackResponse{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusOK,
		ContainerInfo: []protocol.StackResponseContainerInfo{report(from, *slotNow(s, from)), report(to, *slotNow(s, to))}}
}

// slotKind is the container ID the server wants in requests for the slots of a block.
func slotKind(name string) byte {
	switch {
	case isShulkerBox(name):
		return protocol.ContainerShulkerBox
	case strings.HasSuffix(name, "barrel"):
		return protocol.ContainerBarrel
	}
	return protocol.ContainerLevelEntity
}

func slotNow(s *buildSim, info protocol.StackRequestSlotInfo) *protocol.ItemInstance {
	if id := info.Container.ContainerID; id == protocol.ContainerHotBar || id == protocol.ContainerInventory || id == protocol.ContainerCombinedHotBarAndInventory {
		return &s.w.Inventory[info.Slot]
	}
	return &s.contents[*s.open][info.Slot]
}

func (s *buildSim) carried(name string) int { return builderItemCount(s.w, "minecraft:"+name) }

func TestAutoBuildTakesBlocksFromACarriedShulker(t *testing.T) {
	blocks := slab(10, 0, 20) // 200 planks, two loose stacks short
	s := newBuildSim(t, mcstructure.Pos{X: -4, Y: 64, Z: -9}, nil, blocks...)
	s.w.Inventory[2], s.w.Inventory[3] = item(11, 64), protocol.ItemInstance{}
	s.w.Inventory[20] = s.shulker(item(10, 64), item(11, 64), item(11, 64), item(11, 64))
	s.run(t, 6000, nil)
	s.down(t, blocks, 65)
	if len(s.boxesAt) != 1 || s.opened != 1 || carriedBoxes(s.w) != 1 {
		t.Fatalf("put the box down %d times, opened it %d times, carries %d", len(s.boxesAt), s.opened, carriedBoxes(s.w))
	}
	box := s.w.Inventory[slices.IndexFunc(s.w.Inventory, func(it protocol.ItemInstance) bool { return isShulkerBox(s.w.ItemName(it)) })]
	if left := boxItems(s.w, box); left["minecraft:cobblestone"] != 64 || left["minecraft:oak_planks"] != 3*64-(200-64) {
		t.Fatalf("the box came back with %v: only the missing planks should be gone", left)
	}
	if s.b.job.Box != nil || s.refused != 0 {
		t.Fatalf("box on record %v, %d requests refused", s.b.job.Box, s.refused)
	}
}

// junk fills every free slot but n with things the build has no use for.
func (s *buildSim) junk(n int) {
	for i := 35; i >= 0 && freeSlots(s.w) > n; i-- {
		if s.w.Inventory[i].Stack.Count == 0 {
			s.w.Inventory[i] = item(18, 1)
			s.w.Inventory[i].StackNetworkID = 7000 + int32(i)
		}
	}
}

// layers is a stack of 10 x 12 floors, one block type each.
func layers(names ...string) (out []mcstructure.Block) {
	for y, name := range names {
		for _, b := range slab(10, int32(y), 12) {
			b.Name = name
			out = append(out, b)
		}
	}
	return out
}

func fromStorage(at ...mcstructure.Pos) func(*BuilderConfig) {
	return func(c *BuilderConfig) { c.Material, c.Storage = "storage", at }
}

// The build needs more stacks than fit. Whatever it needs most of must not take every slot, or it waits
// forever for the block that comes next.
func TestAutoBuildLoadsWhatTheNextLayersNeed(t *testing.T) {
	blocks := layers("oak_planks", "oak_planks", "oak_planks", "brick_block", "oak_planks", "brick_block")
	planks, bricks := mcstructure.Pos{X: 7, Y: 64, Z: 0}, mcstructure.Pos{X: 7, Y: 64, Z: 2}
	s := newBuildSim(t, mcstructure.Pos{X: -5, Y: 64, Z: -13}, fromStorage(planks, bricks), blocks...)
	s.w.Inventory[2], s.w.Inventory[3] = protocol.ItemInstance{}, protocol.ItemInstance{}
	s.junk(4)
	var a, c []protocol.ItemInstance
	for range 9 {
		a, c = append(a, item(11, 64)), append(c, item(12, 64))
	}
	s.chest(planks, a...)
	s.grid.set(planks.X, planks.Y, planks.Z, "minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": uint8(0)})
	s.chest(bricks, c...)
	s.run(t, 20000, nil)
	s.down(t, blocks, 71)
	if s.carried("oak_planks") > 64 || s.carried("brick_block") > 64 || s.opened > 12 {
		t.Fatalf("%d planks and %d bricks left over, %d visits", s.carried("oak_planks"), s.carried("brick_block"), s.opened)
	}
}

func TestAutoBuildFetchesSupportBlocksWhenItNeedsThem(t *testing.T) {
	for _, from := range []string{"shulker", "chest"} {
		at := mcstructure.Pos{X: -2, Y: 64, Z: 2}
		s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, fromStorage(at), roof(12)...)
		s.w.Inventory[1] = protocol.ItemInstance{}
		if from == "shulker" {
			s.w.Inventory[20] = s.shulker(item(10, 64))
		} else {
			s.chest(at, item(10, 64))
		}
		s.run(t, 6000, nil)
		s.down(t, roof(12), 64)
		if s.opened != 1 {
			t.Errorf("%s: opened %d times", from, s.opened)
		}
	}
}

func TestAutoBuildLeavesSupportBlocksInStorageWhenNoneAreNeeded(t *testing.T) {
	at := mcstructure.Pos{X: -2, Y: 64, Z: 2}
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, fromStorage(at), slab(4, 0, 4)...)
	s.w.Inventory[1] = protocol.ItemInstance{}
	s.chest(at, item(10, 64))
	s.run(t, 3000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if s.opened != 0 {
		t.Fatalf("opened the chest %d times for a floor that needs nothing from it", s.opened)
	}
}

func TestAutoBuildPlantsFromAShulker(t *testing.T) {
	s := newFarmSim(t, "hoe", "shovel")
	s.w.Inventory[4] = protocol.ItemInstance{} // no loose carrots
	s.w.Inventory[20] = s.shulker(item(42, 64))
	s.run(t, 4000, nil)
	s.down(t, farm(), 65)
}

func newShulkerSim(t *testing.T) *buildSim {
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, nil, slab(4, 0, 4)...)
	s.w.Inventory[2], s.w.Inventory[3] = protocol.ItemInstance{}, protocol.ItemInstance{}
	s.w.Inventory[20] = s.shulker(item(11, 64))
	return s
}

func TestAutoBuildKeepsASlotFreeForTheShulker(t *testing.T) {
	s := newShulkerSim(t)
	s.junk(1)
	s.run(t, 4000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if s.atBreak < 1 || carriedBoxes(s.w) != 1 {
		t.Fatalf("%d free slots when the box broke, %d boxes back", s.atBreak, carriedBoxes(s.w))
	}

	s = newShulkerSim(t)
	s.junk(0)
	s.run(t, 1500, nil)
	if want := "Your inventory is full. Make room for oak planks from your shulker box."; s.m.BuilderStatus().Activity != want || len(s.boxesAt) != 0 {
		t.Fatalf("%q, box put down %d times", s.m.BuilderStatus().Activity, len(s.boxesAt))
	}
}

func TestAutoBuildStoppedWithTheShulkerOnTheGround(t *testing.T) {
	s := newShulkerSim(t)
	s.run(t, 4000, func() bool { return s.open != nil })
	s.stop(t)
	at := s.boxesAt[0]
	if st := s.m.BuilderStatus(); !strings.Contains(strings.Join(st.Events, "|"), "Your shulker box is still at ") || !isShulkerBox(s.at(at)) {
		t.Fatalf("events %v, %s at the spot", st.Events, s.at(at))
	}
	if err := s.m.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 4000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if carriedBoxes(s.w) != 1 || s.at(at) != "air" || len(s.boxesAt) != 1 {
		t.Fatalf("%d boxes carried, %s at the spot, put down %d times", carriedBoxes(s.w), s.at(at), len(s.boxesAt))
	}
}

func TestAutoBuildGoesOnWhenThePlayerTookTheShulker(t *testing.T) {
	s := newShulkerSim(t)
	s.run(t, 4000, func() bool { return s.open != nil })
	s.stop(t)
	s.grid.set(s.boxesAt[0].X, s.boxesAt[0].Y, s.boxesAt[0].Z, "minecraft:air", nil)
	s.w.Inventory[2] = item(11, 64)
	if err := s.m.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 3000, nil)
	s.down(t, slab(4, 0, 4), 65)
}

func TestAutoBuildSaysWhenTheShulkerIsRefusedOrLost(t *testing.T) {
	s := newShulkerSim(t)
	s.refuse = func(mcstructure.Pos) bool { return true }
	refused := func() bool {
		return strings.Contains(strings.Join(s.b.events, "|"), "The server refused the shulker box")
	}
	if s.run(t, 1000, refused); !refused() || s.b.job.Box != nil || carriedBoxes(s.w) != 1 {
		t.Fatalf("box on record %v, events %v", s.b.job.Box, s.b.events)
	}

	s = newShulkerSim(t)
	s.keepBox = true
	s.run(t, 4000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if !strings.Contains(strings.Join(s.b.events, "|"), "Your shulker box did not come back to your inventory. It stood at ") {
		t.Fatalf("events %v", s.b.events)
	}
}

func TestAutoBuildPutsNoShulkerDownWithoutNeed(t *testing.T) {
	for name, edit := range map[string]func(*buildSim){
		"enough loose blocks":   func(s *buildSim) { s.w.Inventory[2] = item(11, 64) },
		"nothing useful inside": func(s *buildSim) { s.w.Inventory[20] = s.shulker(item(17, 64)) },
		"an empty box":          func(s *buildSim) { s.w.Inventory[20] = s.shulker() },
		"build-assist mode":     func(s *buildSim) { s.b.job.Config.Mode = "semi" },
		"no flat ground": func(s *buildSim) {
			for x := int32(-3); x <= 3; x++ {
				for z := int32(-3); z <= 3; z++ {
					if x != 0 || z != 0 {
						s.grid.set(x, 63, z, "minecraft:oak_slab", nil)
					}
				}
			}
		},
		"lava beside it": func(s *buildSim) {
			for x := int32(-3); x <= 3; x++ {
				for z := int32(-3); z <= 3; z++ {
					if (x+z)%2 != 0 {
						s.grid.set(x, 63, z, "minecraft:magma", nil)
					}
				}
			}
		},
	} {
		s := newShulkerSim(t)
		edit(s)
		s.run(t, 600, nil)
		if len(s.boxesAt) != 0 {
			t.Errorf("%s: put a box down at %v", name, s.boxesAt)
		}
	}
}

func TestBuilderStorageNearFindsContainers(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, nil, slab(4, 0, 4)...)
	if got := s.m.BuilderStorageNear(); got == nil || len(got) != 0 {
		t.Fatalf("without a scanner: %v, want an empty list", got)
	}
	world := map[mcstructure.Pos]uint32{}
	put := func(name string, states map[string]any, at mcstructure.Pos) {
		world[at] = mcstructure.HashBlockState(name, states)
	}
	s.w.ScanBlocksNear = func(dim int32, x, y, z, radius float32, match func(uint32) bool) (out []BlockHit) {
		if dim != s.w.Self.Dimension || radius != builderStorageRadius {
			t.Fatalf("scanned dimension %d within %v", dim, radius)
		}
		for at, id := range world {
			if match(id) {
				out = append(out, BlockHit{X: at.X, Y: at.Y, Z: at.Z})
			}
		}
		return out
	}
	near, barrel, box := mcstructure.Pos{X: 1, Y: 64, Z: 0}, mcstructure.Pos{X: -4, Y: 64, Z: 0}, mcstructure.Pos{X: 0, Y: 64, Z: 9}
	put("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"}, near)
	put("minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": uint8(0)}, barrel)
	put("minecraft:blue_shulker_box", nil, box)
	put("minecraft:stone", nil, mcstructure.Pos{X: 0, Y: 63, Z: 0})
	put("minecraft:ender_chest", map[string]any{"minecraft:cardinal_direction": "north"}, mcstructure.Pos{X: 2, Y: 64, Z: 0})
	if got := s.m.BuilderStorageNear(); !slices.Equal(got, []mcstructure.Pos{near, barrel, box}) {
		t.Fatalf("found %v", got)
	}
	for x := range int32(100) {
		put("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"}, mcstructure.Pos{X: x, Y: 70, Z: 0})
	}
	if got := s.m.BuilderStorageNear(); len(got) != builderMaxStorage || got[0] != near {
		t.Fatalf("%d containers, first %v", len(got), got[0])
	}
}

func TestAutoBuildStopsAskingAContainerThatRefuses(t *testing.T) {
	s := newShulkerSim(t)
	s.noTakes = true
	said := func() bool {
		return strings.Contains(strings.Join(s.b.events, "|"), "The server refuses to move blocks out of your shulker box.")
	}
	if s.run(t, 1000, func() bool { return said() && s.b.job.Box == nil }); !said() || carriedBoxes(s.w) != 1 || len(s.boxesAt) != 1 || s.refused != builderMaxRefusals {
		t.Fatalf("%d refusals, %d boxes back, put down %d times, events %v", s.refused, carriedBoxes(s.w), len(s.boxesAt), s.b.events)
	}
	s.noTakes = false
	s.run(t, 3000, nil)
	s.down(t, slab(4, 0, 4), 65)

	at := mcstructure.Pos{X: -2, Y: 64, Z: 2}
	s = newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, fromStorage(at), slab(4, 0, 4)...)
	s.w.Inventory[2], s.w.Inventory[3], s.noTakes = protocol.ItemInstance{}, protocol.ItemInstance{}, true
	s.chest(at, item(11, 64))
	s.run(t, 95, nil)
	if want := "The server refuses to move blocks out of the container at -2 64 2."; s.m.BuilderStatus().Activity != want || s.refused != builderMaxRefusals || s.open != nil {
		t.Fatalf("%q after %d refusals, window open %v", s.b.activity, s.refused, s.open)
	}
}

// A box can come to lie on the edge of a chest two cells from the player. From the cells next to them it stays out
// of reach by a hair, and it was left there until it vanished with all that was in it.
func TestAutoBuildPicksUpABoxFromTheEdgeOfAChest(t *testing.T) {
	for _, d := range mcstructure.Sides {
		s, at := boxedChest(t, slab(4, 0, 4), []protocol.ItemInstance{item(11, 64)})
		s.landing = func() mgl32.Vec3 {
			chest := mcstructure.Pos(posFromVec3(s.client.Sub(mgl32.Vec3{0, EyeHeight, 0})))
			chest.X, chest.Z = chest.X+2*d.X, chest.Z+2*d.Z
			s.grid.set(chest.X, chest.Y, chest.Z, "minecraft:chest", nil)
			return builderCenter(chest).Add(mgl32.Vec3{-0.53 * float32(d.X), 0.45, -0.53 * float32(d.Z)})
		}
		s.run(t, 4000, nil)
		s.down(t, slab(4, 0, 4), 65)
		if boxes, _ := s.boxesIn(at); boxes != 1 || len(s.drops) != 0 || carriedBoxes(s.w) != 0 {
			t.Errorf("chest at %v: %d boxes in the chest, %d on the ground, events %v", d, boxes, len(s.drops), s.b.events)
		}
	}
}

// Where AutoBuild cannot get to a box, the player is told where it lies, and the build goes on once they have it.
func TestAutoBuildAsksForABoxItCannotReach(t *testing.T) {
	s, at := boxedChest(t, slab(4, 0, 4), []protocol.ItemInstance{item(11, 64)})
	for y := int32(64); y < 68; y++ {
		s.grid.set(-4, y, 2, "minecraft:stone", nil)
	}
	s.landing = func() mgl32.Vec3 { return mgl32.Vec3{-3.5, 68, 2.5} }
	s.run(t, 1500, nil)
	if got := s.m.BuilderStatus().Activity; got != "Pick up your shulker box at -4 68 2: AutoBuild can't get to it." || s.b.job.State != "running" {
		t.Fatalf("%s: %q, events %v", s.b.job.State, got, s.b.events)
	}
	for id := range s.drops { // the player knocks it down
		s.w.Entities[id].Pos = s.client.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	s.landing = nil
	s.run(t, 4000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if boxes, _ := s.boxesIn(at); boxes != 1 {
		t.Fatalf("%d boxes in the chest, events %v", boxes, s.b.events)
	}
}

// boxedChest is a build whose planks are in shulker boxes inside a chest.
func boxedChest(t *testing.T, blocks []mcstructure.Block, stacks ...[]protocol.ItemInstance) (*buildSim, mcstructure.Pos) {
	at := mcstructure.Pos{X: -2, Y: 64, Z: 2}
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, fromStorage(at), blocks...)
	s.w.Inventory[2], s.w.Inventory[3] = protocol.ItemInstance{}, protocol.ItemInstance{}
	var boxes []protocol.ItemInstance
	for _, held := range stacks {
		boxes = append(boxes, s.shulker(held...))
	}
	s.chest(at, boxes...)
	return s, at
}

func (s *buildSim) boxesIn(at mcstructure.Pos) (boxes int, items map[string]int) {
	items = map[string]int{}
	for _, it := range s.contents[at] {
		if isShulkerBox(s.w.ItemName(it)) {
			boxes++
		}
		for name, n := range boxItems(s.w, it) {
			items[strings.TrimPrefix(name, "minecraft:")] += n
		}
	}
	return boxes, items
}

func TestAutoBuildUsesShulkersInsideAChest(t *testing.T) {
	two := layers("oak_planks", "brick_block")
	for _, tc := range []struct {
		name   string
		blocks []mcstructure.Block
		boxes  [][]protocol.ItemInstance
		loose  []protocol.ItemInstance
		barrel bool
		left   map[string]int
		opened int // chest and box windows
	}{
		{"one box", slab(4, 0, 4), [][]protocol.ItemInstance{{item(11, 64), item(12, 5)}}, nil, false, map[string]int{"oak_planks": 48, "brick_block": 5}, 3},
		{"two boxes", two, [][]protocol.ItemInstance{{item(11, 64), item(11, 64)}, {item(12, 64), item(12, 64)}}, nil, false, map[string]int{"oak_planks": 8, "brick_block": 8}, 5},
		{"loose blocks first", two, [][]protocol.ItemInstance{{item(12, 64), item(12, 64)}}, []protocol.ItemInstance{item(11, 64), item(11, 64)}, false, map[string]int{"brick_block": 8}, 3},
		{"a barrel", slab(4, 0, 4), [][]protocol.ItemInstance{{item(11, 64)}}, nil, true, map[string]int{"oak_planks": 48}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, at := boxedChest(t, tc.blocks, tc.boxes...)
			for i, stack := range tc.loose {
				stack.StackNetworkID = 8000 + int32(i)
				s.contents[at][20+i] = stack
			}
			if tc.barrel {
				s.grid.set(at.X, at.Y, at.Z, "minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": uint8(0)})
			}
			s.run(t, 12000, nil)
			top := float32(65)
			if len(tc.blocks) > 16 {
				top = 66
			}
			s.down(t, tc.blocks, top)
			boxes, left := s.boxesIn(at)
			for name, n := range tc.left {
				if left[name] != n {
					t.Errorf("%d %s left in the chest's boxes, want %d", left[name], name, n)
				}
			}
			if boxes != len(tc.boxes) || carriedBoxes(s.w) != 0 || s.b.job.Box != nil || s.b.lent != nil || s.refused != 0 {
				t.Fatalf("%d boxes in the chest, %d carried, %d requests refused, events %v", boxes, carriedBoxes(s.w), s.refused, s.b.events)
			}
			if s.opened != tc.opened {
				t.Errorf("opened %d windows, want %d", s.opened, tc.opened)
			}
		})
	}
}

func TestAutoBuildPutsAnUnusableChestShulkerBack(t *testing.T) {
	for _, tc := range []struct {
		name, event string
		edit        func(*buildSim)
	}{
		{"no flat ground", "There is no flat, free ground to put down a shulker box out of the container at -2 64 2.", func(s *buildSim) {
			for x := int32(-3); x <= 3; x++ {
				for z := int32(-3); z <= 3; z++ {
					if x != 0 || z != 0 {
						s.grid.set(x, 63, z, "minecraft:oak_slab", nil)
					}
				}
			}
		}},
		{"placement refused", "The server refused the shulker box at ", func(s *buildSim) {
			s.refuse = func(mcstructure.Pos) bool { return true }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, at := boxedChest(t, slab(4, 0, 4), []protocol.ItemInstance{item(11, 64)})
			tc.edit(s)
			said := func() bool { return strings.Contains(strings.Join(s.b.events, "|"), tc.event) }
			s.run(t, 3000, func() bool { return said() && s.b.lent == nil })
			if boxes, _ := s.boxesIn(at); !said() || boxes != 1 || carriedBoxes(s.w) != 0 {
				t.Fatalf("%d boxes in the chest, %d carried, events %v", boxes, carriedBoxes(s.w), s.b.events)
			}
		})
	}
}

func TestAutoBuildLeavesChestShulkersItCannotUse(t *testing.T) {
	says := map[string]string{
		"nothing useful inside":  "Out of blocks. Get oak planks to go on.",
		"no slot for the blocks": "Your inventory is full. Make room for oak planks from the container at -2 64 2.",
		"enough loose blocks":    "Verified",
	}
	for name, edit := range map[string]func(*buildSim, mcstructure.Pos){
		"nothing useful inside":  func(s *buildSim, at mcstructure.Pos) { s.fill(at, []protocol.ItemInstance{s.shulker(item(17, 64))}) },
		"no slot for the blocks": func(s *buildSim, _ mcstructure.Pos) { s.junk(1) },
		"enough loose blocks":    func(s *buildSim, _ mcstructure.Pos) { s.w.Inventory[2] = item(11, 64) },
	} {
		s, at := boxedChest(t, slab(4, 0, 4), []protocol.ItemInstance{item(11, 64)})
		edit(s, at)
		s.run(t, 1500, nil)
		if boxes, _ := s.boxesIn(at); boxes != 1 || len(s.boxesAt) != 0 || carriedBoxes(s.w) != 0 {
			t.Errorf("%s: %d boxes in the chest, put down %d times", name, boxes, len(s.boxesAt))
		}
		if got := s.m.BuilderStatus().Activity; got != says[name] {
			t.Errorf("%s: %q, want %q", name, got, says[name])
		}
	}
}

// Stopping with the chest's box on the ground does not lose track of where it belongs.
func TestAutoBuildReturnsAChestShulkerAfterARestart(t *testing.T) {
	s, at := boxedChest(t, slab(4, 0, 4), []protocol.ItemInstance{item(11, 64)})
	s.run(t, 4000, func() bool { return s.open != nil && isShulkerBox(s.at(*s.open)) })
	s.stop(t)
	if s.b.job.Box == nil || s.b.job.Box.From == nil || *s.b.job.Box.From != at {
		t.Fatalf("box on record: %+v", s.b.job.Box)
	}
	if err := s.m.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 4000, nil)
	s.down(t, slab(4, 0, 4), 65)
	if boxes, _ := s.boxesIn(at); boxes != 1 || carriedBoxes(s.w) != 0 {
		t.Fatalf("%d boxes in the chest, %d carried, events %v", boxes, carriedBoxes(s.w), s.b.events)
	}
}
