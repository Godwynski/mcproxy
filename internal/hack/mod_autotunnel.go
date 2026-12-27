package hack

import (
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	tunnelWatchdogTicks     = 80   // 4s at 20 Hz without break/step progress -> halt
	tunnelChunkWaitTicks    = 60   // 3s waiting for unloaded chunks before halting
	tunnelBridgeConfirmWait = 20   // 1s waiting for server UpdateBlock after bridging
	tunnelDebrisRadius      = 3    // shell/ahead radius for ancient_debris notifications
	tunnelMaxDetourNodes    = 1024 // BFS cap for horizontal hazard detours
	tunnelRetreatSteps      = 3    // max breadcrumb cells to back off on emergency lava/fire
)

type tunnelState uint8

const (
	tunnelStateHalted tunnelState = iota
	tunnelStateActive
	tunnelStateRetreat
	tunnelStateHome
)

func (s tunnelState) String() string {
	switch s {
	case tunnelStateActive:
		return "tunneling"
	case tunnelStateRetreat:
		return "retreating"
	case tunnelStateHome:
		return "going home"
	default:
		return "halted"
	}
}

type tunnelStep struct {
	Feet   miner.Pos
	Dir    miner.Pos
	Bridge bool
	Kind   miner.StepKind // planned debris routes step up and down too
	// Planned steps come from the 3D debris route search and are re-checked with miner.CheckStep.
	Planned bool
}

type tunnelBridgeState struct {
	active  bool
	target  miner.Pos // air block at feet.Y-1 to fill
	support miner.Pos // solid block clicked on side face
	face    int32
	clicked mgl32.Vec3
	slot    int
	restore int
	aimed   int
	wait    int
	plug    bool // target is lava next to a block about to be mined, not a floor gap
}

// tunnelPlaceBlocks expands minerSealBlocks with common Nether and End blocks so
// tunneling can bridge safe floor gaps or seal sudden lava leaks automatically.
var tunnelPlaceBlocks = func() map[string]bool {
	m := make(map[string]bool, len(minerSealBlocks)+6)
	for k := range minerSealBlocks {
		m[k] = true
	}
	for _, b := range []string{"blackstone", "polished_blackstone", "basalt", "smooth_basalt", "cobbled_basalt", "nether_brick", "end_stone"} {
		m[b] = true
	}
	return m
}()

