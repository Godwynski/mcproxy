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

type boreInFlight struct {
	sentTick  uint64
	refusedAt uint64
	slot      int
	wasLava   bool
	isFloor   bool
}

type boreSlotUndo struct {
	slot int
	item protocol.ItemInstance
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

	inFlight       map[protocol.BlockPos]boreInFlight
	uses           builderUses
	lavaRetries    map[miner.Pos]int
	placeFails     map[miner.Pos]int
	placeSends     map[miner.Pos]int
	placeSkipUntil map[miner.Pos]uint64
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
	restockPend map[int32][]boreSlotUndo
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
	e.inFlight = make(map[protocol.BlockPos]boreInFlight)
	e.uses = builderUses{}
	e.lavaRetries = make(map[miner.Pos]int)
	e.placeFails = make(map[miner.Pos]int)
	e.placeSends = make(map[miner.Pos]int)
	e.placeSkipUntil = make(map[miner.Pos]uint64)
	e.clearedShellAt = make(map[miner.Pos]uint64)
	e.recentlyBroken = make(map[miner.Pos]uint64)
	e.carved = make(map[miner.Pos]bool)
	e.lockedBlock = ""
	e.swapSettle = 0
	e.goal = boreMoveGoal{}
	e.statusNote = fmt.Sprintf("heading %s (%d,%d)", boreDirLabel(dir), dir.X, dir.Z)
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
	e.statusNote = fmt.Sprintf("leg 1/%d %s (%d,%d)", len(legs), boreDirLabel(e.dir), e.dir.X, e.dir.Z)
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
	if e.hasTarget && len(e.legs) > 0 {
		return fmt.Sprintf("leg=%d/%d slice=%d", e.legIdx+1, len(e.legs), e.curSlice)
	}
	return fmt.Sprintf("slice=%d", e.curSlice)
}

