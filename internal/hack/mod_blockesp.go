package hack

import (
	"fmt"
	"image/color"
	"math"
	"sort"
	"strings"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	blockespBoxNS          uint64  = uint64(0x4245) << 48
	blockespFaceBaseNS     uint64  = 0x4246 // 0x4246..0x424B for faces 0..5
	blockespFrameNS        uint64  = uint64(0x424C) << 48
	blockespIDMask         uint64  = 0x0000FFFFFFFFFFFF
	blockespMaxPerPacket           = 128
	blockespCadence                = 6
	blockespLODDist        float32 = 20
	blockespBoxDist        float32 = 32
	blockespScanMoveThresh float32 = 2.0
	blockespFaceMoveThresh float32 = 0.75
)

var (
	blockespColorLava    = color.RGBA{R: 255, G: 70, B: 15, A: 255}
	blockespColorChest   = color.RGBA{R: 255, G: 185, B: 35, A: 255}
	blockespColorEnder   = color.RGBA{R: 205, G: 80, B: 255, A: 255}
	blockespColorSpawner = color.RGBA{R: 255, G: 45, B: 200, A: 255}
	blockespColorHopper  = color.RGBA{R: 170, G: 185, B: 205, A: 255}
	blockespColorCustom  = color.RGBA{R: 50, G: 255, B: 190, A: 255}
)

var blockespCustomPalette = []color.RGBA{
	{R: 50, G: 255, B: 190, A: 255},
	{R: 110, G: 215, B: 255, A: 255},
	{R: 255, G: 120, B: 210, A: 255},
	{R: 180, G: 255, B: 85, A: 255},
	{R: 255, G: 220, B: 90, A: 255},
	{R: 175, G: 140, B: 255, A: 255},
}

type blockespCoord struct {
	x, y, z int32
}

type blockespFilterKey struct {
	lava     bool
	chests   bool
	ores     bool
	spawners bool
	blocks   string
}

type blockespShapeSig struct {
	dim   int32
	col   color.RGBA
	pos   mgl32.Vec3
	rot   mgl32.Vec3
	style string
}

// BlockESP draws exact hollow zero-shading 3D outlines around selectable blocks
// (lava, chests/storage, ores, spawners, and custom comma-separated block lists).
type BlockESP struct {
	*Base
	rangeS          *FloatSetting
	style           *EnumSetting
	lava            *BoolSetting
	lavaSurfaceOnly *BoolSetting
	lavaSkipOcean   *BoolSetting
	chests          *BoolSetting
	ores            *BoolSetting
	spawners        *BoolSetting
	blocks          *StringSetting
	maxBlocks       *IntSetting

	tick       uint64
	active     map[uint64]blockespShapeSig
	cacheKey   blockespFilterKey
	cacheBuilt bool
	cacheMap   map[uint32]color.RGBA
	cachePrio  map[uint32]uint8
	cacheLava  map[uint32]bool

	dirty               bool
	hasScan             bool
	scanRev             uint64
	scanDim             int32
	scanOrigin          mgl32.Vec3
	scanRadius          float32
	scanKey             blockespFilterKey
	scanHits            []BlockHit
	hasEval             bool
	lastEvalEye         mgl32.Vec3
	lastEvalStyle       string
	lastEvalLimit       int
	lastEvalLavaSurface bool
	lastEvalLavaOcean   bool
}

func init() { Register(func() Module { return NewBlockESP() }) }

// NewBlockESP returns a disabled BlockESP module.
func NewBlockESP() *BlockESP {
	b := NewBase("blockesp", "BlockESP", CatRender, "Draws hollow 3D outlines on selectable blocks (lava, chests, ores, spawners, or custom).")
	return &BlockESP{
		Base:            b,
		rangeS:          b.Float("range", "Range", 32, 8, 64, 4),
		style:           b.Enum("style", "Outline Style", "3d", "3d", "cube", "frame", "box"),
		lava:            b.Bool("lava", "Lava", true),
		lavaSurfaceOnly: b.Bool("lava_surface_only", "Lava Surface Only", true),
		lavaSkipOcean:   b.Bool("lava_skip_ocean", "Skip Nether Lava Sea", true),
		chests:          b.Bool("chests", "Chests & Storage", true),
		ores:            b.Bool("ores", "Ores", false),
		spawners:        b.Bool("spawners", "Spawners & Vaults", true),
		blocks:          b.textSetting("blocks", "Custom Blocks", ""),
		maxBlocks:       b.Int("max_blocks", "Max Blocks", 120, 10, 400),
		active:          map[uint64]blockespShapeSig{},
	}
}

