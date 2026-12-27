package hack

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Area mining: the player taps two corner blocks (or sets pos1/pos2 or selects the current chunk),
// chooses a mining method, and the miner clears every breakable block in that box. It reuses the
// dig-aware A* ore planner and reach breaker while keeping all survival safety guards active
// (lava/water, falling blocks overhead, containers/player builds, bedrock).
//
// Supported methods:
//   - top       (top to bottom): clears the highest two layers left, stepping down layer by layer.
//   - side      (side to side):  sweeps vertical 2-wide slices across the box's longer horizontal axis.
//   - nearest   (nearest first): always targets the closest remaining block inside the box.
//   - bottom    (bottom to top): clears the lowest two layers first to carve a flat floor, then reaches up.
//   - perimeter (outside in):    clears outer rings around the box border first, stepping inward.
//
// side, bottom and perimeter finish the box in steps of minerAreaStepHeight layers from the top: a slice,
// floor or ring dug all the way down in a taller box leaves blocks floating out of reach.

const (
	minerAreaMaxVolume    = 100_000
	minerAreaRescanTicks  = 600 // 30 s: catch gravel that fell in and chunks that loaded since
	minerAreaReachTries   = 6   // failed reach-break attempts per cell before leaving it to the planner
	minerAreaFarDist      = 1 << 16
	minerAreaStartReach   = 4.25 // start reach breaks with 0.25-block margin inside maxBlockReach (4.5)
	minerAreaStepHeight   = 4    // layers reachable from the floor below them
	minerAreaLoadWait     = 200  // ticks to wait for the box's chunks before calling it done
	minerAreaConfirmTicks = 6    // ticks to wait for UpdateBlock before re-queuing an unconfirmed break

	areaModeTop       = "top"
	areaModeSide      = "side"
	areaModeNearest   = "nearest"
	areaModeBottom    = "bottom"
	areaModePerimeter = "perimeter"

	areaWorldMinY = -63
	areaWorldMaxY = 319
)

func normalizeAreaMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "top", "top-down", "topdown", "top_down", "layers", "quarry":
		return areaModeTop, true
	case "side", "side-to-side", "sidetoside", "side_to_side", "sweep", "horizontal", "slice":
		return areaModeSide, true
	case "nearest", "near", "closest", "greedy":
		return areaModeNearest, true
	case "bottom", "bottom-up", "bottomup", "bottom_up", "floor":
		return areaModeBottom, true
	case "perimeter", "outside", "outside-in", "outside_in", "ring", "rings", "spiral":
		return areaModePerimeter, true
	default:
		return "", false
	}
}

func areaModeLabel(mode string) string {
	switch mode {
	case areaModeSide:
		return "side to side"
	case areaModeNearest:
		return "nearest first"
	case areaModeBottom:
		return "bottom to top"
	case areaModePerimeter:
		return "outside in"
	default:
		return "top to bottom"
	}
}

type minerArea struct {
	set       bool // min/max are valid
	min, max  miner.Pos
	dim       int32
	selecting int // corners still to tap: 2, 1 or 0
	corner    miner.Pos
	cornerDim int32
	active    bool // the current run mines the area instead of diamonds

	sweepAxis int   // 0 = X, 2 = Z (used by "side" mode)
	sweepDir  int32 // +1 (min->max) or -1 (max->min)

	tries          map[miner.Pos]int
	pending        map[miner.Pos]uint64 // pos -> tick PredictDestroyBlock was sent, awaiting server confirm
	retryPass      int
	startTick      uint64
	lastScan       uint64
	left, unloaded int
	fill           areaFillState
	climb          areaClimb
}

func (a *minerArea) contains(p miner.Pos) bool {
	return a.set && p.X >= a.min.X && p.X <= a.max.X && p.Y >= a.min.Y && p.Y <= a.max.Y && p.Z >= a.min.Z && p.Z <= a.max.Z
}

func (a *minerArea) volume() int { return boxVolume(a.min, a.max) }

// cornerInWorld reports whether a player can build at p in any dimension.
func cornerInWorld(p miner.Pos) bool {
	const edge = 30_000_000
	return p.X >= -edge && p.X <= edge && p.Z >= -edge && p.Z <= edge && p.Y >= -64 && p.Y <= 320
}