// protectSlot reports whether slot is one of up to 2 filler block stacks kept safe from auto-junk.
func (e *boreEngine) protectSlot(w *World, slot int, cfg boreConfig) bool {
	if w == nil || slot < 0 || slot >= min(36, len(w.Inventory)) {
		return false
	}
	cfg = cfg.normalized()
	protected := boreTopFillerSlots(w, &e.uses, cfg, e.lockedBlock, 2)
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

	e.uses.observe(w)
	if !e.stageBusy && len(e.restockPend) == 0 && e.stageFails < minerInvMaxFails && e.restockCD == 0 {
		if boreFillerSlot(w, &e.uses, cfg, &e.lockedBlock) < 0 {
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
	dst, ok := minerHotbarDest(w)
	if !ok {
		return false
	}
	srcItem, dstItem := w.Inventory[src], w.Inventory[dst]
	if srcItem.Stack.Count == 0 {
		return false
	}
	var act protocol.StackRequestAction
	var newSrc protocol.ItemInstance
	if dstItem.Stack.Count == 0 || dstItem.Stack.NetworkID == 0 {
		act = &protocol.PlaceStackRequestAction{
			Count:       byte(srcItem.Stack.Count),
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	} else {
		newSrc = dstItem
		act = &protocol.SwapStackRequestAction{
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	}
	if e.restockPend == nil {
		e.restockPend = make(map[int32][]boreSlotUndo)
	}
	reqID := w.Inv.NextRequestID()
	e.restockPend[reqID] = []boreSlotUndo{{dst, dstItem}, {src, srcItem}}
	e.stageBusy = true
	if toolRank(w.ItemName(srcItem), "pickaxe") > 0 {
		e.statusNote = "pulling replacement pickaxe to hotbar"
	} else {
		e.statusNote = "pulling filler blocks to hotbar"
	}
	w.Inventory[dst], w.Inventory[src] = srcItem, newSrc
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: srcItem})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: newSrc})

	undo := func() {
		pend, ok := e.restockPend[reqID]
		if !ok {
			return
		}
		delete(e.restockPend, reqID)
		for _, u := range pend {
			if u.slot >= 0 && u.slot < len(w.Inventory) {
				w.Inventory[u.slot] = u.item
				_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(u.slot), NewItem: u.item})
			}
		}
		e.stageBusy = false
		e.stageFails++
		e.restockCD = 40
	}
	done := func(r protocol.ItemStackResponse) {
		if _, ok := e.restockPend[reqID]; !ok {
			return
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		delete(e.restockPend, reqID)
		w.applyStackSlots(ctx, r)
		e.stageBusy = false
		e.stageFails = 0
		e.lastProgressTick = e.tickCount
	}
	req := protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, undo, done); err != nil {
		undo()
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
	if e.inFlight == nil {
		e.inFlight = make(map[protocol.BlockPos]boreInFlight)
	}
	if e.lavaRetries == nil {
		e.lavaRetries = make(map[miner.Pos]int)
	}
	if e.placeFails == nil {
		e.placeFails = make(map[miner.Pos]int)
	}
	if e.placeSends == nil {
		e.placeSends = make(map[miner.Pos]int)
	}
	if e.placeSkipUntil == nil {
		e.placeSkipUntil = make(map[miner.Pos]uint64)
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
	feetPos := posFromVec3(feetVec)

	e.uses.observe(w)
	if reason, warn := e.reapInFlight(w, p.Tick, cfg); reason != "" {
		e.goal = boreMoveGoal{}
		return reason, warn
	}
	e.settleUses(p.Tick)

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
			return fmt.Sprintf("Ancient Debris found at (%d, %d, %d)", debrisPos.X, debrisPos.Y, debrisPos.Z), false
		}
	}

	maxDigSlice := e.maxTargetSlice(cfg, cfg.Lookahead)
	maxPlaceSlice := e.maxTargetSlice(cfg, max(cfg.Lookahead, cfg.Reach))
	maxFloorSlice := maxPlaceSlice

	// Collect placements in strict priority order (1: floor, 2: interior lava, 3: shell/front lava, 4: shell).
	candidates := e.collectPlacements(w, eye, cfg, maxPlaceSlice, maxFloorSlice)
	if len(candidates) > 0 {
		slot := boreFillerSlot(w, &e.uses, cfg, &e.lockedBlock)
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
			if len(e.inFlight) > 0 {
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

		held := e.uses.held(w, slot)
		pipelineCap := max(1, boreMaxPipeline*cfg.PlacePerTick-len(e.inFlight))
		limit := min(cfg.PlacePerTick, int(held.Stack.Count), pipelineCap, len(candidates))
		if limit > 0 {
			freshSend := false
			for i := 0; i < limit; i++ {
				c := candidates[i]
				mpos := miner.Pos{X: c.pos[0], Y: c.pos[1], Z: c.pos[2]}
				if e.placeFails[mpos] == 0 && e.placeSends[mpos] == 0 {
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
				e.inFlight[c.pos] = boreInFlight{sentTick: p.Tick, slot: slot, wasLava: c.wasLava, isFloor: c.isFloor}
				if !c.isFloor && !c.wasLava {
					e.placeSends[mpos]++
					if e.placeSends[mpos] >= boreMaxPlaceRetry {
						e.placeSkipUntil[mpos] = e.tickCount + boreSkipBackoffTicks
						e.placeSends[mpos] = 0
					} else if e.placeSends[mpos] >= 2 && cfg.DigInterior {
						e.placeSkipUntil[mpos] = e.tickCount + 12
					}
				}
			}
			if ctx != nil {
				_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
			}
			e.uses.note(w, slot, limit, p.Tick)
			if freshSend {
				e.lastProgressTick = e.tickCount
			}
			e.statusNote = fmt.Sprintf("placing %d block(s)", limit)

			if e.uses.held(w, slot).Stack.Count == 0 {
				if next := boreFillerSlot(w, &e.uses, cfg, &e.lockedBlock); next >= 0 && next != slot {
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
	if len(e.inFlight) > 0 && toolRank(w.ItemName(w.HeldItem()), "pickaxe") == 0 {
		for _, inf := range e.inFlight {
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
		if runway == 0 && len(e.inFlight) == 0 {
			if reason, warn := e.checkAutoBlocked(w, cfg); reason != "" {
				e.goal = boreMoveGoal{}
				return reason, warn
			}
		}
		e.statusNote = fmt.Sprintf("bore %s slice=%d runway=%d", boreDirLabel(e.dir), e.curSlice, runway)
	} else {
		e.statusNote = fmt.Sprintf("manual bore %s slice=%d", boreDirLabel(e.dir), e.curSlice)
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
	inf, busy := e.inFlight[pos]
	if !busy {
		return
	}
	if boreCanSupportPlace(name) {
		delete(e.inFlight, pos)
		delete(e.lavaRetries, mpos)
		delete(e.placeFails, mpos)
		if e.tickCount >= e.placeSkipUntil[mpos] {
			delete(e.placeSkipUntil, mpos)
		}
		e.lastProgressTick = e.tickCount
		return
	}
	if boreCanPlaceInto(name) && inf.refusedAt == 0 {
		var curTick uint64
		if w != nil {
			curTick = w.Self.Tick
		}
		inf.refusedAt = max(curTick, inf.sentTick+1) + boreRefusalWindowTicks
		e.inFlight[pos] = inf
	}
}

func (e *boreEngine) reapInFlight(w *World, tick uint64, cfg boreConfig) (string, bool) {
	for pos, inf := range e.inFlight {
		mpos := miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
		name, ok := w.Block(pos[0], pos[1], pos[2])
		if ok && boreCanSupportPlace(name) {
			delete(e.inFlight, pos)
			delete(e.lavaRetries, mpos)
			delete(e.placeFails, mpos)
			delete(e.placeSkipUntil, mpos)
			e.lastProgressTick = e.tickCount
			continue
		}
		if (inf.refusedAt != 0 && tick >= inf.refusedAt) || tick >= inf.sentTick+boreInFlightTicks {
			delete(e.inFlight, pos)
			e.uses.refused(inf.slot)
			if inf.wasLava || (ok && boreIsFluidOrFire(name)) {
				e.lavaRetries[mpos]++
				if e.lavaRetries[mpos] >= boreMaxLavaRetry {
					return fmt.Sprintf("lava placement rejected at (%d,%d,%d)", mpos.X, mpos.Y, mpos.Z), true
				}
				continue
			}
			e.placeFails[mpos]++
			if e.placeFails[mpos] >= boreMaxPlaceRetry {
				if inf.isFloor && cfg.WalkMode == "auto" {
					return fmt.Sprintf("floor placement rejected at (%d,%d,%d)", mpos.X, mpos.Y, mpos.Z), true
				}
				e.placeSkipUntil[mpos] = e.tickCount + boreSkipBackoffTicks
				e.placeFails[mpos] = 0
			}
		}
	}
	return "", false
}

func (e *boreEngine) settleUses(tick uint64) {
	var live [len(builderUses{}.slots)]bool
	for _, inf := range e.inFlight {
		if inf.slot >= 0 && inf.slot < len(live) {
			live[inf.slot] = true
		}
	}
	// Use tick+1 as the non-zero marker so tick 0 still starts the grace timer.
	mark := tick + 1
	for i := range e.uses.slots {
		s := &e.uses.slots[i]
		switch {
		case s.pending == 0 || live[i]:
			s.idle = 0
		case s.idle == 0:
			s.idle = mark
		case mark >= s.idle+builderUsesGraceTicks:
			s.pending, s.idle = 0, 0
		}
	}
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
			clear(e.placeSends)
			e.lastProgressTick = e.tickCount
			e.statusNote = fmt.Sprintf("leg %d/%d %s (%d,%d)", e.legIdx+1, len(e.legs), boreDirLabel(e.dir), e.dir.X, e.dir.Z)
			return false, ""
		}
		if e.targetHasY {
			return true, fmt.Sprintf("reached target (%d, %d, %d) (%d blocks)", e.targetPos.X, e.targetPos.Y, e.targetPos.Z, e.totalAdvanced)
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
		clear(e.placeSends)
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

func (e *boreEngine) collectPlacements(w *World, eye mgl32.Vec3, cfg boreConfig, maxSlice, maxFloorSlice int) []boreCandidate {
	var out []boreCandidate
	seen := make(map[protocol.BlockPos]bool)
	virtualSolid := make(map[protocol.BlockPos]bool, 16)
	reach := float64(cfg.Reach)
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	tryAdd := func(pos miner.Pos, requireFluid, isFloor bool) {
		bp := protocol.BlockPos{pos.X, pos.Y, pos.Z}
		if seen[bp] {
			return
		}
		if _, busy := e.inFlight[bp]; busy {
			return
		}
		if until, skip := e.placeSkipUntil[pos]; skip && e.tickCount < until {
			return
		}
		if e.carved[pos] {
			return
		}
		name, ok := w.Block(pos.X, pos.Y, pos.Z)
		if !ok || !boreCanPlaceInto(name) {
			return
		}
		fluid := boreIsFluidOrFire(name)
		if requireFluid && !fluid {
			return
		}
		if placerHitsPlayer(eye, bp) {
			return
		}
		if blockCenterDist(eye, bp) > reach {
			return
		}
		sup, face, clicked, chained, supOK := boreSupportFor(w, bp, cfg.AirPlace, virtualSolid)
		if !supOK {
			return
		}
		seen[bp] = true
		virtualSolid[bp] = true
		out = append(out, boreCandidate{
			pos:     bp,
			support: sup,
			face:    face,
			clicked: clicked,
			wasLava: fluid,
			isFloor: isFloor,
			chained: chained,
		})
	}

	// Priority 1 (Floor-first): open/lava/fire floor cells (plus staircase risers in open air).
	if cfg.BuildFloor {
		for df := e.curSlice; df <= maxFloorSlice; df++ {
			so := boreSliceOrigin(e.origin, df, slope)
			if df >= 1 && slope > 0 {
				riserOrig := miner.Pos{X: so.X, Y: so.Y - 1, Z: so.Z}
				for _, pos := range boreFloorCells(riserOrig, e.dir, df, cfg.Width) {
					tryAdd(pos, false, true)
				}
			} else if df >= 1 && slope < 0 {
				for _, pos := range boreFloorCells(so, e.dir, df-1, cfg.Width) {
					tryAdd(pos, false, true)
				}
			}
			for _, pos := range boreFloorCells(so, e.dir, df, cfg.Width) {
				tryAdd(pos, false, true)
			}
		}
	}

	// Priority 2 (Interior lava absorb, when ClearLava): bottom-up so tall lava columns build off floor.
	if cfg.ClearLava {
		for df := e.curSlice; df <= maxSlice; df++ {
			so := boreSliceOrigin(e.origin, df, slope)
			for _, pos := range boreInteriorCellsBottomUp(so, e.dir, df, cfg.Width, effH) {
				tryAdd(pos, true, false)
			}
		}
	}

	// Priority 3 (Shell & front-curtain lava sealing, when ClearLava): any 6-way neighbor of target
	// interior cells (except target/behind-us interior cells) that is lava/water/fire.
	if cfg.ClearLava {
		interiorSet := make(map[miner.Pos]bool)
		for df := 0; df <= maxSlice; df++ {
			so := boreSliceOrigin(e.origin, df, slope)
			for _, c := range boreInteriorCellsBottomUp(so, e.dir, df, cfg.Width, effH) {
				interiorSet[c] = true
			}
		}
		for df := e.curSlice; df <= maxSlice; df++ {
			so := boreSliceOrigin(e.origin, df, slope)
			for _, c := range boreInteriorCellsBottomUp(so, e.dir, df, cfg.Width, effH) {
				for _, d := range [6]miner.Pos{{Y: -1}, {X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}} {
					nb := tunnelAdd(c, d)
					if interiorSet[nb] {
						continue
					}
					tryAdd(nb, true, false)
				}
			}
		}
	}

	// Priority 4 (Enabled shell in open space): Bottom corners -> Walls (bottom-up) -> Top corners -> Ceiling.
	bottomCorners := cfg.BuildCorners || (cfg.BuildFloor && cfg.BuildWalls)
	topCorners := cfg.BuildCorners || (cfg.BuildCeiling && cfg.BuildWalls)
	for df := e.curSlice; df <= maxSlice; df++ {
		so := boreSliceOrigin(e.origin, df, slope)
		if bottomCorners {
			for _, pos := range boreCornerCells(so, e.dir, df, cfg.Width, -1) {
				tryAdd(pos, false, false)
			}
		}
		if cfg.BuildWalls {
			for _, pos := range boreWallCells(so, e.dir, df, cfg.Width, effH) {
				tryAdd(pos, false, false)
			}
		}
		if topCorners {
			for _, pos := range boreCornerCells(so, e.dir, df, cfg.Width, effH) {
				tryAdd(pos, false, false)
			}
		}
		if cfg.BuildCeiling {
			for _, pos := range boreCeilingCells(so, e.dir, df, cfg.Width, effH) {
				tryAdd(pos, false, false)
			}
		}
	}
	return out
}

const boreClearShellHoldTicks = 6

// tryClearShellObstruction breaks non-replaceable passable obstructions (such as twisting_vines or
// warped_fungus) on enabled shell cells in 1 tick so the next tick can place a solid shell block.
func (e *boreEngine) tryClearShellObstruction(
	ctx Ctx,
	w *World,
	p *packet.PlayerAuthInput,
	eye mgl32.Vec3,
	cfg boreConfig,
	maxSlice int,
	breaker *blockBreaker,
	breakSlot *int,
	breakTool, breakBlockName *string,
	blocksDug *int,
) bool {
	if breaker == nil {
		return false
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	bottomCorners := cfg.BuildCorners || (cfg.BuildFloor && cfg.BuildWalls)
	topCorners := cfg.BuildCorners || (cfg.BuildCeiling && cfg.BuildWalls)
	for df := e.curSlice; df <= maxSlice; df++ {
		so := boreSliceOrigin(e.origin, df, slope)
		var cells []miner.Pos
		if cfg.BuildFloor {
			cells = append(cells, boreFloorCells(so, e.dir, df, cfg.Width)...)
		}
		if bottomCorners {
			cells = append(cells, boreCornerCells(so, e.dir, df, cfg.Width, -1)...)
		}
		if cfg.BuildWalls {
			cells = append(cells, boreWallCells(so, e.dir, df, cfg.Width, effH)...)
		}
		if topCorners {
			cells = append(cells, boreCornerCells(so, e.dir, df, cfg.Width, effH)...)
		}
		if cfg.BuildCeiling {
			cells = append(cells, boreCeilingCells(so, e.dir, df, cfg.Width, effH)...)
		}
		for _, pos := range cells {
			if until, skip := e.placeSkipUntil[pos]; skip && e.tickCount < until {
				continue
			}
			if prevTick, cleared := e.clearedShellAt[pos]; cleared && e.tickCount < prevTick+boreClearShellHoldTicks {
				continue
			}
			name, ok := w.Block(pos.X, pos.Y, pos.Z)
			if !ok || !boreNeedsBreakBeforePlace(name) {
				continue
			}
			bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
			if blockCenterDist(eye, bpos) > maxBlockReach {
				continue
			}
			if lavaTouches(w, pos) {
				continue
			}
			if breakTool != nil {
				*breakTool = w.ItemName(w.HeldItem())
			}
			if breakSlot != nil {
				*breakSlot = w.Self.HeldSlot
			}
			short := strings.TrimPrefix(name, "minecraft:")
			if breakBlockName != nil {
				*breakBlockName = short
			}
			face := faceToward(eye, bpos)
			if breaker.start(p, bpos, 1, face) {
				if blocksDug != nil {
					*blocksDug++
				}
				if breakBlockName != nil {
					*breakBlockName = ""
				}
			}
			_ = ctx
			e.clearedShellAt[pos] = e.tickCount
			e.lastProgressTick = e.tickCount
			e.statusNote = fmt.Sprintf("clearing %s at (%d,%d,%d)", short, pos.X, pos.Y, pos.Z)
			if cfg.WalkMode == "auto" && (!e.goal.Active || (!e.goal.Sprint && !e.goal.SprintJump)) {
				e.goal = boreMoveGoal{
					Active:  false,
					HasLook: true,
					Look:    mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5},
				}
			}
			return true
		}
	}
	return false
}

func (e *boreEngine) slicePlacementBusy(w *World, cfg boreConfig, df int) bool {
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	so := boreSliceOrigin(e.origin, df, slope)
	inFlightSet := func(pos miner.Pos) bool {
		_, busy := e.inFlight[protocol.BlockPos{pos.X, pos.Y, pos.Z}]
		return busy
	}
	if cfg.BuildFloor {
		for _, pos := range boreFloorCells(so, e.dir, df, cfg.Width) {
			if inFlightSet(pos) {
				return true
			}
		}
	}
	bottomCorners := cfg.BuildCorners || (cfg.BuildFloor && cfg.BuildWalls)
	topCorners := cfg.BuildCorners || (cfg.BuildCeiling && cfg.BuildWalls)
	for _, pos := range boreShellCells(so, e.dir, df, cfg.Width, effH, false, cfg.BuildWalls, cfg.BuildCeiling, bottomCorners || topCorners) {
		if inFlightSet(pos) {
			return true
		}
	}
	for _, c := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
		if inFlightSet(c) {
			return true
		}
		if cfg.ClearLava {
			for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
				nb := tunnelAdd(c, d)
				if inFlightSet(nb) {
					return true
				}
			}
		}
	}
	// If any lava neighbor of df still needs sealing, do not dig df yet.
	if cfg.ClearLava {
		for _, c := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
			for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
				nb := tunnelAdd(c, d)
				if name, ok := w.Block(nb.X, nb.Y, nb.Z); ok && boreIsFluidOrFire(name) {
					return true
				}
			}
		}
	}
	return false
}

func (e *boreEngine) tryDigNext(
	ctx Ctx,
	w *World,
	p *packet.PlayerAuthInput,
	eye mgl32.Vec3,
	cfg boreConfig,
	maxSlice int,
	breaker *blockBreaker,
	breakSlot *int,
	breakTool, breakBlockName *string,
	blocksDug *int,
) (haltReason string, haltWarn bool, started bool) {
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	for df := e.curSlice; df <= maxSlice; df++ {
		if e.slicePlacementBusy(w, cfg, df) {
			continue
		}
		so := boreSliceOrigin(e.origin, df, slope)
		for _, pos := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
			if prev, broken := e.recentlyBroken[pos]; broken && e.tickCount < prev+boreBrokenHoldTicks {
				continue
			}
			name, ok := w.Block(pos.X, pos.Y, pos.Z)
			if !ok {
				continue
			}
			cls := miner.Classify(name)
			if tunnelClear(cls) {
				continue
			}
			if boreIsFluidOrFire(name) {
				if !cfg.ClearLava && df == e.curSlice+1 && cfg.WalkMode == "auto" {
					return fmt.Sprintf("%s ahead at (%d,%d,%d) (clear_lava is off)", strings.TrimPrefix(name, "minecraft:"), pos.X, pos.Y, pos.Z), true, false
				}
				continue
			}
			if cls == miner.Unbreakable {
				return fmt.Sprintf("unbreakable %s in interior at (%d,%d,%d)", strings.TrimPrefix(name, "minecraft:"), pos.X, pos.Y, pos.Z), true, false
			}
			short := strings.TrimPrefix(name, "minecraft:")
			if !tunnelBreakable(cls) && short != "magma" && short != "magma_block" {
				return fmt.Sprintf("blocked by %s at (%d,%d,%d)", short, pos.X, pos.Y, pos.Z), true, false
			}
			if lavaTouches(w, pos) {
				if !cfg.ClearLava && df == e.curSlice+1 && cfg.WalkMode == "auto" {
					return fmt.Sprintf("lava next to (%d,%d,%d) (clear_lava is off)", pos.X, pos.Y, pos.Z), true, false
				}
				continue
			}
			bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
			if blockCenterDist(eye, bpos) > maxBlockReach {
				continue
			}
			slot, status := tunnelToolFor(w, name, cfg.PickReserve)
			if status != "" {
				if boreMainPickaxeSlot(w, cfg.PickReserve) >= 9 || e.stageBusy || len(e.restockPend) > 0 {
					e.statusNote = "waiting for replacement pickaxe"
					e.goal = boreMoveGoal{}
					return "", false, true
				}
				return status, true, false
			}
			if slot != w.Self.HeldSlot {
				boreEquipSlot(ctx, w, slot)
				e.swapSettle = 1
				e.statusNote = fmt.Sprintf("selecting tool for %s at (%d,%d,%d)", short, pos.X, pos.Y, pos.Z)
				if cfg.WalkMode == "auto" {
					e.goal = boreMoveGoal{
						Active:  false,
						HasLook: true,
						Look:    mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5},
					}
				}
				return "", false, true
			}
			held := w.HeldItem()
			ticks, known := breakTicksFor(w, name, held)
			if !known {
				return fmt.Sprintf("unknown block hardness for %s", short), true, false
			}
			// Give non-instant breaks one CrackBreak tick margin so BDS tick-phase jitter never rejects them.
			if ticks > 1 {
				ticks++
			}
			if breakTool != nil {
				*breakTool = w.ItemName(held)
			}
			if breakSlot != nil {
				*breakSlot = w.Self.HeldSlot
			}
			if breakBlockName != nil {
				*breakBlockName = short
			}
			face := faceToward(eye, bpos)
			if breaker.start(p, bpos, ticks, face) {
				e.recentlyBroken[pos] = e.tickCount
				if blocksDug != nil {
					*blocksDug++
				}
				if breakBlockName != nil {
					*breakBlockName = ""
				}
			}
			e.lastProgressTick = e.tickCount
			e.statusNote = fmt.Sprintf("digging %s at (%d,%d,%d)", short, pos.X, pos.Y, pos.Z)
			if cfg.WalkMode == "auto" {
				e.goal = boreMoveGoal{
					Active:  false,
					HasLook: true,
					Look:    mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5},
				}
			}
			return "", false, true
		}
	}
	return "", false, false
}

func (e *boreEngine) sliceReady(w *World, cfg boreConfig, df int) bool {
	legLen := e.activeLength(cfg)
	if legLen > 0 && df > legLen {
		return false
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := e.effectiveHeight(cfg)
	so := boreSliceOrigin(e.origin, df, slope)
	hasFlight := func(pos miner.Pos) bool {
		_, busy := e.inFlight[protocol.BlockPos{pos.X, pos.Y, pos.Z}]
		return busy
	}
	solidAt := func(pos miner.Pos) bool {
		if e.carved[pos] {
			return true
		}
		if until, skip := e.placeSkipUntil[pos]; skip && e.tickCount < until {
			return true
		}
		if hasFlight(pos) {
			return false
		}
		name, ok := w.Block(pos.X, pos.Y, pos.Z)
		return ok && boreCanSupportPlace(name)
	}
	// Floor must always be solid (supporting) to step onto slice df.
	for _, f := range boreFloorCells(so, e.dir, df, cfg.Width) {
		if hasFlight(f) {
			return false
		}
		name, ok := w.Block(f.X, f.Y, f.Z)
		if !ok || !tunnelSupports(miner.Classify(name)) {
			return false
		}
	}
	// Interior must be clear and free of unsealed fluid/fire.
	for _, c := range boreInteriorCells(so, e.dir, df, cfg.Width, effH) {
		if hasFlight(c) {
			return false
		}
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok || !tunnelClear(miner.Classify(name)) || boreIsFluidOrFire(name) {
			return false
		}
		if cfg.ClearLava {
			for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
				nb := tunnelAdd(c, d)
				if nbName, nbOK := w.Block(nb.X, nb.Y, nb.Z); nbOK && boreIsFluidOrFire(nbName) {
					return false
				}
			}
		}
	}
	// Required shell must be solid.
	if cfg.BuildWalls {
		for _, pos := range boreWallCells(so, e.dir, df, cfg.Width, effH) {
			if !solidAt(pos) {
				return false
			}
		}
	}
	if cfg.BuildCeiling {
		for _, pos := range boreCeilingCells(so, e.dir, df, cfg.Width, effH) {
			if !solidAt(pos) {
				return false
			}
		}
	}
	if cfg.BuildCorners || (cfg.BuildFloor && cfg.BuildWalls) {
		for _, pos := range boreCornerCells(so, e.dir, df, cfg.Width, -1) {
			if !solidAt(pos) {
				return false
			}
		}
	}
	if cfg.BuildCorners || (cfg.BuildCeiling && cfg.BuildWalls) {
		for _, pos := range boreCornerCells(so, e.dir, df, cfg.Width, effH) {
			if !solidAt(pos) {
				return false
			}
		}
	}
	return true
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
				return fmt.Sprintf("gap in floor at (%d,%d,%d) (build_floor is off)", f.X, f.Y, f.Z), true
			}
		}
	}
	return "", false
}

