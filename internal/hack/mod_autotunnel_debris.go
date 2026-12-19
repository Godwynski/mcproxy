package hack

import (
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	debrisColumnMax       = 5   // debris up to this far above the feet is dug out from below (4.5-block reach)
	tunnelHomePickReserve = 2   // the walk home may dig with the pickaxe reserve, but never breaks the pickaxe
	debrisRetryTicks      = 600 // an unreachable debris is tried again after 30 s
	debrisPlugMaxLava     = 3   // more lava than this near a debris: skip it instead of plugging
	debrisPlugRadius      = 3
	tunnelLavaCrowdRadius = 4
	tunnelLavaCrowdMax    = 6 // more lava than this around a step: the area is too risky
	tunnelLavaOverhead    = 5 // no lava this many blocks above the head (never right under a lava pool)
	tunnelDropRetryTicks  = 100
	debrisConfirmTicks    = 16  // 0.8s wait for server UpdateBlock confirming Ancient Debris broke
	debrisConfirmMaxRetry = 3   // re-mine Ancient Debris if server rejected the break
	debrisNoDropTicks     = 40  // 2.0s with no Ancient Debris item in sight: the break dropped nothing
	debrisForceDropTicks  = 40  // 2.0s still on the ground: our inventory view may be stale, throw junk
	debrisPickupMaxTicks  = 200 // 10s still on the ground (or not back in place): halt, never leave it
	debrisWiggleTicks     = 30  // 1.5s not picked up yet: circle around the spot
	debrisWiggleEvery     = 5   // ticks per circling point
	debrisItemRadius      = 4   // dropped item counts as ours this close to the broken block
)

type tunnelDebrisConfirm struct {
	active      bool
	pos         miner.Pos
	shell       bool
	waitTicks   int
	retries     int
	startPicked int
}

// tunnelDebrisPickup holds the tunnel until the dropped Ancient Debris is in our inventory. Only a
// TakeItemActor to us counts: pickups send no InventorySlot, so the inventory count can't be trusted.
type tunnelDebrisPickup struct {
	active      bool
	pos         miner.Pos // the broken block
	home        miner.Pos // feet cell when it broke; we come back here before tunneling on
	startPicked int
	waitTicks   int
	seen        bool // the item entity showed up near pos
	done        bool // picked up, or gone / never dropped
	dropped     bool // already threw junk once to make room
}

// tunnelJunk is what fills the inventory while tunneling in the Nether and may be thrown away.
var tunnelJunk = setOf("netherrack", "blackstone", "basalt", "smooth_basalt", "soul_soil", "soul_sand", "gravel", "quartz") // quartz: Mending XP is the point, not the item

// tunnelBlock reads the world, except that lava approved for plugging reads as a wall that is never
// dug: it is filled before the block next to it is broken (see plugNextTo).
func (m *AutoTunnel) tunnelBlock(w *World, p miner.Pos) (string, bool) {
	return m.overlay(m.liveBlock(w))(p.X, p.Y, p.Z)
}

// coveredTunnelShell requires a solid ceiling, floor and walls around the two
// body cells. Only the opening into the tunnel the player came from is allowed.
func (m *AutoTunnel) coveredTunnelShell(w *World, feet miner.Pos, entrances ...miner.Pos) string {
	check := func(p miner.Pos, wall bool) string {
		if wall && m.walked[p] { // our own branch next door, not a cave
			return ""
		}
		name, known := m.tunnelBlock(w, p)
		if !known {
			return fmt.Sprintf("unloaded tunnel boundary at (%d,%d,%d)", p.X, p.Y, p.Z)
		}
		if !tunnelSupports(miner.Classify(name)) {
			return fmt.Sprintf("uncovered tunnel boundary (%s) at (%d,%d,%d)",
				strings.TrimPrefix(name, "minecraft:"), p.X, p.Y, p.Z)
		}
		return ""
	}
	for _, y := range []int32{-1, 2} {
		if reason := check(tunnelAbove(feet, y), y > 0); reason != "" {
			return reason
		}
	}
	for _, dir := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		side := tunnelAdd(feet, dir)
		if slices.Contains(entrances, side) {
			continue
		}
		if reason := check(side, true); reason != "" {
			return reason
		}
		if reason := check(tunnelAbove(side, 1), true); reason != "" {
			return reason
		}
	}
	return ""
}

func isLava(name string) bool { return miner.Classify(name) == miner.Lava }

// lavaTouches reads the real world (no plug overlay): breaking pos would open it onto lava.
func lavaTouches(w *World, pos miner.Pos) bool {
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := tunnelAdd(pos, d)
		if name, ok := w.Block(nb.X, nb.Y, nb.Z); ok && isLava(name) {
			return true
		}
	}
	return false
}

