package hack

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	boreInFlightTicks      = 20 // retry unconfirmed placement after 1s
	boreCarvedTail         = 16 // keep carved cells this many slices behind the bore tail
	boreRefusalWindowTicks = 2
	boreBrokenHoldTicks    = 6 // hold recently broken cells while awaiting UpdateBlock(air)
	boreMaxPipeline        = 6
	boreMaxLavaRetry       = 4
	boreMaxPlaceRetry      = 4
	boreSkipBackoffTicks   = 60 // 3s backoff for persistently rejected non-floor shell cells
	boreArriveDist         = 0.45
	boreFollowMinVel       = 0.04
	boreFollowHystDeg      = 10.0 // +/-10 deg around 22.5 deg sector boundaries
)

// boreConfig configures the standalone WxH Nether Auto-Tunnel & Surroundings engine.
type boreConfig struct {
	Direction    string // "facing","facing8","north","south","east","west","ne","nw","se","sw","follow"
	WalkMode     string // "auto","manual"
	Pace         string // "walk","sprint","sprint_jump"
	Slope        string // "flat","up","down"
	Length       int
	Width        int // 1..5, default 3
	Height       int // 2..4, default 3
	DigInterior  bool
	ClearLava    bool
	BuildFloor   bool
	BuildWalls   bool
	BuildCeiling bool
	BuildCorners bool
	BlockSource  string // "auto","held","netherrack","blackstone","basalt","cobblestone"
	CustomBlock  string // canonical "minecraft:..." or ""
	AirPlace     bool
	Reach        int // 3..7, default 5
	Lookahead    int // 1..6, default 4
	PlacePerTick int // 1..16, default 8
	PickReserve  int
	StopOnDebris bool
	MendPick     bool
}

func (c boreConfig) normalized() boreConfig {
	if c.Direction == "" {
		c.Direction = "facing"
	}
	c.Direction = strings.ToLower(strings.TrimSpace(c.Direction))
	if c.WalkMode == "" {
		c.WalkMode = "auto"
	}
	c.WalkMode = strings.ToLower(strings.TrimSpace(c.WalkMode))
	if c.Pace == "" {
		c.Pace = "walk"
	}
	c.Pace = strings.ToLower(strings.TrimSpace(c.Pace))
	if c.Slope == "" {
		c.Slope = "flat"
	}
	c.Slope = strings.ToLower(strings.TrimSpace(c.Slope))
	if c.Width == 0 {
		c.Width = 3
	}
	c.Width = max(1, min(5, c.Width))
	if c.Height == 0 {
		c.Height = 3
	}
	c.Height = max(2, min(4, c.Height))
	if c.BlockSource == "" {
		c.BlockSource = "auto"
	}
	c.BlockSource = strings.ToLower(strings.TrimSpace(c.BlockSource))
	c.CustomBlock = strings.ToLower(strings.TrimSpace(c.CustomBlock))
	if c.CustomBlock != "" && !strings.HasPrefix(c.CustomBlock, "minecraft:") {
		c.CustomBlock = "minecraft:" + c.CustomBlock
	}
	if c.Reach == 0 {
		c.Reach = 5
	}
	c.Reach = max(3, min(7, c.Reach))
	if c.Lookahead == 0 {
		c.Lookahead = 4
	}
	c.Lookahead = max(1, min(6, c.Lookahead))
	if c.PlacePerTick == 0 {
		c.PlacePerTick = 8
	}
	c.PlacePerTick = max(1, min(16, c.PlacePerTick))
	return c
}

// boreMoveGoal is the decoupled movement & aim goal emitted by boreEngine in auto-walk mode.
type boreMoveGoal struct {
	Active     bool
	Target     mgl32.Vec2
	Stop       bool
	Jump       bool
	Sprint     bool
	SprintJump bool
	HasLook    bool
	Look       mgl32.Vec3
}

type borePlaceMeta struct {
	wasLava bool
	isFloor bool
}

type boreCandidate struct {
	pos     protocol.BlockPos
	support protocol.BlockPos
	face    int32
	clicked mgl32.Vec3
	wasLava bool
	isFloor bool
	chained bool
}