// --- 8-Way Direction & Hysteresis Helpers ---

var boreDirs8 = [8]struct {
	dir   miner.Pos
	label string
	yaw   float64
}{
	{miner.Pos{X: 0, Z: 1}, "south", 0},
	{miner.Pos{X: -1, Z: 1}, "sw", 45},
	{miner.Pos{X: -1, Z: 0}, "west", 90},
	{miner.Pos{X: -1, Z: -1}, "nw", 135},
	{miner.Pos{X: 0, Z: -1}, "north", 180},
	{miner.Pos{X: 1, Z: -1}, "ne", 225},
	{miner.Pos{X: 1, Z: 0}, "east", 270},
	{miner.Pos{X: 1, Z: 1}, "se", 315},
}

func boreDirLabel(dir miner.Pos) string {
	for _, d := range boreDirs8 {
		if d.dir == dir {
			return d.label
		}
	}
	return dirLabel(dir.X, dir.Z)
}

// boreResolveDir resolves a bore direction name ("facing", "facing8", "follow", cardinals, diagonals)
// using yaw (degrees, Bedrock convention) when dynamic.
func boreResolveDir(direction string, yaw float32) miner.Pos {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "north":
		return miner.Pos{X: 0, Z: -1}
	case "south":
		return miner.Pos{X: 0, Z: 1}
	case "east":
		return miner.Pos{X: 1, Z: 0}
	case "west":
		return miner.Pos{X: -1, Z: 0}
	case "ne":
		return miner.Pos{X: 1, Z: -1}
	case "nw":
		return miner.Pos{X: -1, Z: -1}
	case "se":
		return miner.Pos{X: 1, Z: 1}
	case "sw":
		return miner.Pos{X: -1, Z: 1}
	case "facing8", "follow":
		return boreYawDir8(float64(yaw))
	default: // "facing"
		dx, dz := cardinalForward(yaw)
		return miner.Pos{X: dx, Z: dz}
	}
}