// countLava counts indexed lava not approved for plugging within r blocks sideways and dyMin..dyMax of p.
func countLava(idx map[[2]int32][]int32, plug map[miner.Pos]miner.Pos, p miner.Pos, r, dyMin, dyMax int32) int {
	n := 0
	for x := p.X - r; x <= p.X+r; x++ {
		for z := p.Z - r; z <= p.Z+r; z++ {
			for _, y := range idx[[2]int32{x, z}] {
				if _, ok := plug[miner.Pos{X: x, Y: y, Z: z}]; !ok && y >= p.Y+dyMin && y <= p.Y+dyMax {
					n++
				}
			}
		}
	}
	return n
}

// lavaAround counts lava not approved for plugging within r blocks sideways and dyMin..dyMax of p.
func (m *AutoTunnel) lavaAround(w *World, p miner.Pos, r, dyMin, dyMax int32) int {
	n := 0
	count := func(l miner.Pos) {
		if _, plug := m.plugOK[l]; !plug {
			n++
		}
	}
	if m.lavaIdxOn {
		return countLava(m.lavaIdx, m.plugOK, p, r, dyMin, dyMax)
	}
	for x := p.X - r; x <= p.X+r; x++ {
		for z := p.Z - r; z <= p.Z+r; z++ {
			for y := p.Y + dyMin; y <= p.Y+dyMax; y++ {
				if name, ok := w.Block(x, y, z); ok && isLava(name) {
					count(miner.Pos{X: x, Y: y, Z: z})
				}
			}
		}
	}
	return n
}

func isQuartzOre(w *World, p miner.Pos) bool {
	name, ok := w.Block(p.X, p.Y, p.Z)
	return ok && strings.TrimPrefix(name, "minecraft:") == "quartz_ore"
}

// pickWantsXP reports a held damaged Mending tool, which quartz ore XP repairs.
func pickWantsXP(w *World) bool {
	held := w.HeldItem()
	return itemEnchants(held)[enchantMending] > 0 && itemDamage(held) > 0
}

func isAncientDebris(w *World, p miner.Pos) bool {
	name, ok := w.Block(p.X, p.Y, p.Z)
	return ok && strings.TrimPrefix(name, "minecraft:") == "ancient_debris"
}

// shellDigSafe reports whether pos, a block around our body or in the column above our head, can be
// opened without exposing lava, a cave, a falling block or an unsupported pit: every neighbour must be
// solid except our own tunnel (body, the cell behind us, walked cells, the column cell under it).
func (m *AutoTunnel) shellDigSafe(w *World, feet, back, pos miner.Pos) bool {
	if lavaTouches(w, pos) || m.checkDigSafety(w, pos) != "" {
		return false
	}
	inColumn := pos.X == feet.X && pos.Z == feet.Z && pos.Y > feet.Y+1
	allowedOpen := [4]miner.Pos{feet, tunnelAbove(feet, 1), back, tunnelAbove(back, 1)}
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := tunnelAdd(pos, d)
		if slices.Contains(allowedOpen[:], nb) || m.walked[nb] || (inColumn && d.Y == -1) {
			continue
		}
		name, ok := w.Block(nb.X, nb.Y, nb.Z)
		if !ok || !tunnelSupports(miner.Classify(name)) {
			return false
		}
	}
	return true
}

// columnDig returns the next block to dig in the column above our head (feet+2 .. feet+debrisColumnMax)
// toward the lowest Ancient Debris in it, provided every block up to that debris can be opened safely.
func (m *AutoTunnel) columnDig(w *World, feet, back miner.Pos) (miner.Pos, bool) {
	top := int32(0)
	for dy := int32(2); dy <= debrisColumnMax && top == 0; dy++ {
		if isAncientDebris(w, tunnelAbove(feet, dy)) {
			top = dy
		}
	}
	if top == 0 {
		return miner.Pos{}, false
	}
	var dig miner.Pos
	found := false
	for dy := int32(2); dy <= top; dy++ {
		p := tunnelAbove(feet, dy)
		if name, ok := w.Block(p.X, p.Y, p.Z); ok && tunnelClear(miner.Classify(name)) {
			continue // already dug out
		}
		if !m.shellDigSafe(w, feet, back, p) {
			return miner.Pos{}, false
		}
		if !found {
			dig, found = p, true
		}
	}
	return dig, found
}

