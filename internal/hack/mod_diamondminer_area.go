package hack

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Area mining: the player taps two corner blocks (or types them), then the miner clears every
// breakable block in that box. It reuses the ore planner by treating box blocks as "ores", works
// top-down (the planner tunnels to the highest two layers left, and everything in reach at or above
// the feet is broken from where the player stands) so it never undermines itself or leaves blocks
// out of reach overhead. Blocks the miner refuses anyway (next to lava/water, under gravel, player
// builds and containers, bedrock) are left and reported.

const (
	minerAreaMaxVolume   = 100_000
	minerAreaRescanTicks = 600 // 30 s: catch gravel that fell in and chunks that loaded since
	minerAreaReachTries  = 4   // reach-break attempts per cell before it is left for the planner
	minerAreaFarDist     = 1 << 16
)

type minerArea struct {
	set       bool // min/max are valid
	min, max  miner.Pos
	dim       int32
	selecting int // corners still to tap: 2, 1 or 0
	corner    miner.Pos
	cornerDim int32
	active    bool // the current run mines the area instead of diamonds

	tries          map[miner.Pos]int
	lastScan       uint64
	left, unloaded int
}

func (a *minerArea) contains(p miner.Pos) bool {
	return a.set && p.X >= a.min.X && p.X <= a.max.X && p.Y >= a.min.Y && p.Y <= a.max.Y && p.Z >= a.min.Z && p.Z <= a.max.Z
}

func (a *minerArea) volume() int {
	return int(a.max.X-a.min.X+1) * int(a.max.Y-a.min.Y+1) * int(a.max.Z-a.min.Z+1)
}

func (a *minerArea) setCorners(p, q miner.Pos, dim int32) {
	a.set, a.dim = true, dim
	a.min = miner.Pos{X: min(p.X, q.X), Y: min(p.Y, q.Y), Z: min(p.Z, q.Z)}
	a.max = miner.Pos{X: max(p.X, q.X), Y: max(p.Y, q.Y), Z: max(p.Z, q.Z)}
}

func (a *minerArea) size() string {
	return fmt.Sprintf("%d×%d×%d", a.max.X-a.min.X+1, a.max.Y-a.min.Y+1, a.max.Z-a.min.Z+1)
}

// minerAreaBreakable is a block the area miner should remove: anything the tunnel planner may dig.
func minerAreaBreakable(name string) bool {
	switch miner.Classify(name) {
	case miner.Solid, miner.Ore, miner.Falling:
		return true
	}
	return false
}

// areaCount counts the box's breakable and unloaded cells in the current world.
func areaCount(w *World, a *minerArea, each func(miner.Pos)) (blocks, unloaded int) {
	for x := a.min.X; x <= a.max.X; x++ {
		for y := a.min.Y; y <= a.max.Y; y++ {
			for z := a.min.Z; z <= a.max.Z; z++ {
				name, ok := w.Block(x, y, z)
				if !ok {
					unloaded++
					continue
				}
				if minerAreaBreakable(name) {
					blocks++
					if each != nil {
						each(miner.Pos{X: x, Y: y, Z: z})
					}
				}
			}
		}
	}
	return blocks, unloaded
}

const minerAreaUsage = "Usage: .miner area select | pos1 <x y z> | pos2 <x y z> | start | clear"

func (m *DiamondMiner) areaCommand(ctx Ctx, w *World, args []string) error {
	a := &m.area
	if len(args) == 0 {
		return ctx.Say(m.areaStatus(w) + "\n" + minerAreaUsage)
	}
	switch strings.ToLower(args[0]) {
	case "select":
		a.selecting = 2
		return ctx.Say("Area: tap (don't hold) the first corner block.")
	case "pos1", "pos2":
		if len(args) != 4 {
			return ctx.Say("Usage: .miner area " + args[0] + " <x> <y> <z>")
		}
		var c [3]int32
		for i, s := range args[1:] {
			n, err := strconv.ParseInt(s, 10, 32)
			if err != nil {
				return ctx.Say("Area: coordinates must be whole numbers.")
			}
			c[i] = int32(n)
		}
		p := miner.Pos{X: c[0], Y: c[1], Z: c[2]}
		dim := int32(0)
		if w != nil {
			dim = w.Self.Dimension
		}
		if strings.EqualFold(args[0], "pos1") {
			a.set, a.corner, a.cornerDim, a.selecting = false, p, dim, 1
			return ctx.Say(fmt.Sprintf("Area corner 1: %d %d %d. Set pos2 or tap the opposite corner.", p.X, p.Y, p.Z))
		}
		if a.selecting != 1 {
			return ctx.Say("Area: set pos1 first.")
		}
		return m.finishSelection(ctx, w, p)
	case "start":
		if !a.set {
			return ctx.Say("Area: no area selected (use .miner area select).")
		}
		if v := a.volume(); v > minerAreaMaxVolume {
			return ctx.Say(fmt.Sprintf("Area: %s is %d cells; the limit is %d. Pick a smaller box.", a.size(), v, minerAreaMaxVolume))
		}
		if w != nil && w.Self.Dimension != a.dim {
			return ctx.Say("Area: you are in a different dimension from the selected area.")
		}
		if m.probe != nil {
			m.abortProbe(ctx, w, "replaced by area")
		}
		a.selecting = 0
		if !m.Enabled() {
			m.setEnabled(true)
		}
		if err := m.OnEnable(ctx, w); err != nil {
			return err
		}
		a.active = true
		a.tries = map[miner.Pos]int{}
		return ctx.Say(fmt.Sprintf("DiamondMiner: mining area %s, top layer first.", a.size()))
	case "clear":
		if a.active && m.Enabled() {
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
		}
		m.area = minerArea{}
		return ctx.Say("Area cleared.")
	}
	return ctx.Say(minerAreaUsage)
}

