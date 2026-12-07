package hack

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	maxTreeLogs         = 96
	maxTreeLeaves       = 256
	treeAuraRecheckTick = 20
)

// TreeChop chops whole natural trees bottom-up at vanilla break timing while ignoring player builds.
// With "Natural trees only" off it drops every filter and clears any log, stem, wood or hyphae
// block (stripped too) it can reach, plus any leaves when Leaves is on.
type TreeChop struct {
	*Base

	natural *BoolSetting
	aura    *BoolSetting
	leaves  *BoolSetting
	axe     *BoolSetting

	active         bool
	logBlock       string
	wood           string
	logQueue       []protocol.BlockPos
	logSet         map[protocol.BlockPos]bool
	leafQueue      []protocol.BlockPos
	breakingLeaf   bool
	breakTool      string
	breaker        blockBreaker
	saidOutOfReach bool
	lastOutOfReach int

	skipped      map[protocol.BlockPos]bool
	auraCooldown int

	shearing bool // current job clears leaves only (aura while holding shears)
	auraJob  bool // job was started by the aura and stops when the matching tool is put away
}

func init() { Register(func() Module { return NewTreeChop() }) }

// NewTreeChop returns a disabled TreeChop module.
func NewTreeChop() *TreeChop {
	b := NewBase("treechop", "TreeChop", CatWorld, "Chops whole trees at vanilla speed. Natural-only skips player builds; turn it off to clear every log around you.")
	return &TreeChop{
		Base:    b,
		natural: b.Bool("natural", "Natural trees only", true),
		aura:    b.Bool("aura", "Aura (hold axe = chop, shears = shear)", false),
		leaves:  b.Bool("leaves", "Leaves", false),
		axe:     b.Bool("axe", "Auto axe", true),
		skipped: make(map[protocol.BlockPos]bool),
	}
}

func (m *TreeChop) Commands() []string { return []string{".chop"} }

func (m *TreeChop) resetAll() {
	m.cancelJob(false)
	m.breaker.reset()
	m.skipped = make(map[protocol.BlockPos]bool)
	m.auraCooldown = 0
}

func (m *TreeChop) cancelJob(abortActive bool) {
	if abortActive {
		m.breaker.abort()
	} else {
		m.breaker.active = false
		m.breaker.ticksRemaining = 0
	}
	m.active = false
	m.logBlock = ""
	m.wood = ""
	m.logQueue = nil
	m.logSet = nil
	m.leafQueue = nil
	m.breakingLeaf = false
	m.breakTool = ""
	m.saidOutOfReach = false
	m.lastOutOfReach = 0
	m.shearing = false
	m.auraJob = false
}

func (m *TreeChop) finishJob() {
	m.cancelJob(false)
	m.auraCooldown = 0
}

// requeueLog puts an aborted log back into m.logQueue in bottom-up (Y ascending) order so
// temporary interruptions (stepping out of reach, standing on the stump, AutoEat) never lose it.
func (m *TreeChop) requeueLog(pos protocol.BlockPos) {
	for _, existing := range m.logQueue {
		if existing == pos {
			return
		}
	}
	idx := len(m.logQueue)
	for i, existing := range m.logQueue {
		if pos.Y() <= existing.Y() {
			idx = i
			break
		}
	}
	m.logQueue = append(m.logQueue, protocol.BlockPos{})
	copy(m.logQueue[idx+1:], m.logQueue[idx:])
	m.logQueue[idx] = pos
	if m.logSet == nil {
		m.logSet = make(map[protocol.BlockPos]bool)
	}
	m.logSet[pos] = true
}

func (m *TreeChop) syncWorldState(w *World) {
	if w == nil {
		return
	}
	w.Self.setBreaking(breakOwnerTreeChop, m.active && m.breaker.active)
	w.Self.setToolJob(toolJobTreeChop, m.active)
}

func (m *TreeChop) OnEnable(_ Ctx, w *World) error  { m.resetAll(); m.syncWorldState(w); return nil }
func (m *TreeChop) OnDisable(_ Ctx, w *World) error { m.resetAll(); m.syncWorldState(w); return nil }