func (m *BlockESP) Commands() []string { return []string{".blockesp"} }

func (m *BlockESP) HandleCommand(ctx Ctx, _ *World, _ string, args []string) error {
	if len(args) == 0 || strings.EqualFold(args[0], "list") || strings.EqualFold(args[0], "status") {
		custom := strings.TrimSpace(m.blocks.Value)
		if custom == "" {
			custom = "(none)"
		}
		return ctx.Say(fmt.Sprintf(
			"BlockESP [%s] style=%s range=%.0f lava=%v chests=%v ores=%v spawners=%v custom=%s",
			onOff(m.Enabled()), m.style.Value, m.rangeS.Value,
			m.lava.Value, m.chests.Value, m.ores.Value, m.spawners.Value, custom,
		))
	}

	sub := strings.ToLower(args[0])
	switch sub {
	case "add":
		if len(args) < 2 {
			return ctx.Say("Usage: .blockesp add <block> [block2 ...]")
		}
		cur := blockespParseCustomTokens(m.blocks.Value)
		existing := make(map[string]bool, len(cur))
		for _, tok := range cur {
			existing[tok] = true
		}
		var added []string
		for _, raw := range args[1:] {
			for _, part := range strings.Split(raw, ",") {
				tok := strings.ToLower(strings.TrimSpace(part))
				if tok == "" {
					continue
				}
				if len(xray.ResolveBlockHashes(tok)) == 0 {
					return ctx.Say(fmt.Sprintf("BlockESP: unknown block %q", tok))
				}
				if !existing[tok] {
					existing[tok] = true
					cur = append(cur, tok)
					added = append(added, tok)
				}
			}
		}
		m.blocks.Value = strings.Join(cur, ",")
		m.cacheBuilt = false
		m.invalidateScan()
		m.tick = 0
		if len(added) == 0 {
			return ctx.Say("BlockESP: already in custom list.")
		}
		return ctx.Say("BlockESP added: " + strings.Join(added, ", "))

	case "remove", "rm", "del":
		if len(args) < 2 {
			return ctx.Say("Usage: .blockesp remove <block>")
		}
		rm := map[string]bool{}
		for _, raw := range args[1:] {
			for _, part := range strings.Split(raw, ",") {
				tok := strings.ToLower(strings.TrimSpace(part))
				if tok != "" {
					rm[tok] = true
					rm[strings.TrimPrefix(tok, "minecraft:")] = true
				}
			}
		}
		cur := blockespParseCustomTokens(m.blocks.Value)
		var kept []string
		removed := 0
		for _, tok := range cur {
			if rm[tok] || rm[strings.TrimPrefix(tok, "minecraft:")] {
				removed++
				continue
			}
			kept = append(kept, tok)
		}
		m.blocks.Value = strings.Join(kept, ",")
		m.cacheBuilt = false
		m.invalidateScan()
		m.tick = 0
		return ctx.Say(fmt.Sprintf("BlockESP removed %d item(s). Custom=%s", removed, valueOrNone(m.blocks.Value)))

	case "clear":
		m.blocks.Value = ""
		m.cacheBuilt = false
		m.invalidateScan()
		m.tick = 0
		return ctx.Say("BlockESP custom blocks cleared.")

	case "lava", "chests", "ores", "spawners":
		var target *BoolSetting
		switch sub {
		case "lava":
			target = m.lava
		case "chests":
			target = m.chests
		case "ores":
			target = m.ores
		case "spawners":
			target = m.spawners
		}
		val := "toggle"
		if len(args) >= 2 {
			val = args[1]
		}
		if err := target.Set(val); err != nil {
			return ctx.Say("BlockESP: " + err.Error())
		}
		m.cacheBuilt = false
		m.invalidateScan()
		m.tick = 0
		return ctx.Say(fmt.Sprintf("BlockESP %s = %s", sub, onOff(target.Value)))

	case "style":
		if len(args) < 2 {
			return ctx.Say("Usage: .blockesp style <3d|cube|frame|box>")
		}
		if err := m.style.Set(args[1]); err != nil {
			return ctx.Say("BlockESP: " + err.Error())
		}
		m.dirty = true
		m.tick = 0
		return ctx.Say("BlockESP style = " + m.style.Value)

	default:
		return ctx.Say("Usage: .blockesp <list|add|remove|clear|lava|chests|ores|spawners|style>")
	}
}