// tryDigShellDebris mines safe Ancient Debris around the body: the floor right behind us (back-1, so we
// stand on solid ground while mining it), side walls, and the column above our head (ceiling first,
// netherrack under higher debris dug out so the drop falls to our feet).
func (m *AutoTunnel) tryDigShellDebris(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	back := feet
	if m.lastDir != (miner.Pos{}) {
		back = tunnelAdd(feet, miner.Pos{X: -m.lastDir.X, Z: -m.lastDir.Z})
	}
	candidates := make([]miner.Pos, 0, 9)
	// 1. Floor behind us (we already stepped off it, so mining it never drops us; the cell must be open,
	// or the drop would be sealed in).
	if back != feet && minerCellClear(w, back) {
		candidates = append(candidates, tunnelAbove(back, -1))
	}
	// 2. Side walls at feet & head height (skip the next route step's body cells).
	var nextFeet, nextHead miner.Pos
	if len(m.route) > 0 {
		nextFeet = m.route[0].Feet
		nextHead = tunnelAbove(nextFeet, 1)
	}
	for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		side := tunnelAdd(feet, d)
		if side != nextFeet && side != back {
			candidates = append(candidates, tunnelAbove(side, 1), side)
		}
	}
	// Mending pickaxe: quartz ore around the body is free durability (2-5 XP = 4-10 points, costs <= 1).
	xp := pickWantsXP(w)
	if xp {
		candidates = append(candidates, tunnelAbove(feet, 2))
	}
	dig, found := miner.Pos{}, false
	for _, pos := range candidates {
		if pos != nextFeet && pos != nextHead && (isAncientDebris(w, pos) || xp && isQuartzOre(w, pos)) && m.shellDigSafe(w, feet, back, pos) {
			dig, found = pos, true
			break
		}
	}
	if !found {
		dig, found = m.columnDig(w, feet, back)
	}
	if !found || blockCenterDist(p.Position, protocol.BlockPos{dig.X, dig.Y, dig.Z}) > maxBlockReach {
		return false
	}
	name, _ := w.Block(dig.X, dig.Y, dig.Z)
	m.walking = false
	m.shellDebris = true
	m.statusNote = fmt.Sprintf("digging to Ancient Debris at (%d,%d,%d)", dig.X, dig.Y, dig.Z)
	m.startBreakCell(ctx, w, p, dig, name)
	m.syncWorldState(w)
	return true
}

// stepDebrisConfirm waits for server UpdateBlock confirming an Ancient Debris break landed, retrying
// up to debrisConfirmMaxRetry times if the block is still there.
func (m *AutoTunnel) stepDebrisConfirm(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if !m.debrisConfirm.active {
		return false
	}
	m.walking = false
	m.lastProgressTick = m.tickCount
	dc := &m.debrisConfirm
	name, ok := w.Block(dc.pos.X, dc.pos.Y, dc.pos.Z)
	cls := miner.Classify(name)
	if ok && tunnelClear(cls) {
		pos, startPick := dc.pos, dc.startPicked
		m.debrisConfirm = tunnelDebrisConfirm{}
		m.beginDebrisPickup(ctx, w, pos, startPick)
		m.syncWorldState(w)
		return true
	}
	dc.waitTicks++
	if dc.waitTicks < debrisConfirmTicks {
		m.syncWorldState(w)
		return true
	}
	if ok && strings.TrimPrefix(name, "minecraft:") == "ancient_debris" && dc.retries < debrisConfirmMaxRetry {
		dc.retries++
		dc.active = false
		dc.waitTicks = 0
		m.shellDebris = dc.shell
		m.startBreakCell(ctx, w, p, dc.pos, name)
		m.syncWorldState(w)
		return true
	}
	m.debrisConfirm = tunnelDebrisConfirm{}
	return false
}

// beginDebrisPickup counts a confirmed Ancient Debris break and holds the tunnel until it is picked up.
func (m *AutoTunnel) beginDebrisPickup(ctx Ctx, w *World, pos miner.Pos, startPicked int) {
	m.debrisMined++
	home := selfFeetPos(w)
	// Debris dug as part of the next route step: that step is open now, so wait in it.
	if len(m.route) > 0 && m.route[0].Planned && (pos == m.route[0].Feet || pos == tunnelAbove(m.route[0].Feet, 1)) {
		home = m.route[0].Feet
	}
	m.debrisPickup = tunnelDebrisPickup{active: true, pos: pos, home: home, startPicked: startPicked}
	slog.Info("autotunnel: Ancient Debris mined", "debris", pos, "run_total", m.debrisMined)
	m.statusNote = fmt.Sprintf("picking up Ancient Debris (%d mined)", m.debrisMined)
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§dAutoTunnel:§r Ancient Debris mined at (%d, %d, %d), %d this run.", pos.X, pos.Y, pos.Z, m.debrisMined))
	}
}