func boreYawDir8(yawDeg float64) miner.Pos {
	y := math.Mod(yawDeg, 360)
	if y < 0 {
		y += 360
	}
	idx := int(math.Floor((y+22.5)/45.0)) % 8
	return boreDirs8[idx].dir
}

// boreFollowDir8 returns the 8-way direction from horizontal velocity (if speed > 0.04) else yaw,
// applying +/-10 deg angular hysteresis around the 22.5 deg sector boundaries so prev does not flicker.
func boreFollowDir8(prev miner.Pos, vel mgl32.Vec2, yaw float32) miner.Pos {
	angle := float64(yaw)
	if vel.Len() > boreFollowMinVel {
		angle = math.Atan2(float64(-vel.X()), float64(vel.Y())) * 180 / math.Pi
	}
	for _, d := range boreDirs8 {
		if d.dir == prev {
			diff := math.Abs(float64(signedYawDiff(float32(angle), float32(d.yaw))))
			if diff <= 22.5+boreFollowHystDeg {
				return prev
			}
			break
		}
	}
	return boreYawDir8(angle)
}

// --- Cardinal & Diagonal (u, v) Geometry Helpers ---

func boreIsDiag(dir miner.Pos) bool {
	return abs32(dir.X) == 1 && abs32(dir.Z) == 1
}

