package hack

import (
	"fmt"
	"log/slog"
	"maps"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/miner"
	"mcproxy/internal/supervise"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	minerScanIntervalTicks   = 40   // 2s at 20 Hz
	minerWatchdogTicks       = 80   // 4s without progress -> replan
	minerSkipTTL             = 1200 // 60s at 20 Hz
	minerMaxTargetFails          = 3
	minerMaxConsecutiveFails     = 5
	minerAreaMaxConsecutiveFails = 20
	minerRetreatCells        = 4
	minerRetreatPauseTicks   = 60 // 3s pause after completing a threat retreat
	minerExploreDist         = 16
	minerMaxOreGoals         = 8
	minerFailureLimit        = 512
	minerOreConfirmTicks     = 12 // 0.6s wait for server UpdateBlock confirming ore broke
	minerOreMaxRetries       = 3  // re-mine an ore if server rejected the break
	minerOrePickupTicks      = 16 // 0.8s pickup pause after confirmed ore break
)

var diamondOreHashes = func() map[uint32]bool {
	m := make(map[uint32]bool)
	for id := range xray.ResolveBlockHashes("diamond_ore") {
		m[id] = true
	}
	for id := range xray.ResolveBlockHashes("deepslate_diamond_ore") {
		m[id] = true
	}
	return m
}()

type minerState int

const (
	minerStateHalted minerState = iota
	minerStatePaused
	minerStateRetreat
	minerStateReturn
	minerStateMining
	minerStateExplore
	minerStateProbing
)

func (s minerState) String() string {
	switch s {
	case minerStateHalted:
		return "halted"
	case minerStatePaused:
		return "paused"
	case minerStateRetreat:
		return "retreat"
	case minerStateReturn:
		return "return"
	case minerStateMining:
		return "mining"
	case minerStateExplore:
		return "explore"
	case minerStateProbing:
		return "probing"
	default:
		return "unknown"
	}
}

type minerPlanKind uint8

const (
	minerChunkWaitTries = 6  // explore retries while the chunks ahead are still loading
	minerChunkWaitTicks = 40 // between those retries
)

const (
	minerPlanNone minerPlanKind = iota
	minerPlanOre
	minerPlanExplore
	minerPlanReturn
	minerPlanRetreat
)

type minerPlanResult struct {
	gen       uint64
	start     miner.Pos
	dimension int32
	kind      minerPlanKind
	plan      miner.Plan
	ok        bool
	failure   miner.PlanFailure
	via       string
	ores      []miner.Pos // attempted ores (for failure accounting)
	goal      miner.Pos   // attempted goal (for explore/return)
}

type minerPlanRequest struct {
	gen          uint64
	dimension    int32
	kind         minerPlanKind
	start        miner.Pos
	startDir     miner.Pos
	ores         []miner.Pos
	goal         miner.Pos
	targetY      int32
	maxOreDist   int
	recentVisits []miner.Pos
	opts         miner.Options
	blockAt      func(x, y, z int32) (string, bool)
	skip         map[miner.Pos]struct{}
	snapWorld    *World
	effPick      protocol.ItemInstance
	fortPick     protocol.ItemInstance
	hasFortPick  bool
	fortuneOnOre bool
}

type minerTargetFailure struct {
	count   int
	expires uint64
}

type minerOreConfirm struct {
	active    bool
	pos       miner.Pos
	waitTicks int
	retries   int
}

type minerOrePickup struct {
	active      bool
	pos         miner.Pos
	startPicked int
	startInv    int
	waitTicks   int
}

// DiamondMiner autonomously mines diamonds using the deterministic internal/miner A* planner,
// server-authoritative block breaking, Fortune/Efficiency pickaxe selection, and Walker forward-hold.
type DiamondMiner struct {
	*Base

	yawTest      *minerYawTest
	walkTest     *minerWalkTest
	selfTest     *minerSelfTest
	lastSelfTest string

	yaw       yawServo
	yawErr    float32 // last |target-observed| from steerOnly
	inputYaw  float32
	inputFeet mgl32.Vec3

	forwardOffTick uint64 // tickCount when forward was last released

	// Key movement (moveMode "keys").
	keysHeld    string     // keys last requested from the walker
	moveStep    miner.Step // step the keys currently drive toward
	hasMoveStep bool
	lastDir     miner.Pos // direction of the last reached step (turn detection for centring)
	centring    bool
	camYaw      float32 // fixed cardinal camera yaw for this run
	camSet      bool
	inputTick   uint64

	// Packet movement (moveMode "packet"): the proxy owns the server-side position.
	pup                    *puppet
	clientYaw, clientPitch float32

	area minerArea // box selection and area-mining progress (mod_diamondminer_area.go)

	sup minerSupplies   // eating and inventory upkeep (mod_diamondminer_supplies.go)
	sv  minerSupervisor // realtime recovery policy & telemetry (mod_diamondminer_supervisor.go)

	exploreDir   miner.Pos // cardinal direction of exploration
	exploreTurns int       // consecutive blocked explore directions
	chunkWaits   int       // explore retries spent waiting for unloaded chunks this direction
	chunkWaitTil uint64    // no explore plan before this tick

	// Threats (mod_diamondminer_threat.go).
	lastHP       float32
	hasLastHP    bool
	damageTick   uint64
	retreatCells int
	seal         minerSeal

	// Lava plugging (mod_diamondminer_lava.go).
	plug   minerPlug
	plugOK map[miner.Pos]miner.Pos // approved lava -> the ore it guards
	noPlug map[miner.Pos]bool      // ores whose lava could not be plugged

	targetY         *IntSetting
	maxOreDist      *IntSetting
	minHealth       *IntSetting
	minHunger       *IntSetting
	pickReserve     *IntSetting
	foodReserve     *IntSetting
	tunnelOnly      *BoolSetting
	quitOnStop      *BoolSetting
	leaveOnTotem    *BoolSetting
	keepRunning     *BoolSetting
	confirmOre      *BoolSetting
	allowStepUp     *BoolSetting
	fortuneOnOre    *BoolSetting
	silkTouchOnOre  *BoolSetting
	retreatOnMob    *BoolSetting
	haltOnLowHealth *BoolSetting
	dropMobJunk     *BoolSetting
	ignoreFullInv   *BoolSetting
	unsafeMode      *BoolSetting
	plugLava        *BoolSetting
	areaUnsafe      *BoolSetting
	areaFillFloor   *BoolSetting
	areaPlugFluids  *BoolSetting
	autoYield       *BoolSetting
	autoResume      *BoolSetting
	lookAtMining    *BoolSetting
	moveMode        *EnumSetting // "packet": proxy-simulated movement; "keys": emulator WASD; "touch": joystick + turning
	areaMode        *EnumSetting // "top", "side", "nearest", "bottom", "perimeter"
	pauseNearPlayer *IntSetting

	walker Walker
	mgr    *Manager
	onErr  func(error)

	state             minerState
	pauseReason       string
	retreatPauseTicks int
	probe             *minerProbe
	lastProbe         ProbeResults

	home    miner.Pos
	hasHome bool

	grid        *miner.CachedGrid
	ores        miner.OreIndex
	breadcrumbs miner.Breadcrumbs
	walked      map[miner.Pos]bool

	plan        miner.Plan
	planKind    minerPlanKind
	stepIdx     int
	shellQueue  []miner.Pos
	planGen     uint64
	planPending bool
	planCh      chan minerPlanResult

	breaker         blockBreaker
	breakTool       string
	breakSlot       int
	breakingShell   bool
	oreConfirm      minerOreConfirm
	orePickup       minerOrePickup
	saidWalkForward bool
	forwardHeld     bool

	tickCount           uint64
	lastScanTick        uint64
	hasScanned          bool
	lastProgressTick    uint64
	skipCells           map[miner.Pos]uint64 // pos -> expiry tick
	targetFails         map[miner.Pos]minerTargetFailure
	consecutiveFailures int

	startTime     time.Time
	startDiamonds int
	startPicked   int // w.PickedUp["minecraft:diamond"] at run start
	blocksBroken  int

	// syncTest makes planning and walker calls synchronous for deterministic tests.
	syncTest bool

	// Saved Area Mine selection (see mod_diamondminer_area_save.go).
	configDir       string
	targetID        string
	areaKeepCorrupt bool

	// One worker sends the latest queued actuator request.
	walkMu       sync.Mutex
	walkRequest  WalkRequest
	walkQueued   bool
	walkError    error
	lastHoldDone chan struct{}
}

func init() { Register(func() Module { return NewDiamondMiner() }) }

// NewDiamondMiner returns a disabled, transient DiamondMiner module.
func NewDiamondMiner() *DiamondMiner {
	b := NewBase("diamondminer", "DiamondMiner", CatWorld,
		"Autonomous diamond miner with dig-aware A* pathing, safety guards, and tool selection.")
	return &DiamondMiner{
		Base:            b,
		targetY:         b.Int("targetY", "Target Y", -58, -62, 64),
		maxOreDist:      b.Int("maxOreDist", "Max Ore Dist", 48, 8, 128),
		minHealth:       b.Int("minHealth", "Min Health", 10, 1, 20),
		minHunger:       b.Int("minHunger", "Min Hunger", 8, 1, 20),
		pickReserve:     b.Int("pickReserve", "Pick Reserve", 10, 1, 200),
		foodReserve:     b.Int("foodReserve", "Food Reserve", 0, 0, 64),
		tunnelOnly:      b.Bool("tunnelOnly", "Tunnel Only (No Caves)", false),
		quitOnStop:      b.Bool("quitOnStop", "Quit On Stop", false),
		leaveOnTotem:    b.Bool("leaveOnTotem", "Leave On Totem Pop", false),
		keepRunning:     b.Bool("keepRunning", "Keep Running (Auto-Recover)", false),
		confirmOre:      b.Bool("confirmOre", "Confirm Ore Break & Pickup", false),
		allowStepUp:     b.Bool("allowStepUp", "Allow Step Up", true),
		fortuneOnOre:    b.Bool("fortuneOnOre", "Fortune On Ore", true),
		silkTouchOnOre:  b.Bool("silkTouchOnOre", "Silk Touch On Ore", false),
		retreatOnMob:    b.Bool("retreatOnMob", "Retreat On Mob", true),
		haltOnLowHealth: b.Bool("haltOnLowHealth", "Halt On Low Health", false),
		dropMobJunk:     b.Bool("dropMobJunk", "Drop Mob/Plant Junk", false),
		ignoreFullInv:   b.Bool("ignoreFullInv", "Ignore Full Inventory", false),
		unsafeMode:      b.Bool("unsafe", "Unsafe Mode (Ignore Hazards)", false),
		plugLava:        b.Bool("plugLava", "Plug Lava Near Diamonds", true),
		areaUnsafe:      b.Bool("areaUnsafe", "Area Unsafe Mode", false),
		areaFillFloor:   b.Bool("areaFillFloor", "Area Fill Floor", true),
		areaPlugFluids:  b.Bool("areaPlugFluids", "Area Plug Lava & Water", true),
		autoYield:       b.Bool("autoYield", "Yield On Manual Move", false),
		autoResume:      b.Bool("autoResume", "Auto Resume After Idle", false),
		lookAtMining:    b.Bool("lookAtMining", "Look At Mining (Camera)", false),
		moveMode:        b.Enum("move", "Movement", "packet", "packet", "keys", "touch"),
		areaMode:        b.Enum("areaMode", "Area Method", "top", "top", "side", "nearest", "bottom", "perimeter"),
		pauseNearPlayer: b.Int("pauseNearPlayer", "Pause Near Player (0=off)", 0, 0, 64),
		skipCells:       make(map[miner.Pos]uint64),
		targetFails:     make(map[miner.Pos]minerTargetFailure),
		plugOK:          make(map[miner.Pos]miner.Pos),
		noPlug:          make(map[miner.Pos]bool),
	}
}

// Transient prevents DiamondMiner from auto-enabling on join.
func (m *DiamondMiner) Transient() {}

// Commands returns the chat commands handled by DiamondMiner.
func (m *DiamondMiner) Commands() []string { return []string{".miner"} }