// AutoTunnel safely digs a 1x2 forward tunnel, mines Ancient Debris, or builds a 3x3 enclosed
// Nether tunnel using packet movement and server-authoritative block breaking/placing, detouring
// around lava, fire, magma, falling gravel, and bridging safe floor gaps.
type AutoTunnel struct {
	*Base

	mode           *EnumSetting
	direction      *EnumSetting
	length         *IntSetting
	lavaMargin     *IntSetting
	detour         *BoolSetting
	detourRange    *IntSetting
	bridgeGaps     *BoolSetting
	sealLava       *BoolSetting
	stopOnDebris   *BoolSetting
	debrisMode     bool
	boreMode       bool
	targetLen      int    // blocks to dig when this run goes to a place; 0 = the settings decide
	customBlock    string // a filler that is not in block_source's list; choosing one there clears it
	bore           boreEngine
	prevBorePos    mgl32.Vec3
	hasPrevBorePos bool
	avoidMobs      *BoolSetting
	minHealth      *IntSetting
	pickReserve    *IntSetting
	foodReserve    *IntSetting
	quitOnStop     *BoolSetting

	// 3x3 Tunnel & Surroundings settings.
	walkMode         *EnumSetting
	pace             *EnumSetting
	slope            *EnumSetting
	tunnelWidth      *IntSetting
	tunnelHeight     *IntSetting
	digInterior      *BoolSetting
	clearLava        *BoolSetting
	buildFloor       *BoolSetting
	buildWalls       *BoolSetting
	buildCeiling     *BoolSetting
	buildCorners     *BoolSetting
	blockSource      *EnumSetting
	airPlace         *BoolSetting
	boreReach        *IntSetting
	lookahead        *IntSetting
	placePerTick     *IntSetting
	boreStopOnDebris *BoolSetting
	mendPick         *BoolSetting

	mgr            *Manager
	pup            *puppet
	state          tunnelState
	statusNote     string
	haltReason     string
	origin         miner.Pos
	dir            miner.Pos // locked cardinal tunnel heading
	targetY        int32
	route          []tunnelStep
	breadcrumbs    miner.Breadcrumbs
	bridge         tunnelBridgeState
	seal           minerSeal
	breaker        blockBreaker
	breakSlot      int
	breakTool      string
	breakBlockName string
	breakStartPick int
	walking        bool
	lastDir        miner.Pos

	clientYaw, clientPitch float32
	lastHP                 float32
	hasLastHP              bool

	tickCount        uint64
	lastProgressTick uint64
	chunkWaitSince   uint64
	chunkWaiting     bool

	startTime       time.Time
	blocksDug       int
	advanced        int
	detours         int
	debrisSeen      map[miner.Pos]bool
	retreatReason   string
	borrowedRestore int

	// Ancient Debris mode.
	debrisSkip    map[miner.Pos]uint64 // Ancient Debris block -> tick it may be tried again (MaxUint64: never)
	skipNew       int                  // debris given up for good and not told yet; skipFirst and skipWhy are the first of them
	skipFirst     miner.Pos
	skipWhy       string
	skipSayAt     uint64
	skipHold      bool
	plugOK        map[miner.Pos]miner.Pos // lava cell approved for plugging -> debris block it guards
	lavaIdx       map[[2]int32][]int32    // lava Ys by column around the player (see rescanDebris)
	lavaIdxOn     bool
	debrisIdx     miner.OreIndex  // Ancient Debris in the chunk cache around the player
	debrisScanAt  uint64          // tick of the next debris/lava rescan
	replan        bool            // a nearer debris showed up: plan again at the next step
	planCh        chan debrisPlan // route search running off the tick
	goal          miner.Pos       // the Ancient Debris block the planned route leads to
	hasGoal       bool
	debrisMined   int
	shellDebris   bool
	debrisConfirm tunnelDebrisConfirm
	debrisPickup  tunnelDebrisPickup
	drop          tunnelDropState
	dropCooldown  int
	stageBusy     bool
	stageFails    int

	// Saved way out (see mod_autotunnel_trail.go).
	configDir    string
	targetID     string
	trail        []miner.Pos
	trailDim     int32
	trailUnsaved int
	trailKeep    bool               // the saved file could not be read: never overwrite it
	walked       map[miner.Pos]bool // body cells of this tunnel: count as walls and ceiling, never floor
	autoHome     bool               // the run itself turned home (pickaxe worn), so its end still quits
}

func init() { Register(func() Module { return NewAutoTunnel() }) }

// NewAutoTunnel returns a disabled, transient AutoTunnel module.
func NewAutoTunnel() *AutoTunnel {
	b := NewBase("autotunnel", "Tunnel", CatWorld,
		"Safe 1×2, Ancient Debris, and 3×3 enclosed Nether tunnels: avoids/detours around lava, fire, and gravel, bridges gaps, and spots Ancient Debris.")
	m := &AutoTunnel{
		Base:            b,
		mode:            b.Enum("mode", "Mode", "regular", "regular", "debris", "3x3"),
		direction:       b.Enum("direction", "Direction", "facing", "facing", "facing8", "north", "south", "east", "west", "ne", "nw", "se", "sw", "follow"),
		length:          b.Int("length", "Length (0=endless)", 0, 0, 2000),
		lavaMargin:      b.Int("lava_margin", "Lava Margin", 2, 1, 4),
		detour:          b.Bool("detour", "Detour Around Lava", true),
		detourRange:     b.Int("detour_range", "Detour Range", 6, 2, 12),
		bridgeGaps:      b.Bool("bridge_gaps", "Bridge Safe Gaps", true),
		sealLava:        b.Bool("seal_lava", "Seal Lava Leaks", true),
		stopOnDebris:    b.Bool("stop_on_debris", "Stop On Ancient Debris", false),
		avoidMobs:       b.Bool("avoid_mobs", "Avoid Hostile Mobs", true),
		minHealth:       b.Int("min_health", "Min Health", 10, 1, 20),
		pickReserve:     b.Int("pick_reserve", "Pickaxe Reserve", 30, 1, 200),
		foodReserve:     b.Int("food_reserve", "Keep food", 1, 0, 64),
		quitOnStop:      b.Bool("quit_on_stop", "Quit When Stopped", false),
		debrisSeen:      make(map[miner.Pos]bool),
		borrowedRestore: -1,
	}
	b.Section("3×3 Tunnel & Surroundings")
	m.walkMode = b.Enum("walk_mode", "Walk Mode", "auto", "auto", "manual")
	m.pace = b.Enum("pace", "Pace", "walk", "walk", "sprint", "sprint_jump")
	m.slope = b.Enum("slope", "Slope", "flat", "flat", "up", "down")
	m.tunnelWidth = b.Int("tunnel_width", "Tunnel Width", 3, 1, 5)
	m.tunnelHeight = b.Int("tunnel_height", "Tunnel Height", 3, 2, 4)
	m.digInterior = b.Bool("dig_interior", "Dig Interior", true)
	m.clearLava = b.Bool("clear_lava", "Clear Lava (Place & Dig)", true)
	m.buildFloor = b.Bool("build_floor", "Build Floor", true)
	m.buildWalls = b.Bool("build_walls", "Build Walls", true)
	m.buildCeiling = b.Bool("build_ceiling", "Build Ceiling", true)
	m.buildCorners = b.Bool("build_corners", "Build Shell Corners", true)
	m.blockSource = b.Enum("block_source", "Filler Block", "auto", "auto", "held", "netherrack", "blackstone", "basalt", "cobblestone")
	m.blockSource.onSet = func() { m.customBlock = "" }
	m.airPlace = b.Bool("air_place", "Air Place Fallback", false)
	m.boreReach = b.Int("bore_reach", "Place Reach (blocks)", 5, 3, 7)
	m.lookahead = b.Int("lookahead", "Lookahead Slices", 4, 1, 6)
	m.placePerTick = b.Int("place_per_tick", "Blocks Placed / Tick", 8, 1, 16)
	m.boreStopOnDebris = b.Bool("bore_stop_on_debris", "3×3 Stop on Debris", false)
	m.mendPick = b.Bool("mend_pick", "Auto-mend Pickaxe (Quartz XP)", true)
	return m
}