func boreSlopeStep(slope string) int32 {
	switch strings.ToLower(strings.TrimSpace(slope)) {
	case "up":
		return 1
	case "down":
		return -1
	default:
		return 0
	}
}

func boreEffectiveHeight(cfg boreConfig) int {
	if boreSlopeStep(cfg.Slope) != 0 {
		return max(4, cfg.Height)
	}
	return cfg.Height
}

func boreSliceOrigin(origin miner.Pos, df int, slope int32) miner.Pos {
	origin.Y += int32(df) * slope
	return origin
}

func boreSliceCenter(origin, dir miner.Pos, df int) miner.Pos {
	return miner.Pos{
		X: origin.X + int32(df)*dir.X,
		Y: origin.Y,
		Z: origin.Z + int32(df)*dir.Z,
	}
}

func boreProjectSlice(origin, dir, pos miner.Pos) int {
	if boreIsDiag(dir) {
		u := int((pos.X-origin.X)*dir.X + (pos.Z-origin.Z)*dir.Z)
		return u >> 1
	}
	return int((pos.X-origin.X)*dir.X + (pos.Z-origin.Z)*dir.Z)
}

func boreDiagXZ(origin, dir miner.Pos, u, v int) (int32, int32) {
	// Inverse of u = (x-ox)*dx + (z-oz)*dz, v = (x-ox)*(-dz) + (z-oz)*dx (u+v always even).
	dx, dz := int(dir.X), int(dir.Z)
	x := int(origin.X) + (u*dx-v*dz)/2
	z := int(origin.Z) + (u*dz+v*dx)/2
	return int32(x), int32(z)
}

func boreLatOffsets(width int) []int {
	latMin := -(width - 1) / 2
	latMax := width / 2
	out := make([]int, 0, width)
	for abs := 0; abs <= width; abs++ {
		if abs == 0 {
			if 0 >= latMin && 0 <= latMax {
				out = append(out, 0)
			}
			continue
		}
		if -abs >= latMin && -abs <= latMax {
			out = append(out, -abs)
		}
		if abs >= latMin && abs <= latMax {
			out = append(out, abs)
		}
	}
	return out
}

func boreDiagMaxV(width int) int {
	return max(1, width-1)
}

func boreDiagVOffsetsCenterFirst(u, maxV int) []int {
	var out []int
	for abs := 0; abs <= maxV; abs++ {
		if abs == 0 {
			if (u+0)&1 == 0 {
				out = append(out, 0)
			}
			continue
		}
		if (u+(-abs))&1 == 0 {
			out = append(out, -abs)
		}
		if (u+abs)&1 == 0 {
			out = append(out, abs)
		}
	}
	return out
}

func boreInteriorCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	return boreInteriorOrder(origin, dir, df, width, height, true)
}

func boreInteriorCellsBottomUp(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	return boreInteriorOrder(origin, dir, df, width, height, false)
}

func boreInteriorOrder(origin, dir miner.Pos, df, width, height int, topDown bool) []miner.Pos {
	yStart, yEnd, yStep := 0, height, 1
	if topDown {
		yStart, yEnd, yStep = height-1, -1, -1
	}
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		lats := boreLatOffsets(width)
		for dy := yStart; dy != yEnd; dy += yStep {
			for _, l := range lats {
				out = append(out, miner.Pos{
					X: c.X + int32(l)*lat.X,
					Y: origin.Y + int32(dy),
					Z: c.Z + int32(l)*lat.Z,
				})
			}
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for dy := yStart; dy != yEnd; dy += yStep {
		for du := 0; du < 2; du++ {
			u := 2*df + du
			for _, v := range boreDiagVOffsetsCenterFirst(u, maxV) {
				x, z := boreDiagXZ(origin, dir, u, v)
				out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
			}
		}
	}
	return out
}

func boreFloorCells(origin, dir miner.Pos, df, width int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		for _, l := range boreLatOffsets(width) {
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y - 1,
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for du := 0; du < 2; du++ {
		u := 2*df + du
		for _, v := range boreDiagVOffsetsCenterFirst(u, maxV) {
			x, z := boreDiagXZ(origin, dir, u, v)
			out = append(out, miner.Pos{X: x, Y: origin.Y - 1, Z: z})
		}
	}
	return out
}

func boreWallCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		latMin := -(width - 1) / 2
		latMax := width / 2
		for dy := 0; dy < height; dy++ {
			for _, l := range [2]int{latMin - 1, latMax + 1} {
				out = append(out, miner.Pos{
					X: c.X + int32(l)*lat.X,
					Y: origin.Y + int32(dy),
					Z: c.Z + int32(l)*lat.Z,
				})
			}
		}
		return out
	}
	wallV := boreDiagMaxV(width) + 1
	for dy := 0; dy < height; dy++ {
		for du := 0; du < 2; du++ {
			u := 2*df + du
			for _, v := range [2]int{-wallV, wallV} {
				if (u+v)&1 != 0 {
					continue
				}
				x, z := boreDiagXZ(origin, dir, u, v)
				out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
			}
		}
	}
	return out
}

func boreCeilingCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		// Outer-to-inner so open-air ceilings build inward from top corners/walls.
		lats := boreLatOffsets(width)
		for i := len(lats) - 1; i >= 0; i-- {
			l := lats[i]
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y + int32(height),
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for du := 0; du < 2; du++ {
		u := 2*df + du
		vs := boreDiagVOffsetsCenterFirst(u, maxV)
		for i := len(vs) - 1; i >= 0; i-- {
			x, z := boreDiagXZ(origin, dir, u, vs[i])
			out = append(out, miner.Pos{X: x, Y: origin.Y + int32(height), Z: z})
		}
	}
	return out
}

func boreCornerCells(origin, dir miner.Pos, df, width, dy int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		latMin := -(width - 1) / 2
		latMax := width / 2
		for _, l := range [2]int{latMin - 1, latMax + 1} {
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y + int32(dy),
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	wallV := boreDiagMaxV(width) + 1
	for du := 0; du < 2; du++ {
		u := 2*df + du
		for _, v := range [2]int{-wallV, wallV} {
			if (u+v)&1 != 0 {
				continue
			}
			x, z := boreDiagXZ(origin, dir, u, v)
			out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
		}
	}
	return out
}

func boreShellCells(origin, dir miner.Pos, df, width, height int, floor, walls, ceiling, corners bool) []miner.Pos {
	var out []miner.Pos
	if floor {
		out = append(out, boreFloorCells(origin, dir, df, width)...)
	}
	if corners {
		out = append(out, boreCornerCells(origin, dir, df, width, -1)...)
	}
	if walls {
		out = append(out, boreWallCells(origin, dir, df, width, height)...)
	}
	if corners {
		out = append(out, boreCornerCells(origin, dir, df, width, height)...)
	}
	if ceiling {
		out = append(out, boreCeilingCells(origin, dir, df, width, height)...)
	}
	return out
}

// --- Placement, Replaceability & Filler Selection ---

// boreCanPlaceInto reports blocks that Bedrock replaces directly when clicked with a solid block.
func boreCanPlaceInto(name string) bool {
	if isAirBlock(name) {
		return true
	}
	cls := miner.Classify(name)
	if cls == miner.Air || cls == miner.Lava || cls == miner.Water {
		return true
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "fire", "soul_fire", "snow_layer", "lava", "flowing_lava", "water", "flowing_water", "bubble_column",
		"short_grass", "tallgrass", "tall_grass", "fern", "large_fern", "deadbush", "dead_bush",
		"vine", "glow_lichen", "seagrass", "tall_seagrass", "crimson_roots", "warped_roots", "nether_sprouts":
		return true
	}
	return false
}

// boreNeedsBreakBeforePlace reports passable blocks (e.g. twisting_vines, warped_fungus, torches)
// that Bedrock does NOT overwrite on placement and must be broken first.
func boreNeedsBreakBeforePlace(name string) bool {
	return miner.Classify(name) == miner.Passable && !boreCanPlaceInto(name)
}

// boreCanSupportPlace reports whether a block can remain as an enclosed shell block or serve as a
// solid adjacent face to place against.
func boreCanSupportPlace(name string) bool {
	return !boreCanPlaceInto(name) && !boreNeedsBreakBeforePlace(name) && miner.Classify(name) != miner.Passable
}

func boreIsReplaceable(name string) bool {
	return boreCanPlaceInto(name)
}

func boreIsFluidOrFire(name string) bool {
	if isLava(name) || miner.Classify(name) == miner.Water {
		return true
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "fire", "soul_fire":
		return true
	}
	return false
}

// boreSupportFor prefers an adjacent solid (or virtually solid in-batch) neighbor via
// placerNeighborFaces, falling back to AirPlace only when airPlace is true.
func boreSupportFor(w *World, pos protocol.BlockPos, airPlace bool, virtualSolid map[protocol.BlockPos]bool) (protocol.BlockPos, int32, mgl32.Vec3, bool, bool) {
	for _, nb := range placerNeighborFaces {
		s := protocol.BlockPos{pos[0] + nb.dx, pos[1] + nb.dy, pos[2] + nb.dz}
		if name, ok := w.Block(s[0], s[1], s[2]); ok && boreCanSupportPlace(name) {
			return s, nb.face, nb.clicked, false, true
		}
		if virtualSolid[s] {
			return s, nb.face, nb.clicked, true, true
		}
	}
	if airPlace {
		return pos, 1, mgl32.Vec3{0.5, 0.5, 0.5}, false, true
	}
	return protocol.BlockPos{}, 0, mgl32.Vec3{}, false, false
}

func boreEquipSlot(ctx Ctx, w *World, slot int) {
	if ctx != nil {
		equipHotbarSlot(ctx, w, slot)
		return
	}
	if w != nil && slot >= 0 && slot < 9 && slot < len(w.Inventory) {
		w.Self.HeldSlot = slot
	}
}

func boreClickPoint(support protocol.BlockPos, clicked mgl32.Vec3) mgl32.Vec3 {
	return mgl32.Vec3{
		float32(support[0]) + clicked[0],
		float32(support[1]) + clicked[1],
		float32(support[2]) + clicked[2],
	}
}

func borePlaceableName(w *World, it protocol.ItemInstance) string {
	if w == nil || it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
		return ""
	}
	name := w.ItemName(it)
	if name == "" {
		return ""
	}
	short := strings.TrimPrefix(name, "minecraft:")
	if boreCanPlaceInto(name) || boreNeedsBreakBeforePlace(name) || boreIsNonFullBlockName(short) {
		return ""
	}
	if it.Stack.BlockRuntimeID != 0 || tunnelPlaceBlocks[short] {
		return name
	}
	if _, known := blockHardness[short]; known && miner.Classify(name) == miner.Solid {
		return name
	}
	return ""
}

func boreIsNonFullBlockName(short string) bool {
	for _, suf := range []string{"_slab", "_stairs", "_fence", "_wall", "_door", "_trapdoor", "_button", "_pressure_plate", "_carpet", "_torch"} {
		if strings.HasSuffix(short, suf) {
			return true
		}
	}
	return false
}