func (m *TreeChop) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.resetAll()
		m.syncWorldState(w)
	case *packet.SetHealth:
		if p.Health <= 0 {
			m.resetAll()
			m.syncWorldState(w)
		}
	}
	return pk, false
}

func (m *TreeChop) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 1 && strings.EqualFold(args[0], "stop") {
		m.cancelJob(true)
		m.syncWorldState(w)
		return ctx.Say("TreeChop stopped.")
	}
	if len(args) == 0 {
		if !m.Enabled() {
			return ctx.Say("TreeChop: disabled.")
		}
		if !m.active {
			return ctx.Say(fmt.Sprintf("TreeChop: idle (natural=%v, aura=%v, leaves=%v, axe=%v).", m.natural.Value, m.aura.Value, m.leaves.Value, m.axe.Value))
		}
		if m.shearing {
			left := len(m.leafQueue)
			if m.breaker.active {
				left++
			}
			return ctx.Say(fmt.Sprintf("TreeChop: shearing leaves (%d left).", left))
		}
		logsLeft := len(m.logQueue)
		leavesLeft := len(m.leafQueue)
		if m.breaker.active {
			if m.breakingLeaf {
				leavesLeft++
			} else {
				logsLeft++
			}
		}
		return ctx.Say(fmt.Sprintf("TreeChop: chopping %s (%d logs, %d leaves left).", strings.TrimPrefix(m.logBlock, "minecraft:"), logsLeft, leavesLeft))
	}
	return ctx.Say("Usage: .chop | .chop stop")
}

func (m *TreeChop) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w.Self.Dead {
		m.resetAll()
		m.syncWorldState(w)
		return pk, false
	}

	switch p := pk.(type) {
	case *packet.PlayerAction:
		if p.ActionType == protocol.PlayerActionStartBreak {
			m.tryTrigger(ctx, w, p.BlockPosition)
			m.syncWorldState(w)
		}
		return pk, false
	case *packet.PlayerAuthInput:
		playerStarting := false
		playerBusy := false
		synthetic := w.Self.isSyntheticBreak(p.Tick)
		var clientDestroyed []protocol.BlockPos
		if actions, ok := p.BlockActions.Value(); ok {
			for _, act := range actions {
				switch act.Action {
				case protocol.PlayerActionStartBreak:
					playerStarting = true
					playerBusy = true
					if !synthetic {
						m.tryTrigger(ctx, w, act.BlockPos)
					}
				case protocol.PlayerActionCrackBreak:
					playerBusy = true
				case protocol.PlayerActionPredictDestroyBlock:
					if !synthetic {
						clientDestroyed = append(clientDestroyed, act.BlockPos)
					}
				}
			}
		}
		m.stepChopping(ctx, w, p, playerStarting, playerBusy, clientDestroyed)
		m.syncWorldState(w)
		return p, false
	}
	return pk, false
}

func (m *TreeChop) tryTrigger(ctx Ctx, w *World, pos protocol.BlockPos) {
	name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
	if !ok || name == "" {
		return
	}
	if !m.natural.Value {
		wood, isLog := anyWoodLog(name)
		if !isLog || (m.active && m.logSet[pos]) {
			return
		}
		m.startJob(ctx, w, name, wood, collectTreeCluster(w, pos, name))
		return
	}
	if isStrippedLogName(name) {
		m.saySkippedOnce(ctx, pos)
		return
	}
	wood, isLog := treeLogWood(name)
	if !isLog {
		return
	}
	if m.active && m.logSet[pos] {
		return
	}
	cluster := collectTreeCluster(w, pos, name)
	if !validateNaturalTree(w, cluster, wood) {
		m.saySkippedOnce(ctx, pos)
		return
	}
	m.startJob(ctx, w, name, wood, cluster)
}

func (m *TreeChop) saySkippedOnce(ctx Ctx, pos protocol.BlockPos) {
	if m.skipped[pos] {
		return
	}
	if len(m.skipped) > 512 {
		m.skipped = make(map[protocol.BlockPos]bool)
	}
	m.skipped[pos] = true
	_ = ctx.Say("Not a natural tree, skipped")
}

