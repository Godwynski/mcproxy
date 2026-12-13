package hack

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoPlacer automatically places blocks inside a selected box (wall, floor, chunk, or custom 2-corner
// region) or as a live floor brush under the player's feet. It uses Realm-safe batch ClickBlock
// placement with per-slot stack count prediction (builderUses), optional AirPlace, automatic hotbar
// stack rollover + main-inventory restocking, and player-hitbox collision guards so you can safely
// stand and climb on a wall while filling it bottom-to-top.

const (
	placerMaxVolume     = 100_000
	placerInFlightTicks = 20 // retry unconfirmed cell after 1 s
	placerMaxPipeline   = 4
	placerRestockNextID = -6001
	placerWorldMinY     = -63
	placerWorldMaxY     = 319

	placerModeBottom  = "bottom"
	placerModeSide    = "side"
	placerModeNearest = "nearest"
	placerModeTop     = "top"
	placerModeHollow  = "hollow"
	placerModeBrush   = "brush"
)

func normalizePlacerMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "bottom", "bottom-up", "bottomup", "bottom_up", "up", "upward", "wall":
		return placerModeBottom, true
	case "side", "side-to-side", "sidetoside", "side_to_side", "sweep", "horizontal":
		return placerModeSide, true
	case "nearest", "near", "closest", "floor", "fill":
		return placerModeNearest, true
	case "top", "top-down", "topdown", "top_down", "down":
		return placerModeTop, true
	case "hollow", "walls", "outline", "perimeter", "border", "frame":
		return placerModeHollow, true
	case "brush", "floor-brush", "floorbrush", "bridge", "scaffold":
		return placerModeBrush, true
	default:
		return "", false
	}
}

func placerModeLabel(mode string) string {
	switch mode {
	case placerModeSide:
		return "side to side"
	case placerModeNearest:
		return "nearest first"
	case placerModeTop:
		return "top to bottom"
	case placerModeHollow:
		return "hollow walls"
	case placerModeBrush:
		return "floor brush"
	default:
		return "bottom to top"
	}
}

type placerBox struct {
	set       bool
	min, max  protocol.BlockPos
	dim       int32
	selecting int // 2, 1, or 0
	corner    protocol.BlockPos
	cornerDim int32
	sweepAxis int   // 0 = X, 2 = Z
	sweepDir  int32 // +1 or -1
}

func (b *placerBox) setCorners(p, q protocol.BlockPos, dim int32) {
	b.set, b.dim = true, dim
	b.min = protocol.BlockPos{min(p[0], q[0]), min(p[1], q[1]), min(p[2], q[2])}
	b.max = protocol.BlockPos{max(p[0], q[0]), max(p[1], q[1]), max(p[2], q[2])}
}

func (b *placerBox) contains(p protocol.BlockPos) bool {
	return b.set && p[0] >= b.min[0] && p[0] <= b.max[0] && p[1] >= b.min[1] && p[1] <= b.max[1] && p[2] >= b.min[2] && p[2] <= b.max[2]
}

func (b *placerBox) isOuterWall(p protocol.BlockPos) bool {
	return p[0] == b.min[0] || p[0] == b.max[0] || p[2] == b.min[2] || p[2] == b.max[2]
}

func (b *placerBox) volume() int {
	return int(b.max[0]-b.min[0]+1) * int(b.max[1]-b.min[1]+1) * int(b.max[2]-b.min[2]+1)
}

func (b *placerBox) size() string {
	return fmt.Sprintf("%d×%d×%d", b.max[0]-b.min[0]+1, b.max[1]-b.min[1]+1, b.max[2]-b.min[2]+1)
}

func (b *placerBox) initSweep(feet protocol.BlockPos) {
	spanX := b.max[0] - b.min[0]
	spanZ := b.max[2] - b.min[2]
	if spanX >= spanZ {
		b.sweepAxis = 0
		if absInt32(feet[0]-b.min[0]) <= absInt32(feet[0]-b.max[0]) {
			b.sweepDir = 1
		} else {
			b.sweepDir = -1
		}
		return
	}
	b.sweepAxis = 2
	if absInt32(feet[2]-b.min[2]) <= absInt32(feet[2]-b.max[2]) {
		b.sweepDir = 1
	} else {
		b.sweepDir = -1
	}
}

func (b *placerBox) sliceIndex(p protocol.BlockPos) int32 {
	if b.sweepAxis == 2 {
		if b.sweepDir < 0 {
			return b.max[2] - p[2]
		}
		return p[2] - b.min[2]
	}
	if b.sweepDir < 0 {
		return b.max[0] - p[0]
	}
	return p[0] - b.min[0]
}

type placerInFlight struct {
	sentTick uint64
	slot     int
}

type placerUndo struct {
	slot int
	item protocol.ItemInstance
}

type placerCandidate struct {
	pos     protocol.BlockPos
	support protocol.BlockPos
	face    int32
	clicked mgl32.Vec3
}

