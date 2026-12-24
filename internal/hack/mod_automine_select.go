package hack

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Choosing blocks for Auto Mine: by looking, by tapping, or from the launcher.

const (
	autoMineLookRange = 32
	autoMineOreRange  = 48
	autoMineVeinMax   = 64
)

// walkRay calls visit for every block cell a look from eye passes through, nearest first, until visit
// returns false or the ray is longer than reach. The cell the eye is in comes first.
func walkRay(eye, dir mgl32.Vec3, reach float64, visit func(miner.Pos) bool) {
	var cell, velocity [3]int32
	var next, stride [3]float64
	for i := range cell {
		cell[i] = int32(math.Floor(float64(eye[i])))
		d := float64(dir[i])
		switch {
		case d > 1e-6:
			velocity[i], next[i], stride[i] = 1, (float64(cell[i]+1)-float64(eye[i]))/d, 1/d
		case d < -1e-6:
			velocity[i], next[i], stride[i] = -1, (float64(cell[i])-float64(eye[i]))/d, -1/d
		default:
			next[i] = math.Inf(1)
		}
	}
	for visit(miner.Pos{X: cell[0], Y: cell[1], Z: cell[2]}) {
		t := min(next[0], next[1], next[2])
		if t > reach {
			return
		}
		for i := range cell {
			if next[i] == t {
				cell[i] += velocity[i]
				next[i] += stride[i]
			}
		}
	}
}

// lookedAt returns the block under the crosshair, or with throughWalls the first ore behind it.
func lookedAt(w *World, reach float64, throughWalls bool) (pos miner.Pos, name string, found bool) {
	first := true
	walkRay(w.Self.Pos, LookVector(w.Self.Yaw, w.Self.Pitch), reach, func(p miner.Pos) bool {
		if first { // the head is in this cell
			first = false
			return true
		}
		n, ok := w.Block(p.X, p.Y, p.Z)
		if !ok {
			return throughWalls
		}
		switch miner.Classify(n) {
		case miner.Air, miner.Unknown, miner.Water, miner.Lava:
			return true
		}
		if throughWalls && !autoMineIsOre(n) {
			return true
		}
		pos, name, found = p, n, true
		return false
	})
	return pos, name, found
}

func (m *AutoMine) Commands() []string { return []string{".mark"} }

// HandleCommand runs one action from a hotkey, a macro or the launcher.
func (m *AutoMine) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	action := "look"
	if len(args) > 0 {
		action, args = strings.ToLower(args[0]), args[1:]
	}
	switch action {
	case "start", "stop":
		if err := m.mgr.setEnabledLocked(m, action == "start", true); err != nil {
			return err
		}
		if m.Enabled() && !m.active() {
			return ctx.Say("Auto Mine is on. Choose blocks and it mines them when you come near.")
		}
		return nil
	case "look", "vein":
		pos, name, ok := lookedAt(w, autoMineLookRange, false)
		if !ok {
			return ctx.Say("Auto Mine: look at a block within 32 blocks first.")
		}
		if action == "vein" {
			return m.markVein(ctx, w, pos, name)
		}
		return m.toggleMark(ctx, w, pos)
	case "ore":
		pos, _, ok := lookedAt(w, autoMineOreRange, true)
		if !ok {
			return ctx.Say("Auto Mine: no ore within 48 blocks where you look.")
		}
		if m.marks[autoMineKey{w.Self.Dimension, pos}] != nil {
			return ctx.Say(fmt.Sprintf("Auto Mine: the ore at %d %d %d is marked already.", pos.X, pos.Y, pos.Z))
		}
		return m.toggleMark(ctx, w, pos)
	case "at", "remove":
		pos, err := parseBlockPos(args)
		if err != nil {
			return ctx.Say("Auto Mine: " + err.Error())
		}
		if action == "at" {
			return m.addMark(ctx, w, pos)
		}
		k := autoMineKey{w.Self.Dimension, pos}
		if m.marks[k] == nil {
			return ctx.Say(fmt.Sprintf("Auto Mine: nothing is marked at %d %d %d.", pos.X, pos.Y, pos.Z))
		}
		m.dropMark(k)
		m.save()
		return ctx.Say(fmt.Sprintf("Auto Mine: unmarked %d %d %d.", pos.X, pos.Y, pos.Z))
	case "type":
		return m.typeAction(ctx, w, args)
	case "tap":
		m.tapping = !m.tapping
		if len(args) > 0 {
			m.tapping = strings.EqualFold(args[0], "on")
		}
		if m.tapping {
			return ctx.Say("Auto Mine: tap (don't hold) the blocks you want mined. Tap one again to unmark it.")
		}
		return ctx.Say("Auto Mine: tapping no longer marks blocks.")
	case "undo":
		var last autoMineKey
		best := 0
		for k, mk := range m.marks {
			if mk.seq > best {
				last, best = k, mk.seq
			}
		}
		if best == 0 {
			return ctx.Say("Auto Mine: nothing is marked.")
		}
		m.dropMark(last)
		m.save()
		return ctx.Say(fmt.Sprintf("Auto Mine: unmarked %d %d %d.", last.Pos.X, last.Pos.Y, last.Pos.Z))
	case "clear":
		n := len(m.marks)
		clear(m.marks)
		m.save()
		return ctx.Say("Auto Mine: " + Count(n, "mark") + " removed.")
	}
	return ctx.Say("Auto Mine: unknown action " + action + ".")
}