// boxVolume counts the cells from lo to hi. A box outside the world counts as larger than any limit:
// loops over int32 coordinates never end at the largest one.
func boxVolume(lo, hi miner.Pos) int {
	if !cornerInWorld(lo) || !cornerInWorld(hi) {
		return math.MaxInt
	}
	return (int(hi.X) - int(lo.X) + 1) * (int(hi.Y) - int(lo.Y) + 1) * (int(hi.Z) - int(lo.Z) + 1)
}

func (a *minerArea) setCorners(p, q miner.Pos, dim int32) {
	a.set, a.dim = true, dim
	a.min = miner.Pos{X: min(p.X, q.X), Y: min(p.Y, q.Y), Z: min(p.Z, q.Z)}
	a.max = miner.Pos{X: max(p.X, q.X), Y: max(p.Y, q.Y), Z: max(p.Z, q.Z)}
}

func (a *minerArea) size() string {
	return fmt.Sprintf("%d×%d×%d", int(a.max.X)-int(a.min.X)+1, int(a.max.Y)-int(a.min.Y)+1, int(a.max.Z)-int(a.min.Z)+1)
}

// initSweep picks the horizontal sweep axis (longer side) and start end closest to feet.
func (a *minerArea) initSweep(feet miner.Pos) {
	spanX := a.max.X - a.min.X
	spanZ := a.max.Z - a.min.Z
	if spanX >= spanZ {
		a.sweepAxis = 0
		if absInt32(feet.X-a.min.X) <= absInt32(feet.X-a.max.X) {
			a.sweepDir = 1
		} else {
			a.sweepDir = -1
		}
		return
	}
	a.sweepAxis = 2
	if absInt32(feet.Z-a.min.Z) <= absInt32(feet.Z-a.max.Z) {
		a.sweepDir = 1
	} else {
		a.sweepDir = -1
	}
}

func (a *minerArea) sliceIndex(p miner.Pos) int32 {
	if a.sweepAxis == 2 {
		if a.sweepDir < 0 {
			return a.max.Z - p.Z
		}
		return p.Z - a.min.Z
	}
	if a.sweepDir < 0 {
		return a.max.X - p.X
	}
	return p.X - a.min.X
}