func (m *DiamondMiner) areaStatus(w *World) string {
	a := &m.area
	switch {
	case a.selecting == 2:
		return "Area: waiting for the first corner tap."
	case a.selecting == 1:
		return fmt.Sprintf("Area: corner 1 at %d %d %d, waiting for the opposite corner.", a.corner.X, a.corner.Y, a.corner.Z)
	case !a.set:
		return "Area: none selected."
	}
	line := fmt.Sprintf("Area %s from %d %d %d to %d %d %d", a.size(), a.min.X, a.min.Y, a.min.Z, a.max.X, a.max.Y, a.max.Z)
	if a.active && m.Enabled() && m.state != minerStateHalted {
		return line + fmt.Sprintf(": mining, %d blocks left, %d mined", a.left, m.blocksBroken)
	}
	if w != nil && w.Self.Dimension == a.dim && a.volume() <= minerAreaMaxVolume {
		blocks, unloaded := areaCount(w, a, nil)
		line += fmt.Sprintf(": %d blocks to mine", blocks)
		if unloaded > 0 {
			line += fmt.Sprintf(" (+%d cells not loaded)", unloaded)
		}
	}
	return line
}

func (m *DiamondMiner) finishSelection(ctx Ctx, w *World, p miner.Pos) error {
	a := &m.area
	dim := a.cornerDim
	if w != nil {
		dim = w.Self.Dimension
	}
	if dim != a.cornerDim {
		a.selecting = 2
		return ctx.Say("Area: the corners are in different dimensions; tap the first corner again.")
	}
	a.setCorners(a.corner, p, dim)
	a.selecting = 0
	if v := a.volume(); v > minerAreaMaxVolume {
		return ctx.Say(fmt.Sprintf("Area %s is %d cells; the limit is %d. Select a smaller box.", a.size(), v, minerAreaMaxVolume))
	}
	return ctx.Say(m.areaStatus(w) + ". Say .miner area start to mine it.")
}

// observeClientPacket records corner taps while an area selection is open. It also runs while the
// miner is disabled (Manager passive hook) and never changes or drops the packet.
func (m *DiamondMiner) observeClientPacket(ctx Ctx, w *World, pk packet.Packet) {
	if m.area.selecting == 0 || w == nil {
		return
	}
	var taps []protocol.BlockPos
	switch p := pk.(type) {
	case *packet.PlayerAction:
		if p.ActionType == protocol.PlayerActionStartBreak {
			taps = append(taps, p.BlockPosition)
		}
	case *packet.PlayerAuthInput:
		if w.Self.isSyntheticBreak(p.Tick) {
			return
		}
		if actions, ok := p.BlockActions.Value(); ok {
			for _, act := range actions {
				if act.Action == protocol.PlayerActionStartBreak {
					taps = append(taps, act.BlockPos)
				}
			}
		}
	}
	for _, bp := range taps {
		pos := miner.Pos{X: bp.X(), Y: bp.Y(), Z: bp.Z()}
		a := &m.area
		switch a.selecting {
		case 2:
			a.set, a.corner, a.cornerDim, a.selecting = false, pos, w.Self.Dimension, 1
			if ctx != nil {
				_ = ctx.Say(fmt.Sprintf("Area corner 1: %d %d %d. Now tap the opposite corner.", pos.X, pos.Y, pos.Z))
			}
		case 1:
			if pos == a.corner {
				continue // the same block tapped again (or one press reported twice)
			}
			if ctx != nil {
				_ = m.finishSelection(ctx, w, pos)
			} else {
				m.area.setCorners(a.corner, pos, w.Self.Dimension)
				m.area.selecting = 0
			}
		}
	}
}

