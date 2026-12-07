package hack

import (
	"math"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Threat policy for real survival worlds (docs/rd/realm-readiness.md, from the Codex + Neon audits): never fight,
// only react to mobs that can actually reach or see the player, retreat along the dug tunnel, and seal it with
// two blocks behind us so the mob cannot follow or keep shooting. Damage from anything counts as a threat.

// minerMobRule is how far a mob type is dangerous and how far to retreat from it.
type minerMobRule struct {
	dist    float32 // react within this box distance, with line of sight
	retreat int     // cells to retreat along the breadcrumbs
}

var minerMobRules = map[string]minerMobRule{
	"creeper": {10, 6},
	// Ranged: break line of sight.
	"skeleton": {16, 4}, "stray": {16, 4}, "bogged": {16, 4}, "witch": {16, 6}, "pillager": {16, 4},
	"drowned": {16, 4}, "blaze": {16, 6}, "breeze": {16, 6}, "ghast": {24, 6},
	"spider": {10, 4}, "cave_spider": {10, 4},
	"enderman": {4, 4}, // can't enter a 2-high tunnel; only close ones matter (and never look at them)
	"warden":   {24, 8},
}

const (
	minerMobDefaultDist   = 8   // other hostiles
	minerMobTouchDist     = 3   // any hostile this close counts, line of sight or not
	minerDamageQuietTicks = 200 // resume only after 10 s without damage
	minerSealConfirmTicks = 20  // wait this long for the server to confirm a placed block
	minerSealSkipTicks    = 1200
)

// minerSealBlocks are full cubes the miner may place to seal a tunnel (all are common mining drops).
var minerSealBlocks = setOf("cobbled_deepslate", "cobblestone", "deepslate", "stone", "tuff", "andesite",
	"granite", "diorite", "dirt", "netherrack", "calcite")

func minerMobRuleFor(typ string) minerMobRule {
	if r, ok := minerMobRules[strings.TrimPrefix(typ, "minecraft:")]; ok {
		return r
	}
	return minerMobRule{minerMobDefaultDist, minerRetreatCells}
}

// minerMobEye is roughly where a mob sees from (entity positions are at the feet).
func minerMobEye(e *Entity) mgl32.Vec3 {
	h := float32(1.5)
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "spider", "cave_spider", "silverfish", "endermite", "slime", "magma_cube":
		h = 0.4
	case "enderman":
		h = 2.55
	}
	return e.Pos.Add(mgl32.Vec3{0, h, 0})
}

// minerSees reports whether nothing solid lies between two points. Unknown cells count as open: a mob behind
// terrain we cannot see is treated as visible.
func minerSees(w *World, from, to mgl32.Vec3) bool {
	d := to.Sub(from)
	n := int(d.Len()/0.2) + 1
	last := miner.Pos{X: math.MinInt32}
	for i := 1; i < n; i++ {
		p := from.Add(d.Mul(float32(i) / float32(n)))
		c := miner.Pos{X: int32(math.Floor(float64(p[0]))), Y: int32(math.Floor(float64(p[1]))), Z: int32(math.Floor(float64(p[2])))}
		if c == last {
			continue
		}
		last = c
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		switch miner.Classify(name) {
		case miner.Air, miner.Passable, miner.Water, miner.Unknown:
		default:
			return false
		}
	}
	return true
}

// threatRule finds the most urgent mob and how far to retreat from it.
func (m *DiamondMiner) threatRule(w *World) (*Entity, minerMobRule, bool) {
	if !m.retreatOnMob.Value {
		return nil, minerMobRule{}, false
	}
	eye := w.Self.Pos
	var best *Entity
	var bestRule minerMobRule
	var bestScore float32
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || !e.IsHostile() {
			continue
		}
		r := minerMobRuleFor(e.Type)
		d := w.DistanceToBox(e)
		if d > r.dist {
			continue
		}
		if d > minerMobTouchDist && !minerSees(w, eye, minerMobEye(e)) {
			continue
		}
		if score := d / r.dist; best == nil || score < bestScore {
			best, bestRule, bestScore = e, r, score
		}
	}
	return best, bestRule, best != nil
}

// tookDamage reports a health drop since the last tick (starvation excepted: supplies handles hunger).
func (m *DiamondMiner) tookDamage(w *World) bool {
	h := w.Self.Health
	hurt := m.hasLastHP && h < m.lastHP-0.01 && w.Self.Hunger > 0
	m.lastHP, m.hasLastHP = h, true
	if hurt {
		m.damageTick = m.tickCount
	}
	return hurt
}

func (m *DiamondMiner) quietSinceDamage() bool {
	return m.damageTick == 0 || m.tickCount-m.damageTick >= minerDamageQuietTicks
}