// Transient prevents AutoTunnel from auto-starting on join.
func (m *AutoTunnel) Transient() {}

// Commands returns chat commands owned by AutoTunnel.
func (m *AutoTunnel) Commands() []string { return []string{".autotunnel"} }

func (m *AutoTunnel) setManager(mgr *Manager) { m.mgr = mgr }

func (m *AutoTunnel) active() bool {
	return m.Enabled() && m.state != tunnelStateHalted
}

func (m *AutoTunnel) movementConflict(w *World) string {
	if w != nil {
		if name := w.Self.MoveConflictName(moveOwnerAutoTunnel); name != "" {
			return name
		}
	}
	if m.mgr != nil {
		if mod, ok := m.mgr.byID["freecam"]; ok && mod.Enabled() {
			return "Freecam"
		}
	}
	return ""
}

func (m *AutoTunnel) resetRun(w *World, mode string) error {
	debrisMode := mode == "debris"
	boreMode := mode == "3x3"

	if c := m.movementConflict(w); c != "" {
		return fmt.Errorf("stop %s before starting Tunnel", c)
	}
	if w != nil && w.Self.Dead {
		return fmt.Errorf("you are dead")
	}
	if w != nil && m.minHealth != nil && w.Self.Health > 0 && w.Self.Health <= float32(m.minHealth.Value) {
		return fmt.Errorf("health %.0f is at or below min_health (%d)", w.Self.Health, m.minHealth.Value)
	}
	if w != nil && w.Self.Hunger <= 1 {
		return fmt.Errorf("hunger %.0f is at or below 1", w.Self.Hunger)
	}
	if w != nil && m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := tunnelFoodCount(w); n <= m.foodReserve.Value {
			return fmt.Errorf("only %d food left, and Keep food is %d", n, m.foodReserve.Value)
		}
	}

	var dx, dz int32
	if boreMode {
		dx, dz = m.resolvedDir8(w)
	} else {
		dx, dz = m.resolvedDir(w)
		if debrisMode && w != nil {
			// Debris mode goes to the nearest safe debris in any direction; facing only sets where it
			// explores while none is in range.
			dx, dz = cardinalForward(w.Self.Yaw)
		}
	}
	origin := miner.Pos{}
	yaw := float32(0)
	if w != nil {
		origin = selfFeetPos(w)
		yaw = w.Self.Yaw
	}
	dir := miner.Pos{X: dx, Z: dz}
	if debrisMode {
		if w == nil || w.Self.Dimension != packet.DimensionNether {
			return fmt.Errorf("Ancient Debris mode can only start in the Nether")
		}
		if _, reason := tunnelToolFor(w, "minecraft:ancient_debris", m.pickReserve.Value); reason != "" {
			return fmt.Errorf("Ancient Debris pickaxe: %s", reason)
		}
		if tunnelAnyBridgeSlot(w) < 0 {
			return fmt.Errorf("carry netherrack or cobblestone in your inventory; it is used to block lava")
		}
		// The starting cell may connect to the tunnel behind the player, or sit in a covered-ceiling
		// pocket/junction (solid floor + ceiling at origin) facing solid rock ahead.
		m.loadWalked(w)
		back := tunnelAdd(origin, miner.Pos{X: -dx, Z: -dz})
		fwd := tunnelAdd(origin, dir)
		if reason := m.coveredTunnelShell(w, origin, back, fwd); reason != "" {
			floorName, floorOK := m.tunnelBlock(w, tunnelAbove(origin, -1))
			ceilName, ceilOK := m.tunnelBlock(w, tunnelAbove(origin, 2))
			originRoofed := floorOK && ceilOK && tunnelSupports(miner.Classify(floorName)) && tunnelSupports(miner.Classify(ceilName))
			if !originRoofed || m.coveredTunnelShell(w, fwd, origin) != "" {
				return fmt.Errorf("start inside a covered 1×2 tunnel: %s", reason)
			}
		}
	}
	if w != nil {
		m.lastHP = w.Self.Health
		m.hasLastHP = true
	} else {
		m.lastHP = 0
		m.hasLastHP = false
	}

	m.state = tunnelStateActive
	m.debrisMode = debrisMode
	m.boreMode = boreMode
	m.targetLen = 0
	m.autoHome = false
	m.origin = origin
	m.dir = dir
	if boreMode {
		m.resetBore(w, origin, dir, yaw)
	} else {
		m.clearBore()
	}
	m.targetY = origin.Y
	m.lastDir = m.dir
	m.route = nil
	m.walking = false
	m.bridge = tunnelBridgeState{restore: -1}
	m.seal = minerSeal{}
	m.breaker.reset()
	m.breakSlot = -1
	m.breakTool = ""
	m.breakBlockName = ""
	m.statusNote = ""
	m.haltReason = ""
	m.retreatReason = ""
	m.chunkWaiting = false
	m.chunkWaitSince = 0
	m.tickCount = 0
	m.lastProgressTick = 0
	m.startTime = time.Now()
	m.blocksDug = 0
	m.advanced = 0
	m.detours = 0
	clear(m.debrisSeen)
	m.debrisSkip = map[miner.Pos]uint64{}
	m.skipNew, m.skipSayAt = 0, 0
	m.plugOK = map[miner.Pos]miner.Pos{}
	m.lavaIdxOn = false
	m.debrisIdx = miner.OreIndex{}
	m.debrisScanAt = 0
	m.replan = false
	m.planCh = nil
	m.hasGoal = false
	m.debrisMined = 0
	m.shellDebris = false
	m.debrisConfirm = tunnelDebrisConfirm{}
	m.debrisPickup = tunnelDebrisPickup{}
	m.drop = tunnelDropState{}
	m.dropCooldown = 0
	m.stageBusy = false
	m.stageFails = 0
	m.breadcrumbs = miner.Breadcrumbs{}
	if w != nil {
		m.breadcrumbs.Push(origin)
		m.startTrail(w, origin)
	}
	if m.pup == nil {
		m.pup = newPuppet()
	} else if m.pup.engaged {
		m.pup.release(nil, w, yaw, 0)
	}
	m.syncWorldState(w)
	return nil
}