// SetWalker injects the device forward-hold Walker (same pattern as AutoWalk).
func (m *DiamondMiner) SetWalker(w Walker, onErr func(error)) { m.walker, m.onErr = w, onErr }

func (m *DiamondMiner) setManager(mgr *Manager) { m.mgr = mgr }

// LastProbe returns the results of the most recent `.miner probe` run.
func (m *DiamondMiner) LastProbe() ProbeResults { return m.lastProbe }

// sessionClose waits briefly for any pending walker release call on session disconnect.
func (m *DiamondMiner) sessionClose() {
	m.setForward(nil, nil, false)
	m.walkMu.Lock()
	done := m.lastHoldDone
	m.walkMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (m *DiamondMiner) syncWorldState(w *World) {
	if w == nil {
		return
	}
	active := m.Enabled() && m.state != minerStateHalted && m.state != minerStatePaused
	moving := m.Enabled() && m.state != minerStateHalted
	w.Self.setBreaking(breakOwnerMiner, active && m.breaker.active)
	w.Self.setToolJob(toolJobMiner, active)
	w.Self.setMoveOwner(moveOwnerMiner, moving)
}

func (m *DiamondMiner) ensureGrid(w *World) {
	if m.grid == nil {
		m.grid = miner.NewCachedGrid(func(x, y, z int32) (string, bool) {
			return w.Block(x, y, z)
		}, nil)
	}
}

func (m *DiamondMiner) resetRun(w *World) {
	m.sup.reset(w)
	m.sv.reset()
	m.exploreDir, m.exploreTurns = miner.Pos{}, 0
	m.chunkWaits, m.chunkWaitTil = 0, 0
	m.hasLastHP, m.damageTick, m.retreatCells, m.seal = false, 0, 0, minerSeal{}
	m.camSet, m.hasMoveStep, m.lastDir, m.centring = false, false, miner.Pos{}, false
	m.yaw.stop()
	m.yawErr = 0
	m.planGen++
	m.planPending = false
	m.drainPlanCh()
	m.plan = miner.Plan{}
	m.planKind = minerPlanNone
	m.stepIdx = 0
	m.shellQueue = nil
	m.breaker.abort()
	m.breakTool = ""
	m.breakingShell = false
	m.oreConfirm = minerOreConfirm{}
	m.orePickup = minerOrePickup{}
	m.saidWalkForward = false
	m.pauseReason = ""
	m.retreatPauseTicks = 0
	m.hasScanned = false
	m.lastScanTick = 0
	m.lastProgressTick = m.tickCount
	clear(m.skipCells)
	clear(m.targetFails)
	m.plug = minerPlug{}
	clear(m.plugOK)
	clear(m.noPlug)
	m.consecutiveFailures = 0
	m.ores = miner.OreIndex{}
	m.breadcrumbs = miner.Breadcrumbs{}
	m.walked = make(map[miner.Pos]bool)
	m.grid = miner.NewCachedGrid(func(x, y, z int32) (string, bool) {
		return w.Block(x, y, z)
	}, nil)
	m.startTime = time.Now()
	m.blocksBroken = 0
	if w != nil {
		m.startDiamonds = minerDiamondCount(w)
		m.startPicked = w.PickedUp["minecraft:diamond"]
		feet := selfFeetPos(w)
		m.breadcrumbs.Push(feet)
		m.recordWalked(feet)
	} else {
		m.startDiamonds = 0
	}
}

func (m *DiamondMiner) drainPlanCh() {
	select {
	case <-m.planCh:
		m.planCh = nil
	default:
	}
}

func (m *DiamondMiner) OnEnable(ctx Ctx, w *World) error {
	m.setForward(ctx, w, false)
	m.resetRun(w)
	if w != nil && w.Self.Dead {
		m.state = minerStateHalted
		m.syncWorldState(w)
		return nil
	}
	m.state = minerStateMining
	m.syncWorldState(w)
	return nil
}

func (m *DiamondMiner) OnDisable(ctx Ctx, w *World) error {
	m.yaw.stop()
	m.yawErr = 0
	m.walkTest, m.yawTest = nil, nil
	if m.probe != nil {
		m.abortProbe(ctx, w, "disabled")
	}
	m.planGen++
	m.planPending = false
	m.drainPlanCh()
	m.plan = miner.Plan{}
	m.planKind = minerPlanNone
	m.stepIdx = 0
	m.shellQueue = nil
	m.breakingShell = false
	m.saidWalkForward = false
	m.breaker.abort()
	m.setForward(ctx, w, false)
	m.releasePuppet(ctx, w)
	m.sup.reset(w)
	m.seal = minerSeal{}
	m.plug = minerPlug{}
	m.state = minerStateHalted
	m.syncWorldState(w)
	return nil
}

func (m *DiamondMiner) halt(ctx Ctx, w *World, reason string) {
	if m.probe != nil {
		m.abortProbe(ctx, w, reason)
		return
	}
	wasHalted := m.state == minerStateHalted
	m.yaw.stop()
	m.yawErr = 0
	m.planGen++
	m.planPending = false
	m.drainPlanCh()
	m.plan = miner.Plan{}
	m.planKind = minerPlanNone
	m.stepIdx = 0
	m.shellQueue = nil
	m.breakingShell = false
	m.oreConfirm = minerOreConfirm{}
	m.orePickup = minerOrePickup{}
	m.breaker.abort()
	m.setForward(ctx, w, false)
	m.releasePuppet(ctx, w)
	m.sup.reset(w)
	m.seal = minerSeal{}
	m.plug = minerPlug{}
	m.state = minerStateHalted
	m.syncWorldState(w)
	if !wasHalted && reason != "" && ctx != nil {
		_ = ctx.Say("DiamondMiner: " + reason)
		if m.quitOnStop != nil && m.quitOnStop.Value && minerShouldQuitReason(reason) {
			_ = ctx.SendToClient(&packet.Disconnect{Message: "DiamondMiner stopped: " + reason})
		}
	}
}

// minerShouldQuitReason reports whether Quit On Stop should disconnect for this halt: danger and
// failures do; normal endings (finishing an area, user stop, death) do not.
func minerShouldQuitReason(reason string) bool {
	if strings.HasPrefix(reason, "area cleared") || strings.HasPrefix(reason, "area done") {
		return false
	}
	switch reason {
	case "", "stopped", "returned home", "respawned", "changed dimension", "player died":
		return false
	default:
		return true
	}
}

func (m *DiamondMiner) recordWalked(feet miner.Pos) {
	if m.walked == nil {
		m.walked = make(map[miner.Pos]bool)
	}
	m.walked[feet] = true
	m.walked[miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}] = true
}

func (m *DiamondMiner) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say("Usage: .miner start [force]|area|stop|status|home|sethome|y <n>|probe|selftest")
	}
	switch strings.ToLower(args[0]) {
	case "start":
		// No diamonds in the Nether: hand over to AutoTunnel's covered Ancient Debris mode.
		if w != nil && w.Self.Dimension == packet.DimensionNether && m.mgr != nil {
			if at, ok := m.mgr.byID["autotunnel"].(*AutoTunnel); ok {
				_ = ctx.Say("DiamondMiner: no diamonds in the Nether, starting the Ancient Debris tunnel instead.")
				return at.HandleCommand(ctx, w, ".autotunnel", []string{"start", "debris"})
			}
		}
		force := len(args) >= 2 && strings.EqualFold(args[1], "force")
		if m.lastProbe.HasRun && m.lastProbe.Yaw == "FAIL" && !force {
			return ctx.Say("DiamondMiner: last probe yaw FAILED; refusing to start (use .miner start force to override).")
		}
		if m.probe != nil {
			m.abortProbe(ctx, w, "replaced by start")
		}
		if !m.Enabled() {
			m.setEnabled(true)
		}
		if err := m.OnEnable(ctx, w); err != nil {
			return err
		}
		m.area.active = false
		return ctx.Say("DiamondMiner started.")
	case "area":
		return m.areaCommand(ctx, w, args[1:])
	case "probe":
		return m.startProbe(ctx, w)
	case "selftest":
		return m.startSelfTest(ctx, w)
	case "walktest":
		return m.startWalkTest(ctx, w)
	case "yawtest":
		return m.startYawTest(ctx, w, args[1:])
	case "stop":
		_ = m.OnDisable(ctx, w)
		m.setEnabled(false)
		return ctx.Say("DiamondMiner stopped.")
	case "status":
		return ctx.Say(m.statusLine(w))
	case "sethome":
		if w == nil {
			return ctx.Say("DiamondMiner: world unavailable.")
		}
		m.home = selfFeetPos(w)
		m.hasHome = true
		return ctx.Say(fmt.Sprintf("DiamondMiner home set to (%d, %d, %d).", m.home.X, m.home.Y, m.home.Z))
	case "home":
		if !m.hasHome {
			return ctx.Say("DiamondMiner: no home set (use .miner sethome first).")
		}
		if m.probe != nil {
			m.abortProbe(ctx, w, "replaced by home")
		}
		if !m.Enabled() {
			m.setEnabled(true)
			m.resetRun(w)
		}
		m.stopPlan(ctx, w)
		m.state = minerStateReturn
		m.lastProgressTick = m.tickCount
		m.consecutiveFailures = 0
		m.syncWorldState(w)
		return ctx.Say(fmt.Sprintf("DiamondMiner returning home to (%d, %d, %d).", m.home.X, m.home.Y, m.home.Z))
	case "y":
		if len(args) < 2 {
			return ctx.Say("Usage: .miner y <level>")
		}
		if err := m.targetY.Set(args[1]); err != nil {
			return ctx.Say("DiamondMiner: " + err.Error())
		}
		if m.state == minerStateExplore {
			m.stopPlan(ctx, w)
		}
		return ctx.Say(fmt.Sprintf("DiamondMiner target Y = %d.", m.targetY.Value))
	case "unsafe":
		if len(args) < 2 {
			m.unsafeMode.Value = !m.unsafeMode.Value
		} else if err := m.unsafeMode.Set(args[1]); err != nil {
			return ctx.Say("Usage: .miner unsafe [on|off]")
		}
		if m.unsafeMode.Value {
			clear(m.targetFails)
			clear(m.skipCells)
			m.area.tries = map[miner.Pos]int{}
			return ctx.Say("DiamondMiner: unsafe mode ON (ignores lava, water, gravel, and unknown edges).")
		}
		return ctx.Say("DiamondMiner: unsafe mode OFF (safe hazard checks restored).")
	default:
		return ctx.Say("Usage: .miner start [force]|area|stop|status|home|sethome|y <n>|probe|selftest")
	}
}

func (m *DiamondMiner) statusLine(w *World) string {
	targetStr := "none"
	if m.hasActiveStep() {
		t := m.plan.Target
		targetStr = fmt.Sprintf("(%d,%d,%d)", t.X, t.Y, t.Z)
	}
	diamonds := 0
	if w != nil && !m.startTime.IsZero() {
		diamonds = minerDiamondsCollected(w, m.startDiamonds, m.startPicked)
	}
	var elapsed time.Duration
	rate := 0.0
	if !m.startTime.IsZero() {
		elapsed = time.Since(m.startTime).Truncate(time.Second)
		if mins := time.Since(m.startTime).Minutes(); mins > 0 {
			rate = float64(diamonds) / mins
		}
	}
	line := fmt.Sprintf("DiamondMiner [%s] target=%s diamonds=%d blocks=%d elapsed=%s rate=%.1f/min",
		m.state.String(), targetStr, diamonds, m.blocksBroken, elapsed, rate)
	if m.sv.recoveryReason != "" {
		line += " recovery=" + m.sv.recoveryReason
	}
	if m.area.active && m.area.set {
		line += fmt.Sprintf(" area=%s mode=%s left=%d", m.area.size(), m.currentAreaMode(), m.area.left)
	}
	if m.lastSelfTest != "" {
		line += " selftest=" + strings.SplitN(m.lastSelfTest, ":", 2)[0]
	}
	return line
}

