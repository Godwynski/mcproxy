package hack

import (
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	builderInFlightTimeoutTicks      = 12
	builderRealmInFlightTimeoutTicks = 30
	builderBackoffTicks              = 20
	builderRefusedBackoffTicks       = 3
	// A cell re-sent as air counts as refused only if nothing lands by this many input ticks later:
	// a batch can straddle server ticks, so a neighbour's air refresh may beat the cell's own result.
	builderRefusalWindowTicks = 3
	builderInvCooldownTicks          = 4
	builderReqIDStart                = -7001
	builderAutoLayerFallback         = 1

	// Measured on BDS 1.26.66 (cmd/placebench): placements up to 7.6 blocks from the eye land,
	// 8.0 is refused. Realms run the same server, so 7 leaves a margin for position lag.
	builderDefaultReach = 6.0
	builderMaxReach     = 7.0
	// BDS accepted 32 placements in one tick. An elytra pass by a dense wall on the local BDS built
	// 50 blocks one batch at a time, 91 pipelined in 4s, 148 in 8s and 193 in 16s. Played as a Realm
	// 150-200 ms away (internal/proxy/autobuild_fly_bds_test.go), batches of 32 built 204-252.
	builderDefaultBatch = 32
	builderMaxBatch     = 32
)

var replaceableBlockHashes = mcstructure.ReplaceableHashes()

type builderCellState uint8

const (
	cellUnloaded builderCellState = iota
	cellDone
	cellEmpty
	cellNeedsSecondSlab
	cellWrong
)

type builderInFlight struct {
	sentTick     uint64
	block        mcstructure.PlacedBlock
	doubleSecond bool
	scaffold     bool
	adjusting    bool
	refusedAt    uint64 // input tick after the server re-sent the cell unchanged; 0 when it has not
	slot         int    // hotbar slot the use came from
}

type builderCandidate struct {
	block      mcstructure.PlacedBlock
	plan       mcstructure.PlacementPlan
	hotbarSlot int
	mainSlot   int
	dist       float64
}

type builderStats struct {
	total        int
	done         int
	remaining    int
	wrong        int
	unloaded     int
	readyInReach int
}

type builderShapeSig struct {
	dim   int32
	col   color.RGBA
	pos   mgl32.Vec3
	bound mgl32.Vec3
	box   bool
	text  string
}

// AutoBuilder is a survival-only .mcstructure auto-builder with 3D hologram preview,
// smart directional/slab placement, interactive-block sneak clicking, and inventory staging.
type AutoBuilder struct {
	*Base

	file         *StringSetting
	mode         *EnumSetting
	reach        *FloatSetting
	delay        *IntSetting
	layerMode    *EnumSetting
	autoPull     *BoolSetting
	smartOrient  *BoolSetting
	strictStates *BoolSetting
	hologram     *BoolSetting
	maxHologram  *IntSetting
	hud          *BoolSetting
	filterBlock  *StringSetting
	showLabels   *BoolSetting
	autoSelect   *BoolSetting
	airPlace     *BoolSetting
	realmSafe    *BoolSetting
	minHealth    *IntSetting
	minHunger    *IntSetting
	avoidMobs    *BoolSetting
	allowNight   *BoolSetting
	// blocksPerTick and lineOfSight: see BuilderConfig.BlocksPerTick and LineOfSight.
	blocksPerTick *IntSetting
	lineOfSight   *BoolSetting
	uses          builderUses
	rttTicks      uint64 // smoothed input ticks from sending a placement to seeing it land
	rttMeasured   bool
	claims        [64]builderClaim // positions the client claimed, by input tick
	drift         mgl32.Vec3       // where the server last had the player, relative to the claim
	driftAt       uint64

	mgr       *Manager
	configDir string

	structure  *mcstructure.Structure
	loadedFile string
	blueprint  *mcstructure.Blueprint

	hasOrigin   bool
	origin      mcstructure.Pos
	originDim   int32
	rotation    int
	mirror      string
	activeLayer int32

	cooldown     int
	restoreSlot  int
	borrowedSlot int
	inFlight     map[mcstructure.Pos]builderInFlight
	lateDrops    map[mcstructure.Pos]builderInFlight // cells dropped as refused (refusedAt = drop tick), in case they land late
	backoff      map[mcstructure.Pos]uint64
	attempts     map[mcstructure.Pos]int

	placedCount        int
	completedAnnounced bool
	gamemodeWarned     bool

	nextReqID   int32
	pendingInv  *builderInventoryMove
	invCooldown int
	maxAttempts *IntSetting

	tick          uint64
	dirty         bool
	activeShapes  map[uint64]builderShapeSig
	hasEval       bool
	lastEvalEye   mgl32.Vec3
	lastEvalYaw   float32
	lastEvalPitch float32
	lastEvalSlot  int

	isRealmTarget bool
	swapSettle    int

	hudActive       bool
	hudLastText     string
	hudTicks        int
	activity        string
	lastStatsPlaced int

	peeking bool
	peeked  map[mcstructure.Pos]uint32
	// peekGhost is the blueprint block shown at each peeked cell; peekStale lists chunk
	// columns the server re-sent since, whose ghost blocks the client has dropped.
	peekGhost map[mcstructure.Pos]uint32
	peekStale map[[2]int32]bool
	// peekPending holds planned cells whose chunk the proxy had not loaded when peek was
	// enabled (value: blueprint block index, or -1 for authored air); they are drawn when
	// their column arrives.
	peekPending map[mcstructure.Pos]int

	job                  *builderJob
	jobLibrary           mcstructure.Library
	jobPath              string
	skipCells            map[mcstructure.Pos]bool
	events               []string
	layerEval            uint64
	lastIdleDecision     uint64
	idlePosition         mgl32.Vec3
	navigator            *builderNavigator
	storage              builderStorage
	furnaceVisit         uint64
	craftRecipes         map[string][]builderRecipe
	craftRejected        map[uint32]bool
	excavation           builderExcavation
	repairing            bool
	cleaning             bool
	cleanupOnly          bool
	finishCleanupStarted bool
	eater                *AutoEat
	terrainReport        builderTerrainReport
	returning            bool
	defendAfter          uint64
	tuneOwned            map[mcstructure.Pos]bool
}

func init() { Register(func() Module { return NewAutoBuilder() }) }

// NewAutoBuilder returns a disabled, transient AutoBuilder module.
func NewAutoBuilder() *AutoBuilder {
	b := NewBase("autobuilder", "AutoBuilder", CatWorld,
		"Survival-only .mcstructure auto-builder with 3D hologram, smart orientation, and inventory staging.")
	return &AutoBuilder{
		Base:         b,
		file:         b.textSetting("file", "Structure File", ""),
		mode:         b.Enum("mode", "Mode", "build", "build", "preview"),
		reach:        b.Float("reach", "Reach", builderDefaultReach, 2.0, builderMaxReach, 0.1),
		delay:        b.Int("delay", "Delay (ticks)", 2, 1, 20),
		layerMode:    b.Enum("layer_mode", "Layer Mode", "auto", "auto", "single", "all"),
		autoPull:     b.Bool("auto_pull", "Auto-Pull From Inv", true),
		smartOrient:  b.Bool("smart_orient", "Smart Orientation", true),
		strictStates: b.Bool("strict_states", "Strict Block States", true),
		hologram:     b.Bool("hologram", "3D Hologram", true),
		maxHologram:  b.Int("max_hologram", "Max Hologram Blocks", 80, 10, 250),
		hud:          b.Bool("hud", "Progress HUD", true),
		filterBlock:  b.textSetting("filter", "Block Filter", ""),
		showLabels:   b.Bool("labels", "Block Labels", false),
		autoSelect:   b.Bool("auto_select", "Auto-Select Slot", false),
		airPlace:     b.Bool("air_place", "Air Place (no support needed)", true),
		blocksPerTick: b.Int("blocks_per_tick", "Blocks per Batch", builderDefaultBatch, 1, builderMaxBatch),
		lineOfSight:   b.Bool("line_of_sight", "Require Line of Sight", false),
		realmSafe:    b.Bool("realm_safe", "Realm-Safe Timing", false),
		minHealth:    b.Int("min_health", "Minimum Health", 8, 1, 20),
		minHunger:    b.Int("min_hunger", "Minimum Hunger", 8, 1, 20),
		avoidMobs:    b.Bool("avoid_mobs", "Avoid Hostile Mobs", true),
		allowNight:   b.Bool("allow_night", "Build at Night", false),
		mirror:       "none",
		restoreSlot:  -1,
		borrowedSlot: -1,
		inFlight:     map[mcstructure.Pos]builderInFlight{},
		backoff:      map[mcstructure.Pos]uint64{},
		attempts:     map[mcstructure.Pos]int{},
		nextReqID:    builderReqIDStart,
		maxAttempts:  b.Int("max_attempts", "Maximum Placement Attempts", 4, 1, 20),
		activeShapes: map[uint64]builderShapeSig{},
	}
}

// Transient prevents AutoBuilder from auto-starting on join.
func (m *AutoBuilder) Transient() {}

// Commands returns chat commands owned by AutoBuilder.
func (m *AutoBuilder) Commands() []string { return []string{".build", ".builder"} }