// debrisItem returns the dropped Ancient Debris item nearest the broken block at pos. Other items
// (junk we threw behind us, netherrack drops) are ignored so we never walk off after them.
func debrisItem(w *World, pos miner.Pos) (*Entity, bool) {
	c := mgl32.Vec3{float32(pos.X) + 0.5, float32(pos.Y) + 0.5, float32(pos.Z) + 0.5}
	var best *Entity
	bestDist := float32(debrisItemRadius)
	for _, e := range w.Entities {
		if !e.IsItem() || e.ItemName != "minecraft:ancient_debris" {
			continue
		}
		d := e.Pos.Sub(c)
		if d[1] < 0 { // a drop from the column above our head falls down it to our feet
			d[1] = min(0, d[1]+debrisColumnMax)
		}
		if l := d.Len(); l < bestDist {
			best, bestDist = e, l
		}
	}
	return best, best != nil
}

// debrisStandable reports whether we may step from feet into the next-door cell to pick up an item
// resting there: same level, one down (a floor hole; we jump back out) or one up (we jump in).
func debrisStandable(w *World, feet, cell miner.Pos) bool {
	if abs32(cell.X-feet.X)+abs32(cell.Z-feet.Z) != 1 || abs32(cell.Y-feet.Y) > 1 {
		return false
	}
	if name, ok := w.Block(cell.X, cell.Y-1, cell.Z); !ok || !tunnelSupports(miner.Classify(name)) {
		return false
	}
	open := func(x, y, z int32) bool {
		name, ok := w.Block(x, y, z)
		return ok && tunnelClear(miner.Classify(name)) && !isLava(name)
	}
	for y := cell.Y; y <= max(feet.Y, cell.Y)+1; y++ {
		if !open(cell.X, y, cell.Z) {
			return false
		}
	}
	return cell.Y <= feet.Y || open(feet.X, feet.Y+2, feet.Z) // room to jump
}

// wiggle circles around t inside the cell once the item has waited debrisWiggleTicks, so a drop at an
// odd spot (a corner, a ledge) still ends up inside the pickup range.
func (dp tunnelDebrisPickup) wiggle(t mgl32.Vec2, cell miner.Pos, reach float32) mgl32.Vec2 {
	if dp.done || dp.waitTicks < debrisWiggleTicks {
		return t
	}
	o := [4]mgl32.Vec2{{0.3, 0}, {0, 0.3}, {-0.3, 0}, {0, -0.3}}[(dp.waitTicks/debrisWiggleEvery)%4]
	cx, cz := float32(cell.X)+0.5, float32(cell.Z)+0.5
	return mgl32.Vec2{max(cx-reach, min(cx+reach, t[0]+o[0])), max(cz-reach, min(cz+reach, t[1]+o[1]))}
}

// debrisPickupGoal walks onto the dropped Ancient Debris (or the broken block) when it is safe to
// step there, else leans to the edge of our cell so the item is inside the pickup range. Once it is
// collected, it walks (and jumps) back to the cell we stood in when the debris broke.
func (m *AutoTunnel) debrisPickupGoal(w *World) (puppetGoal, bool) {
	if !m.debrisPickup.active || w == nil {
		return puppetGoal{}, false
	}
	dp := m.debrisPickup
	if dp.done {
		home := mgl32.Vec2{float32(dp.home.X) + 0.5, float32(dp.home.Z) + 0.5}
		return puppetGoal{active: true, target: home, stop: true, jump: true}, true
	}
	tx, tz, ty := float32(dp.pos.X)+0.5, float32(dp.pos.Z)+0.5, dp.pos.Y
	if e, ok := debrisItem(w, dp.pos); ok {
		tx, tz, ty = e.Pos[0], e.Pos[2], posFromVec3(e.Pos).Y
	}
	feet := selfFeetPos(w)
	cell := miner.Pos{X: int32(math.Floor(float64(tx))), Y: ty, Z: int32(math.Floor(float64(tz)))}
	if cell.X == feet.X && cell.Z == feet.Z {
		return puppetGoal{active: true, target: dp.wiggle(mgl32.Vec2{tx, tz}, feet, 0.3), stop: true}, true
	}
	if debrisStandable(w, feet, cell) {
		// The cell centre, not the item: an item at the edge of a floor hole would leave us standing on
		// the rim above it, out of pickup range.
		c := mgl32.Vec2{float32(cell.X) + 0.5, float32(cell.Z) + 0.5}
		return puppetGoal{active: true, target: dp.wiggle(c, cell, 0.3), stop: true, jump: cell.Y > feet.Y}, true
	}
	// Cannot step there (head-height debris resting on a solid block, a 1-high side-wall pocket):
	// lean to the closest edge of our cell so the item is within the ~1-block pickup range.
	cx, cz := float32(feet.X)+0.5, float32(feet.Z)+0.5
	dx := max(float32(-0.45), min(float32(0.45), tx-cx))
	dz := max(float32(-0.45), min(float32(0.45), tz-cz))
	return puppetGoal{active: true, target: dp.wiggle(mgl32.Vec2{cx + dx, cz + dz}, feet, 0.45), stop: true}, true
}

