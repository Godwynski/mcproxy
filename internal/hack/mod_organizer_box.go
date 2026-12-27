package hack

import (
	"fmt"
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Items go into a shulker box, or out of it, only while it stands on the ground. So the job takes the box
// out of its chest, puts it down, moves the items, breaks it, picks it up and puts it back.

type orgBoxStage int

const (
	orgBoxGather orgBoxStage = iota // fetch the items that go into it
	orgBoxFetch
	orgBoxPlace
	orgBoxWait // clicked; the server has not shown it yet
	orgBoxUse
	orgBoxBreak
	orgBoxStore
)

const (
	orgBoxLost = 100 // ticks without a trace of a broken box
	orgBoxLies = 600 // ticks to pick up a broken box
)

type orgBox struct {
	stage    orgBoxStage
	unpack   bool
	leftover bool // it stood there from an earlier run
	ref      organize.Ref
	box      organize.Item // the box as it lay in its chest
	key      string        // what goes into it
	item     string
	want     int
	from     []string
	store    *orgContainer
	ground   *orgContainer
	hot      int // the hotbar slot it is placed from
	spare    int // where the item of that slot waits meanwhile, or -1
	at       int // the slot it came back to
	ids      []int32
	count    int // boxes carried while it stands
	moved    int // moves of the job before the box was opened
	until    uint64
	lying    uint64
}

// boxAllowed reports whether the job may put shulker boxes down.
func (m *Organizer) boxAllowed(w *World) bool {
	return !m.job.noBoxes && builderSurvival(w) && m.saved.Box == nil && len(m.job.free) > 1
}

// leftoverBox takes care of a box that was out of its chest when the job was paused.
func (m *Organizer) leftoverBox(w *World) bool {
	left := m.saved.Box
	if old := m.job.left; left == nil && old != nil { // it had not been put down yet, or was on its way back
		m.job.left = nil
		it := w.Inventory[old.at]
		same := m.item(w, it).Key == old.box.Key
		if len(old.ids) > 0 {
			same = it.StackNetworkID == old.ids[0] && isShulkerBox(w.ItemName(it))
		}
		if !same {
			return false // the player has moved it: it stays with them
		}
		m.job.box = old
		m.job.fresh()
		return true
	}
	if left == nil || m.job.noBoxes {
		return false
	}
	if left.Dim != w.Self.Dimension {
		m.job.noBoxes = true
		m.note("Your shulker box at %d %d %d is in another dimension.", left.Pos.X, left.Pos.Y, left.Pos.Z)
		return false
	}
	b := &orgBox{stage: orgBoxBreak, leftover: true, spare: -1, until: m.tick + orgBoxLost, ids: boxIDs(w), count: carriedBoxes(w)}
	if old := m.job.left; old != nil {
		b.ids, b.count, m.job.left = old.ids, old.count, nil
	}
	if left.From != nil {
		b.store = m.known(protocol.BlockPos{left.From.X, left.From.Y, left.From.Z})
	}
	m.hands.job.Box = &left.builderBox
	m.job.box = b
	return true
}

func (m *Organizer) nextUnpack(w *World) bool {
	if !m.unpack.Value || !m.boxAllowed(w) {
		return false
	}
	for _, u := range organize.UnpackPlan(m.containers(), nil) {
		c := m.byID(u.Box.Container)
		if c == nil {
			continue
		}
		if u.Slots+1 > len(m.job.free) {
			m.note("A mixed shulker box in %s needs %d free slots in your inventory.", c.label(), u.Slots+1)
			continue
		}
		m.job.box = &orgBox{stage: orgBoxFetch, unpack: true, ref: u.Box, box: c.Slots[u.Box.Slot], store: c, spare: -1}
		return true
	}
	return false
}

func (m *Organizer) nextPack(w *World) bool {
	if !m.pack.Value || !m.boxAllowed(w) {
		return false
	}
	for _, job := range organize.PlanBoxes(m.containers(), nil) {
		p := job.Boxes[0]
		c := m.byID(p.Box.Container)
		if c == nil {
			continue
		}
		b := &orgBox{ref: p.Box, box: c.Slots[p.Box.Slot], store: c, key: job.Key, item: job.Item, spare: -1}
		b.want = min(p.Count, (len(m.job.free)-1)*mcstructure.StackSizeOr64(job.Item)) // one slot is for the box
		for _, s := range p.Sources {
			if !slices.Contains(b.from, s.Ref.Container) {
				b.from = append(b.from, s.Ref.Container)
			}
		}
		m.job.box = b
		return true
	}
	return false
}

// only fixes every slot that ok does not accept.
func only(items []organize.Item, ok func(int, organize.Item) bool) []organize.Item {
	for i := range items {
		items[i].Fixed = items[i].Fixed || !ok(i, items[i])
	}
	return items
}

// bag is the inventory with only the job's own slots open to it.
func (m *Organizer) bag(w *World) []organize.Item {
	return only(m.inventory(w), func(i int, _ organize.Item) bool {
		return slices.Contains(m.job.free, i) && (m.job.box == nil || m.job.box.spare != i) // the spare is the player's own hotbar item
	})
}

func (m *Organizer) boxStep(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	switch b.stage {
	case orgBoxGather:
		m.gatherForBox(ctx, w, p)
	case orgBoxFetch:
		m.fetchBox(ctx, w, p)
	case orgBoxPlace:
		m.placeBox(ctx, w, p)
	case orgBoxWait:
		at := m.saved.Box.Pos
		if name, _ := w.Block(at.X, at.Y, at.Z); isShulkerBox(name) {
			m.hands.releaseBorrowedSlot(ctx, w)
			b.stage, b.moved = orgBoxUse, m.job.moved
			b.ground = &orgContainer{Kind: "shulker", Pos: protocol.BlockPos{at.X, at.Y, at.Z}}
		} else if m.tick >= b.until {
			m.hands.releaseBorrowedSlot(ctx, w)
			if m.item(w, w.Inventory[b.hot]).Key != b.box.Key { // it left the inventory: it stands there, or lies there
				b.ids, b.count = boxIDs(w), carriedBoxes(w)
				m.halt(ctx, w, "the server did not say where your shulker box is")
				return
			}
			m.setBox(nil)
			m.boxFailed("The server refused to let a shulker box be put down.")
		}
	case orgBoxUse:
		m.useBox(ctx, w, p)
	case orgBoxBreak:
		m.breakBox(ctx, w, p)
	case orgBoxStore:
		m.storeBox(ctx, w, p)
	}
}

// boxFailed gives up on boxes for this run. A box that is in the inventory goes back to its chest.
func (m *Organizer) boxFailed(why string) {
	b := m.job.box
	m.note("%s", why)
	m.job.noBoxes = true
	b.stage, b.at = orgBoxStore, b.hot
	m.job.fresh()
}

// dropBox leaves the box where it is, in its chest, and lets the plan deal with what was fetched for it.
func (m *Organizer) dropBox() {
	m.job.box, m.plan, m.job.replans = nil, nil, 0
}

func (m *Organizer) setBox(box *orgGroundBox) {
	m.saved.Box, m.hands.job.Box = box, nil
	if box != nil {
		m.hands.job.Box = &box.builderBox
	}
	m.save()
}

func (m *Organizer) gatherForBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	have, named := 0, 0
	for i, it := range m.inventory(w) {
		if it.Name == b.item {
			named += it.Count
			if it.Key == b.key && slices.Contains(m.job.free, i) {
				have += it.Count
			}
		}
	}
	if have >= b.want || len(b.from) == 0 {
		b.stage = orgBoxFetch
		if have == 0 {
			m.job.noBoxes = true
			m.dropBox()
		}
		return
	}
	c := m.byID(b.from[0])
	if c == nil || c.Skip != "" {
		b.from = b.from[1:]
		return
	}
	m.activity = "Fetching " + plainName(b.item) + " for a shulker box"
	switch m.visit(ctx, w, p, c, func() []organize.Move {
		return organize.Restock(m.bag(w), only(m.box(w), func(_ int, it organize.Item) bool { return it.Key == b.key }), map[string]int{b.item: named + b.want - have})
	}) {
	case orgBusy:
	case orgChanged:
		m.dropBox()
	default:
		b.from = b.from[1:]
	}
}

