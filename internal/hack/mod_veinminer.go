package hack

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const maxMineBlocks = 32

type mineJobKind int

const (
	mineJobNone mineJobKind = iota
	mineJobVein
	mineJobTunnel
)

// VeinMiner mines connected ore veins (.vein) or 1x2 forward tunnels (.tunnel <len>)
// at vanilla break timing via server-authoritative PlayerAuthInput.BlockActions.
type VeinMiner struct {
	*Base

	lastBreak    protocol.BlockPos
	hasLastBreak bool

	job             mineJobKind
	veinBlock       string
	queue           []protocol.BlockPos
	breakTool       string
	breaker         blockBreaker
	saidMoveForward bool
}

func init() { Register(func() Module { return NewVeinMiner() }) }

// NewVeinMiner returns a disabled VeinMiner module.
func NewVeinMiner() *VeinMiner {
	return &VeinMiner{
		Base: NewBase("veinminer", "VeinMiner", CatWorld, "Mines ore veins (.vein) or 1x2 tunnels (.tunnel <len>) at vanilla speed."),
	}
}

func (m *VeinMiner) Commands() []string { return []string{".vein", ".tunnel"} }

func (m *VeinMiner) resetAll() {
	m.hasLastBreak = false
	m.cancelJob(false)
	m.breaker.reset()
}

func (m *VeinMiner) cancelJob(abortActive bool) {
	if abortActive {
		m.breaker.abort()
	} else {
		m.breaker.active = false
		m.breaker.ticksRemaining = 0
	}
	m.job = mineJobNone
	m.veinBlock = ""
	m.queue = nil
	m.breakTool = ""
	m.saidMoveForward = false
}

func (m *VeinMiner) syncWorldState(w *World) {
	if w == nil {
		return
	}
	w.Self.setBreaking(breakOwnerVeinMiner, m.job != mineJobNone && m.breaker.active)
	w.Self.setToolJob(toolJobVeinMiner, m.job != mineJobNone)
}

func (m *VeinMiner) requeueFront(pos protocol.BlockPos) {
	for _, existing := range m.queue {
		if existing == pos {
			return
		}
	}
	m.queue = append([]protocol.BlockPos{pos}, m.queue...)
}

func (m *VeinMiner) OnEnable(_ Ctx, w *World) error {
	m.cancelJob(false)
	m.syncWorldState(w)
	return nil
}
func (m *VeinMiner) OnDisable(_ Ctx, w *World) error { m.resetAll(); m.syncWorldState(w); return nil }

func (m *VeinMiner) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.resetAll()
		m.syncWorldState(w)
	}
	return pk, false
}

func (m *VeinMiner) HandleCommand(ctx Ctx, w *World, cmd string, args []string) error {
	if len(args) == 1 && strings.EqualFold(args[0], "stop") {
		m.cancelJob(true)
		m.syncWorldState(w)
		return ctx.Say("Mining stopped.")
	}
	if !m.Enabled() {
		return ctx.Say("VeinMiner is disabled (use .veinminer to enable).")
	}
	switch cmd {
	case ".vein":
		return m.startVein(ctx, w)
	case ".tunnel":
		if len(args) != 1 {
			return ctx.Say("Usage: .tunnel <1-32> | .tunnel stop")
		}
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1 {
			return ctx.Say("Usage: .tunnel <1-32> | .tunnel stop")
		}
		if n > maxMineBlocks {
			n = maxMineBlocks
		}
		return m.startTunnel(ctx, w, n)
	}
	return nil
}

