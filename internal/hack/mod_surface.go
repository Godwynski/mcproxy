package hack

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	surfaceMinSkyY       = 55 // minimum Y to consider open sky as the Overworld surface
	surfaceSkyCheck      = 20 // blocks of clear sky above head to confirm surface
	surfaceFluidAbove    = 4  // blocks above ceiling checked for lava/water
	surfacePlaceWait     = 20 // ticks waiting for server UpdateBlock after pillaring
	surfaceMaxPlaceTries = 4  // retries on one pillar placement before sidestepping/halting
	surfaceMaxSidesteps  = 8  // max consecutive sidesteps around overhead hazards before halting
	surfaceWatchdogTicks = 80 // 4s without progress while sidestepping -> replan/halt
)

type surfacePhase uint8

const (
	surfacePhaseIdle surfacePhase = iota
	surfacePhaseAimPlace
	surfacePhaseJumpPlace
	surfacePhaseWaitPlace
	surfacePhaseSwim
)

// Surface is a standalone module that safely mines overhead and towers straight up 1x1
// to the surface (or an optional target Y), sidestepping overhead lava, water, or unbreakables.
type Surface struct {
	*Base

	targetY     *IntSetting // 0 = auto-detect open sky at Y >= 55
	pickReserve *IntSetting

	mgr         *Manager
	pup         *puppet
	breaker     blockBreaker
	breakSlot   int
	breakTool   string
	active      bool
	hasOverride bool
	overrideY   int32

	col          miner.Pos
	phase        surfacePhase
	placeSlot    int
	aimTicks     int
	waitTicks    int
	placeTries   int
	sidesteps    int
	resyncs      int
	blocksPlaced int
	blocksBroken int

	// Short horizontal sidestep route around overhead hazards.
	route    []miner.Step
	stepIdx  int
	invBusy  bool
	invFails int

	tickCount        uint64
	lastProgressTick uint64
	clientYaw        float32
	clientPitch      float32
}

func init() { Register(func() Module { return NewSurface() }) }

// NewSurface returns a disabled, transient Surface ascent module.
func NewSurface() *Surface {
	b := NewBase("surface", "Surface", CatWorld,
		"Mines overhead and towers straight up 1x1 to the surface (or target Y), sidestepping lava and water.")
	return &Surface{
		Base:        b,
		targetY:     b.Int("target_y", "Target Y (0=auto sky)", 0, 0, 319),
		pickReserve: b.Int("pick_reserve", "Pickaxe Reserve", 20, 1, 200),
		breakSlot:   -1,
	}
}

// Transient prevents Surface from auto-enabling on join.
func (m *Surface) Transient() {}

// Commands returns the chat commands handled by Surface.
func (m *Surface) Commands() []string { return []string{".surface", ".mineup"} }

func (m *Surface) setManager(mgr *Manager) { m.mgr = mgr }

func (m *Surface) movementConflict() string {
	if m.mgr == nil {
		return ""
	}
	if mod, ok := m.mgr.byID["diamondminer"]; ok {
		if dm, ok := mod.(*DiamondMiner); ok && dm.Enabled() && dm.state != minerStateHalted {
			return "DiamondMiner"
		}
	}
	if mod, ok := m.mgr.byID["autotunnel"]; ok {
		if at, ok := mod.(*AutoTunnel); ok && at.active() {
			return "AutoTunnel"
		}
	}
	if mod, ok := m.mgr.byID["packetmove"]; ok {
		if pm, ok := mod.(*PacketMove); ok && pm.Enabled() && pm.busy() {
			return "PacketMove"
		}
	}
	if mod, ok := m.mgr.byID["freecam"]; ok && mod.Enabled() {
		return "Freecam"
	}
	return ""
}

func (m *Surface) syncWorldState(w *World) {
	if w == nil {
		return
	}
	on := m.Enabled() && m.active
	w.Self.setBreaking(breakOwnerSurface, on && m.breaker.active)
	w.Self.setToolJob(toolJobSurface, on)
	w.Self.setSlotBorrow(slotBorrowSurface, on && m.invBusy)
}

func (m *Surface) effectiveTargetY() (int32, bool) {
	if m.hasOverride {
		return m.overrideY, true
	}
	if m.targetY != nil && m.targetY.Value > 0 {
		return int32(m.targetY.Value), true
	}
	return 0, false
}