func (m *AutoBuilder) setConfigDir(dir string) { m.configDir = dir }
func (m *AutoBuilder) setManager(mgr *Manager) { m.mgr = mgr }

// SetRealmTarget marks the active session as targeting a Bedrock Realm and enables Realm-safe placement timing.
func (m *AutoBuilder) SetRealmTarget(realm bool) {
	m.isRealmTarget = realm
	if realm && m.realmSafe != nil {
		m.realmSafe.Value = true
	}
}

func (m *AutoBuilder) inFlightTimeoutTicks() uint64 {
	if m.realmSafe != nil && m.realmSafe.Value {
		return builderRealmInFlightTimeoutTicks
	}
	return builderInFlightTimeoutTicks
}

func builderSurvival(w *World) bool {
	gm := w.Self.GameMode
	if gm == packet.GameTypeDefault {
		gm = w.Self.WorldMode
	}
	return gm == packet.GameTypeSurvival
}

func (m *AutoBuilder) resetTransient(w *World) {
	m.stopNavigation()
	m.cooldown = 0
	m.swapSettle = 0
	m.lastIdleDecision = 0
	m.invCooldown = 0
	m.restoreSlot = -1
	m.borrowedSlot = -1
	m.gamemodeWarned = false
	clear(m.inFlight)
	clear(m.lateDrops)
	clear(m.backoff)
	clear(m.tuneOwned)
	m.uses = builderUses{}
	m.rttTicks, m.rttMeasured = 0, false
	m.claims, m.drift, m.driftAt = [64]builderClaim{}, mgl32.Vec3{}, 0
	if w != nil && m.pendingInv != nil && w.Inv.cancelQueued(m.pendingInv.id) {
		m.pendingInv = nil
	}
	m.dirty = true
	m.hasEval = false
	m.lastEvalSlot = -1
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoBuilder, false)
	}
}

func (m *AutoBuilder) releaseBorrowedSlot(ctx Ctx, w *World) {
	restore, borrowed := m.restoreSlot, m.borrowedSlot
	m.restoreSlot = -1
	m.borrowedSlot = -1
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoBuilder, false)
	}
	if ctx != nil && w != nil && restore >= 0 && !w.Self.Dead && w.Self.HeldSlot == borrowed && !w.Self.SlotBorrowed() {
		equipHotbarSlot(ctx, w, restore)
	}
}

func (m *AutoBuilder) borrowBuilderSlot(ctx Ctx, w *World, slot int) {
	orig := w.Self.HeldSlot
	if slot == orig {
		return
	}
	if m.restoreSlot >= 0 {
		orig = m.restoreSlot
	}
	equipHotbarSlot(ctx, w, slot)
	m.restoreSlot, m.borrowedSlot = orig, slot
	w.Self.setSlotBorrow(slotBorrowAutoBuilder, true)
}

func (m *AutoBuilder) OnEnable(_ Ctx, w *World) error {
	if m.job != nil {
		if m.job.State != "preview" && m.job.State != "running" {
			return fmt.Errorf("use the AutoBuild Start or In-game preview control")
		}
		return nil
	}
	wantFile := strings.TrimSpace(m.file.Value)
	if wantFile != "" && (m.structure == nil || m.loadedFile != wantFile) {
		if err := m.loadStructureFile(wantFile, w, !m.hasOrigin); err != nil {
			return err
		}
	}
	if m.structure == nil {
		return fmt.Errorf("load a structure first: .build load <file>")
	}
	if m.mode.Value == "build" && w != nil && !builderSurvival(w) {
		return fmt.Errorf("survival mode only (current gamemode %d); use .build preview to inspect", w.Self.GameMode)
	}
	if !m.hasOrigin {
		m.anchorAtPlayer(w)
		m.rebuildBlueprint()
	} else if m.blueprint == nil {
		m.rebuildBlueprint()
	}
	m.resetTransient(w)
	m.completedAnnounced = false
	return nil
}

func (m *AutoBuilder) OnDisable(ctx Ctx, w *World) error {
	m.stopBuilderRuntime(ctx, w)
	var persistErr error
	if m.job != nil {
		if m.job.State == "running" && (m.mgr == nil || !m.mgr.stopped) {
			m.job.State = "paused"
			m.addJobEvent("Construction paused")
		}
		persistErr = m.checkpoint()
	}
	if err := m.clearPeek(ctx); err != nil {
		return err
	}
	if err := m.clearHologram(ctx); err != nil {
		return err
	}
	if err := m.clearHUD(ctx); err != nil {
		return err
	}
	return persistErr
}

func (m *AutoBuilder) stopBuilderRuntime(ctx Ctx, w *World) {
	if m.eater != nil && ctx != nil && w != nil {
		_ = m.eater.OnDisable(ctx, w)
	}
	m.stopExcavation(ctx, w)
	m.releaseBorrowedSlot(ctx, w)
	m.closeBuilderStorage(ctx, w)
	m.cleaning, m.cleanupOnly, m.repairing = false, false, false
	m.returning = false
	m.resetTransient(w)
}

func (m *AutoBuilder) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.observeServerPacket(w, pk)
	m.observeStorage(w, pk)
	if m.eater != nil {
		m.eater.OnServerPacket(ctx, w, pk)
	}
	switch p := pk.(type) {
	case *packet.Respawn:
		m.stopExcavation(ctx, w)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		_ = m.clearHologram(ctx)
		_ = m.clearHUD(ctx)
		m.pauseBuilderOnLoss(ctx, w, "Construction interrupted by respawn")
	case *packet.ChangeDimension:
		m.stopExcavation(ctx, w)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		clear(m.activeShapes)
		_ = m.clearHUD(ctx)
		m.pauseBuilderOnLoss(ctx, w, "Construction interrupted by a dimension change")
	case *packet.LevelChunk:
		if m.peeking && p.Dimension == m.originDim {
			m.markPeekStale(p.Position.X(), p.Position.Z())
		}
	case *packet.SubChunk:
		if m.peeking && p.Dimension == m.originDim {
			for _, e := range p.SubChunkEntries {
				m.markPeekStale(p.Position.X()+int32(e.Offset[0]), p.Position.Z()+int32(e.Offset[2]))
			}
		}
	case *packet.CorrectPlayerMovePrediction:
		if p.PredictionType == packet.PredictionTypePlayer {
			m.noteDrift(w.Self.Tick, p.Tick, p.Position)
		}
		if m.navigator != nil && len(m.navigator.route) > 0 {
			m.navigator.failures++
		}
	case *packet.SetPlayerGameType, *packet.SetDefaultGameType:
		if m.mode.Value == "build" && !builderSurvival(w) {
			m.stopExcavation(ctx, w)
			m.releaseBorrowedSlot(ctx, w)
			m.resetTransient(w)
			if !m.gamemodeWarned && ctx != nil {
				m.gamemodeWarned = true
				_ = ctx.Say("§eAutoBuilder:§r paused (survival mode only; switch back to Survival or use .build preview)")
			}
			m.dirty = true
		} else if builderSurvival(w) {
			m.gamemodeWarned = false
			m.dirty = true
		}
	case *packet.UpdateBlock:
		if p.Layer == 0 && w.Self.Dimension == m.originDim {
			m.confirmBlockUpdate(w, mcstructure.Pos{X: p.Position[0], Y: p.Position[1], Z: p.Position[2]}, p.NewBlockRuntimeID)
		}
	case *packet.UpdateSubChunkBlocks:
		if w.Self.Dimension == m.originDim {
			for _, ch := range p.Blocks {
				m.confirmBlockUpdate(w, mcstructure.Pos{X: ch.BlockPos[0], Y: ch.BlockPos[1], Z: ch.BlockPos[2]}, ch.BlockRuntimeID)
			}
		}
	case *packet.InventoryContent, *packet.InventorySlot, *packet.InventoryTransaction:
		m.uses.observe(w)
	case *packet.ItemStackResponse:
		return m.handlePendingServer(ctx, w, p)
	}
	return pk, false
}

func (m *AutoBuilder) confirmBlockUpdate(w *World, pos mcstructure.Pos, rid uint32) {
	m.dirty = true
	if inf, ok := m.inFlight[pos]; ok {
		name := m.blockName(rid)
		state := classifyBuilderBlock(inf.block, rid, name, true)
		if state == cellEmpty && !inf.scaffold && !inf.adjusting {
			// BDS answers a refused placement at once by re-sending the cell as it was (live
			// 2026-12-08, cmd/placebench). A success also re-sends its neighbours as air, which can
			// be cells later in the same batch, so dropRefused decides only once the reply is in.
			if inf.refusedAt == 0 {
				// Over a slow link a cell sent after its neighbour gets the neighbour's air refresh
				// before its own answer could be back, so the window opens one round trip after sending.
				inf.refusedAt = max(w.Self.Tick, inf.sentTick+m.roundTrip()) + builderRefusalWindowTicks
				m.inFlight[pos] = inf
			}
			return
		}
		if state == cellDone && !inf.scaffold && w.Self.Tick >= inf.sentTick {
			m.noteRoundTrip(w.Self.Tick - inf.sentTick)
		}
		m.settlePlacement(pos, inf, state, rid)
		return
	}
	m.landedLate(w, pos, rid)
}

