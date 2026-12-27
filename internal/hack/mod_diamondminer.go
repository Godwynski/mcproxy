package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	minerScanIntervalTicks       = 40   // 2s at 20 Hz
	minerWatchdogTicks           = 80   // 4s without progress -> replan
	minerSkipTTL                 = 1200 // 60s at 20 Hz
	minerMaxTargetFails          = 3
	minerOrePlanFails            = 3   // failed ore plans in a row (8 ores each) before looking elsewhere
	minerOreRestTicks            = 200 // how long it then explores before trying ores again
	minerMaxConsecutiveFails     = 5
	minerAreaMaxConsecutiveFails = 20
	minerRetreatCells            = 4
	minerRetreatPauseTicks       = 60 // 3s pause after completing a threat retreat
	minerExploreDist             = 16
	minerMaxOreGoals             = 8
	minerFailureLimit            = 512
	minerOreConfirmTicks         = 12 // 0.6s wait for server UpdateBlock confirming ore broke
	minerOreMaxRetries           = 3  // re-mine an ore if server rejected the break
	minerOrePickupTicks          = 16 // 0.8s pickup pause after confirmed ore break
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
	floors       *World // block shapes only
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
	oreFails     int       // failed ore plans in a row
	oreRest      uint64    // tick until which out-of-reach ores are left alone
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
	breakOre        bool // the block being broken is an ore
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
	stopReason    string // why the last run ended, for the status line
	startDiamonds int
	startPicked   int       // w.PickedUp["minecraft:diamond"] at run start
	endTime       time.Time // when the run stopped; what happens later is not the miner's
	endDiamonds   int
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
	walkFails    int // key presses in a row that MuMu did not take
	lastHoldDone chan struct{}
}

func init() { Register(func() Module { return NewDiamondMiner() }) }

// NewDiamondMiner returns a disabled, transient DiamondMiner module.
func NewDiamondMiner() *DiamondMiner {
	b := NewBase("diamondminer", "Diamond Miner", CatWorld,
		"Autonomous diamond miner with dig-aware A* pathing, safety guards, and tool selection.")
	return &DiamondMiner{
		Base:            b,
		targetY:         b.Int("targetY", "Target Y", -58, -62, 64),
		maxOreDist:      b.Int("maxOreDist", "Max Ore Dist", 48, 8, 128),
		minHealth:       b.Int("minHealth", "Min Health", 10, 1, 20),
		minHunger:       b.Int("minHunger", "Min Hunger", 8, 1, 20),
		pickReserve:     b.Int("pickReserve", "Pick Reserve", 10, 1, 200),
		foodReserve:     b.Int("foodReserve", "Keep food", 0, 0, 64),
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
	m.oreFails, m.oreRest = 0, 0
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
	m.startTime, m.endTime = time.Now(), time.Time{}
	m.blocksBroken = 0
	m.stopReason = ""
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
	m.area.active = false // the box stays selected, but switching on again looks for diamonds
	m.state = minerStateHalted
	m.endRun(w)
	m.syncWorldState(w)
	return nil
}

// endRun fixes the run's time and diamonds for the status line.
func (m *DiamondMiner) endRun(w *World) {
	if !m.endTime.IsZero() || m.startTime.IsZero() {
		return
	}
	m.endTime = time.Now()
	if w != nil {
		m.endDiamonds = minerDiamondsCollected(w, m.startDiamonds, m.startPicked)
	}
}

func (m *DiamondMiner) halt(ctx Ctx, w *World, reason string) {
	if m.probe != nil {
		m.abortProbe(ctx, w, reason)
		return
	}
	wasHalted, areaRun := m.state == minerStateHalted, m.area.active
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
	m.endRun(w)
	m.syncWorldState(w)
	if !wasHalted {
		m.stopReason = reason
	}
	if !wasHalted && reason != "" && ctx != nil {
		if areaRun && !strings.Contains(reason, "area") {
			_ = ctx.Say("Diamond Miner: area mining stopped: " + reason)
		} else {
			_ = ctx.Say("Diamond Miner: " + reason)
		}
		if m.quitOnStop != nil && m.quitOnStop.Value && minerShouldQuitReason(reason) {
			_ = ctx.SendToClient(&packet.Disconnect{Message: "Diamond Miner stopped: " + reason})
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
		name, ok := xray.BlockName(p.NewBlockRuntimeID)
		if !ok {
			name, ok = w.Block(pos.X, pos.Y, pos.Z)
		}
		if ok && m.wants(pos, name) {
			m.ores.Add(pos)
		} else {
			m.ores.Remove(pos)
		}
		if m.area.active {
			m.area.left = m.ores.Len()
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
				_ = ctx.SendToClient(&packet.Disconnect{Message: "Diamond Miner stopped: totem popped"})
			}
		}
	}
	return pk, false
}

// OnTick evaluates the supervisor FSM at 20 Hz.
func (m *DiamondMiner) OnTick(ctx Ctx, w *World) error {
	m.tickCount++
	m.walkMu.Lock()
	walkErr, walkFails := m.walkError, m.walkFails
	m.walkError = nil
	m.walkMu.Unlock()
	if walkErr != nil && !m.sv.packetRecovering { // a recovery goes back to packets by itself
		if walkFails >= minerMaxWalkFails && m.Enabled() {
			if m.moveMode.Value == "packet" { // the keys were only the way round a spot the server refuses
				m.halt(ctx, w, "the server keeps moving you back here, and walking with MuMu's keys instead failed. "+walkErr.Error()+" Or step aside and press Start again.")
			} else {
				m.halt(ctx, w, "cannot press keys in MuMu. "+walkErr.Error()+" Or set Move with to Packets.")
			}
		} else if walkFails == 1 && ctx != nil {
			_ = ctx.Say("Diamond Miner: could not press keys in MuMu: " + walkErr.Error())
		}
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
				_ = ctx.Say("Diamond Miner: " + hz + ", backing off")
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
					_ = ctx.Say("Diamond Miner: paused, " + name + " is nearby")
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
	if low := m.lowSupplies(w); low != "" {
		m.halt(ctx, w, low)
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
			reason = minerNoOrePick
		}
		if m.hasHome && (m.quitOnStop == nil || !m.quitOnStop.Value) {
			if m.state != minerStateReturn {
				m.stopPlan(ctx, w)
				m.state = minerStateReturn
				m.lastProgressTick = m.tickCount
				if ctx != nil {
					_ = ctx.Say("Diamond Miner: " + reason + ", returning home.")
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

func minerFloor(feet miner.Pos) miner.Pos {
	feet.Y--
	return feet
}

func minerInputFeet(w *World, p *packet.PlayerAuthInput) miner.Pos {
	return standCell(w, p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0}))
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
	if m.area.climb.on && m.area.climb.phase == areaClimbDown {
		return true // our own pillar
	}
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
		m.halt(ctx, w, fmt.Sprintf("gave up after %d failed tries in a row", m.consecutiveFailures))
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
		_ = ctx.Say("Diamond Miner: recovering from " + reason + ", rotating tunnel.")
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

func selfFeetPos(w *World) miner.Pos {
	return standCell(w, w.Self.Feet())
}

// posFromVec3 is the cell a player with feet at v stands in.
func posFromVec3(v mgl32.Vec3) miner.Pos {
	return miner.Pos{
		X: int32(math.Floor(float64(v.X()))),
		// eye-EyeHeight in float32 can land just under a whole block (2.62-1.62 = 0.99999994 at
		// y=1), and soul sand, mud, farmland and village paths end up to 0.125 low; +0.15 keeps both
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