func (m *BlockESP) invalidateScan() {
	m.hasScan = false
	m.hasEval = false
	m.dirty = true
}

func (m *BlockESP) OnEnable(Ctx, *World) error {
	m.tick = 0
	m.invalidateScan()
	return nil
}

func (m *BlockESP) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	m.invalidateScan()
	if len(m.active) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.active))
	for id := range m.active {
		removals = append(removals, blockespRemoveShape(id))
	}
	clear(m.active)
	return blockespSendBatched(ctx, removals)
}

func (m *BlockESP) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.ChangeDimension:
		clear(m.active)
		m.invalidateScan()
		m.tick = 0
	case *packet.UpdateBlock, *packet.UpdateSubChunkBlocks, *packet.LevelChunk, *packet.SubChunk:
		m.dirty = true
	}
	return pk, false
}

func blockespTargetPriority(k xray.TargetKind) uint8 {
	switch k {
	case xray.TargetDiamond, xray.TargetAncientDebris, xray.TargetEmerald, xray.TargetSpawner, xray.TargetSearch:
		return 0
	case xray.TargetEnderChest, xray.TargetChest:
		return 1
	case xray.TargetGold, xray.TargetNetherGold, xray.TargetLapis, xray.TargetIron, xray.TargetRedstone, xray.TargetNetherQuartz:
		return 2
	case xray.TargetCopper, xray.TargetCoal:
		return 3
	default:
		return 2
	}
}

func (m *BlockESP) ensureFilterCache() (blockespFilterKey, map[uint32]color.RGBA, map[uint32]uint8, map[uint32]bool) {
	key := blockespFilterKey{
		lava:     m.lava.Value,
		chests:   m.chests.Value,
		ores:     m.ores.Value,
		spawners: m.spawners.Value,
		blocks:   strings.TrimSpace(m.blocks.Value),
	}
	if m.cacheBuilt && m.cacheKey == key {
		return key, m.cacheMap, m.cachePrio, m.cacheLava
	}

	colors := make(map[uint32]color.RGBA, 256)
	prios := make(map[uint32]uint8, 256)
	lavaHashes := xray.LavaHashes()

	if key.ores {
		for h := range xray.ResolveBlockHashes("ores") {
			col := blockespColorCustom
			kind := xray.ClassifyBlock(h)
			if meta, ok := xray.TargetMetaFor(kind); ok {
				col = meta.Color
			}
			colors[h] = col
			prios[h] = blockespTargetPriority(kind)
		}
	}
	if key.chests {
		for h := range xray.ResolveBlockHashes("chest") {
			colors[h] = blockespColorChest
			prios[h] = 1
		}
		for h := range xray.ResolveBlockHashes("barrel") {
			colors[h] = blockespColorChest
			prios[h] = 1
		}
		for h := range xray.ResolveBlockHashes("ender_chest") {
			colors[h] = blockespColorEnder
			prios[h] = 1
		}
		for h := range xray.ResolveBlockHashes("shulker") {
			colors[h] = blockespColorEnder
			prios[h] = 1
		}
		for h := range xray.ResolveBlockHashes("hopper") {
			colors[h] = blockespColorHopper
			prios[h] = 1
		}
	}
	if key.spawners {
		for h := range xray.ResolveBlockHashes("spawner") {
			colors[h] = blockespColorSpawner
			prios[h] = 0
		}
	}
	if key.lava {
		for h := range lavaHashes {
			colors[h] = blockespColorLava
			prios[h] = 4
		}
	}

	for _, tok := range blockespParseCustomTokens(key.blocks) {
		hashes := xray.ResolveBlockHashes(tok)
		if len(hashes) == 0 {
			continue
		}
		tokColor := blockespCustomColor(tok)
		for h := range hashes {
			if lavaHashes[h] {
				colors[h] = blockespColorLava
			} else if meta, ok := xray.TargetMetaFor(xray.ClassifyBlock(h)); ok {
				colors[h] = meta.Color
			} else {
				colors[h] = tokColor
			}
			prios[h] = 0
		}
	}

	m.cacheKey = key
	m.cacheMap = colors
	m.cachePrio = prios
	m.cacheLava = lavaHashes
	m.cacheBuilt = true
	return key, m.cacheMap, m.cachePrio, m.cacheLava
}