func (m *TreeChop) startJob(ctx Ctx, w *World, logBlock, wood string, cluster []protocol.BlockPos) {
	m.cancelJob(true)
	m.equipBestAxe(ctx, w)

	sort.Slice(cluster, func(i, j int) bool {
		a, b := cluster[i], cluster[j]
		if a.Y() != b.Y() {
			return a.Y() < b.Y()
		}
		da, db := blockCenterDist(w.Self.Pos, a), blockCenterDist(w.Self.Pos, b)
		if da != db {
			return da < db
		}
		if a.X() != b.X() {
			return a.X() < b.X()
		}
		return a.Z() < b.Z()
	})

	logSet := make(map[protocol.BlockPos]bool, len(cluster))
	for _, pos := range cluster {
		logSet[pos] = true
	}

	var leafQueue []protocol.BlockPos
	if m.leaves.Value {
		leafQueue = collectTreeLeaves(w, cluster, func(name string, states map[string]any) bool { return m.leafOK(name, states, wood) })
		sort.Slice(leafQueue, func(i, j int) bool {
			return blockCenterDist(w.Self.Pos, leafQueue[i]) < blockCenterDist(w.Self.Pos, leafQueue[j])
		})
	}

	m.active = true
	m.logBlock = logBlock
	m.wood = wood
	m.logQueue = cluster
	m.logSet = logSet
	m.leafQueue = leafQueue
	m.breakingLeaf = false
	m.saidOutOfReach = false
	m.lastOutOfReach = 0
}

func (m *TreeChop) equipBestAxe(ctx Ctx, w *World) {
	if !m.axe.Value || w.Self.SlotBorrowed() {
		return
	}
	slot := bestHotbarTool(w, []string{"axe"})
	if slot >= 0 && slot != w.Self.HeldSlot {
		equipHotbarSlot(ctx, w, slot)
	}
}

