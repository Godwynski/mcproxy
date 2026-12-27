package hack

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// orgKind is the kind of container a block is, or "".
func orgKind(name string) string {
	switch {
	case name == "minecraft:barrel":
		return "barrel"
	case name == "minecraft:ender_chest":
		return "ender"
	case isShulkerBox(name):
		return "shulker"
	case builderStorageBlock(name), strings.HasSuffix(name, "copper_chest"):
		return "chest"
	}
	return ""
}

func (c *orgContainer) halves() []protocol.BlockPos {
	if c.Pair != nil {
		return []protocol.BlockPos{c.Pos, *c.Pair}
	}
	return []protocol.BlockPos{c.Pos}
}

func (c *orgContainer) at(pos protocol.BlockPos) bool { return slices.Contains(c.halves(), pos) }

func (c *orgContainer) label() string {
	kind := map[string]string{"shulker": "shulker box", "ender": "ender chest"}[c.Kind]
	return fmt.Sprintf("the %s at %d %d %d", cmp.Or(kind, c.Kind), c.Pos[0], c.Pos[1], c.Pos[2])
}

func (c *orgContainer) distance(eye mgl32.Vec3) float64 { return blockCenterDist(eye, c.Pos) }

// ruleOf is the player's rule for a container; for a double chest it may have been set on either half.
func (m *Organizer) ruleOf(dim int32, c *orgContainer) organize.Rule {
	for _, pos := range c.halves() {
		if r, ok := m.saved.Rules[chestindexKey(dim, pos[0], pos[1], pos[2])]; ok {
			return r
		}
	}
	return organize.Rule{Mode: "auto"}
}

// find lists the containers in a ball that keep accepts, nearest first.
func (m *Organizer) find(w *World, centre mgl32.Vec3, radius float32, keep func(protocol.BlockPos) bool) []*orgContainer {
	if w.ScanBlocksNear == nil {
		return nil
	}
	hits := w.ScanBlocksNear(w.Self.Dimension, centre.X(), centre.Y(), centre.Z(), radius, func(id uint32) bool {
		name, known := xray.BlockName(id)
		return known && orgKind(name) != "" && (m.ender.Value || orgKind(name) != "ender")
	})
	var out []*orgContainer
	for _, h := range hits {
		name, _ := xray.BlockName(h.ID)
		pos, box := protocol.BlockPos{h.X, h.Y, h.Z}, m.saved.Box
		if keep(pos) && (box == nil || box.Dim != w.Self.Dimension || box.Pos != mcstructure.Pos{X: h.X, Y: h.Y, Z: h.Z}) { // our own box is no storage
			out = append(out, &orgContainer{ID: chestindexKey(w.Self.Dimension, h.X, h.Y, h.Z), Kind: orgKind(name), Pos: pos})
		}
	}
	slices.SortFunc(out, func(a, b *orgContainer) int {
		return cmp.Or(cmp.Compare(a.distance(centre), b.distance(centre)), slices.Compare(a.Pos[:], b.Pos[:]))
	})
	return out
}

// findArea adds the containers of the area that are in sight and not known yet. It returns how many.
func (m *Organizer) findArea(w *World) (added int) {
	a := m.saved.Area
	if a == nil || w.Self.Dimension != a.Dimension {
		return 0
	}
	centre, half := mgl32.Vec3{}, mgl32.Vec3{}
	for i := range 3 {
		centre[i], half[i] = float32(a.Min[i]+a.Max[i]+1)/2, float32(a.Max[i]-a.Min[i]+1)/2
	}
	ender := slices.ContainsFunc(m.saved.Containers, func(c *orgContainer) bool { return c.Kind == "ender" })
	for _, c := range m.find(w, centre, half.Len()+1, a.contains) {
		if m.known(c.Pos) != nil || c.Kind == "ender" && ender { // every ender chest holds the same
			continue
		}
		if len(m.saved.Containers) >= orgMaxContainers {
			m.note("Only the first %d containers of the area are used. Pick a smaller area.", orgMaxContainers)
			return added
		}
		ender = ender || c.Kind == "ender"
		m.saved.Containers = append(m.saved.Containers, c)
		added++
	}
	return added
}

// known is the container of the storage area at pos, or nil.
func (m *Organizer) known(pos protocol.BlockPos) *orgContainer {
	if i := slices.IndexFunc(m.saved.Containers, func(c *orgContainer) bool { return c.at(pos) }); i >= 0 {
		return m.saved.Containers[i]
	}
	return nil
}

func (m *Organizer) byID(id string) *orgContainer {
	if i := slices.IndexFunc(m.saved.Containers, func(c *orgContainer) bool { return c.ID == id }); i >= 0 {
		return m.saved.Containers[i]
	}
	return nil
}

type orgVisit int

const (
	orgBusy orgVisit = iota
	orgServed
	orgSkipped // it could not be opened, or the server refused too often: Skip says why
	orgChanged // it holds something else than the books said; nothing was moved
)