func (a *minerArea) ringDepth(p miner.Pos) int32 {
	return min(min(p.X-a.min.X, a.max.X-p.X), min(p.Z-a.min.Z, a.max.Z-p.Z))
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (m *DiamondMiner) currentAreaMode() string {
	if m.areaMode != nil {
		if mode, ok := normalizeAreaMode(m.areaMode.Value); ok {
			return mode
		}
	}
	return areaModeTop
}

// minerAreaBreakable is a block the area miner should remove: anything the tunnel planner may dig.
func minerAreaBreakable(name string) bool {
	switch miner.Classify(name) {
	case miner.Solid, miner.Ore, miner.Falling:
		return blockBreakable(name)
	}
	return false
}

// areaKept counts the blocks Area Mine spares on purpose: storage, furniture and what a base is made of.
func areaKept(w *World, a *minerArea) (n int) {
	for x := a.min.X; x <= a.max.X; x++ {
		for y := a.min.Y; y <= a.max.Y; y++ {
			for z := a.min.Z; z <= a.max.Z; z++ {
				if name, ok := w.Block(x, y, z); ok && miner.Classify(name) == miner.Unbreakable && blockBreakable(name) {
					n++
				}
			}
		}
	}
	return n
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

const (
	minerUsage     = "Diamond Miner: unknown action."
	minerAreaUsage = "Area Mine: unknown action or option."
)

func (m *DiamondMiner) areaCommand(ctx Ctx, w *World, args []string) error {
	a := &m.area
	if len(args) == 0 {
		return ctx.Say(m.areaStatus(w))
	}
	switch strings.ToLower(args[0]) {
	case "status":
		return ctx.Say(m.areaStatus(w))
	case "select":
		a.selecting = 2
		return ctx.Say("Area: tap (don't hold) the first corner block.")
	case "pos1", "pos2":
		var p miner.Pos
		dim := int32(0)
		if w != nil {
			dim = w.Self.Dimension
		}
		switch len(args) {
		case 1:
			if w == nil {
				return ctx.Say("Area: world unavailable; pass <x> <y> <z>.")
			}
			p = selfFeetPos(w)
		case 4:
			var c [3]int32
			for i, s := range args[1:] {
				n, err := strconv.ParseInt(s, 10, 32)
				if err != nil {
					return ctx.Say("Area: coordinates must be whole numbers.")
				}
				c[i] = int32(n)
			}
			p = miner.Pos{X: c[0], Y: c[1], Z: c[2]}
			if !cornerInWorld(p) {
				return ctx.Say("Area: that corner is outside the world.")
			}
		default:
			return ctx.Say("Area: a corner needs X, Y and Z.")
		}
		if strings.EqualFold(args[0], "pos1") {
			a.set, a.corner, a.cornerDim, a.selecting = false, p, dim, 1
			return ctx.Say(fmt.Sprintf("Area corner 1: %d %d %d. Set pos2 or tap the opposite corner.", p.X, p.Y, p.Z))
		}
		if a.selecting != 1 {
			return ctx.Say("Area: set pos1 first.")
		}
		return m.finishSelection(ctx, w, p)
	case "chunk":
		if w == nil {
			return ctx.Say("Area: world unavailable.")
		}
		feet := selfFeetPos(w)
		cx := (feet.X >> 4) << 4
		cz := (feet.Z >> 4) << 4
		yMin := max(int32(areaWorldMinY), feet.Y-15)
		yMax := min(int32(areaWorldMaxY), feet.Y+3)
		switch len(args) {
		case 1:
		case 2:
			depth, err := strconv.ParseInt(args[1], 10, 32)
			if err != nil || depth < 1 {
				return ctx.Say("Area: the chunk needs a depth, or a lowest and a highest Y.")
			}
			yMin = max(int32(areaWorldMinY), feet.Y-int32(depth))
			yMax = min(int32(areaWorldMaxY), feet.Y+3)
		case 3:
			y1, err1 := strconv.ParseInt(args[1], 10, 32)
			y2, err2 := strconv.ParseInt(args[2], 10, 32)
			if err1 != nil || err2 != nil {
				return ctx.Say("Area: chunk Y levels must be whole numbers.")
			}
			yMin = max(int32(areaWorldMinY), min(int32(y1), int32(y2)))
			yMax = min(int32(areaWorldMaxY), max(int32(y1), int32(y2)))
		default:
			return ctx.Say("Area: the chunk needs a depth, or a lowest and a highest Y.")
		}
		a.corner = miner.Pos{X: cx, Y: yMin, Z: cz}
		a.cornerDim = w.Self.Dimension
		return m.finishSelection(ctx, w, miner.Pos{X: cx + 15, Y: yMax, Z: cz + 15})
	case "mode":
		if len(args) < 2 {
			return ctx.Say(fmt.Sprintf("Area method: %s (%s). Options: top, side, nearest, bottom, perimeter.", m.currentAreaMode(), areaModeLabel(m.currentAreaMode())))
		}
		mode, ok := normalizeAreaMode(args[1])
		if !ok {
			return ctx.Say("Area: unknown method. Choose: top, side, nearest, bottom, perimeter.")
		}
		if m.areaMode != nil {
			_ = m.areaMode.Set(mode)
		}
		m.saveAreaState()
		if a.active && w != nil {
			a.initSweep(selfFeetPos(w))
			m.shellQueue = nil
			m.stopPlan(ctx, w)
		}
		return ctx.Say(fmt.Sprintf("Area method set to %s (%s).", mode, areaModeLabel(mode)))
	case "unsafe":
		if len(args) < 2 {
			m.areaUnsafe.Value = !m.areaUnsafe.Value
		} else if err := m.areaUnsafe.Set(args[1]); err != nil {
			return ctx.Say("Area: unsafe is on or off.")
		}
		if m.areaUnsafe.Value {
			clear(m.targetFails)
			clear(m.skipCells)
			a.tries = map[miner.Pos]int{}
			a.retryPass = 0
			return ctx.Say("Area: unsafe mode ON (mines through gravel, water, lava edges, and chunk borders).")
		}
		return ctx.Say("Area: unsafe mode OFF (safe hazard checks restored).")
	case "down":
		return m.areaDownCommand(ctx, w, args[1:])
	case "start":
		if len(args) >= 2 {
			mode, ok := normalizeAreaMode(args[1])
			if !ok {
				return ctx.Say("Area: unknown method. Choose: top, side, nearest, bottom, perimeter.")
			}
			if m.areaMode != nil {
				_ = m.areaMode.Set(mode)
			}
		}
		if !a.set {
			return ctx.Say("Area: no area selected. Choose one in Jobs > Area Mine.")
		}
		if v := a.volume(); v > minerAreaMaxVolume {
			return ctx.Say(fmt.Sprintf("Area: %s is %d cells; the limit is %d. Pick a smaller box.", a.size(), v, minerAreaMaxVolume))
		}
		if w != nil && w.Self.Dimension != a.dim {
			return ctx.Say("Area: you are in a different dimension from the selected area.")
		}
		if why := m.cannotStart(w, true); why != "" {
			return ctx.Say("Area: not started, " + why + ".")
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
		a.pending = map[miner.Pos]uint64{}
		a.retryPass = 0
		a.startTick = m.tickCount
		a.climb = areaClimb{}
		a.fill.reset()
		m.saveAreaState()
		if w != nil {
			a.initSweep(selfFeetPos(w))
		} else {
			a.sweepAxis, a.sweepDir = 0, 1
		}
		mode := m.currentAreaMode()
		return ctx.Say(fmt.Sprintf("Diamond Miner: mining area %s (%s).", a.size(), areaModeLabel(mode)))
	case "stop":
		if a.active && m.Enabled() {
			a.active = false
			a.fill.reset()
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
			return ctx.Say("Area mining stopped (selection kept).")
		}
		a.active = false
		a.fill.reset()
		return ctx.Say("Area mining is not running.")
	case "clear":
		if a.active && m.Enabled() {
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
		}
		m.area = minerArea{}
		m.clearSavedAreaState()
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
		return fmt.Sprintf("Area: none selected (method: %s).", areaModeLabel(m.currentAreaMode()))
	}
	mode := areaModeLabel(m.currentAreaMode())
	line := fmt.Sprintf("Area %s from %d %d %d to %d %d %d (%s)", a.size(), a.min.X, a.min.Y, a.min.Z, a.max.X, a.max.Y, a.max.Z, mode)
	if a.active && m.Enabled() && m.state != minerStateHalted {
		return line + fmt.Sprintf(": mining, %s left, %d mined", Count(a.left, "block"), m.blocksBroken)
	}
	if w != nil && w.Self.Dimension == a.dim && a.volume() <= minerAreaMaxVolume {
		blocks, unloaded := areaCount(w, a, nil)
		line += ": " + Count(blocks, "block") + " to mine"
		if unloaded > 0 {
			line += fmt.Sprintf(" (+%d cells not loaded)", unloaded)
		}
	}
	return line
}

// areaLiveSummary returns a fast, allocation-light status string for /api/live without scanning the box.
func (m *DiamondMiner) areaLiveSummary(w *World) (string, bool) {
	a := &m.area
	mode := areaModeLabel(m.currentAreaMode())
	if a.active && m.Enabled() && m.state != minerStateHalted && a.set {
		line := fmt.Sprintf("Mining %s · %s · %d left (%d mined)", a.size(), mode, a.left, m.blocksBroken)
		if spent := time.Since(m.startTime); m.blocksBroken >= 30 && a.left > 0 {
			line += " · about " + roughTime(spent*time.Duration(a.left)/time.Duration(m.blocksBroken)) + " to go"
		}
		return line, true
	}
	switch {
	case a.selecting == 2:
		return "Tap corner 1 in game…", false
	case a.selecting == 1:
		return fmt.Sprintf("Corner 1 (%d %d %d) — tap corner 2", a.corner.X, a.corner.Y, a.corner.Z), false
	case a.set:
		if w != nil && w.Self.Dimension != a.dim {
			return fmt.Sprintf("Selected %s (other dimension)", a.size()), false
		}
		return fmt.Sprintf("Selected %s (%d %d %d → %d %d %d)", a.size(), a.min.X, a.min.Y, a.min.Z, a.max.X, a.max.Y, a.max.Z), false
	default:
		return "", false
	}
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
	m.saveAreaState()
	return ctx.Say(m.areaStatus(w) + ". Press Start to mine it.")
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
				m.saveAreaState()
			}
		}
	}
}