func (m *TreeChop) stepChopping(ctx Ctx, w *World, p *packet.PlayerAuthInput, playerStarting, playerBusy bool, clientDestroyed []protocol.BlockPos) {
	// Pause cleanly while another module temporarily borrows the hotbar slot (AutoEat, AutoPotion,
	// AutoTorch, AutoFarm, AutoWeapon) or owns the active block breaker: abort and re-queue any
	// in-progress block without cancelling auraJob or yanking the hotbar slot back.
	if w.Self.SlotBorrowed() || w.Self.BreakingByOther(breakOwnerTreeChop) {
		if m.active && m.breaker.active {
			pos := m.breaker.pos
			wasLeaf := m.breakingLeaf
			m.breaker.abort()
			if wasLeaf {
				if name, states, ok := w.BlockState(pos.X(), pos.Y(), pos.Z()); ok && m.leafOK(name, states, m.wood) {
					m.leafQueue = append([]protocol.BlockPos{pos}, m.leafQueue...)
				}
			} else if name, ok := w.Block(pos.X(), pos.Y(), pos.Z()); ok && name == m.logBlock {
				m.requeueLog(pos)
			}
		}
		m.breaker.flushAbort(p)
		return
	}

	held := heldTreeTool(w)
	if m.active && m.auraJob && held != m.jobTool() {
		m.cancelJob(true) // tool put away: stop the aura job
	}
	if m.breaker.flushAbort(p) && !m.active {
		return
	}
	if len(clientDestroyed) > 0 && m.active {
		for _, dp := range clientDestroyed {
			if m.breaker.active && m.breaker.pos == dp {
				m.breaker.active = false
				m.breaker.ticksRemaining = 0
			}
			for i := 0; i < len(m.logQueue); i++ {
				if m.logQueue[i] == dp {
					m.logQueue = append(m.logQueue[:i], m.logQueue[i+1:]...)
					break
				}
			}
		}
	}
	if playerStarting {
		// The player's own StartBreak resets the server's active break target; clear and re-queue
		// our in-progress log so we cleanly send a fresh StartBreak once the player finishes.
		if m.active && m.breaker.active {
			pos := m.breaker.pos
			wasLeaf := m.breakingLeaf
			m.breaker.active = false
			m.breaker.ticksRemaining = 0
			if !wasLeaf {
				if name, ok := w.Block(pos.X(), pos.Y(), pos.Z()); ok && name == m.logBlock {
					m.requeueLog(pos)
				}
			}
		}
		return
	}
	if !m.active {
		if m.aura.Value && !playerBusy && held != "" {
			if m.auraCooldown > 0 {
				m.auraCooldown--
				return
			}
			if held == "shears" {
				m.scanShear(w, p.Position)
			} else {
				m.scanAura(ctx, w, p.Position, nil)
			}
			if m.active {
				m.auraJob = true
			} else {
				m.auraCooldown = treeAuraRecheckTick
				return
			}
		}
		if !m.active {
			return
		}
	}

	under := underFeetPos(w)
	if m.breaker.active {
		pos := m.breaker.pos
		name, states, ok := w.BlockState(pos.X(), pos.Y(), pos.Z())
		invalid := !ok || isAirBlock(name) || isForbiddenMineBlock(name) ||
			pos == under || blockCenterDist(p.Position, pos) > maxBlockReach
		if !invalid {
			if m.breakingLeaf {
				invalid = !m.leafOK(name, states, m.wood)
			} else {
				invalid = name != m.logBlock
				if !invalid {
					curTool := w.ItemName(w.HeldItem())
					if curTool != m.breakTool {
						// Held tool changed mid-break: abort and re-queue so the break uses
						// accurate vanilla timing for the current tool (avoids server reject).
						invalid = true
					}
				}
			}
		}
		finished, destroyed := m.breaker.step(p, invalid)
		if finished && !destroyed && !m.breakingLeaf && ok && name == m.logBlock {
			// Aborted while the log is still intact (e.g. stepped out of reach, stood on it,
			// or switched tools): put it back in the queue so it isn't permanently dropped.
			m.requeueLog(pos)
		}
		if finished && destroyed && len(m.logQueue) == 0 && len(m.leafQueue) == 0 {
			m.finishJob()
		}
		return
	}

	if playerBusy {
		// Don't inject a synthetic StartBreak on top of the player's own CrackBreak ticks.
		return
	}

	// Prune logs that are no longer valid, keeping logs the player is temporarily standing on.
	kept := m.logQueue[:0]
	for _, pos := range m.logQueue {
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		if !ok || isAirBlock(name) || isForbiddenMineBlock(name) || name != m.logBlock {
			continue
		}
		kept = append(kept, pos)
	}
	m.logQueue = kept

	if len(m.logQueue) > 0 {
		idx := -1
		for i, pos := range m.logQueue {
			if pos != under && blockCenterDist(p.Position, pos) <= maxBlockReach {
				idx = i
				break
			}
		}
		if idx < 0 {
			n := len(m.logQueue)
			if !m.saidOutOfReach || m.lastOutOfReach != n {
				m.saidOutOfReach = true
				m.lastOutOfReach = n
				_ = ctx.Say(fmt.Sprintf("%d logs left out of reach", n))
			}
			// In aura mode, don't stall forever on unreachable logs of a previous tree:
			// periodically look for another reachable tree while keeping this tree ready
			// to resume if the player moves closer instead.
			if m.aura.Value && held == "axe" {
				if m.auraCooldown > 0 {
					m.auraCooldown--
					return
				}
				if m.scanAura(ctx, w, p.Position, m.logSet) {
					m.auraJob = true
					m.breaker.flushAbort(p)
				} else {
					m.auraCooldown = treeAuraRecheckTick
				}
			}
			return
		}

		pos := m.logQueue[idx]
		m.logQueue = append(m.logQueue[:idx], m.logQueue[idx+1:]...)
		m.saidOutOfReach = false
		m.lastOutOfReach = 0
		m.equipBestAxe(ctx, w)

		heldName := w.ItemName(w.HeldItem())
		ticks, known := vanillaBreakTicks(m.logBlock, heldName)
		if !known {
			return
		}
		m.breakingLeaf = false
		m.breakTool = heldName
		m.breaker.flushAbort(p)
		if m.breaker.start(p, pos, ticks) && len(m.logQueue) == 0 && len(m.leafQueue) == 0 {
			m.finishJob()
		}
		return
	}

	// Logs are done; break natural leaves within reach if enabled (always when shearing).
	if (m.leaves.Value || m.shearing) && len(m.leafQueue) > 0 {
		heldName := w.ItemName(w.HeldItem())
		for len(m.leafQueue) > 0 {
			pos := m.leafQueue[0]
			m.leafQueue = m.leafQueue[1:]
			if pos == under || blockCenterDist(p.Position, pos) > maxBlockReach {
				continue
			}
			name, states, ok := w.BlockState(pos.X(), pos.Y(), pos.Z())
			if !ok || isAirBlock(name) || isForbiddenMineBlock(name) || !m.leafOK(name, states, m.wood) {
				continue
			}
			ticks, known := vanillaBreakTicks(name, heldName)
			if !known {
				continue
			}
			m.breakingLeaf = true
			m.breakTool = heldName
			m.breaker.flushAbort(p)
			if m.breaker.start(p, pos, ticks) && len(m.leafQueue) == 0 {
				m.finishJob()
			}
			return
		}
	}

	m.finishJob()
}