func (m *VeinMiner) startVein(ctx Ctx, w *World) error {
	if !m.hasLastBreak {
		return ctx.Say("Start breaking a block first, then run .vein.")
	}
	name, ok := w.Block(m.lastBreak.X(), m.lastBreak.Y(), m.lastBreak.Z())
	if !ok || name == "" || isAirBlock(name) {
		return ctx.Say("No known block at last break position.")
	}
	if isForbiddenMineBlock(name) {
		return ctx.Say("Refusing to mine forbidden block: " + name)
	}
	if _, known := blockHardness[strings.TrimPrefix(name, "minecraft:")]; !known {
		return ctx.Say("Unknown block hardness: " + name)
	}

	under := underFeetPos(w)
	visited := map[protocol.BlockPos]bool{m.lastBreak: true}
	bfs := []protocol.BlockPos{m.lastBreak}
	var found []protocol.BlockPos

	for len(bfs) > 0 && len(found) < maxMineBlocks {
		cur := bfs[0]
		bfs = bfs[1:]
		if blockCenterDist(w.Self.Pos, cur) > maxBlockReach {
			continue
		}
		if cur != under {
			found = append(found, cur)
		}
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
					if blockCenterDist(w.Self.Pos, nb) > maxBlockReach {
						continue
					}
					nbName, nbOk := w.Block(nb.X(), nb.Y(), nb.Z())
					if nbOk && nbName == name {
						bfs = append(bfs, nb)
					}
				}
			}
		}
	}

	if len(found) == 0 {
		return ctx.Say("No reachable vein blocks found.")
	}
	m.cancelJob(true)
	m.job = mineJobVein
	m.veinBlock = name
	m.queue = found
	m.syncWorldState(w)
	return ctx.Say(fmt.Sprintf("Mining %d %s block(s).", len(found), strings.TrimPrefix(name, "minecraft:")))
}

func (m *VeinMiner) startTunnel(ctx Ctx, w *World, length int) error {
	dx, dz := cardinalForward(w.Self.Yaw)
	feet := w.Self.Feet()
	fx := int32(math.Floor(float64(feet.X())))
	fy := int32(math.Floor(float64(feet.Y())))
	fz := int32(math.Floor(float64(feet.Z())))

	queue := make([]protocol.BlockPos, 0, length*2)
	for step := int32(1); step <= int32(length); step++ {
		tx, tz := fx+dx*step, fz+dz*step
		queue = append(queue,
			protocol.BlockPos{tx, fy + 1, tz},
			protocol.BlockPos{tx, fy, tz},
		)
	}
	m.cancelJob(true)
	m.job = mineJobTunnel
	m.queue = queue
	m.syncWorldState(w)
	return ctx.Say(fmt.Sprintf("Tunnelling %d block(s) forward.", length))
}

func (m *VeinMiner) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w.Self.Dead {
		m.cancelJob(false)
		m.syncWorldState(w)
		return pk, false
	}

	switch p := pk.(type) {
	case *packet.PlayerAction:
		if p.ActionType == protocol.PlayerActionStartBreak {
			m.lastBreak = p.BlockPosition
			m.hasLastBreak = true
		}
		return pk, false
	case *packet.PlayerAuthInput:
		playerStarting := false
		playerBusy := false
		synthetic := w.Self.isSyntheticBreak(p.Tick)
		if actions, ok := p.BlockActions.Value(); ok {
			for _, act := range actions {
				switch act.Action {
				case protocol.PlayerActionStartBreak:
					playerStarting = true
					playerBusy = true
					if !synthetic {
						m.lastBreak = act.BlockPos
						m.hasLastBreak = true
					}
				case protocol.PlayerActionCrackBreak:
					playerBusy = true
				}
			}
		}
		m.stepMining(ctx, w, p, playerStarting, playerBusy)
		m.syncWorldState(w)
		return p, false
	}
	return pk, false
}

func (m *VeinMiner) blockStillMineable(w *World, pos protocol.BlockPos) bool {
	name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
	if !ok || isAirBlock(name) || isForbiddenMineBlock(name) {
		return false
	}
	return m.job != mineJobVein || name == m.veinBlock
}