// stepDebrisPickup holds the tunnel until the dropped Ancient Debris is picked up (or is gone, or
// never dropped) and we are back where we stood. If it stays on the ground it halts rather than
// walking away from it.
func (m *AutoTunnel) stepDebrisPickup(ctx Ctx, w *World) bool {
	if !m.debrisPickup.active {
		return false
	}
	m.walking = false
	m.lastProgressTick = m.tickCount
	dp := &m.debrisPickup
	dp.waitTicks++
	_, onGround := debrisItem(w, dp.pos)
	if !dp.done {
		dp.seen = dp.seen || onGround
		switch {
		case w.PickedUp["minecraft:ancient_debris"] > dp.startPicked:
			dp.done = true
			slog.Info("autotunnel: Ancient Debris picked up", "debris", dp.pos, "ticks", dp.waitTicks)
		case dp.seen && !onGround: // despawned, burned, or another player took it
			dp.done = true
			slog.Info("autotunnel: Ancient Debris item gone without a pickup", "debris", dp.pos, "ticks", dp.waitTicks)
		case !dp.seen && dp.waitTicks >= debrisNoDropTicks: // the break dropped nothing we can see
			dp.done = true
			slog.Info("autotunnel: Ancient Debris dropped no item", "debris", dp.pos)
		}
	}
	if dp.done && selfFeetPos(w) == dp.home {
		hole, home := dp.pos, dp.home
		m.debrisPickup = tunnelDebrisPickup{}
		// Floor debris left a hole in the tunnel floor: fill it back so the way home and later routes
		// can walk over it.
		if hole.Y == home.Y-1 && adjacentHorizontal(tunnelAbove(hole, 1), home) {
			if name, ok := w.Block(hole.X, hole.Y, hole.Z); ok && tunnelClear(miner.Classify(name)) && !lavaTouches(w, hole) {
				m.beginBridge(ctx, w, home, miner.Pos{X: hole.X - home.X, Z: hole.Z - home.Z}, hole)
				return m.bridge.active
			}
		}
		return false
	}
	if dp.waitTicks >= debrisPickupMaxTicks {
		pos := dp.pos
		why := "not picked up"
		if dp.done {
			why = "picked up, but could not get back into the tunnel"
		}
		m.halt(ctx, w, fmt.Sprintf("Ancient Debris at (%d,%d,%d) %s", pos.X, pos.Y, pos.Z, why), true)
		return true
	}
	// No room for it: throw a junk stack once. FreeSlots can be stale (pickups send no InventorySlot),
	// so also do it when the item has been sitting here a while.
	if !dp.done && onGround && !dp.dropped && m.dropCooldown == 0 && !tunnelHasPartialStack(w, "ancient_debris") &&
		(w.FreeSlots() == 0 || dp.waitTicks >= debrisForceDropTicks) {
		if m.stepDrop(ctx, w) {
			dp.dropped = true
			return true
		}
	}
	m.syncWorldState(w)
	return true
}

// debrisPlugs decides whether the debris block g may be mined. A little still lava right beside it is
// plugged with a block first; anything more, lava over or under it, or lava higher up skips the debris.
func debrisPlugs(w *World, g miner.Pos) (plugs []miner.Pos, why string) {
	plugs, why = lavaPlugsAround(w, g)
	if len(plugs) > 0 && tunnelAnyBridgeSlot(w) < 0 {
		return nil, "no block in inventory to block its lava"
	}
	return plugs, why
}