func blockespSameBlock(a, b mgl32.Vec3) bool {
	return math.Floor(float64(a.X())) == math.Floor(float64(b.X())) &&
		math.Floor(float64(a.Y())) == math.Floor(float64(b.Y())) &&
		math.Floor(float64(a.Z())) == math.Floor(float64(b.Z()))
}

func (m *BlockESP) OnTick(ctx Ctx, w *World) error {
	run := m.dirty || m.tick%blockespCadence == 0
	m.tick++
	if !run {
		return nil
	}

	curKey, colorByID, prioByID, lavaHashes := m.ensureFilterCache()
	if len(colorByID) == 0 {
		m.dirty = false
		m.hasEval = false
		return m.clearActive(ctx)
	}

	dim := w.Self.Dimension
	eye := w.Self.Pos
	feetY := w.Self.Feet().Y()
	radius := float32(m.rangeS.Value)
	style := m.style.Value
	limit := m.maxBlocks.Value
	lavaSurface := m.lavaSurfaceOnly.Value
	lavaOcean := m.lavaSkipOcean.Value

	var rev uint64
	hasRev := w.ChunkRevision != nil
	if hasRev {
		rev = w.ChunkRevision()
	}
	needScan := !m.hasScan || !hasRev || rev != m.scanRev || m.scanDim != dim || m.scanRadius != radius || m.scanKey != curKey || eye.Sub(m.scanOrigin).Len() >= blockespScanMoveThresh

	if !needScan && !m.dirty && m.hasEval &&
		m.lastEvalStyle == style && m.lastEvalLimit == limit &&
		m.lastEvalLavaSurface == lavaSurface && m.lastEvalLavaOcean == lavaOcean &&
		blockespSameBlock(eye, m.lastEvalEye) && eye.Sub(m.lastEvalEye).Len() < blockespFaceMoveThresh {
		return nil
	}

	var rawHits []BlockHit
	if !needScan {
		rawHits = m.scanHits
	} else {
		if w.ScanBlocksNear != nil {
			rawHits = w.ScanBlocksNear(dim, eye.X(), eye.Y(), eye.Z(), radius, func(id uint32) bool {
				_, ok := colorByID[id]
				return ok
			})
		} else if w.BlockIDAt != nil {
			// Bounded fallback when ScanBlocksNear is not wired (e.g. lightweight unit tests).
			r := min(int32(radius), 12)
			px, py, pz := int32(math.Floor(float64(eye.X()))), int32(math.Floor(float64(eye.Y()))), int32(math.Floor(float64(eye.Z())))
			r2 := radius * radius
			for x := px - r; x <= px+r; x++ {
				for y := py - r; y <= py+r; y++ {
					for z := pz - r; z <= pz+r; z++ {
						dx := float32(x) + 0.5 - eye.X()
						dy := float32(y) + 0.5 - eye.Y()
						dz := float32(z) + 0.5 - eye.Z()
						if dx*dx+dy*dy+dz*dz > r2 {
							continue
						}
						if id, ok := w.BlockIDAt(x, y, z); ok {
							if _, match := colorByID[id]; match {
								rawHits = append(rawHits, BlockHit{X: x, Y: y, Z: z, ID: id})
							}
						}
					}
				}
			}
		}
		m.hasScan = hasRev
		m.scanRev = rev
		m.scanDim = dim
		m.scanOrigin = eye
		m.scanRadius = radius
		m.scanKey = curKey
		m.scanHits = rawHits
	}

	// Build a fast coordinate set of lava hits so interior lava culling doesn't need
	// 6 BlockIDAt calls for obvious interior blocks.
	var lavaCoords map[blockespCoord]struct{}
	if lavaSurface {
		for _, h := range rawHits {
			if lavaHashes[h.ID] {
				if lavaCoords == nil {
					lavaCoords = make(map[blockespCoord]struct{}, len(rawHits))
				}
				lavaCoords[blockespCoord{h.X, h.Y, h.Z}] = struct{}{}
			}
		}
	}

	skipNetherSea := lavaOcean && dim == packet.DimensionNether && feetY >= 36
	r2 := radius * radius

	type cand struct {
		x, y, z int32
		col     color.RGBA
		prio    uint8
		dist2   float32
		isLava  bool
	}
	cands := make([]cand, 0, len(rawHits))
	for _, h := range rawHits {
		isLava := lavaHashes[h.ID]
		if isLava {
			if skipNetherSea && h.Y <= 31 {
				continue
			}
			if lavaSurface && !blockespIsLavaBoundary(w, h.X, h.Y, h.Z, lavaCoords, lavaHashes) {
				continue
			}
		}
		dx := float32(h.X) + 0.5 - eye.X()
		dy := float32(h.Y) + 0.5 - eye.Y()
		dz := float32(h.Z) + 0.5 - eye.Z()
		d2 := dx*dx + dy*dy + dz*dz
		if d2 > r2 {
			continue
		}
		cands = append(cands, cand{
			x: h.X, y: h.Y, z: h.Z,
			col:    colorByID[h.ID],
			prio:   prioByID[h.ID],
			dist2:  d2,
			isLava: isLava,
		})
	}

	const proxR2 float32 = 10 * 10
	sort.Slice(cands, func(i, j int) bool {
		iNear, jNear := cands[i].dist2 <= proxR2, cands[j].dist2 <= proxR2
		if iNear != jNear {
			return iNear
		}
		if !iNear && cands[i].prio != cands[j].prio {
			return cands[i].prio < cands[j].prio
		}
		if cands[i].dist2 != cands[j].dist2 {
			return cands[i].dist2 < cands[j].dist2
		}
		if cands[i].x != cands[j].x {
			return cands[i].x < cands[j].x
		}
		if cands[i].y != cands[j].y {
			return cands[i].y < cands[j].y
		}
		return cands[i].z < cands[j].z
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}

	coordColor := make(map[blockespCoord]color.RGBA, len(cands))
	for _, c := range cands {
		coordColor[blockespCoord{c.x, c.y, c.z}] = c.col
	}

	lodDist2 := blockespLODDist * blockespLODDist
	boxDist2 := blockespBoxDist * blockespBoxDist
	maxDist := radius + 12
	desired := make(map[uint64]blockespShapeSig, len(cands)*3)
	var updates []protocol.PrimitiveShape

	for _, c := range cands {
		center := mgl32.Vec3{float32(c.x) + 0.5, float32(c.y) + 0.5, float32(c.z) + 0.5}

		var hiddenMask uint8
		for idx, d := range xray.BlockFaceDirs {
			if nbCol, ok := coordColor[blockespCoord{c.x + d[0], c.y + d[1], c.z + d[2]}]; ok && nbCol == c.col {
				hiddenMask |= 1 << uint(idx)
			}
		}

		// Emit depth-tested 3D BoxShape when nearby or when box/cube style is requested.
		if style == "box" || style == "cube" || c.dist2 <= boxDist2 {
			boxID := blockespPackID(blockespBoxNS, dim, c.x, c.y, c.z)
			boxSig := blockespShapeSig{dim: dim, col: c.col, pos: center, style: "box"}
			desired[boxID] = boxSig
			if prev, ok := m.active[boxID]; !ok || prev != boxSig {
				updates = append(updates, xray.MakeBlockBoxShape(boxID, dim, center, c.col, maxDist))
			}
		}

		switch style {
		case "3d":
			if c.dist2 <= lodDist2 {
				faces := xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), c.x, c.y, c.z, hiddenMask, false)
				for _, f := range faces {
					fID := blockespPackID((blockespFaceBaseNS+uint64(f.Index))<<48, dim, c.x, c.y, c.z)
					fPos := center.Add(f.Offset)
					fSig := blockespShapeSig{dim: dim, col: c.col, pos: fPos, rot: f.Rotation, style: style}
					desired[fID] = fSig
					if prev, ok := m.active[fID]; !ok || prev != fSig {
						updates = append(updates, xray.MakeBlockFaceShape(fID, dim, fPos, f.Rotation, c.col, maxDist))
					}
				}
			} else if hiddenMask != 0x3F {
				frameID := blockespPackID(blockespFrameNS, dim, c.x, c.y, c.z)
				fSig := blockespShapeSig{dim: dim, col: c.col, pos: center, style: "frame"}
				desired[frameID] = fSig
				if prev, ok := m.active[frameID]; !ok || prev != fSig {
					updates = append(updates, xray.MakeBlockHollowFrameShape(frameID, dim, center, c.col, maxDist))
				}
			}
		case "cube":
			faces := xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), c.x, c.y, c.z, hiddenMask, true)
			for _, f := range faces {
				fID := blockespPackID((blockespFaceBaseNS+uint64(f.Index))<<48, dim, c.x, c.y, c.z)
				fPos := center.Add(f.Offset)
				fSig := blockespShapeSig{dim: dim, col: c.col, pos: fPos, rot: f.Rotation, style: style}
				desired[fID] = fSig
				if prev, ok := m.active[fID]; !ok || prev != fSig {
					updates = append(updates, xray.MakeBlockFaceShape(fID, dim, fPos, f.Rotation, c.col, maxDist))
				}
			}
		case "frame":
			frameID := blockespPackID(blockespFrameNS, dim, c.x, c.y, c.z)
			fSig := blockespShapeSig{dim: dim, col: c.col, pos: center, style: "frame"}
			desired[frameID] = fSig
			if prev, ok := m.active[frameID]; !ok || prev != fSig {
				updates = append(updates, xray.MakeBlockHollowFrameShape(frameID, dim, center, c.col, maxDist))
			}
		case "box":
			// Box-only mode: no through-wall shapes.
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.active {
		if _, keep := desired[id]; !keep {
			delta = append(delta, blockespRemoveShape(id))
			delete(m.active, id)
		}
	}
	for _, sh := range updates {
		delta = append(delta, sh)
		m.active[sh.NetworkID] = desired[sh.NetworkID]
	}
	m.dirty = false
	m.hasEval = true
	m.lastEvalEye = eye
	m.lastEvalStyle = style
	m.lastEvalLimit = limit
	m.lastEvalLavaSurface = lavaSurface
	m.lastEvalLavaOcean = lavaOcean
	return blockespSendBatched(ctx, delta)
}

