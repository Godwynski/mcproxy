package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"
)

// inWindow counts a window's items by name, as this player's own client sees them.
func (b *bench) inWindow(w byte) map[string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := map[string]int{}
	for _, it := range b.windows[w] {
		if it.Stack.Count > 0 {
			n[strings.TrimPrefix(b.itemNames[it.Stack.NetworkID], "minecraft:")] += int(it.Stack.Count)
			inside, _ := it.Stack.NBTData["Items"].([]any) // a packed shulker box
			for _, raw := range inside {
				if item, ok := raw.(map[string]any); ok {
					name, _ := item["Name"].(string)
					count, _ := item["Count"].(byte)
					n[strings.TrimPrefix(name, "minecraft:")] += int(count)
				}
			}
		}
	}
	return n
}

// lookInside walks up to each container and opens it as a player would; -1 is one that did not open.
func (b *bench) lookInside(at []protocol.BlockPos) (each []map[string]int, all map[string]int) {
	all = b.inWindow(protocol.WindowIDInventory)
	for _, p := range at {
		b.console(fmt.Sprintf("tp %q %d.5 150 0.5", b.name, p[0]))
		b.queryPos(fmt.Sprintf("%q", b.name)) // answers once the teleport has run
		b.settle(mgl32.Vec3{float32(p[0]) + 0.5, 151.62, 0.5})
		b.follow(8)
		w := b.clickChest(p)
		if w < 0 {
			fmt.Println("  did not open:", p, "claimed", fmtv(b.eye), "server", fmtv(b.queryPos(fmt.Sprintf("%q", b.name))), "held", b.slot(0).Stack.NetworkID, b.slot(0).StackNetworkID)
			each = append(each, nil)
			continue
		}
		b.idle(6)
		in := b.inWindow(byte(w))
		each = append(each, in)
		for name, n := range in {
			all[name] += n
		}
		b.closeWindow(w)
	}
	return each, all
}

func (b *bench) organizerWait(why string, limit time.Duration, until func(hack.OrganizerStatus) bool) hack.OrganizerStatus {
	start, said := time.Now(), ""
	for {
		b.follow(10)
		st, err := b.proxy.OrganizerStatus()
		if err != nil {
			fmt.Println("  ", why, err)
			return st
		}
		if line := fmt.Sprint(st.State, " ", st.Activity); line != said {
			said = line
			fmt.Printf("    %5.1fs %s\n", time.Since(start).Seconds(), line)
		}
		if until(st) || time.Since(start) > limit {
			fmt.Printf("  %s: %s after %.0fs, moved %d, notes %q\n", why, st.State, time.Since(start).Seconds(), st.Moved, st.Notes)
			return st
		}
	}
}

// follow idles n ticks and accepts where the server puts us, as the game does while the proxy walks.
func (b *bench) follow(n int) {
	for range n {
		b.mu.Lock()
		if b.corr != nil {
			b.eye, b.corr = b.corr.Position, nil
		}
		if b.teleport != nil {
			b.eye, b.teleport = *b.teleport, nil
		}
		b.mu.Unlock()
		b.idle(1)
	}
}

// doubleChest places two chests side by side as a player, the only way the server joins them, and
// returns one of them: either half opens both.
func (b *bench) doubleChest(x int32) []protocol.BlockPos {
	b.console(fmt.Sprintf("tp %q %d.5 150 0.5", b.name, x), fmt.Sprintf("replaceitem entity %q slot.hotbar 8 chest 2", b.name),
		fmt.Sprintf("setblock %d 149 3 stone", x), fmt.Sprintf("setblock %d 149 4 stone", x)) // one by one, so that their IDs reach us
	b.queryPos(fmt.Sprintf("%q", b.name)) // answers once the lines above have run
	b.settle(mgl32.Vec3{float32(x) + 0.5, 151.62, 0.5})
	b.follow(8)
	for i := range int32(2) {
		held := b.slot(8)
		_ = b.conn.WritePacket(&packet.MobEquipment{EntityRuntimeID: b.rid, NewItem: held, InventorySlot: 8, HotBarSlot: 8})
		on := protocol.BlockPos{x, 149, 3 + i} // we face east, so they join from north to south
		b.mu.Lock()
		rid := b.blocks[on]
		b.mu.Unlock()
		in := b.input()
		in.InputData.Set(packet.InputFlagPerformItemInteraction)
		in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
			TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: on, BlockFace: 1, HotBarSlot: 8, Hand: protocol.HandSlotMainHand,
			HeldItem: held, Position: b.eye, ClickedPosition: mgl32.Vec3{0.5, 1, 0.5}, BlockRuntimeID: rid, ClientPrediction: protocol.ClientPredictionSuccess})
		b.send(in)
		b.follow(10)
	}
	_ = b.conn.WritePacket(&packet.MobEquipment{EntityRuntimeID: b.rid, NewItem: b.slot(0)})
	b.follow(5)
	return []protocol.BlockPos{{x, 150, 3}}
}