func (m *DiamondMiner) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.pup != nil && m.pup.onServer(w, pk) {
		return nil, true
	}
	if m.probe != nil {
		if minerToolsBusy(w) {
			m.abortProbe(ctx, w, "another module owns the tools")
		} else {
			m.onProbeServerPacket(ctx, w, pk)
		}
	}
	switch p := pk.(type) {
	case *packet.UpdateBlock:
		if m.area.active && p.Layer == 0 {
			m.areaOnBlockUpdate(w, p.Position, p.NewBlockRuntimeID)
		}
		pos := miner.Pos{X: p.Position.X(), Y: p.Position.Y(), Z: p.Position.Z()}
		if m.grid != nil {
			m.grid.Invalidate(pos)
		}
		if name, ok := xray.BlockName(p.NewBlockRuntimeID); ok {
			if miner.Classify(name) == miner.Ore {
				m.ores.Add(pos)
			} else {
				m.ores.Remove(pos)
			}
		} else if name, ok := w.Block(pos.X, pos.Y, pos.Z); ok {
			if miner.Classify(name) == miner.Ore {
				m.ores.Add(pos)
			} else {
				m.ores.Remove(pos)
			}
		} else {
			m.ores.Remove(pos)
		}
	case *packet.Respawn:
		m.halt(ctx, w, "respawned")
		if m.grid != nil {
			m.grid.Reset()
		}
		m.ores = miner.OreIndex{}
		m.breadcrumbs = miner.Breadcrumbs{}
	case *packet.UpdateSubChunkBlocks:
		if m.area.active {
			for _, ch := range p.Blocks {
				m.areaOnBlockUpdate(w, ch.BlockPos, ch.BlockRuntimeID)
			}
		}
	case *packet.InventoryContent, *packet.InventorySlot, *packet.InventoryTransaction:
		if m.area.active {
			m.area.fill.places.uses.observe(w)
		}
	case *packet.ChangeDimension:
		m.halt(ctx, w, "changed dimension")
		if m.grid != nil {
			m.grid.Reset()
		}
		m.ores = miner.OreIndex{}
		m.breadcrumbs = miner.Breadcrumbs{}
		m.hasHome = false
	case *packet.SetHealth:
		if p.Health <= 0 {
			m.halt(ctx, w, "player died")
		}
	case *packet.ActorEvent:
		if p.EntityRuntimeID == w.Self.RuntimeID && p.EventType == packet.ActorEventTalismanActivate &&
			m.Enabled() && m.state != minerStateHalted &&
			((m.leaveOnTotem != nil && m.leaveOnTotem.Value) || (m.quitOnStop != nil && m.quitOnStop.Value)) {
			wasHalted := m.state == minerStateHalted
			m.halt(ctx, w, "totem popped")
			if !wasHalted && ctx != nil && (m.quitOnStop == nil || !m.quitOnStop.Value) {
				_ = ctx.SendToClient(&packet.Disconnect{Message: "DiamondMiner stopped: totem popped"})
			}
		}
	}
	return pk, false
}

// OnTick evaluates the supervisor FSM at 20 Hz.
func (m *DiamondMiner) OnTick(ctx Ctx, w *World) error {
	m.tickCount++
	m.walkMu.Lock()
	walkErr := m.walkError
	m.walkError = nil
	m.walkMu.Unlock()
	if walkErr != nil && ctx != nil {
		_ = ctx.Say("DiamondMiner walker error: " + walkErr.Error())
	}
	if !m.Enabled() {
		m.setForward(ctx, w, false)
		return nil
	}
	if m.yawTest != nil || m.walkTest != nil || m.selfTest != nil {
		return nil
	}
	if w.Self.Dead {
		m.halt(ctx, w, "player died")
		return nil
	}
	if m.state == minerStateHalted {
		m.setForward(ctx, w, false)
		m.syncWorldState(w)
		return nil
	}
	if m.probe != nil {
		m.syncWorldState(w)
		return nil
	}

	m.ensureGrid(w)
	m.pollPlanResult(ctx, w)
	if m.state == minerStateHalted {
		return nil
	}
	m.supervisorTick(ctx, w)
	if m.state == minerStateHalted {
		return nil
	}
	if m.sv.manualYielded {
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return nil
	}

	// 1. Damage and threats come first: they cancel eating and inventory work.
	hurt := m.tookDamage(w)
	if !m.isUnsafe() {
		if hz := minerFluidHazard(w); hz != "" {
			// Lava next to us or water over our head: treat it like a hit (retreat, seal, wait).
			if m.state != minerStateRetreat && m.quietSinceDamage() && ctx != nil {
				_ = ctx.Say("DiamondMiner: " + hz + ", backing off")
			}
			m.damageTick, hurt = m.tickCount, true
		}
	}
	_, rule, threatened := m.threatRule(w)
	if threatened || hurt {
		m.abortSupplies(ctx, w)
	} else if m.supplies(ctx, w) {
		// 2. Vitals and supplies: eat, move picks/food into the hotbar, drop junk, or pause to heal.
		m.syncWorldState(w)
		return nil
	}
	if m.state == minerStateHalted {
		return nil
	}

	// 3. Threat or damage -> retreat along the breadcrumbs, seal the tunnel, wait until quiet.
	if threatened || hurt {
		n := rule.retreat
		if !threatened {
			n = minerRetreatCells
		}
		pausedForThreat := m.state == minerStatePaused && m.pauseReason == "threat"
		if m.state != minerStateRetreat {
			if !pausedForThreat || (hurt && !m.seal.active && !m.seal.done) {
				m.startRetreatFrom(ctx, w, n)
			} else {
				m.setForward(ctx, w, false)
				m.breaker.abort()
			}
		}
		if m.state == minerStateRetreat {
			m.checkWatchdog(ctx, w)
		}
		m.syncWorldState(w)
		return nil
	}

	// Another player close by (optional): stand still until they leave.
	if m.state != minerStateRetreat && !(m.state == minerStatePaused && m.pauseReason == "threat") {
		if name, ok := m.playerNearby(w); ok {
			if m.state != minerStatePaused || m.pauseReason != minerPausePlayer {
				m.pauseFor(ctx, w, minerPausePlayer)
				if ctx != nil {
					_ = ctx.Say("DiamondMiner: paused, " + name + " is nearby")
				}
			}
			m.lastProgressTick = m.tickCount
			m.syncWorldState(w)
			return nil
		}
	}

	// Handle post-retreat pause cooldown or vitals recovery.
	if m.state == minerStatePaused {
		if m.pauseReason == "threat" && (m.retreatPauseTicks > 0 || m.seal.active || !m.quietSinceDamage()) {
			if m.retreatPauseTicks > 0 {
				m.retreatPauseTicks--
			}
			m.setForward(ctx, w, false)
			m.lastProgressTick = m.tickCount
			m.syncWorldState(w)
			return nil
		}
		m.pauseReason = ""
		m.retreatPauseTicks = 0
		m.lastProgressTick = m.tickCount
		resume := m.sup.resume
		m.sup.resume = 0
		if resume == minerStateMining || resume == minerStateExplore || (resume == minerStateReturn && m.hasHome) {
			m.state = resume
		} else if m.planKind == minerPlanReturn && m.hasHome {
			m.state = minerStateReturn
		} else if m.planKind == minerPlanExplore {
			m.state = minerStateExplore
		} else {
			m.state = minerStateMining
		}
	}

	// Continue active retreat until it reaches its retreat goal (even if mob fell out of range).
	if m.state == minerStateRetreat {
		if !m.hasActiveStep() {
			m.state = minerStatePaused
			m.pauseReason = "threat"
			m.retreatPauseTicks = minerRetreatPauseTicks
			m.setForward(ctx, w, false)
		} else {
			m.checkWatchdog(ctx, w)
		}
		m.syncWorldState(w)
		return nil
	}

	// 3. Resource check: food reserve, armour durability, usable pickaxe, and free inventory slots.
	if m.foodReserve != nil && m.foodReserve.Value > 0 {
		if n := minerFoodCount(w); n <= m.foodReserve.Value {
			m.halt(ctx, w, fmt.Sprintf("low food (%d <= %d)", n, m.foodReserve.Value))
			return nil
		}
	}
	if name, rem, low := minerLowArmour(w, m.pickMinDurability()); low {
		m.halt(ctx, w, fmt.Sprintf("low armour durability (%s: %d left)", strings.TrimPrefix(name, "minecraft:"), rem))
		return nil
	}
	_, hasPick := m.pickSlot(w, false)
	_, hasOrePick := m.pickSlot(w, true)
	freeSlots := w.FreeSlots()
	needOrePick := !m.area.active // area mining only needs a pick for what is in the box
	ignoreInv := m.ignoringInventory()
	if (!hasPick || (needOrePick && !hasOrePick)) && m.stagePick(ctx, w) {
		m.pauseFor(ctx, w, "sorting inventory")
		m.syncWorldState(w)
		return nil
	}
	if !hasPick || (needOrePick && !hasOrePick) || (!ignoreInv && freeSlots == 0 && !m.canMakeRoom(w)) {
		reason := "inventory full"
		switch {
		case !hasPick:
			reason = "no usable pickaxe"
		case !hasOrePick:
			reason = "no iron-or-better pickaxe with durability left (diamond ore drops nothing otherwise)"
		}
		if m.hasHome && (m.quitOnStop == nil || !m.quitOnStop.Value) {
			if m.state != minerStateReturn {
				m.stopPlan(ctx, w)
				m.state = minerStateReturn
				m.lastProgressTick = m.tickCount
				if ctx != nil {
					_ = ctx.Say("DiamondMiner: " + reason + ", returning home.")
				}
			}
		} else {
			m.halt(ctx, w, reason)
			return nil
		}
	}

	// 4. Return home state.
	if m.state == minerStateReturn {
		feet := selfFeetPos(w)
		if feet == m.home {
			m.halt(ctx, w, "returned home")
			return nil
		}
		if !m.hasActiveStep() && m.canPlan() {
			m.requestReturnPlan(ctx, w, feet)
		} else if m.hasActiveStep() {
			m.checkWatchdog(ctx, w)
		}
		m.syncWorldState(w)
		return nil
	}

	// 5. Periodic ore scan (every 40 ticks, and immediately on first tick).
	if !m.hasScanned || (!m.area.active && m.tickCount-m.lastScanTick >= minerScanIntervalTicks) ||
		(m.area.active && m.tickCount-m.lastScanTick >= minerAreaRescanTicks) {
		m.pruneFailures()
		if m.area.active {
			m.scanArea(w)
		} else {
			m.scanOres(w)
		}
		m.lastScanTick = m.tickCount
		m.hasScanned = true
	}

	// 6. Mine/Travel or Explore.
	if m.hasActiveStep() || len(m.shellQueue) > 0 {
		// If currently exploring and an ore just came into range, switch to mining when not mid-break.
		if m.state == minerStateExplore && !m.breaker.active && m.canPlan() && len(m.shellQueue) == 0 {
			feet := selfFeetPos(w)
			if ores := m.candidateOres(w, feet); len(ores) > 0 {
				m.stopPlan(ctx, w)
				m.state = minerStateMining
				m.requestOrePlan(ctx, w, feet, ores)
				m.syncWorldState(w)
				return nil
			}
		}
		m.checkWatchdog(ctx, w)
		m.syncWorldState(w)
		return nil
	}

	if m.updateEdgeCenter(w) {
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return nil
	}

	if m.canPlan() && m.area.active {
		if !m.areaPlan(ctx, w) {
			m.finishArea(ctx, w)
		}
	} else if m.canPlan() {
		feet := selfFeetPos(w)
		if ores := m.candidateOres(w, feet); len(ores) > 0 {
			m.state = minerStateMining
			m.requestOrePlan(ctx, w, feet, ores)
		} else if m.tickCount >= m.chunkWaitTil {
			m.state = minerStateExplore
			m.requestExplorePlan(ctx, w, feet)
		}
	}

	m.syncWorldState(w)
	return nil
}