func (m *Surface) resetRun(w *World) error {
	if c := m.movementConflict(); c != "" {
		return fmt.Errorf("stop %s before starting Surface", c)
	}
	if w != nil && w.Self.Dead {
		return fmt.Errorf("cannot start while dead")
	}
	if w != nil {
		if _, ok := m.pickSlot(w); !ok {
			return fmt.Errorf("need a usable pickaxe on the hotbar")
		}
		if surfaceAnyBlockSlot(w) < 0 {
			return fmt.Errorf("need building blocks (cobblestone/deepslate/stone/dirt/tuff) to tower up")
		}
	}
	m.active = true
	m.breaker.reset()
	m.breakSlot = -1
	m.breakTool = ""
	m.phase = surfacePhaseIdle
	m.placeSlot = -1
	m.aimTicks = 0
	m.waitTicks = 0
	m.placeTries = 0
	m.sidesteps = 0
	m.resyncs = 0
	m.blocksPlaced = 0
	m.blocksBroken = 0
	m.route = nil
	m.stepIdx = 0
	m.invBusy = false
	m.invFails = 0
	m.tickCount = 0
	m.lastProgressTick = 0
	if w != nil {
		m.col = selfFeetPos(w)
	} else {
		m.col = miner.Pos{}
	}
	if m.pup == nil {
		m.pup = newPuppet()
	} else if m.pup.engaged {
		m.pup.release(nil, w, m.clientYaw, m.clientPitch)
	}
	m.syncWorldState(w)
	return nil
}

func (m *Surface) OnEnable(_ Ctx, w *World) error {
	return m.resetRun(w)
}

func (m *Surface) OnDisable(ctx Ctx, w *World) error {
	m.active = false
	m.hasOverride = false
	m.breaker.abort()
	m.route = nil
	m.stepIdx = 0
	m.phase = surfacePhaseIdle
	m.invBusy = false
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
	m.syncWorldState(w)
	return nil
}

func (m *Surface) halt(ctx Ctx, w *World, reason string) {
	wasActive := m.active
	m.active = false
	m.hasOverride = false
	m.breaker.abort()
	m.route = nil
	m.stepIdx = 0
	m.phase = surfacePhaseIdle
	m.invBusy = false
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
	m.syncWorldState(w)
	m.setEnabled(false)
	if wasActive && reason != "" && ctx != nil {
		_ = ctx.Say("Surface: " + reason)
	}
}

func (m *Surface) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	const usage = "Usage: .surface [targetY|stop|status] (alias: .mineup)"
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "stop", "off":
			if !m.Enabled() {
				return ctx.Say("Surface: already stopped.")
			}
			m.halt(ctx, w, "stopped")
			return nil
		case "status":
			return ctx.Say(m.statusLine(w))
		case "start":
			args = args[1:]
		}
	}
	var hasOverride bool
	var overrideY int32
	if len(args) >= 1 {
		v, err := strconv.Atoi(args[0])
		if err != nil || v < -60 || v > 319 {
			return ctx.Say(usage)
		}
		hasOverride = true
		overrideY = int32(v)
	}
	m.hasOverride = hasOverride
	m.overrideY = overrideY
	if m.Enabled() {
		if err := m.resetRun(w); err != nil {
			m.halt(ctx, w, err.Error())
			return nil
		}
	} else {
		m.setEnabled(true)
		if err := m.OnEnable(ctx, w); err != nil {
			m.setEnabled(false)
			m.hasOverride = false
			return ctx.Say("Surface: " + err.Error())
		}
	}
	if ty, ok := m.effectiveTargetY(); ok {
		return ctx.Say(fmt.Sprintf("Surface: mining & towering up to Y=%d.", ty))
	}
	y := int32(0)
	if w != nil {
		y = selfFeetPos(w).Y
	}
	return ctx.Say(fmt.Sprintf("Surface: mining & towering up to the surface from Y=%d.", y))
}

