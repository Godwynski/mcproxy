package hack

import (
	"fmt"
	"strings"

	"mcproxy/internal/miner"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// boreLeg describes a single directional segment of a multi-leg target route.
type boreLeg struct {
	dir    miner.Pos
	slope  string // "flat", "up", "down"
	length int
}

// borePlanLegs decomposes (to - from) into contiguous 3x3 bore legs.
// Flat routes (or omitted Y) use up to one 45-degree diagonal leg followed by a cardinal leg.
// Sloped routes split elevation changes across cardinal X and Z steps (requiring |dy| <= |dx|+|dz|).
func borePlanLegs(from, to miner.Pos, hasY bool) ([]boreLeg, string, error) {
	dx := int(to.X - from.X)
	dz := int(to.Z - from.Z)
	dy := 0
	if hasY {
		dy = int(to.Y - from.Y)
	}
	if dx == 0 && dz == 0 {
		if dy == 0 {
			return nil, "flat", nil
		}
		return nil, "", fmt.Errorf("vertical-only target requires horizontal distance >= %d", absInt(dy))
	}

	sx := signInt32(dx)
	sz := signInt32(dz)
	ax := absInt(dx)
	az := absInt(dz)

	if !hasY || dy == 0 {
		var legs []boreLeg
		diag := min(ax, az)
		if diag > 0 {
			legs = append(legs, boreLeg{
				dir:    miner.Pos{X: sx, Z: sz},
				slope:  "flat",
				length: diag,
			})
		}
		if remX := ax - diag; remX > 0 {
			legs = append(legs, boreLeg{
				dir:    miner.Pos{X: sx},
				slope:  "flat",
				length: remX,
			})
		} else if remZ := az - diag; remZ > 0 {
			legs = append(legs, boreLeg{
				dir:    miner.Pos{Z: sz},
				slope:  "flat",
				length: remZ,
			})
		}
		return legs, "flat", nil
	}

	horiz := ax + az
	needSlope := absInt(dy)
	if needSlope > horiz {
		return nil, "", fmt.Errorf("slope too steep (|dy|=%d exceeds |dx|+|dz|=%d)", needSlope, horiz)
	}
	slopeStr := "up"
	if dy < 0 {
		slopeStr = "down"
	}

	var legs []boreLeg
	remSlope := needSlope
	addAxisLegs := func(dir miner.Pos, dist int) {
		if dist <= 0 {
			return
		}
		if remSlope > 0 {
			sloped := min(dist, remSlope)
			legs = append(legs, boreLeg{dir: dir, slope: slopeStr, length: sloped})
			remSlope -= sloped
			dist -= sloped
		}
		if dist > 0 {
			legs = append(legs, boreLeg{dir: dir, slope: "flat", length: dist})
		}
	}
	addAxisLegs(miner.Pos{X: sx}, ax)
	addAxisLegs(miner.Pos{Z: sz}, az)
	return legs, legs[0].slope, nil
}

func signInt32(v int) int32 {
	if v > 0 {
		return 1
	}
	if v < 0 {
		return -1
	}
	return 0
}

// boreMainPickaxeSlot returns a main-inventory slot (9..35) holding a pickaxe with >= minDurability.
func boreMainPickaxeSlot(w *World, minDurability int) int {
	if slot, ok := minerPickIn(w, 9, 36, false, false, minDurability); ok {
		return slot
	}
	return -1
}

// boreIsXPOre reports blocks around the bore shell that drop XP without needing Silk Touch.
func boreIsXPOre(name string) bool {
	short := strings.TrimPrefix(name, "minecraft:")
	return short == "quartz_ore" || short == "nether_quartz_ore" || short == "nether_gold_ore"
}

// borePickWantsXP reports whether hotbar slot holds a damaged Mending pickaxe without Silk Touch
// (Silk Touch drops quartz ore as a block instead of XP orbs).
func borePickWantsXP(w *World, slot int) bool {
	if w == nil || slot < 0 || slot >= 9 {
		return false
	}
	it := w.Inventory[slot]
	if toolRank(w.ItemName(it), "pickaxe") <= 0 {
		return false
	}
	ench := itemEnchants(it)
	if ench[enchantMending] <= 0 || ench[enchantSilkTouch] > 0 {
		return false
	}
	left, maxDur, ok := itemDurabilityLeft(w, it)
	if ok {
		return left < maxDur && left > 2
	}
	return itemDamage(it) > 0
}

// boreMendingPickSlot picks the hotbar slot containing a damaged non-Silk Mending pickaxe,
// preferring the currently held pickaxe or the one with the most damage needing repair.
func boreMendingPickSlot(w *World) int {
	if w == nil {
		return -1
	}
	if borePickWantsXP(w, w.Self.HeldSlot) {
		return w.Self.HeldSlot
	}
	best, bestDmg := -1, 0
	for s := 0; s < 9; s++ {
		if !borePickWantsXP(w, s) {
			continue
		}
		if dmg := itemDamage(w.Inventory[s]); best < 0 || dmg > bestDmg {
			best, bestDmg = s, dmg
		}
	}
	return best
}

// tryMendPickaxe harvests safe adjacent XP ore (quartz / nether gold) in side walls or ceiling
// when the player has a damaged non-Silk-Touch Mending pickaxe. collectPlacements reseals any
// exposed shell cell on subsequent ticks.
func (e *boreEngine) tryMendPickaxe(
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
	if !cfg.MendPick || breaker == nil || w == nil || len(e.inFlight) > 0 {
		return false
	}
	pickSlot := boreMendingPickSlot(w)
	if pickSlot < 0 {
		return false
	}
	slope := boreSlopeStep(e.activeSlope(cfg))
	effH := boreEffectiveHeight(cfg)
	for df := e.curSlice; df <= min(maxSlice, e.curSlice+2); df++ {
		so := boreSliceOrigin(e.origin, df, slope)
		// Only inspect walls and ceiling — never break the floor beneath the tunnel.
		shell := boreShellCells(so, e.dir, df, cfg.Width, effH, false, true, true, true)
		for _, pos := range shell {
			if prev, broken := e.recentlyBroken[pos]; broken && e.tickCount < prev+boreBrokenHoldTicks {
				continue
			}
			name, ok := w.Block(pos.X, pos.Y, pos.Z)
			if !ok || !boreIsXPOre(name) {
				continue
			}
			if lavaTouches(w, pos) {
				continue
			}
			bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
			if blockCenterDist(eye, bpos) > maxBlockReach {
				continue
			}
			if w.Self.HeldSlot != pickSlot {
				boreEquipSlot(ctx, w, pickSlot)
				e.swapSettle = 1
				e.statusNote = "equipping Mending pickaxe for quartz XP"
				if cfg.WalkMode == "auto" {
					e.goal = boreMoveGoal{
						Active:  false,
						HasLook: true,
						Look:    mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5},
					}
				}
				return true
			}
			held := w.HeldItem()
			ticks, known := breakTicksFor(w, name, held)
			if !known {
				continue
			}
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
				*breakBlockName = strings.TrimPrefix(name, "minecraft:")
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
			e.statusNote = fmt.Sprintf("mending pick on %s at (%d,%d,%d)", strings.TrimPrefix(name, "minecraft:"), pos.X, pos.Y, pos.Z)
			if cfg.WalkMode == "auto" {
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