// abortSupplies stops eating or dropping at once; in-flight inventory moves finish on their own.
func (m *DiamondMiner) abortSupplies(ctx Ctx, w *World) {
	s := &m.sup
	if s.eating && s.eatStarted && ctx != nil {
		_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &protocol.ReleaseItemTransactionData{
			ActionType:   protocol.ReleaseItemActionRelease,
			HotBarSlot:   int32(s.eatSlot),
			HeldItem:     s.eatItem,
			HeadPosition: w.Self.Pos,
			Hand:         protocol.HandSlotMainHand,
		}})
	}
	if s.eating || s.dropping {
		s.reset(w)
		s.cooldown = 20
	}
}

// startRetreatFrom retreats n cells and remembers to seal the tunnel behind us when we stop.
func (m *DiamondMiner) startRetreatFrom(ctx Ctx, w *World, n int) {
	m.retreatCells = n
	m.startRetreat(ctx, w)
	m.seal = minerSeal{wanted: m.packetMode()}
}

// minerSeal places two blocks in the tunnel cell between the player and the threat.
type minerSeal struct {
	wanted  bool
	active  bool
	cells   [2]miner.Pos // feet, head
	idx     int          // next cell to place
	wait    int          // ticks waiting for the server to confirm
	aimed   int          // ticks the puppet has looked at the click point
	slot    int
	done    bool
	skipped string
}

func minerSealSlot(w *World) int {
	best, bestN := -1, 0
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && minerSealBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] && int(it.Stack.Count) > bestN {
			best, bestN = i, int(it.Stack.Count)
		}
	}
	return best
}

func minerCellClear(w *World, p miner.Pos) bool {
	name, ok := w.Block(p.X, p.Y, p.Z)
	if !ok {
		return false
	}
	c := miner.Classify(name)
	return c == miner.Air || c == miner.Passable
}

func minerCellSolid(w *World, p miner.Pos) bool {
	name, ok := w.Block(p.X, p.Y, p.Z)
	if !ok {
		return false
	}
	c := miner.Classify(name)
	return c == miner.Solid || c == miner.Ore || c == miner.Unbreakable
}

// beginSeal picks the cell we retreated out of (opposite our last step) and checks it can be filled.
func (m *DiamondMiner) beginSeal(w *World) {
	m.seal.wanted = false
	if m.lastDir.X == 0 && m.lastDir.Z == 0 {
		m.seal.skipped = "no tunnel direction"
		return
	}
	feet := selfFeetPos(w)
	cell := miner.Pos{X: feet.X - m.lastDir.X, Y: feet.Y, Z: feet.Z - m.lastDir.Z}
	head := miner.Pos{X: cell.X, Y: cell.Y + 1, Z: cell.Z}
	switch {
	case !minerCellClear(w, cell) || !minerCellClear(w, head):
		m.seal.skipped = "tunnel cell not open"
		return
	case !minerCellSolid(w, miner.Pos{X: cell.X, Y: cell.Y - 1, Z: cell.Z}):
		m.seal.skipped = "no floor to build on"
		return
	}
	for _, e := range w.Entities {
		f := e.Pos
		c := miner.Pos{X: int32(math.Floor(float64(f[0]))), Y: int32(math.Floor(float64(f[1]))), Z: int32(math.Floor(float64(f[2])))}
		if !e.IsItem() && (c == cell || c == head) {
			m.seal.skipped = "a mob is in the way"
			return
		}
	}
	slot := minerSealSlot(w)
	if slot < 0 {
		m.seal.skipped = "no blocks in the hotbar"
		return
	}
	m.seal = minerSeal{active: true, cells: [2]miner.Pos{cell, head}, slot: slot}
}

// sealClick is the block face the next placement clicks: the floor for the feet cell, then the placed block.
func (s *minerSeal) clickPos() miner.Pos {
	c := s.cells[s.idx]
	return miner.Pos{X: c.X, Y: c.Y - 1, Z: c.Z}
}

// sealLook is where the puppet looks while sealing: the top of the block it is about to click.
func (m *DiamondMiner) sealLook() (mgl32.Vec3, bool) {
	if !m.seal.active || m.pup == nil || !m.pup.engaged {
		return mgl32.Vec3{}, false
	}
	c := m.seal.clickPos()
	return mgl32.Vec3{float32(c.X) + 0.5, float32(c.Y) + 1, float32(c.Z) + 0.5}, true
}