func (m *AutoBuilder) settlePlacement(pos mcstructure.Pos, inf builderInFlight, state builderCellState, rid uint32) {
	switch {
	case state == cellDone:
		delete(m.inFlight, pos)
		delete(m.backoff, pos)
		delete(m.attempts, pos)
		if inf.scaffold {
			m.confirmScaffold(pos, rid)
		} else if !inf.adjusting || m.tuneOwned[pos] {
			m.placedCount++
		}
		delete(m.tuneOwned, pos)
	case state == cellWrong && m.job != nil && m.tunableBlock(inf.block, rid):
		delete(m.inFlight, pos)
		if !inf.adjusting {
			if m.tuneOwned == nil {
				m.tuneOwned = make(map[mcstructure.Pos]bool)
			}
			m.tuneOwned[pos] = true
		}
	case state == cellNeedsSecondSlab && !inf.doubleSecond:
		delete(m.inFlight, pos)
		delete(m.attempts, pos)
	}
}

func (m *AutoBuilder) reconcilePlacements(w *World) {
	for pos, inf := range m.inFlight {
		if loaded, rid, name := m.blockInfoAt(w, pos); loaded {
			m.settlePlacement(pos, inf, classifyBuilderBlock(inf.block, rid, name, true), rid)
		}
	}
}

func (m *AutoBuilder) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if eq, ok := pk.(*packet.MobEquipment); ok {
		if eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory &&
			m.restoreSlot >= 0 && int(eq.HotBarSlot) != m.borrowedSlot {
			m.restoreSlot = -1
			m.borrowedSlot = -1
			m.swapSettle = 0
			w.Self.setSlotBorrow(slotBorrowAutoBuilder, false)
		}
		return pk, false
	}

	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.claims[p.Tick%uint64(len(m.claims))] = builderClaim{tick: p.Tick, pos: p.Position}

	if m.restoreSlot >= 0 && !m.excavation.active && !m.realmSafe.Value {
		m.releaseBorrowedSlot(ctx, w)
	}

	if w.Self.Dead || m.blueprint == nil || w.Self.Dimension != m.originDim {
		return p, false
	}
	manualGuide := (m.job == nil && m.mode.Value == "preview") ||
		(m.job != nil && (m.job.State == "preview" || (m.job.State == "running" && m.job.Config.Mode == "manual")))
	if manualGuide && m.autoSelect.Value && normalizeBuilderFilter(m.filterBlock.Value) != "held" &&
		!w.Self.SlotBorrowed() && w.Container == nil && m.pendingInv == nil && p.InputData.Present() &&
		(p.InputData.Len() <= packet.InputFlagPerformItemInteraction || !p.InputData.Load(packet.InputFlagPerformItemInteraction)) &&
		(p.InputData.Len() <= packet.InputFlagPerformBlockActions || !p.InputData.Load(packet.InputFlagPerformBlockActions)) {
		if b, cs, ok := m.lookAtBlueprintCell(w); ok && (cs == cellEmpty || cs == cellNeedsSecondSlab) {
			if slot := findHotbarItemForBlock(w, b); slot >= 0 && w.Self.HeldSlot != slot {
				equipHotbarSlot(ctx, w, slot)
				m.dirty = true
			}
		}
	}
	if m.mode.Value != "build" || !builderSurvival(w) {
		m.releaseBorrowedSlot(ctx, w)
		return p, false
	}
	if m.job != nil && (m.job.State != "running" && m.job.State != "cleanup" || m.job.Config.Mode == "manual" && !m.cleanupOnly) {
		m.releaseBorrowedSlot(ctx, w)
		return p, false
	}
	if m.eater != nil && m.eater.state == autoeatEating {
		if reason := m.builderDanger(w, p.Position); reason == "" || reason == "Hunger is below the minimum" {
			return m.eater.OnClientPacket(ctx, w, p)
		}
		_ = m.eater.OnDisable(ctx, w)
	}
	if reason := m.builderDanger(w, p.Position); reason != "" {
		if reason != "Waiting for stable footing" || m.navigator == nil || len(m.navigator.route) == 0 {
			m.closeBuilderStorage(ctx, w)
			m.stopExcavation(ctx, w)
			m.releaseBorrowedSlot(ctx, w)
			if m.job != nil && m.job.Config.AutoRecover && (reason == "Creeper nearby" || reason == "Hostile mob nearby") && m.retreatFromThreat(w, p) {
				return p, false
			}
			m.stopNavigation()
			if reason == "Hostile mob nearby" && m.defendAgainstHostile(ctx, w, p) {
				return p, false
			}
			m.activity = reason
			if m.job != nil && !m.job.Config.AutoRecover && reason != "Waiting for stable footing" {
				_ = m.controlJob(ctx, w, BuilderCommand{Action: "pause"})
				m.addJobEvent(reason)
			}
			return p, false
		}
	} else if m.navigator != nil && m.navigator.retreat {
		m.stopNavigation()
	}
	if m.driveMovement(w, p) {
		return p, false
	}
	if m.excavation.active {
		if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformBlockActions ||
			p.InputData.Load(packet.InputFlagPerformBlockActions) || w.Self.BreakingByOther(breakOwnerAutoBuilder) {
			m.stopExcavation(ctx, w)
			m.releaseBorrowedSlot(ctx, w)
			return p, false
		}
		m.advanceExcavation(ctx, w, p)
		return p, false
	}
	if m.swapSettle > 0 {
		m.swapSettle--
		return p, false
	}
	if m.cooldown > 0 {
		m.cooldown--
		return p, false
	}
	m.reconcilePlacements(w)
	m.dropRefused(p.Tick)
	m.settleUses(p.Tick)
	// While placements await the server, only more placements from the same stack may follow
	// (their HeldItem counts are predicted, see builderUses), up to the pipeline limit.
	waiting := len(m.inFlight) > 0 || m.uses.busy(p.Tick, m.inFlightTimeoutTicks())
	if m.invCooldown > 0 || m.pendingInv != nil || waiting && m.pipelineRoom() == 0 {
		return p, false
	}
	if w.Self.SlotBorrowedByOther(slotBorrowAutoBuilder) || w.Self.Breaking() || w.Self.MinerActive() || w.Self.AutoTunnelActive() {
		return p, false
	}
	if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformItemInteraction {
		return p, false
	}
	if _, already := p.ItemInteractionData.Value(); already || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return p, false
	}
	if m.storage.owned || m.storage.opening {
		m.supplyFromStorage(ctx, w, p)
		return p, false
	}
	if w.Container != nil {
		m.activity = "Waiting for the open inventory window to close"
		return p, false
	}
	if !waiting && m.cleanScaffolding(ctx, w, p) {
		return p, false
	}
	if m.returning {
		if !waiting {
			m.startSurplusReturn(w, p)
		}
		return p, false
	}
	if len(m.blueprint.Blocks) >= 1000 && p.Tick < m.lastIdleDecision && p.Position.Sub(m.idlePosition).LenSqr() < 0.25 {
		return p, false
	}

	m.syncAutoLayer(w)
	if !waiting && m.repairing && m.repairNearby(ctx, w, p) {
		return p, false
	}
	cand, found := m.pickNextCandidate(w, p.Position, p.Tick)
	// While placements are in flight only the stack in hand may be used, unless the pending uses
	// empty it: then move on to the next stack now rather than wait for the server's echo.
	rollover := m.uses.held(w, w.Self.HeldSlot).Stack.Count == 0
	if waiting && (!found || cand.hotbarSlot < 0 || cand.hotbarSlot != w.Self.HeldSlot && !rollover) {
		return p, false // anything else waits until the server has answered
	}
	if !found {
		m.releaseBorrowedSlot(ctx, w)
		m.lastIdleDecision, m.idlePosition = p.Tick+5, p.Position
		m.activity = "Waiting for reachable work or materials"
		if m.job != nil && m.job.Smelting != nil && m.tryFurnace(w, p) {
			return p, false
		}
		if m.supplyFromStorage(ctx, w, p) || m.planMovement(w, p.Position, nil, false) {
			return p, false
		}
		if m.tryTuneState(w, p) || m.repairNearby(ctx, w, p) || m.prepareTerrain(ctx, w, p) || m.tryCraft(ctx, w, p) ||
			m.tryFurnace(w, p) || m.gatherNearby(ctx, w, p) || m.tryScaffold(ctx, w, p) {
			return p, false
		}
		return p, false
	}

	if cand.hotbarSlot < 0 {
		m.releaseBorrowedSlot(ctx, w)
		if cand.mainSlot >= 9 && m.autoPull.Value {
			if m.stageToHotbar(ctx, w, cand.mainSlot) {
				m.invCooldown = builderInvCooldownTicks
			}
		}
		return p, false
	}

	slot := cand.hotbarSlot
	if w.Self.HeldSlot != slot {
		m.borrowBuilderSlot(ctx, w, slot)
		if m.realmSafe.Value {
			m.swapSettle = 1
			m.activity = "Selecting hotbar slot"
			return p, false
		}
	}

	if m.placeBatch(ctx, w, p, cand) {
		return p, false
	}
	if cand.plan.NeedSneak && p.InputData.Len() > packet.InputFlagSneaking {
		p.InputData.Set(packet.InputFlagSneaking)
	}
	if m.smartOrient.Value && cand.plan.HasAim {
		p.Yaw = cand.plan.AimYaw
		p.HeadYaw = cand.plan.AimYaw
		p.Pitch = cand.plan.AimPitch
	}

	supPos := protocol.BlockPos{cand.plan.Support.X, cand.plan.Support.Y, cand.plan.Support.Z}
	clicked := mgl32.Vec3{cand.plan.Clicked[0], cand.plan.Clicked[1], cand.plan.Clicked[2]}
	held := m.uses.held(w, slot)
	if held.Stack.Count == 0 {
		return p, false // the predicted stack is used up; the server's echo will say what is left
	}
	if injectClickBlockFace(w, p, supPos, cand.plan.Face, clicked, slot, held) {
		if m.realmSafe.Value && ctx != nil {
			_ = ctx.SendToServer(&packet.Animate{
				ActionType:      packet.AnimateActionSwingArm,
				EntityRuntimeID: w.Self.RuntimeID,
			})
		}
		m.activity = "Waiting for server confirmation"
		m.inFlight[cand.block.Pos] = builderInFlight{
			sentTick:     p.Tick,
			block:        cand.block,
			slot:         slot,
			doubleSecond: cand.plan.Support == cand.block.Pos && cand.block.DoublePlace,
		}
		m.attempts[cand.block.Pos]++
		m.uses.note(w, slot, 1, p.Tick)
		m.cooldown = max(0, m.delay.Value-1)
		m.dirty = true
	}
	return p, false
}