func (m *TreeChop) scanAura(ctx Ctx, w *World, eye mgl32.Vec3, exclude map[protocol.BlockPos]bool) bool {
	cx := int32(math.Floor(float64(eye.X())))
	cy := int32(math.Floor(float64(eye.Y())))
	cz := int32(math.Floor(float64(eye.Z())))
	r := int32(math.Ceil(maxBlockReach))
	under := underFeetPos(w)

	checked := make(map[protocol.BlockPos]bool)
	bestDist := math.Inf(1)
	var bestCluster []protocol.BlockPos
	var bestName, bestWood string

	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				pos := protocol.BlockPos{cx + dx, cy + dy, cz + dz}
				if checked[pos] || exclude[pos] || pos == under || blockCenterDist(eye, pos) > maxBlockReach {
					continue
				}
				name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
				if !ok || name == "" {
					continue
				}
				wood, isLog := treeLogWood(name)
				if !m.natural.Value {
					wood, isLog = anyWoodLog(name)
				}
				if !isLog {
					continue
				}
				cluster := collectTreeCluster(w, pos, name)
				excluded := false
				for _, p := range cluster {
					checked[p] = true
					if exclude[p] {
						excluded = true
					}
				}
				if excluded {
					continue
				}
				if m.natural.Value && !validateNaturalTree(w, cluster, wood) {
					continue
				}
				baseDist, ok := nearestBaseDistInReach(eye, cluster, under, !m.natural.Value)
				if !ok {
					continue
				}
				if baseDist < bestDist {
					bestDist = baseDist
					bestCluster = cluster
					bestName = name
					bestWood = wood
				}
			}
		}
	}

	if len(bestCluster) > 0 {
		m.startJob(ctx, w, bestName, bestWood, bestCluster)
		return true
	}
	return false
}

// leafOK reports whether a leaf block belongs to the current job: natural matching leaves in
// natural mode (natural leaves of any tree when shearing), any leaves at all otherwise.
func (m *TreeChop) leafOK(name string, states map[string]any, wood string) bool {
	if !m.natural.Value {
		return isAnyLeaf(name)
	}
	if m.shearing {
		return isAnyLeaf(name) && notPersistent(states)
	}
	return isNaturalMatchingLeaf(name, states, wood)
}

// heldTreeTool is "axe" or "shears" when the player holds one, else "".
func heldTreeTool(w *World) string {
	held := w.ItemName(w.HeldItem())
	switch {
	case toolRank(held, "shears") > 0:
		return "shears"
	case toolRank(held, "axe") > 0:
		return "axe"
	}
	return ""
}

func (m *TreeChop) jobTool() string {
	if m.shearing {
		return "shears"
	}
	return "axe"
}