func (m *BlockESP) clearActive(ctx Ctx) error {
	if len(m.active) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.active))
	for id := range m.active {
		removals = append(removals, blockespRemoveShape(id))
	}
	clear(m.active)
	return blockespSendBatched(ctx, removals)
}

var sixDirs = [6][3]int32{
	{1, 0, 0}, {-1, 0, 0},
	{0, 1, 0}, {0, -1, 0},
	{0, 0, 1}, {0, 0, -1},
}

// blockespIsLavaBoundary reports whether at least one of the 6 cardinal neighbors of (x,y,z)
// is NOT lava (so interior blocks of a lava pool are culled, keeping only the visible shell).
func blockespIsLavaBoundary(w *World, x, y, z int32, lavaCoords map[blockespCoord]struct{}, lavaHashes map[uint32]bool) bool {
	for _, d := range sixDirs {
		nx, ny, nz := x+d[0], y+d[1], z+d[2]
		if _, inSet := lavaCoords[blockespCoord{nx, ny, nz}]; inSet {
			continue
		}
		if w.BlockIDAt != nil {
			if nid, ok := w.BlockIDAt(nx, ny, nz); ok && lavaHashes[nid] {
				continue
			}
		} else if w.BlockAt != nil {
			if name, ok := w.BlockAt(nx, ny, nz); ok && xray.IsLavaName(name) {
				continue
			}
		}
		return true
	}
	return false
}

func blockespParseCustomTokens(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok != "" && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

func blockespCustomColor(tok string) color.RGBA {
	var h uint32 = 2166136261
	for i := 0; i < len(tok); i++ {
		h ^= uint32(tok[i])
		h *= 16777619
	}
	return blockespCustomPalette[int(h)%len(blockespCustomPalette)]
}

func blockespPackID(ns uint64, dim, x, y, z int32) uint64 {
	ux := uint64(uint32(x)) & 0x7FFFF
	uy := uint64(uint32(y+256)) & 0x7FF
	uz := uint64(uint32(z)) & 0xFFFF
	ud := uint64(uint32(dim+1)) & 0x3
	return ns | ((ud << 46) | (ux << 27) | (uy << 16) | uz)
}

func blockespRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:      id,
		ExtraShapeData: &protocol.LastShape{},
	}
}

func blockespSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += blockespMaxPerPacket {
		end := min(i+blockespMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}

func valueOrNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}