func (m *AutoTunnel) resolvedDir(w *World) (int32, int32) {
	if m.direction != nil {
		switch strings.ToLower(m.direction.Value) {
		case "north":
			return 0, -1
		case "south":
			return 0, 1
		case "east":
			return 1, 0
		case "west":
			return -1, 0
		}
	}
	if w != nil {
		return cardinalForward(w.Self.Yaw)
	}
	return 0, 1
}

// resolvedDir8 returns the 8-way heading used in 3x3 bore mode (supporting diagonals, facing8, and follow).
func (m *AutoTunnel) resolvedDir8(w *World) (int32, int32) {
	if m.direction != nil {
		switch strings.ToLower(m.direction.Value) {
		case "north":
			return 0, -1
		case "south":
			return 0, 1
		case "east":
			return 1, 0
		case "west":
			return -1, 0
		case "ne":
			return 1, -1
		case "nw":
			return -1, -1
		case "se":
			return 1, 1
		case "sw":
			return -1, 1
		case "facing8", "follow":
			if w != nil {
				return octantForward(w.Self.Yaw)
			}
			return 0, 1
		}
	}
	if w != nil {
		return cardinalForward(w.Self.Yaw)
	}
	return 0, 1
}

func octantForward(yaw float32) (int32, int32) {
	// Normalize yaw to [0, 360). Minecraft yaw: 0=+Z (South), 90=-X (West), 180=-Z (North), 270=+X (East).
	y := math.Mod(float64(yaw), 360)
	if y < 0 {
		y += 360
	}
	switch {
	case y >= 22.5 && y < 67.5:
		return -1, 1
	case y >= 67.5 && y < 112.5:
		return -1, 0
	case y >= 112.5 && y < 157.5:
		return -1, -1
	case y >= 157.5 && y < 202.5:
		return 0, -1
	case y >= 202.5 && y < 247.5:
		return 1, -1
	case y >= 247.5 && y < 292.5:
		return 1, 0
	case y >= 292.5 && y < 337.5:
		return 1, 1
	default:
		return 0, 1
	}
}