func (m *VeinMiner) stepMining(ctx Ctx, w *World, p *packet.PlayerAuthInput, playerStarting, playerBusy bool) {
	// Pause cleanly while another module temporarily borrows the hotbar slot or owns the active
	// block breaker: abort and re-queue any in-progress block so it isn't broken with the wrong
	// item or dropped.
	if w.Self.SlotBorrowed() || w.Self.BreakingByOther(breakOwnerVeinMiner) {
		if m.job != mineJobNone && m.breaker.active {
			pos := m.breaker.pos
			m.breaker.abort()
			if m.blockStillMineable(w, pos) {
				m.requeueFront(pos)
			}
		}
		m.breaker.flushAbort(p)
		return
	}
	if m.breaker.flushAbort(p) && m.job == mineJobNone {
		return
	}
	if m.job == mineJobNone {
		return
	}
	if playerStarting {
		if m.breaker.active {
			pos := m.breaker.pos
			m.breaker.active = false
			m.breaker.ticksRemaining = 0
			if m.blockStillMineable(w, pos) {
				m.requeueFront(pos)
			}
		}
		return
	}

	under := underFeetPos(w)
	if m.breaker.active {
		pos := m.breaker.pos
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		invalid := !ok || isAirBlock(name) || isForbiddenMineBlock(name) ||
			pos == under || blockCenterDist(p.Position, pos) > maxBlockReach ||
			(m.job == mineJobVein && name != m.veinBlock) ||
			w.ItemName(w.HeldItem()) != m.breakTool
		finished, destroyed := m.breaker.step(p, invalid)
		if finished && !destroyed && m.blockStillMineable(w, pos) {
			m.requeueFront(pos)
		}
		if finished && destroyed && len(m.queue) == 0 {
			m.job = mineJobNone
		}
		return
	}
	if playerBusy {
		return
	}

	heldName := w.ItemName(w.HeldItem())
	for len(m.queue) > 0 {
		pos := m.queue[0]
		if pos == under {
			m.queue = m.queue[1:]
			continue
		}
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		if !ok || isAirBlock(name) || isForbiddenMineBlock(name) {
			m.queue = m.queue[1:]
			continue
		}
		if m.job == mineJobVein && name != m.veinBlock {
			m.queue = m.queue[1:]
			continue
		}
		ticks, known := vanillaBreakTicks(name, heldName)
		if !known {
			m.queue = m.queue[1:]
			continue
		}
		if blockCenterDist(p.Position, pos) > maxBlockReach {
			if m.job == mineJobTunnel {
				if !m.saidMoveForward {
					m.saidMoveForward = true
					_ = ctx.Say("move forward")
				}
				return
			}
			m.queue = m.queue[1:]
			continue
		}

		m.queue = m.queue[1:]
		m.saidMoveForward = false
		m.breakTool = heldName
		if m.breaker.start(p, pos, ticks) && len(m.queue) == 0 {
			m.job = mineJobNone
		}
		return
	}

	m.job = mineJobNone
}

func cardinalForward(yaw float32) (int32, int32) {
	// Normalize yaw to [0, 360). Minecraft yaw: 0=+Z (South), 90=-X (West), 180=-Z (North), 270=+X (East).
	y := math.Mod(float64(yaw), 360)
	if y < 0 {
		y += 360
	}
	switch {
	case y >= 45 && y < 135:
		return -1, 0
	case y >= 135 && y < 225:
		return 0, -1
	case y >= 225 && y < 315:
		return 1, 0
	default:
		return 0, 1
	}
}

func isForbiddenMineBlock(name string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	return b == "bedrock" || b == "chest" || strings.HasSuffix(b, "_chest") || strings.Contains(b, "spawner")
}