func (m *AutoBuilder) OnTick(ctx Ctx, w *World) error {
	m.tick++
	if m.invCooldown > 0 {
		m.invCooldown--
	}

	wantFile := strings.TrimSpace(m.file.Value)
	if m.job == nil && wantFile != m.loadedFile {
		if wantFile == "" {
			m.unloadBlueprint()
		} else if err := m.loadStructureFile(wantFile, w, !m.hasOrigin); err != nil {
			_ = ctx.Say("§cAutoBuilder:§r " + err.Error())
			m.loadedFile = wantFile
		}
	}

	if w == nil || w.Self.Dead {
		m.stopNavigation()
		_ = m.clearHUD(ctx)
		if w != nil {
			m.pauseBuilderOnLoss(ctx, w, "Construction interrupted by death")
		}
		return nil
	}
	m.redrawStalePeek(ctx, w)
	if m.pendingInv != nil && m.pendingInv.deadline > 0 && m.tick >= m.pendingInv.deadline {
		if m.job != nil && m.job.State == "running" {
			_ = m.controlJob(ctx, w, BuilderCommand{Action: "pause"})
			m.addJobEvent("The server did not answer an inventory change. Wait for the response or reconnect.")
		}
		return nil
	}
	if m.job != nil && m.job.State == "running" {
		m.job.Ticks++
		m.tickBuilderFood(ctx, w)
		m.tickOwnedStorage(ctx, w)
		if m.tick%20 == 0 && m.job.Placed != m.placedCount {
			if err := m.checkpoint(); err != nil {
				return err
			}
		}
	}

	// Expire unconfirmed in-flight placements so we retry with backoff instead of hanging.
	if w.Self.Dimension == m.originDim {
		m.reconcilePlacements(w)
	}
	timeout := m.inFlightTimeoutTicks()
	for pos, inf := range m.inFlight {
		if w.Self.Tick >= inf.sentTick+timeout {
			delete(m.inFlight, pos)
			m.backoff[pos] = w.Self.Tick + builderBackoffTicks
			m.dirty = true
			if m.job != nil && m.attempts[pos] >= m.maxAttempts.Value {
				m.addJobEvent(fmt.Sprintf("Placement retries exhausted at %d %d %d", pos.X, pos.Y, pos.Z))
			}
		}
	}

	if m.blueprint != nil && w.Self.Dimension == m.originDim &&
		(m.tick == 1 || m.tick%10 == 0 || m.lastStatsPlaced != m.placedCount) {
		m.lastStatsPlaced = m.placedCount
		stats := m.computeStats(w, w.Self.Pos)
		if stats.total > 0 && stats.remaining == 0 && !m.completedAnnounced && (m.job == nil || m.job.Smelting == nil) &&
			(m.mode.Value == "build" || m.job != nil && m.job.State == "running") {
			if m.job != nil {
				if m.tick%20 == 0 || m.terrainReport.extras == 0 {
					m.terrainReport = m.checkTerrain(w)
				}
				if m.job.Config.Terrain && (m.terrainReport.extras > 0 || m.terrainReport.unloaded > 0) {
					m.activity = "Preparing or checking requested empty cells"
					return nil
				}
			}
			if m.job != nil && len(m.job.Scaffolds) > 0 && !m.finishCleanupStarted && !m.cleaning {
				m.finishCleanupStarted, m.cleaning = true, true
				return nil
			}
			if m.cleaning || m.excavation.active {
				return nil
			}
			if len(m.depositCandidates(w, true)) > 0 {
				m.returning = true
				return nil
			}
			m.completedAnnounced = true
			m.activity = "Verified"
			if m.job != nil && m.job.State == "running" {
				m.job.State = "complete"
				now := time.Now().UTC()
				m.job.CompletedAt = &now
				if err := m.checkpoint(); err != nil {
					return err
				}
			}
			m.releaseBorrowedSlot(ctx, w)
			_ = m.clearHologram(ctx)
			_ = ctx.Say(fmt.Sprintf("§aAutoBuilder:§r completed %s (%d/%d blocks placed)",
				m.displayName(), stats.done, stats.total))
			_ = ctx.SendToClient(&packet.PlaySound{
				SoundName:                "note.pling",
				Position:                 w.Self.Pos,
				Volume:                   1.0,
				Pitch:                    1.2,
				LoopCount:                -1,
				BypassListenerRangeCheck: true,
			})
			if m.job != nil {
				m.setEnabled(false)
				return m.OnDisable(ctx, w)
			}
		}
	}

	if m.hologram.Value {
		if err := m.syncHologram(ctx, w); err != nil {
			return err
		}
	} else if len(m.activeShapes) > 0 {
		if err := m.clearHologram(ctx); err != nil {
			return err
		}
	}

	if m.hud.Value {
		if !m.hudActive || m.tick%2 == 0 || w.Self.Health <= 8 {
			if err := m.syncHUD(ctx, w); err != nil {
				return err
			}
		}
	} else if m.hudActive {
		if err := m.clearHUD(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (m *AutoBuilder) pauseBuilderOnLoss(ctx Ctx, w *World, reason string) {
	if m.job != nil && m.job.State == "running" && !m.job.Config.AutoRecover {
		_ = m.controlJob(ctx, w, BuilderCommand{Action: "pause"})
		m.addJobEvent(reason)
	}
}

func (m *AutoBuilder) syncAutoLayer(w *World) {
	if m.blueprint == nil || m.layerMode.Value != "auto" {
		return
	}
	if m.job != nil {
		if m.layerEval != 0 && m.tick < m.layerEval+5 {
			return
		}
		m.layerEval = m.tick
	}
	firstFiltered := int32(-1)
	firstIncomplete := int32(-1)
	for y := int32(0); y < int32(len(m.blueprint.Layers)); y++ {
		for _, idx := range m.blueprint.Layers[y] {
			block := m.blueprint.Blocks[idx]
			if !m.scoped(block) || m.skipCells[block.Pos] || m.attempts[block.Pos] >= m.maxAttempts.Value {
				continue
			}
			st, _, _ := m.classifyWorldCell(w, block)
			if st != cellEmpty && st != cellNeedsSecondSlab {
				continue
			}
			if firstIncomplete < 0 {
				firstIncomplete = y
			}
			if !m.matchesFilter(w, block) {
				continue
			}
			if firstFiltered < 0 {
				firstFiltered = y
			}
			if findHotbarItemForBlock(w, block) >= 0 || findMainInvItemForBlock(w, block) >= 0 {
				m.activeLayer = y
				return
			}
		}
	}
	if firstFiltered >= 0 {
		m.activeLayer = firstFiltered
	} else if firstIncomplete >= 0 {
		m.activeLayer = firstIncomplete
	}
}

func (m *AutoBuilder) activeLayerRange() (minY, maxY int32) {
	if m.blueprint == nil || len(m.blueprint.Layers) == 0 {
		return 0, -1
	}
	last := int32(len(m.blueprint.Layers) - 1)
	switch m.layerMode.Value {
	case "single":
		y := min(max(0, m.activeLayer), last)
		return y, y
	case "all":
		return 0, last
	default: // "auto"
		y := min(max(0, m.activeLayer), last)
		hi := min(last, y+builderAutoLayerFallback)
		return y, hi
	}
}

func (m *AutoBuilder) pickNextCandidate(w *World, eye mgl32.Vec3, tick uint64) (builderCandidate, bool) {
	if m.blueprint == nil {
		return builderCandidate{}, false
	}
	reach := math.Min(m.reach.Value, builderMaxReach)
	serverEye, drifted := m.serverEye(eye, tick)
	minY, maxY := m.activeLayerRange()
	feet := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})

	supportFn := func(p mcstructure.Pos) (bool, string) {
		return m.supportAt(w, p)
	}

	var best builderCandidate
	found := false
	algorithm := "bottom_up"
	if m.job != nil {
		algorithm = m.job.Config.Algorithm
	}
	point := builderFloor(eye)
	radius := int32(math.Ceil(reach))
	loX, hiX := max(point.X-radius, m.blueprint.BoundsMin.X), min(point.X+radius, m.blueprint.BoundsMax.X)
	loZ, hiZ := max(point.Z-radius, m.blueprint.BoundsMin.Z), min(point.Z+radius, m.blueprint.BoundsMax.Z)
	if m.job != nil && m.layerMode.Value != "single" && algorithm != "bottom_up" {
		minY, maxY = 0, int32(len(m.blueprint.Layers)-1)
	}
	minY, maxY = max(minY, point.Y-radius-m.origin.Y), min(maxY, point.Y+radius-m.origin.Y)

	for y := minY; y <= maxY; y++ {
		for x := loX; x <= hiX; x++ {
			for z := loZ; z <= hiZ; z++ {
				i, ok := m.blueprint.ByPos[mcstructure.Pos{X: x, Y: m.origin.Y + y, Z: z}]
				if !ok {
					continue
				}
				b := m.blueprint.Blocks[i]
				if !m.scoped(b) || m.skipCells[b.Pos] || !m.matchesFilter(w, b) {
					continue
				}
				if _, busy := m.inFlight[b.Pos]; busy {
					continue
				}
				if m.attempts[b.Pos] >= m.maxAttempts.Value {
					continue
				}
				if until, blocked := m.backoff[b.Pos]; blocked && tick < until {
					continue
				}
				dist := blockCenterDist(eye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z})
				if dist > reach {
					continue
				}
				if drifted && blockCenterDist(serverEye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z}) > builderServerReach {
					continue
				}

				cellState, _, _ := m.classifyWorldCell(w, b)
				if cellState != cellEmpty && cellState != cellNeedsSecondSlab {
					continue
				}
				if !m.placementSpace(w, feet, b) {
					continue
				}

				doubleStep := cellState == cellNeedsSecondSlab
				clickable := func(plan mcstructure.PlacementPlan) bool { return m.reachable(w, eye, plan, reach) }
				plan, ok := mcstructure.PlanPlacementWhere(b, supportFn, doubleStep, clickable)
				if !ok && !doubleStep && m.airPlace.Value {
					plan, ok = mcstructure.PlanAirPlacement(b, clickable)
				}
				if !ok {
					continue
				}
				if blockCenterDist(eye, protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}) > reach+0.5 {
					continue
				}

				hbSlot := m.stockedHotbarSlot(w, b)
				mainSlot := -1
				if hbSlot < 0 {
					if !m.autoPull.Value {
						continue
					}
					mainSlot = findMainInvItemForBlock(w, b)
					if mainSlot < 0 {
						continue
					}
				}

				cand := builderCandidate{
					block:      b,
					plan:       plan,
					hotbarSlot: hbSlot,
					mainSlot:   mainSlot,
					dist:       dist,
				}
				if !found || m.outranks(cand, best, w.Self.HeldSlot, algorithm) {
					best = cand
					found = true
				}
			}
		}
		// In "auto" layer mode, if the primary active layer already has a buildable block in reach,
		// finish it before spilling onto activeLayer+1.
		if found && m.layerMode.Value == "auto" && algorithm == "bottom_up" {
			break
		}
	}
	return best, found
}