// scanArea indexes the box's breakable blocks as mining targets.
func (m *DiamondMiner) scanArea(w *World) {
	a := &m.area
	m.ores = miner.OreIndex{}
	a.tries = map[miner.Pos]int{}
	a.pending = map[miner.Pos]uint64{}
	_, a.unloaded = areaCount(w, a, func(p miner.Pos) { m.ores.Add(p) })
	a.left = m.ores.Len()
	a.lastScan = m.tickCount
}

func (m *DiamondMiner) areaTargetFailed(p miner.Pos) bool {
	f := m.targetFails[p]
	return f.count >= minerMaxTargetFails && f.expires > m.tickCount
}

// areaCandidates returns planner targets according to the active area mining method.
func (m *DiamondMiner) areaCandidates(w *World, feet miner.Pos) []miner.Pos {
	mode := m.currentAreaMode()
	a := &m.area
	for {
		top, ok := m.ores.MaxY(m.areaTargetFailed)
		if !ok {
			return nil
		}
		step := (a.max.Y - top) / minerAreaStepHeight
		later := func(p miner.Pos) bool {
			return (a.max.Y-p.Y)/minerAreaStepHeight > step || m.areaTargetFailed(p)
		}
		var skip func(miner.Pos) bool
		switch mode {
		case areaModeNearest:
			skip = m.areaTargetFailed
		case areaModeBottom:
			bot, _ := m.ores.MinY(later)
			skip = func(p miner.Pos) bool {
				return p.Y > bot+1 || later(p)
			}
		case areaModeSide:
			var curSlice int32
			foundSlice := false
			m.ores.ForEach(later, func(p miner.Pos) {
				s := a.sliceIndex(p)
				if !foundSlice || s < curSlice {
					curSlice, foundSlice = s, true
				}
			})
			var sliceTop int32
			foundTop := false
			m.ores.ForEach(later, func(p miner.Pos) {
				if a.sliceIndex(p) <= curSlice+1 && (!foundTop || p.Y > sliceTop) {
					sliceTop, foundTop = p.Y, true
				}
			})
			skip = func(p miner.Pos) bool {
				return a.sliceIndex(p) > curSlice+1 || p.Y < sliceTop-1 || later(p)
			}
		case areaModePerimeter:
			var curRing int32
			foundRing := false
			m.ores.ForEach(later, func(p miner.Pos) {
				r := a.ringDepth(p)
				if !foundRing || r < curRing {
					curRing, foundRing = r, true
				}
			})
			var ringTop int32
			foundTop := false
			m.ores.ForEach(later, func(p miner.Pos) {
				if a.ringDepth(p) <= curRing+1 && (!foundTop || p.Y > ringTop) {
					ringTop, foundTop = p.Y, true
				}
			})
			skip = func(p miner.Pos) bool {
				return a.ringDepth(p) > curRing+1 || p.Y < ringTop-1 || later(p)
			}
		default: // areaModeTop
			skip = func(p miner.Pos) bool {
				return p.Y < top-1 || m.areaTargetFailed(p)
			}
		}

		raw := m.ores.Nearest(feet, minerMaxOreGoals*2, minerAreaFarDist, skip)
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

// areaExposedFace returns the best open block face (0..5) of p facing eye, or (_, false) if all
// six neighbors are solid (buried block with no exposed face).
func areaExposedFace(w *World, eye mgl32.Vec3, p miner.Pos) (int32, bool) {
	if w == nil {
		return faceToward(eye, protocol.BlockPos{p.X, p.Y, p.Z}), true
	}
	cx := float64(p.X) + 0.5
	cy := float64(p.Y) + 0.5
	cz := float64(p.Z) + 0.5
	dx := float64(eye.X()) - cx
	dy := float64(eye.Y()) - cy
	dz := float64(eye.Z()) - cz
	type faceDef struct {
		face       int32
		nx, ny, nz int32
		dot        float64
	}
	faces := [6]faceDef{
		{0, 0, -1, 0, -dy},
		{1, 0, 1, 0, dy},
		{2, 0, 0, -1, -dz},
		{3, 0, 0, 1, dz},
		{4, -1, 0, 0, -dx},
		{5, 1, 0, 0, dx},
	}
	bestFace := int32(-1)
	bestDot := -math.MaxFloat64
	for _, f := range faces {
		name, ok := w.Block(p.X+f.nx, p.Y+f.ny, p.Z+f.nz)
		if !ok {
			continue
		}
		switch miner.Classify(name) {
		case miner.Air, miner.Passable, miner.Water, miner.Lava:
			if f.dot > bestDot {
				bestDot = f.dot
				bestFace = f.face
			}
		}
	}
	if bestFace < 0 {
		return 0, false
	}
	return bestFace, true
}

// areaTrackPending records a just-sent area PredictDestroyBlock so it is verified asynchronously.
func (m *DiamondMiner) areaTrackPending(pos miner.Pos) {
	if !m.area.active || !m.area.contains(pos) {
		return
	}
	if m.area.pending == nil {
		m.area.pending = map[miner.Pos]uint64{}
	}
	m.area.pending[pos] = m.tickCount
}

// areaCheckPending checks previously sent area breaks: clears confirmed breaks and immediately
// re-queues rejected breaks that are still solid after minerAreaConfirmTicks.
func (m *DiamondMiner) areaCheckPending(w *World, feet miner.Pos, eye mgl32.Vec3) {
	if !m.area.active || len(m.area.pending) == 0 || w == nil {
		return
	}
	for pos, sentTick := range m.area.pending {
		name, ok := w.Block(pos.X, pos.Y, pos.Z)
		if !ok || !minerAreaBreakable(name) {
			delete(m.area.pending, pos)
			delete(m.area.tries, pos)
			continue
		}
		if m.tickCount-sentTick < minerAreaConfirmTicks {
			continue
		}
		delete(m.area.pending, pos)
		if m.area.tries == nil {
			m.area.tries = map[miner.Pos]int{}
		}
		m.area.tries[pos]++
		m.ores.Add(pos)
		m.area.left = m.ores.Len()
		if m.area.tries[pos] < minerAreaReachTries &&
			m.areaShellOK(feet, pos, name) &&
			m.safeToDig(w, pos) &&
			blockCenterDist(eye, protocol.BlockPos{pos.X, pos.Y, pos.Z}) <= minerAreaStartReach {
			if _, exposed := areaExposedFace(w, eye, pos); exposed && !slices.Contains(m.shellQueue, pos) {
				m.shellQueue = append([]miner.Pos{pos}, m.shellQueue...)
			}
		}
	}
}

// enqueueAreaReach queues every exposed box block within reach at or above the feet, ordered by
// the active area mining method, so the player clears visible blocks cleanly without attempting
// buried blocks behind walls or drifting out of reach mid-break.
func (m *DiamondMiner) enqueueAreaReach(w *World, feet miner.Pos, eye mgl32.Vec3) {
	a := &m.area
	r := int32(math.Ceil(minerAreaStartReach))
	var cells []miner.Pos
	for x := feet.X - r; x <= feet.X+r; x++ {
		for y := feet.Y; y <= feet.Y+r+1; y++ {
			for z := feet.Z - r; z <= feet.Z+r; z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				if !a.contains(p) || a.tries[p] >= minerAreaReachTries || slices.Contains(m.shellQueue, p) {
					continue
				}
				if _, pending := a.pending[p]; pending {
					continue
				}
				if blockCenterDist(eye, protocol.BlockPos{x, y, z}) > minerAreaStartReach {
					continue
				}
				if name, ok := w.Block(x, y, z); !ok || !minerAreaBreakable(name) || !m.safeToDig(w, p) {
					continue
				}
				if _, exposed := areaExposedFace(w, eye, p); !exposed {
					continue
				}
				cells = append(cells, p)
			}
		}
	}
	mode := m.currentAreaMode()
	slices.SortFunc(cells, func(p, q miner.Pos) int {
		switch mode {
		case areaModeNearest:
			if c := cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q)); c != 0 {
				return c
			}
			return cmp.Compare(q.Y, p.Y)
		case areaModeBottom:
			if c := cmp.Compare(p.Y, q.Y); c != 0 {
				return c
			}
			return cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q))
		case areaModeSide:
			if c := cmp.Compare(a.sliceIndex(p), a.sliceIndex(q)); c != 0 {
				return c
			}
			if c := cmp.Compare(q.Y, p.Y); c != 0 {
				return c
			}
			return cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q))
		case areaModePerimeter:
			if c := cmp.Compare(a.ringDepth(p), a.ringDepth(q)); c != 0 {
				return c
			}
			if c := cmp.Compare(q.Y, p.Y); c != 0 {
				return c
			}
			return cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q))
		default: // areaModeTop
			if c := cmp.Compare(q.Y, p.Y); c != 0 {
				return c
			}
			return cmp.Compare(minerAreaDist2(eye, p), minerAreaDist2(eye, q))
		}
	})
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
	if m.area.climb.on {
		return true
	}
	if m.enqueueAreaReach(w, feet, w.Self.Pos); len(m.shellQueue) > 0 {
		m.state = minerStateMining
		return true
	}
	if goals := m.areaUrgentFluidWalkGoals(w, feet); len(goals) > 0 {
		m.state = minerStateMining
		req := m.buildPlanRequest(w, minerPlanExplore, feet, nil, goals[0])
		m.dispatchPlan(ctx, w, req)
		return true
	}
	if ores := m.areaCandidates(w, feet); len(ores) > 0 {
		m.state = minerStateMining
		m.requestOrePlan(ctx, w, feet, ores)
		return true
	}
	if goals := m.areaFillWalkGoals(w, feet); len(goals) > 0 {
		m.state = minerStateMining
		req := m.buildPlanRequest(w, minerPlanExplore, feet, nil, goals[0])
		m.dispatchPlan(ctx, w, req)
		return true
	}
	if len(m.area.pending) > 0 {
		return true // wait for in-flight area breaks to confirm before declaring done
	}
	if m.area.unloaded > 0 && m.tickCount-m.area.startTick < minerAreaLoadWait {
		m.hasScanned = m.tickCount-m.area.lastScan < 20 // just joined or teleported: look again every second
		return true
	}
	if m.tickCount-m.area.lastScan > minerScanIntervalTicks/2 {
		m.hasScanned = false // confirm with a fresh scan before calling the area done
		return true
	}
	if m.ores.Len() > 0 && m.area.retryPass < 1 {
		// One clean sweep pass clears transient path/lag skips before halting.
		m.area.retryPass++
		clear(m.targetFails)
		clear(m.skipCells)
		m.area.tries = map[miner.Pos]int{}
		m.hasScanned = false
		return true
	}
	return m.areaStartClimb(ctx, w, feet)
}

