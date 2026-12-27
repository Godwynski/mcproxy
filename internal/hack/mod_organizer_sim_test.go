package hack

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// orgSim is a server with real containers and a client that only knows what reaches it. The server keeps
// its own books: the proxy's World learns about them through packets, late when lag is set.
type orgSim struct {
	t      *testing.T
	w      *World
	grid   *builderWorldGrid
	m      *Manager
	o      *Organizer
	ctx    *fakeCtx
	client mgl32.Vec3
	tick   uint64

	inv     []protocol.ItemInstance
	chests  map[mcstructure.Pos]*[]protocol.ItemInstance // both halves of a double chest share one
	lead    map[mcstructure.Pos]mcstructure.Pos
	blocked map[mcstructure.Pos]bool // clicks do nothing
	drops   map[uint64]protocol.ItemInstance
	open    *mcstructure.Pos
	window  byte
	invOpen bool
	nextID  int32

	lag       uint64
	mail      []orgMail
	refuse    func(protocol.ItemStackRequest) bool
	silent    func(protocol.ItemStackRequest) bool // carried out, but never answered
	noPlace   bool
	loseBox   bool
	slowPlace uint64 // ticks until the client hears that a box stands
	late      func()
	lateAt    uint64
	opens     []mcstructure.Pos
	requests  int
	refusals  int
	boxesDown int
	thrown    map[string]int

	shown     []protocol.ItemInstance // the inventory on the client's screen
	shownBox  []protocol.ItemInstance
	shownOpen byte            // the window the client has open, 0 for none
	owned     map[uint32]bool // windows the player opened
}

type orgMail struct {
	at uint64
	pk packet.Packet
}

const (
	orgIron, orgLog, orgSword, orgBoxID = 61, 62, 63, 60
	orgStone, orgPlanks, orgBrick       = 10, 11, 12
)

func newOrgSim(t *testing.T, more ...Module) *orgSim {
	t.Helper()
	w, grid := builderTestWorld()
	maps.Copy(w.ItemNames, map[int32]string{orgIron: "minecraft:iron_ingot", orgLog: "minecraft:oak_log", orgSword: "minecraft:diamond_sword", orgBoxID: "minecraft:blue_shulker_box"})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		id, ok := w.BlockIDAt(x, y, z)
		name, _ := xray.BlockName(id)
		return name, ok
	}
	w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
		id, _ := w.BlockIDAt(x, y, z)
		return mcstructure.VanillaState(id)
	}
	w.ScanBlocksNear = func(dim int32, x, y, z, radius float32, match func(uint32) bool) (out []BlockHit) {
		for at, id := range grid.blocks {
			if dim == w.Self.Dimension && match(id) && builderCenter(at).Sub(mgl32.Vec3{x, y, z}).Len() <= radius {
				out = append(out, BlockHit{X: at.X, Y: at.Y, Z: at.Z, ID: id})
			}
		}
		return out
	}
	for x := int32(-20); x <= 20; x++ {
		for z := int32(-20); z <= 20; z++ {
			grid.set(x, 63, z, "minecraft:stone", nil)
		}
	}
	s := &orgSim{t: t, w: w, grid: grid, o: NewOrganizer(), ctx: &fakeCtx{}, client: w.Self.Pos, inv: make([]protocol.ItemInstance, 36),
		chests: map[mcstructure.Pos]*[]protocol.ItemInstance{}, lead: map[mcstructure.Pos]mcstructure.Pos{}, blocked: map[mcstructure.Pos]bool{},
		drops: map[uint64]protocol.ItemInstance{}, thrown: map[string]int{}, owned: map[uint32]bool{}, window: 4}
	w.Self.Health, w.Self.OnGround = 20, true
	s.m = NewManager(s.ctx, w, filepath.Join(t.TempDir(), "hacks.json"), append([]Module{s.o}, more...))
	s.o.SetTarget("test")
	s.syncInventory()
	return s
}