func dirLabel(dx, dz int32) string {
	switch {
	case dx > 0 && dz < 0:
		return "ne"
	case dx < 0 && dz < 0:
		return "nw"
	case dx > 0 && dz > 0:
		return "se"
	case dx < 0 && dz > 0:
		return "sw"
	case dx > 0:
		return "east"
	case dx < 0:
		return "west"
	case dz > 0:
		return "south"
	case dz < 0:
		return "north"
	default:
		return "unknown"
	}
}

func (m *AutoTunnel) syncWorldState(w *World) {
	if w == nil {
		return
	}
	active := m.active()
	w.Self.setBreaking(breakOwnerAutoTunnel, active && m.breaker.active)
	w.Self.setToolJob(toolJobAutoTunnel, active)
	w.Self.setMoveOwner(moveOwnerAutoTunnel, active)
	borrowing := active && ((m.bridge.active && m.bridge.restore >= 0) || m.borrowedRestore >= 0 ||
		(m.boreMode && (m.bore.swapSettle > 0 || m.bore.places.len() > 0)))
	w.Self.setSlotBorrow(slotBorrowAutoTunnel, borrowing)
}

func (m *AutoTunnel) OnEnable(_ Ctx, w *World) error {
	mode := "regular"
	if m.mode != nil && m.mode.Value != "" {
		mode = m.mode.Value
	}
	return m.resetRun(w, mode)
}

func (m *AutoTunnel) OnDisable(ctx Ctx, w *World) error {
	m.clearBore()
	m.breaker.abort()
	m.route = nil
	m.walking = false
	m.seal = minerSeal{}
	restore := m.borrowedRestore
	if m.bridge.active && m.bridge.restore >= 0 {
		restore = m.bridge.restore
	}
	m.bridge = tunnelBridgeState{restore: -1}
	m.borrowedRestore = -1
	m.shellDebris = false
	m.debrisConfirm = tunnelDebrisConfirm{}
	m.debrisPickup = tunnelDebrisPickup{}
	m.drop = tunnelDropState{}
	m.stageBusy = false
	m.state = tunnelStateHalted
	m.saveTrail()
	if w != nil {
		m.releasePuppet(ctx, w)
		if restore >= 0 && !w.Self.Dead && restore < 9 && w.Self.HeldSlot != restore && !w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) {
			equipHotbarSlot(ctx, w, restore)
		}
		m.syncWorldState(w)
	}
	return nil
}