func (m *AutoBuilder) outranks(a, b builderCandidate, held int, algorithm string) bool {
	switch algorithm {
	case "nearest":
		if a.dist != b.dist {
			return a.dist < b.dist
		}
	case "materials":
		if (a.hotbarSlot == held) != (b.hotbarSlot == held) {
			return a.hotbarSlot == held
		}
	case "sections":
		as, bs := a.block.Local, b.block.Local
		if as.X/16 != bs.X/16 {
			return as.X/16 < bs.X/16
		}
		if as.Z/16 != bs.Z/16 {
			return as.Z/16 < bs.Z/16
		}
	case "adaptive":
		if (a.block.Layer == m.activeLayer) != (b.block.Layer == m.activeLayer) {
			return a.block.Layer == m.activeLayer
		}
		aCost, bCost := a.dist, b.dist
		if a.hotbarSlot != held {
			aCost += 0.55
		}
		if b.hotbarSlot != held {
			bCost += 0.55
		}
		if aCost != bCost {
			return aCost < bCost
		}
	}
	return betterBuilderCandidate(a, b)
}

func betterBuilderCandidate(a, b builderCandidate) bool {
	if a.block.Layer != b.block.Layer {
		return a.block.Layer < b.block.Layer
	}
	aHot := a.hotbarSlot >= 0
	bHot := b.hotbarSlot >= 0
	if aHot != bHot {
		return aHot
	}
	if a.plan.Priority != b.plan.Priority {
		return a.plan.Priority < b.plan.Priority
	}
	return a.dist < b.dist
}

func playerIntersectsBlock(feet mgl32.Vec3, pos mcstructure.Pos) bool {
	const eps = 0.001
	pMinX, pMaxX := float64(feet.X())-0.3+eps, float64(feet.X())+0.3-eps
	pMinY, pMaxY := float64(feet.Y())+eps, float64(feet.Y())+1.8-eps
	pMinZ, pMaxZ := float64(feet.Z())-0.3+eps, float64(feet.Z())+0.3-eps

	bMinX, bMaxX := float64(pos.X), float64(pos.X+1)
	bMinY, bMaxY := float64(pos.Y), float64(pos.Y+1)
	bMinZ, bMaxZ := float64(pos.Z), float64(pos.Z+1)

	return pMinX < bMaxX && pMaxX > bMinX &&
		pMinY < bMaxY && pMaxY > bMinY &&
		pMinZ < bMaxZ && pMaxZ > bMinZ
}

func (m *AutoBuilder) blockInfoAt(w *World, pos mcstructure.Pos) (ok bool, hash uint32, name string) {
	if w == nil || w.Self.Dimension != m.originDim {
		return false, 0, ""
	}
	if w.BlockIDAt != nil {
		rid, got := w.BlockIDAt(pos.X, pos.Y, pos.Z)
		if !got {
			return false, 0, ""
		}
		return true, rid, m.blockName(rid)
	}
	if w.BlockAt != nil || w.BlockStateAt != nil {
		n, states, got := w.BlockState(pos.X, pos.Y, pos.Z)
		if got {
			return true, mcstructure.HashBlockState(n, states), n
		}
	}
	return false, 0, ""
}

func (m *AutoBuilder) blockName(rid uint32) string {
	if n, known := xray.BlockName(rid); known {
		return n
	}
	if m.blueprint != nil {
		if n, known := m.blueprint.PaletteHashToName[rid]; known {
			return n
		}
	}
	n, _, _ := mcstructure.VanillaState(rid)
	return n
}

func (m *AutoBuilder) supportAt(w *World, pos mcstructure.Pos) (bool, string) {
	ok, rid, name := m.blockInfoAt(w, pos)
	if !ok {
		return false, ""
	}
	if rid != 0 && replaceableBlockHashes[rid] {
		return false, name
	}
	if name != "" {
		if mcstructure.IsReplaceableBlock(name) || mcstructure.IsNonSolidBlock(name) {
			return false, name
		}
		return true, name
	}
	return false, ""
}

func (m *AutoBuilder) classifyWorldCell(w *World, b mcstructure.PlacedBlock) (builderCellState, uint32, string) {
	ok, rid, name := m.blockInfoAt(w, b.Pos)
	if !ok {
		return cellUnloaded, 0, ""
	}
	return classifyBuilderBlock(b, rid, name, m.strictStates.Value), rid, name
}

func classifyBuilderBlock(b mcstructure.PlacedBlock, rid uint32, name string, strict bool) builderCellState {
	if rid == b.ExactHash {
		return cellDone
	}
	if name != "" && name == b.Name && len(b.States) == 0 {
		return cellDone
	}
	if mcstructure.SameIgnoringNeighborShape(rid, b.Name, b.States) {
		return cellDone // stair corners and pane/fence/wall connections follow the neighbours
	}
	if !strict && name != "" && mcstructure.CanonicalBlockName(name) == mcstructure.CanonicalBlockName(b.Name) {
		return cellDone
	}
	if b.DoublePlace {
		_, states, _ := mcstructure.VanillaState(rid)
		item, _, double, skip := mcstructure.ResolveSurvivalItem(name, states)
		if name != "" && !skip && !double && item == b.ItemName {
			return cellNeedsSecondSlab
		}
	}

	if replaceableBlockHashes[rid] || (name != "" && mcstructure.IsReplaceableBlock(name)) {
		return cellEmpty
	}
	return cellWrong
}

func (m *AutoBuilder) computeStats(w *World, eye mgl32.Vec3) builderStats {
	if m.blueprint == nil {
		return builderStats{}
	}
	reach := math.Min(m.reach.Value, builderMaxReach)
	var st builderStats
	evaluate := func(b mcstructure.PlacedBlock, linked bool) {
		if !m.scoped(b) {
			return
		}
		st.total++
		if m.skipCells[b.Pos] {
			return
		}
		cs, _, _ := m.classifyWorldCell(w, b)
		switch cs {
		case cellDone:
			st.done++
		case cellWrong:
			st.wrong++
			st.remaining++
		case cellUnloaded:
			st.unloaded++
			st.remaining++
		case cellEmpty, cellNeedsSecondSlab:
			st.remaining++
			if !linked && blockCenterDist(eye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z}) <= reach &&
				findHotbarItemForBlock(w, b) >= 0 {
				st.readyInReach++
			}
		}
	}
	for _, b := range m.blueprint.Blocks {
		evaluate(b, false)
	}
	for _, b := range m.blueprint.Linked {
		evaluate(b, true)
	}
	return st
}