func (m *Surface) statusLine(w *World) string {
	state := "stopped"
	if m.Enabled() && m.active {
		state = "ascending"
		if m.hasRouteStep() {
			state = "sidestepping"
		}
	}
	y := int32(0)
	if w != nil {
		y = selfFeetPos(w).Y
	}
	target := "sky"
	if ty, ok := m.effectiveTargetY(); ok {
		target = fmt.Sprintf("Y=%d", ty)
	}
	return fmt.Sprintf("Surface [%s] y=%d target=%s placed=%d broken=%d", state, y, target, m.blocksPlaced, m.blocksBroken)
}

func (m *Surface) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.pup != nil && m.pup.onServer(w, pk) {
		return nil, true
	}
	switch p := pk.(type) {
	case *packet.Respawn:
		m.halt(ctx, w, "respawned")
	case *packet.ChangeDimension:
		m.halt(ctx, w, "changed dimension")
	case *packet.SetHealth:
		if p.Health <= 0 {
			m.halt(ctx, w, "player died")
		}
	}
	return pk, false
}

func (m *Surface) OnTick(ctx Ctx, w *World) error {
	m.tickCount++
	if !m.Enabled() || !m.active {
		return nil
	}
	if w.Self.Dead {
		m.halt(ctx, w, "player died")
		return nil
	}
	if m.pup != nil && m.pup.failed != "" {
		if m.resyncs < 6 {
			m.resyncs++
			m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
			m.pup.failed = ""
			m.phase = surfacePhaseIdle
			m.aimTicks = 0
			m.waitTicks = 0
			m.lastProgressTick = m.tickCount
		} else {
			m.halt(ctx, w, "movement desync: "+m.pup.failed)
			return nil
		}
	}
	feet := selfFeetPos(w)
	if msg, done := m.reached(w, feet); done {
		m.halt(ctx, w, msg)
		return nil
	}
	if surfaceInWater(w, feet) {
		m.phase = surfacePhaseSwim
		m.route = nil
		m.stepIdx = 0
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return nil
	}
	if _, ok := m.pickSlot(w); !ok {
		m.halt(ctx, w, "no usable pickaxe left")
		return nil
	}
	if m.hasRouteStep() {
		if m.tickCount-m.lastProgressTick >= surfaceWatchdogTicks {
			m.route = nil
			m.stepIdx = 0
			m.breaker.abort()
			m.lastProgressTick = m.tickCount
		}
		m.syncWorldState(w)
		return nil
	}
	if m.invBusy {
		m.syncWorldState(w)
		return nil
	}
	// Ensure a building block is on the hotbar; pull one from main inventory if needed.
	if minerSealSlot(w) < 0 {
		mainSlot := surfaceAnyBlockSlot(w)
		if mainSlot >= 9 && m.invFails < minerInvMaxFails && m.stageBlockToHotbar(ctx, w, mainSlot) {
			m.syncWorldState(w)
			return nil
		}
		if mainSlot < 0 {
			m.halt(ctx, w, "out of building blocks to tower up")
			return nil
		}
	}
	// Check overhead safety; sidestep if blocked by lava/water/unbreakable.
	if hazard := surfaceCeilingHazard(w, feet); hazard != "" {
		if !m.trySidestep(ctx, w, feet, hazard) {
			m.halt(ctx, w, "cannot safely mine up: "+hazard)
		}
		return nil
	}
	m.sidesteps = 0
	m.syncWorldState(w)
	return nil
}

func (m *Surface) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.Enabled() || !m.active || w.Self.Dead {
		if m.pup != nil && m.pup.engaged {
			m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
		}
		m.breaker.flushAbort(p)
		return pk, false
	}
	if m.pup == nil {
		m.pup = newPuppet()
	}
	if !m.pup.engaged {
		m.pup.engage(w, p.Position, p.Yaw)
	}

	q := *p
	q.Position = m.pup.eye()
	w.Self.Pos = q.Position
	w.Self.OnGround = m.pup.body.onGround
	w.Self.InputData = m.pup.flags

	m.stepInput(ctx, w, &q)

	var g puppetGoal
	if m.hasRouteStep() {
		step := m.route[m.stepIdx]
		var next *miner.Step
		if m.stepIdx+1 < len(m.route) {
			next = &m.route[m.stepIdx+1]
		}
		if !m.breaker.active {
			g = routeGoal(m.pup.body.feet, step, next)
		}
	} else {
		g = m.pillarGoal()
	}
	if m.breaker.active {
		bp := m.breaker.pos
		g.look = protocol.Option(mgl32.Vec3{float32(bp.X()) + 0.5, float32(bp.Y()) + 0.5, float32(bp.Z()) + 0.5})
	}
	q.Position = p.Position
	res := m.pup.apply(ctx, w, &q, g)
	w.Self.Pos = res.Position
	w.Self.OnGround = m.pup.body.onGround
	m.syncWorldState(w)
	return res, false
}