// OnClientPacket executes active digging, steering, and forward-hold on PlayerAuthInput ticks.
// OnClientPacket runs the miner on each PlayerAuthInput. In packet mode the miner sees and moves the
// puppet: the client's own position and movement inputs never reach the server while it runs.
func (m *DiamondMiner) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.observeClientPacket(ctx, w, pk)
	p, ok := pk.(*packet.PlayerAuthInput)
	if ok && m.selfTest != nil {
		return m.stepSelfTest(ctx, w, p), false
	}
	if !ok || !m.packetMode() || m.yawTest != nil || m.walkTest != nil || m.probe != nil {
		return m.onClientInput(ctx, w, pk)
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.Enabled() || w.Self.Dead || m.state == minerStateHalted {
		m.releasePuppet(ctx, w)
		return m.onClientInput(ctx, w, pk)
	}
	if m.handleManualInput(ctx, w, p) {
		return p, false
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
	// Break times depend on these (5x slower in the air): use the puppet's, not the client's.
	w.Self.OnGround = m.pup.body.onGround
	w.Self.InputData = m.pup.flags
	out, drop := m.onClientInput(ctx, w, &q)
	if drop {
		return out, drop
	}
	qp, ok := out.(*packet.PlayerAuthInput)
	if !ok || !m.pup.engaged {
		return out, false
	}
	var g puppetGoal
	if m.forwardHeld && m.hasMoveStep {
		var next *miner.Step
		if m.hasActiveStep() && m.stepIdx+1 < len(m.plan.Steps) {
			next = &m.plan.Steps[m.stepIdx+1]
		}
		g = routeGoal(m.pup.body.feet, m.moveStep, next)
	} else if eg, ok := m.edgeCenterGoal(); ok && !m.hasActiveStep() && !m.breaker.active {
		g = eg
	}
	if m.breaker.active {
		bp := m.breaker.pos
		g.look = protocol.Option(mgl32.Vec3{float32(bp.X()) + 0.5, float32(bp.Y()) + 0.5, float32(bp.Z()) + 0.5})
	}
	if look, ok := m.supplyLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.sealLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.plugLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.areaFillLook(); ok {
		g.look = protocol.Option(look)
	}
	m.avoidEndermanGaze(w, &g)
	m.pup.camFollow = m.lookAtMining.Value
	qp.Position = p.Position // client eye, for the sync distance
	res := m.pup.apply(ctx, w, qp, g)
	if m.sv.edgeCenterActive && miner.StandableWith(liveWorldGrid{w: w}, posFromVec3(m.pup.body.feet), m.isUnsafe()) {
		m.sv.edgeCenterActive = false
		m.sv.edgeCenterTicks = 0
		if m.sv.recoveryReason == "edge-center" {
			m.sv.recoveryReason = ""
		}
	}
	if m.pup.failed != "" {
		m.handlePacketRejection(ctx, w, m.pup.failed)
	}
	return res, false
}

func (m *DiamondMiner) packetMode() bool { return m.moveMode != nil && m.moveMode.Value == "packet" }

// canWalk reports whether the miner can move the player by itself.
func (m *DiamondMiner) canWalk() bool { return m.walker != nil || m.packetMode() }

// releasePuppet hands movement back to the client where the puppet stopped.
func (m *DiamondMiner) releasePuppet(ctx Ctx, w *World) {
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
}

func (m *DiamondMiner) onClientInput(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	if m.yawTest != nil {
		m.stepYawTest(ctx, w, p)
		return p, false
	}
	if m.walkTest != nil {
		m.stepWalkTest(ctx, w, p)
		return p, false
	}
	m.inputYaw, m.inputTick = p.Yaw, p.Tick
	m.inputFeet = p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	if m.keyMode() && (m.lookAtMining == nil || !m.lookAtMining.Value) {
		m.yaw.active = false
		m.yawErr = 0
		if m.forwardHeld {
			m.setForward(ctx, w, true)
		}
	} else {
		m.updateYaw(ctx, w)
	}
	busy := minerToolsBusy(w) || w.Self.isSyntheticBreak(p.Tick)
	if pr := m.probe; pr != nil {
		if !m.Enabled() || w.Self.Dead {
			m.abortProbe(ctx, w, "stopped")
			m.breaker.flushAbort(p)
			m.syncWorldState(w)
			return p, false
		}
		feet := minerInputFeet(p)
		if busy {
			m.abortProbe(ctx, w, "another module owns the tools")
		} else if pr.breakHasTgt && (pr.step == probeStepBreak || pr.step == probeStepWall) {
			target := pr.breakTarget
			if target == minerFloor(feet) || !safeToDigLive(w, target) ||
				blockCenterDist(p.Position, protocol.BlockPos{target.X, target.Y, target.Z}) > maxBlockReach {
				m.abortProbe(ctx, w, "break target became unsafe")
			}
		}
		m.breaker.flushAbort(p)
		if m.probe != nil {
			m.stepProbeClient(ctx, w, p)
		}
		m.syncWorldState(w)
		return p, false
	}
	if !m.Enabled() || w.Self.Dead || m.state == minerStateHalted || m.state == minerStatePaused {
		m.breaker.flushAbort(p)
		m.setForward(ctx, w, false)
		if m.Enabled() && m.state == minerStatePaused && !w.Self.Dead {
			m.supplyInput(ctx, w, p)
			m.sealInput(ctx, w, p)
		}
		m.syncWorldState(w)
		return p, false
	}

	// Yield cleanly if another module borrows the hotbar slot or owns the active block breaker.
	if busy {
		if m.breaker.active {
			m.breaker.abort()
		}
		m.breaker.flushAbort(p)
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return p, false
	}

	playerStarting := false
	playerBusy := false
	if actions, ok := p.BlockActions.Value(); ok {
		for _, act := range actions {
			switch act.Action {
			case protocol.PlayerActionStartBreak:
				playerStarting = true
				playerBusy = true
			case protocol.PlayerActionCrackBreak:
				playerBusy = true
			}
		}
	}
	if m.breaker.flushAbort(p) && !m.hasActiveStep() && len(m.shellQueue) == 0 {
		m.syncWorldState(w)
		return p, false
	}
	if playerStarting {
		m.breaker.active = false
		m.breaker.hasFace = false
		m.breaker.ticksRemaining = 0
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return p, false
	}

	m.ensureGrid(w)
	feet := minerInputFeet(p)
	m.areaCheckPending(w, feet, p.Position)
	m.breadcrumbs.Push(feet)
	m.recordWalked(feet)

	// Advance reached steps.
	for m.hasActiveStep() && feet == m.plan.Steps[m.stepIdx].Feet {
		slog.Debug("miner step reached", "feet", feet, "idx", m.stepIdx, "of", len(m.plan.Steps))
		m.lastDir = m.plan.Steps[m.stepIdx].Dir
		m.stepIdx++
		m.lastProgressTick = m.tickCount
		m.consecutiveFailures = 0
		m.saidWalkForward = false
		m.onStepReached(feet)
		if m.state == minerStateMining || m.state == minerStateExplore {
			m.enqueueShellOres(w, feet, p.Position)
		}
	}

	// Handle plan completion.
	if m.planKind != minerPlanNone && !m.hasActiveStep() {
		m.setForward(ctx, w, false)
		switch m.state {
		case minerStateRetreat:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
			m.state = minerStatePaused
			m.pauseReason = "threat"
			m.retreatPauseTicks = minerRetreatPauseTicks
			if m.seal.wanted {
				m.beginSeal(w)
				if m.seal.skipped != "" {
					slog.Debug("miner seal skipped", "why", m.seal.skipped)
				}
			}
			m.syncWorldState(w)
			return p, false
		case minerStateReturn:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
			if feet == m.home {
				m.halt(ctx, w, "returned home")
				return p, false
			}
		default:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
		}
	}

	// Only dig toward the adjacent step. Terrain updates may also remove its floor.
	if m.hasActiveStep() {
		step := m.plan.Steps[m.stepIdx]
		if !(minerStepFrom(feet, step) || minerOvershotDown(feet, step)) || !minerStepSupportedWith(w, step.Feet, m.isUnsafe()) {
			m.stopPlan(ctx, w)
			m.breaker.flushAbort(p)
			m.syncWorldState(w)
			return p, false
		}
	}

	// Continue active block break if one is in progress.
	if m.breaker.active {
		pos := m.breaker.pos
		mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		cls := miner.Classify(name)
		safe := ok && (mpos != minerFloor(feet) || m.mayDigOwnFloor(feet, mpos)) && m.safeToDig(w, mpos) &&
			(!m.breakingShell || minerShellContains(feet, mpos) || (m.area.active && m.areaShellOK(feet, mpos, name)))
		invalid := !ok || cls == miner.Air || cls == miner.Passable || !safe ||
			blockCenterDist(p.Position, pos) > maxBlockReach ||
			w.Self.HeldSlot != m.breakSlot || w.ItemName(w.HeldItem()) != m.breakTool
		finished, destroyed := m.breaker.step(p, invalid)
		if invalid {
			if cls != miner.Air && cls != miner.Passable {
				if m.breakingShell && m.area.active {
					if m.area.tries == nil {
						m.area.tries = map[miner.Pos]int{}
					}
					m.area.tries[mpos]++
					// Only discard from shellQueue if max retries reached or block is actually unreachable/unsafe;
					// transient slot-borrow aborts (e.g. KillAura) stay at the front and retry immediately.
					keepForRetry := m.area.tries[mpos] < minerAreaReachTries && safe &&
						blockCenterDist(p.Position, pos) <= maxBlockReach
					if !keepForRetry && len(m.shellQueue) > 0 && m.shellQueue[0] == mpos {
						m.shellQueue = m.shellQueue[1:]
					}
				} else {
					m.stopPlan(ctx, w)
				}
			} else {
				m.setForward(ctx, w, false)
			}
			m.syncWorldState(w)
			return p, false
		}
		// Valid crack packets count as progress, even for slow tools and sparse inputs.
		m.lastProgressTick = m.tickCount
		if finished && destroyed {
			if cls == miner.Ore && !m.area.active && m.confirmOre != nil && m.confirmOre.Value {
				// Wait for the server's UpdateBlock to confirm the ore actually broke before
				// marking it mined, so lag/rejects never skip a diamond ore.
				retries := 0
				if m.oreConfirm.pos == mpos {
					retries = m.oreConfirm.retries
				}
				m.oreConfirm = minerOreConfirm{active: true, pos: mpos, waitTicks: 0, retries: retries}
				m.setForward(ctx, w, false)
			} else {
				m.areaTrackPending(mpos)
				m.onBlockBroken(mpos)
			}
		}
		if !m.breakingShell && m.hasActiveStep() {
			step := m.plan.Steps[m.stepIdx]
			if step.Kind == miner.Down {
				m.steerOnly(ctx, w, step)
				m.setForward(ctx, w, false)
			} else {
				m.steerAndWalk(ctx, w, step)
			}
		}
		m.syncWorldState(w)
		return p, false
	}

	if playerBusy {
		m.setForward(ctx, w, false)
		m.syncWorldState(w)
		return p, false
	}

	// Confirm an ore break landed server-side before moving on; retry if the ore is still there.
	if m.oreConfirm.active {
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		oc := &m.oreConfirm
		name, ok := w.Block(oc.pos.X, oc.pos.Y, oc.pos.Z)
		cls := miner.Classify(name)
		if ok && (cls == miner.Air || cls == miner.Passable) {
			pos := oc.pos
			m.oreConfirm = minerOreConfirm{}
			m.onBlockBroken(pos)
			m.orePickup = minerOrePickup{
				active:      true,
				pos:         pos,
				startPicked: w.PickedUp["minecraft:diamond"],
				startInv:    minerDiamondCount(w),
				waitTicks:   0,
			}
			m.syncWorldState(w)
			return p, false
		}
		oc.waitTicks++
		if oc.waitTicks < minerOreConfirmTicks {
			m.syncWorldState(w)
			return p, false
		}
		if ok && cls == miner.Ore && oc.retries < minerOreMaxRetries {
			oc.retries++
			oc.active = false
			oc.waitTicks = 0
			// Re-mine the unconfirmed ore on this tick (keep it in shellQueue/step).
			m.startBreakCell(ctx, w, p, oc.pos, name, cls)
			m.syncWorldState(w)
			return p, false
		}
		// Give up after retries to avoid an infinite loop.
		pos := oc.pos
		m.oreConfirm = minerOreConfirm{}
		m.onBlockBroken(pos)
	}

	// Brief pickup window after a confirmed diamond ore break so dropped diamonds are collected.
	if m.orePickup.active {
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		op := &m.orePickup
		op.waitTicks++
		gained := w.PickedUp["minecraft:diamond"] > op.startPicked || minerDiamondCount(w) > op.startInv
		if gained || op.waitTicks >= minerOrePickupTicks {
			m.orePickup = minerOrePickup{}
		} else {
			m.syncWorldState(w)
			return p, false
		}
	}

	// Fill approved lava before breaking the block next to it.
	if m.plug.active {
		m.setForward(ctx, w, false)
		m.plugInput(ctx, w, p)
		m.syncWorldState(w)
		return p, false
	}

	// Area Mine: bridge hollow floors, plug lava/water, and seal the bottom floor before digging/walking.
	if m.areaStepFill(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Something fell or was placed into our head cell: dig it out before it suffocates us.
	if m.tryClearHead(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Harvest queued shell ores before advancing to the next step.
	if m.tryDigShellOre(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Execute current step: dig cells in order, steer, and hold forward.
	if m.hasActiveStep() {
		step := m.plan.Steps[m.stepIdx]
		m.steerOnly(ctx, w, step)

		for _, digPos := range step.Dig {
			name, ok := w.Block(digPos.X, digPos.Y, digPos.Z)
			if !ok {
				// Unloaded/unknown cell -> unsafe, replan.
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			cls := miner.Classify(name)
			if cls == miner.Air || cls == miner.Passable {
				continue
			}
			ownFloor := digPos == minerFloor(feet) && !m.mayDigOwnFloor(feet, digPos)
			if lava, ok := m.plugNextTo(w, digPos); ok && !ownFloor && m.plugEnabled() &&
				blockCenterDist(p.Position, protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}) <= maxBlockReach {
				m.beginPlug(ctx, w, digPos, lava)
				m.syncWorldState(w)
				return p, false
			}
			if ownFloor || !m.safeToDig(w, digPos) {
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			bpos := protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}
			if blockCenterDist(p.Position, bpos) > maxBlockReach {
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			if step.Kind == miner.Down {
				m.setForward(ctx, w, false)
			}
			m.breakingShell = false
			m.startBreakCell(ctx, w, p, digPos, name, cls)
			if m.breaker.active && step.Kind != miner.Down && m.canWalk() {
				m.setForward(ctx, w, true)
			}
			m.syncWorldState(w)
			return p, false
		}

		if !miner.StandableWith(liveWorldGrid{w: w}, step.Feet, m.isUnsafe()) {
			m.stopPlan(ctx, w)
		} else if m.canWalk() {
			m.setForward(ctx, w, true)
		} else {
			m.maybeSayWalkForward(ctx)
		}
	} else if m.sv.edgeCenterActive && !m.breaker.active && !m.packetMode() && m.canWalk() {
		dir := miner.Pos{
			X: clampDir(m.sv.edgeCenterTarget.X - feet.X),
			Z: clampDir(m.sv.edgeCenterTarget.Z - feet.Z),
		}
		if dir == (miner.Pos{}) {
			dir = miner.Pos{X: 1}
		}
		step := miner.Step{Feet: m.sv.edgeCenterTarget, Kind: miner.Flat, Dir: dir}
		m.moveStep, m.hasMoveStep = step, true
		m.steerAndWalk(ctx, w, step)
	} else {
		m.setForward(ctx, w, false)
	}

	m.syncWorldState(w)
	return p, false
}

func (m *DiamondMiner) maybeSayWalkForward(ctx Ctx) {
	if m.canWalk() || m.saidWalkForward || ctx == nil {
		return
	}
	m.saidWalkForward = true
	_ = ctx.Say("DiamondMiner: walk forward")
}

func (m *DiamondMiner) onBlockBroken(pos miner.Pos) {
	slog.Debug("miner broke", "pos", pos)
	m.blocksBroken++
	m.sv.confirmedBlocks++
	m.sv.noTargetTicks = 0
	m.lastProgressTick = m.tickCount
	m.consecutiveFailures = 0
	if m.grid != nil {
		m.grid.Invalidate(pos)
	}
	if m.walked == nil {
		m.walked = make(map[miner.Pos]bool)
	}
	m.walked[pos] = true
	m.ores.Remove(pos)
	delete(m.area.tries, pos)
	m.area.retryPass = 0
	if len(m.shellQueue) > 0 && m.shellQueue[0] == pos {
		m.shellQueue = m.shellQueue[1:]
	}
}

func (m *DiamondMiner) enqueueShellOres(w *World, feet miner.Pos, eye mgl32.Vec3) {
	if m.area.active {
		m.enqueueAreaReach(w, feet, eye)
		return
	}
	// Check shell positions live against w.Block so recently revealed ores are never missed.
	// Skip cells already scheduled in the next step's Dig list so forward tunnel steps stay top-down.
	g := liveWorldGrid{w: w}
	for _, ore := range miner.ShellOres(g, feet) {
		if m.hasActiveStep() {
			inNextDig := false
			for _, d := range m.plan.Steps[m.stepIdx].Dig {
				if d == ore {
					inNextDig = true
					break
				}
			}
			if inNextDig {
				continue
			}
		}
		if !m.safeToDig(w, ore) {
			continue
		}
		if m.tunnelOnly != nil && m.tunnelOnly.Value && !m.isUnsafe() && !m.tunnelShellOreCovered(w, feet, ore) {
			continue
		}
		if blockCenterDist(eye, protocol.BlockPos{ore.X, ore.Y, ore.Z}) > maxBlockReach {
			continue
		}
		dup := false
		for _, q := range m.shellQueue {
			if q == ore {
				dup = true
				break
			}
		}
		if !dup {
			m.shellQueue = append(m.shellQueue, ore)
		}
	}
}

// tunnelShellOreCovered reports whether breaking a wall/ceiling shell ore keeps the tunnel enclosed
// (every 6-neighbor other than our own tunnel cells is solid, with no lava overhead).
func (m *DiamondMiner) tunnelShellOreCovered(w *World, feet, ore miner.Pos) bool {
	head := miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := miner.Pos{X: ore.X + d.X, Y: ore.Y + d.Y, Z: ore.Z + d.Z}
		if nb == feet || nb == head || m.walked[nb] {
			continue
		}
		name, ok := w.Block(nb.X, nb.Y, nb.Z)
		if !ok {
			return false
		}
		switch miner.Classify(name) {
		case miner.Solid, miner.Ore, miner.Unbreakable:
		default:
			return false
		}
	}
	return true
}

func (m *DiamondMiner) tryDigShellOre(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	if m.area.active && len(m.shellQueue) == 0 {
		m.enqueueAreaReach(w, feet, p.Position)
	}
	for len(m.shellQueue) > 0 {
		ore := m.shellQueue[0]
		name, ok := w.Block(ore.X, ore.Y, ore.Z)
		if !ok {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		cls := miner.Classify(name)
		if m.area.active {
			if !m.areaShellOK(feet, ore, name) || !m.safeToDig(w, ore) {
				m.shellQueue = m.shellQueue[1:]
				continue
			}
			if _, exposed := areaExposedFace(w, p.Position, ore); !exposed {
				m.shellQueue = m.shellQueue[1:]
				continue
			}
		} else if cls != miner.Ore || !minerShellContains(feet, ore) || !m.safeToDig(w, ore) {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		bpos := protocol.BlockPos{ore.X, ore.Y, ore.Z}
		maxDist := maxBlockReach
		if m.area.active {
			maxDist = minerAreaStartReach
		}
		if blockCenterDist(p.Position, bpos) > maxDist {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		m.setForward(ctx, w, false)
		m.breakingShell = true
		m.startBreakCell(ctx, w, p, ore, name, cls)
		return true
	}
	m.breakingShell = false
	return false
}

func (m *DiamondMiner) tryClearHead(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	head := miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}
	name, ok := w.Block(head.X, head.Y, head.Z)
	cls := miner.Classify(name)
	if !ok || (cls != miner.Solid && cls != miner.Falling) || !m.safeToDig(w, head) {
		return false
	}
	m.setForward(ctx, w, false)
	m.breakingShell = true
	m.startBreakCell(ctx, w, p, head, name, cls)
	return true
}

func (m *DiamondMiner) startBreakCell(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, blockName string, cls miner.Class) {
	slot, ok := m.toolSlotFor(w, blockName, cls)
	if !ok {
		// No pick that can harvest this (e.g. diamond ore with only stone picks): never waste the ore.
		m.stopPlan(ctx, w)
		return
	}
	swapped := slot != w.Self.HeldSlot
	if swapped {
		equipHotbarSlot(ctx, w, slot)
	}
	held := w.HeldItem()
	ticks, known := breakTicksFor(w, blockName, held)
	if !known {
		m.stopPlan(ctx, w)
		return
	}
	if swapped || (m.area.active && ticks > 1) {
		ticks++
	}
	bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face := faceToward(p.Position, bpos)
	if m.area.active {
		if f, ok := areaExposedFace(w, p.Position, pos); ok {
			face = f
		}
	}
	m.breakTool = w.ItemName(held)
	m.breakSlot = w.Self.HeldSlot
	slog.Debug("miner dig", "pos", pos, "block", blockName, "slot", slot, "tool", m.breakTool, "ench", itemEnchants(held), "ticks", ticks)
	m.lastProgressTick = m.tickCount
	if m.breaker.start(p, bpos, ticks, face) {
		m.areaTrackPending(pos)
		m.onBlockBroken(pos)
	}
}

// steerOnly aims the yaw servo along the step (pure pursuit onto the corridor centre line). While
// walking the aim is only changed for a new heading: the tunnel walls keep the player straight.
func (m *DiamondMiner) steerOnly(ctx Ctx, w *World, step miner.Step) {
	if step.Dir == (miner.Pos{}) {
		return
	}
	if m.packetMode() {
		m.moveStep, m.hasMoveStep = step, true
		return
	}
	if m.keyMode() {
		m.moveStep, m.hasMoveStep = step, true
		if m.lookAtMining != nil && m.lookAtMining.Value {
			m.holdCamera()
			m.updateYaw(ctx, w)
		} else {
			m.yaw.active = false
			m.yawErr = 0
		}
		if m.forwardHeld {
			m.setForward(ctx, w, true) // refresh keys for the new step
		}
		return
	}
	card := cardinalYaw(step.Dir.X, step.Dir.Z)
	if !m.forwardHeld || !m.yaw.active || yawAngleDiff(m.yaw.want, card) > pursuitMaxDevDeg {
		m.yaw.aim(pursuitYaw(m.inputFeet, step), 0)
	}
	m.updateYaw(ctx, w)
}

// walkYawTol is how far off the heading may be while walking. Step-ups need it tight: touch auto-jump
// only fires when walking squarely into the block (live: stuck at 18° off on an Up step).
func (m *DiamondMiner) walkYawTol() float32 {
	if m.hasActiveStep() && m.plan.Steps[m.stepIdx].Kind == miner.Up {
		return minerStepUpYawTolDeg
	}
	return minerWalkYawTolDeg
}

// updateYaw runs the servo, but never while forward is held. Live 2026-11-26: with the touch joystick
// held the client applies only ~10% of a MovePlayer turn (vs ~60-100% released), and every Reset also
// snaps the player back to its last reported position. So small errors are left to the walls; a real
// turn releases forward, waits for the release to land on the device, then turns.
func (m *DiamondMiner) updateYaw(ctx Ctx, w *World) {
	if !m.yaw.active || m.packetMode() {
		m.yawErr = 0
		return
	}
	m.yawErr = yawAngleDiff(m.yaw.want, m.inputYaw)
	if m.forwardHeld {
		if m.yawErr <= m.walkYawTol() {
			return
		}
		m.setForward(ctx, w, false)
	}
	if m.walker != nil && m.tickCount-m.forwardOffTick < minerTurnSettleTicks {
		return
	}
	m.yawErr = m.yaw.track(ctx, w, m.inputYaw, m.inputTick)
}

func (m *DiamondMiner) steerAndWalk(ctx Ctx, w *World, step miner.Step) {
	m.steerOnly(ctx, w, step)
	if m.canWalk() {
		m.setForward(ctx, w, true)
	}
}

func (m *DiamondMiner) hasActiveStep() bool {
	return m.stepIdx >= 0 && m.stepIdx < len(m.plan.Steps)
}

func (m *DiamondMiner) cancelPlan() {
	m.planGen++
	m.planPending = false
	m.drainPlanCh()
	m.plan = miner.Plan{}
	m.planKind = minerPlanNone
	m.stepIdx = 0
	m.shellQueue = nil
	m.breaker.abort()
	m.breakingShell = false
	if m.grid != nil {
		m.grid.Reset()
	}
}

func (m *DiamondMiner) stopPlan(ctx Ctx, w *World) {
	if m.hasActiveStep() {
		_, _, line, _ := runtime.Caller(1)
		slog.Debug("miner stopPlan", "line", line, "step", m.plan.Steps[m.stepIdx], "feet", selfFeetPos(w))
	}
	m.cancelPlan()
	m.setForward(ctx, w, false)
}

func minerFloor(feet miner.Pos) miner.Pos {
	feet.Y--
	return feet
}

func minerInputFeet(p *packet.PlayerAuthInput) miner.Pos {
	return posFromVec3(p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
}

func minerToolsBusy(w *World) bool {
	return w.Self.SlotBorrowedByOther(slotBorrowMiner) || w.Self.BreakingByOther(breakOwnerMiner)
}

func minerStepFrom(feet miner.Pos, step miner.Step) bool {
	dx, dz := step.Feet.X-feet.X, step.Feet.Z-feet.Z
	return abs32(dx)+abs32(dz) == 1 && dx == step.Dir.X && dz == step.Dir.Z && abs32(step.Feet.Y-feet.Y) <= 1
}

// minerOvershotDown reports that the player walked into a step-down column before its floor was dug
// (live 2026-11-26: forward release over adb lags ~0.3 s). It now stands on the step's feet cell.
func minerOvershotDown(feet miner.Pos, step miner.Step) bool {
	return step.Kind == miner.Down && feet == miner.Pos{X: step.Feet.X, Y: step.Feet.Y + 1, Z: step.Feet.Z}
}

// mayDigOwnFloor allows exactly one dig-down: finishing an overshot step-down. The planner already
// checked that cell (no lava/water/falling neighbours) and that the floor under it is solid, and the
// caller re-checks SafeToDig and support live, so this is a controlled 1-block drop.
func (m *DiamondMiner) mayDigOwnFloor(feet, pos miner.Pos) bool {
	if !m.hasActiveStep() {
		return false
	}
	step := m.plan.Steps[m.stepIdx]
	return minerOvershotDown(feet, step) && pos == step.Feet
}

func minerStepSupportedWith(w *World, feet miner.Pos, unsafe bool) bool {
	g := liveWorldGrid{w: w}
	floor := minerFloor(feet)
	switch g.Class(floor) {
	case miner.Solid, miner.Ore, miner.Unbreakable:
		return true
	case miner.Falling:
		if unsafe {
			return true
		}
		below := g.Class(miner.Pos{X: floor.X, Y: floor.Y - 1, Z: floor.Z})
		return below == miner.Solid || below == miner.Ore || below == miner.Unbreakable || below == miner.Falling
	default:
		return false
	}
}

func minerShellContains(feet, ore miner.Pos) bool {
	h := abs32(feet.X-ore.X) + abs32(feet.Z-ore.Z)
	dy := ore.Y - feet.Y
	return h == 1 && (dy == 0 || dy == 1) || h == 0 && (dy == 1 || dy == 2)
}

func (m *DiamondMiner) nearbyThreat(w *World) (*Entity, bool) {
	e, _, ok := m.threatRule(w)
	return e, ok
}

func (m *DiamondMiner) startRetreat(ctx Ctx, w *World) {
	m.stopPlan(ctx, w)
	m.shellQueue = nil
	n := m.retreatCells
	if n <= 0 {
		n = minerRetreatCells
	}
	steps := m.breadcrumbSteps(selfFeetPos(w), n)
	if len(steps) == 0 {
		m.state = minerStatePaused
		m.pauseReason = "threat"
		m.retreatPauseTicks = minerRetreatPauseTicks
		m.setForward(ctx, w, false)
		return
	}
	m.state = minerStateRetreat
	m.plan = miner.Plan{Steps: steps, Target: steps[len(steps)-1].Feet}
	m.planKind = minerPlanRetreat
	m.stepIdx = 0
	m.lastProgressTick = m.tickCount
}

func (m *DiamondMiner) breadcrumbSteps(cur miner.Pos, maxSteps int) []miner.Step {
	rev := m.breadcrumbs.ReversePath()
	var steps []miner.Step
	prev := cur
	for _, p := range rev {
		if p == prev {
			continue
		}
		dx, dy, dz := p.X-prev.X, p.Y-prev.Y, p.Z-prev.Z
		if abs32(dx)+abs32(dz) != 1 || abs32(dy) > 1 {
			continue
		}
		kind := miner.Flat
		if dy < 0 {
			kind = miner.Down
		} else if dy > 0 {
			kind = miner.Up
		}
		steps = append(steps, miner.Step{
			Feet: p,
			Kind: kind,
			Dir:  miner.Pos{X: dx, Z: dz},
		})
		prev = p
		if maxSteps > 0 && len(steps) >= maxSteps {
			break
		}
	}
	return steps
}

func (m *DiamondMiner) checkWatchdog(ctx Ctx, w *World) {
	if m.tickCount-m.lastProgressTick < minerWatchdogTicks {
		return
	}
	m.lastProgressTick = m.tickCount
	curFeet := selfFeetPos(w)
	if m.hasActiveStep() {
		slog.Debug("miner watchdog", "feet", curFeet, "step", m.plan.Steps[m.stepIdx], "target", m.plan.Target, "forward", m.forwardHeld, "yawErr", m.yawErr)
	} else {
		slog.Debug("miner watchdog (no step)", "feet", curFeet, "state", m.state)
	}
	if m.hasActiveStep() {
		step := m.plan.Steps[m.stepIdx]
		expiry := m.tickCount + minerSkipTTL
		if len(step.Dig) > 0 {
			under := miner.Pos{X: curFeet.X, Y: curFeet.Y - 1, Z: curFeet.Z}
			for _, p := range step.Dig {
				if p != curFeet && p != under {
					m.skipCells[p] = expiry
				}
			}
		} else if step.Feet != curFeet {
			m.skipCells[step.Feet] = expiry
		}
		m.recordTargetFailure(m.plan.Target)
	}
	if m.breakingShell && m.area.active && len(m.shellQueue) > 0 {
		if m.area.tries == nil {
			m.area.tries = map[miner.Pos]int{}
		}
		m.area.tries[m.shellQueue[0]]++
		m.shellQueue = m.shellQueue[1:]
	}
	m.consecutiveFailures++
	m.stopPlan(ctx, w)
	failLimit := minerMaxConsecutiveFails
	if m.area.active {
		failLimit = minerAreaMaxConsecutiveFails
	}
	if m.consecutiveFailures >= failLimit {
		if m.keepRunning != nil && m.keepRunning.Value && !m.area.active {
			m.autoRecoverRun(ctx, w, fmt.Sprintf("watchdog (%d failures)", m.consecutiveFailures))
			return
		}
		m.halt(ctx, w, fmt.Sprintf("halted after %d consecutive failures", m.consecutiveFailures))
	}
}

// autoRecoverRun clears transient stuck/pathing state and rotates the tunnel direction instead of
// halting or disconnecting, keeping unattended mining running indefinitely until a real stop reason.
func (m *DiamondMiner) autoRecoverRun(ctx Ctx, w *World, reason string) {
	m.stopPlan(ctx, w)
	m.oreConfirm = minerOreConfirm{}
	m.orePickup = minerOrePickup{}
	clear(m.skipCells)
	clear(m.targetFails)
	m.consecutiveFailures = 0
	m.exploreTurns = 0
	m.chunkWaits = 0
	m.chunkWaitTil = 0
	if m.exploreDir == (miner.Pos{}) {
		m.exploreDir = miner.Pos{X: 1}
	} else {
		m.exploreDir = miner.Pos{X: -m.exploreDir.Z, Z: m.exploreDir.X}
	}
	m.state = minerStateMining
	m.lastProgressTick = m.tickCount
	if ctx != nil {
		_ = ctx.Say("DiamondMiner: recovering from " + reason + ", rotating tunnel.")
	}
}

func (m *DiamondMiner) recordTargetFailure(target miner.Pos) {
	f, exists := m.targetFails[target]
	if !exists && len(m.targetFails) >= minerFailureLimit {
		m.pruneFailures()
		if len(m.targetFails) >= minerFailureLimit {
			var oldest miner.Pos
			expiry := ^uint64(0)
			for p, previous := range m.targetFails {
				if previous.expires < expiry {
					oldest, expiry = p, previous.expires
				}
			}
			delete(m.targetFails, oldest)
		}
	}
	if f.expires <= m.tickCount {
		f.count = 0
	}
	f.count = min(f.count+1, minerMaxTargetFails)
	f.expires = m.tickCount + minerSkipTTL
	m.targetFails[target] = f
}

func (m *DiamondMiner) pruneFailures() {
	for p, f := range m.targetFails {
		if f.expires <= m.tickCount {
			delete(m.targetFails, p)
		}
	}
	for p, expiry := range m.skipCells {
		if expiry <= m.tickCount {
			delete(m.skipCells, p)
		}
	}
}

func (m *DiamondMiner) scanOres(w *World) {
	if w.ScanBlocksNear == nil {
		return
	}
	hits := w.ScanBlocksNear(
		w.Self.Dimension,
		w.Self.Pos.X(), w.Self.Pos.Y(), w.Self.Pos.Z(),
		float32(m.maxOreDist.Value),
		func(id uint32) bool { return diamondOreHashes[id] },
	)
	m.ores = miner.OreIndex{}
	for _, h := range hits {
		p := miner.Pos{X: h.X, Y: h.Y, Z: h.Z}
		if name, ok := w.Block(h.X, h.Y, h.Z); ok && miner.Classify(name) != miner.Ore {
			m.ores.Remove(p)
			continue
		}
		m.ores.Add(p)
	}
}

func (m *DiamondMiner) candidateOres(w *World, feet miner.Pos) []miner.Pos {
	raw := m.ores.Nearest(feet, minerMaxOreGoals*2, int32(m.maxOreDist.Value), func(p miner.Pos) bool {
		f := m.targetFails[p]
		return f.count >= minerMaxTargetFails && f.expires > m.tickCount
	})
	out := make([]miner.Pos, 0, min(len(raw), minerMaxOreGoals))
	for _, p := range raw {
		if name, ok := w.Block(p.X, p.Y, p.Z); ok && miner.Classify(name) != miner.Ore {
			m.ores.Remove(p)
			continue
		}
		out = append(out, p)
		if len(out) >= minerMaxOreGoals {
			break
		}
	}
	return out
}

// pickSlot picks the hotbar pickaxe for a block: forOre picks for diamond ore, else for stone/deepslate.
func (m *DiamondMiner) isUnsafe() bool {
	if m.area.active {
		return (m.areaUnsafe != nil && m.areaUnsafe.Value) || (m.unsafeMode != nil && m.unsafeMode.Value)
	}
	return m.unsafeMode != nil && m.unsafeMode.Value
}

func (m *DiamondMiner) safeToDig(w *World, p miner.Pos) bool {
	if m.area.active {
		return m.areaSafeToDig(w, p)
	}
	return miner.SafeToDigWith(liveWorldGrid{w: w}, p, m.isUnsafe())
}

func (m *DiamondMiner) ignoringInventory() bool {
	return m.area.active || (m.ignoreFullInv != nil && m.ignoreFullInv.Value)
}

func (m *DiamondMiner) toolSlotFor(w *World, blockName string, cls miner.Class) (int, bool) {
	if cls != miner.Ore {
		if preferred := preferredTools(blockName); len(preferred) > 0 && preferred[0] != "pickaxe" {
			if slot := bestDurableHotbarTool(w, preferred, m.pickMinDurability()); slot >= 0 {
				return slot, true
			}
			if slot, ok := nonToolHotbarSlot(w); ok {
				return slot, true
			}
		}
	}
	return m.pickSlot(w, cls == miner.Ore)
}

func (m *DiamondMiner) pickSlot(w *World, forOre bool) (int, bool) {
	preferSilk := forOre && m.silkTouchOnOre != nil && m.silkTouchOnOre.Value
	return minerPickForWith(w, forOre, forOre && !preferSilk && m.fortuneOnOre.Value, preferSilk, m.pickMinDurability())
}

// pickMinDurability keeps a reserve on each pick while mining; on the way home a worn pick may still
// dig through what blocks the route.
func (m *DiamondMiner) pickMinDurability() int {
	if m.state == minerStateReturn {
		return 2
	}
	return max(m.pickReserve.Value, 10)
}

func (m *DiamondMiner) buildPlanRequest(w *World, kind minerPlanKind, start miner.Pos, ores []miner.Pos, goal miner.Pos) minerPlanRequest {
	m.planGen++
	dx, dz := cardinalForward(w.Self.Yaw)
	opts := miner.DefaultOptions()
	opts.AllowStepUp = m.allowStepUp.Value
	opts.Unsafe = m.isUnsafe()
	if m.tunnelOnly != nil && m.tunnelOnly.Value && !m.area.active {
		opts.CoveredTunnel = true
		if len(m.walked) > 0 {
			prunePosSet(m.walked, start, 128)
			opts.Walked = maps.Clone(m.walked)
		}
	}
	maxOreDist := m.maxOreDist.Value
	if m.area.active {
		opts.ReachBelow = 4
		opts.MaxExpansions = 40000
		maxOreDist = max(maxOreDist, 128)
	}

	// Prune expired skip cells and snapshot active ones.
	var skipSnap map[miner.Pos]struct{}
	for p, exp := range m.skipCells {
		if m.tickCount >= exp {
			delete(m.skipCells, p)
			continue
		}
		if skipSnap == nil {
			skipSnap = make(map[miner.Pos]struct{}, len(m.skipCells))
		}
		skipSnap[p] = struct{}{}
	}

	effSlot, hasEff := m.pickSlot(w, false)
	fortSlot, hasFort := m.pickSlot(w, true)
	var effPick, fortPick protocol.ItemInstance
	if hasEff {
		effPick = w.Inventory[effSlot]
	}
	if hasFort {
		fortPick = w.Inventory[fortSlot]
	}

	blockAt := minerBlockLookup(w)
	if m.plugEnabled() && len(m.plugOK) > 0 {
		blockAt = plugOverlay(maps.Clone(m.plugOK), blockAt) // the plan runs off-thread
	}

	recent := m.breadcrumbs.ReversePath()
	if len(recent) > 64 {
		recent = recent[:64]
	}
	return minerPlanRequest{
		gen:          m.planGen,
		dimension:    w.Self.Dimension,
		kind:         kind,
		start:        start,
		startDir:     miner.Pos{X: dx, Z: dz},
		ores:         append([]miner.Pos(nil), ores...),
		goal:         goal,
		targetY:      int32(m.targetY.Value),
		maxOreDist:   maxOreDist,
		recentVisits: recent,
		opts:         opts,
		blockAt:      blockAt,
		skip:         skipSnap,
		snapWorld:    snapshotWorldForTiming(w, effPick, fortPick),
		effPick:      effPick,
		fortPick:     fortPick,
		hasFortPick:  hasFort,
		fortuneOnOre: m.fortuneOnOre.Value,
	}
}

// One immutable snapshot per sub-chunk gives a plan a consistent local view.
// Live execution still checks current blocks via World.Block.
func minerBlockLookup(w *World) func(x, y, z int32) (string, bool) {
	bulk, fallback, dim := w.BlockIDsSub, w.BlockAt, w.Self.Dimension
	if bulk == nil {
		return fallback
	}
	loaded := make(map[miner.Pos]*[4096]uint32)
	return func(x, y, z int32) (string, bool) {
		key := miner.Pos{X: x >> 4, Y: y >> 4, Z: z >> 4}
		ids, seen := loaded[key]
		if !seen {
			if chunk, ok := bulk(dim, key.X, key.Y, key.Z); ok {
				ids = chunk
			}
			loaded[key] = ids
		}
		if ids != nil {
			index := (x&15)<<8 | (z&15)<<4 | (y & 15)
			if name, ok := xray.BlockName(ids[index]); ok {
				return name, true
			}
		}
		if fallback == nil {
			return "", false
		}
		return fallback(x, y, z)
	}
}

func (m *DiamondMiner) requestOrePlan(ctx Ctx, w *World, feet miner.Pos, ores []miner.Pos) {
	m.approvePlugs(w, ores)
	req := m.buildPlanRequest(w, minerPlanOre, feet, ores, miner.Pos{})
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) requestExplorePlan(ctx Ctx, w *World, feet miner.Pos) {
	// Keep going the way we were travelling; the camera yaw is the user's in packet mode, not ours.
	if m.exploreDir == (miner.Pos{}) {
		if m.lastDir.X != 0 || m.lastDir.Z != 0 {
			m.exploreDir = miner.Pos{X: m.lastDir.X, Z: m.lastDir.Z}
		} else {
			dx, dz := cardinalForward(w.Self.Yaw)
			m.exploreDir = miner.Pos{X: dx, Z: dz}
		}
	}
	dx, dz := m.exploreDir.X, m.exploreDir.Z
	ty := int32(m.targetY.Value)
	goalY := ty
	if feet.Y-ty > minerExploreDist {
		goalY = feet.Y - minerExploreDist
	} else if ty-feet.Y > minerExploreDist {
		if m.allowStepUp.Value {
			goalY = feet.Y + minerExploreDist
		} else {
			goalY = feet.Y
		}
	} else if ty > feet.Y && !m.allowStepUp.Value {
		goalY = feet.Y
	}
	goal := miner.Pos{X: feet.X + dx*minerExploreDist, Y: goalY, Z: feet.Z + dz*minerExploreDist}
	req := m.buildPlanRequest(w, minerPlanExplore, feet, nil, goal)
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) requestReturnPlan(ctx Ctx, w *World, feet miner.Pos) {
	req := m.buildPlanRequest(w, minerPlanReturn, feet, nil, m.home)
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) dispatchPlan(ctx Ctx, w *World, req minerPlanRequest) {
	if !m.canPlan() {
		return
	}
	m.planPending = true
	if m.syncTest {
		res := executePlanRequest(req)
		m.applyPlanResult(ctx, w, res)
		return
	}
	done := make(chan minerPlanResult, 1)
	m.planCh = done
	go func() {
		if err := supervise.Run(slog.Default(), "diamondminer.plan", func() error {
			done <- executePlanRequest(req)
			return nil
		}); err != nil {
			done <- minerPlanResult{
				gen:       req.gen,
				start:     req.start,
				dimension: req.dimension,
				kind:      req.kind,
				failure:   miner.PlanNoSafeRoute,
				ores:      req.ores,
				goal:      req.goal,
			}
		}
	}()
}

func (m *DiamondMiner) canPlan() bool { return !m.planPending && m.planCh == nil }

func (m *DiamondMiner) pollPlanResult(ctx Ctx, w *World) {
	select {
	case res := <-m.planCh:
		m.planCh = nil
		m.applyPlanResult(ctx, w, res)
	default:
	}
}

func (m *DiamondMiner) applyPlanResult(ctx Ctx, w *World, res minerPlanResult) {
	if res.gen != m.planGen {
		return // stale result discarded
	}
	m.planPending = false
	if res.dimension != w.Self.Dimension || res.start != selfFeetPos(w) {
		m.stopPlan(ctx, w)
		return
	}
	if res.ok && len(res.plan.Steps) > 0 {
		slog.Debug("miner plan", "kind", res.kind, "via", res.via, "start", res.start, "target", res.plan.Target,
			"steps", len(res.plan.Steps), "cost", res.plan.Cost, "expanded", res.plan.Expanded, "first", res.plan.Steps[0])
		m.plan = res.plan
		m.planKind = res.kind
		m.stepIdx = 0
		m.lastProgressTick = m.tickCount
		if res.via == "frontier" || res.via == "escape-tunnel" {
			m.sv.recoveryReason = res.via
		} else if res.kind == minerPlanOre && (m.sv.recoveryReason == "frontier" || m.sv.recoveryReason == "escape-tunnel" || m.sv.recoveryReason == "no-target-rotate") {
			m.sv.recoveryReason = ""
		}
		if res.kind == minerPlanExplore {
			m.exploreTurns, m.chunkWaits = 0, 0
		}
		return
	}

	// Plan failed.
	slog.Debug("miner plan failed", "kind", res.kind, "failure", res.failure, "start", res.start, "ores", len(res.ores), "goal", res.goal)
	if res.failure != miner.PlanOK && !m.sv.packetRecovering && !m.sv.manualYielded {
		m.sv.recoveryReason = string(res.failure)
	}
	m.stopPlan(ctx, w)
	switch res.kind {
	case minerPlanReturn:
		// Fall back to reversing our breadcrumbs when A* home cannot reach (e.g. unloaded chunks).
		if steps := m.breadcrumbSteps(selfFeetPos(w), 0); len(steps) > 0 {
			m.plan = miner.Plan{Steps: steps, Target: steps[len(steps)-1].Feet}
			m.planKind = minerPlanReturn
			m.stepIdx = 0
			m.lastProgressTick = m.tickCount
			return
		}
	case minerPlanOre:
		// Unreachable ores are blacklisted after a few tries (recordTargetFailure); that alone must
		// not halt the run: the next tick plans other ores or explores (live 2026-11-26).
		for _, ore := range res.ores {
			m.recordTargetFailure(ore)
		}
		return
	case minerPlanExplore:
		if m.area.active {
			// Mark floor cell below unreachable walk goal so areaFillWalkGoals moves on.
			m.area.fill.places.skip(protocol.BlockPos{res.goal.X, res.goal.Y - 1, res.goal.Z}, m.tickCount+areaFillSkipBackoff)
			m.area.fill.places.skip(protocol.BlockPos{res.goal.X, res.goal.Y, res.goal.Z}, m.tickCount+areaFillSkipBackoff)
			return
		}
		// Chunks ahead not loaded yet (common on Realms): wait for them before calling it a dead end.
		if res.failure == miner.PlanUnknownTerrain && m.chunkWaits < minerChunkWaitTries {
			m.chunkWaits++
			m.chunkWaitTil = m.tickCount + minerChunkWaitTicks
			m.lastProgressTick = m.tickCount
			return
		}
		m.chunkWaits = 0
		// Blocked this way (lava, bedrock, unknown chunks): turn 90° and try again; only all four
		// directions failing counts as a failure.
		m.exploreDir = miner.Pos{X: -m.exploreDir.Z, Z: m.exploreDir.X}
		if m.exploreTurns++; m.exploreTurns < 4 {
			return
		}
		m.exploreTurns = 0
	}

	m.consecutiveFailures++
	if m.consecutiveFailures >= minerMaxConsecutiveFails {
		if m.keepRunning != nil && m.keepRunning.Value && !m.area.active {
			m.autoRecoverRun(ctx, w, fmt.Sprintf("plan failures (%d)", m.consecutiveFailures))
			return
		}
		m.halt(ctx, w, fmt.Sprintf("halted after %d consecutive failures", m.consecutiveFailures))
	}
}

func executePlanRequest(req minerPlanRequest) minerPlanResult {
	res := minerPlanResult{
		gen:       req.gen,
		start:     req.start,
		dimension: req.dimension,
		kind:      req.kind,
		ores:      req.ores,
		goal:      req.goal,
	}
	timing := func(blockName string) int {
		pick := req.effPick
		if miner.Classify(blockName) == miner.Ore && req.fortuneOnOre && req.hasFortPick {
			pick = req.fortPick
		}
		ticks, ok := breakTicksFor(req.snapWorld, blockName, pick)
		if !ok {
			return -1
		}
		return ticks
	}
	baseGrid := miner.NewCachedGrid(req.blockAt, timing)
	var g miner.Grid = baseGrid
	if len(req.skip) > 0 {
		g = &penalisedGrid{CachedGrid: baseGrid, skip: req.skip}
	}

	switch req.kind {
	case minerPlanOre:
		maxDist := req.maxOreDist
		if maxDist <= 0 {
			maxDist = 48
		}
		out := miner.PlanOresBounded(g, req.start, req.startDir, req.ores, maxDist, req.opts)
		res.plan, res.failure = out.Plan, out.Failure
		if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
			res.ok, res.via = true, "ores"
		}
	case minerPlanReturn:
		res.plan, res.ok = miner.PlanTo(g, req.start, req.startDir, req.goal, req.opts)
		if res.ok {
			res.via = "return"
		} else {
			res.failure = miner.PlanNoSafeRoute
		}
	case minerPlanExplore:
		budget := req.opts.MaxExpansions
		const escapeReserve = 64
		frontierReserve := min(4000, max(0, budget-escapeReserve)/4)
		exploreBudget := max(0, budget-frontierReserve-escapeReserve)

		if exploreBudget > 0 {
			eOpts := req.opts
			eOpts.MaxExpansions = exploreBudget
			res.plan, res.ok = miner.PlanTo(g, req.start, req.startDir, req.goal, eOpts)
			budget = max(0, budget-res.plan.Expanded)
			exploreBudget = max(0, exploreBudget-res.plan.Expanded)
			if res.ok {
				res.via = "explore"
			}
		}
		if !res.ok && exploreBudget > 0 {
			// Fall back to shorter distances along the same heading if the far cell is blocked/unloaded.
			for _, dist := range []int32{8, 4} {
				if exploreBudget <= 0 {
					break
				}
				gy := req.targetY
				if req.start.Y-gy > dist {
					gy = req.start.Y - dist
				} else if gy-req.start.Y > dist {
					if req.opts.AllowStepUp {
						gy = req.start.Y + dist
					} else {
						gy = req.start.Y
					}
				} else if gy > req.start.Y && !req.opts.AllowStepUp {
					gy = req.start.Y
				}
				alt := miner.Pos{
					X: req.start.X + req.startDir.X*dist,
					Y: gy,
					Z: req.start.Z + req.startDir.Z*dist,
				}
				eOpts := req.opts
				eOpts.MaxExpansions = exploreBudget
				p, ok := miner.PlanTo(g, req.start, req.startDir, alt, eOpts)
				budget = max(0, budget-p.Expanded)
				exploreBudget = max(0, exploreBudget-p.Expanded)
				if ok {
					res.plan, res.ok, res.via = p, true, "explore"
					break
				}
			}
		}
		if !res.ok && exploreBudget > 0 && req.opts.CoveredTunnel {
			// Cave-bypass candidates: try lateral (left/right) and vertical offsets around a cave.
			left := miner.Pos{X: -req.startDir.Z, Z: req.startDir.X}
			if left == (miner.Pos{}) {
				left = miner.Pos{X: 0, Z: 1}
			}
			offsets := [][3]int32{
				{8, 4, 0}, {8, -4, 0}, {4, 4, 0}, {4, -4, 0},
				{8, 0, -2}, {8, 0, 2}, {6, 4, -2}, {6, -4, -2},
				{0, 6, 0}, {0, -6, 0},
			}
			for _, off := range offsets {
				if exploreBudget <= 0 {
					break
				}
				if off[2] > 0 && !req.opts.AllowStepUp {
					continue
				}
				gy := max(int32(-60), min(int32(-16), req.start.Y+off[2]))
				alt := miner.Pos{
					X: req.start.X + req.startDir.X*off[0] + left.X*off[1],
					Y: gy,
					Z: req.start.Z + req.startDir.Z*off[0] + left.Z*off[1],
				}
				eOpts := req.opts
				eOpts.MaxExpansions = min(exploreBudget, 2500)
				p, ok := miner.PlanTo(g, req.start, req.startDir, alt, eOpts)
				budget = max(0, budget-p.Expanded)
				exploreBudget = max(0, exploreBudget-p.Expanded)
				if ok {
					res.plan, res.ok, res.via = p, true, "explore"
					break
				}
			}
		}
		if !res.ok && budget > escapeReserve {
			fOpts := req.opts
			fOpts.MaxExpansions = min(4000, budget-escapeReserve)
			out := miner.PlanFrontier(g, req.start, req.startDir, fOpts, miner.FrontierOptions{
				RecentVisits: req.recentVisits,
			})
			budget = max(0, budget-out.Plan.Expanded)
			if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
				res.plan, res.ok, res.via = out.Plan, true, "frontier"
			} else {
				res.failure = out.Failure
			}
		}
		if !res.ok && budget > 0 {
			escOpts := req.opts
			escOpts.MaxExpansions = min(escapeReserve, budget)
			out := miner.PlanEscapeTunnel(g, req.start, req.startDir, escOpts, req.recentVisits)
			if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
				res.plan, res.ok, res.via = out.Plan, true, "escape-tunnel"
			} else if res.failure == miner.PlanOK || res.failure == miner.PlanNoSafeRoute {
				res.failure = out.Failure
			}
		}
	}
	return res
}

type penalisedGrid struct {
	*miner.CachedGrid
	skip map[miner.Pos]struct{}
}

// Class forbids digging skip cells. Cells that are already open stay walkable: once dug (often by
// the very step that tripped the watchdog) the player may be standing in them.
func (g *penalisedGrid) Class(p miner.Pos) miner.Class {
	c := g.CachedGrid.Class(p)
	if _, blocked := g.skip[p]; blocked && c != miner.Air && c != miner.Passable {
		return miner.Avoid
	}
	return c
}

type liveWorldGrid struct{ w *World }

func (g liveWorldGrid) Class(p miner.Pos) miner.Class {
	name, ok := g.w.Block(p.X, p.Y, p.Z)
	if !ok {
		return miner.Unknown
	}
	return miner.Classify(name)
}

func (g liveWorldGrid) BreakTicks(miner.Pos) int { return 0 }

func safeToDigLive(w *World, p miner.Pos) bool {
	return miner.SafeToDig(liveWorldGrid{w: w}, p)
}

func snapshotWorldForTiming(w *World, effPick, fortPick protocol.ItemInstance) *World {
	snap := &World{
		Self:      w.Self,
		ItemNames: make(map[int32]string, 2),
		Effects:   make(map[int32]EffectState, len(w.Effects)),
		Armour:    append([]protocol.ItemInstance(nil), w.Armour...),
	}
	if effPick.Stack.NetworkID != 0 {
		snap.ItemNames[effPick.Stack.NetworkID] = w.ItemName(effPick)
	}
	if fortPick.Stack.NetworkID != 0 {
		snap.ItemNames[fortPick.Stack.NetworkID] = w.ItemName(fortPick)
	}
	for k, v := range w.Effects {
		snap.Effects[k] = v
	}
	if playerUnderwater(w) {
		snap.BlockAt = func(x, y, z int32) (string, bool) { return "minecraft:water", true }
	}
	return snap
}

func (m *DiamondMiner) setForward(ctx Ctx, w *World, on bool) {
	// Don't walk while the camera is still far off the target heading (we'd scrape diagonally).
	if on && m.yaw.active && m.yawErr > m.walkYawTol() {
		on = false
	}
	keys := ""
	if on && m.keyMode() {
		keys = m.moveKeys()
	}
	if m.forwardHeld == on && keys == m.keysHeld {
		return
	}
	m.forwardHeld = on
	m.keysHeld = keys
	if !on {
		m.forwardOffTick = m.tickCount
	}
	if m.walker == nil || m.packetMode() {
		return
	}
	var inputMode uint32
	if w != nil {
		inputMode = w.Self.InputMode
	}
	mode, touchX, touchY, touchDrag := "auto", 0.15, 0.74, minerMinTouchDrag
	if m.mgr != nil {
		if mod, ok := m.mgr.Module("autowalk"); ok {
			if aw, ok := mod.(*AutoWalk); ok {
				if aw.mode.Value != "" && aw.mode.Value != "packet" {
					mode = aw.mode.Value
				}
				touchX = aw.touchX.Value
				touchY = aw.touchY.Value
				touchDrag = aw.touchDrag.Value
			}
		}
	}
	req := WalkRequest{
		On:        on,
		InputMode: inputMode,
		Mode:      mode,
		TouchX:    touchX,
		TouchY:    touchY,
		TouchDrag: touchDrag,
	}
	if m.keyMode() {
		req.Mode, req.Keys = "keys", keys
	}
	if m.syncTest {
		if err := sendMinerWalk(m.walker, req); err != nil {
			if m.onErr != nil {
				m.onErr(err)
			}
			if req.On && ctx != nil {
				_ = ctx.Say("DiamondMiner walker error: " + err.Error())
			}
		}
		return
	}
	m.walkMu.Lock()
	m.walkRequest, m.walkQueued = req, true
	if m.lastHoldDone != nil {
		m.walkMu.Unlock()
		return
	}
	done := make(chan struct{})
	m.lastHoldDone = done
	m.walkMu.Unlock()
	go m.runWalker(m.walker, m.onErr, done)
}

func (m *DiamondMiner) runWalker(walker Walker, onErr func(error), done chan struct{}) {
	defer func() {
		m.walkMu.Lock()
		if m.lastHoldDone == done {
			m.lastHoldDone = nil
			close(done)
		}
		m.walkMu.Unlock()
	}()
	for {
		m.walkMu.Lock()
		if !m.walkQueued {
			m.lastHoldDone = nil
			close(done)
			m.walkMu.Unlock()
			return
		}
		req := m.walkRequest
		m.walkQueued = false
		m.walkMu.Unlock()
		_ = supervise.Run(slog.Default(), "diamondminer.walker", func() error {
			if err := sendMinerWalk(walker, req); err != nil {
				if onErr != nil {
					onErr(err)
				}
				if req.On {
					m.walkMu.Lock()
					m.walkError = err
					m.walkMu.Unlock()
				}
			}
			return nil
		})
	}
}

func sendMinerWalk(walker Walker, req WalkRequest) error {
	if cw, ok := walker.(ConfiguredWalker); ok {
		return cw.HoldForwardWith(req)
	}
	return walker.HoldForward(req.On)
}

func selfFeetPos(w *World) miner.Pos {
	return posFromVec3(w.Self.Feet())
}

func posFromVec3(v mgl32.Vec3) miner.Pos {
	return miner.Pos{
		X: int32(math.Floor(float64(v.X()))),
		// eye-EyeHeight in float32 can land just under a whole block (2.62-1.62 = 0.99999994 at
		// y=1), and recessed full blocks like soul_sand/mud sit at y-0.125; +0.15 keeps both
		// in the standing cell above the floor without shifting half-slabs (0.5).
		Y: int32(math.Floor(float64(v.Y()) + 0.15)),
		Z: int32(math.Floor(float64(v.Z()))),
	}
}

// minerDiamondsCollected is the diamonds gained this run: the larger of the inventory delta (exact once
// the server resyncs the inventory) and the picked-up count (live, from TakeItemActor). An exact
// "minecraft:diamond" match keeps diamond pickaxes and ores out of the count.
func minerDiamondsCollected(w *World, startInv, startPicked int) int {
	d := minerDiamondCount(w) - startInv
	if p := w.PickedUp["minecraft:diamond"] - startPicked; p > d {
		d = p
	}
	if d < 0 {
		return 0
	}
	return d
}

func minerDiamondCount(w *World) int {
	n := 0
	for _, it := range w.Inventory {
		switch w.ItemName(it) {
		case "minecraft:diamond", "minecraft:diamond_ore", "minecraft:deepslate_diamond_ore":
			n += int(it.Stack.Count)
		}
	}
	return n
}
