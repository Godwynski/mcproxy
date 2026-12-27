package hack

import (
	"fmt"
	"hash/fnv"
	"slices"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	orgMaxRefusals = 3
	orgMaxRounds   = 6 // how often one visit is planned again
	orgAnswerTicks = 80
)

// orgJob is one thing the player asked for.
type orgJob struct {
	kind  string
	local bool // works on the inventory or the chest the player has open: no clicks, no walking
	quiet bool // nobody asked in person, so nothing is said when it is done

	ending bool // the player stopped it for good: there is nothing to resume
	gaveUp bool // it came to an end without having sorted everything

	queue   []orgMove
	rounds  int
	refused int
	fixed   map[organize.Ref]bool // slots the server refused to touch, for this visit
	moved   int

	window  *OpenContainer // the player's chest a local job works on
	at      *orgContainer  // the container being visited
	arrived bool
	looked  map[*orgContainer]bool
	near    []*orgContainer // unload and restock: the containers around the player
	stay    bool            // use only what is in reach

	haul    *organize.Haul
	free    []int                 // inventory slots that carry the cargo
	cargo   map[int]organize.Item // what the job itself put there
	total   int
	replans int
	box     *orgBox
	left    *orgBox // the box that stood on the ground when the job was paused
	noBoxes bool
}

// orgMove is a planned move with what both slots must hold when it is sent.
type orgMove struct {
	organize.Move
	src, dst organize.Item
}

// orgPending is the one request the server has not answered yet.
type orgPending struct {
	job   *orgJob
	mv    orgMove
	move  *builderInventoryMove
	c     *OpenContainer
	at    *orgContainer // the container of the storage that is open
	until uint64
}

const orgDrop = "drop" // the target of a move that throws the stack away

func (m *Organizer) begin(w *World, j *orgJob) {
	j.window = w.Container
	j.fresh()
	if j.looked == nil {
		j.looked = map[*orgContainer]bool{}
	}
	m.job, m.health, m.steering, m.wait, m.win.opens = j, w.Self.Health, 0, 0, 0
	if !j.local {
		m.last = nil
	}
}

// fresh forgets the moves and refusals of the last visit.
func (j *orgJob) fresh() { j.queue, j.rounds, j.refused, j.fixed = nil, 0, 0, map[organize.Ref]bool{} }

// letGo stops walking and digging and closes the job's own chest.
func (m *Organizer) letGo(ctx Ctx, w *World) {
	if m.walker.busy() {
		m.walker.finish(orgSilent{ctx}, w, "stopped")
	}
	if m.hands.excavation.active {
		m.hands.stopExcavation(w)
	}
	m.hands.releaseBorrowedSlot(ctx, w)
	m.closeWindow(ctx, w)
}

// halt stops the job before its end. A storage job can be resumed.
func (m *Organizer) halt(ctx Ctx, w *World, why string) {
	j := m.job
	if j == nil {
		return
	}
	if j.at != nil && j.arrived && m.win.phase == orgOpen && w.Container != nil {
		j.at.Slots = m.content(w, w.Container)
	}
	if m.pending != nil {
		m.plan = nil // its answer is still to come
	}
	m.letGo(ctx, w)
	carrying := len(j.cargo) > 0 || j.box != nil
	if b := j.box; b != nil && m.saved.Box != nil { // to know the box again when the job goes on
		if name, _ := w.Block(m.saved.Box.Pos.X, m.saved.Box.Pos.Y, m.saved.Box.Pos.Z); isShulkerBox(name) || b.ids == nil {
			b.ids, b.count = boxIDs(w), carriedBoxes(w)
		}
		j.left = b
	} else if b != nil && (b.stage == orgBoxPlace || b.stage == orgBoxStore) { // it is in the inventory
		if b.stage == orgBoxPlace {
			b.at = b.hot
		}
		b.stage, b.ids = orgBoxStore, []int32{w.Inventory[b.at].StackNetworkID}
		j.left = b
	} else if b != nil && b.stage == orgBoxFetch { // it may have come already, or still arrive
		b.stage, b.at = orgBoxStore, b.hot
		j.left = b
	}
	m.job, m.activity = nil, ""
	j.queue, j.at, j.arrived, j.haul, j.box = nil, nil, false, nil, nil
	text := "Stopped: " + why + "."
	if j.kind == "run" && !j.ending {
		m.paused = j
		text = "Paused: " + why + "."
	}
	if b := m.saved.Box; b != nil {
		text += fmt.Sprintf(" Your shulker box is at %d %d %d.", b.Pos.X, b.Pos.Y, b.Pos.Z)
	}
	if carrying {
		text += " What was on the way is in your inventory."
	}
	m.report(ctx, text)
	if !j.local {
		m.save()
	}
}