// lavaPlugsAround decides whether the block g (a valuable ore) may be mined despite lava nearby. It
// returns the still lava right beside g (level with it or one up) that must be plugged first, or why
// g must be skipped: lava over or under it, flowing lava beside it, or more than debrisPlugMaxLava.
func lavaPlugsAround(w *World, g miner.Pos) (plugs []miner.Pos, why string) {
	count := 0
	for x := g.X - debrisPlugRadius; x <= g.X+debrisPlugRadius; x++ {
		for z := g.Z - debrisPlugRadius; z <= g.Z+debrisPlugRadius; z++ {
			for y := g.Y - 2; y <= g.Y+tunnelLavaOverhead+1; y++ {
				name, ok := w.Block(x, y, z)
				if !ok || !isLava(name) {
					continue
				}
				if y >= g.Y+2 || (x == g.X && z == g.Z && y == g.Y+1) {
					return nil, "lava above it"
				}
				if x == g.X && z == g.Z && y == g.Y-1 {
					return nil, "lava under it"
				}
				if count++; count > debrisPlugMaxLava {
					return nil, "too much lava around it"
				}
				if (y == g.Y || y == g.Y+1) && abs32(x-g.X)+abs32(z-g.Z) == 1 {
					if strings.TrimPrefix(name, "minecraft:") != "lava" {
						return nil, "flowing lava next to it"
					}
					plugs = append(plugs, miner.Pos{X: x, Y: y, Z: z})
				}
			}
		}
	}
	return plugs, ""
}

// tunnelAnyBridgeSlot returns a hotbar slot (0..8) with a lava-plugging/bridging block if present,
// otherwise the largest matching stack in main inventory (9..35), or -1 if none exists.
func tunnelAnyBridgeSlot(w *World) int {
	if s := tunnelBridgeSlot(w); s >= 0 {
		return s
	}
	if w == nil {
		return -1
	}
	best, bestN := -1, 0
	for i := 9; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] && int(it.Stack.Count) > bestN {
			best, bestN = i, int(it.Stack.Count)
		}
	}
	return best
}

// stageBridgeToHotbar moves a lava-plugging/bridging block stack from main inventory into a hotbar slot.
func (m *AutoTunnel) stageBridgeToHotbar(ctx Ctx, w *World, src int) bool {
	dst, ok := minerHotbarDest(w)
	if !ok || ctx == nil {
		return false
	}
	srcItem, dstItem := w.Inventory[src], w.Inventory[dst]
	if srcItem.Stack.Count == 0 {
		return false
	}
	var act protocol.StackRequestAction
	if dstItem.Stack.Count == 0 {
		act = &protocol.PlaceStackRequestAction{
			Count:       byte(srcItem.Stack.Count),
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	} else {
		act = &protocol.SwapStackRequestAction{
			Source:      minerSlotInfo(src, srcItem),
			Destination: minerSlotInfo(dst, dstItem),
		}
	}
	reqID := w.Inv.NextRequestID()
	m.stageBusy = true
	m.walking = false
	m.statusNote = "pulling blocks to hotbar"
	w.Inventory[src], w.Inventory[dst] = dstItem, srcItem
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: dstItem})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: srcItem})

	undo := func() {
		w.Inventory[src], w.Inventory[dst] = srcItem, dstItem
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: srcItem})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: dstItem})
		m.stageBusy = false
		m.stageFails++
	}
	done := func(r protocol.ItemStackResponse) {
		m.stageBusy = false
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		w.applyStackSlots(ctx, r)
		m.lastProgressTick = m.tickCount
	}
	req := protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, undo, done); err != nil {
		undo()
		return false
	}
	return true
}

// skipDebris stops heading for the debris at g: for good when why says it is unsafe, otherwise for a while.
func (m *AutoTunnel) skipDebris(ctx Ctx, g miner.Pos, why string, forever bool) {
	if !forever {
		m.debrisSkip[g] = m.tickCount + debrisRetryTicks
		return
	}
	if m.debrisSkip[g] == math.MaxUint64 {
		return
	}
	m.debrisSkip[g] = math.MaxUint64
	slog.Info("autotunnel: skipping Ancient Debris", "debris", g, "why", why)
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§eAutoTunnel:§r skipping Ancient Debris at (%d, %d, %d): %s.", g.X, g.Y, g.Z, why))
	}
}

func (m *AutoTunnel) headFor(ctx Ctx, g miner.Pos, steps int) {
	m.statusNote = fmt.Sprintf("heading to Ancient Debris at (%d,%d,%d)", g.X, g.Y, g.Z)
	if m.hasGoal && m.goal == g {
		return
	}
	m.goal, m.hasGoal = g, true
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§dAutoTunnel:§r heading to Ancient Debris at (%d, %d, %d), %d steps.", g.X, g.Y, g.Z, steps))
	}
}

// plugNextTo returns approved lava next to the block about to be broken, which must be plugged first.
func (m *AutoTunnel) plugNextTo(w *World, dig miner.Pos) (miner.Pos, bool) {
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := tunnelAdd(dig, d)
		if _, ok := m.plugOK[nb]; !ok {
			continue
		}
		if name, ok := w.Block(nb.X, nb.Y, nb.Z); ok && isLava(name) {
			return nb, true
		}
		delete(m.plugOK, nb) // already solid
	}
	return miner.Pos{}, false
}