func (s *orgSim) stack(it protocol.ItemInstance) protocol.ItemInstance {
	if it.Stack.Count == 0 {
		return protocol.ItemInstance{}
	}
	s.nextID++
	it.StackNetworkID = 9000 + s.nextID
	return it
}

// give sets inventory slots, before the test starts or as a pickup.
func (s *orgSim) give(stacks map[int]protocol.ItemInstance) {
	for i, it := range stacks {
		s.inv[i] = s.stack(it)
	}
	s.syncInventory()
}

func (s *orgSim) syncInventory() {
	s.send(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.inv)})
}

// put sets a container down. Kind is a block name without its prefix.
func (s *orgSim) put(p mcstructure.Pos, kind string, stacks ...protocol.ItemInstance) {
	states := map[string]any{"minecraft:cardinal_direction": "north"}
	if kind == "barrel" {
		states = map[string]any{"facing_direction": int32(1), "open_bit": uint8(0)}
	} else if isShulkerBox(kind) {
		states = nil
	}
	s.grid.set(p.X, p.Y, p.Z, "minecraft:"+kind, states)
	all := make([]protocol.ItemInstance, 27)
	for i, it := range stacks {
		all[i] = s.stack(it)
	}
	s.chests[p] = &all
}

// double sets down a double chest; the half with the greater X stands for both.
func (s *orgSim) double(p mcstructure.Pos, stacks ...protocol.ItemInstance) {
	q := mcstructure.Pos{X: p.X + 1, Y: p.Y, Z: p.Z}
	s.put(p, "chest")
	s.put(q, "chest")
	all := make([]protocol.ItemInstance, 54)
	for i, it := range stacks {
		all[i] = s.stack(it)
	}
	s.chests[p], s.chests[q] = &all, &all
	s.lead[p], s.lead[q] = q, q
}

// boxItem is a shulker box with stacks in it, as the server describes it.
func (s *orgSim) boxItem(stacks ...protocol.ItemInstance) protocol.ItemInstance {
	items := []any{}
	for i, it := range stacks {
		if it.Stack.Count > 0 {
			items = append(items, map[string]any{"Name": s.w.ItemName(it), "Count": uint8(it.Stack.Count), "Damage": int16(0), "Slot": uint8(i), "WasPickedUp": uint8(0), "tag": map[string]any(it.Stack.NBTData)})
		}
	}
	box := item(orgBoxID, 1)
	box.Stack.NBTData = map[string]any{"Items": items}
	return box
}

func (s *orgSim) inBox(box protocol.ItemInstance) []protocol.ItemInstance {
	all := make([]protocol.ItemInstance, 27)
	items, _ := box.Stack.NBTData["Items"].([]any)
	for _, it := range items {
		tag := it.(map[string]any)
		for id, name := range s.w.ItemNames {
			if name == tag["Name"] {
				inside := item(id, uint16(tag["Count"].(uint8)))
				inside.Stack.NBTData, _ = tag["tag"].(map[string]any)
				all[tag["Slot"].(uint8)] = s.stack(inside)
				break
			}
		}
	}
	return all
}

// count adds up stacks by item name, with what is inside shulker boxes.
func (s *orgSim) count(into map[string]int, stacks []protocol.ItemInstance) {
	for _, it := range stacks {
		if it.Stack.Count > 0 {
			into[s.w.ItemName(it)] += int(it.Stack.Count)
			for name, n := range boxItems(s.w, it) {
				into[name] += n
			}
		}
	}
}

// total counts every item of the server's world.
func (s *orgSim) total() map[string]int {
	out := maps.Clone(s.thrown)
	s.count(out, s.inv)
	seen := map[*[]protocol.ItemInstance]bool{}
	for p, c := range s.chests {
		if !seen[c] {
			seen[c] = true
			s.count(out, *c)
			if isShulkerBox(s.at(p)) && s.at(p) == "minecraft:blue_shulker_box" {
				out["minecraft:blue_shulker_box"]++
			}
		}
	}
	for _, it := range s.drops {
		s.count(out, []protocol.ItemInstance{it})
	}
	if s.late != nil { // on its way to the ground
		out["minecraft:blue_shulker_box"]++
	}
	return out
}