func boreFillerSlot(w *World, uses *builderUses, cfg boreConfig, lockedBlock *string) int {
	if w == nil {
		return -1
	}
	cfg = cfg.normalized()
	limit := min(9, len(w.Inventory))

	bestMatch := func(match func(slot int, it protocol.ItemInstance) bool) int {
		if h := w.Self.HeldSlot; h >= 0 && h < limit {
			if it := uses.held(w, h); it.Stack.Count > 0 && match(h, it) {
				return h
			}
		}
		best, bestCount := -1, 0
		for i := 0; i < limit; i++ {
			it := uses.held(w, i)
			if it.Stack.Count == 0 || !match(i, it) {
				continue
			}
			c := int(it.Stack.Count)
			if best < 0 || c > bestCount {
				best, bestCount = i, c
			}
		}
		return best
	}

	if cfg.CustomBlock != "" {
		want := cfg.CustomBlock
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return strings.ToLower(w.ItemName(it)) == want
		})
	}

	switch cfg.BlockSource {
	case "held":
		if h := w.Self.HeldSlot; h >= 0 && h < limit {
			it := uses.held(w, h)
			if name := borePlaceableName(w, it); name != "" {
				if lockedBlock != nil {
					*lockedBlock = name
				}
				return h
			}
		}
		if lockedBlock != nil && *lockedBlock != "" {
			want := *lockedBlock
			return bestMatch(func(_ int, it protocol.ItemInstance) bool {
				return w.ItemName(it) == want
			})
		}
		return -1
	case "netherrack", "blackstone", "basalt", "cobblestone":
		want := "minecraft:" + cfg.BlockSource
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return w.ItemName(it) == want
		})
	default: // "auto"
		if s := bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return strings.TrimPrefix(w.ItemName(it), "minecraft:") == "netherrack"
		}); s >= 0 {
			return s
		}
		return bestMatch(func(_ int, it protocol.ItemInstance) bool {
			return tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")]
		})
	}
}

func boreMainFillerSlot(w *World, cfg boreConfig, lockedBlock string) int {
	if w == nil {
		return -1
	}
	cfg = cfg.normalized()
	limit := min(36, len(w.Inventory))

	bestMatch := func(match func(it protocol.ItemInstance) bool) int {
		best, bestCount := -1, 0
		for i := 9; i < limit; i++ {
			it := w.Inventory[i]
			if it.Stack.Count == 0 || !match(it) {
				continue
			}
			if int(it.Stack.Count) > bestCount {
				best, bestCount = i, int(it.Stack.Count)
			}
		}
		return best
	}

	if cfg.CustomBlock != "" {
		want := cfg.CustomBlock
		return bestMatch(func(it protocol.ItemInstance) bool {
			return strings.ToLower(w.ItemName(it)) == want
		})
	}

	switch cfg.BlockSource {
	case "held":
		if lockedBlock == "" {
			return -1
		}
		return bestMatch(func(it protocol.ItemInstance) bool {
			return w.ItemName(it) == lockedBlock
		})
	case "netherrack", "blackstone", "basalt", "cobblestone":
		want := "minecraft:" + cfg.BlockSource
		return bestMatch(func(it protocol.ItemInstance) bool {
			return w.ItemName(it) == want
		})
	default:
		if s := bestMatch(func(it protocol.ItemInstance) bool {
			return strings.TrimPrefix(w.ItemName(it), "minecraft:") == "netherrack"
		}); s >= 0 {
			return s
		}
		return bestMatch(func(it protocol.ItemInstance) bool {
			return tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")]
		})
	}
}

func boreTopFillerSlots(w *World, uses *builderUses, cfg boreConfig, lockedBlock string, maxSlots int) []int {
	if w == nil || maxSlots <= 0 {
		return nil
	}
	cfg = cfg.normalized()
	matches := func(it protocol.ItemInstance, tier int) bool {
		if it.Stack.Count == 0 || it.Stack.NetworkID == 0 {
			return false
		}
		name := w.ItemName(it)
		short := strings.TrimPrefix(name, "minecraft:")
		if cfg.CustomBlock != "" {
			return tier == 0 && strings.ToLower(name) == cfg.CustomBlock
		}
		switch cfg.BlockSource {
		case "held":
			want := lockedBlock
			if want == "" && w.Self.HeldSlot >= 0 && w.Self.HeldSlot < min(9, len(w.Inventory)) {
				want = borePlaceableName(w, w.Inventory[w.Self.HeldSlot])
			}
			return tier == 0 && want != "" && name == want
		case "netherrack", "blackstone", "basalt", "cobblestone":
			return tier == 0 && name == "minecraft:"+cfg.BlockSource
		default:
			if tier == 0 {
				return short == "netherrack"
			}
			return tunnelPlaceBlocks[short] && short != "netherrack"
		}
	}

	var out []int
	used := make(map[int]bool)
	for tier := 0; tier < 2 && len(out) < maxSlots; tier++ {
		// Hotbar first, then main inventory.
		for _, loHi := range [2][2]int{{0, min(9, len(w.Inventory))}, {9, min(36, len(w.Inventory))}} {
			for len(out) < maxSlots {
				best, bestCount := -1, 0
				for i := loHi[0]; i < loHi[1]; i++ {
					if used[i] {
						continue
					}
					it := w.Inventory[i]
					if i < 9 && uses != nil {
						if h := uses.held(w, i); h.Stack.Count > 0 {
							it = h
						}
					}
					if matches(it, tier) && int(it.Stack.Count) > bestCount {
						best, bestCount = i, int(it.Stack.Count)
					}
				}
				if best < 0 {
					break
				}
				used[best] = true
				out = append(out, best)
			}
		}
	}
	return out
}

func (m *AutoTunnel) boreConfig() boreConfig {
	valStr := func(s *EnumSetting, def string) string {
		if s != nil && s.Value != "" {
			return s.Value
		}
		return def
	}
	valInt := func(s *IntSetting, def int) int {
		if s != nil {
			return s.Value
		}
		return def
	}
	valBool := func(s *BoolSetting, def bool) bool {
		if s != nil {
			return s.Value
		}
		return def
	}
	return boreConfig{
		Direction:    valStr(m.direction, "facing"),
		WalkMode:     valStr(m.walkMode, "auto"),
		Pace:         valStr(m.pace, "walk"),
		Slope:        valStr(m.slope, "flat"),
		Length:       valInt(m.length, 0),
		Width:        valInt(m.tunnelWidth, 3),
		Height:       valInt(m.tunnelHeight, 3),
		DigInterior:  valBool(m.digInterior, true),
		ClearLava:    valBool(m.clearLava, true),
		BuildFloor:   valBool(m.buildFloor, true),
		BuildWalls:   valBool(m.buildWalls, true),
		BuildCeiling: valBool(m.buildCeiling, true),
		BuildCorners: valBool(m.buildCorners, true),
		BlockSource:  valStr(m.blockSource, "auto"),
		CustomBlock:  m.customBlock,
		AirPlace:     valBool(m.airPlace, false),
		Reach:        valInt(m.boreReach, 5),
		Lookahead:    valInt(m.lookahead, 4),
		PlacePerTick: valInt(m.placePerTick, 8),
		PickReserve:  valInt(m.pickReserve, 30),
		StopOnDebris: valBool(m.boreStopOnDebris, false),
		MendPick:     valBool(m.mendPick, true),
	}
}