// scanShear queues every leaf block in reach (natural leaves only in natural mode), nearest first.
func (m *TreeChop) scanShear(w *World, eye mgl32.Vec3) {
	cx := int32(math.Floor(float64(eye.X())))
	cy := int32(math.Floor(float64(eye.Y())))
	cz := int32(math.Floor(float64(eye.Z())))
	r := int32(math.Ceil(maxBlockReach))
	under := underFeetPos(w)
	m.shearing = true // leafOK below uses the shearing rules
	var found []protocol.BlockPos
	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				pos := protocol.BlockPos{cx + dx, cy + dy, cz + dz}
				if pos == under || blockCenterDist(eye, pos) > maxBlockReach {
					continue
				}
				name, states, ok := w.BlockState(pos.X(), pos.Y(), pos.Z())
				if ok && m.leafOK(name, states, "") {
					found = append(found, pos)
				}
			}
		}
	}
	if len(found) == 0 {
		m.shearing = false
		return
	}
	sort.Slice(found, func(i, j int) bool { return blockCenterDist(eye, found[i]) < blockCenterDist(eye, found[j]) })
	if len(found) > maxTreeLeaves {
		found = found[:maxTreeLeaves]
	}
	m.active = true
	m.logBlock, m.wood = "", ""
	m.logQueue, m.logSet = nil, nil
	m.leafQueue = found
	m.breakingLeaf = false
}

func notPersistent(states map[string]any) bool {
	if states == nil {
		return false
	}
	switch p := states["persistent_bit"].(type) {
	case bool:
		return !p
	case uint8:
		return p == 0
	case int:
		return p == 0
	case int32:
		return p == 0
	}
	return false
}

func isAnyLeaf(name string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	return strings.HasSuffix(b, "_leaves") || b == "azalea_leaves_flowered"
}

// anyWoodLog accepts every log-like block (logs, stems, wood, hyphae, stripped or not) for
// no-filter mode and returns its wood type.
func anyWoodLog(name string) (string, bool) {
	b := strings.TrimPrefix(strings.TrimPrefix(name, "minecraft:"), "stripped_")
	for _, suf := range []string{"_log", "_stem", "_wood", "_hyphae"} {
		if wood := strings.TrimSuffix(b, suf); wood != b && wood != "" {
			return wood, true
		}
	}
	return "", false
}

func init() {
	// Break times for the extra blocks no-filter mode chops (all hardness 2, like logs).
	for _, wood := range []string{"oak", "spruce", "birch", "jungle", "acacia", "dark_oak", "mangrove", "cherry", "pale_oak"} {
		for _, n := range []string{wood + "_wood", "stripped_" + wood + "_log", "stripped_" + wood + "_wood"} {
			blockHardness[n] = 2.0
		}
	}
	for _, wood := range []string{"crimson", "warped"} {
		for _, n := range []string{wood + "_hyphae", "stripped_" + wood + "_stem", "stripped_" + wood + "_hyphae"} {
			blockHardness[n] = 2.0
		}
	}
}

// nearestBaseDistInReach is the distance to the closest reachable bottom log of cluster,
// falling back to the closest reachable log of any height when the base is out of reach
// (e.g. player standing on a ledge or on top of the stump) or when anyLog is set.
func nearestBaseDistInReach(eye mgl32.Vec3, cluster []protocol.BlockPos, under protocol.BlockPos, anyLog bool) (float64, bool) {
	minY := cluster[0].Y()
	for _, p := range cluster[1:] {
		if p.Y() < minY {
			minY = p.Y()
		}
	}
	bestBase := math.Inf(1)
	foundBase := false
	bestAny := math.Inf(1)
	foundAny := false
	for _, p := range cluster {
		if p == under {
			continue
		}
		d := blockCenterDist(eye, p)
		if d > maxBlockReach {
			continue
		}
		if d < bestAny {
			bestAny = d
			foundAny = true
		}
		if !anyLog && p.Y() == minY && d < bestBase {
			bestBase = d
			foundBase = true
		}
	}
	if !anyLog && foundBase {
		return bestBase, true
	}
	return bestAny, foundAny
}

func collectTreeCluster(w *World, start protocol.BlockPos, logName string) []protocol.BlockPos {
	visited := map[protocol.BlockPos]bool{start: true}
	bfs := []protocol.BlockPos{start}
	cluster := make([]protocol.BlockPos, 0, 16)

	for len(bfs) > 0 && len(cluster) < maxTreeLogs {
		cur := bfs[0]
		bfs = bfs[1:]
		cluster = append(cluster, cur)
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for dz := int32(-1); dz <= 1; dz++ {
					if dx == 0 && dy == 0 && dz == 0 {
						continue
					}
					nb := protocol.BlockPos{cur.X() + dx, cur.Y() + dy, cur.Z() + dz}
					if visited[nb] {
						continue
					}
					visited[nb] = true
					nbName, nbOk := w.Block(nb.X(), nb.Y(), nb.Z())
					if nbOk && nbName == logName {
						bfs = append(bfs, nb)
					}
				}
			}
		}
	}
	return cluster
}