// areaNearestLeft names the closest block the run could not take, so the player can go and look.
func (m *DiamondMiner) areaNearestLeft(w *World) string {
	near := m.ores.Nearest(selfFeetPos(w), 1, minerAreaFarDist, nil)
	if len(near) == 0 {
		return ""
	}
	p, prefix := near[0], ""
	if m.ores.Len() > 1 {
		prefix = "nearest: "
	}
	name, _ := w.Block(p.X, p.Y, p.Z)
	return fmt.Sprintf(" (%s%s at %d %d %d)", prefix, plainName(name), p.X, p.Y, p.Z)
}

func (m *DiamondMiner) finishArea(ctx Ctx, w *World) {
	a := &m.area
	left := m.ores.Len()
	a.left = left
	switch {
	case left == 0 && a.unloaded == 0:
		done := fmt.Sprintf("area cleared (%s mined)", Count(m.blocksBroken, "block"))
		if kept := areaKept(w, a); kept > 0 {
			done += fmt.Sprintf("; left standing: %d chests, beds, doors, glass and the like", kept)
		}
		m.halt(ctx, w, done)
	case left == 0:
		m.halt(ctx, w, fmt.Sprintf("area done as far as loaded: %d cells were not loaded; walk closer and start again", a.unloaded))
	default:
		m.halt(ctx, w, fmt.Sprintf("area done: %s left%s: next to lava or water, under gravel, or out of reach", Count(left, "block"), m.areaNearestLeft(w)))
	}
}