func (m *AutoTunnel) halt(ctx Ctx, w *World, reason string, warn bool) {
	wasHalted := m.state == tunnelStateHalted
	wasHome := m.state == tunnelStateHome
	m.clearBore()
	m.breaker.abort()
	m.route = nil
	m.walking = false
	m.seal = minerSeal{}
	restore := m.borrowedRestore
	if m.bridge.active && m.bridge.restore >= 0 {
		restore = m.bridge.restore
	}
	m.bridge = tunnelBridgeState{restore: -1}
	m.borrowedRestore = -1
	m.shellDebris = false
	m.debrisConfirm = tunnelDebrisConfirm{}
	m.debrisPickup = tunnelDebrisPickup{}
	m.drop = tunnelDropState{}
	m.stageBusy = false
	m.state = tunnelStateHalted
	m.haltReason = reason
	m.statusNote = reason
	m.saveTrail()
	if w != nil {
		m.releasePuppet(ctx, w)
		if restore >= 0 && !w.Self.Dead && restore < 9 && w.Self.HeldSlot != restore && !w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) {
			equipHotbarSlot(ctx, w, restore)
		}
		m.syncWorldState(w)
	}
	m.setEnabled(false)
	if !wasHalted && reason != "" && ctx != nil {
		prefix := "§eTunnel:§r "
		if warn {
			prefix = "§cTunnel:§r "
		}
		_ = ctx.Say(prefix + reason)
		if warn && w != nil {
			_ = ctx.SendToClient(&packet.PlaySound{
				SoundName:                "note.bass",
				Position:                 w.Self.Pos,
				Volume:                   1.0,
				Pitch:                    0.55,
				BypassListenerRangeCheck: true,
			})
		}
		// Unattended runs leave rather than stand still in the tunnel; the walk home is user-driven.
		// Inventory full stops tunneling without disconnecting so the player can inspect/clear slots.
		if m.quitOnStop.Value && (!wasHome || m.autoHome) && !strings.HasPrefix(reason, "inventory full") {
			_ = ctx.SendToClient(&packet.Disconnect{Message: "Tunnel stopped: " + reason})
		}
	}
}

func (m *AutoTunnel) releasePuppet(ctx Ctx, w *World) {
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
}

func (m *AutoTunnel) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.pup != nil && m.pup.onServer(w, pk) {
		return nil, true
	}
	if m.boreMode {
		switch p := pk.(type) {
		case *packet.UpdateBlock:
			if p.Layer == 0 {
				m.bore.onBlockUpdate(w, p.Position, p.NewBlockRuntimeID)
			}
		case *packet.UpdateSubChunkBlocks:
			for _, ch := range p.Blocks {
				m.bore.onBlockUpdate(w, ch.BlockPos, ch.BlockRuntimeID)
			}
		case *packet.InventoryContent, *packet.InventorySlot, *packet.InventoryTransaction:
			m.bore.places.uses.observe(w)
		}
	}
	switch p := pk.(type) {
	case *packet.Respawn:
		m.halt(ctx, w, "respawned", false)
	case *packet.ChangeDimension:
		m.halt(ctx, w, "changed dimension", false)
	case *packet.SetHealth:
		if p.Health <= 0 {
			m.halt(ctx, w, "player died", true)
		}
	}
	return pk, false
}

func (m *AutoTunnel) OnTick(ctx Ctx, w *World) error {
	m.tickCount++
	if m.dropCooldown > 0 {
		m.dropCooldown--
	}
	if !m.Enabled() {
		return nil
	}
	if w.Self.Dead {
		m.halt(ctx, w, "player died", true)
		return nil
	}
	if m.state == tunnelStateHalted {
		m.syncWorldState(w)
		return nil
	}
	if m.boreOnTick(ctx, w) {
		return nil
	}
	// Check vitals/health/damage & mobs/fluids even before PlayerAuthInput arrives.
	if m.checkEmergencyTick(ctx, w) {
		return nil
	}
	// Auto-pull lava-plugging/bridging blocks from main inventory into hotbar when needed.
	if m.debrisMode && !m.stageBusy && tunnelBridgeSlot(w) < 0 {
		if src := tunnelAnyBridgeSlot(w); src >= 9 && m.stageFails < minerInvMaxFails {
			if m.stageBridgeToHotbar(ctx, w, src) {
				m.lastProgressTick = m.tickCount
				m.syncWorldState(w)
				return nil
			}
		}
	}
	if m.stageBusy {
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return nil
	}
	if m.tickCount-m.lastProgressTick >= tunnelWatchdogTicks {
		m.halt(ctx, w, "halted — no progress for 4s", true)
		return nil
	}
	m.syncWorldState(w)
	return nil
}

