package hack

import (
	"fmt"
	"image/color"
	"log/slog"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"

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
	builderInvCooldownTicks   = 4
	builderAutoLayerFallback  = 1

	// Up to the point clicked. The server's own limit depends on the direction: see clickAllowed.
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
	cellNeedsMore // a slab of a double one, two candles of four
	cellWrong
)

type builderPlaceMeta struct {
	block     mcstructure.PlacedBlock
	left      int // items the cell still took when this one was sent
	scaffold  bool
	adjusting bool
	was       uint32 // adjusting: the block when it was clicked
	before    uint32 // what stood there when the placement was sent, for undo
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
	rttTicks      uint64 // smoothed input ticks from sending a placement to seeing it land
	rttMeasured   bool
	claims        [64]builderClaim // positions the client claimed, by input tick
	drift         mgl32.Vec3       // where the server last had the player, relative to the claim
	driftAt       uint64

	mgr       *Manager
	configDir string

	clearing   clearingCells // for the see-through preview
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
	places       placementTracker[mcstructure.Pos, builderPlaceMeta]
	lateDrops    map[mcstructure.Pos]inFlightPlacement[builderPlaceMeta] // cells dropped as refused (refusedAt = drop tick), in case they land late
	attempts     map[mcstructure.Pos]int

	placedCount        int
	completedAnnounced bool
	gamemodeWarned     bool

	pendingInv    *builderInventoryMove
	box           boxWork // the shulker box put down from the inventory
	lent          *lentBox
	supportWanted uint64 // until when support blocks are fetched: some were needed and none carried
	invCooldown   int
	maxAttempts   *IntSetting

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
	drain                builderDrain
	insideCap, insideOff int32 // first layer that must wait (0: none), see syncInsideCap; and the cap that led nowhere
	insideEval           uint64
	ground               int32  // lowest feet height of the player during this job
	leave                bool   // the inside is done: go out before the walls grow
	left                 bool   // and stay out as long as there is work out there
	idleAt, idleFrom     uint64 // input ticks: last found nothing to place, and since when without a break
	idlePosition         mgl32.Vec3
	navigator            *builderNavigator
	poolState            builderPools
	climb                builderClimb
	cleanWalks           int
	looseSeen            map[mcstructure.Pos]bool // hanging support blocks walked to already
	pose                 builderPose              // sent with the input at poseTick
	poseTick             uint64
	sneakFrom            uint64 // tick of the sneak we started, 0 when none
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
	journal              buildJournal
	digLook              uint64 // when walkToDig may look again
}

func init() { Register(func() Module { return NewAutoBuilder() }) }

