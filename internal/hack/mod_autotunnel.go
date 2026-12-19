package hack

import (
	"container/heap"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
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

// tunnelPlaceBlocks expands minerSealBlocks with common Nether building blocks so Nether
// tunneling can bridge safe floor gaps or seal sudden lava leaks automatically.
var tunnelPlaceBlocks = func() map[string]bool {
	m := make(map[string]bool, len(minerSealBlocks)+6)
	for k := range minerSealBlocks {
		m[k] = true
	}
	for _, b := range []string{"blackstone", "polished_blackstone", "basalt", "smooth_basalt", "cobbled_basalt", "nether_bricks", "nether_brick"} {
		m[b] = true
	}
	return m
}()

// AutoTunnel safely digs a 1x2 forward tunnel, mines Ancient Debris, or builds a 3x3 enclosed
// Nether tunnel using packet movement and server-authoritative block breaking/placing, detouring
// around lava, fire, magma, falling gravel, and bridging safe floor gaps.
type AutoTunnel struct {
	*Base

	mode         *EnumSetting
	direction    *EnumSetting
	length       *IntSetting
	lavaMargin   *IntSetting
	detour       *BoolSetting
	detourRange  *IntSetting
	bridgeGaps   *BoolSetting
	sealLava     *BoolSetting
	stopOnDebris *BoolSetting
	debrisMode     bool
	boreMode       bool
	customBlock    string
	bore           boreEngine
	prevBorePos    mgl32.Vec3
	hasPrevBorePos bool
	avoidMobs    *BoolSetting
	minHealth    *IntSetting
	pickReserve  *IntSetting
	foodReserve  *IntSetting
	quitOnStop   *BoolSetting

	// 3x3 Tunnel & Surroundings settings.
	walkMode     *EnumSetting
	pace         *EnumSetting
	slope        *EnumSetting
	tunnelWidth  *IntSetting
	tunnelHeight *IntSetting
	digInterior  *BoolSetting
	clearLava    *BoolSetting
	buildFloor   *BoolSetting
	buildWalls   *BoolSetting
	buildCeiling *BoolSetting
	buildCorners *BoolSetting
	blockSource  *EnumSetting
	airPlace     *BoolSetting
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
	lavaAvoided     int
	debrisSeen      map[miner.Pos]bool
	retreatReason   string
	borrowedRestore int

	// Ancient Debris mode.
	debrisSkip    map[miner.Pos]uint64    // Ancient Debris block -> tick it may be tried again (MaxUint64: never)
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
	b := NewBase("autotunnel", "AutoTunnel", CatWorld,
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
		foodReserve:     b.Int("food_reserve", "Food Reserve", 1, 0, 64),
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

func (m *AutoTunnel) movementConflict() string {
	if m.mgr == nil {
		return ""
	}
	if mod, ok := m.mgr.byID["diamondminer"]; ok {
		if dm, ok := mod.(*DiamondMiner); ok && dm.Enabled() && dm.state != minerStateHalted {
			return "DiamondMiner"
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

func (m *AutoTunnel) resetRun(w *World, mode string) error {
	debrisMode := mode == "debris"
	boreMode := mode == "3x3"

	if c := m.movementConflict(); c != "" {
		return fmt.Errorf("stop %s before starting AutoTunnel", c)
	}
	if w != nil && w.Self.Dead {
		return fmt.Errorf("cannot start while dead")
	}
	if w != nil && m.minHealth != nil && w.Self.Health > 0 && w.Self.Health <= float32(m.minHealth.Value) {
		return fmt.Errorf("health %.0f is at or below min_health (%d)", w.Self.Health, m.minHealth.Value)
	}
	if w != nil && w.Self.Hunger <= 1 {
		return fmt.Errorf("hunger %.0f is at or below 1", w.Self.Hunger)
	}
	if w != nil && m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := tunnelFoodCount(w); n <= m.foodReserve.Value {
			return fmt.Errorf("food reserve reached (%d <= %d)", n, m.foodReserve.Value)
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
	m.statusNote = fmt.Sprintf("heading %s (%d,%d)", dirLabel(dx, dz), dx, dz)
	m.haltReason = ""
	m.retreatReason = ""
	m.chunkWaiting = false
	m.chunkWaitSince = 0
	m.tickCount = 0
	m.lastProgressTick = 0
	m.startTime = time.Now()
	m.blocksDug = 0
	m.advanced = 0
	m.lavaAvoided = 0
	clear(m.debrisSeen)
	m.debrisSkip = map[miner.Pos]uint64{}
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
	borrowing := active && ((m.bridge.active && m.bridge.restore >= 0) || m.borrowedRestore >= 0 ||
		(m.boreMode && (m.bore.swapSettle > 0 || len(m.bore.inFlight) > 0)))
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
		name := "AutoTunnel"
		if m.boreMode {
			name = "AutoTunnel (3×3)"
		}
		prefix := "§e" + name + ":§r "
		if warn {
			prefix = "§c" + name + ":§r "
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
			_ = ctx.SendToClient(&packet.Disconnect{Message: "AutoTunnel stopped: " + reason})
		}
	}
}

func (m *AutoTunnel) releasePuppet(ctx Ctx, w *World) {
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
}

func (m *AutoTunnel) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	const usage = "Usage: .autotunnel start [regular|debris|3x3] [auto|manual] [walk|sprint|sprint_jump] [flat|up|down] [facing|facing8|north|south|east|west|ne|nw|se|sw|follow] [length] | to <x> [y] <z> | block <auto|held|item> | home | drop <junk|item|slot>... | stop | status"
	if len(args) == 0 {
		if m.Enabled() {
			return ctx.Say(m.statusLine(w))
		}
		args = []string{"start"}
	}
	switch strings.ToLower(args[0]) {
	case "stop":
		_ = m.OnDisable(ctx, w)
		m.setEnabled(false)
		return ctx.Say("AutoTunnel stopped.")
	case "status":
		return ctx.Say(m.statusLine(w))
	case "home":
		return m.startHome(ctx, w)
	case "drop":
		return m.dropItems(ctx, w, args[1:])
	case "block":
		if len(args) == 1 {
			cur := m.blockSource.Value
			if m.customBlock != "" {
				return ctx.Say(fmt.Sprintf("AutoTunnel: filler block = %s (block_source=%s).", m.customBlock, cur))
			}
			return ctx.Say(fmt.Sprintf("AutoTunnel: filler block = %s.", cur))
		}
		if len(args) > 2 {
			return ctx.Say(usage)
		}
		low := strings.ToLower(args[1])
		switch low {
		case "auto", "held":
			if err := m.blockSource.Set(low); err != nil {
				return ctx.Say("AutoTunnel: " + err.Error())
			}
			m.customBlock = ""
			return ctx.Say(fmt.Sprintf("AutoTunnel: filler block set to %s.", m.blockSource.Value))
		default:
			shortName := strings.TrimPrefix(low, "minecraft:")
			if shortName == "" {
				return ctx.Say(usage)
			}
			m.customBlock = "minecraft:" + shortName
			if slices.Contains(m.blockSource.Options, shortName) {
				_ = m.blockSource.Set(shortName)
			} else {
				_ = m.blockSource.Set("auto")
			}
			return ctx.Say(fmt.Sprintf("AutoTunnel: filler block set to %s.", m.customBlock))
		}
	case "start":
		mode := "regular"
		if len(args) == 1 && m.mode != nil && m.mode.Value != "" {
			mode = m.mode.Value
		}
		sawMode := false
		for _, a := range args[1:] {
			low := strings.ToLower(a)
			switch low {
			case "debris":
				mode = "debris"
				sawMode = true
			case "regular":
				mode = "regular"
				sawMode = true
			case "3x3", "highway", "bore":
				mode = "3x3"
				sawMode = true
			case "auto", "manual":
				if m.walkMode != nil {
					if err := m.walkMode.Set(low); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "walk", "sprint", "sprint_jump":
				if m.pace != nil {
					if err := m.pace.Set(low); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "run":
				if m.pace != nil {
					if err := m.pace.Set("sprint"); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "sprintjump", "runjump", "jump":
				if m.pace != nil {
					if err := m.pace.Set("sprint_jump"); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "flat", "up", "down":
				if m.slope != nil {
					if err := m.slope.Set(low); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "stairs_up", "stairup":
				if m.slope != nil {
					if err := m.slope.Set("up"); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "stairs_down", "stairdown":
				if m.slope != nil {
					if err := m.slope.Set("down"); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				}
			case "facing", "facing8", "north", "south", "east", "west", "ne", "nw", "se", "sw", "follow":
				if err := m.direction.Set(low); err != nil {
					return ctx.Say("AutoTunnel: " + err.Error())
				}
			case "northeast":
				if err := m.direction.Set("ne"); err != nil {
					return ctx.Say("AutoTunnel: " + err.Error())
				}
			case "northwest":
				if err := m.direction.Set("nw"); err != nil {
					return ctx.Say("AutoTunnel: " + err.Error())
				}
			case "southeast":
				if err := m.direction.Set("se"); err != nil {
					return ctx.Say("AutoTunnel: " + err.Error())
				}
			case "southwest":
				if err := m.direction.Set("sw"); err != nil {
					return ctx.Say("AutoTunnel: " + err.Error())
				}
			default:
				if _, err := strconv.Atoi(a); err == nil {
					if err := m.length.Set(a); err != nil {
						return ctx.Say("AutoTunnel: " + err.Error())
					}
				} else {
					return ctx.Say(usage)
				}
			}
		}
		if err := m.resetRun(w, mode); err != nil {
			return ctx.Say("AutoTunnel: " + err.Error())
		}
		if sawMode && m.mode != nil {
			_ = m.mode.Set(mode)
		}
		m.setEnabled(true)
		m.syncWorldState(w)
		lenText := "endless"
		if m.length.Value > 0 {
			lenText = fmt.Sprintf("%d blocks", m.length.Value)
		}
		modeNote := ""
		if m.debrisMode {
			modeNote = " · covered Ancient Debris, nearest first (explores the way you face while none is in range)"
			if m.origin.Y < 8 || m.origin.Y > 22 {
				modeNote += fmt.Sprintf(" · §eY %d: most debris is at Y 8-22 (best 15)§r", m.origin.Y)
			}
		} else if m.boreMode {
			walk := "auto"
			if m.walkMode != nil {
				walk = m.walkMode.Value
			}
			pace := "walk"
			if m.pace != nil {
				pace = m.pace.Value
			}
			slope := "flat"
			if m.slope != nil {
				slope = m.slope.Value
			}
			wVal, hVal := 3, 3
			if m.tunnelWidth != nil {
				wVal = m.tunnelWidth.Value
			}
			if m.tunnelHeight != nil {
				hVal = m.tunnelHeight.Value
			}
			modeNote = fmt.Sprintf(" · %dx%d tunnel (walk=%s, pace=%s, slope=%s)", wVal, hVal, walk, pace, slope)
		}
		startedLabel := "AutoTunnel started"
		if m.boreMode {
			startedLabel = "AutoTunnel (3×3) started"
		}
		return ctx.Say(fmt.Sprintf("%s (%s, %s, lava_margin=%d)%s.",
			startedLabel, dirLabel(m.dir.X, m.dir.Z), lenText, m.lavaMargin.Value, modeNote))
	case "to":
		if w == nil || w.Self.Dead {
			return ctx.Say("AutoTunnel (3×3): join a world first.")
		}
		if len(args) != 3 && len(args) != 4 {
			return ctx.Say("Usage: .autotunnel to <x> [y] <z>")
		}
		xVal, errX := strconv.Atoi(args[1])
		var yVal, zVal int
		var hasY bool
		var errY, errZ error
		if len(args) == 3 {
			zVal, errZ = strconv.Atoi(args[2])
		} else {
			yVal, errY = strconv.Atoi(args[2])
			zVal, errZ = strconv.Atoi(args[3])
			hasY = true
		}
		if errX != nil || errY != nil || errZ != nil {
			return ctx.Say("Usage: .autotunnel to <x> [y] <z>")
		}
		from := selfFeetPos(w)
		target := miner.Pos{X: int32(xVal), Y: int32(yVal), Z: int32(zVal)}
		if !hasY {
			target.Y = from.Y
		}
		legs, slopeMode, err := borePlanLegs(from, target, hasY)
		if err != nil {
			return ctx.Say("AutoTunnel (3×3): " + err.Error())
		}
		if len(legs) == 0 {
			return ctx.Say(fmt.Sprintf("AutoTunnel (3×3): already at target (%d, %d, %d).", target.X, target.Y, target.Z))
		}
		if m.walkMode != nil {
			_ = m.walkMode.Set("auto")
		}
		if m.slope != nil {
			_ = m.slope.Set(slopeMode)
		}
		if err := m.resetRun(w, "3x3"); err != nil {
			return ctx.Say("AutoTunnel (3×3): " + err.Error())
		}
		if m.mode != nil {
			_ = m.mode.Set("3x3")
		}
		m.bore.setTarget(legs, target, hasY)
		m.dir = m.bore.dir
		totalLen := 0
		for _, leg := range legs {
			totalLen += leg.length
		}
		if m.length != nil {
			_ = m.length.Set(strconv.Itoa(totalLen))
		}
		m.setEnabled(true)
		m.syncWorldState(w)
		if hasY {
			return ctx.Say(fmt.Sprintf("AutoTunnel (3×3) started toward (%d, %d, %d) · %d leg(s), %d blocks (%s).",
				target.X, target.Y, target.Z, len(legs), totalLen, slopeMode))
		}
		return ctx.Say(fmt.Sprintf("AutoTunnel (3×3) started toward (%d, %d) · %d leg(s), %d blocks.",
			target.X, target.Z, len(legs), totalLen))
	default:
		return ctx.Say(usage)
	}
}

func (m *AutoTunnel) statusLine(w *World) string {
	dir := dirLabel(m.dir.X, m.dir.Z)
	if m.dir == (miner.Pos{}) && w != nil {
		var dx, dz int32
		if m.boreMode || (m.mode != nil && m.mode.Value == "3x3") {
			dx, dz = m.resolvedDir8(w)
		} else {
			dx, dz = m.resolvedDir(w)
		}
		dir = dirLabel(dx, dz)
	}
	target := "endless"
	if m.length.Value > 0 {
		target = fmt.Sprintf("%d", m.length.Value)
	}
	st := m.state.String()
	if !m.Enabled() {
		st = "off"
	}
	line := fmt.Sprintf("AutoTunnel [%s] dir=%s progress=%d/%s dug=%d avoided=%d",
		st, dir, m.advanced, target, m.blocksDug, m.lavaAvoided)
	if m.debrisMode {
		line += fmt.Sprintf(" debris=%d", m.debrisMined)
	}
	if m.boreMode {
		walk := "auto"
		if m.walkMode != nil {
			walk = m.walkMode.Value
		}
		pace := "walk"
		if m.pace != nil {
			pace = m.pace.Value
		}
		slope := "flat"
		if m.slope != nil {
			slope = m.slope.Value
		}
		line += fmt.Sprintf(" mode=3x3 walk=%s pace=%s slope=%s %s", walk, pace, slope, m.bore.statusSummary())
	}
	if m.statusNote != "" {
		line += " (" + m.statusNote + ")"
	}
	return line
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
			m.bore.uses.observe(w)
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
	if w.Self.Hunger <= 1 {
		m.halt(ctx, w, fmt.Sprintf("low hunger (%.0f <= 1)", w.Self.Hunger), true)
		return true
	}
	if m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := tunnelFoodCount(w); n <= m.foodReserve.Value {
			m.halt(ctx, w, fmt.Sprintf("low food (%d <= %d)", n, m.foodReserve.Value), true)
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

func (m *AutoTunnel) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.Enabled() || w.Self.Dead || m.state == tunnelStateHalted {
		m.breaker.flushAbort(p)
		m.releasePuppet(ctx, w)
		m.restoreBorrowedSlot(ctx, w)
		m.syncWorldState(w)
		return p, false
	}
	if res, drop, handled := m.boreOnClientPacket(ctx, w, p); handled {
		return res, drop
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

	m.onAuthInput(ctx, w, &q)
	if m.state == tunnelStateHalted || !m.pup.engaged {
		return &q, false
	}

	g := m.buildPuppetGoal(w)
	q.Position = p.Position
	res := m.pup.apply(ctx, w, &q, g)
	if m.pup.failed != "" {
		m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
	}
	return res, false
}

func (m *AutoTunnel) buildPuppetGoal(w *World) puppetGoal {
	if m.boreMode {
		return m.borePuppetGoal(w)
	}
	var g puppetGoal
	if pg, ok := m.debrisPickupGoal(w); ok {
		g = pg
	} else if m.walking && len(m.route) > 0 {
		var next *miner.Step
		if len(m.route) > 1 {
			s := m.route[1].minerStep()
			next = &s
		}
		g = routeGoal(m.pup.body.feet, m.route[0].minerStep(), next)
	}
	if m.breaker.active {
		bp := m.breaker.pos
		g.look = protocol.Option(mgl32.Vec3{float32(bp.X()) + 0.5, float32(bp.Y()) + 0.5, float32(bp.Z()) + 0.5})
	} else if m.bridge.active {
		sup := m.bridge.support
		g.look = protocol.Option(mgl32.Vec3{
			float32(sup.X) + m.bridge.clicked.X(),
			float32(sup.Y) + m.bridge.clicked.Y(),
			float32(sup.Z) + m.bridge.clicked.Z(),
		})
	} else if m.seal.active {
		cp := m.seal.clickPos()
		g.look = protocol.Option(mgl32.Vec3{float32(cp.X) + 0.5, float32(cp.Y) + 1, float32(cp.Z) + 0.5})
	} else if m.drop.active {
		g.look = protocol.Option(m.dropLook())
	}
	return g
}

func (m *AutoTunnel) restoreBorrowedSlot(ctx Ctx, w *World) {
	if m.borrowedRestore < 0 || w == nil {
		return
	}
	restore := m.borrowedRestore
	m.borrowedRestore = -1
	if !w.Self.Dead && restore >= 0 && restore < 9 && w.Self.HeldSlot != restore && !w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) {
		equipHotbarSlot(ctx, w, restore)
	}
}

func (m *AutoTunnel) onAuthInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	m.restoreBorrowedSlot(ctx, w)

	feet := posFromVec3(m.pup.body.feet)
	m.breadcrumbs.Push(feet)
	m.markWalked(feet) // the trail itself is recorded on step arrival: mid-jump cells are not a way home

	if m.breaker.flushAbort(p) && m.state != tunnelStateActive {
		m.syncWorldState(w)
		return
	}

	// Yield cleanly if another module owns tools/breaker/slot (except our own bridge borrow).
	if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
		if m.breaker.active {
			m.breaker.abort()
			m.breaker.flushAbort(p)
		}
		m.walking = false
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return
	}

	if m.state == tunnelStateHome {
		m.stepHome(ctx, w, p, feet)
		return
	}

	// Emergency checks on live world state (damage, fluids/fire, nearby hostiles).
	if m.state == tunnelStateActive {
		if m.checkEmergencyTick(ctx, w) {
			return
		}
		if hz := tunnelFluidHazard(w, feet); hz != "" {
			m.startEmergencyRetreat(ctx, w, hz)
			return
		}
		if mob, ok := m.nearbyHostile(w); ok {
			m.startEmergencyRetreat(ctx, w, "hostile mob nearby: "+strings.TrimPrefix(mob.Type, "minecraft:"))
			return
		}
		if !m.debrisMode && m.scanDebris(ctx, w, feet) {
			return
		}
		if m.debrisMode {
			m.rescanDebris(w, feet)
		}
	}

	// Execute emergency retreat + optional seal, then halt cleanly.
	if m.state == tunnelStateRetreat {
		m.stepRetreat(ctx, w, p, feet)
		return
	}

	// Handle manual player break actions cleanly without fighting the player.
	if actions, ok := p.BlockActions.Value(); ok {
		for _, act := range actions {
			if act.Action == protocol.PlayerActionStartBreak || act.Action == protocol.PlayerActionCrackBreak {
				m.walking = false
				m.lastProgressTick = m.tickCount
				m.syncWorldState(w)
				return
			}
		}
	}

	// Continue active break.
	if m.breaker.active {
		m.stepActiveBreak(ctx, w, p)
		return
	}

	// Advance arrived steps.
	for len(m.route) > 0 && feet == m.route[0].Feet {
		planned := m.route[0].Planned
		m.lastDir = m.route[0].Dir
		m.route = m.route[1:]
		m.pushTrail(feet)
		m.lastProgressTick = m.tickCount
		m.walking = false
		if fwd := m.forwardOffset(feet); fwd > m.advanced {
			m.advanced = fwd
		}
		// Plan again when a nearer debris showed up or the goal is gone (mined on the way, or by someone else).
		if planned && (m.replan || !isAncientDebris(w, m.goal)) {
			m.route, m.replan = nil, false
		}
		if len(m.route) == 0 {
			m.hasGoal = false
		}
		// In debris mode the length only limits targets and exploring, so a debris route is walked out.
		if m.length.Value > 0 && m.advanced >= m.length.Value && !planned {
			m.halt(ctx, w, fmt.Sprintf("completed %d-block tunnel", m.advanced), false)
			return
		}
	}

	// Active gap bridging (or lava plugging) before breaking/stepping into the next step.
	if m.bridge.active {
		m.stepBridge(ctx, w, p)
		return
	}

	if m.drop.active || (w.FreeSlots() <= 1 && m.dropCooldown == 0) {
		if m.stepDrop(ctx, w) {
			return
		}
		if w.FreeSlots() == 0 && !(m.debrisMode && tunnelHasPartialStack(w, "ancient_debris")) {
			m.halt(ctx, w, "inventory full (nothing left to drop)", true)
			return
		}
	}

	if m.stageBusy {
		m.walking = false
		m.lastProgressTick = m.tickCount
		return
	}

	// Confirm an Ancient Debris break landed server-side before moving on; retry if still there.
	if m.stepDebrisConfirm(ctx, w, p) {
		return
	}
	// Pause briefly after confirmed Ancient Debris break until the item is actually picked up.
	if m.stepDebrisPickup(ctx, w) {
		return
	}
	// Pickaxe worn down to the reserve: stop mining and walk out through our own tunnel; the reserve is
	// spent only on blocks that block the way home.
	if m.debrisMode {
		if _, why := tunnelToolFor(w, "minecraft:ancient_debris", m.pickReserve.Value); strings.Contains(why, "durability below reserve") {
			m.walkHome(ctx, w, why)
			return
		}
	}

	// Clear falling/placed block if one dropped into our current head cell.
	head := tunnelAbove(feet, 1)
	if hName, hOk := w.Block(head.X, head.Y, head.Z); hOk {
		hCls := miner.Classify(hName)
		if tunnelBreakable(hCls) {
			if m.debrisMode {
				back := tunnelAdd(feet, miner.Pos{X: -m.lastDir.X, Z: -m.lastDir.Z})
				if reason := m.coveredTunnelShell(w, feet, back); reason != "" {
					m.halt(ctx, w, reason, true)
					return
				}
			}
			if reason := m.checkDigSafety(w, head); reason != "" {
				m.halt(ctx, w, "unsafe block in head cell ("+reason+")", true)
				return
			}
			m.walking = false
			m.startBreakCell(ctx, w, p, head, hName)
			m.syncWorldState(w)
			return
		}
	}

	// Harvest any safe Ancient Debris exposed in the ceiling, floor behind us, or side walls.
	if m.debrisMode && m.tryDigShellDebris(ctx, w, p, feet) {
		return
	}

	// Need a step or detour plan? Never from mid-air: plan from the cell we land in.
	if len(m.route) == 0 && m.debrisMode && m.airborne() {
		return
	}
	if len(m.route) == 0 {
		m.planNextStep(ctx, w, feet)
		if m.state != tunnelStateActive || len(m.route) == 0 {
			return
		}
	}

	step := m.route[0]
	if step.Planned {
		m.stepPlanned(ctx, w, p, feet, step)
		return
	}
	if !adjacentHorizontal(feet, step.Feet) || step.Feet.Y != feet.Y {
		m.route = nil
		m.walking = false
		return
	}

	// 1. Check floor support or safe bridge first.
	floor := tunnelAbove(step.Feet, -1)
	fName, fOk := w.Block(floor.X, floor.Y, floor.Z)
	if !fOk {
		m.route = nil
		m.waitUnloadedOrHalt(ctx, w, "unloaded floor ahead")
		return
	}
	fCls := miner.Classify(fName)
	if !tunnelSupports(fCls) {
		if !m.debrisMode && m.bridgeGaps.Value && tunnelClear(fCls) && m.canBridgeFrom(w, feet, floor) {
			m.beginBridge(ctx, w, feet, step.Dir, floor)
			m.stepBridge(ctx, w, p)
			return
		}
		// Floor disappeared or became lava since planning: replan/detour.
		m.route = nil
		m.walking = false
		m.planNextStep(ctx, w, feet)
		return
	}

	// 2. Re-verify live safety on step column before breaking or stepping.
	if reason := m.inspectTunnelStep(w, feet, step.Feet, step.Dir, false); reason != "" {
		m.route = nil
		m.walking = false
		if m.detour.Value {
			m.planNextStep(ctx, w, feet)
			return
		}
		m.halt(ctx, w, reason, true)
		return
	}

	// 3. Dig head first (y+1), then feet (y) — top-down catches overhead hazards earliest.
	for _, digPos := range [2]miner.Pos{tunnelAbove(step.Feet, 1), step.Feet} {
		bName, bOk := w.Block(digPos.X, digPos.Y, digPos.Z)
		if !bOk {
			m.waitUnloadedOrHalt(ctx, w, "unloaded block ahead")
			return
		}
		bCls := miner.Classify(bName)
		if tunnelClear(bCls) {
			continue
		}
		if reason := m.checkDigSafety(w, digPos); reason != "" {
			m.route = nil
			m.walking = false
			if m.detour.Value {
				m.planNextStep(ctx, w, feet)
				return
			}
			m.halt(ctx, w, reason, true)
			return
		}
		if blockCenterDist(p.Position, protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}) > maxBlockReach {
			m.walking = false
			m.halt(ctx, w, "target block out of reach", true)
			return
		}
		m.walking = false
		if lava, ok := m.plugNextTo(w, digPos); ok {
			m.beginPlug(ctx, w, digPos, lava)
			return
		}
		m.startBreakCell(ctx, w, p, digPos, bName)
		m.syncWorldState(w)
		return
	}

	// 4. Head, feet, and floor are clear and safe -> walk forward smoothly.
	m.walking = true
	m.chunkWaiting = false
	m.statusNote = fmt.Sprintf("tunneling %s (%d blocks)", dirLabel(m.dir.X, m.dir.Z), m.advanced)
	m.syncWorldState(w)
}

func (m *AutoTunnel) forwardOffset(p miner.Pos) int {
	return int((p.X-m.origin.X)*m.dir.X + (p.Z-m.origin.Z)*m.dir.Z)
}

func (m *AutoTunnel) lateralOffset(p miner.Pos) int {
	// Perpendicular vector (-dir.Z, dir.X).
	return int((p.X-m.origin.X)*(-m.dir.Z) + (p.Z-m.origin.Z)*m.dir.X)
}

func adjacentHorizontal(a, b miner.Pos) bool {
	return a.Y == b.Y && abs32(a.X-b.X)+abs32(a.Z-b.Z) == 1
}

func (m *AutoTunnel) stepActiveBreak(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	pos := m.breaker.pos
	mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
	name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
	cls := miner.Classify(name)
	invalid := !ok || tunnelClear(cls) || m.checkDigSafety(w, mpos) != "" || lavaTouches(w, mpos) ||
		blockCenterDist(p.Position, pos) > maxBlockReach ||
		w.Self.HeldSlot != m.breakSlot || w.ItemName(w.HeldItem()) != m.breakTool
	if !invalid && m.debrisMode {
		feet := selfFeetPos(w)
		back := feet
		if m.lastDir != (miner.Pos{}) {
			back = tunnelAdd(feet, miner.Pos{X: -m.lastDir.X, Z: -m.lastDir.Z})
		}
		if m.shellDebris {
			invalid = !m.shellDigSafe(w, feet, back, mpos)
		} else if len(m.route) > 0 && m.route[0].Planned {
			live := m.liveSearch(w)
			_, ok := miner.CheckStep(live.grid(), feet, m.route[0].minerStep(), live.options())
			invalid = !ok
		} else if mpos == tunnelAbove(feet, 1) {
			invalid = m.coveredTunnelShell(w, feet, back) != ""
		} else if len(m.route) > 0 {
			invalid = m.coveredTunnelShell(w, m.route[0].Feet, feet) != ""
		}
	}
	finished, destroyed := m.breaker.step(p, invalid)
	if invalid {
		m.walking = false
		wasDebris := m.debrisMode && m.breakBlockName == "ancient_debris"
		m.shellDebris = false
		m.breakBlockName = ""
		// If the server already broke our Ancient Debris a tick before local breakTicksFor hit 0,
		// tunnelClear(cls) triggers invalid=true — we MUST still enter pickup so we never walk away!
		if ok && tunnelClear(cls) && wasDebris {
			m.blocksDug++
			m.beginDebrisPickup(ctx, w, mpos, m.breakStartPick)
			m.lastProgressTick = m.tickCount
			m.syncWorldState(w)
			return
		}
		if m.state != tunnelStateHome { // the way home is fixed; stepHome re-checks it next tick
			m.route = nil
		}
		if !ok {
			m.waitUnloadedOrHalt(ctx, w, "unloaded block mid-break")
		}
		m.syncWorldState(w)
		return
	}
	m.lastProgressTick = m.tickCount
	if finished && destroyed {
		m.blocksDug++
		wasShell := m.shellDebris
		wasDebris := m.debrisMode && (m.breakBlockName == "ancient_debris" || strings.TrimPrefix(name, "minecraft:") == "ancient_debris")
		m.shellDebris = false
		m.breakBlockName = ""
		if wasDebris {
			// Wait for server UpdateBlock confirming the debris actually broke, then wait for pickup.
			retries := 0
			if m.debrisConfirm.pos == mpos {
				retries = m.debrisConfirm.retries
			}
			m.debrisConfirm = tunnelDebrisConfirm{
				active:      true,
				pos:         mpos,
				shell:       wasShell,
				retries:     retries,
				startPicked: m.breakStartPick,
			}
			m.walking = false
		}
	}
	m.syncWorldState(w)
}

func (m *AutoTunnel) startBreakCell(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, blockName string) {
	if lavaTouches(w, pos) { // last line of defence: never open a block onto real lava, plug or no plug
		m.halt(ctx, w, fmt.Sprintf("lava touches (%d,%d,%d)", pos.X, pos.Y, pos.Z), true)
		return
	}
	reserve := m.pickReserve.Value
	if m.state == tunnelStateHome {
		reserve = tunnelHomePickReserve // getting out may spend the reserve kept for it
	}
	slot, status := tunnelToolFor(w, blockName, reserve)
	if status != "" {
		m.halt(ctx, w, status, true)
		return
	}
	if slot != w.Self.HeldSlot {
		equipHotbarSlot(ctx, w, slot)
	}
	held := w.HeldItem()
	ticks, known := breakTicksFor(w, blockName, held)
	if !known {
		m.halt(ctx, w, fmt.Sprintf("unknown block hardness for %s", strings.TrimPrefix(blockName, "minecraft:")), true)
		return
	}
	bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face := faceToward(p.Position, bpos)
	m.breakTool = w.ItemName(held)
	m.breakSlot = w.Self.HeldSlot
	m.breakBlockName = strings.TrimPrefix(blockName, "minecraft:")
	m.breakStartPick = w.PickedUp["minecraft:ancient_debris"]
	m.lastProgressTick = m.tickCount
	slog.Debug("autotunnel dig", "pos", pos, "block", blockName, "slot", slot, "tool", m.breakTool, "ticks", ticks)
	if m.walked != nil {
		m.walked[pos] = true // our own opening from now on, not a cave
	}
	if m.breaker.start(p, bpos, ticks, face) {
		m.blocksDug++
	}
}

func (m *AutoTunnel) beginBridge(ctx Ctx, w *World, from, dir, floor miner.Pos) {
	slot := tunnelBridgeSlot(w)
	if slot < 0 {
		return
	}
	face, clicked := blockFaceForStep(dir.X, dir.Z)
	support := miner.Pos{X: from.X, Y: from.Y - 1, Z: from.Z}
	restore := -1
	if w.Self.HeldSlot != slot {
		restore = w.Self.HeldSlot
		equipHotbarSlot(ctx, w, slot)
	}
	m.bridge = tunnelBridgeState{
		active:  true,
		target:  floor,
		support: support,
		face:    face,
		clicked: clicked,
		slot:    slot,
		restore: restore,
	}
	m.walking = false
	m.statusNote = fmt.Sprintf("bridging gap at (%d,%d,%d)", floor.X, floor.Y, floor.Z)
	m.syncWorldState(w)
}

func (m *AutoTunnel) stepBridge(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := &m.bridge
	if !b.active {
		return
	}
	if name, ok := w.Block(b.target.X, b.target.Y, b.target.Z); ok && tunnelSupports(miner.Classify(name)) {
		if b.plug {
			delete(m.plugOK, b.target)
		}
		restore := b.restore
		*b = tunnelBridgeState{restore: -1}
		m.borrowedRestore = restore
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return
	}
	if b.wait > 0 {
		b.wait++
		if b.wait > tunnelBridgeConfirmWait {
			restore, plug, lava := b.restore, b.plug, b.target
			*b = tunnelBridgeState{restore: -1}
			m.borrowedRestore = restore
			m.route = nil
			if plug {
				m.plugFailed(ctx, lava)
			} else {
				m.halt(ctx, w, "bridge block not confirmed by server", true)
			}
		}
		m.syncWorldState(w)
		return
	}
	if m.pup != nil && m.pup.engaged {
		v := m.pup.body.vel
		if math.Abs(float64(v[0])) > 0.03 || math.Abs(float64(v[2])) > 0.03 {
			return
		}
	}
	if w.Self.HeldSlot != b.slot {
		equipHotbarSlot(ctx, w, b.slot)
		return
	}
	if b.aimed < 1 {
		b.aimed++
		return
	}
	if injectClickBlockFace(w, p, protocol.BlockPos{b.support.X, b.support.Y, b.support.Z}, b.face, b.clicked, b.slot, w.Inventory[b.slot]) {
		b.wait = 1
		m.lastProgressTick = m.tickCount
	}
	m.syncWorldState(w)
}

func (m *AutoTunnel) startEmergencyRetreat(ctx Ctx, w *World, reason string) {
	m.breaker.abort()
	m.walking = false
	m.route = nil
	if m.bridge.active {
		if m.bridge.restore >= 0 {
			m.borrowedRestore = m.bridge.restore
		}
		m.bridge = tunnelBridgeState{restore: -1}
	}
	cur := selfFeetPos(w)
	if m.pup != nil && m.pup.engaged {
		cur = posFromVec3(m.pup.body.feet)
	}
	rev := m.breadcrumbs.ReversePath()
	var steps []tunnelStep
	prev := cur
	for _, p := range rev {
		if p == prev {
			continue
		}
		if p.Y != prev.Y || abs32(p.X-prev.X)+abs32(p.Z-prev.Z) != 1 {
			continue
		}
		if tunnelFluidHazard(w, p) != "" {
			continue
		}
		floorName, ok := w.Block(p.X, p.Y-1, p.Z)
		if !ok || !tunnelSupports(miner.Classify(floorName)) {
			continue
		}
		steps = append(steps, tunnelStep{
			Feet: p,
			Dir:  miner.Pos{X: p.X - prev.X, Z: p.Z - prev.Z},
		})
		prev = p
		if len(steps) >= tunnelRetreatSteps {
			break
		}
	}
	if len(steps) == 0 {
		m.halt(ctx, w, "emergency halt — "+reason, true)
		return
	}
	m.state = tunnelStateRetreat
	m.retreatReason = "emergency retreat — " + reason
	m.statusNote = m.retreatReason
	m.route = steps
	m.seal = minerSeal{wanted: m.sealLava.Value}
	m.lastProgressTick = m.tickCount
	m.syncWorldState(w)
}

func (m *AutoTunnel) stepRetreat(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) {
	for len(m.route) > 0 && feet == m.route[0].Feet {
		m.lastDir = m.route[0].Dir
		m.route = m.route[1:]
		m.pushTrail(feet)
		m.lastProgressTick = m.tickCount
	}
	if len(m.route) > 0 {
		m.walking = true
		m.syncWorldState(w)
		return
	}
	m.walking = false
	if m.seal.wanted {
		m.beginTunnelSeal(w, feet)
	}
	if m.seal.active {
		m.stepTunnelSeal(ctx, w, p)
		return
	}
	m.halt(ctx, w, m.retreatReason, true)
}

func (m *AutoTunnel) beginTunnelSeal(w *World, feet miner.Pos) {
	m.seal.wanted = false
	cell := miner.Pos{X: feet.X - m.lastDir.X, Y: feet.Y, Z: feet.Z - m.lastDir.Z}
	head := miner.Pos{X: cell.X, Y: cell.Y + 1, Z: cell.Z}
	if !minerCellClear(w, cell) || !minerCellClear(w, head) || !minerCellSolid(w, tunnelAbove(cell, -1)) {
		return
	}
	slot := tunnelBridgeSlot(w)
	if slot < 0 {
		return
	}
	m.seal = minerSeal{active: true, cells: [2]miner.Pos{cell, head}, slot: slot}
}

func (m *AutoTunnel) stepTunnelSeal(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	s := &m.seal
	if !s.active {
		return
	}
	cell := s.cells[s.idx]
	if minerCellSolid(w, cell) {
		s.idx++
		s.wait, s.aimed = 0, 0
		m.lastProgressTick = m.tickCount
		if s.idx >= len(s.cells) {
			s.active, s.done = false, true
			m.halt(ctx, w, m.retreatReason+" (tunnel sealed)", true)
		}
		return
	}
	if s.wait > 0 {
		if s.wait++; s.wait > minerSealConfirmTicks {
			m.halt(ctx, w, m.retreatReason, true)
		}
		return
	}
	if m.pup != nil && m.pup.engaged {
		v := m.pup.body.vel
		if math.Abs(float64(v[0])) > 0.03 || math.Abs(float64(v[2])) > 0.03 {
			return
		}
	}
	if w.Self.HeldSlot != s.slot {
		equipHotbarSlot(ctx, w, s.slot)
		return
	}
	if s.aimed < 1 {
		s.aimed++
		return
	}
	c := s.clickPos()
	if injectClickBlock(w, p, protocol.BlockPos{c.X, c.Y, c.Z}, s.slot, w.Inventory[s.slot]) {
		s.wait = 1
		m.lastProgressTick = m.tickCount
	}
}

func (m *AutoTunnel) waitUnloadedOrHalt(ctx Ctx, w *World, reason string) {
	m.walking = false
	if !m.chunkWaiting {
		m.chunkWaiting = true
		m.chunkWaitSince = m.tickCount
	}
	m.statusNote = "waiting for chunks ahead"
	if m.tickCount-m.chunkWaitSince >= tunnelChunkWaitTicks {
		m.halt(ctx, w, reason, false)
	}
}

func (m *AutoTunnel) planNextStep(ctx Ctx, w *World, cur miner.Pos) {
	if m.debrisMode {
		if m.planDebrisRoute(ctx, w, cur) {
			return
		}
		m.recenterLane(cur) // no debris reachable: explore straight on from here
	}
	next := tunnelAdd(cur, m.dir)

	// Centerline check includes full forward lookahead out to lava_margin.
	reason := m.inspectTunnelStep(w, cur, next, m.dir, true)
	if reason == "" {
		m.chunkWaiting = false
		floorName, _ := w.Block(next.X, next.Y-1, next.Z)
		m.route = []tunnelStep{{
			Feet:   next,
			Dir:    m.dir,
			Bridge: !tunnelSupports(miner.Classify(floorName)),
		}}
		return
	}
	if isUnloadedReason(reason) && !m.detour.Value {
		m.waitUnloadedOrHalt(ctx, w, reason)
		return
	}
	if !m.detour.Value {
		m.halt(ctx, w, reason, true)
		return
	}

	route, ok := m.planTunnelRoute(w, cur)
	if !ok {
		if isUnloadedReason(reason) {
			m.waitUnloadedOrHalt(ctx, w, reason)
			return
		}
		if m.debrisMode && m.length.Value == 0 && m.turnAround(ctx, w, cur, reason) {
			return
		}
		m.halt(ctx, w, fmt.Sprintf("%s — no safe detour within ±%d blocks", reason, m.detourRange.Value), true)
		return
	}
	m.chunkWaiting = false
	m.lavaAvoided++
	m.route = route
	m.statusNote = fmt.Sprintf("detouring around %s (%d steps)", reason, len(route))
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§eAutoTunnel:§r detouring around %s (%d steps)", reason, len(route)))
	}
}

// recenterLane moves the tunnel's centre line sideways onto cur, keeping forward progress,
// so detours are searched around where the player is, not where the run started.
func (m *AutoTunnel) recenterLane(cur miner.Pos) {
	fwd := int32(m.forwardOffset(cur))
	m.origin = miner.Pos{X: cur.X - m.dir.X*fwd, Y: m.origin.Y, Z: cur.Z - m.dir.Z*fwd}
}

// turnAround lets an endless debris run turn left or right when the way ahead is blocked
// (a cave or lava field) instead of stopping. Backward is never safe: it is the dug tunnel.
func (m *AutoTunnel) turnAround(ctx Ctx, w *World, cur miner.Pos, reason string) bool {
	oldDir, oldOrigin := m.dir, m.origin
	for _, d := range []miner.Pos{{X: -oldDir.Z, Z: oldDir.X}, {X: oldDir.Z, Z: -oldDir.X}} {
		m.dir, m.origin = d, miner.Pos{X: cur.X, Y: oldOrigin.Y, Z: cur.Z}
		var route []tunnelStep
		next := tunnelAdd(cur, d)
		if m.inspectTunnelStep(w, cur, next, d, true) == "" {
			floorName, _ := w.Block(next.X, next.Y-1, next.Z)
			route = []tunnelStep{{Feet: next, Dir: d, Bridge: !tunnelSupports(miner.Classify(floorName))}}
		} else if r, ok := m.planTunnelRoute(w, cur); ok {
			route = r
		} else {
			continue
		}
		m.chunkWaiting = false
		m.lavaAvoided++
		m.route = route
		m.statusNote = fmt.Sprintf("turned %s around %s", dirLabel(d.X, d.Z), reason)
		if ctx != nil {
			_ = ctx.Say(fmt.Sprintf("§eAutoTunnel:§r turning %s around %s", dirLabel(d.X, d.Z), reason))
		}
		return true
	}
	m.dir, m.origin = oldDir, oldOrigin
	return false
}

func isUnloadedReason(reason string) bool {
	return strings.Contains(reason, "unloaded")
}

// planDetour finds the lowest-cost safe horizontal detour at cur.Y staying within ±detour_range
// laterally of the tunnel centerline, reaching forward progress past the hazard (preferring
// return to centerline lat==0).
func (m *AutoTunnel) planTunnelRoute(w *World, cur miner.Pos) ([]tunnelStep, bool) {
	curFwd := m.forwardOffset(cur)
	minFwd := curFwd - 1
	maxFwd := curFwd + m.detourRange.Value + 4
	maxLat := m.detourRange.Value

	type dNode struct {
		pos    miner.Pos
		dir    miner.Pos
		cost   int
		parent int
		bridge bool
	}
	nodes := []dNode{{pos: cur, dir: m.dir, parent: -1}}
	bestCost := map[miner.Pos]int{cur: 0}
	queue := &routeQueue{{idx: 0}} // cheapest first

	goalIdx := -1
	goalScore := math.MaxInt

	// Target at least 2 forward blocks past cur (or 1 if length stops sooner), preferring lat==0.
	wantFwd := curFwd + 2
	if m.length.Value > 0 && curFwd+1 >= m.length.Value {
		wantFwd = m.length.Value
	}

	latDir := miner.Pos{X: -m.dir.Z, Z: m.dir.X}
	// Candidate move order: forward first, then lateral left/right, then backward.
	dirs := [4]miner.Pos{m.dir, latDir, {X: -latDir.X, Z: -latDir.Z}, {X: -m.dir.X, Z: -m.dir.Z}}

	for queue.Len() > 0 && len(nodes) < tunnelMaxDetourNodes {
		idx := heap.Pop(queue).(routeItem).idx
		n := nodes[idx]
		if n.cost > bestCost[n.pos] {
			continue
		}

		fwd := m.forwardOffset(n.pos)
		lat := m.lateralOffset(n.pos)
		if idx != 0 && fwd >= wantFwd {
			// Prefer returning to centerline, then lower cost, provided the next straight step is also safe
			// (or we just reached wantFwd safely).
			nextClear := m.inspectTunnelStep(w, n.pos, tunnelAdd(n.pos, m.dir), m.dir, true) == ""
			score := n.cost
			if lat != 0 {
				score += 40 + absInt(lat)*12
			}
			if !nextClear {
				score += 200
			}
			if score < goalScore {
				goalScore = score
				goalIdx = idx
			}
			if lat == 0 && nextClear {
				break
			}
		}

		for _, d := range dirs {
			np := tunnelAdd(n.pos, d)
			if nf, nl := m.forwardOffset(np), m.lateralOffset(np); nf < minFwd || nf > maxFwd || absInt(nl) > maxLat {
				continue
			}
			if m.inspectTunnelStep(w, n.pos, np, d, false) != "" {
				continue
			}
			stepCost, bridge, ok := m.stepEstimateCost(w, np)
			if !ok {
				continue
			}
			if d != n.dir {
				stepCost += 4
			}
			nc := n.cost + stepCost
			if prev, seen := bestCost[np]; seen && prev <= nc {
				continue
			}
			bestCost[np] = nc
			heap.Push(queue, routeItem{cost: nc, idx: len(nodes)})
			nodes = append(nodes, dNode{pos: np, dir: d, cost: nc, parent: idx, bridge: bridge})
		}
	}

	if goalIdx < 0 {
		return nil, false
	}
	var rev []tunnelStep
	for id := goalIdx; id > 0; id = nodes[id].parent {
		n := nodes[id]
		rev = append(rev, tunnelStep{Feet: n.pos, Dir: n.dir, Bridge: n.bridge})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, len(rev) > 0
}

type routeItem struct{ cost, idx int }

// routeQueue is a min-heap of route search nodes by cost.
type routeQueue []routeItem

func (q routeQueue) Len() int           { return len(q) }
func (q routeQueue) Less(i, j int) bool { return q[i].cost < q[j].cost }
func (q routeQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *routeQueue) Push(x any)        { *q = append(*q, x.(routeItem)) }
func (q *routeQueue) Pop() any {
	old := *q
	it := old[len(old)-1]
	*q = old[:len(old)-1]
	return it
}

func (m *AutoTunnel) stepEstimateCost(w *World, p miner.Pos) (cost int, bridge bool, ok bool) {
	cost = 5 // base walk ticks
	floorName, fOk := w.Block(p.X, p.Y-1, p.Z)
	if !fOk {
		return 0, false, false
	}
	if !tunnelSupports(miner.Classify(floorName)) {
		bridge = true
		cost += 25 // prefer solid-ground detours over bridging gaps
	}
	for _, cell := range [2]miner.Pos{tunnelAbove(p, 1), p} {
		name, okB := w.Block(cell.X, cell.Y, cell.Z)
		if !okB {
			return 0, false, false
		}
		if tunnelClear(miner.Classify(name)) {
			continue
		}
		slot, status := tunnelToolFor(w, name, m.pickReserve.Value)
		if status != "" || slot < 0 || slot >= len(w.Inventory) {
			return 0, false, false
		}
		if strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
			continue // mined anyway: its long break must not make body debris look farther than ceiling debris
		}
		ticks, known := breakTicksFor(w, name, w.Inventory[slot])
		if !known {
			return 0, false, false
		}
		cost += ticks
	}
	return cost, bridge, true
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// checkDigSafety verifies a single block can be broken safely right now (not unloaded/avoid/unbreakable,
// no fluid neighbors, no unknown neighbors, no falling block immediately overhead).
func (m *AutoTunnel) checkDigSafety(w *World, pos miner.Pos) string {
	name, ok := m.tunnelBlock(w, pos)
	if !ok {
		return fmt.Sprintf("unloaded block at (%d,%d,%d)", pos.X, pos.Y, pos.Z)
	}
	cls := miner.Classify(name)
	if tunnelClear(cls) {
		return ""
	}
	if cls == miner.Lava {
		return fmt.Sprintf("lava at (%d,%d,%d)", pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Water {
		return fmt.Sprintf("water at (%d,%d,%d)", pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Avoid {
		return fmt.Sprintf("hazard %s at (%d,%d,%d)", strings.TrimPrefix(name, "minecraft:"), pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Unbreakable {
		return fmt.Sprintf("unbreakable %s ahead", strings.TrimPrefix(name, "minecraft:"))
	}
	if !tunnelBreakable(cls) {
		return fmt.Sprintf("blocked by %s", strings.TrimPrefix(name, "minecraft:"))
	}
	if upName, upOk := m.tunnelBlock(w, tunnelAbove(pos, 1)); !upOk {
		return fmt.Sprintf("unloaded block above (%d,%d,%d)", pos.X, pos.Y, pos.Z)
	} else if miner.Classify(upName) == miner.Falling {
		return fmt.Sprintf("falling %s above (%d,%d,%d)", strings.TrimPrefix(upName, "minecraft:"), pos.X, pos.Y+1, pos.Z)
	}
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := tunnelAdd(pos, d)
		nbName, nbOk := m.tunnelBlock(w, nb)
		if !nbOk {
			return fmt.Sprintf("unloaded chunk next to (%d,%d,%d)", pos.X, pos.Y, pos.Z)
		}
		switch miner.Classify(nbName) {
		case miner.Lava:
			return fmt.Sprintf("lava next to (%d,%d,%d)", nb.X, nb.Y, nb.Z)
		case miner.Water:
			return fmt.Sprintf("water next to (%d,%d,%d)", nb.X, nb.Y, nb.Z)
		}
	}
	return ""
}

// inspectTunnelStep evaluates whether moving from cur -> next in stepDir is safe for Nether tunneling.
// When checkAheadBuffer is true, it also inspects extra lookahead blocks along stepDir out to lavaMargin.
func (m *AutoTunnel) inspectTunnelStep(w *World, cur, next, stepDir miner.Pos, checkAheadBuffer bool) string {
	if m.debrisMode {
		if reason := m.coveredTunnelShell(w, next, cur); reason != "" {
			return reason
		}
	}
	// 1. Validate body (feet & head) cells and all 6 immediate neighbors of each.
	for _, cell := range [2]miner.Pos{next, tunnelAbove(next, 1)} {
		name, ok := m.tunnelBlock(w, cell)
		if !ok {
			return fmt.Sprintf("unloaded block at (%d,%d,%d)", cell.X, cell.Y, cell.Z)
		}
		cls := miner.Classify(name)
		switch cls {
		case miner.Lava:
			return fmt.Sprintf("lava at (%d,%d,%d)", cell.X, cell.Y, cell.Z)
		case miner.Water:
			return fmt.Sprintf("water at (%d,%d,%d)", cell.X, cell.Y, cell.Z)
		case miner.Avoid:
			return fmt.Sprintf("%s hazard at (%d,%d,%d)", strings.TrimPrefix(name, "minecraft:"), cell.X, cell.Y, cell.Z)
		case miner.Unbreakable:
			return fmt.Sprintf("%s ahead", strings.TrimPrefix(name, "minecraft:"))
		}
		if !tunnelClear(cls) {
			if reason := m.checkDigSafety(w, cell); reason != "" {
				return reason
			}
			if _, status := tunnelToolFor(w, name, m.pickReserve.Value); status != "" {
				return status
			}
		}
		// Even for already-open air cells, ensure no adjacent lava, water, fire, or unloaded chunks.
		for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
			nb := tunnelAdd(cell, d)
			nbName, nbOk := m.tunnelBlock(w, nb)
			if !nbOk {
				return fmt.Sprintf("unloaded chunk next to (%d,%d,%d)", nb.X, nb.Y, nb.Z)
			}
			nbCls := miner.Classify(nbName)
			if nbCls == miner.Lava {
				return fmt.Sprintf("lava next to tunnel at (%d,%d,%d)", nb.X, nb.Y, nb.Z)
			}
			if nbCls == miner.Water {
				return fmt.Sprintf("water next to tunnel at (%d,%d,%d)", nb.X, nb.Y, nb.Z)
			}
			if nbCls == miner.Avoid && (strings.Contains(nbName, "fire") || strings.Contains(nbName, "tnt")) {
				return fmt.Sprintf("%s next to tunnel at (%d,%d,%d)", strings.TrimPrefix(nbName, "minecraft:"), nb.X, nb.Y, nb.Z)
			}
		}
	}

	// 2. Floor support or safe bridge check.
	floor := tunnelAbove(next, -1)
	fName, fOk := m.tunnelBlock(w, floor)
	if !fOk {
		return fmt.Sprintf("unloaded floor at (%d,%d,%d)", floor.X, floor.Y, floor.Z)
	}
	fCls := miner.Classify(fName)
	switch {
	case fCls == miner.Lava:
		return fmt.Sprintf("lava floor at (%d,%d,%d)", floor.X, floor.Y, floor.Z)
	case fCls == miner.Avoid:
		return fmt.Sprintf("unsafe floor %s at (%d,%d,%d)", strings.TrimPrefix(fName, "minecraft:"), floor.X, floor.Y, floor.Z)
	case fCls == miner.Falling:
		// Standing on gravel over a void or lava drops the player; avoid.
		return fmt.Sprintf("unstable floor %s at (%d,%d,%d)", strings.TrimPrefix(fName, "minecraft:"), floor.X, floor.Y, floor.Z)
	case strings.TrimPrefix(fName, "minecraft:") == "soul_sand":
		// Soul sand sinks feet to y-0.125 and slows horizontal motion, desyncing the full-cube puppet.
		return fmt.Sprintf("soul_sand floor at (%d,%d,%d)", floor.X, floor.Y, floor.Z)
	case !tunnelSupports(fCls):
		if !m.bridgeGaps.Value || !tunnelClear(fCls) || !m.canBridgeFrom(w, cur, floor) {
			return fmt.Sprintf("gap in floor at (%d,%d,%d)", floor.X, floor.Y, floor.Z)
		}
	}

	// 3. Ceiling lava / overhead falling gravel scan out to lavaMargin blocks above head.
	margin := max(1, m.lavaMargin.Value)
	if up1Name, ok := m.tunnelBlock(w, tunnelAbove(next, 2)); !ok {
		return fmt.Sprintf("unloaded ceiling at (%d,%d,%d)", next.X, next.Y+2, next.Z)
	} else if c := miner.Classify(up1Name); c == miner.Lava || c == miner.Water || c == miner.Falling ||
		(c == miner.Avoid && strings.Contains(up1Name, "fire")) {
		return fmt.Sprintf("ceiling %s at (%d,%d,%d)", strings.TrimPrefix(up1Name, "minecraft:"), next.X, next.Y+2, next.Z)
	}
	overhead := int32(margin) + 1
	if m.debrisMode {
		overhead = max(overhead, tunnelLavaOverhead+1)
		if n := m.lavaAround(w, next, tunnelLavaCrowdRadius, -2, tunnelLavaOverhead); n > tunnelLavaCrowdMax {
			return fmt.Sprintf("too much lava (%d blocks) around (%d,%d,%d)", n, next.X, next.Y, next.Z)
		}
	}
	for dy := int32(2); dy <= overhead; dy++ {
		cPos := tunnelAbove(next, dy)
		if cName, ok := m.tunnelBlock(w, cPos); ok && miner.Classify(cName) == miner.Lava {
			return fmt.Sprintf("ceiling lava at (%d,%d,%d)", cPos.X, cPos.Y, cPos.Z)
		}
	}

	// 4. Lateral cushion when lavaMargin >= 3 (keeps lava at least margin-1 blocks from side walls).
	if margin >= 3 {
		lat := miner.Pos{X: -stepDir.Z, Z: stepDir.X}
		for dist := int32(2); dist <= int32(margin)-1; dist++ {
			for _, sign := range [2]int32{-1, 1} {
				for _, yy := range [2]int32{next.Y, next.Y + 1} {
					sp := miner.Pos{X: next.X + lat.X*dist*sign, Y: yy, Z: next.Z + lat.Z*dist*sign}
					if sName, ok := m.tunnelBlock(w, sp); ok && miner.Classify(sName) == miner.Lava {
						return fmt.Sprintf("sidewall lava within margin at (%d,%d,%d)", sp.X, sp.Y, sp.Z)
					}
				}
			}
		}
	}

	// 5. Lookahead along stepDir out to lavaMargin blocks past next so higher margin reacts earlier.
	if checkAheadBuffer {
		for ahead := int32(1); ahead <= int32(margin); ahead++ {
			ap := miner.Pos{X: next.X + stepDir.X*ahead, Y: next.Y, Z: next.Z + stepDir.Z*ahead}
			for _, yy := range [4]int32{ap.Y - 1, ap.Y, ap.Y + 1, ap.Y + 2} {
				if aName, ok := m.tunnelBlock(w, miner.Pos{X: ap.X, Y: yy, Z: ap.Z}); ok {
					ac := miner.Classify(aName)
					if ac == miner.Lava || (ac == miner.Avoid && strings.Contains(aName, "fire")) {
						return fmt.Sprintf("%s %d blocks ahead at (%d,%d,%d)",
							strings.TrimPrefix(aName, "minecraft:"), ahead+1, ap.X, yy, ap.Z)
					}
				}
			}
		}
	}

	return ""
}

func (m *AutoTunnel) canBridgeFrom(w *World, from, targetFloor miner.Pos) bool {
	if tunnelBridgeSlot(w) < 0 {
		return false
	}
	fromFloor, ok := w.Block(from.X, from.Y-1, from.Z)
	if !ok || !tunnelSupports(miner.Classify(fromFloor)) {
		return false
	}
	// Never bridge right next to a fluid at floor height either.
	for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		nb := tunnelAdd(targetFloor, d)
		if nbName, nbOk := w.Block(nb.X, nb.Y, nb.Z); nbOk && miner.Classify(nbName) == miner.Lava {
			return false
		}
	}
	return true
}

func (m *AutoTunnel) scanDebris(ctx Ctx, w *World, feet miner.Pos) bool {
	return m.scanDebrisOpt(ctx, w, feet, m.stopOnDebris.Value)
}

func (m *AutoTunnel) scanDebrisOpt(ctx Ctx, w *World, feet miner.Pos, stop bool) bool {
	if w == nil {
		return false
	}
	label := "AutoTunnel"
	if m.boreMode {
		label = "AutoTunnel (3×3)"
	}
	for dx := int32(-tunnelDebrisRadius); dx <= tunnelDebrisRadius; dx++ {
		for dy := int32(-1); dy <= 3; dy++ {
			for dz := int32(-tunnelDebrisRadius); dz <= tunnelDebrisRadius; dz++ {
				p := miner.Pos{X: feet.X + dx, Y: feet.Y + dy, Z: feet.Z + dz}
				if m.debrisSeen[p] {
					continue
				}
				name, ok := w.Block(p.X, p.Y, p.Z)
				if !ok || strings.TrimPrefix(name, "minecraft:") != "ancient_debris" {
					continue
				}
				m.debrisSeen[p] = true
				if ctx != nil {
					_ = ctx.Say(fmt.Sprintf("§d%s:§r Ancient Debris spotted at (%d, %d, %d)!", label, p.X, p.Y, p.Z))
					_ = ctx.SendToClient(&packet.SetTitle{
						ActionType:      packet.TitleActionSetActionBar,
						Text:            fmt.Sprintf("§d✦ Ancient Debris at (%d, %d, %d)", p.X, p.Y, p.Z),
						FadeInDuration:  0,
						RemainDuration:  40,
						FadeOutDuration: 10,
					})
					_ = ctx.SendToClient(&packet.PlaySound{
						SoundName:                "random.orb",
						Position:                 w.Self.Pos,
						Volume:                   1.0,
						Pitch:                    1.2,
						BypassListenerRangeCheck: true,
					})
				}
				if stop {
					m.halt(ctx, w, fmt.Sprintf("Ancient Debris found at (%d, %d, %d)", p.X, p.Y, p.Z), false)
					return true
				}
			}
		}
	}
	return false
}

func (m *AutoTunnel) nearbyHostile(w *World) (*Entity, bool) {
	if !m.avoidMobs.Value || w == nil {
		return nil, false
	}
	eye := w.Self.Pos
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || !e.IsHostile() {
			continue
		}
		rule := minerMobRuleFor(e.Type)
		d := w.DistanceToBox(e)
		if d > rule.dist {
			continue
		}
		// Ignore mobs sealed behind solid walls — they cannot reach or hit the player.
		// Only bypass line-of-sight when a mob is practically overlapping the player's own cell.
		if d <= 1.2 || minerSees(w, eye, minerMobEye(e)) {
			return e, true
		}
	}
	return nil, false
}

// tunnelFluidHazard checks the player's body and immediate horizontal/overhead cells for lava or fire.
func tunnelFluidHazard(w *World, feet miner.Pos) string {
	if w == nil {
		return ""
	}
	head := tunnelAbove(feet, 1)
	cells := []miner.Pos{feet, head, tunnelAbove(head, 1)}
	for _, c := range []miner.Pos{feet, head} {
		for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
			cells = append(cells, tunnelAdd(c, d))
		}
	}
	for _, c := range cells {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		b := strings.TrimPrefix(name, "minecraft:")
		if xray.IsLavaName(name) {
			return fmt.Sprintf("lava at (%d,%d,%d)", c.X, c.Y, c.Z)
		}
		if b == "fire" || b == "soul_fire" {
			return fmt.Sprintf("%s at (%d,%d,%d)", b, c.X, c.Y, c.Z)
		}
	}
	return ""
}

func tunnelBridgeSlot(w *World) int {
	if w == nil {
		return -1
	}
	best, bestCount := -1, 0
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count <= 0 {
			continue
		}
		b := strings.TrimPrefix(w.ItemName(it), "minecraft:")
		if tunnelPlaceBlocks[b] && int(it.Stack.Count) > bestCount {
			best, bestCount = i, int(it.Stack.Count)
		}
	}
	return best
}

// tunnelToolFor picks the fastest usable hotbar tool for blockName while honoring pickReserve on
// pickaxes (plus minPickaxeTier so diamond/ancient debris are never broken with too-weak picks).
func tunnelToolFor(w *World, blockName string, pickReserve int) (slot int, failReason string) {
	if w == nil {
		return -1, "world unavailable"
	}
	b := strings.TrimPrefix(blockName, "minecraft:")
	if _, known := blockHardness[b]; !known {
		return -1, fmt.Sprintf("unknown hardness for %s", b)
	}
	preferred := preferredTools(blockName)
	minTier := 0
	needPick := len(preferred) > 0 && preferred[0] == "pickaxe"
	if needPick {
		minTier = minPickaxeTier(b)
	}

	limit := min(9, len(w.Inventory))
	bestSlot := -1
	bestTicks := math.MaxInt
	sawPickaxe := false
	sawLowDurabilityPick := false
	sawInsufficientTier := false

	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		name := w.ItemName(it)
		if needPick {
			tier := toolRank(name, "pickaxe")
			if tier <= 0 {
				continue
			}
			sawPickaxe = true
			if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < pickReserve {
				sawLowDurabilityPick = true
				continue
			}
			if tier < minTier {
				sawInsufficientTier = true
				continue
			}
		} else if len(preferred) > 0 {
			matched := false
			for _, kind := range preferred {
				if toolRank(name, kind) > 0 {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		ticks, known := breakTicksFor(w, blockName, it)
		if !known {
			continue
		}
		if bestSlot < 0 || ticks < bestTicks || (ticks == bestTicks && i == w.Self.HeldSlot) {
			bestSlot = i
			bestTicks = ticks
		}
	}

	if bestSlot >= 0 {
		return bestSlot, ""
	}
	if needPick {
		switch {
		case sawInsufficientTier:
			return -1, fmt.Sprintf("need better pickaxe tier for %s", b)
		case sawLowDurabilityPick:
			return -1, fmt.Sprintf("pickaxe durability below reserve (%d)", pickReserve)
		case !sawPickaxe:
			return -1, "no pickaxe on hotbar"
		}
		return -1, fmt.Sprintf("no usable pickaxe for %s", b)
	}
	// Shovel/axe/hoe/shears preferred: never sacrifice pickaxe durability on non-pick blocks
	// if an empty or non-durability hotbar slot is available.
	cur := w.Self.HeldSlot
	if cur < 0 || cur >= 9 {
		cur = 0
	}
	nonToolSlot := func(it protocol.ItemInstance) bool {
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return true
		}
		name := w.ItemName(it)
		if _, _, hasDur := itemDurabilityLeft(w, it); hasDur {
			return false
		}
		for _, k := range []string{"pickaxe", "shovel", "axe", "hoe", "sword", "shears"} {
			if toolRank(name, k) > 0 {
				return false
			}
		}
		return true
	}
	if nonToolSlot(w.Inventory[cur]) {
		return cur, ""
	}
	for s := 0; s < 9; s++ {
		if w.Inventory[s].Stack.NetworkID == 0 || w.Inventory[s].Stack.Count == 0 {
			return s, ""
		}
	}
	for s := 0; s < 9; s++ {
		if nonToolSlot(w.Inventory[s]) {
			return s, ""
		}
	}
	return cur, ""
}

func tunnelAdd(a, b miner.Pos) miner.Pos          { return miner.Pos{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z} }
func tunnelAbove(p miner.Pos, dy int32) miner.Pos { return miner.Pos{X: p.X, Y: p.Y + dy, Z: p.Z} }

func tunnelClear(c miner.Class) bool { return c == miner.Air || c == miner.Passable }
func tunnelBreakable(c miner.Class) bool {
	return c == miner.Solid || c == miner.Ore || c == miner.Falling
}
func tunnelSupports(c miner.Class) bool {
	return c == miner.Solid || c == miner.Ore || c == miner.Unbreakable
}