// boreEngine drives configurable WxH Nether boring, lava place-then-dig, shell building, and
// auto/manual walk coordination independently of AutoTunnel's settings struct.
type boreEngine struct {
	origin      miner.Pos
	dir         miner.Pos
	curSlice    int
	maxAdvanced int
	groundY     int32
	hasGroundY  bool

	places         placementTracker[protocol.BlockPos, borePlaceMeta]
	lavaRetries    map[miner.Pos]int
	clearedShellAt map[miner.Pos]uint64
	recentlyBroken map[miner.Pos]uint64
	carved         map[miner.Pos]bool
	lockedBlock    string
	swapSettle     int

	goal       boreMoveGoal
	statusNote string

	tickCount        uint64
	lastProgressTick uint64

	stageBusy   bool
	stageFails  int
	restockPend map[int32]struct{}
	restockCD   int

	legs          []boreLeg
	legIdx        int
	totalAdvanced int
	targetPos     miner.Pos
	hasTarget     bool
	targetHasY    bool
}

func (e *boreEngine) reset(w *World, origin miner.Pos, dir miner.Pos, yaw float32) {
	if dir == (miner.Pos{}) {
		dir = boreResolveDir("facing", yaw)
	}
	if w != nil && origin == (miner.Pos{}) {
		origin = selfFeetPos(w)
	}
	e.origin = origin
	e.dir = dir
	e.curSlice = 0
	e.maxAdvanced = 0
	e.groundY = origin.Y
	e.hasGroundY = true
	e.places.reset()
	e.lavaRetries = make(map[miner.Pos]int)
	e.clearedShellAt = make(map[miner.Pos]uint64)
	e.recentlyBroken = make(map[miner.Pos]uint64)
	e.carved = make(map[miner.Pos]bool)
	e.lockedBlock = ""
	e.swapSettle = 0
	e.goal = boreMoveGoal{}
	e.statusNote = ""
	e.tickCount = 0
	e.lastProgressTick = 0
	e.stageBusy = false
	e.stageFails = 0
	e.restockPend = nil
	e.restockCD = 0
	e.legs = nil
	e.legIdx = 0
	e.totalAdvanced = 0
	e.targetPos = miner.Pos{}
	e.hasTarget = false
	e.targetHasY = false
}

func (e *boreEngine) setTarget(legs []boreLeg, target miner.Pos, hasY bool) {
	if len(legs) == 0 {
		return
	}
	e.legs = append([]boreLeg(nil), legs...)
	e.legIdx = 0
	e.totalAdvanced = 0
	e.targetPos = target
	e.hasTarget = true
	e.targetHasY = hasY
	e.dir = legs[0].dir
	e.statusNote = ""
}

func (e *boreEngine) activeSlope(cfg boreConfig) string {
	if e.hasTarget && e.legIdx < len(e.legs) {
		return e.legs[e.legIdx].slope
	}
	return cfg.Slope
}

func (e *boreEngine) activeLength(cfg boreConfig) int {
	if e.hasTarget && e.legIdx < len(e.legs) {
		return e.legs[e.legIdx].length
	}
	return cfg.Length
}

func (e *boreEngine) effectiveHeight(cfg boreConfig) int {
	if boreSlopeStep(e.activeSlope(cfg)) != 0 {
		return max(4, cfg.Height)
	}
	return cfg.Height
}

func (e *boreEngine) advanceCount() int {
	return e.totalAdvanced + e.maxAdvanced
}

func (e *boreEngine) moveGoal() boreMoveGoal {
	return e.goal
}

func (e *boreEngine) statusSummary() string {
	if e.hasTarget && len(e.legs) > 1 {
		return fmt.Sprintf("part %d of %d", e.legIdx+1, len(e.legs))
	}
	return ""
}

// protectSlot reports whether slot is one of up to 2 filler block stacks kept safe from auto-junk.
func (e *boreEngine) protectSlot(w *World, slot int, cfg boreConfig) bool {
	if w == nil || slot < 0 || slot >= min(36, len(w.Inventory)) {
		return false
	}
	cfg = cfg.normalized()
	protected := boreTopFillerSlots(w, &e.places.uses, cfg, e.lockedBlock, 2)
	return slices.Contains(protected, slot)
}

