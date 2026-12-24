package hack

import (
	"fmt"
	"math"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoMine digs the blocks the player chose (marks: exact positions; types: every block of a kind) as soon
// as they are in reach. It never moves the player or the camera, and a block only counts as mined once the
// server says it is gone.

const (
	autoMineMaxMarks     = 500
	autoMineConfirmTicks = 10  // ticks the server gets to answer a finished break
	autoMineMaxBackoff   = 200 // longest wait before a refused block is tried again
	autoMineStuckTries   = 3   // refusals before the block is shown as held back
	autoMinePlayerHold   = 10  // ticks to leave the hands alone after the player used them
	autoMineIdleScan     = 4   // look for new blocks this often while nothing is in reach
	autoMineBuried       = "covered on every side"
)

type autoMineKey struct {
	Dim int32
	Pos miner.Pos
}

// autoMineMark is one block the player picked. kind is what it was then: another block there is not it.
type autoMineMark struct {
	kind string
	seq  int // order of picking, for undo
}

// autoMineCell is how digging one chosen block goes. Cells exist only for blocks near the player.
type autoMineCell struct {
	tries   int    // breaks the server did not accept
	sent    uint64 // tick the finished break was sent; 0 = none waiting for an answer
	retryAt uint64
	why     string // why it is held back, "" when it is not
}

type AutoMine struct {
	*Base
	types      *StringSetting
	outlines   *BoolSetting
	hazards    *BoolSetting
	fortune    *BoolSetting
	switchBack *BoolSetting
	reserve    *IntSetting

	mgr       *Manager
	configDir string
	targetID  string
	keepFile  bool // the saved list could not be read: do not overwrite it
	dirty     bool

	marks   map[autoMineKey]*autoMineMark
	seq     int
	tapping bool
	lastTap miner.Pos
	tapTick uint64
	stopped bool // the player switched it off this session: a new pick does not switch it on again

	cells    map[miner.Pos]*autoMineCell
	breaker  blockBreaker
	progress float64
	digSlot  int
	digTool  string

	tick     uint64 // player inputs seen
	holdTill uint64
	lastEye  mgl32.Vec3
	walk     mgl32.Vec3 // how far the player moved on the last input
	nextScan uint64
	idleFor  int
	homeSlot int // slot the player had before a tool was picked for them, or -1
	toolSlot int
	mined    int

	shapes     map[uint64]autoMineShape
	drawTick   uint64
	shapesHere int32 // dimension the drawn shapes are in
}

func init() { Register(func() Module { return NewAutoMine() }) }

// NewAutoMine returns a disabled AutoMine module.
func NewAutoMine() *AutoMine {
	b := NewBase("automine", "Auto Mine", CatWorld,
		"Mines the blocks you chose as soon as they are in reach. You walk; it never moves you or your camera.")
	return &AutoMine{
		Base:       b,
		types:      b.textSetting("types", "Block types", ""),
		outlines:   b.Bool("outlines", "Outline chosen blocks", true),
		fortune:    b.Bool("fortune", "Fortune pickaxe for ores", true),
		switchBack: b.Bool("switchback", "Switch back to your slot", true),
		reserve:    b.Int("reserve", "Keep tool durability", 10, 1, 200),
		hazards:    b.Bool("hazards", "Ignore lava next to a block", false),
		marks:      map[autoMineKey]*autoMineMark{},
		cells:      map[miner.Pos]*autoMineCell{},
		shapes:     map[uint64]autoMineShape{},
		homeSlot:   -1,
		toolSlot:   -1,
	}
}

func (m *AutoMine) setManager(mgr *Manager) { m.mgr = mgr }

func (m *AutoMine) OnEnable(_ Ctx, w *World) error {
	m.stopped = false
	m.resetDig()
	m.syncWorldState(w)
	return nil
}

func (m *AutoMine) OnDisable(ctx Ctx, w *World) error {
	m.stopped = true
	m.breaker.abort()
	m.tapping = false
	m.homeSlot = -1
	clear(m.cells)
	m.syncWorldState(w)
	m.save()
	return m.clearShapes(ctx)
}

// resetDig forgets the break under way and everything known about nearby blocks, not the choices.
func (m *AutoMine) resetDig() {
	m.breaker.reset()
	clear(m.cells)
	m.homeSlot, m.idleFor, m.holdTill, m.nextScan = -1, 0, 0, 0
}

func (m *AutoMine) syncWorldState(w *World) {
	if w == nil {
		return
	}
	w.Self.setBreaking(breakOwnerAutoMine, m.breaker.active)
	w.Self.setToolJob(toolJobAutoMine, m.breaker.active)
}

// autoMineKind names a block the way the player thinks of it: ore keeps its name in deepslate, and
// redstone ore stays redstone ore while it glows.
func autoMineKind(name string) string {
	k := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "minecraft:")
	if strings.HasSuffix(k, "_ore") {
		k = strings.TrimPrefix(strings.TrimPrefix(k, "lit_"), "deepslate_")
	}
	return k
}