// AutoPlacer automatically places blocks inside a selected wall/floor/box or as a floor brush.
type AutoPlacer struct {
	*Base

	mode          *EnumSetting
	reach         *IntSetting
	blocksPerTick *IntSetting
	delay         *IntSetting
	airPlace      *BoolSetting
	brushRadius   *IntSetting

	box         placerBox
	blockFilter string // "" = follow held placeable block; else canonical "minecraft:..."
	activeBlock string // currently locked block item name while placing

	uses       builderUses
	inFlight   map[protocol.BlockPos]placerInFlight
	cooldown   int
	swapSettle int
	placed     int
	outOfStock bool
	checkTicks int

	// Main-inventory -> hotbar restock state.
	restockNextID int32
	restockPend   map[int32][]placerUndo
	restockCD     int
}

func init() { Register(func() Module { return NewAutoPlacer() }) }

// NewAutoPlacer returns a disabled, transient AutoPlacer module.
func NewAutoPlacer() *AutoPlacer {
	b := NewBase("autoplacer", "AutoPlacer", CatWorld,
		"Automatically fills selected walls, floors, or boxes (and live floor brush) with blocks.")
	return &AutoPlacer{
		Base:          b,
		mode:          b.Enum("mode", "Method", placerModeBottom, placerModeBottom, placerModeSide, placerModeNearest, placerModeTop, placerModeHollow, placerModeBrush),
		reach:         b.Int("reach", "Reach (blocks)", 5, 2, 7),
		blocksPerTick: b.Int("blocksPerTick", "Blocks / Tick", 8, 1, 32),
		delay:         b.Int("delay", "Delay (ticks)", 1, 1, 10),
		airPlace:      b.Bool("airPlace", "Air Place", true),
		brushRadius:   b.Int("brushRadius", "Brush Radius", 1, 0, 4),
		inFlight:      make(map[protocol.BlockPos]placerInFlight),
	}
}

// Transient prevents AutoPlacer from auto-enabling on join.
func (m *AutoPlacer) Transient() {}

// Commands returns the chat commands handled by AutoPlacer.
func (m *AutoPlacer) Commands() []string { return []string{".place"} }

func (m *AutoPlacer) currentMode() string {
	if m.mode != nil {
		if mode, ok := normalizePlacerMode(m.mode.Value); ok {
			return mode
		}
	}
	return placerModeBottom
}

func (m *AutoPlacer) resetRun(w *World) {
	m.uses = builderUses{}
	m.inFlight = make(map[protocol.BlockPos]placerInFlight)
	m.cooldown = 0
	m.swapSettle = 0
	m.placed = 0
	m.outOfStock = false
	m.checkTicks = 0
	m.activeBlock = m.blockFilter
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoPlacer, false)
	}
}

func (m *AutoPlacer) OnEnable(_ Ctx, w *World) error {
	m.resetRun(w)
	if w != nil && m.box.set {
		m.box.initSweep(placerFeetPos(w))
	}
	return nil
}

func (m *AutoPlacer) OnDisable(_ Ctx, w *World) error {
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoPlacer, false)
	}
	m.inFlight = make(map[protocol.BlockPos]placerInFlight)
	m.uses = builderUses{}
	return nil
}

const placerUsage = "Usage: .place select | pos1 [x y z] | pos2 [x y z] | wall <len> <height> | floor <width> <len> | chunk [y] | block [name|held] | mode <bottom|side|nearest|top|hollow|brush> | start [mode] | stop | clear"