// onTick handles main-inventory -> hotbar filler restocking and auto-mode watchdog checks.
func (e *boreEngine) onTick(ctx Ctx, w *World, cfg boreConfig) (haltReason string, haltWarn bool) {
	cfg = cfg.normalized()
	e.tickCount++
	if e.restockCD > 0 {
		e.restockCD--
	}
	if w == nil || w.Self.Dead {
		return "", false
	}

	e.places.uses.observe(w)
	if !e.stageBusy && len(e.restockPend) == 0 && e.stageFails < minerInvMaxFails && e.restockCD == 0 {
		if boreFillerSlot(w, &e.places.uses, cfg, &e.lockedBlock) < 0 {
			if src := boreMainFillerSlot(w, cfg, e.lockedBlock); src >= 9 {
				if e.restockToHotbar(ctx, w, src) {
					e.lastProgressTick = e.tickCount
					return "", false
				}
			}
		}
		if _, status := tunnelToolFor(w, "minecraft:netherrack", cfg.PickReserve); status != "" {
			if src := boreMainPickaxeSlot(w, cfg.PickReserve); src >= 9 {
				if e.restockToHotbar(ctx, w, src) {
					e.lastProgressTick = e.tickCount
					return "", false
				}
			}
		}
	}

	if e.stageBusy || len(e.restockPend) > 0 {
		e.lastProgressTick = e.tickCount
		return "", false
	}
	if cfg.WalkMode != "manual" && e.tickCount-e.lastProgressTick >= tunnelWatchdogTicks {
		e.goal = boreMoveGoal{}
		return "halted — no progress for 4s", true
	}
	return "", false
}

func (e *boreEngine) restockToHotbar(ctx Ctx, w *World, src int) bool {
	if ctx == nil || w == nil || src < 9 || src >= len(w.Inventory) {
		return false
	}
	if toolRank(w.ItemName(w.Inventory[src]), "pickaxe") > 0 {
		e.statusNote = "pulling replacement pickaxe to hotbar"
	} else {
		e.statusNote = "pulling filler blocks to hotbar"
	}
	e.stageBusy = true
	_, _, err := w.moveToHotbarWith(ctx, src, "Tunnel", hotbarMoveOpts{
		pickDest: minerHotbarDest,
		quiet:    true,
		onSend: func(reqID int32) {
			if e.restockPend == nil {
				e.restockPend = make(map[int32]struct{})
			}
			e.restockPend[reqID] = struct{}{}
		},
		active: func(reqID int32) bool {
			_, ok := e.restockPend[reqID]
			return ok
		},
		onOK: func(reqID int32, _ protocol.ItemStackResponse) {
			delete(e.restockPend, reqID)
			e.stageBusy = false
			e.stageFails = 0
			e.lastProgressTick = e.tickCount
		},
		onFail: func(reqID int32, _ string) {
			delete(e.restockPend, reqID)
			e.stageBusy = false
			e.stageFails++
			e.restockCD = 40
		},
	})
	if err != nil {
		e.stageBusy = false
		return false
	}
	return true
}