func autoMineIsOre(name string) bool {
	k := autoMineKind(name)
	return strings.HasSuffix(k, "_ore") || k == "ancient_debris"
}

func (m *AutoMine) typeSet() map[string]bool {
	set := map[string]bool{}
	for _, tok := range blockespParseCustomTokens(m.types.Value) {
		set[autoMineKind(tok)] = true
	}
	return set
}

// autoMineRefusal says why a kind of block can never be chosen, or "".
func autoMineRefusal(name string) string {
	switch miner.Classify(name) {
	case miner.Air, miner.Unknown, miner.Water, miner.Lava:
		return "there is no block there"
	}
	if isForbiddenMineBlock(name) && !isBedrock(name) {
		return plainName(name) + " is never mined: it can hold things"
	}
	if !blockBreakable(name) {
		return plainName(name) + " can't be broken"
	}
	return ""
}

func isBedrock(name string) bool { return strings.TrimPrefix(name, "minecraft:") == "bedrock" }

// wants reports whether the block called name at p is one the player chose.
func (m *AutoMine) wants(dim int32, p miner.Pos, name string, types map[string]bool) bool {
	kind := autoMineKind(name)
	if mk := m.marks[autoMineKey{dim, p}]; mk != nil && mk.kind == kind {
		return true
	}
	return types[kind] && autoMineRefusal(name) == ""
}

// autoMineTool picks the hotbar slot that breaks name fastest and still gets its drop.
func (m *AutoMine) autoMineTool(w *World, name string) (slot int, ok bool) {
	rule, known := blockRuleFor(name)
	if !known {
		return -1, false
	}
	ore := autoMineIsOre(name)
	var best [4]int
	slot = -1
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		held := strings.TrimPrefix(w.ItemName(it), "minecraft:")
		if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < m.reserve.Value {
			continue
		}
		if !canHarvest(rule, held) {
			continue
		}
		ticks, ok := breakTicksFor(w, name, it)
		if !ok {
			return -1, false
		}
		ench := itemEnchants(it)
		notSilk, fortune, current := 1, 0, 0
		if ore && ench[enchantSilkTouch] > 0 {
			notSilk = 0
		}
		if ore && m.fortune.Value {
			fortune = int(ench[enchantFortune])
		}
		if i == w.Self.HeldSlot {
			current = 1
		}
		score := [4]int{notSilk, fortune, -ticks, current}
		if slot < 0 || lessScore(best, score) {
			slot, best = i, score
		}
	}
	return slot, slot >= 0
}

func lessScore(a, b [4]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// canHarvest reports whether a block drops something when broken with held ("" = bare hand).
func canHarvest(rule blockRule, held string) bool {
	if !rule.needsTool {
		return true
	}
	for _, kind := range rule.tools {
		if r := toolRank(held, kind); r > 0 && (held == "shears" || r >= rule.minTier) {
			return true
		}
	}
	return false
}

// heldBack says why a chosen block must wait, or "" when it may be broken now.
func (m *AutoMine) heldBack(w *World, eye mgl32.Vec3, p miner.Pos, name string) string {
	if (protocol.BlockPos{p.X, p.Y, p.Z}) == underFeetPos(w) {
		return "you are standing on it"
	}
	if !m.hazards.Value {
		for _, d := range sixDirs {
			nb, ok := w.Block(p.X+d[0], p.Y+d[1], p.Z+d[2])
			if ok && miner.Classify(nb) == miner.Lava {
				return "lava next to it"
			}
		}
	}
	if _, open := areaExposedFace(w, eye, p); !open {
		return autoMineBuried
	}
	if _, ok := m.autoMineTool(w, name); !ok {
		return "no tool for it in the hotbar"
	}
	return ""
}

func (m *AutoMine) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.UpdateBlock:
		if p.Layer == 0 {
			m.onBlockUpdate(w, p.Position, p.NewBlockRuntimeID)
		}
	case *packet.UpdateSubChunkBlocks:
		for _, ch := range p.Blocks {
			m.onBlockUpdate(w, ch.BlockPos, ch.BlockRuntimeID)
		}
	case *packet.Respawn:
		m.resetDig()
		m.syncWorldState(w)
	case *packet.ChangeDimension:
		m.resetDig()
		clear(m.shapes) // the client drops them with the dimension
		m.syncWorldState(w)
	}
	return pk, false
}