func (m *AutoPlacer) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say(m.statusText(w) + "\n" + placerUsage)
	}
	switch strings.ToLower(args[0]) {
	case "select":
		m.box.selecting = 2
		return ctx.Say("Place: tap (don't hold) the first corner block.")
	case "pos1", "pos2":
		var pos protocol.BlockPos
		dim := int32(0)
		if w != nil {
			dim = w.Self.Dimension
		}
		switch len(args) {
		case 1:
			if w == nil {
				return ctx.Say("Place: world unavailable; pass <x> <y> <z>.")
			}
			pos = placerFeetPos(w)
		case 4:
			var c [3]int32
			for i, s := range args[1:] {
				n, err := strconv.ParseInt(s, 10, 32)
				if err != nil {
					return ctx.Say("Place: coordinates must be whole numbers.")
				}
				c[i] = int32(n)
			}
			pos = protocol.BlockPos{c[0], c[1], c[2]}
		default:
			return ctx.Say("Usage: .place " + args[0] + " [x y z]")
		}
		if strings.EqualFold(args[0], "pos1") {
			m.box.set, m.box.corner, m.box.cornerDim, m.box.selecting = false, pos, dim, 1
			return ctx.Say(fmt.Sprintf("Place corner 1: %d %d %d. Set pos2 or tap the opposite corner.", pos[0], pos[1], pos[2]))
		}
		if m.box.selecting != 1 {
			return ctx.Say("Place: set pos1 first.")
		}
		return m.finishBox(ctx, w, pos)
	case "wall":
		if w == nil {
			return ctx.Say("Place: world unavailable.")
		}
		if len(args) != 3 {
			return ctx.Say("Usage: .place wall <length> <height>")
		}
		length, err1 := strconv.Atoi(args[1])
		height, err2 := strconv.Atoi(args[2])
		if err1 != nil || err2 != nil || length < 1 || height < 1 || length > 500 || height > 256 {
			return ctx.Say("Place: wall length (1..500) and height (1..256) must be positive numbers.")
		}
		feet := placerFeetPos(w)
		dx, dz := cardinalForward(w.Self.Yaw)
		p1 := protocol.BlockPos{feet[0] + dx, feet[1], feet[2] + dz}
		p2 := protocol.BlockPos{
			feet[0] + dx*int32(length),
			min(int32(placerWorldMaxY), feet[1]+int32(height)-1),
			feet[2] + dz*int32(length),
		}
		m.box.corner, m.box.cornerDim = p1, w.Self.Dimension
		return m.finishBox(ctx, w, p2)
	case "floor":
		if w == nil {
			return ctx.Say("Place: world unavailable.")
		}
		if len(args) != 3 {
			return ctx.Say("Usage: .place floor <width> <length>")
		}
		width, err1 := strconv.Atoi(args[1])
		length, err2 := strconv.Atoi(args[2])
		if err1 != nil || err2 != nil || width < 1 || length < 1 || width > 256 || length > 256 {
			return ctx.Say("Place: floor width and length (1..256) must be positive numbers.")
		}
		feet := placerFeetPos(w)
		dx, dz := cardinalForward(w.Self.Yaw)
		// Perpendicular right vector to (dx, dz): (-dz, dx).
		rx, rz := -dz, dx
		left := int32((width - 1) / 2)
		right := int32(width - 1 - int(left))
		y := max(int32(placerWorldMinY), feet[1]-1)
		p1 := protocol.BlockPos{feet[0] - rx*left, y, feet[2] - rz*left}
		p2 := protocol.BlockPos{feet[0] + rx*right + dx*int32(length-1), y, feet[2] + rz*right + dz*int32(length-1)}
		m.box.corner, m.box.cornerDim = p1, w.Self.Dimension
		return m.finishBox(ctx, w, p2)
	case "chunk":
		if w == nil {
			return ctx.Say("Place: world unavailable.")
		}
		feet := placerFeetPos(w)
		y := max(int32(placerWorldMinY), feet[1]-1)
		if len(args) >= 2 {
			n, err := strconv.ParseInt(args[1], 10, 32)
			if err != nil {
				return ctx.Say("Place: chunk Y must be a whole number.")
			}
			y = max(int32(placerWorldMinY), min(int32(placerWorldMaxY), int32(n)))
		}
		cx := (feet[0] >> 4) << 4
		cz := (feet[2] >> 4) << 4
		m.box.corner, m.box.cornerDim = protocol.BlockPos{cx, y, cz}, w.Self.Dimension
		return m.finishBox(ctx, w, protocol.BlockPos{cx + 15, y, cz + 15})
	case "block":
		if len(args) < 2 {
			if m.blockFilter == "" {
				return ctx.Say("Place block: held (uses whatever block you hold).")
			}
			return ctx.Say("Place block: " + m.blockFilter)
		}
		arg := strings.ToLower(strings.TrimSpace(args[1]))
		if arg == "held" || arg == "any" || arg == "clear" || arg == "auto" {
			m.blockFilter = ""
			m.activeBlock = ""
			return ctx.Say("Place block: using held block.")
		}
		if !strings.HasPrefix(arg, "minecraft:") {
			arg = "minecraft:" + arg
		}
		m.blockFilter = arg
		m.activeBlock = arg
		m.outOfStock = false
		return ctx.Say("Place block set to " + arg + ".")
	case "mode":
		if len(args) < 2 {
			return ctx.Say(fmt.Sprintf("Place method: %s (%s). Options: bottom, side, nearest, top, hollow, brush.", m.currentMode(), placerModeLabel(m.currentMode())))
		}
		mode, ok := normalizePlacerMode(args[1])
		if !ok {
			return ctx.Say("Place: unknown method. Choose: bottom, side, nearest, top, hollow, brush.")
		}
		if m.mode != nil {
			_ = m.mode.Set(mode)
		}
		if m.Enabled() && w != nil && m.box.set {
			m.box.initSweep(placerFeetPos(w))
		}
		return ctx.Say(fmt.Sprintf("Place method set to %s (%s).", mode, placerModeLabel(mode)))
	case "start":
		if len(args) >= 2 {
			mode, ok := normalizePlacerMode(args[1])
			if !ok {
				return ctx.Say("Place: unknown method. Choose: bottom, side, nearest, top, hollow, brush.")
			}
			if m.mode != nil {
				_ = m.mode.Set(mode)
			}
		}
		mode := m.currentMode()
		if mode != placerModeBrush {
			if !m.box.set {
				return ctx.Say("Place: no area selected (use .place select, .place wall, .place floor, or .place start brush).")
			}
			if v := m.box.volume(); v > placerMaxVolume {
				return ctx.Say(fmt.Sprintf("Place: %s is %d cells; limit is %d.", m.box.size(), v, placerMaxVolume))
			}
			if w != nil && w.Self.Dimension != m.box.dim {
				return ctx.Say("Place: you are in a different dimension from the selected box.")
			}
		}
		m.box.selecting = 0
		if !m.Enabled() {
			m.setEnabled(true)
		}
		if err := m.OnEnable(ctx, w); err != nil {
			return err
		}
		if mode == placerModeBrush {
			r := m.brushRadius.Value*2 + 1
			return ctx.Say(fmt.Sprintf("AutoPlacer started: %d×%d floor brush (hold any block).", r, r))
		}
		return ctx.Say(fmt.Sprintf("AutoPlacer started: %s (%s).", m.box.size(), placerModeLabel(mode)))
	case "stop":
		if m.Enabled() {
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
			return ctx.Say("AutoPlacer stopped (selection kept).")
		}
		return ctx.Say("AutoPlacer is not running.")
	case "clear":
		if m.Enabled() {
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
		}
		m.box = placerBox{}
		return ctx.Say("Place area cleared.")
	}
	return ctx.Say(placerUsage)
}