// sealInput places the seal blocks one PlayerAuthInput at a time, waiting for the server to confirm each.
func (m *DiamondMiner) sealInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	s := &m.seal
	if !s.active {
		return
	}
	cell := s.cells[s.idx]
	if minerCellSolid(w, cell) {
		s.idx++
		s.wait, s.aimed = 0, 0
		if s.idx >= len(s.cells) {
			s.active, s.done = false, true
			exp := m.tickCount + minerSealSkipTicks
			for _, c := range s.cells {
				m.skipCells[c] = exp // don't dig straight back through toward the mob
			}
			if m.hasActiveStep() || m.plan.Target != (miner.Pos{}) {
				m.recordTargetFailure(m.plan.Target)
			}
		}
		return
	}
	if s.wait > 0 {
		if s.wait++; s.wait > minerSealConfirmTicks {
			s.active, s.skipped = false, "server did not place the block"
		}
		return
	}
	if !m.stillForItemUse() {
		return
	}
	if w.Self.HeldSlot != s.slot {
		equipHotbarSlot(ctx, w, s.slot)
		return
	}
	if s.aimed++; s.aimed < 2 { // the server sees the new rotation one input before the click
		return
	}
	c := s.clickPos()
	if injectClickBlock(w, p, protocol.BlockPos{c.X, c.Y, c.Z}, s.slot, w.Inventory[s.slot]) {
		s.wait = 1
	}
}

// endermanInGaze reports whether looking from eye along dir would meet an enderman's eyes (which angers it).
func endermanInGaze(w *World, eye, dir mgl32.Vec3) bool {
	if dir.Len() < 1e-6 {
		return false
	}
	dir = dir.Normalize()
	for _, e := range w.Entities {
		if strings.TrimPrefix(e.Type, "minecraft:") != "enderman" {
			continue
		}
		to := minerMobEye(e).Sub(eye)
		dist := to.Len()
		if dist > 64 || dist < 1e-3 {
			continue
		}
		// Vanilla angers at dot > 1 - 0.025/dist; use a wider cone.
		if dir.Dot(to.Mul(1/dist)) > 1-0.1/dist && minerSees(w, eye, minerMobEye(e)) {
			return true
		}
	}
	return false
}

// avoidEndermanGaze turns the puppet's eyes to the floor ahead when its look would meet an enderman's.
func (m *DiamondMiner) avoidEndermanGaze(w *World, g *puppetGoal) {
	if m.pup == nil || !m.pup.engaged || w == nil {
		return
	}
	eye := m.pup.eye()
	var dir mgl32.Vec3
	if look, ok := g.look.Value(); ok {
		dir = look.Sub(eye)
	} else if f := m.pup.body.feet; g.active && g.target.Sub(mgl32.Vec2{f[0], f[2]}).Len() > 0.1 {
		t := g.target.Sub(mgl32.Vec2{f[0], f[2]})
		dir = mgl32.Vec3{t[0], 0, t[1]}
	} else {
		yaw := float64(m.pup.yaw) * math.Pi / 180
		dir = mgl32.Vec3{float32(-math.Sin(yaw)), 0, float32(math.Cos(yaw))}
	}
	if !endermanInGaze(w, eye, dir) {
		return
	}
	h := mgl32.Vec3{dir[0], 0, dir[2]}
	if h.Len() < 1e-6 {
		h = mgl32.Vec3{0, 0, 1}
	}
	h = h.Normalize()
	f := m.pup.body.feet
	g.look = protocol.Option(mgl32.Vec3{f[0] + h[0], f[1], f[2] + h[2]})
	if m.breaker.active {
		m.breaker.abort()
	}
}

// minerFluidHazard reports lava in or touching the player's feet/head cells (or right above the head), or
// water in the head cell (drowning). The planner never digs into fluids, so this is lava or water that
// flowed in afterwards.
func minerFluidHazard(w *World) string {
	feet := selfFeetPos(w)
	head := miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}
	cells := []miner.Pos{feet, head, {X: head.X, Y: head.Y + 1, Z: head.Z}}
	for _, c := range []miner.Pos{feet, head} {
		for _, d := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			cells = append(cells, miner.Pos{X: c.X + d[0], Y: c.Y, Z: c.Z + d[1]})
		}
	}
	for _, c := range cells {
		if name, ok := w.Block(c.X, c.Y, c.Z); ok && miner.Classify(name) == miner.Lava {
			return "lava next to the player"
		}
	}
	if name, ok := w.Block(head.X, head.Y, head.Z); ok && miner.Classify(name) == miner.Water {
		return "water over the player's head"
	}
	return ""
}

const minerPausePlayer = "player nearby"

// playerNearby reports another player within the Pause Near Player distance (0 turns it off).
func (m *DiamondMiner) playerNearby(w *World) (string, bool) {
	if m.pauseNearPlayer == nil || m.pauseNearPlayer.Value <= 0 {
		return "", false
	}
	r := float32(m.pauseNearPlayer.Value)
	for _, e := range w.Entities {
		if e.IsPlayer && e.RuntimeID != w.Self.RuntimeID && e.Pos.Sub(w.Self.Pos).Len() <= r {
			return e.Name, true
		}
	}
	return "", false
}