// visit goes to a container, opens it and carries out what next asks for. The window stays open for a
// next visit to the same container.
func (m *Organizer) visit(ctx Ctx, w *World, p *packet.PlayerAuthInput, c *orgContainer, next func() []organize.Move) orgVisit {
	j := m.job
	if j.at != c {
		if j.at != nil && j.arrived && m.win.phase == orgOpen && w.Container != nil && j.at.at(m.win.pos) { // left in the middle of a visit
			j.at.Slots = m.content(w, w.Container)
		}
		j.at, j.arrived, m.win.opens = c, false, 0
	}
	reach, why := m.open(ctx, w, p, c)
	switch reach {
	case orgWaiting:
		return orgBusy
	case orgFailed:
		m.skip(c, why)
		return orgSkipped
	}
	if !j.arrived {
		j.arrived = true
		j.fresh()
		now := m.content(w, w.Container)
		changed := c.Slots != nil && !slices.EqualFunc(c.Slots, now, sameItem)
		c.Slots, c.Seen, c.Skip = now, time.Now().Unix(), ""
		if changed {
			j.at = nil
			return orgChanged
		}
	}
	result := m.work(ctx, w, next)
	if result == orgWorking {
		return orgBusy
	}
	c.Slots = m.content(w, w.Container)
	c.refusals += j.refused
	j.at, j.arrived = nil, false
	if c.refusals >= orgMaxRefusals {
		m.skip(c, "the server refuses to move items in it")
		return orgSkipped
	}
	return orgServed
}

func (m *Organizer) skip(c *orgContainer, why string) {
	c.Skip = why
	m.job.at, m.job.arrived = nil, false
	m.note("Left out %s: %s.", c.label(), why)
}

func orgNothing() []organize.Move { return nil }

// pair works out which other block belongs to the double chest that is open now. The server names the half
// that stands for both; where that is the one clicked, the blocks beside it decide.
func (m *Organizer) pair(w *World, list []*orgContainer, c *orgContainer) []*orgContainer {
	if c.Kind != "chest" || c.Pair != nil || w.Container == nil || len(w.Container.Content) != doubleChestSlots {
		return list
	}
	drop := func(pos protocol.BlockPos) []*orgContainer {
		return slices.DeleteFunc(list, func(o *orgContainer) bool { return o != c && o.Pair == nil && o.Pos == pos })
	}
	if lead := m.win.lead; m.win.led && lead != c.Pos {
		for _, o := range list {
			if o != c && o.Pos == lead && o.Slots != nil && o.Pair == nil { // seen already, from its other half
				o.Pair, o.Slots = &c.Pos, c.Slots
				return slices.DeleteFunc(list, func(x *orgContainer) bool { return x == c })
			}
		}
		c.Pair = &lead
		return drop(lead)
	}
	name, states, _ := w.BlockState(c.Pos[0], c.Pos[1], c.Pos[2])
	facing := states["minecraft:cardinal_direction"]
	var beside []protocol.BlockPos
	for _, d := range [][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		if (facing == "north" || facing == "south") && d[0] == 0 || (facing == "east" || facing == "west") && d[1] == 0 {
			continue
		}
		pos := protocol.BlockPos{c.Pos[0] + d[0], c.Pos[1], c.Pos[2] + d[1]}
		n, s, ok := w.BlockState(pos[0], pos[1], pos[2])
		taken := slices.ContainsFunc(list, func(o *orgContainer) bool {
			return o != c && o.at(pos) && (o.Pair != nil || len(o.Slots) == doubleChestSlots/2)
		})
		if ok && n == name && s["minecraft:cardinal_direction"] == facing && !taken {
			beside = append(beside, pos)
		}
	}
	if len(beside) == 0 || len(beside) > 1 && m.win.led { // the other half names this one when it is opened
		return list
	}
	c.Pair = &beside[0]
	return drop(beside[0])
}

// scanStep looks once into every container of the area.
func (m *Organizer) scanStep(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	j := m.job
	c := j.at
	if c == nil {
		c = m.nearest(p.Position, func(c *orgContainer) bool { return !j.looked[c] })
		if c == nil && m.findArea(w) > 0 {
			return
		}
	}
	if c == nil {
		m.scanDone(ctx, w)
		return
	}
	m.activity = "Looking into " + c.label()
	switch m.visit(ctx, w, p, c, orgNothing) {
	case orgBusy:
		return
	case orgServed, orgChanged:
		m.saved.Containers = m.pair(w, m.saved.Containers, c)
	}
	j.looked[c] = true
}

func (m *Organizer) scanDone(ctx Ctx, w *World) {
	seen := 0
	for _, c := range m.saved.Containers {
		if c.Skip == "" {
			seen++
		}
	}
	m.saved.Scanned = true
	a := m.saved.Area
	for i := range 8 {
		if _, ok := w.Block([2]int32{a.Min[0], a.Max[0]}[i&1], [2]int32{a.Min[1], a.Max[1]}[i>>1&1], [2]int32{a.Min[2], a.Max[2]}[i>>2]); !ok {
			m.note("Part of the area is out of sight. Go to that part and scan again to be sure.")
			break
		}
	}
	m.replan(w)
	text := fmt.Sprintf("Looked into %s. ", Count(seen, "container"))
	if left := len(m.saved.Containers) - seen; left > 0 {
		text += fmt.Sprintf("%d could not be opened. ", left)
	}
	m.finish(ctx, w, text+Count(m.plan.Misplaced, "stack")+" out of place. Nothing has moved yet.")
}