func (m *AutoPlacer) finishBox(ctx Ctx, w *World, p protocol.BlockPos) error {
	dim := m.box.cornerDim
	if w != nil {
		dim = w.Self.Dimension
	}
	if dim != m.box.cornerDim {
		m.box.selecting = 2
		return ctx.Say("Place: corners are in different dimensions; tap corner 1 again.")
	}
	m.box.setCorners(m.box.corner, p, dim)
	m.box.selecting = 0
	if v := m.box.volume(); v > placerMaxVolume {
		return ctx.Say(fmt.Sprintf("Place: %s is %d cells; limit is %d. Pick a smaller area.", m.box.size(), v, placerMaxVolume))
	}
	return ctx.Say(m.statusText(w) + ". Say .place start to fill it.")
}

func (m *AutoPlacer) statusText(w *World) string {
	mode := placerModeLabel(m.currentMode())
	if m.Enabled() {
		if m.currentMode() == placerModeBrush {
			r := m.brushRadius.Value*2 + 1
			return fmt.Sprintf("Place: %d×%d floor brush (%d placed)", r, r, m.placed)
		}
		if m.box.set {
			return fmt.Sprintf("Place %s (%s): running, %d placed", m.box.size(), mode, m.placed)
		}
	}
	switch {
	case m.box.selecting == 2:
		return "Place: waiting for corner 1 tap."
	case m.box.selecting == 1:
		return fmt.Sprintf("Place: corner 1 at %d %d %d, waiting for corner 2.", m.box.corner[0], m.box.corner[1], m.box.corner[2])
	case !m.box.set:
		return fmt.Sprintf("Place: none selected (method: %s).", mode)
	default:
		line := fmt.Sprintf("Place %s from %d %d %d to %d %d %d (%s)", m.box.size(),
			m.box.min[0], m.box.min[1], m.box.min[2], m.box.max[0], m.box.max[1], m.box.max[2], mode)
		if w != nil && w.Self.Dimension == m.box.dim && m.box.volume() <= placerMaxVolume {
			empty := m.countRemaining(w)
			line += fmt.Sprintf(": %d empty cells", empty)
		}
		return line
	}
}

// liveSummary returns a fast O(1) summary string for /api/live without scanning the box.
func (m *AutoPlacer) liveSummary(w *World) (string, bool) {
	mode := placerModeLabel(m.currentMode())
	if m.Enabled() {
		if m.currentMode() == placerModeBrush {
			r := m.brushRadius.Value*2 + 1
			if m.outOfStock {
				return fmt.Sprintf("Brush %d×%d · hold a block (%d placed)", r, r, m.placed), true
			}
			return fmt.Sprintf("Brush %d×%d · %d placed", r, r, m.placed), true
		}
		if m.box.set {
			if m.outOfStock {
				return fmt.Sprintf("Paused %s · out of blocks (%d placed)", m.box.size(), m.placed), true
			}
			return fmt.Sprintf("Placing %s · %s · %d placed", m.box.size(), mode, m.placed), true
		}
	}
	switch {
	case m.box.selecting == 2:
		return "Tap corner 1 in game…", false
	case m.box.selecting == 1:
		return fmt.Sprintf("Corner 1 (%d %d %d) — tap corner 2", m.box.corner[0], m.box.corner[1], m.box.corner[2]), false
	case m.box.set:
		if w != nil && w.Self.Dimension != m.box.dim {
			return fmt.Sprintf("Selected %s (other dimension)", m.box.size()), false
		}
		return fmt.Sprintf("Selected %s (%d %d %d → %d %d %d)", m.box.size(),
			m.box.min[0], m.box.min[1], m.box.min[2], m.box.max[0], m.box.max[1], m.box.max[2]), false
	default:
		return "", false
	}
}