// blockHardness maps common vanilla block names (without "minecraft:") to their hardness.
// Unknown blocks are omitted and skipped.
var blockHardness = map[string]float64{
	"stone":                              1.5,
	"cobblestone":                        2.0,
	"granite":                            1.5,
	"diorite":                            1.5,
	"andesite":                           1.5,
	"tuff":                               1.5,
	"calcite":                            0.75,
	"dripstone_block":                    1.5,
	"deepslate":                          3.0,
	"cobbled_deepslate":                  3.5,
	"netherrack":                         0.4,
	"crimson_nylium":                     0.4,
	"warped_nylium":                      0.4,
	"basalt":                             1.25,
	"smooth_basalt":                      1.25,
	"polished_basalt":                    1.25,
	"blackstone":                         1.5,
	"polished_blackstone":                2.0,
	"polished_blackstone_bricks":         1.5,
	"cracked_polished_blackstone_bricks": 1.5,
	"gilded_blackstone":                  1.5,
	"nether_brick":                       2.0,
	"nether_bricks":                      2.0,
	"red_nether_brick":                   2.0,
	"red_nether_bricks":                  2.0,
	"cracked_nether_bricks":              2.0,
	"chiseled_nether_bricks":             2.0,
	"magma":                              0.5,
	"magma_block":                        0.5,
	"glowstone":                          0.3,
	"shroomlight":                        1.0,
	"nether_wart_block":                  1.0,
	"warped_wart_block":                  1.0,
	"bone_block":                         2.0,
	"end_stone":                          3.0,
	"sandstone":                          0.8,
	"red_sandstone":                      0.8,
	"coal_ore":                           3.0,
	"iron_ore":                           3.0,
	"copper_ore":                         3.0,
	"gold_ore":                           3.0,
	"redstone_ore":                       3.0,
	"lit_redstone_ore":                   3.0,
	"lapis_ore":                          3.0,
	"diamond_ore":                        3.0,
	"emerald_ore":                        3.0,
	"quartz_ore":                         3.0,
	"nether_quartz_ore":                  3.0,
	"nether_gold_ore":                    3.0,
	"deepslate_coal_ore":                 4.5,
	"deepslate_iron_ore":                 4.5,
	"deepslate_copper_ore":               4.5,
	"deepslate_gold_ore":                 4.5,
	"deepslate_redstone_ore":             4.5,
	"lit_deepslate_redstone_ore":         4.5,
	"deepslate_lapis_ore":                4.5,
	"deepslate_diamond_ore":              4.5,
	"deepslate_emerald_ore":              4.5,
	"ancient_debris":                     30.0,
	"obsidian":                           50.0,
	"crying_obsidian":                    50.0,
	"dirt":                               0.5,
	"coarse_dirt":                        0.5,
	"dirt_with_roots":                    0.5,
	"grass_block":                        0.6,
	"podzol":                             0.5,
	"mycelium":                           0.6,
	"mud":                                0.5,
	"clay":                               0.6,
	"gravel":                             0.6,
	"sand":                               0.5,
	"red_sand":                           0.5,
	"soul_sand":                          0.5,
	"soul_soil":                          0.5,
	"snow":                               0.2,
	"oak_log":                            2.0,
	"spruce_log":                         2.0,
	"birch_log":                          2.0,
	"jungle_log":                         2.0,
	"acacia_log":                         2.0,
	"dark_oak_log":                       2.0,
	"mangrove_log":                       2.0,
	"cherry_log":                         2.0,
	"pale_oak_log":                       2.0,
	"crimson_stem":                       2.0,
	"warped_stem":                        2.0,
	"crimson_hyphae":                     2.0,
	"warped_hyphae":                      2.0,
	"oak_planks":                         2.0,
	"spruce_planks":                      2.0,
	"birch_planks":                       2.0,
	"jungle_planks":                      2.0,
	"acacia_planks":                      2.0,
	"dark_oak_planks":                    2.0,
	"mangrove_planks":                    2.0,
	"cherry_planks":                      2.0,
	"pale_oak_planks":                    2.0,
	"planks":                             2.0,
	"oak_leaves":                         0.2,
	"spruce_leaves":                      0.2,
	"birch_leaves":                       0.2,
	"jungle_leaves":                      0.2,
	"acacia_leaves":                      0.2,
	"dark_oak_leaves":                    0.2,
	"mangrove_leaves":                    0.2,
	"cherry_leaves":                      0.2,
	"pale_oak_leaves":                    0.2,
	"azalea_leaves":                      0.2,
	"azalea_leaves_flowered":             0.2,
	"flowering_azalea_leaves":            0.2,
}

var toolMaterialSpeed = map[string]float64{
	"wooden":    2.0,
	"stone":     4.0,
	"iron":      6.0,
	"diamond":   8.0,
	"netherite": 9.0,
	"golden":    12.0,
}

// vanillaBreakTicks returns the vanilla survival break duration in 20 Hz ticks for blockName
// using heldItemName (unenchanted, no status effects, on ground, dry), or (0, false) if
// blockName is not in blockHardness.
func vanillaBreakTicks(blockName, heldItemName string) (int, bool) {
	return breakTicksCalc(nil, blockName, heldItemName, nil)
}

// breakTicksFor returns the vanilla survival break duration in 20 Hz ticks for blockName
// using held, accounting for Efficiency, Haste, Mining Fatigue, underwater (without Aqua
// Affinity), and airborne penalties when available in w.
func breakTicksFor(w *World, blockName string, held protocol.ItemInstance) (int, bool) {
	var heldName string
	if w != nil {
		heldName = w.ItemName(held)
	}
	return breakTicksCalc(w, blockName, heldName, itemEnchants(held))
}

func breakTicksCalc(w *World, blockName, heldItemName string, ench map[int16]int16) (int, bool) {
	b := strings.TrimPrefix(blockName, "minecraft:")
	hardness, ok := blockHardness[b]
	if !ok {
		return 0, false
	}
	return breakTicksWithHardness(w, blockName, heldItemName, ench, hardness), true
}

