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
	coveredDebrisRadius   = 24   // blocks around the player searched for debris the proxy already knows of
	debrisMaxRouteNodes   = 4096 // route search cap toward debris
	debrisRetryTicks      = 600  // an unreachable debris is tried again after 30 s
	debrisPlugMaxLava     = 3    // more lava than this near a debris: skip it instead of plugging
	debrisPlugRadius      = 3
	tunnelLavaCrowdRadius = 4
	tunnelLavaCrowdMax    = 6 // more lava than this around a step: the area is too risky
	tunnelLavaOverhead    = 5 // no lava this many blocks above the head (never right under a lava pool)
	tunnelDropRetryTicks  = 100
)

// tunnelJunk is what fills the inventory while tunneling in the Nether and may be thrown away.
var tunnelJunk = setOf("netherrack", "blackstone", "basalt", "smooth_basalt", "soul_soil", "soul_sand", "gravel")

// tunnelBlock reads the world, except that lava approved for plugging reads as the netherrack it
// becomes before the block next to it is broken (see plugNextTo).
func (m *AutoTunnel) tunnelBlock(w *World, p miner.Pos) (string, bool) {
	if _, ok := m.plugOK[p]; ok {
		return "minecraft:netherrack", true
	}
	return w.Block(p.X, p.Y, p.Z)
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

// indexLava lists the lava around center once, so a route search does not rescan it for every step.
func (m *AutoTunnel) indexLava(w *World, center miner.Pos, r int32) {
	m.lavaIdx = m.lavaIdx[:0]
	for x := center.X - r; x <= center.X+r; x++ {
		for z := center.Z - r; z <= center.Z+r; z++ {
			for y := center.Y - 2; y <= center.Y+tunnelLavaOverhead+1; y++ {
				if name, ok := w.Block(x, y, z); ok && isLava(name) {
					m.lavaIdx = append(m.lavaIdx, miner.Pos{X: x, Y: y, Z: z})
				}
			}
		}
	}
	m.lavaIdxOn = true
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
		for _, l := range m.lavaIdx {
			if abs32(l.X-p.X) <= r && abs32(l.Z-p.Z) <= r && l.Y >= p.Y+dyMin && l.Y <= p.Y+dyMax {
				count(l)
			}
		}
		return n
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

func debrisAt(w *World, feet miner.Pos) bool {
	for _, y := range []int32{feet.Y, feet.Y + 1} {
		if name, ok := w.Block(feet.X, y, feet.Z); ok && strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
			return true
		}
	}
	return false
}

// debrisPlugs decides whether the debris at feet cell g may be mined. A little still lava right
// beside it is plugged with a block first; anything more, or any lava above it, skips the debris.
func debrisPlugs(w *World, g miner.Pos) (plugs []miner.Pos, why string) {
	count := 0
	for x := g.X - debrisPlugRadius; x <= g.X+debrisPlugRadius; x++ {
		for z := g.Z - debrisPlugRadius; z <= g.Z+debrisPlugRadius; z++ {
			for y := g.Y - 2; y <= g.Y+tunnelLavaOverhead+1; y++ {
				name, ok := w.Block(x, y, z)
				if !ok || !isLava(name) {
					continue
				}
				if y >= g.Y+2 {
					return nil, "lava above it"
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
	if len(plugs) > 0 && tunnelBridgeSlot(w) < 0 {
		return nil, "no block on the hotbar to block its lava"
	}
	return plugs, ""
}

// coveredDebrisGoals lists the tunnel cells (at the tunnel's height) that hold Ancient Debris within
// coveredDebrisRadius, and rebuilds the set of lava approved for plugging on the way to them.
func (m *AutoTunnel) coveredDebrisGoals(ctx Ctx, w *World, start miner.Pos) map[miner.Pos]bool {
	clear(m.plugOK)
	var goals map[miner.Pos]bool
	for dx := int32(-coveredDebrisRadius); dx <= coveredDebrisRadius; dx++ {
		for dz := int32(-coveredDebrisRadius); dz <= coveredDebrisRadius; dz++ {
			if dx == 0 && dz == 0 {
				continue
			}
			feet := miner.Pos{X: start.X + dx, Y: start.Y, Z: start.Z + dz}
			if m.length.Value > 0 && m.forwardOffset(feet) > m.length.Value {
				continue
			}
			if until, skipped := m.debrisSkip[feet]; skipped && m.tickCount < until {
				continue
			}
			if !debrisAt(w, feet) {
				continue
			}
			plugs, why := debrisPlugs(w, feet)
			if why != "" {
				m.skipDebris(ctx, feet, why, true)
				continue
			}
			for _, l := range plugs {
				m.plugOK[l] = feet
			}
			if goals == nil {
				goals = make(map[miner.Pos]bool)
			}
			goals[feet] = true
		}
	}
	return goals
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

// plugNextTo returns approved lava beside the block about to be broken, which must be plugged first.
func (m *AutoTunnel) plugNextTo(w *World, dig miner.Pos) (miner.Pos, bool) {
	for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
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

// tunnelJunkSlot picks the biggest junk stack to throw away (main inventory first), never the held
// slot and never the hotbar stack kept for bridging and blocking lava.
func tunnelJunkSlot(w *World) (int, bool) {
	keep := tunnelBridgeSlot(w)
	best, bestScore := -1, [2]int{}
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count == 0 || i == keep || len(it.Stack.NBTData) > 0 ||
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
		slot, ok := tunnelJunkSlot(w)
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
	keepSlot := -1
	for _, t := range targets {
		if strings.EqualFold(t, "junk") {
			for k := range tunnelJunk {
				wantNames[k] = true
			}
			keepSlot = tunnelBridgeSlot(w)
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
		if slot == keepSlot && !wantSlots[slot] {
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