// beginPlug places a block into the lava cell by clicking the still-solid block between it and the
// player, so the lava is never opened to the tunnel.
func (m *AutoTunnel) beginPlug(ctx Ctx, w *World, through, lava miner.Pos) {
	slot := tunnelBridgeSlot(w)
	if slot < 0 {
		m.plugFailed(ctx, lava)
		return
	}
	face, clicked := blockFaceForStep(lava.X-through.X, lava.Z-through.Z)
	switch lava.Y - through.Y {
	case 1:
		face, clicked = 1, mgl32.Vec3{0.5, 1, 0.5}
	case -1:
		face, clicked = 0, mgl32.Vec3{0.5, 0, 0.5}
	}
	restore := -1
	if w.Self.HeldSlot != slot {
		restore = w.Self.HeldSlot
		equipHotbarSlot(ctx, w, slot)
	}
	m.bridge = tunnelBridgeState{active: true, plug: true, target: lava, support: through,
		face: face, clicked: clicked, slot: slot, restore: restore}
	m.walking = false
	m.lastProgressTick = m.tickCount
	m.statusNote = fmt.Sprintf("blocking lava at (%d,%d,%d)", lava.X, lava.Y, lava.Z)
	m.syncWorldState(w)
}

// plugFailed gives up the debris the lava guarded; the tunnel goes on elsewhere.
func (m *AutoTunnel) plugFailed(ctx Ctx, lava miner.Pos) {
	g, ok := m.plugOK[lava]
	for l, owner := range m.plugOK {
		if owner == g {
			delete(m.plugOK, l)
		}
	}
	m.route = nil
	m.hasGoal = false
	if ok {
		m.skipDebris(ctx, g, "the server did not accept the block over its lava", true)
	}
}

type tunnelDropState struct {
	active bool
	sent   bool
	slot   int
	aimed  int
}

// tunnelKeepBridgeSlots picks up to maxKeep inventory slots (0..35) holding tunnelPlaceBlocks,
// always prioritizing the active hotbar tunnelBridgeSlot first and then the largest remaining stacks.
func tunnelKeepBridgeSlots(w *World, maxKeep int) map[int]bool {
	keep := map[int]bool{}
	if w == nil || maxKeep <= 0 {
		return keep
	}
	if s := tunnelBridgeSlot(w); s >= 0 {
		keep[s] = true
	}
	for len(keep) < maxKeep {
		best, bestScore := -1, [2]int{}
		for i := 0; i < min(36, len(w.Inventory)); i++ {
			if keep[i] {
				continue
			}
			it := w.Inventory[i]
			if it.Stack.Count == 0 || len(it.Stack.NBTData) > 0 ||
				!tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] {
				continue
			}
			hotbar := 0
			if i < 9 {
				hotbar = 1
			}
			sc := [2]int{int(it.Stack.Count), hotbar}
			if best < 0 || minerScoreBetter(sc[:], bestScore[:]) {
				best, bestScore = i, sc
			}
		}
		if best < 0 {
			break
		}
		keep[best] = true
	}
	return keep
}

// tunnelJunkSlot picks the biggest junk stack to throw away (main inventory first), never the held
// slot and never the hotbar stack kept for bridging and blocking lava.
func tunnelJunkSlot(w *World) (int, bool) {
	var keep map[int]bool
	if s := tunnelBridgeSlot(w); s >= 0 {
		keep = map[int]bool{s: true}
	}
	return tunnelJunkSlotKeep(w, keep)
}

// tunnelJunkSlotKeep picks the biggest junk stack to throw away (main inventory first), skipping
// any slot listed in keepSlots.
func tunnelJunkSlotKeep(w *World, keepSlots map[int]bool) (int, bool) {
	best, bestScore := -1, [2]int{}
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count == 0 || keepSlots[i] || len(it.Stack.NBTData) > 0 ||
			!tunnelJunk[strings.TrimPrefix(w.ItemName(it), "minecraft:")] {
			continue
		}
		sc := [2]int{0, int(it.Stack.Count)}
		if i >= 9 {
			sc[0] = 1
		}
		if best < 0 || minerScoreBetter(sc[:], bestScore[:]) {
			best, bestScore = i, sc
		}
	}
	return best, best >= 0
}