// hotSlot picks the hotbar slot to place a box from: an empty one, or else the least useful item.
func (m *Organizer) hotSlot(w *World) int {
	best, bestRank := -1, 9
	for i := range min(9, len(w.Inventory)) {
		rank := 1
		if w.Inventory[i].Stack.Count == 0 {
			rank = 0
		} else if isShulkerBox(w.ItemName(w.Inventory[i])) { // not to be mixed up with the job's
			continue
		} else if isProtectedHotbarItem(w.ItemName(w.Inventory[i])) {
			rank = 2
		}
		if !slices.Contains(m.saved.Locked, i) && rank < bestRank {
			best, bestRank = i, rank
		}
	}
	return best
}

func (m *Organizer) fetchBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	if !m.job.arrived {
		b.hot = m.hotSlot(w)
	}
	if b.hot < 0 {
		m.note("Shulker boxes are left alone: no hotbar slot is free to put them down from.")
		m.job.noBoxes = true
		m.dropBox()
		return
	}
	m.activity = "Fetching a shulker box out of " + b.store.label()
	inv := func(slot int) organize.Ref { return organize.Ref{Container: "inv", Slot: slot} }
	switch m.visit(ctx, w, p, b.store, func() []organize.Move {
		return m.job.once(func() []organize.Move { return m.boxOut(w, inv) })
	}) {
	case orgBusy:
		return
	case orgChanged:
		m.dropBox()
		return
	}
	if m.item(w, w.Inventory[b.hot]).Key != b.box.Key {
		m.note("Could not take a shulker box out of %s.", b.store.label())
		m.job.noBoxes = true
		m.dropBox()
		return
	}
	b.stage, b.until = orgBoxPlace, m.tick+orgOpenTicks
}