func (s *orgSim) at(p mcstructure.Pos) string {
	name, _ := s.w.Block(p.X, p.Y, p.Z)
	return name
}

func (s *orgSim) in(p mcstructure.Pos) map[string]int {
	out := map[string]int{}
	s.count(out, *s.chests[p])
	return out
}

func (s *orgSim) carried() map[string]int {
	out := map[string]int{}
	s.count(out, s.inv)
	return out
}

// send queues a packet of the server.
func (s *orgSim) send(pk packet.Packet) { s.mail = append(s.mail, orgMail{s.tick + s.lag, pk}) }

func (s *orgSim) deliver() {
	for len(s.mail) > 0 && s.mail[0].at <= s.tick {
		pk := s.mail[0].pk
		s.mail = s.mail[1:]
		if out, drop := s.m.HandleServer(pk); !drop {
			s.show(out)
		}
		s.flushClient()
	}
}

func (s *orgSim) flushClient() {
	for _, pk := range s.ctx.toClient {
		if mv, ok := pk.(*packet.MovePlayer); ok {
			s.client = mv.Position
		}
		s.show(pk)
	}
	s.ctx.toClient = nil
}

// show is the client's screen. A window the player did not open must never get there.
func (s *orgSim) show(pk packet.Packet) {
	check := func(window uint32) {
		if window != protocol.WindowIDInventory && !s.owned[window] {
			s.t.Fatalf("the client got %T for window %d, which the player did not open", pk, window)
		}
	}
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		check(uint32(p.WindowID))
		s.shownOpen = p.WindowID
	case *packet.ContainerClose:
		check(uint32(p.WindowID))
		s.shownOpen = 0
	case *packet.InventoryContent:
		check(p.WindowID)
		if p.WindowID == protocol.WindowIDInventory {
			s.shown = slices.Clone(p.Content)
		} else {
			s.shownBox = slices.Clone(p.Content)
		}
	case *packet.InventorySlot:
		check(p.WindowID)
		if p.WindowID == protocol.WindowIDInventory {
			s.shown[p.Slot] = p.NewItem
		} else {
			s.shownBox[p.Slot] = p.NewItem
		}
	case *packet.ItemStackResponse:
		s.t.Fatal("the client got the answer to a request it did not send")
	}
}

// click is a use of the held item on a block, as the server sees it.
func (s *orgSim) click(use protocol.UseItemTransactionData) {
	if use.ActionType != protocol.UseItemActionClickBlock {
		return
	}
	p := mcstructure.Pos{X: use.BlockPosition[0], Y: use.BlockPosition[1], Z: use.BlockPosition[2]}
	if (mgl32.Vec3{float32(p.X), float32(p.Y), float32(p.Z)}).Sub(use.Position).Len() > 7.2 {
		s.t.Fatalf("clicked %v from %v: too far for the server", p, use.Position)
	}
	if s.chests[p] != nil {
		s.openAt(p)
		return
	}
	held := &s.inv[use.HotBarSlot]
	n := builderFaceNormal[use.BlockFace]
	to := mcstructure.Pos{X: p.X + int32(n[0]), Y: p.Y + int32(n[1]), Z: p.Z + int32(n[2])}
	if isShulkerBox(s.w.ItemName(*held)) && s.at(to) == "minecraft:air" && !s.noPlace {
		all := s.inBox(*held)
		s.chests[to] = &all
		*held = protocol.ItemInstance{}
		s.boxesDown++
		s.late, s.lateAt = func() { s.grid.set(to.X, to.Y, to.Z, "minecraft:blue_shulker_box", nil) }, s.tick+s.slowPlace
		if s.slowPlace == 0 {
			s.late()
			s.late = nil
		}
	}
	id, _ := s.w.BlockIDAt(to.X, to.Y, to.Z)
	s.send(&packet.UpdateBlock{Position: protocol.BlockPos{to.X, to.Y, to.Z}, NewBlockRuntimeID: id})
	s.syncInventory()
}