func (m *Organizer) finish(ctx Ctx, w *World, text string) {
	j := m.job
	m.letGo(ctx, w)
	m.job, m.activity = nil, ""
	if j.kind == "run" {
		m.last, m.plan = j, nil // the plan is used up
	}
	if !j.local {
		m.save()
	}
	if !j.quiet {
		m.report(ctx, text)
	}
}

func (m *Organizer) report(ctx Ctx, text string) {
	m.note("%s", text)
	if ctx != nil {
		_ = ctx.Say("Organizer: " + text)
	}
}

// ---- what the slots hold ----

// item describes a stack to the planner. Items it cannot name stay where they are.
func (m *Organizer) item(w *World, it protocol.ItemInstance) organize.Item {
	if it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
		return organize.Item{}
	}
	name := w.ItemName(it)
	if name == "" {
		return organize.Item{Key: fmt.Sprint("?", it.Stack.NetworkID), Name: "unknown", Count: int(it.Stack.Count), Max: int(it.Stack.Count), Fixed: true}
	}
	key := fmt.Sprintf("%s|%d|%d", name, it.Stack.MetadataValue, it.Stack.BlockRuntimeID)
	if len(it.Stack.NBTData)+len(it.Stack.CanBePlacedOn)+len(it.Stack.CanBreak) > 0 {
		h := fnv.New64a()
		fmt.Fprint(h, it.Stack.NBTData, it.Stack.CanBePlacedOn, it.Stack.CanBreak)
		key += fmt.Sprintf("|%x", h.Sum64())
	}
	size := mcstructure.VanillaStackSize(name)
	if size <= 0 {
		size = itemMaxStack(name)
	}
	out := organize.Item{Key: key, Name: name, Count: int(it.Stack.Count), Max: max(size, int(it.Stack.Count))}
	if isShulkerBox(name) && !itemNamed(it) { // a box with a name is the player's own set: never packed or emptied
		out.Inside = boxItems(w, it)
	}
	return out
}

func itemNamed(it protocol.ItemInstance) bool {
	display, _ := it.Stack.NBTData["display"].(map[string]any)
	name, _ := display["Name"].(string)
	return name != ""
}

func (m *Organizer) items(w *World, side string, stacks []protocol.ItemInstance) []organize.Item {
	out := make([]organize.Item, len(stacks))
	for i, it := range stacks {
		out[i] = m.item(w, it)
		if m.job != nil && m.job.fixed[organize.Ref{Container: side, Slot: i}] || side == "inv" && slices.Contains(m.saved.Locked, i) {
			out[i].Fixed = true
		}
	}
	return out
}

func (m *Organizer) inventory(w *World) []organize.Item {
	return m.items(w, "inv", w.Inventory[:min(36, len(w.Inventory))])
}

func (m *Organizer) box(w *World) []organize.Item {
	if w.Container == nil {
		return nil
	}
	return m.items(w, "box", w.Container.Content[:min(128, len(w.Container.Content))])
}

// content is what a container holds, for the books.
func (m *Organizer) content(w *World, c *OpenContainer) []organize.Item {
	out := make([]organize.Item, min(128, len(c.Content)))
	for i := range out {
		out[i] = m.item(w, c.Content[i])
	}
	return out
}

// kept is what stays with the player when things are put away.
func (m *Organizer) kept() organize.Keep {
	k := organize.Keep{Slots: map[int]bool{}, Items: m.saved.Kit}
	for i := range 9 {
		k.Slots[i] = !m.hotbar.Value
	}
	for _, i := range m.saved.Locked {
		k.Slots[i] = true
	}
	return k
}

// ---- moving ----

func sameItem(a, b organize.Item) bool {
	return a.Count == b.Count && (a.Count == 0 || a.Key == b.Key)
}