// step advances one PlayerAuthInput tick of boring, placement, lava sealing, and walk goal updates.
func (e *boreEngine) step(
	ctx Ctx,
	w *World,
	p *packet.PlayerAuthInput,
	cfg boreConfig,
	breaker *blockBreaker,
	breakSlot *int,
	breakTool, breakBlockName *string,
	blocksDug *int,
	pushTrail func(miner.Pos),
	yaw float32,
	vel mgl32.Vec2,
	onGround bool,
) (haltReason string, haltWarn bool) {
	cfg = cfg.normalized()
	if w == nil || p == nil || w.Self.Dead {
		e.goal = boreMoveGoal{}
		return "", false
	}
	e.places.ensureInit()
	if e.lavaRetries == nil {
		e.lavaRetries = make(map[miner.Pos]int)
	}
	if e.clearedShellAt == nil {
		e.clearedShellAt = make(map[miner.Pos]uint64)
	}
	if e.recentlyBroken == nil {
		e.recentlyBroken = make(map[miner.Pos]uint64)
	}
	if e.carved == nil {
		e.carved = make(map[miner.Pos]bool)
	}

	eye := p.Position
	feetVec := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})
	feetPos := standCell(w, feetVec)

	e.places.uses.observe(w)
	if reason, warn := e.reapInFlight(w, p.Tick, cfg); reason != "" {
		e.goal = boreMoveGoal{}
		return reason, warn
	}
	e.places.settleUses(p.Tick)

	// Yield cleanly if the user is manually breaking blocks.
	if !w.Self.isSyntheticBreak(p.Tick) {
		if actions, ok := p.BlockActions.Value(); ok {
			for _, act := range actions {
				if act.Action == protocol.PlayerActionStartBreak || act.Action == protocol.PlayerActionCrackBreak {
					if breaker != nil && breaker.active {
						breaker.step(p, true)
					}
					e.goal = boreMoveGoal{}
					e.lastProgressTick = e.tickCount
					return "", false
				}
			}
		}
	}

	// Update origin/direction/slice tracking for manual vs auto mode.
	if cfg.WalkMode == "manual" {
		e.goal = boreMoveGoal{}
		if onGround || !e.hasGroundY {
			e.groundY = feetPos.Y
			e.hasGroundY = true
		}
		if cfg.Direction == "follow" {
			e.dir = boreFollowDir8(e.dir, vel, yaw)
			e.origin = miner.Pos{X: feetPos.X, Y: e.groundY, Z: feetPos.Z}
			e.curSlice = 0
		} else {
			e.curSlice = max(0, boreProjectSlice(e.origin, e.dir, feetPos))
		}
	} else {
		if done, reason := e.advanceAutoSlice(cfg, feetVec, pushTrail); done {
			if breaker != nil && breaker.active {
				breaker.step(p, true)
			}
			e.goal = boreMoveGoal{}
			return reason, false
		}
	}

	// Continue active break (never place while breaker.active).
	if breaker != nil && breaker.active {
		pos := breaker.pos
		mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		curSlot := -1
		if breakSlot != nil {
			curSlot = *breakSlot
		}
		curTool := ""
		if breakTool != nil {
			curTool = *breakTool
		}
		invalid := !ok || boreCanPlaceInto(name) || boreIsFluidOrFire(name) || lavaTouches(w, mpos) ||
			blockCenterDist(eye, pos) > maxBlockReach ||
			w.Self.HeldSlot != curSlot || w.ItemName(w.HeldItem()) != curTool
		finished, destroyed := breaker.step(p, invalid)
		if cfg.WalkMode == "auto" {
			e.goal = boreMoveGoal{
				Active:  false,
				HasLook: true,
				Look:    mgl32.Vec3{float32(pos.X()) + 0.5, float32(pos.Y()) + 0.5, float32(pos.Z()) + 0.5},
			}
		}
		if invalid {
			if ok && isAirBlock(name) { // the server finished it a tick before us
				e.lastProgressTick = e.tickCount
				if blocksDug != nil {
					*blocksDug++
				}
			}
			if breakBlockName != nil {
				*breakBlockName = ""
			}
			return "", false
		}
		e.lastProgressTick = e.tickCount
		if finished && destroyed {
			e.recentlyBroken[mpos] = e.tickCount
			if blocksDug != nil {
				*blocksDug++
			}
			if breakBlockName != nil {
				*breakBlockName = ""
			}
		}
		return "", false
	}

	if e.stageBusy || len(e.restockPend) > 0 {
		e.goal = boreMoveGoal{}
		e.lastProgressTick = e.tickCount
		return "", false
	}
	if e.swapSettle > 0 {
		e.swapSettle--
		e.updateAutoGoal(w, cfg, breaker)
		return "", false
	}

	// Check StopOnDebris across target slices before placing/digging.
	if cfg.StopOnDebris {
		if debrisPos, found := e.findDebris(w, cfg); found {
			e.goal = boreMoveGoal{}
			return fmt.Sprintf("Ancient Debris found at %d %d %d", debrisPos.X, debrisPos.Y, debrisPos.Z), false
		}
	}

	maxDigSlice := e.maxTargetSlice(cfg, cfg.Lookahead)
	maxPlaceSlice := e.maxTargetSlice(cfg, max(cfg.Lookahead, cfg.Reach))
	maxFloorSlice := maxPlaceSlice

	// Collect placements in strict priority order (1: floor, 2: interior lava, 3: shell/front lava, 4: shell).
	candidates := e.collectPlacements(w, eye, cfg, maxPlaceSlice, maxFloorSlice)
	if len(candidates) > 0 {
		slot := boreFillerSlot(w, &e.places.uses, cfg, &e.lockedBlock)
		if slot < 0 {
			if boreMainFillerSlot(w, cfg, e.lockedBlock) >= 0 {
				e.statusNote = "waiting for filler restock"
				e.goal = boreMoveGoal{}
				return "", false
			}
			e.statusNote = "out of filler blocks"
			if cfg.WalkMode == "manual" {
				e.goal = boreMoveGoal{}
				return "", false
			}
			if e.places.len() > 0 {
				e.goal = boreMoveGoal{}
				return "", false
			}
			e.goal = boreMoveGoal{}
			return "out of filler blocks", true
		}

		if w.Self.HeldSlot != slot {
			boreEquipSlot(ctx, w, slot)
			e.swapSettle = 1
			e.updateAutoGoal(w, cfg, breaker)
			if cfg.WalkMode == "auto" && (!e.goal.Active || (!e.goal.Sprint && !e.goal.SprintJump)) {
				c := candidates[0]
				e.goal.HasLook = true
				e.goal.Look = boreClickPoint(c.support, c.clicked)
			}
			return "", false
		}

		held := e.places.uses.held(w, slot)
		pipelineCap := max(1, boreMaxPipeline*cfg.PlacePerTick-e.places.len())
		limit := min(cfg.PlacePerTick, int(held.Stack.Count), pipelineCap, len(candidates))
		if limit > 0 {
			freshSend := false
			for i := 0; i < limit; i++ {
				c := candidates[i]
				if e.places.fails[c.pos] == 0 && e.places.sends[c.pos] == 0 {
					freshSend = true
				}
				it := held
				it.Stack.Count -= uint16(i)
				use := clickBlockUse(w, c.support, c.face, c.clicked, slot, it, eye)
				if c.chained && held.Stack.BlockRuntimeID != 0 {
					use.BlockRuntimeID = uint32(held.Stack.BlockRuntimeID)
				}
				if ctx != nil {
					_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &use})
				}
				e.places.send(c.pos, p.Tick, slot, borePlaceMeta{wasLava: c.wasLava, isFloor: c.isFloor})
				if !c.isFloor && !c.wasLava {
					n := e.places.noteSend(c.pos, boreMaxPlaceRetry, e.tickCount+boreSkipBackoffTicks)
					if n >= 2 && n < boreMaxPlaceRetry && cfg.DigInterior {
						e.places.skip(c.pos, e.tickCount+12)
					}
				}
			}
			if ctx != nil {
				_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
			}
			e.places.uses.note(w, slot, limit, p.Tick)
			if freshSend {
				e.lastProgressTick = e.tickCount
			}
			e.statusNote = "placing " + Count(limit, "block")

			if e.places.uses.held(w, slot).Stack.Count == 0 {
				if next := boreFillerSlot(w, &e.places.uses, cfg, &e.lockedBlock); next >= 0 && next != slot {
					boreEquipSlot(ctx, w, next)
					e.swapSettle = 1
				}
			}
			e.updateAutoGoal(w, cfg, breaker)
			if cfg.WalkMode == "auto" && (!e.goal.Active || (!e.goal.Sprint && !e.goal.SprintJump)) {
				c := candidates[0]
				e.goal.HasLook = true
				e.goal.Look = boreClickPoint(c.support, c.clicked)
			}
			return "", false
		}
	}

	// Keep filler equipped briefly while newly sent placements are awaiting server UpdateBlock
	// (avoids pickaxe<->filler swap ping-pong when outer open-air shell layers chain outward).
	if e.places.len() > 0 && toolRank(w.ItemName(w.HeldItem()), "pickaxe") == 0 {
		for _, inf := range e.places.inFlight {
			if p.Tick <= inf.sentTick+3 {
				e.updateAutoGoal(w, cfg, breaker)
				return "", false
			}
		}
	}

	// Clear non-replaceable passable obstructions on enabled shell cells (e.g. twisting_vines, warped_fungus)
	// before digging so the next tick can enclose them cleanly.
	if breaker != nil && e.tryClearShellObstruction(ctx, w, p, eye, cfg, maxPlaceSlice, breaker, breakSlot, breakTool, breakBlockName, blocksDug) {
		return "", false
	}

	// Digging / Mending (when DigInterior is enabled and no pending placements remain for the slice).
	if cfg.DigInterior && breaker != nil && (cfg.WalkMode != "auto" || onGround) {
		if e.tryMendPickaxe(ctx, w, p, eye, cfg, maxDigSlice, breaker, breakSlot, breakTool, breakBlockName, blocksDug) {
			return "", false
		}
		if reason, warn, started := e.tryDigNext(ctx, w, p, eye, cfg, maxDigSlice, breaker, breakSlot, breakTool, breakBlockName, blocksDug); reason != "" {
			e.goal = boreMoveGoal{}
			return reason, warn
		} else if started {
			return "", false
		}
	}

	// Update auto-walk movement goal and check auto-mode blocked halts.
	if cfg.WalkMode == "auto" {
		runway := e.updateAutoGoal(w, cfg, breaker)
		if runway == 0 && e.places.len() == 0 {
			if reason, warn := e.checkAutoBlocked(w, cfg); reason != "" {
				e.goal = boreMoveGoal{}
				return reason, warn
			}
		}
		e.statusNote = ""
	} else {
		e.statusNote = "walk forward to go on"
	}
	return "", false
}