func (s *orgSim) openAt(p mcstructure.Pos) {
	if s.blocked[p] {
		return
	}
	if s.open != nil || s.invOpen {
		s.t.Fatalf("opened %v while another window was open", p)
	}
	s.open, s.window = &p, s.window+1
	s.opens = append(s.opens, p)
	s.send(&packet.ContainerOpen{WindowID: s.window, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: protocol.BlockPos{p.X, p.Y, p.Z}})
	s.send(&packet.InventoryContent{WindowID: uint32(s.window), Content: slices.Clone(*s.chests[p])})
	if q, ok := s.lead[p]; ok {
		s.send(&packet.BlockEvent{Position: protocol.BlockPos{q.X, q.Y, q.Z}, EventType: packet.BlockEventChangeChestState, EventData: 1})
	}
}

// playerOpens lets the player open a chest themselves.
func (s *orgSim) playerOpens(p mcstructure.Pos) {
	s.owned[uint32(s.window+1)] = true
	s.openAt(p)
	s.run(8+2*int(s.lag), nil)
}

func (s *orgSim) playerCloses() {
	pk := &packet.ContainerClose{WindowID: s.shownOpen}
	if out, drop := s.m.HandleClient(pk); !drop {
		s.receive(out)
	}
}

func (s *orgSim) receive(pk packet.Packet) {
	switch p := pk.(type) {
	case *packet.PlayerAction:
		s.t.Fatalf("sent PlayerAction %d on its own: the server kicks for that", p.ActionType)
	case *packet.Interact:
		if p.ActionType == packet.InteractActionOpenInventory && s.open == nil {
			s.invOpen = true
			s.send(&packet.ContainerOpen{WindowID: 3, ContainerType: 0xff})
		}
	case *packet.ContainerClose:
		if p.WindowID == 3 && s.invOpen {
			s.invOpen = false
		} else if p.WindowID == s.window && s.open != nil {
			s.open = nil
		} else {
			return
		}
		s.send(&packet.ContainerClose{WindowID: p.WindowID})
	case *packet.InventoryTransaction:
		if use, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok {
			s.click(*use)
		}
	case *packet.ItemStackRequest:
		for _, req := range p.Requests {
			s.requests++
			mute := s.silent != nil && s.silent(req)
			res := s.stackRequest(req)
			if res.Status != protocol.ItemStackResponseStatusOK {
				s.refusals++
			}
			if !mute {
				s.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{res}})
			}
		}
	}
}