// scanArea indexes the box's breakable blocks as mining targets.
func (m *DiamondMiner) scanArea(w *World) {
	a := &m.area
	m.ores = miner.OreIndex{}
	_, a.unloaded = areaCount(w, a, func(p miner.Pos) { m.ores.Add(p) })
	a.left = m.ores.Len()
	a.lastScan = m.tickCount
}

func (m *DiamondMiner) areaTargetFailed(p miner.Pos) bool {
	f := m.targetFails[p]
	return f.count >= minerMaxTargetFails && f.expires > m.tickCount
}

// areaCandidates returns planner targets in the top two layers left, nearest first.
func (m *DiamondMiner) areaCandidates(w *World, feet miner.Pos) []miner.Pos {
	for {
		top, ok := m.ores.MaxY(m.areaTargetFailed)
		if !ok {
			return nil
		}
		raw := m.ores.Nearest(feet, minerMaxOreGoals*2, minerAreaFarDist, func(p miner.Pos) bool {
			return p.Y < top-1 || m.areaTargetFailed(p)
		})
		out := make([]miner.Pos, 0, minerMaxOreGoals)
		for _, p := range raw {
			if name, ok := w.Block(p.X, p.Y, p.Z); ok && !minerAreaBreakable(name) {
				m.ores.Remove(p) // already gone
				continue
			}
			out = append(out, p)
			if len(out) == minerMaxOreGoals {
				break
			}
		}
		if len(out) > 0 || len(raw) == 0 {
			return out
		}
	}
}

// enqueueAreaReach queues every box block within reach at or above the feet, top first, so the
// player clears what it can from where it stands. Cells below the feet wait for the planner, which
// steps down onto them; the floor is never dug from the side.
func (m *DiamondMiner) enqueueAreaReach(w *World, feet miner.Pos, eye mgl32.Vec3) {
	a := &m.area
	r := int32(math.Ceil(maxBlockReach))
	var cells []miner.Pos
	for x := feet.X - r; x <= feet.X+r; x++ {
		for y := feet.Y; y <= feet.Y+r+1; y++ {
			for z := feet.Z - r; z <= feet.Z+r; z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				if !a.contains(p) || a.tries[p] >= minerAreaReachTries || slices.Contains(m.shellQueue, p) {
					continue
				}
				if blockCenterDist(eye, protocol.BlockPos{x, y, z}) > maxBlockReach {
					continue
				}
				if name, ok := w.Block(x, y, z); !ok || !minerAreaBreakable(name) || !safeToDigLive(w, p) {
					continue
				}
				cells = append(cells, p)
			}
		}
	}
	slices.SortFunc(cells, func(p, q miner.Pos) int {
		if c := cmp.Compare(q.Y, p.Y); c != 0 {
			return c
		}
		return cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q))
	})
	for _, p := range cells {
		a.tries[p]++
	}
	m.shellQueue = append(m.shellQueue, cells...)
}

func minerAreaDist2(eye mgl32.Vec3, p miner.Pos) float32 {
	d := mgl32.Vec3{float32(p.X) + 0.5, float32(p.Y) + 0.5, float32(p.Z) + 0.5}.Sub(eye)
	return d.Dot(d)
}

// areaShellOK reports whether a queued area cell may still be broken from feet.
func (m *DiamondMiner) areaShellOK(feet, p miner.Pos, name string) bool {
	return m.area.contains(p) && p.Y >= feet.Y && minerAreaBreakable(name)
}

// areaPlan picks the next area work when the miner is idle. It returns false once nothing is left.
func (m *DiamondMiner) areaPlan(ctx Ctx, w *World) bool {
	feet := selfFeetPos(w)
	if w.Self.Dimension != m.area.dim {
		m.halt(ctx, w, "left the area's dimension")
		return true
	}
	if m.enqueueAreaReach(w, feet, w.Self.Pos); len(m.shellQueue) > 0 {
		m.state = minerStateMining
		return true
	}
	if ores := m.areaCandidates(w, feet); len(ores) > 0 {
		m.state = minerStateMining
		m.requestOrePlan(ctx, w, feet, ores)
		return true
	}
	if m.tickCount-m.area.lastScan > minerScanIntervalTicks/2 {
		m.hasScanned = false // confirm with a fresh scan before calling the area done
		return true
	}
	return false
}

func (m *DiamondMiner) finishArea(ctx Ctx, w *World) {
	a := &m.area
	left := m.ores.Len()
	a.left = left
	switch {
	case left == 0 && a.unloaded == 0:
		m.halt(ctx, w, fmt.Sprintf("area cleared (%d blocks mined)", m.blocksBroken))
	case left == 0:
		m.halt(ctx, w, fmt.Sprintf("area done as far as loaded: %d cells were not loaded; walk closer and run .miner area start again", a.unloaded))
	default:
		m.halt(ctx, w, fmt.Sprintf("area done: %d blocks left that are unsafe or unreachable (next to lava/water, under gravel, or out of reach)", left))
	}
}