func (e *boreEngine) onBlockUpdate(w *World, pos protocol.BlockPos, rid uint32) {
	name, ok := xray.BlockName(rid)
	if !ok && w != nil {
		name, ok = w.Block(pos[0], pos[1], pos[2])
	}
	if !ok {
		return
	}
	mpos := miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
	if tunnelClear(miner.Classify(name)) || boreCanPlaceInto(name) {
		delete(e.recentlyBroken, mpos)
		delete(e.clearedShellAt, mpos)
	}
	if !e.places.busy(pos) {
		return
	}
	var curTick uint64
	if w != nil {
		curTick = w.Self.Tick
	}
	_, confirmed := e.places.onBlockUpdate(pos, curTick, 1, boreRefusalWindowTicks, e.tickCount, func(borePlaceMeta) (bool, bool) {
		return boreCanSupportPlace(name), boreCanPlaceInto(name)
	})
	if confirmed {
		delete(e.lavaRetries, mpos)
		e.lastProgressTick = e.tickCount
	}
}

func (e *boreEngine) reapInFlight(w *World, tick uint64, cfg boreConfig) (string, bool) {
	var haltReason string
	var haltWarn bool
	e.places.reap(tick, boreInFlightTicks, true,
		func(pos protocol.BlockPos, _ inFlightPlacement[borePlaceMeta]) bool {
			name, ok := w.Block(pos[0], pos[1], pos[2])
			if !ok || !boreCanSupportPlace(name) {
				return false
			}
			delete(e.lavaRetries, miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]})
			e.lastProgressTick = e.tickCount
			return true
		},
		func(pos protocol.BlockPos, inf inFlightPlacement[borePlaceMeta]) bool {
			mpos := miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
			name, ok := w.Block(pos[0], pos[1], pos[2])
			if inf.meta.wasLava || (ok && boreIsFluidOrFire(name)) {
				e.lavaRetries[mpos]++
				if e.lavaRetries[mpos] >= boreMaxLavaRetry {
					haltReason = fmt.Sprintf("lava placement rejected at %d %d %d", mpos.X, mpos.Y, mpos.Z)
					haltWarn = true
					return false
				}
				return true
			}
			if e.places.fails[pos]+1 >= boreMaxPlaceRetry && inf.meta.isFloor && cfg.WalkMode == "auto" {
				haltReason = fmt.Sprintf("floor placement rejected at %d %d %d", mpos.X, mpos.Y, mpos.Z)
				haltWarn = true
				return false
			}
			e.places.recordFail(pos, boreMaxPlaceRetry, e.tickCount+boreSkipBackoffTicks)
			return true
		},
	)
	return haltReason, haltWarn
}