func validateNaturalTree(w *World, cluster []protocol.BlockPos, wood string) bool {
	if len(cluster) == 0 {
		return false
	}

	minY := cluster[0].Y()
	for _, pos := range cluster[1:] {
		if pos.Y() < minY {
			minY = pos.Y()
		}
	}

	hasNaturalLeaf := false
	hasAxis := false
	var nonY []protocol.BlockPos

	for _, pos := range cluster {
		// Rule 2: lowest log(s) must sit on natural tree ground (or air directly above
		// natural tree ground, so partially chopped trunks can still be finished).
		if pos.Y() == minY {
			if !hasNaturalGroundBelow(w, pos, wood) {
				return false
			}
		}

		// Rule 1 & Rule 3: inspect 26-neighbours for natural leaves and build blocks.
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for dz := int32(-1); dz <= 1; dz++ {
					if dx == 0 && dy == 0 && dz == 0 {
						continue
					}
					nbName, nbStates, nbOk := w.BlockState(pos.X()+dx, pos.Y()+dy, pos.Z()+dz)
					if !nbOk || nbName == "" {
						continue
					}
					if isBuildWoodBlock(nbName) {
						return false
					}
					if !hasNaturalLeaf && isNaturalMatchingLeaf(nbName, nbStates, wood) {
						hasNaturalLeaf = true
					}
				}
			}
		}

		// Rule 4: record pillar_axis when available.
		_, states, _ := w.BlockState(pos.X(), pos.Y(), pos.Z())
		if states != nil {
			if axis, ok := states["pillar_axis"].(string); ok && axis != "" {
				hasAxis = true
				if axis != "y" {
					nonY = append(nonY, pos)
				}
			}
		}
	}

	if !hasNaturalLeaf {
		return false
	}
	if hasAxis && len(nonY) > 0 {
		if len(nonY)*5 > len(cluster) {
			return false
		}
		for _, pos := range nonY {
			if !touchesNaturalLeaves(w, pos, wood) {
				return false
			}
		}
	}
	return true
}

func touchesNaturalLeaves(w *World, pos protocol.BlockPos, wood string) bool {
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-1); dy <= 1; dy++ {
			for dz := int32(-1); dz <= 1; dz++ {
				if dx == 0 && dy == 0 && dz == 0 {
					continue
				}
				nbName, nbStates, nbOk := w.BlockState(pos.X()+dx, pos.Y()+dy, pos.Z()+dz)
				if nbOk && isNaturalMatchingLeaf(nbName, nbStates, wood) {
					return true
				}
			}
		}
	}
	return false
}

func collectTreeLeaves(w *World, cluster []protocol.BlockPos, match func(name string, states map[string]any) bool) []protocol.BlockPos {
	if len(cluster) == 0 {
		return nil
	}
	minX, maxX := cluster[0].X(), cluster[0].X()
	minY, maxY := cluster[0].Y(), cluster[0].Y()
	minZ, maxZ := cluster[0].Z(), cluster[0].Z()
	for _, p := range cluster[1:] {
		if p.X() < minX {
			minX = p.X()
		}
		if p.X() > maxX {
			maxX = p.X()
		}
		if p.Y() < minY {
			minY = p.Y()
		}
		if p.Y() > maxY {
			maxY = p.Y()
		}
		if p.Z() < minZ {
			minZ = p.Z()
		}
		if p.Z() > maxZ {
			maxZ = p.Z()
		}
	}
	const pad = 4

	visited := make(map[protocol.BlockPos]bool)
	var bfs []protocol.BlockPos
	for _, pos := range cluster {
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for dz := int32(-1); dz <= 1; dz++ {
					if dx == 0 && dy == 0 && dz == 0 {
						continue
					}
					nb := protocol.BlockPos{pos.X() + dx, pos.Y() + dy, pos.Z() + dz}
					if visited[nb] {
						continue
					}
					visited[nb] = true
					nbName, nbStates, nbOk := w.BlockState(nb.X(), nb.Y(), nb.Z())
					if nbOk && match(nbName, nbStates) {
						bfs = append(bfs, nb)
					}
				}
			}
		}
	}

	var out []protocol.BlockPos
	for len(bfs) > 0 && len(out) < maxTreeLeaves {
		cur := bfs[0]
		bfs = bfs[1:]
		out = append(out, cur)
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				for dz := int32(-1); dz <= 1; dz++ {
					if dx == 0 && dy == 0 && dz == 0 {
						continue
					}
					nb := protocol.BlockPos{cur.X() + dx, cur.Y() + dy, cur.Z() + dz}
					if visited[nb] {
						continue
					}
					if nb.X() < minX-pad || nb.X() > maxX+pad ||
						nb.Y() < minY-pad || nb.Y() > maxY+pad ||
						nb.Z() < minZ-pad || nb.Z() > maxZ+pad {
						continue
					}
					visited[nb] = true
					nbName, nbStates, nbOk := w.BlockState(nb.X(), nb.Y(), nb.Z())
					if nbOk && match(nbName, nbStates) {
						bfs = append(bfs, nb)
					}
				}
			}
		}
	}
	return out
}