func matchesBlueprintItem(invItemName string, b mcstructure.PlacedBlock) bool {
	if invItemName == "" {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(invItemName))
	if norm == b.ItemName {
		return true
	}
	for _, alt := range b.AltItems {
		if norm == alt {
			return true
		}
	}
	return mcstructure.CanonicalBlockName(norm) == mcstructure.CanonicalBlockName(b.ItemName)
}

func findHotbarItemForBlock(w *World, b mcstructure.PlacedBlock) int {
	if w == nil {
		return -1
	}
	limit := min(9, len(w.Inventory))
	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			continue
		}
		if builderStackMatches(w, it, b) {
			return i
		}
	}
	return -1
}

func findMainInvItemForBlock(w *World, b mcstructure.PlacedBlock) int {
	if w == nil || len(w.Inventory) <= 9 {
		return -1
	}
	limit := min(36, len(w.Inventory))
	for i := 9; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			continue
		}
		if builderStackMatches(w, it, b) {
			return i
		}
	}
	return -1
}

func isProtectedHotbarItem(name string) bool {
	base := strings.TrimPrefix(strings.ToLower(name), "minecraft:")
	if base == "" {
		return false
	}
	if itemMaxDurability(base) > 0 {
		return true
	}
	switch base {
	case "totem_of_undying", "water_bucket", "lava_bucket", "milk_bucket", "powder_snow_bucket",
		"ender_pearl", "firework_rocket", "potion", "splash_potion", "lingering_potion",
		"cooked_beef", "cooked_porkchop", "cooked_chicken", "cooked_mutton", "cooked_salmon",
		"cooked_cod", "bread", "golden_apple", "enchanted_golden_apple", "golden_carrot",
		"baked_potato", "apple", "melon_slice", "sweet_berries", "glow_berries", "carrot",
		"pumpkin_pie", "cookie", "dried_kelp", "chorus_fruit", "mushroom_stew", "rabbit_stew",
		"beetroot_soup", "suspicious_stew", "honey_bottle":
		return true
	}
	return false
}

func (m *AutoBuilder) pickHotbarStageDest(w *World) (int, bool) {
	if w == nil {
		return -1, false
	}
	limit := min(9, len(w.Inventory))
	// Prefer empty slot first.
	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return i, true
		}
	}
	// Otherwise pick a non-protected hotbar slot.
	for i := limit - 1; i >= 0; i-- {
		if !isProtectedHotbarItem(w.ItemName(w.Inventory[i])) {
			return i, true
		}
	}
	return -1, false
}

func (m *AutoBuilder) stageToHotbar(ctx Ctx, w *World, src int) bool {
	if w == nil || m.pendingInv != nil || w.Container != nil || src < 9 || src >= min(36, len(w.Inventory)) {
		return false
	}
	dst, ok := m.pickHotbarStageDest(w)
	if !ok {
		return false
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	if from.Stack.NetworkID == 0 || from.Stack.Count == 0 {
		return false
	}

	var act protocol.StackRequestAction
	var nextFrom protocol.ItemInstance
	if to.Stack.NetworkID == 0 || to.Stack.Count == 0 {
		place := &protocol.PlaceStackRequestAction{}
		place.Count = byte(from.Stack.Count)
		place.Source, place.Destination = minerSlotInfo(src, from), minerSlotInfo(dst, to)
		act = place
	} else {
		act = &protocol.SwapStackRequestAction{
			Source:      minerSlotInfo(src, from),
			Destination: minerSlotInfo(dst, to),
		}
		nextFrom = to
	}

	move := &builderInventoryMove{id: m.takeRequestID(), deadline: m.tick + 120,
		inventory: map[byte]protocol.ItemInstance{byte(src): nextFrom, byte(dst): from}}
	move.finished = func(ok bool) {
		if ok {
			m.updateLoanStack(from, w.Inventory[dst])
			m.updateLoanStack(to, w.Inventory[src])
		}
	}
	m.pendingInv = move
	fail := func() {
		if m.pendingInv == move {
			m.pendingInv = nil
		}
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{
		RequestID: move.id,
		Actions:   []protocol.StackRequestAction{act},
	}, fail); err != nil {
		fail()
		return false
	}
	return true
}

func (m *AutoBuilder) anchorAtPlayer(w *World) {
	if w == nil {
		return
	}
	feet := w.Self.Feet()
	m.origin = mcstructure.Pos{
		X: int32(math.Floor(float64(feet.X()))),
		Y: int32(math.Floor(float64(feet.Y()))),
		Z: int32(math.Floor(float64(feet.Z()))),
	}
	m.originDim = w.Self.Dimension
	m.hasOrigin = true
}

func (m *AutoBuilder) rebuildBlueprint() {
	if m.structure == nil {
		m.blueprint = nil
		return
	}
	m.blueprint = m.structure.Transform(m.displayName(), m.origin, m.rotation, m.mirror)
	m.activeLayer = 0
	m.completedAnnounced = false
	clear(m.inFlight)
	clear(m.lateDrops)
	clear(m.backoff)
	clear(m.attempts)
	m.dirty = true
	m.hasEval = false
}

func (m *AutoBuilder) unloadBlueprint() {
	m.structure = nil
	m.blueprint = nil
	m.loadedFile = ""
	m.hasOrigin = false
	m.activeLayer = 0
	m.placedCount = 0
	m.completedAnnounced = false
	clear(m.inFlight)
	clear(m.lateDrops)
	clear(m.backoff)
	clear(m.attempts)
	m.dirty = true
	m.hasEval = false
}

func (m *AutoBuilder) displayName() string {
	if m.loadedFile != "" {
		return filepath.Base(m.loadedFile)
	}
	if m.file.Value != "" {
		return filepath.Base(m.file.Value)
	}
	return "structure"
}

func (m *AutoBuilder) structureDirs() []string {
	var dirs []string
	if m.configDir != "" {
		dirs = append(dirs, filepath.Join(m.configDir, "structures"))
	}
	dirs = append(dirs, "structures")
	return dirs
}

func (m *AutoBuilder) resolveStructurePath(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", fmt.Errorf("specify a .mcstructure file")
	}
	candidates := []string{clean}
	if !strings.HasSuffix(strings.ToLower(clean), ".mcstructure") {
		candidates = append(candidates, clean+".mcstructure")
	}
	var search []string
	for _, c := range candidates {
		search = append(search, c)
		if !filepath.IsAbs(c) {
			for _, dir := range m.structureDirs() {
				search = append(search, filepath.Join(dir, c))
			}
		}
	}
	for _, p := range search {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("structure %q not found (put .mcstructure files in %s)", name, m.structureDirs()[0])
}

func (m *AutoBuilder) loadStructureFile(name string, w *World, anchor bool) error {
	path, err := m.resolveStructurePath(name)
	if err != nil {
		return err
	}
	st, err := mcstructure.LoadFile(path)
	if err != nil {
		return err
	}
	m.structure = st
	m.loadedFile = name
	m.file.Value = name
	if anchor || !m.hasOrigin {
		m.anchorAtPlayer(w)
	}
	m.rebuildBlueprint()
	return nil
}

func (m *AutoBuilder) listStructureFiles() ([]string, string) {
	seen := map[string]bool{}
	var files []string
	dirs := m.structureDirs()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if strings.HasSuffix(strings.ToLower(e.Name()), ".mcstructure") && !seen[e.Name()] {
				seen[e.Name()] = true
				files = append(files, e.Name())
			}
		}
	}
	sort.Strings(files)
	primary := "structures"
	if len(dirs) > 0 {
		primary = dirs[0]
	}
	return files, primary
}

func (m *AutoBuilder) computeMaterialSummaries(w *World) []mcstructure.MaterialSummary {
	if m.blueprint == nil {
		return nil
	}
	need := map[string]int{}
	targets := map[string]mcstructure.PlacedBlock{}
	for _, b := range m.blueprint.Blocks {
		if !m.scoped(b) || m.skipCells[b.Pos] {
			continue
		}
		cs, _, _ := m.classifyWorldCell(w, b)
		if cs == cellDone {
			continue
		}
		if b.ItemName == "" {
			continue
		}
		need[b.ItemName]++
		if b.DoublePlace && cs != cellNeedsSecondSlab {
			need[b.ItemName]++
		}
		targets[b.ItemName] = b
	}
	invCounts := map[string]int{}
	names := make([]string, 0, len(need))
	for name := range need {
		names = append(names, name)
	}
	sort.Strings(names)
	if w != nil {
		for _, it := range w.Inventory {
			if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
				continue
			}
			name := w.ItemName(it)
			if target, ok := targets[name]; ok && builderStackMatches(w, it, target) {
				invCounts[name] += int(it.Stack.Count)
				continue
			}
			for _, candidate := range names {
				if builderStackMatches(w, it, targets[candidate]) {
					invCounts[candidate] += int(it.Stack.Count)
					break
				}
			}
		}
	}
	out := make([]mcstructure.MaterialSummary, 0, len(need))
	for itemName, n := range need {
		have := invCounts[itemName]
		miss := max(0, n-have)
		out = append(out, mcstructure.MaterialSummary{
			ItemName:  itemName,
			Needed:    n,
			Have:      have,
			Missing:   miss,
			StackSize: mcstructure.StackSizeOr64(itemName),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Missing != out[j].Missing {
			return out[i].Missing > out[j].Missing
		}
		if out[i].Needed != out[j].Needed {
			return out[i].Needed > out[j].Needed
		}
		return out[i].ItemName < out[j].ItemName
	})
	return out
}