func (m *Organizer) nearest(eye mgl32.Vec3, want func(*orgContainer) bool) *orgContainer {
	best, dist := (*orgContainer)(nil), math.Inf(1)
	for _, c := range m.saved.Containers {
		if d := c.distance(eye); want(c) && d < dist {
			best, dist = c, d
		}
	}
	return best
}

// containers is the storage as the planner sees it.
func (m *Organizer) containers() []organize.Container {
	var out []organize.Container
	for _, c := range m.saved.Containers {
		rule := m.ruleOf(m.saved.Area.Dimension, c)
		if c.Skip != "" || c.Slots == nil {
			rule = organize.Rule{Mode: "ignore"}
		}
		out = append(out, organize.Container{ID: c.ID, Kind: c.Kind, Pos: [3]int32(c.Pos), Slots: c.Slots, Rule: rule})
	}
	return out
}

// replan decides anew what every container should hold. What the job carries counts as items that lie in
// a chest to be emptied, so it gets a place too.
func (m *Organizer) replan(w *World) {
	cs := m.containers()
	origin := [3]int32{}
	if a := m.saved.Area; a != nil {
		origin = a.Min
	}
	if j := m.job; j != nil && len(j.cargo) > 0 {
		var cargo []organize.Item
		for _, it := range j.cargo {
			cargo = append(cargo, it)
		}
		cs = append(cs, organize.Container{ID: "cargo", Kind: "chest", Pos: origin, Slots: cargo, Rule: organize.Rule{Mode: "take"}})
	}
	plan := organize.PlanStorage(cs, organize.Options{Shulkers: m.pack.Value, KeepLayout: m.keep.Value, Origin: origin})
	m.plan, m.last = &plan, nil
}

// ownCargo takes slots whose content the job did not put there off the list of slots it may empty: the
// player picked something up, or put something there while the job was paused.
func (m *Organizer) ownCargo(w *World) {
	j := m.job
	j.free = slices.DeleteFunc(j.free, func(i int) bool {
		now, mine := m.item(w, w.Inventory[i]), j.cargo[i]
		if now.Count == 0 {
			delete(j.cargo, i)
			return false
		}
		if mine.Count > 0 && now.Key == mine.Key {
			return false
		}
		delete(j.cargo, i)
		m.note("You picked up %s: it stays with you.", plainName(now.Name))
		return true
	})
	for i, it := range m.inventory(w) { // slots that have become empty can carry things too
		if i >= 9 && it.Count == 0 && !it.Fixed && !slices.Contains(j.free, i) {
			j.free = append(j.free, i)
		}
	}
}

// runStep carries out the plan, one container after the other.
func (m *Organizer) runStep(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	j := m.job
	if j.box != nil {
		m.boxStep(ctx, w, p)
		return
	}
	if j.haul == nil {
		if m.leftoverBox(w) {
			return
		}
		m.ownCargo(w)
		if len(j.free) == 0 {
			m.halt(ctx, w, "your inventory is full; free at least one slot")
			return
		}
		if len(j.cargo) == 0 && m.nextUnpack(w) {
			return
		}
		if m.plan == nil {
			if j.replans++; j.replans > 2*len(m.saved.Containers)+50 {
				j.gaveUp = true
				m.finish(ctx, w, "Stopped: somebody else keeps changing the chests.")
				return
			}
			m.replan(w)
		}
		h := organize.NextHaul(m.containers(), *m.plan, m.inventory(w), j.free, orgCell(p.Position))
		if h.GaveUp {
			j.gaveUp = true
			m.finish(ctx, w, h.Note+" It made "+Count(j.moved, "move")+".")
			return
		}
		if h.Note != "" {
			m.note("%s", h.Note)
		}
		if h.Done {
			if len(j.cargo) == 0 && m.nextPack(w) {
				return
			}
			text := fmt.Sprintf("The storage is sorted: %s.", Count(j.moved, "move"))
			if len(j.cargo) > 0 {
				text += " Some items found no room and are in your inventory."
			}
			m.finish(ctx, w, text)
			return
		}
		j.haul = &h
	}
	h := j.haul
	c := m.byID(cmp.Or(h.To, h.From))
	if c == nil {
		m.plan, j.haul = nil, nil
		return
	}
	m.activity = "Taking things out of " + c.label()
	if h.To != "" {
		m.activity = "Putting things into " + c.label()
	}
	switch m.visit(ctx, w, p, c, func() []organize.Move {
		return j.once(func() []organize.Move { return append(slices.Clone(h.Put), h.Take...) })
	}) {
	case orgBusy:
		return
	case orgSkipped, orgChanged:
		m.plan = nil
	}
	j.haul = nil
}

// once gives moves that hold only for the first look at a container: after them it is planned anew.
func (j *orgJob) once(moves func() []organize.Move) []organize.Move {
	if j.rounds > 1 {
		return nil
	}
	return moves()
}