// NewAutoBuilder returns a disabled, transient AutoBuilder module.
func NewAutoBuilder() *AutoBuilder {
	b := NewBase("autobuilder", "AutoBuild", CatWorld,
		"Survival-only .mcstructure auto-builder with 3D hologram, smart orientation, and inventory staging.")
	m := &AutoBuilder{
		Base:          b,
		navigator:     newBuilderNavigator(),
		file:          b.textSetting("file", "Structure File", ""),
		mode:          b.Enum("mode", "Mode", "build", "build", "preview"),
		reach:         b.Float("reach", "Reach", builderDefaultReach, 2.0, builderMaxReach, 0.1),
		delay:         b.Int("delay", "Delay (ticks)", 2, 1, 20),
		layerMode:     b.Enum("layer_mode", "Layer Mode", "auto", "auto", "single", "all"),
		autoPull:      b.Bool("auto_pull", "Auto-Pull From Inv", true),
		smartOrient:   b.Bool("smart_orient", "Smart Orientation", true),
		strictStates:  b.Bool("strict_states", "Strict Block States", true),
		hologram:      b.Bool("hologram", "3D Hologram", true),
		maxHologram:   b.Int("max_hologram", "Max Hologram Blocks", 80, 10, 250),
		hud:           b.Bool("hud", "Progress HUD", true),
		filterBlock:   b.textSetting("filter", "Block Filter", ""),
		showLabels:    b.Bool("labels", "Block Labels", false),
		autoSelect:    b.Bool("auto_select", "Auto-Select Slot", false),
		airPlace:      b.Bool("air_place", "Air Place (no support needed)", true),
		blocksPerTick: b.Int("blocks_per_tick", "Blocks per Batch", builderDefaultBatch, 1, builderMaxBatch),
		lineOfSight:   b.Bool("line_of_sight", "Require Line of Sight", false),
		realmSafe:     b.Bool("realm_safe", "Realm-Safe Timing", false),
		minHealth:     b.Int("min_health", "Minimum Health", 8, 1, 20),
		minHunger:     b.Int("min_hunger", "Minimum Hunger", 8, 1, 20),
		avoidMobs:     b.Bool("avoid_mobs", "Avoid Hostile Mobs", true),
		allowNight:    b.Bool("allow_night", "Build at Night", false),
		mirror:        "none",
		restoreSlot:   -1,
		borrowedSlot:  -1,
		attempts:      map[mcstructure.Pos]int{},
		maxAttempts:   b.Int("max_attempts", "Maximum Placement Attempts", 4, 1, 20),
		activeShapes:  map[uint64]builderShapeSig{},
	}
	m.places.reset()
	return m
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
	m.climb = builderClimb{}
	m.box = boxWork{}
	m.drain = builderDrain{}
	m.supportWanted = 0
	m.cooldown = 0
	m.swapSettle = 0
	m.lastIdleDecision = 0
	m.insideCap, m.insideOff, m.insideEval, m.ground, m.leave, m.left = 0, 0, 0, 0, false, false
	m.invCooldown = 0
	m.restoreSlot = -1
	m.borrowedSlot = -1
	m.gamemodeWarned = false
	m.places.reset()
	clear(m.lateDrops)
	clear(m.tuneOwned)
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
		return fmt.Errorf("load a structure first (Jobs > AutoBuild)")
	}
	if m.mode.Value == "build" && w != nil && !builderSurvival(w) {
		return fmt.Errorf("survival mode only (current gamemode %d); use Preview to look at the build", w.Self.GameMode)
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
	m.clearHUD(w)
	return persistErr
}

func (m *AutoBuilder) stopBuilderRuntime(ctx Ctx, w *World) {
	if m.eater != nil && ctx != nil && w != nil {
		_ = m.eater.OnDisable(ctx, w)
	}
	m.stopExcavation(w)
	m.releaseBorrowedSlot(ctx, w)
	m.closeBuilderStorage(ctx, w)
	m.cleaning, m.cleanupOnly, m.repairing, m.finishCleanupStarted = false, false, false, false
	m.returning = false
	m.resetTransient(w)
	if w != nil {
		m.releasePuppet(ctx, w, w.Self.Yaw, w.Self.Pitch)
	}
}