func treeLogWood(name string) (string, bool) {
	b := strings.TrimPrefix(name, "minecraft:")
	if strings.HasPrefix(b, "stripped_") || !strings.HasSuffix(b, "_log") {
		return "", false
	}
	wood := strings.TrimSuffix(b, "_log")
	if wood == "" {
		return "", false
	}
	return wood, true
}

func isStrippedLogName(name string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	return strings.HasPrefix(b, "stripped_") && (strings.HasSuffix(b, "_log") || strings.HasSuffix(b, "_wood"))
}

func isNaturalMatchingLeaf(name string, states map[string]any, wood string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	matches := b == wood+"_leaves"
	if !matches && wood == "oak" {
		matches = b == "azalea_leaves" || b == "azalea_leaves_flowered" || b == "flowering_azalea_leaves"
	}
	if !matches || states == nil {
		return false
	}
	v, ok := states["persistent_bit"]
	if !ok {
		return false
	}
	switch p := v.(type) {
	case bool:
		return !p
	case uint8:
		return p == 0
	case int:
		return p == 0
	case int32:
		return p == 0
	default:
		return false
	}
}

// hasNaturalGroundBelow checks that pos rests on natural tree ground, or sits over an air
// gap (up to 8 blocks) directly above natural tree ground (a tree already chopped bottom-up).
func hasNaturalGroundBelow(w *World, pos protocol.BlockPos, wood string) bool {
	for dy := int32(1); dy <= 9; dy++ {
		below, ok := w.Block(pos.X(), pos.Y()-dy, pos.Z())
		if !ok {
			return false
		}
		if isNaturalTreeGround(below, wood) {
			return true
		}
		if !isAirBlock(below) {
			return false
		}
	}
	return false
}

func isNaturalTreeGround(name, wood string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "dirt", "grass_block", "podzol", "coarse_dirt", "rooted_dirt", "dirt_with_roots",
		"mud", "moss_block", "pale_moss_block", "mycelium":
		return true
	case "water", "flowing_water", "mangrove_roots", "muddy_mangrove_roots":
		return wood == "mangrove"
	default:
		return false
	}
}

func isBuildWoodBlock(name string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	if strings.HasPrefix(b, "stripped_") && (strings.HasSuffix(b, "_log") || strings.HasSuffix(b, "_wood") ||
		strings.HasSuffix(b, "_stem") || strings.HasSuffix(b, "_hyphae")) {
		return true
	}
	if strings.HasSuffix(b, "_wood") || b == "planks" || strings.HasSuffix(b, "_planks") {
		return true
	}
	switch b {
	case "fence", "wooden_door", "wooden_slab", "double_wooden_slab", "trapdoor":
		return true
	}
	return strings.HasSuffix(b, "_stairs") || strings.HasSuffix(b, "_slab") ||
		strings.HasSuffix(b, "_fence") || strings.HasSuffix(b, "_fence_gate") ||
		strings.HasSuffix(b, "_door") || strings.HasSuffix(b, "_trapdoor")
}