func (e *boreEngine) advanceAutoSlice(cfg boreConfig, feetVec mgl32.Vec3, pushTrail func(miner.Pos)) (bool, string) {
	finishLeg := func(legLen int) (bool, string) {
		if !e.hasTarget || len(e.legs) == 0 {
			return true, fmt.Sprintf("completed %d-block %dx%d tunnel", e.maxAdvanced, cfg.Width, cfg.Height)
		}
		e.recordCarvedRange(cfg, 0, legLen)
		e.totalAdvanced += legLen
		if e.legIdx+1 < len(e.legs) {
			prevSlope := boreSlopeStep(e.legs[e.legIdx].slope)
			endCenter := boreSliceCenter(boreSliceOrigin(e.origin, legLen, prevSlope), e.dir, legLen)
			e.legIdx++
			nextLeg := e.legs[e.legIdx]
			e.origin = endCenter
			e.dir = nextLeg.dir
			e.curSlice = 0
			e.maxAdvanced = 0
			e.groundY = endCenter.Y
			e.hasGroundY = true
			clear(e.places.sends)
			e.pruneCarved(cfg)
			e.lastProgressTick = e.tickCount
			e.statusNote = "turning " + compassWord(boreDirLabel(e.dir))
			return false, ""
		}
		if e.targetHasY {
			return true, fmt.Sprintf("reached target %d %d %d (%d blocks)", e.targetPos.X, e.targetPos.Y, e.targetPos.Z, e.totalAdvanced)
		}
		return true, fmt.Sprintf("reached target (%d, %d) (%d blocks)", e.targetPos.X, e.targetPos.Z, e.totalAdvanced)
	}

	slope := boreSlopeStep(e.activeSlope(cfg))
	legLen := e.activeLength(cfg)
	for {
		if legLen > 0 && e.curSlice >= legLen {
			return finishLeg(legLen)
		}
		maxLook := e.curSlice + 4
		if legLen > 0 && maxLook > legLen {
			maxLook = legLen
		}
		matched := 0
		for k := maxLook; k >= e.curSlice+1; k-- {
			kc := boreSliceCenter(boreSliceOrigin(e.origin, k, slope), e.dir, k)
			cx := float64(kc.X) + 0.5
			cz := float64(kc.Z) + 0.5
			if math.Hypot(float64(feetVec.X())-cx, float64(feetVec.Z())-cz) <= boreArriveDist &&
				(slope == 0 || math.Abs(float64(feetVec.Y())-float64(kc.Y)) <= 0.15) {
				matched = k
				break
			}
		}
		if matched == 0 {
			break
		}
		for s := e.curSlice + 1; s <= matched; s++ {
			prevCenter := boreSliceCenter(boreSliceOrigin(e.origin, e.curSlice, slope), e.dir, e.curSlice)
			nextCenter := boreSliceCenter(boreSliceOrigin(e.origin, s, slope), e.dir, s)
			if pushTrail != nil {
				if e.curSlice == 0 {
					pushTrail(prevCenter)
				}
				if boreIsDiag(e.dir) {
					pushTrail(miner.Pos{X: prevCenter.X + e.dir.X, Y: prevCenter.Y, Z: prevCenter.Z})
				}
				pushTrail(nextCenter)
			}
			e.curSlice = s
			if e.curSlice > e.maxAdvanced {
				e.maxAdvanced = e.curSlice
			}
		}
		clear(e.places.sends)
		e.pruneCarved(cfg)
		e.lastProgressTick = e.tickCount
	}
	if legLen > 0 && e.maxAdvanced >= legLen {
		return finishLeg(legLen)
	}
	return false, ""
}