func (m *AutoBuilder) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.navigator.pup.onServer(w, pk) {
		return nil, true
	}
	m.observeServerPacket(w, pk)
	m.observeStorage(w, pk)
	if m.eater != nil {
		m.eater.OnServerPacket(ctx, w, pk)
	}
	switch p := pk.(type) {
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID { // teleported: the route starts somewhere else
			m.stopNavigation()
			if m.climb.on {
				m.climbStopped()
			}
		}
	case *packet.Respawn:
		m.dropPuppet(w)
		m.stopExcavation(w)
		m.excavation.breaker.reset() // nothing to abort where the player is now
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		_ = m.clearHologram(ctx)
		m.clearHUD(w)
		m.pauseBuilderOnLoss(ctx, w, "Construction interrupted by respawn")
	case *packet.ChangeDimension:
		m.dropPuppet(w)
		m.stopExcavation(w)
		m.excavation.breaker.reset() // nothing to abort where the player is now
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		clear(m.activeShapes)
		m.clearHUD(w)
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
		if len(m.navigator.route) > 0 {
			m.navigator.failures++
		}
	case *packet.SetPlayerGameType, *packet.SetDefaultGameType:
		if m.mode.Value == "build" && !builderSurvival(w) {
			m.stopExcavation(w)
			m.releaseBorrowedSlot(ctx, w)
			m.resetTransient(w)
			if !m.gamemodeWarned && ctx != nil {
				m.gamemodeWarned = true
				_ = ctx.Say("§eAutoBuild:§r paused (survival mode only; switch back to Survival, or use Preview)")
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
		m.places.uses.observe(w)
	}
	return pk, false
}

func (m *AutoBuilder) confirmBlockUpdate(w *World, pos mcstructure.Pos, rid uint32) {
	m.dirty = true
	if inf, ok := m.places.get(pos); ok {
		name := m.blockName(rid)
		state := classifyBuilderBlock(inf.meta.block, rid, name, true)
		if state == cellEmpty && !inf.meta.scaffold && !inf.meta.adjusting {
			// BDS answers a refused placement at once by re-sending the cell as it was (live
			// 2026-12-08, cmd/placebench). A success also re-sends its neighbours as air, which can
			// be cells later in the same batch, so dropRefused decides only once the reply is in.
			m.places.markRefused(pos, w.Self.Tick, m.roundTrip(), builderRefusalWindowTicks)
			return
		}
		if state == cellDone && !inf.meta.scaffold && w.Self.Tick >= inf.sentTick {
			m.noteRoundTrip(w.Self.Tick - inf.sentTick)
		}
		m.settlePlacement(w, pos, inf, state, rid)
		return
	}
	m.landedLate(w, pos, rid)
}

func (m *AutoBuilder) settlePlacement(w *World, pos mcstructure.Pos, inf inFlightPlacement[builderPlaceMeta], state builderCellState, rid uint32) {
	if !inf.meta.scaffold && (state == cellDone || state == cellWrong || state == cellNeedsMore) {
		m.journalChange(pos, inf.meta.before, rid)
	}
	switch {
	case state == cellDone:
		m.places.clearConfirmed(pos, true)
		delete(m.attempts, pos)
		if inf.meta.scaffold {
			m.confirmScaffold(pos, rid)
		} else if !inf.meta.adjusting || m.tuneOwned[pos] {
			m.placedCount++
		}
		delete(m.tuneOwned, pos)
	case state == cellWrong && m.job != nil && m.tunableBlock(inf.meta.block, rid):
		if inf.meta.adjusting && rid == inf.meta.was {
			return // still the old block: another click now would turn it one step too far
		}
		m.places.remove(pos)
		delete(m.attempts, pos) // that try worked, whether it placed the block or turned it one step
		if !inf.meta.adjusting {
			if m.tuneOwned == nil {
				m.tuneOwned = make(map[mcstructure.Pos]bool)
			}
			m.tuneOwned[pos] = true
		}
	case state == cellWrong: // it landed, turned or shaped differently: nothing more to wait for
		name, got, _ := mcstructure.VanillaState(rid)
		slog.Debug("autobuild placed a wrong state", "pos", pos, "block", inf.meta.block.Name, "want", inf.meta.block.States, "id", rid, "found", name, "got", got, "eye", w.Self.Pos.Sub(builderCenter(pos)))
		m.places.remove(pos)
	case state == cellNeedsMore && inf.meta.block.ItemsLeft(rid) < inf.meta.left:
		m.places.remove(pos)
		delete(m.attempts, pos)
	}
}

func (m *AutoBuilder) reconcilePlacements(w *World) {
	for pos, inf := range m.places.inFlight {
		if loaded, rid, name := m.blockInfoAt(w, pos); loaded {
			m.settlePlacement(w, pos, inf, classifyBuilderBlock(inf.meta.block, rid, name, true), rid)
		}
	}
}

func (m *AutoBuilder) onClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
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
	m.excavation.breaker.flushAbort(p)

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
		if b, cs, ok := m.lookAtBlueprintCell(w); ok && (cs == cellEmpty || cs == cellNeedsMore) {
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
	reason := m.builderDanger(w, p.Position)
	inWater := reason == builderInWater && m.job != nil && m.job.Config.automatic() && m.job.Config.AutoRecover
	if inWater {
		if !m.navigator.wading {
			m.stopNavigation()
		}
	} else if reason != "" {
		if reason != "Waiting for stable footing" || len(m.navigator.route) == 0 && !m.climb.on {
			m.closeBuilderStorage(ctx, w)
			m.stopExcavation(w)
			m.releaseBorrowedSlot(ctx, w)
			if m.job != nil && m.job.Config.AutoRecover && (reason == "Creeper nearby" || reason == "Hostile mob nearby") && m.retreatFromThreat(ctx, w, p) {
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
	} else if m.navigator.retreat {
		m.stopNavigation()
	}
	if m.driveMovement(ctx, w, p) || m.climbInput(ctx, w, p) {
		return p, false
	}
	if m.excavation.active {
		if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformBlockActions ||
			p.InputData.Load(packet.InputFlagPerformBlockActions) || w.Self.BreakingByOther(breakOwnerAutoBuilder) {
			m.stopExcavation(w)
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
	m.places.settleUses(p.Tick)
	// While placements await the server, only more placements from the same stack may follow
	// (their HeldItem counts are predicted, see builderUses), up to the pipeline limit.
	waiting := m.places.len() > 0 || m.places.uses.busy(p.Tick, m.inFlightTimeoutTicks())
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
	if inWater && !m.springOpen(w) {
		done := m.finishCleanupStarted && !m.cleaning // a support laid now would stay
		if !waiting && (done || !m.stopWater(ctx, w, p, true)) && !m.wadeOut(w, p) {
			m.releaseBorrowedSlot(ctx, w)
			m.activity = builderInWater
		}
		return p, false
	}
	if m.job != nil && m.job.Box != nil && m.job.State == "running" && (waiting || m.serveBox(ctx, w, p)) {
		return p, false // nothing else until the player has the box back
	}
	if m.lent != nil && m.job != nil && m.job.State == "running" && (waiting || m.serveLentBox(ctx, w, p)) {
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
	m.syncInsideCap(w)
	if m.leave && (waiting || m.walkOut(w, p)) {
		return p, false
	}
	if !waiting && m.repairing && m.repairNearby(ctx, w, p) {
		return p, false
	}
	cand, found := m.pickNextCandidate(w, p.Position, p.Tick)
	// While placements are in flight only the stack in hand may be used, unless the pending uses
	// empty it: then move on to the next stack now rather than wait for the server's echo.
	rollover := m.places.uses.held(w, w.Self.HeldSlot).Stack.Count == 0
	if waiting && (!found || cand.hotbarSlot < 0 || cand.hotbarSlot != w.Self.HeldSlot && !rollover) {
		return p, false // anything else waits until the server has answered
	}
	if !found && inWater { // the plan's block cannot go into the source from here
		m.drain.spring = nil
		return p, false
	}
	if !found && m.climb.on {
		if !m.tryScaffold(ctx, w, p) {
			m.climbOn(ctx, w)
		}
		return p, false
	}
	if !found {
		// Keep the support block or tool in hand between the tick that selects it and the one that uses it.
		keep := false
		if m.job != nil && m.borrowedSlot >= 0 && m.borrowedSlot == w.Self.HeldSlot {
			held := w.ItemName(w.Inventory[w.Self.HeldSlot])
			keep = held == m.job.Config.Scaffold || strings.HasSuffix(held, "_hoe") || strings.HasSuffix(held, "_shovel") || strings.HasSuffix(held, "candle") || held == "minecraft:bucket" || isShulkerBox(held)
		}
		if !keep {
			m.releaseBorrowedSlot(ctx, w)
		}
		m.lastIdleDecision, m.idlePosition = p.Tick+5, p.Position
		m.activity = builderWaiting
		if p.Tick > m.idleAt+10 || p.Tick < m.idleAt {
			m.idleFrom = p.Tick
		}
		m.idleAt = p.Tick
		if m.job != nil && m.job.Smelting != nil && m.tryFurnace(w, p) {
			return p, false
		}
		if m.refill(ctx, w, p) || m.fetch(ctx, w, p, p.Tick >= m.idleFrom+builderPlanWait) || m.tryTuneState(ctx, w, p) || m.planMovement(w, p.Position, nil, walkPlace) || m.walkToTune(w, p) {
			return p, false
		}
		if m.wadeOut(w, p) || m.stopWater(ctx, w, p, false) || m.repairNearby(ctx, w, p) || m.prepareTerrain(ctx, w, p) || m.walkToDig(w, p) || m.tryCraft(ctx, w, p) ||
			m.tryFurnace(w, p) || m.gatherNearby(ctx, w, p) || m.mayWalkOn(w) || m.tryScaffold(ctx, w, p) ||
			m.walkToUnsupported(w, p) || m.startClimb(ctx, w, p) {
			return p, false
		}
		m.liftInsideCap(p)
		m.reachFurther(w, p)
		m.releaseBorrowedSlot(ctx, w)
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
	pose := builderPose{sneak: cand.plan.NeedSneak}
	if m.smartOrient.Value && cand.plan.HasAim {
		pose.aim, pose.yaw, pose.pitch = true, cand.plan.AimYaw, cand.plan.AimPitch
	}
	if pose != (builderPose{}) {
		posed := m.pose == pose && m.poseTick+1 == p.Tick
		m.pose, m.poseTick = pose, p.Tick
		if !posed {
			return p, false // the server places by how the player stood one input earlier
		}
	}

	supPos := protocol.BlockPos{cand.plan.Support.X, cand.plan.Support.Y, cand.plan.Support.Z}
	clicked := mgl32.Vec3{cand.plan.Clicked[0], cand.plan.Clicked[1], cand.plan.Clicked[2]}
	held := m.places.uses.held(w, slot)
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
		m.places.send(cand.block.Pos, p.Tick, slot, builderPlaceMeta{
			block:  cand.block,
			left:   m.itemsLeft(w, cand.block),
			before: m.blockID(w, cand.block.Pos),
		})
		m.attempts[cand.block.Pos]++
		m.places.uses.note(w, slot, 1, p.Tick)
		m.cooldown = max(0, m.delay.Value-1)
		m.dirty = true
	}
	return p, false
}

// applyPose writes this tick's pose into p. The server follows the start and stop flags of a sneak,
// not the "is sneaking" one, so both ends are sent unless the player is sneaking anyway.
func (m *AutoBuilder) applyPose(p *packet.PlayerAuthInput) {
	now := m.poseTick == p.Tick
	if p.InputData.Len() > packet.InputFlagStopSneaking && !p.InputData.Load(packet.InputFlagSneaking) {
		switch {
		case now && m.pose.sneak:
			if m.sneakFrom == 0 {
				m.sneakFrom = p.Tick
			}
			if m.sneakFrom == p.Tick {
				p.InputData.Set(packet.InputFlagStartSneaking)
			}
			p.InputData.Set(packet.InputFlagSneaking)
			p.InputData.Set(packet.InputFlagSneakDown)
		case m.sneakFrom != 0:
			p.InputData.Set(packet.InputFlagStopSneaking)
			m.sneakFrom = 0
		}
	}
	if now && m.pose.aim {
		p.Yaw, p.HeadYaw, p.Pitch = m.pose.yaw, m.pose.yaw, m.pose.pitch
	}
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
			_ = ctx.Say("§cAutoBuild:§r " + err.Error())
			m.loadedFile = wantFile
		}
	}

	if w == nil || w.Self.Dead {
		m.stopNavigation()
		m.clearHUD(w)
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
	m.places.reap(w.Self.Tick, timeout, false, nil, func(pos mcstructure.Pos, _ inFlightPlacement[builderPlaceMeta]) bool {
		m.places.skip(pos, w.Self.Tick+builderBackoffTicks)
		m.dirty = true
		if m.job != nil && m.attempts[pos] >= m.maxAttempts.Value {
			m.addJobEvent(fmt.Sprintf("Placement retries exhausted at %d %d %d", pos.X, pos.Y, pos.Z))
		}
		return true
	})

	if m.blueprint != nil && w.Self.Dimension == m.originDim &&
		(m.tick == 1 || m.tick%10 == 0 || m.lastStatsPlaced != m.placedCount) {
		m.lastStatsPlaced = m.placedCount
		stats := m.computeStats(w, w.Self.Pos)
		if (stats.total > 0 || m.clearsOnly()) && stats.remaining == 0 && !m.completedAnnounced && (m.job == nil || m.job.Smelting == nil) &&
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
			done := "§aAutoBuild:§r completed " + jobTitle(m)
			if stats.total > 0 { // a job that only clears blocks places none
				done += fmt.Sprintf(" (%d/%d blocks placed)", stats.done, stats.total)
			}
			_ = ctx.Say(done)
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
	} else {
		m.clearHUD(w)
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
			block = m.now(w, block)
			st, _, _ := m.classifyWorldCell(w, block)
			if st != cellEmpty && st != cellNeedsMore {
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

// syncInsideCap keeps Full auto from walling itself out: while a block that is out of reach from beside the
// build could go down now, nothing is built above its layer, so the player can still walk in.
func (m *AutoBuilder) syncInsideCap(w *World) {
	if m.insideEval != 0 && m.tick < m.insideEval+10 {
		return
	}
	was, feet := m.insideCap, standCell(w, w.Self.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0})).Y
	if w.Self.OnGround && (m.insideEval == 0 || feet < m.ground) {
		m.ground = feet
	}
	m.insideEval, m.insideCap = m.tick, 0
	if m.job == nil || !m.job.Config.automatic() || m.layerMode.Value == "single" {
		return
	}
	lo, hi, fetches := m.blueprint.BoundsMin, m.blueprint.BoundsMax, m.job.Config.usesStorage() || carriedBoxes(w) > 0
	for y, layer := range m.blueprint.Layers {
		if lo.Y+int32(y) > m.ground+3 {
			break // too high to walk in anyway
		}
		for _, i := range layer {
			block := m.blueprint.Blocks[i]
			edge := min(block.Pos.X-lo.X, hi.X-block.Pos.X, block.Pos.Z-lo.Z, hi.Z-block.Pos.Z)
			if float64(edge) <= m.reach.Value-2 || !m.scoped(block) || m.skipCells[block.Pos] ||
				m.attempts[block.Pos] >= m.maxAttempts.Value || !m.matchesFilter(w, block) {
				continue
			}
			if state, _, _ := m.classifyWorldCell(w, block); state != cellEmpty && state != cellNeedsMore {
				continue
			}
			if !fetches && findHotbarItemForBlock(w, block) < 0 && findMainInvItemForBlock(w, block) < 0 || m.needsSupport(w, block) {
				continue
			}
			if limit := int32(y) + 1; limit != m.insideOff {
				m.insideCap, m.left = limit, false
			}
			return
		}
	}
	m.leave = m.leave || was > 0
}

// liftInsideCap gives up on the inside once the player has stood idle for long: it cannot be reached.
func (m *AutoBuilder) liftInsideCap(p *packet.PlayerAuthInput) {
	if m.insideCap > 0 && p.Tick >= m.idleFrom+builderLookTicks && len(m.navigator.route) == 0 {
		m.insideOff, m.insideCap = m.insideCap, 0
	}
}

// reachFurther lets Full auto use the longest reach once nothing else gets it on. A Reach set below the
// default is a choice, and stays.
func (m *AutoBuilder) reachFurther(w *World, p *packet.PlayerAuthInput) {
	if m.job == nil || !m.job.Config.automatic() || m.reach.Value < builderDefaultReach || m.reach.Value >= builderMaxReach ||
		p.Tick < m.idleFrom+builderLookTicks || len(m.navigator.route) > 0 || len(m.climbTargets(w, posFromVec3(p.Position))) == 0 {
		return
	}
	m.reach.Value = builderMaxReach
	m.climb.tried, m.navigator.nowhere, m.idleFrom = nil, false, p.Tick
	m.addJobEvent(fmt.Sprintf("Using Reach %v for the last blocks.", builderMaxReach))
}