func (b *bench) organizer() {
	if b.proxy == nil {
		fmt.Println("  needs -proxy; skipped")
		return
	}
	do := func(c hack.OrganizerCommand) {
		if err := b.proxy.OrganizerControl(c); err != nil {
			fmt.Printf("  %s: %v\n", c.Action, err)
		}
	}
	quiet := func(st hack.OrganizerStatus) bool {
		return slices.Contains([]string{"idle", "paused", "planned", "done"}, st.State)
	}
	at := []protocol.BlockPos{{4, 150, 3}, {8, 150, 3}, {12, 150, 3}, {16, 150, 3}, {20, 150, 3}, {24, 150, 3}}
	goods := []string{"cobblestone", "oak_log", "iron_ingot", "bread", "redstone", "white_wool", "diamond", "stick", "wheat_seeds", "bone", "oak_planks", "stone"}
	setup := []string{}
	for i, p := range at {
		block := []string{"chest", "barrel", "undyed_shulker_box"}[i%3]
		if i == 5 {
			block = "chest"
		}
		setup = append(setup, fmt.Sprintf("setblock %d %d %d %s", p[0], p[1], p[2], block))
	}
	setup = append(setup, "replaceitem block 16 150 3 slot.container 20 undyed_shulker_box 1") // an empty box to pack into
	for i, p := range at {
		for s := range 9 {
			setup = append(setup, fmt.Sprintf("replaceitem block %d %d %d slot.container %d %s %d", p[0], p[1], p[2], s*2+i%2, goods[(i*5+s*7)%len(goods)], 5+s*3))
		}
	}
	for s := range 12 {
		setup = append(setup, fmt.Sprintf("replaceitem entity %q slot.inventory %d %s %d", b.name, s*2, goods[s], 7+s))
	}
	setup = append(setup, fmt.Sprintf("replaceitem entity %q slot.hotbar 0 iron_pickaxe", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 3 bread 9", b.name))
	for s := range 16 { // enough of one thing to be worth a box
		setup = append(setup, fmt.Sprintf("replaceitem block 20 150 3 slot.container %d cobblestone 64", s+9))
	}
	b.arena(setup...)
	b.idle(len(setup) + 40)
	at = append(at, b.doubleChest(27)...)
	_, before := b.lookInside(at)
	fmt.Println("  before:", before)

	fmt.Println("  -- sort the inventory")
	do(hack.OrganizerCommand{Action: "sort_inventory"})
	b.organizerWait("sorted", 20*time.Second, quiet)
	fmt.Println("  -- unload into what is around")
	do(hack.OrganizerCommand{Action: "set_kit", Kit: map[string]int{"minecraft:bread": 9}})
	do(hack.OrganizerCommand{Action: "unload"})
	b.organizerWait("unloaded", 90*time.Second, quiet)
	fmt.Println("    carried:", b.inWindow(protocol.WindowIDInventory))

	fmt.Println("  -- the whole storage")
	for _, id := range []string{"pack", "unpack"} {
		if err := b.proxy.HackSet("organizer", id, "true"); err != nil {
			fmt.Println("  ", err)
		}
	}
	do(hack.OrganizerCommand{Action: "set_area", Area: &hack.OrganizerArea{Min: [3]int32{0, 149, -4}, Max: [3]int32{32, 153, 5}}})
	do(hack.OrganizerCommand{Action: "scan"})
	st := b.organizerWait("scanned", 120*time.Second, quiet)
	for _, c := range st.Containers {
		fmt.Printf("    %s %v pair %v: %d of %d slots, looked %v %s\n", c.Kind, c.Pos, c.Pair, c.Used, c.Slots, c.Looked, c.Problem)
	}
	do(hack.OrganizerCommand{Action: "plan"})
	if st, err := b.proxy.OrganizerStatus(); err == nil && st.Plan != nil {
		fmt.Printf("  plan: %+v\n", *st.Plan)
	}
	do(hack.OrganizerCommand{Action: "start"})
	b.organizerWait("organized", 240*time.Second, quiet)
	each, after := b.lookInside(at)
	for i, in := range each {
		fmt.Printf("    %v %v\n", at[i], in)
	}
	fmt.Println("  after: ", after)
	fmt.Println("  RESULT nothing lost or gained:", maps.Equal(before, after), "| corrections", b.corrections)
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if before[name] != after[name] {
			fmt.Printf("    %s: %d became %d\n", name, before[name], after[name])
		}
	}
	for _, f := range b.proxy.Feed(0) {
		fmt.Println("   ", f.Text)
	}
}

// builder builds shapes, takes one back and replaces a block, and asks the server what stands there.
func (b *bench) builder() {
	if b.proxy == nil {
		fmt.Println("  needs -proxy; skipped")
		return
	}
	do := func(c hack.BuildToolCommand) {
		err := b.proxy.BuildToolControl(c)
		if st, serr := b.proxy.BuildToolStatus(); err == nil && serr == nil && st.Confirm == c.Action {
			fmt.Println("    asks first:", st.Message)
			c.Confirm = true
			err = b.proxy.BuildToolControl(c)
		}
		if err != nil {
			fmt.Printf("  %s: %v\n", c.Action, err)
		}
	}
	wait := func(why string) {
		start := time.Now()
		for time.Since(start) < 60*time.Second {
			b.follow(5)
			st, err := b.proxy.BuildToolStatus()
			if err != nil {
				fmt.Println("  ", err)
				return
			}
			if st.Job == nil && time.Since(start) > time.Second || st.Job != nil && st.Job.State != "running" {
				fmt.Printf("  %s after %.1fs: %s\n", why, time.Since(start).Seconds(), st.Message)
				return
			}
		}
		st, _ := b.proxy.BuildToolStatus()
		fmt.Printf("  %s: NOT finished after 60 s: %+v %s\n", why, st.Job, st.Message)
	}
	count := func(x0, y0, z0, x1, y1, z1 int32, block string) int {
		n := 0
		for x := x0; x <= x1; x++ {
			for y := y0; y <= y1; y++ {
				for z := z0; z <= z1; z++ {
					if b.isBlock(protocol.BlockPos{x, y, z}, block) {
						n++
					}
				}
			}
		}
		return n
	}
	at := func(x, y, z int32) *mcstructure.Pos { return &mcstructure.Pos{X: x, Y: y, Z: z} }
	opts := func(change func(*hack.BuildToolOptions)) {
		st, err := b.proxy.BuildToolStatus()
		if err != nil {
			return
		}
		change(&st.Options)
		do(hack.BuildToolCommand{Action: "options", Options: &st.Options})
	}
	b.arena(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 cobblestone 64", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 1 oak_planks 64", b.name),
		fmt.Sprintf("replaceitem entity %q slot.hotbar 2 iron_pickaxe", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 3 iron_axe", b.name))
	b.idle(40)
	_ = b.conn.WritePacket(&packet.MobEquipment{EntityRuntimeID: b.rid, NewItem: b.slot(0)})
	b.idle(10)
	do(hack.BuildToolCommand{Action: "tool", Tool: "wall"})
	opts(func(o *hack.BuildToolOptions) { o.Inside = true })
	do(hack.BuildToolCommand{Action: "point", Point: 1, From: "at", Pos: at(4, 150, -2)})
	do(hack.BuildToolCommand{Action: "point", Point: 2, From: "at", Pos: at(4, 152, 2)})
	if st, err := b.proxy.BuildToolStatus(); err == nil {
		fmt.Printf("  plan: %+v\n", st.Plan)
	}
	do(hack.BuildToolCommand{Action: "build"})
	wait("wall")
	fmt.Printf("  RESULT wall: %d of 15 cobblestone on the server\n", count(4, 150, -2, 4, 152, 2, "cobblestone"))
	do(hack.BuildToolCommand{Action: "undo"})
	wait("undo")
	fmt.Printf("  RESULT undo: %d of 15 cells are air again\n", count(4, 150, -2, 4, 152, 2, "air"))
	do(hack.BuildToolCommand{Action: "redo"})
	wait("redo")
	fmt.Printf("  RESULT redo: %d of 15 cobblestone\n", count(4, 150, -2, 4, 152, 2, "cobblestone"))
	do(hack.BuildToolCommand{Action: "tool", Tool: "replace"})
	opts(func(o *hack.BuildToolOptions) { o.From, o.To = "minecraft:cobblestone", "minecraft:oak_planks" })
	do(hack.BuildToolCommand{Action: "point", Point: 1, From: "at", Pos: at(4, 150, -2)})
	do(hack.BuildToolCommand{Action: "point", Point: 2, From: "at", Pos: at(4, 152, 2)})
	do(hack.BuildToolCommand{Action: "build"})
	wait("replace")
	fmt.Printf("  RESULT replace: %d of 15 oak_planks\n", count(4, 150, -2, 4, 152, 2, "oak_planks"))
	for _, f := range b.proxy.Feed(0) {
		fmt.Println("   ", f.Text)
	}
}