// observeClientPacket captures corner taps while AutoPlacer is disabled (passiveClientObserver).
func (m *AutoPlacer) observeClientPacket(ctx Ctx, w *World, pk packet.Packet) {
	if m.box.selecting == 0 || w == nil {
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
	for _, pos := range taps {
		switch m.box.selecting {
		case 2:
			m.box.set, m.box.corner, m.box.cornerDim, m.box.selecting = false, pos, w.Self.Dimension, 1
			if ctx != nil {
				_ = ctx.Say(fmt.Sprintf("Place corner 1: %d %d %d. Now tap the opposite corner.", pos[0], pos[1], pos[2]))
			}
		case 1:
			if pos == m.box.corner {
				continue
			}
			if ctx != nil {
				_ = m.finishBox(ctx, w, pos)
			} else {
				m.box.setCorners(m.box.corner, pos, w.Self.Dimension)
				m.box.selecting = 0
			}
		}
	}
}

func (m *AutoPlacer) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.inFlight = make(map[protocol.BlockPos]placerInFlight)
		m.uses = builderUses{}
		m.restockPend = nil
	case *packet.InventoryContent, *packet.InventorySlot, *packet.InventoryTransaction:
		m.uses.observe(w)
	case *packet.UpdateBlock:
		if _, ok := m.inFlight[p.Position]; ok {
			delete(m.inFlight, p.Position)
		}
	case *packet.UpdateSubChunkBlocks:
		for _, ch := range p.Blocks {
			delete(m.inFlight, ch.BlockPos)
		}
	case *packet.ItemStackResponse:
		return m.handleRestockResponse(ctx, w, p)
	}
	return pk, false
}

func (m *AutoPlacer) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.box.selecting > 0 {
		m.observeClientPacket(ctx, w, pk)
	}
	if eq, ok := pk.(*packet.MobEquipment); ok {
		if eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory && m.blockFilter == "" {
			if name := placerBlockItemName(w, w.HeldItem()); name != "" {
				m.activeBlock = name
				m.outOfStock = false
			}
		}
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || w == nil || w.Self.Dead {
		return pk, false
	}
	m.uses.observe(w)
	if m.restockCD > 0 {
		m.restockCD--
	}
	// Expire unconfirmed in-flight placements so they can be retried cleanly.
	for pos, inf := range m.inFlight {
		if p.Tick >= inf.sentTick+placerInFlightTicks {
			delete(m.inFlight, pos)
			m.uses.refused(inf.slot)
		}
	}
	m.settleUses(p.Tick)
	if m.swapSettle > 0 {
		m.swapSettle--
		return p, false
	}
	if m.cooldown > 0 {
		m.cooldown--
		return p, false
	}
	if w.Self.SlotBorrowedByOther(slotBorrowAutoPlacer) || w.Self.Breaking() || w.Self.Eating ||
		w.Self.MinerActive() || w.Self.AutoTunnelActive() || w.Container != nil {
		return p, false
	}
	if len(m.restockPend) > 0 {
		return p, false
	}
	mode := m.currentMode()
	if mode != placerModeBrush {
		if !m.box.set || w.Self.Dimension != m.box.dim {
			return p, false
		}
	}

	slot, ok := m.ensureBlockSlot(ctx, w)
	if !ok {
		return p, false
	}
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
		m.swapSettle = 1
		return p, false
	}

	held := m.uses.held(w, slot)
	if held.Stack.Count == 0 || held.Stack.BlockRuntimeID == 0 {
		return p, false
	}

	candidates := m.collectCandidates(w, p.Position, mode)
	if len(candidates) == 0 {
		if mode != placerModeBrush && len(m.inFlight) == 0 {
			m.checkTicks++
			if m.checkTicks >= 10 {
				m.checkTicks = 0
				if m.countRemaining(w) == 0 {
					n := m.placed
					_ = m.OnDisable(ctx, w)
					m.setEnabled(false)
					if ctx != nil {
						_ = ctx.Say(fmt.Sprintf("AutoPlacer: finished %s (%d blocks placed).", m.box.size(), n))
					}
				}
			}
		}
		return p, false
	}
	m.checkTicks = 0

	maxBatch := m.blocksPerTick.Value
	pipelineCap := max(1, placerMaxPipeline*maxBatch-len(m.inFlight))
	limit := min(maxBatch, int(held.Stack.Count), pipelineCap, len(candidates))
	if limit <= 0 {
		return p, false
	}

	for i := 0; i < limit; i++ {
		c := candidates[i]
		it := held
		it.Stack.Count -= uint16(i)
		use := clickBlockUse(w, c.support, c.face, c.clicked, slot, it, p.Position)
		if ctx != nil {
			_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &use})
		}
		m.inFlight[c.pos] = placerInFlight{sentTick: p.Tick, slot: slot}
	}
	if ctx != nil {
		_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
	}
	m.uses.note(w, slot, limit, p.Tick)
	m.placed += limit
	m.cooldown = max(0, m.delay.Value-1)

	// Pre-equip the next matching hotbar stack when this stack just ran out.
	if m.uses.held(w, slot).Stack.Count == 0 {
		if next := m.findHotbarBlockSlot(w, m.activeBlock); next >= 0 && next != slot {
			equipHotbarSlot(ctx, w, next)
			m.swapSettle = 1
		}
	}
	return p, false
}