func (m *AutoBuilder) chestHintFor(w *World, itemName string) string {
	if m.mgr == nil || w == nil {
		return ""
	}
	mod, ok := m.mgr.byID["chestindex"]
	if !ok {
		return ""
	}
	ci, ok := mod.(*ChestIndex)
	if !ok {
		return ""
	}
	short := strings.TrimPrefix(itemName, "minecraft:")
	dim := w.Self.Dimension
	matches := ci.Search(short, &dim)
	if len(matches) == 0 {
		return ""
	}
	best := matches[0]
	bestDist := math.MaxFloat64
	for _, cm := range matches {
		dx := float64(cm.X) + 0.5 - float64(w.Self.Pos.X())
		dy := float64(cm.Y) + 0.5 - float64(w.Self.Pos.Y())
		dz := float64(cm.Z) + 0.5 - float64(w.Self.Pos.Z())
		d := dx*dx + dy*dy + dz*dz
		if d < bestDist {
			bestDist = d
			best = cm
		}
	}
	return fmt.Sprintf(" [chest @(%d,%d,%d) x%d]", best.X, best.Y, best.Z, best.Count)
}

func (m *AutoBuilder) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return ctx.Say(m.statusLine(w))
	}
	sub := strings.ToLower(args[0])
	if m.job != nil {
		switch sub {
		case "start", "resume", "stop", "pause", "preview", "restart", "verify", "repair", "recalculate", "emergency":
			if err := m.controlJob(ctx, w, BuilderCommand{Action: sub}); err != nil {
				return ctx.Say("AutoBuild: " + err.Error())
			}
			return ctx.Say(m.statusLine(w))
		case "load", "here", "origin", "move", "rotate", "mirror", "layer", "clear":
			return ctx.Say("Apply placement changes on the AutoBuild tab.")
		}
	}
	switch sub {
	case "help":
		return ctx.Say("Usage: .build <list|load <file> [here]|here|origin <x> <y> <z>|move <dx> <dy> <dz>|rotate [deg|cw|ccw]|mirror [none|x|z]|layer [auto|single|all|+|-|n]|mode [manual|semi|automatic|full]|filter [held|all|<block>]|labels [on|off]|autoselect [on|off]|airplace [on|off]|realmsafe [on|off]|night [on|off]|replace [on|off]|terrain [on|off]|look|mats|missing|preview|start|stop|clear|status>")

	case "look":
		if m.blueprint == nil || w == nil {
			return ctx.Say("AutoBuilder: load a structure first (.build load <file>)")
		}
		focus, cs, ok := m.lookAtBlueprintCell(w)
		if !ok {
			return ctx.Say("AutoBuilder: look directly at a highlighted blueprint block within 8 blocks.")
		}
		hint := formatBuilderBlockHint(focus)
		invNote := "missing" + m.chestHintFor(w, focus.ItemName)
		if hb := findHotbarItemForBlock(w, focus); hb >= 0 {
			invNote = fmt.Sprintf("hotbar slot %d", hb+1)
		} else if main := findMainInvItemForBlock(w, focus); main >= 0 {
			invNote = fmt.Sprintf("inventory slot %d", main+1)
		}
		stateNote := "place"
		if cs == cellWrong {
			_, _, found := m.blockInfoAt(w, focus.Pos)
			stateNote = fmt.Sprintf("replace %s", strings.TrimPrefix(found, "minecraft:"))
		} else if cs == cellNeedsSecondSlab {
			stateNote = "2nd slab"
		}
		return ctx.Say(fmt.Sprintf("AutoBuilder @(%d,%d,%d): %s [%s | %s]", focus.Pos.X, focus.Pos.Y, focus.Pos.Z, hint, stateNote, invNote))

	case "mode":
		if len(args) < 2 {
			cur := m.mode.Value
			if m.job != nil {
				cur = m.job.Config.Mode
			}
			return ctx.Say("AutoBuilder mode = " + cur)
		}
		arg := strings.ToLower(args[1])
		if m.job != nil {
			if err := m.controlJob(ctx, w, BuilderCommand{Action: "set_mode", Mode: arg}); err != nil {
				return ctx.Say("AutoBuild: " + err.Error())
			}
			return ctx.Say("AutoBuilder mode = " + m.job.Config.Mode)
		}
		switch arg {
		case "manual", "preview":
			_ = m.mode.Set("preview")
		case "semi", "build":
			_ = m.mode.Set("build")
		default:
			return ctx.Say("Usage: .build mode <manual|semi> (or use AutoBuild tab for automatic/full)")
		}
		m.dirty = true
		return ctx.Say("AutoBuilder mode = " + m.mode.Value)

	case "night":
		if len(args) >= 2 {
			_ = m.allowNight.Set(args[1])
		} else {
			m.allowNight.Value = !m.allowNight.Value
		}
		if m.job != nil {
			m.job.Config.AllowNight = m.allowNight.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuilder build at night " + onOff(m.allowNight.Value))

	case "replace":
		if m.job == nil {
			return ctx.Say("AutoBuilder: configure a job in the AutoBuild tab to enable block replacement.")
		}
		if len(args) >= 2 {
			m.job.Config.Replace = strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true")
		} else {
			m.job.Config.Replace = !m.job.Config.Replace
		}
		m.repairing = m.job.Config.Replace && m.job.Config.Mode != "manual"
		_ = m.checkpoint()
		return ctx.Say("AutoBuilder replace conflicts " + onOff(m.job.Config.Replace))

	case "terrain":
		if m.job == nil {
			return ctx.Say("AutoBuilder: configure a job in the AutoBuild tab to enable terrain clearing.")
		}
		if len(args) >= 2 {
			m.job.Config.Terrain = strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true")
		} else {
			m.job.Config.Terrain = !m.job.Config.Terrain
		}
		_ = m.checkpoint()
		return ctx.Say("AutoBuilder terrain clearing " + onOff(m.job.Config.Terrain))

	case "filter":
		if len(args) < 2 {
			cur := normalizeBuilderFilter(m.filterBlock.Value)
			if cur == "" {
				cur = "all"
			}
			return ctx.Say("AutoBuilder block filter = " + cur + " (.build filter <held|all|<block>>)")
		}
		norm := normalizeBuilderFilter(strings.Join(args[1:], " "))
		m.filterBlock.Value = norm
		m.dirty = true
		m.hasEval = false
		m.layerEval = 0
		if m.job != nil {
			m.job.Config.FilterBlock = norm
			_ = m.checkpoint()
		}
		if norm == "" {
			norm = "all"
		}
		return ctx.Say("AutoBuilder block filter = " + norm)

	case "labels":
		if len(args) >= 2 {
			_ = m.showLabels.Set(args[1])
		} else {
			m.showLabels.Value = !m.showLabels.Value
		}
		m.dirty = true
		m.hasEval = false
		if m.job != nil {
			m.job.Config.Labels = m.showLabels.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuilder block labels " + onOff(m.showLabels.Value))

	case "autoselect":
		if len(args) >= 2 {
			_ = m.autoSelect.Set(args[1])
		} else {
			m.autoSelect.Value = !m.autoSelect.Value
		}
		if m.job != nil {
			m.job.Config.AutoSelect = m.autoSelect.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuilder manual auto-select " + onOff(m.autoSelect.Value))

	case "airplace":
		if len(args) >= 2 {
			_ = m.airPlace.Set(args[1])
		} else {
			m.airPlace.Value = !m.airPlace.Value
		}
		if m.job != nil {
			m.job.Config.AirPlace = m.airPlace.Value
			_ = m.checkpoint()
		}
		m.dirty, m.hasEval = true, false
		return ctx.Say("AutoBuilder air place " + onOff(m.airPlace.Value))

	case "realmsafe":
		if len(args) >= 2 {
			_ = m.realmSafe.Set(args[1])
		} else {
			m.realmSafe.Value = !m.realmSafe.Value
		}
		if m.job != nil {
			m.job.Config.RealmSafe = m.realmSafe.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuilder Realm-safe timing " + onOff(m.realmSafe.Value))

	case "list":
		files, dir := m.listStructureFiles()
		if len(files) == 0 {
			return ctx.Say(fmt.Sprintf("AutoBuilder: no .mcstructure files in %s", dir))
		}
		return ctx.Say(fmt.Sprintf("AutoBuilder structures (%s): %s", dir, strings.Join(files, ", ")))

	case "load":
		if len(args) < 2 {
			return ctx.Say("Usage: .build load <file> [here]")
		}
		anchorHere := false
		nameParts := args[1:]
		if len(nameParts) > 1 && strings.EqualFold(nameParts[len(nameParts)-1], "here") {
			anchorHere = true
			nameParts = nameParts[:len(nameParts)-1]
		}
		fileArg := strings.Join(nameParts, " ")
		if err := m.loadStructureFile(fileArg, w, anchorHere || !m.hasOrigin); err != nil {
			return ctx.Say("§cAutoBuilder:§r " + err.Error())
		}
		var top []string
		for i, mat := range m.computeMaterialSummaries(w) {
			if i >= 5 {
				break
			}
			top = append(top, fmt.Sprintf("%s %s", strings.TrimPrefix(mat.ItemName, "minecraft:"), mcstructure.FormatStackCount(mat.Needed)))
		}
		skipMsg := ""
		if m.structure.Skipped > 0 {
			skipMsg = fmt.Sprintf(", skipped %d non-survival", m.structure.Skipped)
		}
		return ctx.Say(fmt.Sprintf("AutoBuilder loaded %s (%dx%dx%d, %d blocks%s) at (%d,%d,%d). Top mats: %s",
			m.displayName(), m.blueprint.Size[0], m.blueprint.Size[1], m.blueprint.Size[2],
			len(m.blueprint.Blocks), skipMsg, m.origin.X, m.origin.Y, m.origin.Z, strings.Join(top, ", ")))

	case "here":
		if m.structure == nil {
			return ctx.Say("AutoBuilder: load a structure first (.build load <file>)")
		}
		m.anchorAtPlayer(w)
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuilder origin set to (%d,%d,%d)", m.origin.X, m.origin.Y, m.origin.Z))

	case "origin":
		if len(args) < 4 {
			return ctx.Say("Usage: .build origin <x> <y> <z>")
		}
		x, err1 := strconv.Atoi(args[1])
		y, err2 := strconv.Atoi(args[2])
		z, err3 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil || err3 != nil {
			return ctx.Say("Usage: .build origin <x> <y> <z>")
		}
		m.origin = mcstructure.Pos{X: int32(x), Y: int32(y), Z: int32(z)}
		if w != nil {
			m.originDim = w.Self.Dimension
		}
		m.hasOrigin = true
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuilder origin set to (%d,%d,%d)", m.origin.X, m.origin.Y, m.origin.Z))

	case "move":
		if len(args) < 4 {
			return ctx.Say("Usage: .build move <dx> <dy> <dz>")
		}
		dx, err1 := strconv.Atoi(args[1])
		dy, err2 := strconv.Atoi(args[2])
		dz, err3 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil || err3 != nil {
			return ctx.Say("Usage: .build move <dx> <dy> <dz>")
		}
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
		}
		m.origin.X += int32(dx)
		m.origin.Y += int32(dy)
		m.origin.Z += int32(dz)
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuilder moved origin to (%d,%d,%d)", m.origin.X, m.origin.Y, m.origin.Z))

	case "rotate":
		if len(args) < 2 || strings.EqualFold(args[1], "cw") {
			m.rotation = mcstructure.NormalizeRotation(m.rotation + 90)
		} else if strings.EqualFold(args[1], "ccw") {
			m.rotation = mcstructure.NormalizeRotation(m.rotation - 90)
		} else {
			deg, err := strconv.Atoi(args[1])
			if err != nil {
				return ctx.Say("Usage: .build rotate [0|90|180|270|cw|ccw]")
			}
			m.rotation = mcstructure.NormalizeRotation(deg)
		}
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuilder rotation = %d°", m.rotation))

	case "mirror":
		if len(args) < 2 {
			switch m.mirror {
			case "none":
				m.mirror = "x"
			case "x":
				m.mirror = "z"
			default:
				m.mirror = "none"
			}
		} else {
			m.mirror = mcstructure.NormalizeMirror(args[1])
		}
		m.rebuildBlueprint()
		return ctx.Say("AutoBuilder mirror = " + m.mirror)

	case "layer":
		if len(args) < 2 {
			return ctx.Say(fmt.Sprintf("AutoBuilder layer mode=%s layer=%d", m.layerMode.Value, m.activeLayer))
		}
		arg := strings.ToLower(args[1])
		switch arg {
		case "auto", "single", "all":
			_ = m.layerMode.Set(arg)
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuilder layer mode = %s (layer %d)", m.layerMode.Value, m.activeLayer))
		case "+", "up":
			m.activeLayer++
			if m.blueprint != nil && int(m.activeLayer) >= len(m.blueprint.Layers) {
				m.activeLayer = max(0, int32(len(m.blueprint.Layers)-1))
			}
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuilder layer = %d (single mode)", m.activeLayer))
		case "-", "down":
			m.activeLayer = max(0, m.activeLayer-1)
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuilder layer = %d (single mode)", m.activeLayer))
		default:
			n, err := strconv.Atoi(arg)
			if err != nil || n < 0 {
				return ctx.Say("Usage: .build layer [auto|single|all|+|-|<n>]")
			}
			m.activeLayer = int32(n)
			if m.blueprint != nil && int(m.activeLayer) >= len(m.blueprint.Layers) {
				m.activeLayer = max(0, int32(len(m.blueprint.Layers)-1))
			}
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuilder layer = %d (single mode)", m.activeLayer))
		}

	case "mats", "materials", "missing":
		if m.blueprint == nil {
			return ctx.Say("AutoBuilder: load a structure first (.build load <file>)")
		}
		mats := m.computeMaterialSummaries(w)
		if len(mats) == 0 {
			return ctx.Say("AutoBuilder: all blueprint blocks are already placed!")
		}
		onlyMissing := sub == "missing"
		var lines []string
		for _, mat := range mats {
			if onlyMissing && mat.Missing == 0 {
				continue
			}
			short := strings.TrimPrefix(mat.ItemName, "minecraft:")
			if mat.Missing > 0 {
				hint := m.chestHintFor(w, mat.ItemName)
				lines = append(lines, fmt.Sprintf("%s need %s (have %d, missing %s)%s",
					short, mcstructure.FormatStackCount(mat.Needed), mat.Have, mcstructure.FormatStackCount(mat.Missing), hint))
			} else {
				lines = append(lines, fmt.Sprintf("%s need %s (OK)", short, mcstructure.FormatStackCount(mat.Needed)))
			}
			if len(lines) >= 8 {
				break
			}
		}
		if len(lines) == 0 {
			return ctx.Say("AutoBuilder: you have all required materials in inventory!")
		}
		return ctx.Say("AutoBuilder materials:\n" + strings.Join(lines, "\n"))

	case "preview":
		if m.structure == nil {
			return ctx.Say("AutoBuilder: load a structure first (.build load <file>)")
		}
		_ = m.mode.Set("preview")
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
			m.rebuildBlueprint()
		}
		m.setEnabled(true)
		m.dirty = true
		return ctx.Say(fmt.Sprintf("AutoBuilder preview §aON§r (%s at %d,%d,%d)", m.displayName(), m.origin.X, m.origin.Y, m.origin.Z))

	case "start":
		if m.structure == nil {
			return ctx.Say("AutoBuilder: load a structure first (.build load <file>)")
		}
		if w != nil && !builderSurvival(w) {
			return ctx.Say(fmt.Sprintf("§cAutoBuilder:§r survival mode only (current gamemode %d); use .build preview to inspect", w.Self.GameMode))
		}
		_ = m.mode.Set("build")
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
			m.rebuildBlueprint()
		}
		m.resetTransient(w)
		m.completedAnnounced = false
		m.setEnabled(true)
		return ctx.Say(fmt.Sprintf("AutoBuilder §aON§r — building %s (%d blocks) at (%d,%d,%d) rot=%d° mirror=%s",
			m.displayName(), len(m.blueprint.Blocks), m.origin.X, m.origin.Y, m.origin.Z, m.rotation, m.mirror))

	case "stop", "pause":
		m.setEnabled(false)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		_ = m.clearHologram(ctx)
		_ = m.clearHUD(ctx)
		return ctx.Say("AutoBuilder §cOFF§r (blueprint kept loaded).")

	case "clear":
		m.setEnabled(false)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		m.unloadBlueprint()
		_ = m.clearHologram(ctx)
		_ = m.clearHUD(ctx)
		return ctx.Say("AutoBuilder cleared.")

	default:
		return ctx.Say("Usage: .build <list|load|here|origin|move|rotate|mirror|layer|filter|labels|autoselect|airplace|realmsafe|mats|missing|preview|start|stop|clear|status>")
	}
}

func (m *AutoBuilder) statusLine(w *World) string {
	if m.blueprint == nil {
		return fmt.Sprintf("AutoBuilder [%s] no structure loaded (.build load <file>)", onOff(m.Enabled()))
	}
	var eye mgl32.Vec3
	if w != nil {
		eye = w.Self.Pos
	}
	st := m.computeStats(w, eye)
	gmNote := "survival"
	if w != nil && !builderSurvival(w) {
		gmNote = fmt.Sprintf("non-survival(%d)", w.Self.GameMode)
	}
	return fmt.Sprintf("AutoBuilder [%s] %s mode=%s gm=%s origin=(%d,%d,%d) rot=%d° mirror=%s layer=%s:%d progress=%d/%d wrong=%d",
		onOff(m.Enabled()), m.displayName(), m.mode.Value, gmNote,
		m.origin.X, m.origin.Y, m.origin.Z, m.rotation, m.mirror,
		m.layerMode.Value, m.activeLayer, st.done, st.total, st.wrong)
}