// stackRequest carries out a request exactly, or refuses it: wrong stack ids, wrong numbers, unlike items,
// too large stacks and boxes in boxes are all turned down.
func (s *orgSim) stackRequest(req protocol.ItemStackRequest) protocol.ItemStackResponse {
	no := protocol.ItemStackResponse{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusError}
	if s.refuse != nil && s.refuse(req) || !s.invOpen && s.open == nil || len(req.Actions) != 1 {
		return no
	}
	slot := func(info protocol.StackRequestSlotInfo) *protocol.ItemInstance {
		var it *protocol.ItemInstance
		switch id := info.Container.ContainerID; {
		case (id == protocol.ContainerHotBar || id == protocol.ContainerInventory || id == protocol.ContainerCombinedHotBarAndInventory) && info.Slot < 36:
			it = &s.inv[info.Slot]
		case s.open != nil && id == slotKind(s.at(*s.open)) && int(info.Slot) < len(*s.chests[*s.open]):
			it = &(*s.chests[*s.open])[info.Slot]
		default:
			return nil
		}
		if it.StackNetworkID != info.StackNetworkID {
			return nil
		}
		return it
	}
	boxed := func(info protocol.StackRequestSlotInfo, it *protocol.ItemInstance) bool {
		return info.Container.ContainerID == protocol.ContainerShulkerBox && isShulkerBox(s.w.ItemName(*it))
	}
	report := func(info protocol.StackRequestSlotInfo, it *protocol.ItemInstance) protocol.StackResponseContainerInfo {
		return protocol.StackResponseContainerInfo{Container: info.Container, SlotInfo: []protocol.StackResponseSlotInfo{
			{Slot: info.Slot, HotbarSlot: info.Slot, Count: byte(it.Stack.Count), StackNetworkID: it.StackNetworkID}}}
	}
	yes := protocol.ItemStackResponse{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusOK}
	switch a := req.Actions[0].(type) {
	case *protocol.PlaceStackRequestAction:
		src, dst := slot(a.Source), slot(a.Destination)
		if src == nil || dst == nil || src == dst || a.Count == 0 || int(a.Count) > int(src.Stack.Count) || boxed(a.Destination, src) {
			return no
		}
		size := max(1, mcstructure.StackSizeOr64(s.w.ItemName(*src)))
		if dst.Stack.Count > 0 && s.o.item(s.w, *dst).Key != s.o.item(s.w, *src).Key || int(dst.Stack.Count)+int(a.Count) > size {
			return no
		}
		if have := dst.Stack.Count; have == 0 {
			*dst = s.stack(*src)
			dst.Stack.Count = 0
		}
		dst.Stack.Count += uint16(a.Count)
		if src.Stack.Count -= uint16(a.Count); src.Stack.Count == 0 {
			*src = protocol.ItemInstance{}
		}
		yes.ContainerInfo = []protocol.StackResponseContainerInfo{report(a.Source, src), report(a.Destination, dst)}
	case *protocol.SwapStackRequestAction:
		src, dst := slot(a.Source), slot(a.Destination)
		if src == nil || dst == nil || src == dst || boxed(a.Destination, src) || boxed(a.Source, dst) {
			return no
		}
		*src, *dst = *dst, *src
		yes.ContainerInfo = []protocol.StackResponseContainerInfo{report(a.Source, src), report(a.Destination, dst)}
	case *protocol.DropStackRequestAction:
		src := slot(a.Source)
		if src == nil || int(a.Count) > int(src.Stack.Count) {
			return no
		}
		s.thrown[s.w.ItemName(*src)] += int(a.Count)
		if src.Stack.Count -= uint16(a.Count); src.Stack.Count == 0 {
			*src = protocol.ItemInstance{}
		}
		yes.ContainerInfo = []protocol.StackResponseContainerInfo{report(a.Source, src)}
	default:
		s.t.Fatalf("unexpected stack action %T", a)
	}
	return yes
}

func (s *orgSim) breakAt(p mcstructure.Pos) {
	if !isShulkerBox(s.at(p)) {
		s.t.Fatalf("broke %s at %v", s.at(p), p)
	}
	if s.open != nil && *s.open == p {
		s.t.Fatal("broke the box while it was open")
	}
	id := uint64(900 + s.boxesDown)
	box := s.stack(s.boxItem(*s.chests[p]...))
	delete(s.chests, p)
	air := s.grid.set(p.X, p.Y, p.Z, "minecraft:air", nil)
	s.send(&packet.UpdateBlock{Position: protocol.BlockPos{p.X, p.Y, p.Z}, NewBlockRuntimeID: air})
	s.drops[id] = box
	if !s.loseBox {
		s.w.Entities[id] = &Entity{RuntimeID: id, Type: "minecraft:item", ItemName: "minecraft:blue_shulker_box", ItemCount: 1, Pos: builderCenter(p)}
	}
}