func (m *Surface) stepInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	feet := minerInputFeet(p)
	if msg, done := m.reached(w, feet); done {
		m.halt(ctx, w, msg)
		return
	}

	// Continue active block break if one is in progress.
	if m.breaker.active {
		pos := m.breaker.pos
		mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		cls := miner.Classify(name)
		invalid := !ok || cls == miner.Air || cls == miner.Passable ||
			blockCenterDist(p.Position, pos) > maxBlockReach ||
			w.Self.HeldSlot != m.breakSlot || w.ItemName(w.HeldItem()) != m.breakTool
		finished, destroyed := m.breaker.step(p, invalid)
		if !invalid {
			m.lastProgressTick = m.tickCount
			if finished && destroyed {
				m.blocksBroken++
			}
		} else if cls != miner.Air && cls != miner.Passable {
			m.route = nil
			m.stepIdx = 0
		}
		_ = mpos
		return
	}

	if m.invBusy || w.Self.Eating {
		return
	}

	// Advance sidestep route if active.
	for m.hasRouteStep() && feet == m.route[m.stepIdx].Feet {
		m.stepIdx++
		m.lastProgressTick = m.tickCount
		if !m.hasRouteStep() {
			m.route = nil
			m.stepIdx = 0
			m.col = feet
		}
	}
	if m.hasRouteStep() {
		step := m.route[m.stepIdx]
		for _, digPos := range step.Dig {
			name, ok := w.Block(digPos.X, digPos.Y, digPos.Z)
			if !ok {
				m.route = nil
				m.stepIdx = 0
				return
			}
			cls := miner.Classify(name)
			if cls == miner.Air || cls == miner.Passable {
				continue
			}
			if !miner.SafeToDig(liveWorldGrid{w: w}, digPos) {
				m.route = nil
				m.stepIdx = 0
				return
			}
			m.startBreak(ctx, w, p, digPos, name, cls)
			return
		}
		return
	}

	// In water: swim straight up, breaking any solid roof directly above us.
	if surfaceInWater(w, feet) {
		m.phase = surfacePhaseSwim
		m.col = feet
		m.lastProgressTick = m.tickCount
		ceil := miner.Pos{X: feet.X, Y: feet.Y + 2, Z: feet.Z}
		if name, ok := w.Block(ceil.X, ceil.Y, ceil.Z); ok {
			cls := miner.Classify(name)
			if cls != miner.Air && cls != miner.Passable && cls != miner.Water && cls != miner.Lava && cls != miner.Unbreakable {
				if surfaceCeilingHazard(w, feet) == "" {
					m.startBreak(ctx, w, p, ceil, name, cls)
				}
			}
		}
		return
	}
	if m.phase == surfacePhaseSwim {
		m.phase = surfacePhaseIdle
		m.col = feet
	}

	// Pillar-up column logic.
	if m.pup != nil && m.pup.body.onGround && (m.phase == surfacePhaseIdle || feet.Y > m.col.Y) {
		if feet.Y > m.col.Y && m.phase != surfacePhaseIdle {
			m.blocksPlaced++
			m.phase = surfacePhaseIdle
			m.placeTries = 0
			m.waitTicks = 0
			m.aimTicks = 0
		}
		m.col = feet
	}

	// Wait for server confirmation after placing block underneath.
	if m.phase == surfacePhaseWaitPlace {
		m.lastProgressTick = m.tickCount
		if minerCellSolid(w, m.col) && (m.pup == nil || !m.pup.engaged || m.pup.body.onGround) {
			m.blocksPlaced++
			m.phase = surfacePhaseIdle
			m.placeTries = 0
			m.waitTicks = 0
			m.aimTicks = 0
			return
		}
		m.waitTicks++
		if m.waitTicks >= surfacePlaceWait {
			m.waitTicks = 0
			m.placeTries++
			if m.placeTries >= surfaceMaxPlaceTries {
				m.phase = surfacePhaseIdle
				m.placeTries = 0
				if !m.trySidestep(ctx, w, feet, "pillar placement rejected") {
					m.halt(ctx, w, "pillar placement rejected by server")
				}
				return
			}
			m.phase = surfacePhaseAimPlace
		}
		return
	}

	if hazard := surfaceCeilingHazard(w, m.col); hazard != "" {
		m.phase = surfacePhaseIdle
		return
	}

	// 1. Dig overhead ceiling cell if solid/breakable.
	ceil := miner.Pos{X: m.col.X, Y: m.col.Y + 2, Z: m.col.Z}
	if name, ok := w.Block(ceil.X, ceil.Y, ceil.Z); ok {
		cls := miner.Classify(name)
		if cls != miner.Air && cls != miner.Passable && cls != miner.Water {
			m.phase = surfacePhaseIdle
			m.startBreak(ctx, w, p, ceil, name, cls)
			m.lastProgressTick = m.tickCount
			return
		}
	}

	// 2. Equip building block and center/aim down before jumping.
	slot := minerSealSlot(w)
	if slot < 0 {
		m.phase = surfacePhaseIdle
		return
	}
	m.placeSlot = slot
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
		m.phase = surfacePhaseAimPlace
		m.aimTicks = 0
		return
	}

	centered := true
	still := true
	if m.pup != nil && m.pup.engaged {
		dx := math.Abs(float64(m.pup.body.feet[0]) - (float64(m.col.X) + 0.5))
		dz := math.Abs(float64(m.pup.body.feet[2]) - (float64(m.col.Z) + 0.5))
		centered = dx <= 0.12 && dz <= 0.12
		v := m.pup.body.vel
		still = m.pup.body.onGround && math.Hypot(float64(v[0]), float64(v[2])) < 0.003
	}
	if m.phase == surfacePhaseIdle || m.phase == surfacePhaseAimPlace {
		m.phase = surfacePhaseAimPlace
		if centered && still {
			m.aimTicks++
			if m.aimTicks >= 2 {
				m.phase = surfacePhaseJumpPlace
			}
		}
		m.lastProgressTick = m.tickCount
		return
	}

	// 3. Jump & place block underneath strictly while rising above m.col.Y+1.05 so the block
	// never clips the player's feet on the way down.
	if m.phase == surfacePhaseJumpPlace {
		m.lastProgressTick = m.tickCount
		feetY := w.Self.Feet()[1]
		rising := true
		if m.pup != nil && m.pup.engaged {
			feetY = m.pup.body.feet[1]
			rising = m.pup.body.vel[1] > 0
		}
		if feetY >= float32(m.col.Y)+1.05 && rising {
			floor := protocol.BlockPos{m.col.X, m.col.Y - 1, m.col.Z}
			if injectClickBlock(w, p, floor, slot, w.Inventory[slot]) {
				m.phase = surfacePhaseWaitPlace
				m.waitTicks = 0
			}
		}
	}
}