func (m *AutoPlacer) settleUses(tick uint64) {
	var live [len(builderUses{}.slots)]bool
	for _, inf := range m.inFlight {
		if inf.slot >= 0 && inf.slot < len(live) {
			live[inf.slot] = true
		}
	}
	for i := range m.uses.slots {
		s := &m.uses.slots[i]
		switch {
		case s.pending == 0 || live[i]:
			s.idle = 0
		case s.idle == 0:
			s.idle = tick
		case tick >= s.idle+builderUsesGraceTicks:
			s.pending, s.idle = 0, 0
		}
	}
}

func placerBlockItemName(w *World, it protocol.ItemInstance) string {
	if w == nil || it.Stack.Count == 0 || it.Stack.NetworkID == 0 || it.Stack.BlockRuntimeID == 0 {
		return ""
	}
	return w.ItemName(it)
}

func (m *AutoPlacer) findHotbarBlockSlot(w *World, wantName string) int {
	if w == nil {
		return -1
	}
	limit := min(9, len(w.Inventory))
	// Prefer currently held slot if it matches and has remaining predicted count.
	if h := w.Self.HeldSlot; h >= 0 && h < limit {
		it := m.uses.held(w, h)
		if name := placerBlockItemName(w, it); name != "" && (wantName == "" || name == wantName) {
			return h
		}
	}
	for i := 0; i < limit; i++ {
		it := m.uses.held(w, i)
		if name := placerBlockItemName(w, it); name != "" && (wantName == "" || name == wantName) {
			return i
		}
	}
	return -1
}

func (m *AutoPlacer) ensureBlockSlot(ctx Ctx, w *World) (int, bool) {
	want := m.blockFilter
	if want == "" {
		if name := placerBlockItemName(w, m.uses.held(w, w.Self.HeldSlot)); name != "" {
			m.activeBlock = name
			m.outOfStock = false
			return w.Self.HeldSlot, true
		}
		want = m.activeBlock
	}
	if slot := m.findHotbarBlockSlot(w, want); slot >= 0 {
		if m.activeBlock == "" {
			m.activeBlock = placerBlockItemName(w, m.uses.held(w, slot))
		}
		m.outOfStock = false
		return slot, true
	}
	// Try pulling a matching stack from main inventory (9..35) into the hotbar.
	if want != "" && m.restockCD == 0 && len(m.restockPend) == 0 {
		if m.restockFromMain(ctx, w, want) {
			return -1, false
		}
	}
	if !m.outOfStock {
		m.outOfStock = true
		if ctx != nil {
			if want != "" {
				_ = ctx.Say("AutoPlacer: out of " + strings.TrimPrefix(want, "minecraft:") + " — waiting for more blocks.")
			} else {
				_ = ctx.Say("AutoPlacer: hold any placeable block to start placing.")
			}
		}
	}
	return -1, false
}

func (m *AutoPlacer) restockFromMain(ctx Ctx, w *World, wantName string) bool {
	if ctx == nil || w == nil {
		return false
	}
	src := -1
	for i := 9; i < min(36, len(w.Inventory)); i++ {
		if placerBlockItemName(w, w.Inventory[i]) == wantName {
			src = i
			break
		}
	}
	if src < 0 {
		return false
	}
	dst, ok := minerHotbarDest(w)
	if !ok {
		return false
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	var act protocol.StackRequestAction
	if to.Stack.Count == 0 || to.Stack.NetworkID == 0 {
		place := &protocol.PlaceStackRequestAction{}
		place.Count = byte(from.Stack.Count)
		place.Source, place.Destination = minerSlotInfo(src, from), minerSlotInfo(dst, to)
		act, to = place, protocol.ItemInstance{}
	} else {
		act = &protocol.SwapStackRequestAction{Source: minerSlotInfo(src, from), Destination: minerSlotInfo(dst, to)}
	}
	if m.restockNextID == 0 {
		m.restockNextID = placerRestockNextID
	}
	if m.restockPend == nil {
		m.restockPend = make(map[int32][]placerUndo)
	}
	id := m.restockNextID
	m.restockNextID -= 2
	m.restockPend[id] = []placerUndo{{dst, w.Inventory[dst]}, {src, w.Inventory[src]}}
	w.Inventory[dst], w.Inventory[src] = from, to
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: from})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: to})
	req := protocol.ItemStackRequest{RequestID: id, Actions: []protocol.StackRequestAction{act}}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, func() { m.undoRestock(ctx, w, id) }); err != nil {
		m.undoRestock(ctx, w, id)
		return false
	}
	return true
}