// run plays ticks of the client, or fewer when done says so.
func (s *orgSim) run(ticks int, done func() bool, flags ...int) {
	s.t.Helper()
	for range ticks {
		if done != nil && done() {
			return
		}
		s.tick++
		if s.late != nil && s.tick >= s.lateAt {
			s.late()
			s.late = nil
		}
		s.deliver()
		s.w.Inv.Tick()
		out, _ := s.m.HandleClient(authInput(s.client, s.tick, flags...))
		s.flushClient()
		p := out.(*packet.PlayerAuthInput)
		if use, ok := p.ItemInteractionData.Value(); ok {
			s.click(use)
		}
		sent := s.ctx.toServer
		s.ctx.toServer = nil
		for _, pk := range sent {
			s.receive(pk)
		}
		actions, _ := p.BlockActions.Value()
		for _, a := range actions {
			if a.Action == protocol.PlayerActionPredictDestroyBlock {
				s.breakAt(mcstructure.Pos{X: a.BlockPos[0], Y: a.BlockPos[1], Z: a.BlockPos[2]})
			}
		}
		for id, box := range s.drops {
			if e := s.w.Entities[id]; e != nil && inPickupRange(p.Position, e.Pos) {
				if free := slices.IndexFunc(s.inv, func(it protocol.ItemInstance) bool { return it.Stack.Count == 0 }); free >= 0 {
					s.inv[free] = box
					delete(s.drops, id)
					delete(s.w.Entities, id)
					s.syncInventory()
				}
			}
		}
	}
}

func (s *orgSim) do(action string) {
	s.t.Helper()
	s.command(OrganizerCommand{Action: action})
}

func (s *orgSim) command(cmd OrganizerCommand) {
	s.t.Helper()
	if err := s.m.OrganizerControl(cmd); err != nil {
		s.t.Fatalf("%s: %v", cmd.Action, err)
	}
}

func (s *orgSim) idle() bool { return s.o.job == nil && s.o.pending == nil }

// finish plays until the job is over and all answers are in, and compares everybody's books.
func (s *orgSim) finish(ticks int) {
	s.t.Helper()
	s.run(ticks, s.idle)
	if !s.idle() {
		s.t.Fatalf("still %s after %d ticks: %s; notes %q", s.o.state(), ticks, s.o.activity, s.o.notes)
	}
	s.settle()
}

func (s *orgSim) settle() {
	s.t.Helper()
	s.run(250+2*int(s.lag), func() bool { return s.idle() && len(s.mail) == 0 && s.tick > 5 && !s.invOpen })
	s.run(3+2*int(s.lag), nil)
	same := func(who string, got, want []protocol.ItemInstance) {
		s.t.Helper()
		for i := range want {
			if got[i].Stack.Count != want[i].Stack.Count || got[i].Stack.NetworkID != want[i].Stack.NetworkID || got[i].StackNetworkID != want[i].StackNetworkID {
				s.t.Fatalf("%s: slot %d shows %v, the server has %v", who, i, got[i], want[i])
			}
		}
	}
	same("proxy", s.w.Inventory, s.inv)
	if s.shown != nil {
		same("client", s.shown, s.inv)
	}
	if s.shownOpen != 0 && s.open != nil {
		same("client's chest", s.shownBox, *s.chests[*s.open])
	}
	if s.shownOpen == 0 && s.open != nil {
		s.t.Fatalf("the chest at %v was left open", *s.open)
	}
	for _, c := range s.o.saved.Containers { // what the books say must be true
		at := mcstructure.Pos{X: c.Pos[0], Y: c.Pos[1], Z: c.Pos[2]}
		if held := s.chests[at]; held != nil && c.Slots != nil {
			if !slices.EqualFunc(c.Slots, *held, func(a organize.Item, b protocol.ItemInstance) bool { return sameItem(a, s.o.item(s.w, b)) }) {
				s.t.Fatalf("the books of %s are wrong", c.label())
			}
		}
	}
}

func (s *orgSim) sameTotal(before map[string]int) {
	s.t.Helper()
	if now := s.total(); !maps.Equal(now, before) {
		s.t.Fatalf("items changed: %v before, %v now", before, now)
	}
}

func (s *orgSim) said(part string) bool {
	return slices.ContainsFunc(s.ctx.saidCopy(), func(line string) bool { return strings.Contains(line, part) })
}

func (s *orgSim) area() {
	s.command(OrganizerCommand{Action: "set_area", Area: &OrganizerArea{Min: [3]int32{-15, 63, -15}, Max: [3]int32{15, 67, 15}}})
}

func orgPos(x, z int32) mcstructure.Pos { return mcstructure.Pos{X: x, Y: 64, Z: z} }