func (m *Surface) pillarGoal() puppetGoal {
	g := puppetGoal{
		active: true,
		target: mgl32.Vec2{float32(m.col.X) + 0.5, float32(m.col.Z) + 0.5},
		stop:   true,
	}
	switch m.phase {
	case surfacePhaseAimPlace, surfacePhaseWaitPlace:
		g.look = protocol.Option(mgl32.Vec3{float32(m.col.X) + 0.5, float32(m.col.Y), float32(m.col.Z) + 0.5})
	case surfacePhaseJumpPlace:
		g.look = protocol.Option(mgl32.Vec3{float32(m.col.X) + 0.5, float32(m.col.Y), float32(m.col.Z) + 0.5})
		g.jumpNow = true
	case surfacePhaseSwim:
		g.swimUp = true
	}
	return g
}

func (m *Surface) startBreak(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, name string, cls miner.Class) {
	slot, ok := m.toolSlotFor(w, name, cls)
	if !ok {
		return
	}
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
	}
	it := w.Inventory[slot]
	ticks, ok := breakTicksFor(w, name, it)
	if !ok {
		return
	}
	bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face := faceToward(p.Position, bpos)
	m.breakSlot = slot
	m.breakTool = w.ItemName(it)
	m.breaker.start(p, bpos, ticks, face)
}