// check plays the moves through on what the slots hold now, and keeps those up to the first one the
// game would refuse. So a wrong plan costs time, never items.
func (m *Organizer) check(w *World, moves []organize.Move) []orgMove {
	sides := map[string][]organize.Item{"inv": m.inventory(w), "box": m.box(w)}
	var out []orgMove
	for _, mv := range moves {
		from, to := sides[mv.From.Container], sides[mv.To.Container]
		if mv.From.Slot < 0 || mv.From.Slot >= len(from) || mv.From == mv.To {
			return out
		}
		src := &from[mv.From.Slot]
		if src.Count == 0 || src.Fixed || mv.Count < 1 || mv.Count > min(src.Count, 255) {
			return out
		}
		if mv.To.Container == orgDrop {
			out = append(out, orgMove{Move: mv, src: *src})
			*src = organize.Item{}
			continue
		}
		if mv.To.Slot < 0 || mv.To.Slot >= len(to) || to[mv.To.Slot].Fixed {
			return out
		}
		dst := &to[mv.To.Slot]
		if mv.To.Container == "box" && m.boxInBox(w, src.Name) || mv.Swap && mv.From.Container == "box" && m.boxInBox(w, dst.Name) {
			return out
		}
		step := orgMove{Move: mv, src: *src, dst: *dst}
		switch {
		case mv.Swap && dst.Count > 0:
			*src, *dst = *dst, *src
		case dst.Count > 0 && dst.Key != src.Key || dst.Count+mv.Count > src.Max:
			return out
		default:
			have := dst.Count
			*dst = *src
			dst.Count = have + mv.Count
			if src.Count -= mv.Count; src.Count == 0 {
				*src = organize.Item{}
			}
		}
		out = append(out, step)
	}
	return out
}

// boxInBox reports a shulker box on its way into a shulker box, which the game does not allow.
func (m *Organizer) boxInBox(w *World, item string) bool {
	return isShulkerBox(item) && w.Container != nil && isShulkerBox(w.Container.Block)
}

type orgWork int

const (
	orgWorking orgWork = iota
	orgDone
	orgBlocked // the server refused too often
)

// work sends the next move. next is asked for moves whenever the list is empty or no longer fits.
func (m *Organizer) work(ctx Ctx, w *World, next func() []organize.Move) orgWork {
	j := m.job
	for {
		if j.refused >= orgMaxRefusals {
			return orgBlocked
		}
		if len(j.queue) == 0 {
			if j.rounds >= orgMaxRounds {
				return orgDone
			}
			j.rounds++
			if j.queue = m.check(w, next()); len(j.queue) == 0 {
				return orgDone
			}
		}
		mv := j.queue[0]
		j.queue = j.queue[1:]
		if m.send(ctx, w, mv) {
			return orgWorking
		}
		j.queue = nil
	}
}

// slot is the stack a reference names, and how a request names it.
func (m *Organizer) slot(w *World, r organize.Ref) (*protocol.ItemInstance, protocol.StackRequestSlotInfo) {
	if r.Container == "inv" && r.Slot < min(36, len(w.Inventory)) {
		it := &w.Inventory[r.Slot]
		return it, minerSlotInfo(r.Slot, *it)
	}
	if c := w.Container; r.Container == "box" && c != nil && r.Slot < len(c.Content) {
		it := &c.Content[r.Slot]
		return it, protocol.StackRequestSlotInfo{Container: c.StackContainer(), Slot: byte(r.Slot), StackNetworkID: it.StackNetworkID}
	}
	return nil, protocol.StackRequestSlotInfo{}
}

// send asks the server for one move. It returns false when the slots no longer hold what was planned.
func (m *Organizer) send(ctx Ctx, w *World, mv orgMove) bool {
	src, from := m.slot(w, mv.From)
	if src == nil || src.StackNetworkID == 0 || !sameItem(m.item(w, *src), mv.src) {
		return false
	}
	move := &builderInventoryMove{id: w.Inv.NextRequestID(), inventory: map[byte]protocol.ItemInstance{}, container: map[byte]protocol.ItemInstance{}}
	expect := func(r organize.Ref, it protocol.ItemInstance) {
		if r.Container == "inv" {
			move.inventory[byte(r.Slot)] = it
		} else {
			move.container[byte(r.Slot)] = it
		}
	}
	var act protocol.StackRequestAction
	expect(mv.From, *src)
	if mv.To.Container == orgDrop {
		act = &protocol.DropStackRequestAction{Count: byte(mv.Count), Source: from}
	} else {
		dst, to := m.slot(w, mv.To)
		if dst == nil || !sameItem(m.item(w, *dst), mv.dst) {
			return false
		}
		if mv.Swap && dst.Stack.Count > 0 {
			act = &protocol.SwapStackRequestAction{Source: from, Destination: to}
			expect(mv.From, *dst)
		} else {
			place := &protocol.PlaceStackRequestAction{}
			place.Count, place.Source, place.Destination = byte(mv.Count), from, to
			act = place
		}
		expect(mv.To, *src)
	}
	pend := &orgPending{job: m.job, mv: mv, move: move, c: w.Container, at: m.job.at, until: m.tick + orgAnswerTicks}
	req := protocol.ItemStackRequest{RequestID: move.id, Actions: []protocol.StackRequestAction{act}}
	answer := func(r protocol.ItemStackResponse) { m.answered(ctx, w, pend, r) }
	var err error
	if w.Container != nil {
		move.window = w.Container.WindowID
		if err = ctx.SendToServer(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}); err == nil {
			w.Inv.Expect(move.id, answer)
		}
	} else {
		err = w.Inv.Send(ctx, w.Self.RuntimeID, req, func() { // the inventory screen did not open, or no answer came
			w.Inv.Expect(move.id, answer) // one that comes late still counts
			m.unanswered(pend)
		}, answer)
	}
	if err != nil {
		return false
	}
	m.pending, m.wait = pend, m.tick+uint64(m.delay.Value)
	return true
}