// dropLook faces back down the tunnel so thrown junk lands behind the player, not on the way ahead.
func (m *AutoTunnel) dropLook() mgl32.Vec3 {
	back := m.lastDir
	if back == (miner.Pos{}) {
		back = m.dir
	}
	f := m.pup.body.feet
	return mgl32.Vec3{f[0] - float32(back.X)*4, f[1] + EyeHeight - 0.5, f[2] - float32(back.Z)*4}
}

// stepDrop throws one junk stack away. It reports whether the tunnel must wait for it.
func (m *AutoTunnel) stepDrop(ctx Ctx, w *World) bool {
	d := &m.drop
	if !d.active {
		var slot int
		var ok bool
		if m.boreMode {
			slot, ok = tunnelJunkSlotKeep(w, tunnelKeepBridgeSlots(w, 2))
		} else {
			slot, ok = tunnelJunkSlot(w)
		}
		if !ok || ctx == nil {
			return false
		}
		*d = tunnelDropState{active: true, slot: slot}
		m.walking = false
		m.statusNote = "dropping junk"
	}
	m.lastProgressTick = m.tickCount
	if d.sent {
		return true
	}
	if d.aimed++; d.aimed < 3 {
		return true // let the server see the backward look first
	}
	slot, it := d.slot, w.Inventory[d.slot]
	if it.Stack.Count == 0 {
		*d = tunnelDropState{}
		return true
	}
	d.sent = true
	w.Inventory[slot] = protocol.ItemInstance{}
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: protocol.ItemInstance{}})
	undo := func() {
		w.Inventory[slot] = it
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: it})
		m.drop = tunnelDropState{}
		m.dropCooldown = tunnelDropRetryTicks
	}
	done := func(r protocol.ItemStackResponse) {
		if r.Status != protocol.ItemStackResponseStatusOK {
			slog.Debug("autotunnel drop refused", "slot", slot, "status", r.Status)
			undo()
			return
		}
		w.applyStackSlots(ctx, r)
		m.drop = tunnelDropState{}
		m.lastProgressTick = m.tickCount
	}
	act := &protocol.DropStackRequestAction{Count: byte(it.Stack.Count), Source: minerSlotInfo(slot, it)}
	req := protocol.ItemStackRequest{RequestID: w.Inv.NextRequestID(), Actions: []protocol.StackRequestAction{act}}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, undo, done); err != nil {
		undo()
	}
	return true
}

// dropItems drops every inventory slot matching any of the given slot numbers or item names.
func (m *AutoTunnel) dropItems(ctx Ctx, w *World, targets []string) error {
	if w == nil || len(targets) == 0 {
		return ctx.Say("Usage: .autotunnel drop <junk|item|slot>...")
	}
	wantSlots := map[int]bool{}
	wantNames := map[string]bool{}
	keepSlots := map[int]bool{}
	for _, t := range targets {
		if strings.EqualFold(t, "junk") {
			for k := range tunnelJunk {
				wantNames[k] = true
			}
			if m.boreMode {
				keepSlots = tunnelKeepBridgeSlots(w, 2)
			} else if s := tunnelBridgeSlot(w); s >= 0 {
				keepSlots[s] = true
			}
		} else if idx, err := strconv.Atoi(t); err == nil && idx >= 0 && idx < 36 {
			wantSlots[idx] = true
		} else {
			wantNames[strings.TrimPrefix(strings.ToLower(t), "minecraft:")] = true
		}
	}
	dropped := 0
	for slot := 0; slot < min(36, len(w.Inventory)); slot++ {
		it := w.Inventory[slot]
		if it.Stack.Count == 0 {
			continue
		}
		if keepSlots[slot] && !wantSlots[slot] {
			continue
		}
		name := strings.TrimPrefix(strings.ToLower(w.ItemName(it)), "minecraft:")
		if !wantSlots[slot] && !wantNames[name] {
			continue
		}
		s, item := slot, it
		w.Inventory[s] = protocol.ItemInstance{}
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(s), NewItem: protocol.ItemInstance{}})
		undo := func() {
			w.Inventory[s] = item
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(s), NewItem: item})
		}
		done := func(r protocol.ItemStackResponse) {
			if r.Status != protocol.ItemStackResponseStatusOK {
				undo()
				return
			}
			w.applyStackSlots(ctx, r)
		}
		act := &protocol.DropStackRequestAction{Count: byte(item.Stack.Count), Source: minerSlotInfo(s, item)}
		req := protocol.ItemStackRequest{RequestID: w.Inv.NextRequestID(), Actions: []protocol.StackRequestAction{act}}
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, req, undo, done); err != nil {
			undo()
			continue
		}
		dropped++
	}
	return ctx.Say(fmt.Sprintf("AutoTunnel: dropping %d stack(s).", dropped))
}