func (m *AutoTunnel) boreManual() bool {
	return m.boreMode && m.walkMode != nil && m.walkMode.Value == "manual"
}

func (m *AutoTunnel) resetBore(w *World, origin, dir miner.Pos, yaw float32) {
	m.bore.reset(w, origin, dir, yaw)
	m.hasPrevBorePos = false
}

func (m *AutoTunnel) clearBore() {
	m.bore = boreEngine{}
	m.hasPrevBorePos = false
}

func (m *AutoTunnel) boreOnTick(ctx Ctx, w *World) bool {
	if !m.boreMode || m.state != tunnelStateActive {
		return false
	}
	cfg := m.boreConfig()
	if m.drop.active {
		m.bore.lastProgressTick = m.bore.tickCount
	}
	if reason, warn := m.bore.onTick(ctx, w, cfg); reason != "" {
		m.halt(ctx, w, reason, warn)
		return true
	}
	if m.bore.statusNote != "" {
		m.statusNote = m.bore.statusNote
	}
	if cfg.WalkMode == "manual" {
		if m.minHealth != nil && w.Self.Health > 0 && int(w.Self.Health) <= m.minHealth.Value {
			m.halt(ctx, w, fmt.Sprintf("low health (%.1f <= %d)", w.Self.Health, m.minHealth.Value), true)
			return true
		}
		m.syncWorldState(w)
		return true
	}
	if m.checkEmergencyTick(ctx, w) {
		return true
	}
	m.syncWorldState(w)
	return true
}

func boreSelfFluidHazard(w *World, feet miner.Pos) string {
	if w == nil {
		return ""
	}
	for _, c := range [2]miner.Pos{feet, tunnelAbove(feet, 1)} {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		b := strings.TrimPrefix(name, "minecraft:")
		if isLava(name) {
			return fmt.Sprintf("lava at (%d,%d,%d)", c.X, c.Y, c.Z)
		}
		if b == "fire" || b == "soul_fire" {
			return fmt.Sprintf("%s at (%d,%d,%d)", b, c.X, c.Y, c.Z)
		}
	}
	return ""
}

func (m *AutoTunnel) boreOnClientPacket(ctx Ctx, w *World, p *packet.PlayerAuthInput) (packet.Packet, bool, bool) {
	if !m.boreMode {
		return nil, false, false
	}
	cfg := m.boreConfig()
	if cfg.WalkMode == "manual" && m.state == tunnelStateActive {
		m.releasePuppet(ctx, w)
		m.restoreBorrowedSlot(ctx, w)
		if m.breaker.flushAbort(p) {
			m.syncWorldState(w)
			return p, false, true
		}
		if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
			if m.breaker.active {
				m.breaker.abort()
				m.breaker.flushAbort(p)
			}
			m.bore.lastProgressTick = m.bore.tickCount
			m.syncWorldState(w)
			return p, false, true
		}
		var vel mgl32.Vec2
		if m.hasPrevBorePos {
			vel = mgl32.Vec2{p.Position[0] - m.prevBorePos[0], p.Position[2] - m.prevBorePos[2]}
		}
		m.prevBorePos = p.Position
		m.hasPrevBorePos = true

		reason, warn := m.bore.step(
			ctx, w, p, cfg,
			&m.breaker, &m.breakSlot, &m.breakTool, &m.breakBlockName, &m.blocksDug,
			nil, p.Yaw, vel, w.Self.OnGround,
		)
		m.dir = m.bore.dir
		m.advanced = m.bore.advanceCount()
		if m.bore.statusNote != "" {
			m.statusNote = m.bore.statusNote
		}
		m.lastProgressTick = m.tickCount
		if reason != "" {
			m.halt(ctx, w, reason, warn)
			return p, false, true
		}
		m.syncWorldState(w)
		return p, false, true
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

	if m.state != tunnelStateActive {
		m.onAuthInput(ctx, w, &q)
		if m.state == tunnelStateHalted || !m.pup.engaged {
			return &q, false, true
		}
		g := m.buildPuppetGoal(w)
		q.Position = p.Position
		res := m.pup.apply(ctx, w, &q, g)
		if m.pup.failed != "" {
			m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
		}
		return res, false, true
	}

	m.restoreBorrowedSlot(ctx, w)
	feet := posFromVec3(m.pup.body.feet)
	m.breadcrumbs.Push(feet)
	m.markWalked(feet)

	if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
		if m.breaker.active {
			m.breaker.abort()
			m.breaker.flushAbort(&q)
		}
		m.walking = false
		m.lastProgressTick = m.tickCount
		m.bore.lastProgressTick = m.bore.tickCount
		m.syncWorldState(w)
		return &q, false, true
	}

	if m.checkEmergencyTick(ctx, w) {
		return &q, false, true
	}
	if hz := boreSelfFluidHazard(w, feet); hz != "" {
		m.startEmergencyRetreat(ctx, w, hz)
		return &q, false, true
	}
	if mob, ok := m.nearbyHostile(w); ok {
		m.startEmergencyRetreat(ctx, w, "hostile mob nearby: "+strings.TrimPrefix(mob.Type, "minecraft:"))
		return &q, false, true
	}
	if m.scanDebrisOpt(ctx, w, feet, cfg.StopOnDebris) {
		return &q, false, true
	}
	if m.drop.active || (w.FreeSlots() <= 1 && m.dropCooldown == 0) {
		if m.stepDrop(ctx, w) {
			m.bore.lastProgressTick = m.bore.tickCount
			g := m.buildPuppetGoal(w)
			q.Position = p.Position
			res := m.pup.apply(ctx, w, &q, g)
			if m.pup.failed != "" {
				m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
			}
			return res, false, true
		}
		if w.FreeSlots() == 0 {
			m.halt(ctx, w, "inventory full (nothing left to drop)", true)
			return &q, false, true
		}
	}

	vel := mgl32.Vec2{m.pup.body.vel[0], m.pup.body.vel[2]}
	reason, warn := m.bore.step(
		ctx, w, &q, cfg,
		&m.breaker, &m.breakSlot, &m.breakTool, &m.breakBlockName, &m.blocksDug,
		func(pos miner.Pos) { m.pushTrail(pos) }, m.pup.yaw, vel, m.pup.body.onGround,
	)
	m.dir = m.bore.dir
	m.advanced = m.bore.advanceCount()
	if m.bore.statusNote != "" {
		m.statusNote = m.bore.statusNote
	}
	m.lastProgressTick = m.tickCount
	if reason != "" {
		m.halt(ctx, w, reason, warn)
		return &q, false, true
	}
	m.syncWorldState(w)

	g := m.borePuppetGoal(w)
	q.Position = p.Position
	res := m.pup.apply(ctx, w, &q, g)
	if m.pup.failed != "" {
		m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
	}
	return res, false, true
}

func (m *AutoTunnel) borePuppetGoal(_ *World) puppetGoal {
	if m.drop.active {
		return puppetGoal{look: protocol.Option(m.dropLook())}
	}
	bg := m.bore.moveGoal()
	g := puppetGoal{
		active:     bg.Active,
		target:     bg.Target,
		stop:       bg.Stop,
		jump:       bg.Jump,
		sprint:     bg.Sprint,
		sprintJump: bg.SprintJump,
	}
	if bg.HasLook {
		g.look = protocol.Option(bg.Look)
	}
	return g
}