func (m *Surface) pickMinDurability() int {
	if m.pickReserve != nil && m.pickReserve.Value > 0 {
		return max(m.pickReserve.Value, 10)
	}
	return 20
}

func (m *Surface) pickSlot(w *World) (int, bool) {
	return minerPickFor(w, false, false, m.pickMinDurability())
}

func (m *Surface) toolSlotFor(w *World, blockName string, cls miner.Class) (int, bool) {
	if cls != miner.Ore {
		if preferred := preferredTools(blockName); len(preferred) > 0 && preferred[0] != "pickaxe" {
			if slot := bestDurableHotbarTool(w, preferred, m.pickMinDurability()); slot >= 0 {
				return slot, true
			}
		}
	}
	return m.pickSlot(w)
}

func (m *Surface) hasRouteStep() bool {
	return m.stepIdx >= 0 && m.stepIdx < len(m.route)
}

func (m *Surface) reached(w *World, feet miner.Pos) (string, bool) {
	if ty, ok := m.effectiveTargetY(); ok {
		if feet.Y >= ty {
			return fmt.Sprintf("reached target Y=%d (%d blocks placed)", feet.Y, m.blocksPlaced), true
		}
		return "", false
	}
	if surfaceOpenSkyAbove(w, feet) {
		return fmt.Sprintf("reached the surface at (%d, %d, %d) (+%d blocks)", feet.X, feet.Y, feet.Z, m.blocksPlaced), true
	}
	return "", false
}

func (m *Surface) trySidestep(ctx Ctx, w *World, feet miner.Pos, hazard string) bool {
	if m.sidesteps >= surfaceMaxSidesteps {
		return false
	}
	opts := miner.DefaultOptions()
	opts.MinY, opts.MaxY = feet.Y, feet.Y
	opts.AllowStepUp = false
	opts.MaxExpansions = 2000
	g := miner.NewCachedGrid(minerBlockLookup(w), nil)

	dirs := [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}}
	for _, dist := range []int32{2, 3, 1} {
		for _, d := range dirs {
			goal := miner.Pos{X: feet.X + d.X*dist, Y: feet.Y, Z: feet.Z + d.Z*dist}
			if surfaceCeilingHazard(w, goal) != "" {
				continue
			}
			plan, ok := miner.PlanTo(g, feet, d, goal, opts)
			if ok && len(plan.Steps) > 0 {
				m.sidesteps++
				m.phase = surfacePhaseIdle
				m.placeTries = 0
				m.route = plan.Steps
				m.stepIdx = 0
				m.lastProgressTick = m.tickCount
				if ctx != nil {
					_ = ctx.Say(fmt.Sprintf("Surface: %s — sidestepping to (%d, %d, %d).", hazard, goal.X, goal.Y, goal.Z))
				}
				return true
			}
		}
	}
	return false
}

func (m *Surface) stageBlockToHotbar(ctx Ctx, w *World, src int) bool {
	dst, ok := minerHotbarDest(w)
	if !ok || ctx == nil {
		return false
	}
	srcItem, dstItem := w.Inventory[src], w.Inventory[dst]
	if srcItem.Stack.Count == 0 {
		return false
	}
	var act protocol.StackRequestAction
	if dstItem.Stack.Count == 0 {
		act = &protocol.PlaceStackRequestAction{
			Count:       byte(srcItem.Stack.Count),
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	} else {
		act = &protocol.SwapStackRequestAction{
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	}
	reqID := w.Inv.NextRequestID()
	m.invBusy = true
	w.Inventory[src], w.Inventory[dst] = dstItem, srcItem
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: dstItem})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: srcItem})

	undo := func() {
		w.Inventory[src], w.Inventory[dst] = srcItem, dstItem
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: srcItem})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: dstItem})
		m.invBusy = false
		m.invFails++
	}
	done := func(r protocol.ItemStackResponse) {
		m.invBusy = false
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		w.applyStackSlots(ctx, r)
	}
	req := protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, undo, done); err != nil {
		undo()
		return false
	}
	return true
}