// onBlockUpdate takes the server's word that a block we broke is gone, also when gravel falls into the hole
// before the next look at it.
func (m *AutoMine) onBlockUpdate(w *World, bp protocol.BlockPos, id uint32) {
	p := miner.Pos{X: bp[0], Y: bp[1], Z: bp[2]}
	c := m.cells[p]
	digging := m.breaker.active && m.breaker.pos == bp // the server may finish a tick before our count does
	if c == nil || c.sent == 0 && !digging { // no cell: already counted
		return
	}
	if name, ok := xray.BlockName(id); ok && miner.Classify(name) == miner.Air {
		m.minedOut(w, p)
	}
}

// minedOut records a break the server confirmed.
func (m *AutoMine) minedOut(w *World, p miner.Pos) {
	m.mined++
	delete(m.cells, p)
	m.dropMark(autoMineKey{w.Self.Dimension, p})
}

func (m *AutoMine) dropMark(k autoMineKey) {
	if _, ok := m.marks[k]; ok {
		delete(m.marks, k)
		m.dirty = true
	}
}

func (m *AutoMine) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.observeClientPacket(ctx, w, pk)
	switch p := pk.(type) {
	case *packet.MobEquipment: // our own switches never get here: the manager swallows their echo
		if p.EntityRuntimeID == w.Self.RuntimeID && p.WindowID == protocol.WindowIDInventory {
			m.homeSlot = -1
			m.holdTill = m.tick + 2*autoMinePlayerHold
		}
	case *packet.InventoryTransaction:
		switch p.TransactionData.(type) {
		case *protocol.UseItemTransactionData, *protocol.UseItemOnEntityTransactionData, *protocol.ReleaseItemTransactionData:
			m.holdTill = m.tick + autoMinePlayerHold
		}
	case *packet.PlayerAuthInput:
		m.tick++
		m.walk = p.Position.Sub(m.lastEye)
		if m.lastEye = p.Position; m.walk.Len() > 2 { // teleport, or the first input
			m.walk = mgl32.Vec3{}
		}
		m.step(ctx, w, p)
		m.syncWorldState(w)
	}
	return pk, false
}

// playerDigging reports what the player's own hands do on this input.
func playerDigging(p *packet.PlayerAuthInput) (starting, busy bool) {
	actions, _ := p.BlockActions.Value()
	for _, act := range actions {
		switch act.Action {
		case protocol.PlayerActionStartBreak:
			return true, true
		case protocol.PlayerActionCrackBreak, protocol.PlayerActionPredictDestroyBlock:
			busy = true
		}
	}
	return false, busy
}

func (m *AutoMine) step(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	starting, busy := playerDigging(p)
	if starting {
		m.breaker.reset() // the player's own break replaces ours on the server
	}
	if starting || busy {
		m.holdTill = m.tick + autoMinePlayerHold
	}
	if _, using := p.ItemInteractionData.Value(); using || hasInput(p, packet.InputFlagStartUsingItem) {
		m.holdTill = m.tick + autoMinePlayerHold
	}
	if w.Self.Dead || m.tick < m.holdTill || w.Container != nil || w.Self.SlotBorrowed() ||
		w.Self.BreakingByOther(breakOwnerAutoMine) || w.Self.ToolJobByOther(toolJobAutoMine) || w.Self.isSyntheticBreak(p.Tick) {
		m.breaker.abort()
		m.breaker.flushAbort(p)
		return
	}
	m.breaker.flushAbort(p)
	types := m.typeSet()
	m.settle(w, types)
	if m.breaker.active {
		m.continueDig(w, p, types)
		return
	}
	if m.tick < m.nextScan {
		m.goIdle(ctx, w)
		return
	}
	target, name, ok := m.nextTarget(ctx, w, p.Position, types)
	if !ok {
		m.nextScan = m.tick + autoMineIdleScan
		m.goIdle(ctx, w)
		return
	}
	m.idleFor = 0
	m.startDig(ctx, w, p, target, name)
}