// boxOut takes the box out of the open chest into the hotbar, by way of a free slot when something is there.
func (m *Organizer) boxOut(w *World, inv func(int) organize.Ref) []organize.Move {
	b := m.job.box
	src := organize.Ref{Container: "box", Slot: b.ref.Slot}
	if w.Inventory[b.hot].Stack.Count == 0 {
		return []organize.Move{{From: src, To: inv(b.hot), Count: 1}}
	}
	i := slices.IndexFunc(m.job.free, func(i int) bool { return w.Inventory[i].Stack.Count == 0 })
	if i < 0 {
		return nil
	}
	b.spare = m.job.free[i]
	return []organize.Move{{From: src, To: inv(b.spare), Count: 1}, {From: inv(b.spare), To: inv(b.hot), Count: 1, Swap: true}}
}

func (m *Organizer) placeBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	m.activity = "Putting down a shulker box"
	if m.win.phase != orgClosed {
		m.closeWindow(ctx, w)
		return
	}
	pos, plan, ok := m.hands.boxSpot(w, p.Position)
	if !ok || !w.Self.OnGround || w.Container != nil {
		if m.tick >= b.until {
			m.hands.releaseBorrowedSlot(ctx, w)
			m.boxFailed("There is no flat, free ground next to " + b.store.label() + " to put a shulker box down.")
		}
		return
	}
	if w.Self.HeldSlot != b.hot {
		m.hands.borrowBuilderSlot(ctx, w, b.hot)
		m.wait = m.tick + 2
		return
	}
	click := protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}
	if !injectClickBlockFace(w, p, click, plan.Face, mgl32.Vec3(plan.Clicked), b.hot, w.Inventory[b.hot]) {
		return // the player is using something: next tick
	}
	from := mcstructure.Pos{X: b.store.Pos[0], Y: b.store.Pos[1], Z: b.store.Pos[2]}
	m.setBox(&orgGroundBox{builderBox{Pos: pos, Name: w.ItemName(w.Inventory[b.hot]), From: &from}, w.Self.Dimension})
	b.stage, b.until = orgBoxWait, m.tick+orgLateTicks
}

func (m *Organizer) useBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	m.activity = "Filling a shulker box"
	if b.unpack {
		m.activity = "Emptying a shulker box"
	}
	result := m.visit(ctx, w, p, b.ground, func() []organize.Move {
		if b.unpack {
			bag, box := m.bag(w), m.box(w)
			return organize.Restock(bag, box, orgEverything(bag, box))
		}
		bag := only(m.bag(w), func(_ int, it organize.Item) bool { return it.Key == b.key })
		return organize.Deposit(bag, m.box(w), organize.Rule{Mode: "overflow"}, organize.Keep{})
	})
	if result == orgBusy {
		return
	}
	left := slices.ContainsFunc(b.ground.Slots, func(it organize.Item) bool { return it.Count > 0 })
	if result == orgSkipped || b.unpack && left || m.job.moved == b.moved { // else it would fetch the same box for ever
		m.job.noBoxes = true
		m.note("A shulker box could not be used as planned: boxes are left alone from here on.")
	}
	b.stage, b.until = orgBoxBreak, m.tick+orgBoxLost
}

// breakBox breaks the box on the ground and picks it up.
func (m *Organizer) breakBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b, box := m.job.box, m.saved.Box
	m.activity = "Taking the shulker box along"
	if m.hands.excavation.active {
		m.hands.advanceExcavation(ctx, w, p)
		return
	}
	if m.win.phase != orgClosed {
		m.closeWindow(ctx, w)
		return
	}
	name, loaded := w.Block(box.Pos.X, box.Pos.Y, box.Pos.Z)
	switch {
	case !loaded:
		m.halt(ctx, w, "your shulker box is too far away; go there first")
	case isShulkerBox(name):
		b.ids, b.count, b.until, b.lying = append([]int32{}, boxIDs(w)...), carriedBoxes(w), m.tick+orgBoxLost, m.tick
		if freeSlots(w) == 0 {
			m.halt(ctx, w, "your inventory is full; free a slot for the shulker box")
			return
		}
		if m.hands.startExcavation(ctx, w, p, box.Pos, "box") {
			return
		}
		if m.hands.excavation.tries[box.Pos] >= m.hands.maxAttempts.Value {
			delete(m.hands.excavation.tries, box.Pos) // resuming tries again
			m.halt(ctx, w, "the shulker box could not be broken")
			return
		}
		if !w.Self.OnGround {
			m.activity = "Waiting until you stand on the ground"
			return
		}
		start := standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
		if !m.walkTo(w, start, m.hands.workSpots(w, start, []mcstructure.Pos{box.Pos}, walkTouch, orgSpotSide)) {
			m.halt(ctx, w, "there is no way to your shulker box")
		}
	default:
		m.pickUpBox(ctx, w, p)
	}
}