func parseBlockPos(args []string) (miner.Pos, error) {
	if len(args) != 3 {
		return miner.Pos{}, fmt.Errorf("give X, Y and Z")
	}
	var c [3]int32
	for i, s := range args {
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return miner.Pos{}, fmt.Errorf("X, Y and Z must be whole numbers")
		}
		c[i] = int32(n)
	}
	return miner.Pos{X: c[0], Y: c[1], Z: c[2]}, nil
}

func (m *AutoMine) toggleMark(ctx Ctx, w *World, p miner.Pos) error {
	k := autoMineKey{w.Self.Dimension, p}
	if m.marks[k] != nil {
		m.dropMark(k)
		m.save()
		return ctx.Say(fmt.Sprintf("Auto Mine: unmarked %d %d %d.", p.X, p.Y, p.Z))
	}
	return m.addMark(ctx, w, p)
}

func (m *AutoMine) addMark(ctx Ctx, w *World, p miner.Pos) error {
	name, ok := w.Block(p.X, p.Y, p.Z)
	if !ok {
		return ctx.Say(fmt.Sprintf("Auto Mine: %d %d %d is not loaded; go closer first.", p.X, p.Y, p.Z))
	}
	if why := m.tryMark(w, p, name); why != "" {
		return ctx.Say("Auto Mine: " + why + ".")
	}
	m.save()
	return ctx.Say(fmt.Sprintf("Auto Mine: marked %s at %d %d %d (%s).%s",
		plainName(name), p.X, p.Y, p.Z, Count(len(m.marks), "mark"), m.startForPick()))
}

// tryMark marks one block, or says why not.
func (m *AutoMine) tryMark(w *World, p miner.Pos, name string) string {
	if why := autoMineRefusal(name); why != "" {
		return why
	}
	if len(m.marks) >= autoMineMaxMarks {
		return fmt.Sprintf("%d blocks are marked already, the most there can be", autoMineMaxMarks)
	}
	m.seq++
	m.marks[autoMineKey{w.Self.Dimension, p}] = &autoMineMark{kind: autoMineKind(name), seq: m.seq}
	delete(m.cells, p)
	m.nextScan = 0
	return ""
}

// startForPick switches the module on for a new pick, unless the player switched it off themselves, and
// returns what to add to the reply.
func (m *AutoMine) startForPick() string {
	if m.Enabled() || m.mgr == nil {
		return ""
	}
	if m.stopped {
		return " Auto Mine is off, so it waits until you start it."
	}
	_ = m.mgr.setEnabledLocked(m, true, false) // a failure is said in chat
	return ""
}