func hasInput(p *packet.PlayerAuthInput, flag int) bool {
	return p.InputData.Present() && p.InputData.Len() > flag && p.InputData.Load(flag)
}

// settle looks up every finished break: gone counts as mined, still there means it is tried again, later
// each time. A block the player did not choose standing in its place ends it too.
func (m *AutoMine) settle(w *World, types map[string]bool) {
	for p, c := range m.cells {
		if c.sent == 0 {
			continue
		}
		name, ok := w.Block(p.X, p.Y, p.Z)
		if !ok {
			continue
		}
		if !m.wants(w.Self.Dimension, p, name, types) {
			m.minedOut(w, p)
			continue
		}
		if m.tick-c.sent < autoMineConfirmTicks {
			continue
		}
		c.sent = 0
		c.tries++
		c.retryAt = m.tick + min(autoMineMaxBackoff, uint64(10)<<min(c.tries, 5))
	}
}

func (m *AutoMine) continueDig(w *World, p *packet.PlayerAuthInput, types map[string]bool) {
	bp := m.breaker.pos
	pos := miner.Pos{X: bp[0], Y: bp[1], Z: bp[2]}
	name, ok := w.Block(pos.X, pos.Y, pos.Z)
	invalid := !ok || !m.wants(w.Self.Dimension, pos, name, types) ||
		blockCenterDist(p.Position, bp) > maxBlockReach ||
		w.Self.HeldSlot != m.digSlot || w.ItemName(w.HeldItem()) != m.digTool ||
		m.heldBack(w, p.Position, pos, name) != ""
	if !invalid {
		// Count what the server counts: a tick in the air or under water is worth a fifth of one on the ground.
		ticks, known := breakTicksFor(w, name, w.HeldItem())
		invalid = !known
		if known {
			m.progress += 1 / float64(ticks)
			m.breaker.ticksRemaining = 2
			if m.progress >= 1-1e-6 {
				m.breaker.ticksRemaining = 1
			}
		}
	}
	if _, destroyed := m.breaker.step(p, invalid); destroyed {
		m.sentBreak(pos)
	}
}

func (m *AutoMine) sentBreak(p miner.Pos) {
	c := m.cells[p]
	if c == nil {
		c = &autoMineCell{}
		m.cells[p] = c
	}
	c.sent, c.why = m.tick, ""
}

// nextTarget refreshes what is known about chosen blocks in reach and returns the one to break
// now: the nearest by the time it is done, so a walking player gets the blocks ahead before those left behind.
func (m *AutoMine) nextTarget(ctx Ctx, w *World, eye mgl32.Vec3, types map[string]bool) (best miner.Pos, bestName string, found bool) {
	if len(m.marks) == 0 && len(types) == 0 {
		clear(m.cells)
		return best, "", false
	}
	for p := range m.cells { // out of reach: start afresh next time
		if blockCenterDist(eye, protocol.BlockPos{p.X, p.Y, p.Z}) > maxBlockReach+1 {
			delete(m.cells, p)
		}
	}
	bestDist := math.Inf(1)
	at := posFromVec3(eye)
	r := int32(math.Ceil(minerAreaStartReach))
	for x := at.X - r; x <= at.X+r; x++ {
		for y := at.Y - r; y <= at.Y+r; y++ {
			for z := at.Z - r; z <= at.Z+r; z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				dist := blockCenterDist(eye, protocol.BlockPos{x, y, z})
				if dist > minerAreaStartReach {
					continue
				}
				name, ok := w.Block(x, y, z)
				if !ok {
					continue
				}
				m.checkMark(ctx, w, p, name)
				if !m.wants(w.Self.Dimension, p, name, types) {
					delete(m.cells, p)
					continue
				}
				c := m.cells[p]
				if c == nil {
					c = &autoMineCell{}
					m.cells[p] = c
				}
				if c.sent != 0 {
					continue
				}
				if c.why = m.heldBack(w, eye, p, name); c.why != "" {
					continue
				}
				if c.tries >= autoMineStuckTries {
					c.why = fmt.Sprintf("the server put it back %d times", c.tries)
				}
				if m.tick < c.retryAt {
					continue
				}
				if d := m.distWhenDone(w, eye, p, name); d < bestDist {
					best, bestName, bestDist, found = p, name, d, true
				}
			}
		}
	}
	return best, bestName, found
}