func breakTicksWithHardness(w *World, blockName, heldItemName string, ench map[int16]int16, hardness float64) int {
	b := strings.TrimPrefix(blockName, "minecraft:")
	if hardness <= 0 {
		return 1
	}

	speed := 1.0
	preferred := preferredTools(blockName)
	held := strings.TrimPrefix(heldItemName, "minecraft:")
	matchedTool := false
	heldTier := 0
	for _, kind := range preferred {
		if r := toolRank(held, kind); r > 0 {
			matchedTool = true
			heldTier = r
			mat := strings.TrimSuffix(held, "_"+kind)
			if s, ok := toolMaterialSpeed[mat]; ok {
				speed = s
			}
			break
		}
	}

	if held == "shears" && matchedTool {
		speed = shearsSpeed(b)
	}
	canHarvest := true
	if len(preferred) > 0 && preferred[0] == "pickaxe" {
		canHarvest = matchedTool && heldTier >= minPickaxeTier(b)
	}

	if matchedTool {
		if lvl := ench[enchantEfficiency]; lvl > 0 {
			speed += float64(int(lvl)*int(lvl) + 1)
		}
	}
	if w != nil {
		if st, ok := w.Effect(packet.EffectHaste); ok && st.Amplifier >= 0 {
			speed *= 1.0 + 0.2*float64(st.Amplifier+1)
		}
		if st, ok := w.Effect(packet.EffectMiningFatigue); ok && st.Amplifier >= 0 {
			n := int(st.Amplifier) + 1
			if n > 4 {
				n = 4
			}
			speed *= math.Pow(0.3, float64(n))
		}
		if playerUnderwater(w) && !hasAquaAffinity(w) {
			speed *= 0.2
		}
		if !playerOnGround(w) {
			speed *= 0.2
		}
	}

	divisor := 30.0
	if !canHarvest {
		divisor = 100.0
	}
	damage := speed / hardness / divisor
	if damage >= 1.0 {
		return 1
	}
	ticks := int(math.Ceil(1.0/damage - 1e-9))
	if ticks < 1 {
		ticks = 1
	}
	return ticks
}

func playerUnderwater(w *World) bool {
	if w == nil || (w.BlockAt == nil && w.BlockStateAt == nil) {
		return false
	}
	eye := w.Self.Pos
	name, ok := w.Block(
		int32(math.Floor(float64(eye.X()))),
		int32(math.Floor(float64(eye.Y()))),
		int32(math.Floor(float64(eye.Z()))),
	)
	if !ok {
		return false
	}
	b := strings.TrimPrefix(name, "minecraft:")
	return b == "water" || b == "flowing_water"
}

func hasAquaAffinity(w *World) bool {
	if w == nil || len(w.Armour) == 0 {
		return false
	}
	helm := w.Armour[0]
	if helm.Stack.NetworkID == 0 || helm.Stack.Count == 0 {
		return false
	}
	return itemEnchants(helm)[enchantAquaAffinity] > 0
}

func playerOnGround(w *World) bool {
	if w == nil {
		return true
	}
	if w.Self.InputData.Present() && w.Self.InputData.Len() > packet.InputFlagStartJumping {
		if w.Self.InputData.Load(packet.InputFlagJumping) || w.Self.InputData.Load(packet.InputFlagStartJumping) {
			return false
		}
	}
	if w.Self.hasOnGround {
		return w.Self.OnGround
	}
	return true
}

// shearsSpeed is the vanilla shears mining speed: 15 on leaves and cobweb, 5 on wool.
func shearsSpeed(b string) float64 {
	switch {
	case strings.Contains(b, "leaves") || b == "web" || b == "cobweb":
		return 15
	case b == "wool" || strings.HasSuffix(b, "_wool"):
		return 5
	}
	return 1
}

func minPickaxeTier(b string) int {
	switch b {
	case "obsidian", "crying_obsidian", "ancient_debris":
		return toolMaterialRank["diamond"]
	case "diamond_ore", "deepslate_diamond_ore", "emerald_ore", "deepslate_emerald_ore",
		"gold_ore", "deepslate_gold_ore", "redstone_ore", "lit_redstone_ore",
		"deepslate_redstone_ore", "lit_deepslate_redstone_ore":
		return toolMaterialRank["iron"]
	case "iron_ore", "deepslate_iron_ore", "copper_ore", "deepslate_copper_ore",
		"lapis_ore", "deepslate_lapis_ore":
		return toolMaterialRank["stone"]
	default:
		return toolMaterialRank["wooden"]
	}
}