func (m *AutoPlacer) undoRestock(ctx Ctx, w *World, id int32) {
	undo, ok := m.restockPend[id]
	if !ok {
		return
	}
	delete(m.restockPend, id)
	for _, u := range undo {
		if u.slot >= 0 && u.slot < len(w.Inventory) {
			w.Inventory[u.slot] = u.item
			if ctx != nil {
				_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(u.slot), NewItem: u.item})
			}
		}
	}
	m.restockCD = 40
}

func (m *AutoPlacer) handleRestockResponse(ctx Ctx, w *World, p *packet.ItemStackResponse) (packet.Packet, bool) {
	if len(m.restockPend) == 0 {
		return p, false
	}
	var kept []protocol.ItemStackResponse
	for _, r := range p.Responses {
		if _, mine := m.restockPend[r.RequestID]; !mine {
			kept = append(kept, r)
			continue
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			m.undoRestock(ctx, w, r.RequestID)
			continue
		}
		delete(m.restockPend, r.RequestID)
		for _, c := range r.ContainerInfo {
			cid := c.Container.ContainerID
			if cid != protocol.ContainerHotBar && cid != protocol.ContainerInventory && cid != protocol.ContainerCombinedHotBarAndInventory {
				continue
			}
			for _, si := range c.SlotInfo {
				i := int(si.Slot)
				if i >= len(w.Inventory) {
					continue
				}
				it := w.Inventory[i]
				if si.Count == 0 {
					it = protocol.ItemInstance{}
				} else {
					it.StackNetworkID, it.Stack.Count = si.StackNetworkID, uint16(si.Count)
				}
				w.Inventory[i] = it
				if ctx != nil {
					_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(i), NewItem: it})
				}
			}
		}
	}
	if len(kept) == len(p.Responses) {
		return p, false
	}
	if len(kept) == 0 {
		return nil, true
	}
	q := *p
	q.Responses = kept
	return &q, false
}

func placerFeetPos(w *World) protocol.BlockPos {
	feet := w.Self.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0})
	return protocol.BlockPos{
		int32(math.Floor(float64(feet.X()))),
		int32(math.Floor(float64(feet.Y()) + 1e-3)),
		int32(math.Floor(float64(feet.Z()))),
	}
}

// placerHitsPlayer reports whether placing a solid block at pos would overlap the player's hitbox.
func placerHitsPlayer(eye mgl32.Vec3, pos protocol.BlockPos) bool {
	const halfW = 0.3
	const headAboveEye = 0.18
	feetY := float64(eye.Y()) - float64(EyeHeight)
	pMinX, pMaxX := float64(eye.X())-halfW, float64(eye.X())+halfW
	pMinY, pMaxY := feetY, float64(eye.Y())+headAboveEye
	pMinZ, pMaxZ := float64(eye.Z())-halfW, float64(eye.Z())+halfW

	bMinX, bMaxX := float64(pos[0]), float64(pos[0])+1
	bMinY, bMaxY := float64(pos[1]), float64(pos[1])+1
	bMinZ, bMaxZ := float64(pos[2]), float64(pos[2])+1

	return pMinX < bMaxX && pMaxX > bMinX && pMinY < bMaxY && pMaxY > bMinY && pMinZ < bMaxZ && pMaxZ > bMinZ
}

func placerIsReplaceable(name string) bool {
	if isAirBlock(name) {
		return true
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "water", "flowing_water", "short_grass", "tallgrass", "tall_grass", "fern", "large_fern",
		"deadbush", "dead_bush", "snow_layer", "vine", "glow_lichen", "seagrass", "tall_seagrass",
		"crimson_roots", "warped_roots", "nether_sprouts":
		return true
	}
	return false
}

var placerNeighborFaces = [...]struct {
	dx, dy, dz int32
	face       int32
	clicked    mgl32.Vec3
}{
	{0, -1, 0, 1, mgl32.Vec3{0.5, 1.0, 0.5}}, // block below -> click its top (+Y)
	{0, 1, 0, 0, mgl32.Vec3{0.5, 0.0, 0.5}},  // block above -> click its bottom (-Y)
	{0, 0, -1, 3, mgl32.Vec3{0.5, 0.5, 1.0}}, // block north -> click its south (+Z)
	{0, 0, 1, 2, mgl32.Vec3{0.5, 0.5, 0.0}},  // block south -> click its north (-Z)
	{-1, 0, 0, 5, mgl32.Vec3{1.0, 0.5, 0.5}}, // block west -> click its east (+X)
	{1, 0, 0, 4, mgl32.Vec3{0.0, 0.5, 0.5}},  // block east -> click its west (-X)
}