// distWhenDone is how far p will be once it is broken if the player keeps walking the same way.
func (m *AutoMine) distWhenDone(w *World, eye mgl32.Vec3, p miner.Pos, name string) float64 {
	bp := protocol.BlockPos{p.X, p.Y, p.Z}
	if slot, ok := m.autoMineTool(w, name); ok {
		if ticks, known := breakTicksFor(w, name, w.Inventory[slot]); known {
			eye = eye.Add(mgl32.Vec3{m.walk[0], 0, m.walk[2]}.Mul(float32(ticks)))
		}
	}
	return blockCenterDist(eye, bp)
}

// checkMark drops a mark whose block is no longer there, saying so when something else took its place.
func (m *AutoMine) checkMark(ctx Ctx, w *World, p miner.Pos, name string) {
	k := autoMineKey{w.Self.Dimension, p}
	mk := m.marks[k]
	if mk == nil || mk.kind == autoMineKind(name) {
		return
	}
	if c := m.cells[p]; c != nil && c.sent != 0 {
		m.minedOut(w, p)
		return
	}
	m.dropMark(k)
	if miner.Classify(name) != miner.Air && ctx != nil {
		_ = ctx.Say(fmt.Sprintf("Auto Mine: the %s you marked at %d %d %d is now %s, so the mark is gone.",
			plainName(mk.kind), p.X, p.Y, p.Z, plainName(name)))
	}
}

func (m *AutoMine) startDig(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, name string) {
	slot, ok := m.autoMineTool(w, name)
	if !ok {
		return
	}
	swapped := slot != w.Self.HeldSlot
	if swapped {
		if m.homeSlot < 0 {
			m.homeSlot = w.Self.HeldSlot
		}
		equipHotbarSlot(ctx, w, slot)
	}
	m.toolSlot = slot
	ticks, known := breakTicksFor(w, name, w.HeldItem())
	if !known {
		return
	}
	bp := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face, _ := areaExposedFace(w, p.Position, pos)
	m.digSlot, m.digTool = slot, w.ItemName(w.HeldItem())
	m.progress = 0
	if swapped { // the server sees the new tool a tick late
		m.progress = -1 / float64(ticks)
		ticks = max(ticks, 2)
	}
	w.Self.markSyntheticBreak(p.Tick)
	if m.breaker.start(p, bp, ticks, face) {
		m.sentBreak(pos)
	}
}

// goIdle gives the player their own slot back once there is nothing left to dig here.
func (m *AutoMine) goIdle(ctx Ctx, w *World) {
	m.idleFor++
	if m.homeSlot < 0 || m.idleFor < autoMinePlayerHold {
		return
	}
	home := m.homeSlot
	m.homeSlot = -1
	if m.switchBack.Value && w.Self.HeldSlot == m.toolSlot && home != m.toolSlot {
		equipHotbarSlot(ctx, w, home)
	}
}

func (m *AutoMine) OnTick(ctx Ctx, w *World) error {
	m.drawTick++
	if m.dirty && m.drawTick%40 == 0 {
		m.save()
	}
	if m.drawTick%4 != 0 {
		return nil
	}
	return m.draw(ctx, w)
}

// active reports whether there is anything to do.
func (m *AutoMine) active() bool {
	return m.Enabled() && (len(m.marks) > 0 || strings.TrimSpace(m.types.Value) != "")
}

// liveSummary is the one-line status for the web UI.
func (m *AutoMine) liveSummary(w *World) string {
	types := len(m.typeSet())
	if len(m.marks) == 0 && types == 0 {
		return ""
	}
	var parts []string
	if len(m.marks) > 0 {
		parts = append(parts, Count(len(m.marks), "marked block")+" left")
	}
	if types > 0 {
		parts = append(parts, Count(types, "block type"))
	}
	if m.mined > 0 {
		parts = append(parts, fmt.Sprintf("%d mined", m.mined))
	}
	held := 0
	for _, c := range m.cells {
		if c.why != "" && c.why != autoMineBuried {
			held++
		}
	}
	if held > 0 {
		parts = append(parts, fmt.Sprintf("%d held back here", held))
	}
	line := strings.Join(parts, ", ")
	if !m.Enabled() {
		return "Off: " + line
	}
	return line
}
