package hack

import (
	"fmt"
	"slices"
	"strings"

	"mcproxy/internal/organize"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// around lists the containers near the player, nearest first. Those of the storage area come with what is
// known about them.
func (m *Organizer) around(w *World, eye mgl32.Vec3) []*orgContainer {
	far := max(float64(m.distance.Value), maxBlockReach+1)
	out := []*orgContainer{}
	for _, c := range m.find(w, eye, float32(far)+1, func(pos protocol.BlockPos) bool { return blockCenterDist(eye, pos) <= far }) {
		if m.saved.Area != nil && m.saved.Area.Dimension == w.Self.Dimension {
			if known := m.known(c.Pos); known != nil {
				c = known
			}
		}
		if c.Kind != "ender" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// nearMoves is what a container with these slots would take from the player, or give.
func (m *Organizer) nearMoves(w *World, c *orgContainer, slots []organize.Item) []organize.Move {
	rule, inv := m.ruleOf(w.Self.Dimension, c), m.inventory(w)
	if rule.Mode == "ignore" {
		return nil
	}
	if m.job.kind == "restock" {
		return organize.Restock(inv, slots, m.saved.Kit)
	}
	return organize.Deposit(orgFit(inv, c.Kind == "shulker"), slots, rule, m.kept())
}

// nearLeft lists what is still to be put away, or still missing from the kit.
func (m *Organizer) nearLeft(w *World) []string {
	inv := m.inventory(w)
	var left []string
	if m.job.kind == "unload" {
		for _, mv := range organize.Deposit(inv, make([]organize.Item, doubleChestSlots), organize.Rule{Mode: "overflow"}, m.kept()) {
			left = append(left, plainName(inv[mv.From.Slot].Name))
		}
	} else {
		have := map[string]int{}
		for _, it := range inv {
			have[it.Name] += it.Count
		}
		for name, n := range m.saved.Kit {
			if have[name] < n {
				left = append(left, fmt.Sprintf("%d %s", n-have[name], plainName(name)))
			}
		}
	}
	slices.Sort(left)
	return slices.Compact(left)
}

// nearNext picks the next container: those known to help, then those nobody has looked into, then the
// ones for what fits nowhere else.
func (m *Organizer) nearNext(w *World) *orgContainer {
	var best *orgContainer
	bestRank := 9
	for _, c := range m.job.near {
		mode := m.ruleOf(w.Self.Dimension, c).Mode
		if m.job.looked[c] || c.Skip != "" && c.Slots == nil || mode == "ignore" || mode == "take" && m.job.kind == "unload" {
			continue
		}
		rank := 0
		if c.Slots == nil {
			rank = 1
		} else if len(m.nearMoves(w, c, c.Slots)) == 0 {
			continue
		}
		if mode == "overflow" && m.job.kind == "unload" {
			rank = 2
		}
		if rank < bestRank {
			best, bestRank = c, rank
		}
	}
	return best
}

// nearStep puts things away into the containers around the player, or fetches the kit from them.
func (m *Organizer) nearStep(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	j := m.job
	if j.near == nil {
		j.near, j.stay = m.around(w, p.Position), m.distance.Value == 0
	}
	c := j.at
	if c == nil {
		left := m.nearLeft(w)
		if len(left) > 0 {
			c = m.nearNext(w)
		}
		if c == nil {
			m.nearDone(ctx, w, left)
			return
		}
	}
	m.activity = "Putting things into " + c.label()
	if j.kind == "restock" {
		m.activity = "Fetching your kit from " + c.label()
	}
	before := j.moved
	result := m.visit(ctx, w, p, c, func() []organize.Move { return m.nearMoves(w, c, m.box(w)) })
	if j.moved > before || result == orgChanged {
		m.plan = nil // it was made for other contents
	}
	switch result {
	case orgServed:
		if m.known(c.Pos) == nil {
			j.near = m.pair(w, j.near, c)
		}
		j.looked[c] = true
	case orgSkipped:
		j.looked[c] = true
	}
}

func (m *Organizer) nearDone(ctx Ctx, w *World, left []string) {
	j := m.job
	if j.kind == "unload" && m.junk.Value && len(m.junkMoves(w, m.inventory(w))) > 0 {
		if m.win.phase != orgClosed {
			m.closeWindow(ctx, w)
			return
		}
		j.kind = "drop_junk"
		j.fresh()
		return
	}
	if m.plan == nil && m.saved.Scanned && m.paused == nil {
		m.replan(w)
	}
	text := map[string]string{"unload": "Your things are put away.", "restock": "You have your kit."}[j.kind]
	if len(left) > 0 {
		more := ""
		if len(left) > 5 {
			more = fmt.Sprintf(" and %d more", len(left)-5)
			left = left[:5]
		}
		text = map[string]string{"unload": "Found no chest for: ", "restock": "Still missing: "}[j.kind] + strings.Join(left, ", ") + more + "."
	}
	m.finish(ctx, w, text)
}