func (m *Organizer) pickUpBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b, box := m.job.box, m.saved.Box
	m.activity = "Picking up the shulker box"
	back := -1
	for i, it := range w.Inventory[:min(36, len(w.Inventory))] {
		if it.Stack.Count > 0 && w.ItemName(it) == box.Name && !slices.Contains(b.ids, it.StackNetworkID) {
			back = i
		}
	}
	if back >= 0 && carriedBoxes(w) > b.count {
		b.at = back
		m.setBox(nil)
		b.stage = orgBoxStore
		m.job.fresh()
		return
	}
	for _, e := range w.Entities {
		if e.IsItem() && isShulkerBox(e.ItemName) && e.Pos.Sub(builderCenter(box.Pos)).LenSqr() < 36 {
			if b.until = m.tick + 20; b.lying == 0 {
				b.lying = m.tick
			}
			if m.tick > b.lying+orgBoxLies { // what is in it is gone after five minutes
				m.halt(ctx, w, "the shulker box lies on the ground and could not be reached; pick it up")
				return
			}
			if m.hands.planPickup(w, p, e.Pos) {
				m.follow(w, m.hands.navigator.route)
				m.hands.navigator.route = nil
			}
			return
		}
	}
	if m.tick < b.until {
		return
	}
	at := fmt.Sprintf("%d %d %d", box.Pos.X, box.Pos.Y, box.Pos.Z)
	m.setBox(nil)
	if b.leftover {
		m.note("The shulker box at %s is not there any more.", at)
		m.dropBox()
		return
	}
	m.halt(ctx, w, "your shulker box did not come back to your inventory; look for it at "+at)
}

// storeBox gives the hotbar slot its item back and puts the box into its chest.
func (m *Organizer) storeBox(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := m.job.box
	next := func() []organize.Move { return m.job.once(func() []organize.Move { return m.boxHome(w) }) }
	stored := false
	if b.store == nil || b.store.Skip != "" {
		m.activity = "Tidying your hotbar"
		if m.win.phase != orgClosed {
			m.closeWindow(ctx, w)
			return
		}
		if m.work(ctx, w, next) == orgWorking {
			return
		}
	} else {
		m.activity = "Putting the shulker box back into " + b.store.label()
		switch m.visit(ctx, w, p, b.store, next) {
		case orgBusy, orgChanged: // changed: look again at what is in there now
			return
		case orgSkipped:
			if b.spare >= 0 {
				m.job.fresh()
				return
			}
		}
		stored = !isShulkerBox(w.ItemName(w.Inventory[b.at]))
	}
	if !stored {
		m.note("A shulker box stayed in your inventory.")
	}
	m.dropBox()
}

func (m *Organizer) boxHome(w *World) (out []organize.Move) {
	b := m.job.box
	inv := func(slot int) organize.Ref { return organize.Ref{Container: "inv", Slot: slot} }
	if b.spare >= 0 && w.Inventory[b.spare].Stack.Count > 0 {
		switch {
		case b.at == b.hot:
			out = append(out, organize.Move{From: inv(b.hot), To: inv(b.spare), Count: 1, Swap: true})
			b.at = b.spare
		case w.Inventory[b.hot].Stack.Count == 0:
			out = append(out, organize.Move{From: inv(b.spare), To: inv(b.hot), Count: int(w.Inventory[b.spare].Stack.Count)})
		}
	}
	b.spare = -1
	if b.store == nil || b.store.Skip != "" {
		return out
	}
	slots := m.box(w)
	free := func(it organize.Item) bool { return it.Count == 0 && !it.Fixed }
	to := b.ref.Slot
	if to >= len(slots) || !free(slots[to]) {
		to = slices.IndexFunc(slots, free)
	}
	if to >= 0 {
		out = append(out, organize.Move{From: inv(b.at), To: organize.Ref{Container: "box", Slot: to}, Count: 1})
	}
	return out
}