func (e *boreEngine) recordCarvedRange(cfg boreConfig, fromSlice, toSlice int) {
	if e.carved == nil {
		e.carved = make(map[miner.Pos]bool)
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	for df := fromSlice; df <= toSlice; df++ {
		so := boreSliceOrigin(e.origin, df, slope)
		for _, pos := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
			e.carved[pos] = true
		}
	}
	e.pruneCarved(cfg)
}

// pruneCarved drops carved interior cells that are far behind the current bore slice so long
// tunnels keep e.carved bounded while preserving nearby corner/tail cells.
func (e *boreEngine) pruneCarved(cfg boreConfig) {
	if len(e.carved) == 0 {
		return
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	cur := boreSliceCenter(boreSliceOrigin(e.origin, e.curSlice, slope), e.dir, e.curSlice)
	dx, dz := e.dir.X, e.dir.Z
	dirSpan := absInt32(dx) + absInt32(dz)
	if dirSpan == 0 {
		prunePosSet(e.carved, cur, boreCarvedTail*2)
		return
	}
	maxBehind := boreCarvedTail * dirSpan
	maxD2 := int64(boreCarvedTail*2) * int64(boreCarvedTail*2)
	for pos := range e.carved {
		dot := (pos.X-cur.X)*dx + (pos.Z-cur.Z)*dz
		if dot < -maxBehind || dist2(pos, cur) > maxD2 {
			delete(e.carved, pos)
		}
	}
}

func (e *boreEngine) maxTargetSlice(cfg boreConfig, lookahead int) int {
	maxSlice := e.curSlice + lookahead
	legLen := e.activeLength(cfg)
	if cfg.WalkMode == "auto" && legLen > 0 && maxSlice > legLen {
		maxSlice = legLen
	}
	return maxSlice
}

func (e *boreEngine) findDebris(w *World, cfg boreConfig) (miner.Pos, bool) {
	maxSlice := e.maxTargetSlice(cfg, cfg.Lookahead)
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	for df := e.curSlice; df <= maxSlice; df++ {
		so := boreSliceOrigin(e.origin, df, slope)
		for _, pos := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
			if name, ok := w.Block(pos.X, pos.Y, pos.Z); ok && strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
				return pos, true
			}
		}
		for _, pos := range boreShellCells(so, e.dir, df, cfg.Width, effH, true, true, true, true) {
			if name, ok := w.Block(pos.X, pos.Y, pos.Z); ok && strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
				return pos, true
			}
		}
	}
	return miner.Pos{}, false
}