func (m *AutoMine) markVein(ctx Ctx, w *World, from miner.Pos, name string) error {
	if why := autoMineRefusal(name); why != "" {
		return ctx.Say("Auto Mine: " + why + ".")
	}
	kind := autoMineKind(name)
	seen := map[miner.Pos]bool{from: true}
	queue := []miner.Pos{from}
	added, why := 0, ""
	for n := 0; n < len(queue) && n < autoMineVeinMax && why == ""; n++ {
		p := queue[n]
		if m.marks[autoMineKey{w.Self.Dimension, p}] == nil {
			if why = m.tryMark(w, p, name); why == "" {
				added++
			}
		}
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for dz := int32(-1); dz <= 1; dz++ {
					nb := miner.Pos{X: p.X + dx, Y: p.Y + dy, Z: p.Z + dz}
					if seen[nb] {
						continue
					}
					seen[nb] = true
					if nbName, ok := w.Block(nb.X, nb.Y, nb.Z); ok && autoMineKind(nbName) == kind {
						queue = append(queue, nb)
					}
				}
			}
		}
	}
	m.save()
	if added == 0 && why != "" {
		return ctx.Say("Auto Mine: " + why + ".")
	}
	return ctx.Say(fmt.Sprintf("Auto Mine: marked %s of %s.%s", Count(added, "block"), plainName(kind), m.startForPick()))
}

// typeAction adds or removes a kind of block: "look" takes the one looked at, "add"/"remove" name it.
func (m *AutoMine) typeAction(ctx Ctx, w *World, args []string) error {
	remove := len(args) > 1 && strings.EqualFold(args[0], "remove")
	var name string
	switch {
	case len(args) == 0 || strings.EqualFold(args[0], "look"):
		_, looked, ok := lookedAt(w, autoMineLookRange, false)
		if !ok {
			return ctx.Say("Auto Mine: look at a block within 32 blocks first.")
		}
		name = looked
	case remove || strings.EqualFold(args[0], "add"):
		name = strings.Join(args[1:], "_")
	}
	kind := autoMineKind(name)
	set := m.typeSet()
	if remove {
		if !set[kind] {
			return ctx.Say("Auto Mine: " + plainName(kind) + " is not on the list.")
		}
		delete(set, kind)
	} else {
		if len(xray.ResolveBlockHashes(kind)) == 0 {
			return ctx.Say(fmt.Sprintf("Auto Mine: there is no block called %q.", plainName(kind)))
		}
		if why := autoMineRefusal(kind); why != "" {
			return ctx.Say("Auto Mine: " + why + ".")
		}
		if set[kind] {
			return ctx.Say("Auto Mine: " + plainName(kind) + " is on the list already.")
		}
		set[kind] = true
	}
	kinds := make([]string, 0, len(set))
	for k := range set {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	m.types.Value = strings.Join(kinds, ",")
	m.nextScan = 0
	if remove {
		return ctx.Say("Auto Mine: no longer mines every " + plainName(kind) + ".")
	}
	return ctx.Say("Auto Mine: mines every " + plainName(kind) + " you come near." + m.startForPick())
}

// observeClientPacket marks the blocks the player taps while tapping is on. The Manager also calls it while
// the module is off; it never changes the packet.
func (m *AutoMine) observeClientPacket(ctx Ctx, w *World, pk packet.Packet) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !m.tapping || w == nil || ctx == nil || w.Self.isSyntheticBreak(p.Tick) {
		return
	}
	actions, _ := p.BlockActions.Value()
	for _, act := range actions {
		if act.Action != protocol.PlayerActionStartBreak {
			continue
		}
		pos := miner.Pos{X: act.BlockPos[0], Y: act.BlockPos[1], Z: act.BlockPos[2]}
		if pos == m.lastTap && p.Tick-m.tapTick < 5 {
			continue // one press reported twice
		}
		m.lastTap, m.tapTick = pos, p.Tick
		_ = m.toggleMark(ctx, w, pos)
	}
}