// surfaceInWater reports whether the player's feet or head cell is currently in water.
func surfaceInWater(w *World, feet miner.Pos) bool {
	if w == nil {
		return false
	}
	if name, ok := w.Block(feet.X, feet.Y, feet.Z); ok && miner.Classify(name) == miner.Water {
		return true
	}
	if name, ok := w.Block(feet.X, feet.Y+1, feet.Z); ok && miner.Classify(name) == miner.Water {
		return true
	}
	return false
}

// surfaceOpenSkyAbove reports whether every loaded block from feet.Y+2 through feet.Y+surfaceSkyCheck
// is clear (Air or Passable), indicating the player has broken through to open sky.
func surfaceOpenSkyAbove(w *World, feet miner.Pos) bool {
	if w == nil || feet.Y < surfaceMinSkyY {
		return false
	}
	// If swimming in water, head must also be clear of water before we count as on top of the surface.
	if name, ok := w.Block(feet.X, feet.Y+1, feet.Z); ok && miner.Classify(name) == miner.Water {
		return false
	}
	for dy := int32(2); dy <= surfaceSkyCheck; dy++ {
		y := feet.Y + dy
		if y > 319 {
			break
		}
		name, ok := w.Block(feet.X, y, feet.Z)
		if !ok {
			return false
		}
		c := miner.Classify(name)
		if c != miner.Air && c != miner.Passable {
			return false
		}
	}
	return true
}

// surfaceCeilingHazard checks whether digging ceil = (feet.X, feet.Y+2, feet.Z) is safe.
// Water is permitted at Y >= 40 (or when already in water) so Surface can break into rivers/oceans and swim up.
// Lava is NEVER permitted.
func surfaceCeilingHazard(w *World, feet miner.Pos) string {
	allowWater := feet.Y >= 40 || surfaceInWater(w, feet)
	ceil := miner.Pos{X: feet.X, Y: feet.Y + 2, Z: feet.Z}
	name, ok := w.Block(ceil.X, ceil.Y, ceil.Z)
	if !ok {
		return "unloaded ceiling"
	}
	cls := miner.Classify(name)
	switch cls {
	case miner.Air, miner.Passable, miner.Solid, miner.Ore, miner.Falling:
	case miner.Water:
		if !allowWater {
			return "water overhead"
		}
	case miner.Lava:
		return "lava overhead"
	case miner.Unbreakable:
		return "unbreakable block overhead (" + strings.TrimPrefix(name, "minecraft:") + ")"
	default:
		return "hazard overhead (" + strings.TrimPrefix(name, "minecraft:") + ")"
	}
	for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		nb := miner.Pos{X: ceil.X + d.X, Y: ceil.Y, Z: ceil.Z + d.Z}
		nname, nok := w.Block(nb.X, nb.Y, nb.Z)
		if !nok {
			return "unloaded block beside ceiling"
		}
		switch miner.Classify(nname) {
		case miner.Lava:
			return "lava beside ceiling"
		case miner.Water:
			if !allowWater {
				return "water beside ceiling"
			}
		}
	}
	for dy := int32(1); dy <= surfaceFluidAbove; dy++ {
		aboveY := ceil.Y + dy
		if aboveY > 319 {
			break
		}
		aname, aok := w.Block(ceil.X, aboveY, ceil.Z)
		if !aok {
			if dy == 1 {
				return "unloaded block above ceiling"
			}
			break
		}
		switch miner.Classify(aname) {
		case miner.Lava:
			return "lava above ceiling"
		case miner.Water:
			if !allowWater {
				return "water above ceiling"
			}
		}
	}
	return ""
}

// surfaceAnyBlockSlot returns a hotbar slot (0-8) with a building block if present,
// otherwise a main inventory slot (9-35), or -1 if no building blocks remain.
func surfaceAnyBlockSlot(w *World) int {
	if s := minerSealSlot(w); s >= 0 {
		return s
	}
	if w == nil {
		return -1
	}
	best, bestN := -1, 0
	for i := 9; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && minerSealBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] && int(it.Stack.Count) > bestN {
			best, bestN = i, int(it.Stack.Count)
		}
	}
	return best
}
