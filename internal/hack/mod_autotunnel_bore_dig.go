package hack

import (
	"fmt"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Which cell of the bore is placed or dug next.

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
		if e.places.busy(bp) {
			return
		}
		if e.places.skipped(bp, e.tickCount) {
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
			if e.places.skipped(protocol.BlockPos{pos.X, pos.Y, pos.Z}, e.tickCount) {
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
			e.statusNote = fmt.Sprintf("clearing %s at %d %d %d", plainName(short), pos.X, pos.Y, pos.Z)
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
		return e.places.busy(protocol.BlockPos{pos.X, pos.Y, pos.Z})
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
					return fmt.Sprintf("%s ahead at %d %d %d (Clear Lava is off)", plainName(name), pos.X, pos.Y, pos.Z), true, false
				}
				continue
			}
			if cls == miner.Unbreakable {
				return fmt.Sprintf("unbreakable %s in interior at %d %d %d", plainName(name), pos.X, pos.Y, pos.Z), true, false
			}
			short := strings.TrimPrefix(name, "minecraft:")
			if !tunnelBreakable(cls) && short != "magma" && short != "magma_block" {
				return fmt.Sprintf("blocked by %s at %d %d %d", plainName(short), pos.X, pos.Y, pos.Z), true, false
			}
			if lavaTouches(w, pos) {
				if !cfg.ClearLava && df == e.curSlice+1 && cfg.WalkMode == "auto" {
					return fmt.Sprintf("lava next to %d %d %d (Clear Lava is off)", pos.X, pos.Y, pos.Z), true, false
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
				e.statusNote = fmt.Sprintf("selecting tool for %s at %d %d %d", plainName(short), pos.X, pos.Y, pos.Z)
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
				return fmt.Sprintf("%s can't be broken", short), true, false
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
			e.statusNote = fmt.Sprintf("digging %s at %d %d %d", plainName(short), pos.X, pos.Y, pos.Z)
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
		return e.places.busy(protocol.BlockPos{pos.X, pos.Y, pos.Z})
	}
	solidAt := func(pos miner.Pos) bool {
		if e.carved[pos] {
			return true
		}
		if e.places.skipped(protocol.BlockPos{pos.X, pos.Y, pos.Z}, e.tickCount) {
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