func (m *AutoPlacer) supportFor(w *World, pos protocol.BlockPos) (protocol.BlockPos, int32, mgl32.Vec3, bool) {
	// Prefer a real adjacent solid support face when available (most natural for servers).
	for _, nb := range placerNeighborFaces {
		s := protocol.BlockPos{pos[0] + nb.dx, pos[1] + nb.dy, pos[2] + nb.dz}
		if name, ok := w.Block(s[0], s[1], s[2]); ok && !placerIsReplaceable(name) {
			return s, nb.face, nb.clicked, true
		}
	}
	if m.airPlace.Value {
		return pos, 1, mgl32.Vec3{0.5, 0.5, 0.5}, true
	}
	return protocol.BlockPos{}, 0, mgl32.Vec3{}, false
}

func (m *AutoPlacer) collectCandidates(w *World, eye mgl32.Vec3, mode string) []placerCandidate {
	reach := float64(m.reach.Value)
	reach2 := reach * reach
	r := int32(math.Ceil(reach))
	fx, fy, fz := int32(math.Floor(float64(eye.X()))), int32(math.Floor(float64(eye.Y())-float64(EyeHeight)+1e-3)), int32(math.Floor(float64(eye.Z())))

	var minX, maxX, minY, maxY, minZ, maxZ int32
	if mode == placerModeBrush {
		br := int32(m.brushRadius.Value)
		minX, maxX = fx-br, fx+br
		minY, maxY = max(int32(placerWorldMinY), fy-1), max(int32(placerWorldMinY), fy-1)
		minZ, maxZ = fz-br, fz+br
	} else {
		minX = max(m.box.min[0], fx-r)
		maxX = min(m.box.max[0], fx+r)
		minY = max(m.box.min[1], fy-r)
		maxY = min(m.box.max[1], fy+r+1)
		minZ = max(m.box.min[2], fz-r)
		maxZ = min(m.box.max[2], fz+r)
	}
	if minX > maxX || minY > maxY || minZ > maxZ {
		return nil
	}

	var out []placerCandidate
	for x := minX; x <= maxX; x++ {
		for y := minY; y <= maxY; y++ {
			for z := minZ; z <= maxZ; z++ {
				pos := protocol.BlockPos{x, y, z}
				if mode == placerModeHollow && !m.box.isOuterWall(pos) {
					continue
				}
				if _, busy := m.inFlight[pos]; busy {
					continue
				}
				if placerHitsPlayer(eye, pos) {
					continue
				}
				dx := float64(x) + 0.5 - float64(eye.X())
				dy := float64(y) + 0.5 - float64(eye.Y())
				dz := float64(z) + 0.5 - float64(eye.Z())
				if dx*dx+dy*dy+dz*dz > reach2 {
					continue
				}
				name, ok := w.Block(x, y, z)
				if !ok || !placerIsReplaceable(name) {
					continue
				}
				sup, face, clicked, supOK := m.supportFor(w, pos)
				if !supOK {
					continue
				}
				out = append(out, placerCandidate{pos: pos, support: sup, face: face, clicked: clicked})
			}
		}
	}

	dist2 := func(p protocol.BlockPos) float64 {
		dx := float64(p[0]) + 0.5 - float64(eye.X())
		dy := float64(p[1]) + 0.5 - float64(eye.Y())
		dz := float64(p[2]) + 0.5 - float64(eye.Z())
		return dx*dx + dy*dy + dz*dz
	}

	slices.SortFunc(out, func(a, b placerCandidate) int {
		switch mode {
		case placerModeNearest, placerModeBrush:
			if c := cmp.Compare(dist2(a.pos), dist2(b.pos)); c != 0 {
				return c
			}
			return cmp.Compare(a.pos[1], b.pos[1])
		case placerModeTop:
			if c := cmp.Compare(b.pos[1], a.pos[1]); c != 0 {
				return c
			}
			return cmp.Compare(dist2(a.pos), dist2(b.pos))
		case placerModeSide:
			if c := cmp.Compare(m.box.sliceIndex(a.pos), m.box.sliceIndex(b.pos)); c != 0 {
				return c
			}
			if c := cmp.Compare(a.pos[1], b.pos[1]); c != 0 {
				return c
			}
			return cmp.Compare(dist2(a.pos), dist2(b.pos))
		default: // placerModeBottom, placerModeHollow
			if c := cmp.Compare(a.pos[1], b.pos[1]); c != 0 {
				return c
			}
			return cmp.Compare(dist2(a.pos), dist2(b.pos))
		}
	})
	return out
}

func (m *AutoPlacer) countRemaining(w *World) int {
	if !m.box.set || w == nil || m.box.volume() > placerMaxVolume {
		return 0
	}
	hollow := m.currentMode() == placerModeHollow
	n := 0
	for x := m.box.min[0]; x <= m.box.max[0]; x++ {
		for y := m.box.min[1]; y <= m.box.max[1]; y++ {
			for z := m.box.min[2]; z <= m.box.max[2]; z++ {
				pos := protocol.BlockPos{x, y, z}
				if hollow && !m.box.isOuterWall(pos) {
					continue
				}
				if name, ok := w.Block(x, y, z); ok && placerIsReplaceable(name) {
					n++
				}
			}
		}
	}
	return n
}