func (m *Organizer) unanswered(pend *orgPending) {
	if m.pending == pend {
		m.pending = nil
		pend.job.refused++
		pend.job.queue = nil
	}
}

// expire gives up waiting for an answer.
func (m *Organizer) expire() {
	if m.pending != nil && m.tick >= m.pending.until {
		m.unanswered(m.pending)
	}
}

// answered books what the server says the slots hold now, also when the job is over by then.
func (m *Organizer) answered(ctx Ctx, w *World, pend *orgPending, r protocol.ItemStackResponse) {
	j, waited := pend.job, m.pending == pend
	if waited {
		m.pending = nil
	}
	if r.Status != protocol.ItemStackResponseStatusOK {
		if waited {
			j.refused++
			j.queue = nil
			j.fixed[pend.mv.From], j.fixed[pend.mv.To] = true, true
		}
		return
	}
	if w.Container != pend.c { // that window is closed: only the books of the chest are left to correct
		pend.move.container = nil
		pend.settle()
	}
	out := ctx
	if m.win.phase == orgOpen && pend.move.window == m.win.id {
		out = orgHidden{ctx, uint32(m.win.id)}
	}
	pend.move.apply(out, w, r)
	mv := pend.mv
	within := mv.From.Container == "inv" && mv.To.Container == "inv"
	for i := range pend.move.inventory {
		it := m.item(w, w.Inventory[i])
		if it.Count == 0 || !slices.Contains(j.free, int(i)) || within && mv.Swap && int(i) == mv.From.Slot { // the last is the player's own item
			delete(j.cargo, int(i))
			continue
		}
		if j.cargo == nil {
			j.cargo = map[int]organize.Item{}
		}
		j.cargo[int(i)] = it
	}
	j.moved++
	if waited && !mv.Swap && mv.To.Container != orgDrop {
		if dst, _ := m.slot(w, mv.To); dst != nil && int(dst.Stack.Count) != mv.dst.Count+mv.Count {
			j.queue = nil // the server moved another number: plan again from what it says
			j.refused++
		}
	}
}

// settle enters a move into the books of a container that is closed by now.
func (pend *orgPending) settle() {
	if pend.at == nil {
		return
	}
	mv := pend.mv
	from, to := mv.src, mv.src
	switch from.Count -= mv.Count; {
	case mv.Swap && mv.dst.Count > 0:
		from = mv.dst
	case from.Count == 0:
		from, to.Count = organize.Item{}, mv.dst.Count+mv.Count
	default:
		to.Count = mv.dst.Count + mv.Count
	}
	for ref, it := range map[organize.Ref]organize.Item{mv.From: from, mv.To: to} {
		if ref.Container == "box" && ref.Slot < len(pend.at.Slots) {
			it.Fixed = false
			pend.at.Slots[ref.Slot] = it
		}
	}
}

// orgHidden keeps slots of a window that the player never saw away from the client.
type orgHidden struct {
	Ctx
	window uint32
}

func (c orgHidden) SendToClient(pk packet.Packet) error {
	if p, ok := pk.(*packet.InventorySlot); ok && p.WindowID == c.window {
		return nil
	}
	return c.Ctx.SendToClient(pk)
}

func orgCell(eye mgl32.Vec3) [3]int32 {
	p := builderFloor(eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	return [3]int32{p.X, p.Y, p.Z}
}