func (e *boreEngine) updateAutoGoal(w *World, cfg boreConfig, breaker *blockBreaker) int {
	runway := 0
	for k := 1; k <= 6; k++ {
		if !e.sliceReady(w, cfg, e.curSlice+k) {
			break
		}
		runway++
	}
	if runway == 0 || (breaker != nil && breaker.active) {
		e.goal = boreMoveGoal{Active: false}
		return runway
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	legLen := e.activeLength(cfg)
	targetSlice := e.curSlice + 1
	if runway >= 2 {
		if slope > 0 {
			targetSlice = e.curSlice + min(runway, 2)
		} else {
			targetSlice = e.curSlice + min(runway, 3)
		}
	}
	if legLen > 0 && targetSlice > legLen {
		targetSlice = legLen
	}
	center := boreSliceCenter(boreSliceOrigin(e.origin, targetSlice, slope), e.dir, targetSlice)
	stop := runway <= 1 || (legLen > 0 && targetSlice >= legLen)
	sprint := (cfg.Pace == "sprint" || cfg.Pace == "sprint_jump") && runway >= 2
	sprintJump := cfg.Pace == "sprint_jump" && runway >= 3 && slope == 0
	e.goal = boreMoveGoal{
		Active:     true,
		Target:     mgl32.Vec2{float32(center.X) + 0.5, float32(center.Z) + 0.5},
		Stop:       stop,
		Jump:       slope > 0,
		Sprint:     sprint,
		SprintJump: sprintJump,
	}
	return runway
}

func (e *boreEngine) checkAutoBlocked(w *World, cfg boreConfig) (string, bool) {
	next := e.curSlice + 1
	legLen := e.activeLength(cfg)
	if legLen > 0 && next > legLen {
		return "", false
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	so := boreSliceOrigin(e.origin, next, slope)
	if !cfg.DigInterior {
		for _, pos := range boreInteriorCells(so, e.dir, next, cfg.Width, effH) {
			name, ok := w.Block(pos.X, pos.Y, pos.Z)
			if !ok {
				return "", false
			}
			cls := miner.Classify(name)
			if !tunnelClear(cls) && !boreIsFluidOrFire(name) {
				return "solid block ahead (dig_interior is off)", true
			}
		}
	}
	if !cfg.BuildFloor {
		for _, f := range boreFloorCells(so, e.dir, next, cfg.Width) {
			name, ok := w.Block(f.X, f.Y, f.Z)
			if !ok {
				return "", false
			}
			if !tunnelSupports(miner.Classify(name)) {
				return fmt.Sprintf("gap in floor at %d %d %d (Build Floor is off)", f.X, f.Y, f.Z), true
			}
		}
	}
	return "", false
}

// --- 8-Way Direction & Hysteresis Helpers ---