func (m *AutoTunnel) checkEmergencyTick(ctx Ctx, w *World) bool {
	if w == nil {
		return false
	}
	prevHP := m.lastHP
	h := w.Self.Health
	hurt := m.hasLastHP && h < prevHP-0.01 && w.Self.Hunger > 0
	m.lastHP, m.hasLastHP = h, true
	if hurt && m.state != tunnelStateHome {
		reason := m.describeDamage(w, prevHP, h)
		slog.Warn("autotunnel damage", "reason", reason, "pos", w.Self.Pos)
		m.startEmergencyRetreat(ctx, w, reason)
		return true
	}
	if int(h) <= m.minHealth.Value && h > 0 {
		m.halt(ctx, w, fmt.Sprintf("low health (%.1f <= %d)", h, m.minHealth.Value), true)
		return true
	}
	if m.state == tunnelStateHome {
		return false // out of food is a reason to go home, not to stay down here
	}
	if w.Self.Hunger <= 1 {
		m.halt(ctx, w, fmt.Sprintf("low hunger (%.0f <= 1)", w.Self.Hunger), true)
		return true
	}
	if m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := tunnelFoodCount(w); n <= m.foodReserve.Value {
			m.halt(ctx, w, fmt.Sprintf("low food: %d left, and Keep food is %d", n, m.foodReserve.Value), true)
			return true
		}
	}
	return false
}

// tunnelFoodCount returns total edible food items across the player's inventory (0..35).
func tunnelFoodCount(w *World) int {
	if w == nil {
		return 0
	}
	total := 0
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && autoeatIsFood(w.ItemName(it)) {
			total += int(it.Stack.Count)
		}
	}
	return total
}

// tunnelHasPartialStack reports whether any inventory slot (0..35) holds shortName with room to stack (< 64).
func tunnelHasPartialStack(w *World, shortName string) bool {
	if w == nil {
		return false
	}
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && it.Stack.Count < 64 && strings.TrimPrefix(w.ItemName(it), "minecraft:") == shortName {
			return true
		}
	}
	return false
}

// describeDamage builds a compact diagnostic string for health drops (HP delta, body/floor blocks, nearby mobs).
func (m *AutoTunnel) describeDamage(w *World, prevHP, curHP float32) string {
	feet := selfFeetPos(w)
	blk := func(p miner.Pos) string {
		if name, ok := w.Block(p.X, p.Y, p.Z); ok {
			return strings.TrimPrefix(name, "minecraft:")
		}
		return "?"
	}
	parts := []string{
		fmt.Sprintf("%.1f->%.1f", prevHP, curHP),
		"head=" + blk(tunnelAbove(feet, 1)),
		"feet=" + blk(feet),
		"floor=" + blk(tunnelAbove(feet, -1)),
	}
	var mobs []string
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || !e.IsHostile() {
			continue
		}
		dist := w.Self.Pos.Sub(e.Pos).Len()
		if dist <= 12 {
			mobs = append(mobs, fmt.Sprintf("%s@%.1f", strings.TrimPrefix(e.Type, "minecraft:"), dist))
		}
	}
	if len(mobs) > 0 {
		slices.Sort(mobs)
		parts = append(parts, "mobs="+strings.Join(mobs, ","))
	}
	return fmt.Sprintf("took damage while tunneling (%s)", strings.Join(parts, "; "))
}

func tunnelAdd(a, b miner.Pos) miner.Pos          { return miner.Pos{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z} }
func tunnelAbove(p miner.Pos, dy int32) miner.Pos { return miner.Pos{X: p.X, Y: p.Y + dy, Z: p.Z} }

func tunnelClear(c miner.Class) bool { return c == miner.Air || c == miner.Passable }
func tunnelBreakable(c miner.Class) bool {
	return c == miner.Solid || c == miner.Ore || c == miner.Falling
}

// tunnelFloorAt reports whether the block at p can be stood on: solid, or gravel or sand that rests on
// something, as the route planner has it.
func tunnelFloorAt(w *World, p miner.Pos) bool {
	name, ok := w.Block(p.X, p.Y, p.Z)
	if !ok {
		return false
	}
	c := miner.Classify(name)
	if c == miner.Falling {
		below, ok := w.Block(p.X, p.Y-1, p.Z)
		bc := miner.Classify(below)
		return ok && (tunnelSupports(bc) || bc == miner.Falling)
	}
	return tunnelSupports(c)
}

func tunnelSupports(c miner.Class) bool {
	return c == miner.Solid || c == miner.Ore || c == miner.Unbreakable
}
