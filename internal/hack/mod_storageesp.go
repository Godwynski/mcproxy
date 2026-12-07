package hack

import (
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
	storageespBoxNS          uint64  = uint64(0x5345) << 48
	storageespWallNS         uint64  = uint64(0x5357) << 48
	storageespFaceBaseNS     uint64  = 0x5358 // 0x5358..0x535D for 6 world-locked faces
	storageespIDMask         uint64  = 0x0000FFFFFFFFFFFF
	storageespMaxShapes              = 120
	storageespMaxPerPacket           = 128
	storageespCadence                = 10
	storageespScanMaxH               = 16
	storageespScanMaxV               = 12
	storageespScanBudget             = 1500
	storageespMaxSeen                = 2000
	storageespLODDist        float32 = 20
	storageespBoxDist        float32 = 32
	storageespScanMoveThresh float32 = 2.0
)

type storageespKind uint8

const (
	storageespNone storageespKind = iota
	storageespChest
	storageespBarrel
	storageespShulker
	storageespEnder
	storageespHopper
	storageespFurnace
)

var (
	storageespColorChest   = color.RGBA{R: 255, G: 190, B: 40, A: 255}
	storageespColorBarrel  = color.RGBA{R: 205, G: 140, B: 70, A: 255}
	storageespColorShulker = color.RGBA{R: 210, G: 80, B: 255, A: 255}
	storageespColorEnder   = color.RGBA{R: 60, G: 220, B: 210, A: 255}
	storageespColorHopper  = color.RGBA{R: 170, G: 185, B: 205, A: 255}
	storageespColorFurnace = color.RGBA{R: 255, G: 120, B: 75, A: 255}
)

type storageespPos struct {
	x, y, z int32
}

type storageespShapeSig struct {
	col   color.RGBA
	dim   int32
	pos   mgl32.Vec3
	rot   mgl32.Vec3
	style string
}

// StorageESP highlights chests (including copper chests), barrels, shulker boxes, ender chests,
// hoppers, and furnaces with exact hollow zero-shading 3D block outlines.
type StorageESP struct {
	*Base
	rangeS      *FloatSetting
	style       *EnumSetting
	chests      *BoolSetting
	barrels     *BoolSetting
	shulkers    *BoolSetting
	enderChests *BoolSetting
	hoppers     *BoolSetting
	furnaces    *BoolSetting
	walls       *BoolSetting

	tick         uint64
	dirty        bool
	seen         map[int32]map[storageespPos]storageespKind
	active       map[uint64]storageespShapeSig
	lastScanPos  storageespPos
	hasScanned   bool
	hasNearScan  bool
	nearScanRev  uint64
	nearScanDim  int32
	nearScanEye  mgl32.Vec3
	nearScanR    float32
	nearScanMask uint32

	// Amortized expanding-shell scanner state (fallback when ScanBlocksNear is nil).
	scanActive bool
	scanOrigin storageespPos
	scanDim    int32
	scanRH     int32
	scanRV     int32
	scanR      int32
	scanDX     int32
	scanDZ     int32
	scanDY     int32

	scanHashKind map[uint32]storageespKind
}

func init() { Register(func() Module { return NewStorageESP() }) }

// NewStorageESP returns a disabled StorageESP module.
func NewStorageESP() *StorageESP {
	b := NewBase("storageesp", "StorageESP", CatRender, "Highlights chests, barrels, shulkers, ender chests, hoppers & furnaces with hollow 3D outlines.")
	return &StorageESP{
		Base:        b,
		rangeS:      b.Float("range", "Range", 32, 8, 64, 4),
		style:       b.Enum("style", "Outline Style", "3d", "3d", "cube", "frame", "box"),
		chests:      b.Bool("chests", "Chests", true),
		barrels:     b.Bool("barrels", "Barrels", true),
		shulkers:    b.Bool("shulkers", "Shulkers", true),
		enderChests: b.Bool("enderchests", "Ender Chests", true),
		hoppers:     b.Bool("hoppers", "Hoppers", false),
		furnaces:    b.Bool("furnaces", "Furnaces", false),
		walls:       b.Bool("walls", "Through Walls", true),
		seen:        map[int32]map[storageespPos]storageespKind{},
		active:      map[uint64]storageespShapeSig{},
	}
}

func (m *StorageESP) ensureHashKinds() map[uint32]storageespKind {
	if m.scanHashKind != nil {
		return m.scanHashKind
	}
	hk := make(map[uint32]storageespKind, 128)
	for h := range xray.ResolveBlockHashes("chest") {
		hk[h] = storageespChest
	}
	for h := range xray.ResolveBlockHashes("barrel") {
		hk[h] = storageespBarrel
	}
	for h := range xray.ResolveBlockHashes("shulker") {
		hk[h] = storageespShulker
	}
	for h := range xray.ResolveBlockHashes("ender_chest") {
		hk[h] = storageespEnder
	}
	for h := range xray.ResolveBlockHashes("hopper") {
		hk[h] = storageespHopper
	}
	for h := range xray.ResolveBlockHashes("furnace") {
		hk[h] = storageespFurnace
	}
	m.scanHashKind = hk
	return hk
}

func (m *StorageESP) OnEnable(Ctx, *World) error {
	m.tick = 0
	m.hasScanned = false
	m.hasNearScan = false
	m.scanActive = false
	m.dirty = true
	return nil
}

func (m *StorageESP) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	m.hasScanned = false
	m.hasNearScan = false
	m.scanActive = false
	m.dirty = false
	if len(m.active) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.active))
	for id := range m.active {
		removals = append(removals, storageespRemoveShape(id))
	}
	clear(m.active)
	return storageespSendBatched(ctx, removals)
}

func (m *StorageESP) totalSeen() int {
	n := 0
	for _, byDim := range m.seen {
		n += len(byDim)
	}
	return n
}

func (m *StorageESP) record(dim int32, pos storageespPos, kind storageespKind) {
	if kind == storageespNone {
		return
	}
	byDim := m.seen[dim]
	if byDim == nil {
		byDim = map[storageespPos]storageespKind{}
		m.seen[dim] = byDim
	}
	if _, exists := byDim[pos]; !exists && m.totalSeen() >= storageespMaxSeen {
		evicted := false
		for d, dm := range m.seen {
			if d != dim && len(dm) > 0 {
				for k := range dm {
					delete(dm, k)
					evicted = true
					break
				}
				if len(dm) == 0 {
					delete(m.seen, d)
				}
				if evicted {
					break
				}
			}
		}
		if !evicted {
			for k := range byDim {
				delete(byDim, k)
				break
			}
		}
	}
	byDim[pos] = kind
}

func (m *StorageESP) evictSeen(w *World) {
	dim := w.Self.Dimension
	evictDist := float32(m.rangeS.Value * 2)
	if byDim := m.seen[dim]; byDim != nil {
		for pos := range byDim {
			center := mgl32.Vec3{float32(pos.x) + 0.5, float32(pos.y) + 0.5, float32(pos.z) + 0.5}
			if w.Self.Pos.Sub(center).Len() > evictDist {
				delete(byDim, pos)
			}
		}
	}
	total := m.totalSeen()
	if total <= storageespMaxSeen {
		return
	}
	for d, dm := range m.seen {
		if d == dim {
			continue
		}
		total -= len(dm)
		delete(m.seen, d)
		if total <= storageespMaxSeen {
			return
		}
	}
	byDim := m.seen[dim]
	if len(byDim) <= storageespMaxSeen {
		return
	}
	type distEntry struct {
		pos  storageespPos
		dist float32
	}
	all := make([]distEntry, 0, len(byDim))
	for pos := range byDim {
		center := mgl32.Vec3{float32(pos.x) + 0.5, float32(pos.y) + 0.5, float32(pos.z) + 0.5}
		all = append(all, distEntry{pos: pos, dist: w.Self.Pos.Sub(center).Len()})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].dist > all[j].dist })
	excess := len(byDim) - storageespMaxSeen
	for i := 0; i < excess; i++ {
		delete(byDim, all[i].pos)
	}
}

func (m *StorageESP) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.ChangeDimension:
		clear(m.active)
		m.hasScanned = false
		m.hasNearScan = false
		m.scanActive = false
		m.dirty = true
	case *packet.BlockActorData:
		if kind := storageespKindFromActor(p); kind != storageespNone {
			m.record(w.Self.Dimension, storageespPos{p.Position.X(), p.Position.Y(), p.Position.Z()}, kind)
			m.dirty = true
		}
	case *packet.ContainerOpen:
		pos := storageespPos{p.ContainerPosition.X(), p.ContainerPosition.Y(), p.ContainerPosition.Z()}
		if name, ok := w.Block(pos.x, pos.y, pos.z); ok {
			if kind := storageespKindFromBlock(name); kind != storageespNone {
				m.record(w.Self.Dimension, pos, kind)
				m.dirty = true
				break
			}
		}
		if p.ContainerType == protocol.ContainerTypeContainer {
			m.record(w.Self.Dimension, pos, storageespChest)
			m.dirty = true
		}
	case *packet.UpdateBlock:
		pos := storageespPos{p.Position.X(), p.Position.Y(), p.Position.Z()}
		if byDim := m.seen[w.Self.Dimension]; byDim != nil {
			if _, tracked := byDim[pos]; tracked {
				if name, ok := w.Block(pos.x, pos.y, pos.z); ok && storageespKindFromBlock(name) == storageespNone {
					delete(byDim, pos)
				}
			}
		}
		m.dirty = true
	case *packet.UpdateSubChunkBlocks, *packet.LevelChunk, *packet.SubChunk:
		m.dirty = true
	}
	return pk, false
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (m *StorageESP) initShell(r int32) {
	m.scanR = r
	limH := min(r, m.scanRH)
	limV := min(r, m.scanRV)
	m.scanDX = -limH
	m.scanDZ = -limH
	m.scanDY = -limV
}

func (m *StorageESP) startScan(origin storageespPos, dim int32) {
	m.hasScanned = true
	m.lastScanPos = origin
	m.scanOrigin = origin
	m.scanDim = dim
	m.scanRH = min(int32(m.rangeS.Value), storageespScanMaxH)
	m.scanRV = min(int32(m.rangeS.Value), storageespScanMaxV)
	m.initShell(0)
	m.scanActive = true
}

func (m *StorageESP) scanBlocks(w *World) {
	if w.BlockAt == nil && w.BlockStateAt == nil {
		return
	}
	feet := w.Self.Feet()
	cur := storageespPos{
		x: int32(math.Floor(float64(feet.X()))),
		y: int32(math.Floor(float64(feet.Y()))),
		z: int32(math.Floor(float64(feet.Z()))),
	}
	dim := w.Self.Dimension

	if !m.scanActive || m.scanDim != dim {
		if !m.hasScanned || m.scanDim != dim {
			m.startScan(cur, dim)
		} else {
			dx := cur.x - m.lastScanPos.x
			dy := cur.y - m.lastScanPos.y
			dz := cur.z - m.lastScanPos.z
			if dx*dx+dy*dy+dz*dz >= 4 {
				m.startScan(cur, dim)
			}
		}
	}
	if !m.scanActive {
		return
	}

	maxR := max(m.scanRH, m.scanRV)
	reads := 0
	for m.scanR <= maxR {
		limH := min(m.scanR, m.scanRH)
		limV := min(m.scanR, m.scanRV)
		for m.scanDX <= limH {
			ax := abs32(m.scanDX)
			for m.scanDZ <= limH {
				az := abs32(m.scanDZ)
				onPerimeter := ax == m.scanR || az == m.scanR
				if !onPerimeter && m.scanR > m.scanRV {
					m.scanDZ++
					m.scanDY = -limV
					continue
				}
				for m.scanDY <= limV {
					if onPerimeter || abs32(m.scanDY) == m.scanR {
						x := m.scanOrigin.x + m.scanDX
						y := m.scanOrigin.y + m.scanDY
						z := m.scanOrigin.z + m.scanDZ
						if name, ok := w.Block(x, y, z); ok {
							if kind := storageespKindFromBlock(name); kind != storageespNone {
								m.record(m.scanDim, storageespPos{x, y, z}, kind)
							}
						}
						reads++
						if onPerimeter {
							m.scanDY++
						} else if m.scanDY < 0 {
							m.scanDY = m.scanR
						} else {
							m.scanDY = limV + 1
						}
						if reads >= storageespScanBudget {
							return
						}
						continue
					}
					if m.scanDY < 0 {
						m.scanDY = -m.scanR
					} else {
						m.scanDY = m.scanR
					}
				}
				m.scanDZ++
				m.scanDY = -limV
			}
			m.scanDX++
			m.scanDZ = -limH
			m.scanDY = -limV
		}
		m.initShell(m.scanR + 1)
	}
	m.scanActive = false
}

func (m *StorageESP) kindEnabled(k storageespKind) bool {
	switch k {
	case storageespChest:
		return m.chests.Value
	case storageespBarrel:
		return m.barrels.Value
	case storageespShulker:
		return m.shulkers.Value
	case storageespEnder:
		return m.enderChests.Value
	case storageespHopper:
		return m.hoppers.Value
	case storageespFurnace:
		return m.furnaces.Value
	default:
		return false
	}
}

func (m *StorageESP) kindMask() uint32 {
	var mask uint32
	if m.chests.Value {
		mask |= 1 << uint(storageespChest)
	}
	if m.barrels.Value {
		mask |= 1 << uint(storageespBarrel)
	}
	if m.shulkers.Value {
		mask |= 1 << uint(storageespShulker)
	}
	if m.enderChests.Value {
		mask |= 1 << uint(storageespEnder)
	}
	if m.hoppers.Value {
		mask |= 1 << uint(storageespHopper)
	}
	if m.furnaces.Value {
		mask |= 1 << uint(storageespFurnace)
	}
	return mask
}

func (m *StorageESP) OnTick(ctx Ctx, w *World) error {
	if w.ScanBlocksNear == nil {
		m.scanBlocks(w)
	}

	run := m.dirty || m.tick%storageespCadence == 0
	m.tick++
	if !run {
		return nil
	}

	dim := w.Self.Dimension
	eye := w.Self.Pos
	maxR := float32(m.rangeS.Value)

	// Fast full-range sub-chunk scan when wired, gated by chunk revision and movement.
	if w.ScanBlocksNear != nil {
		var rev uint64
		hasRev := w.ChunkRevision != nil
		if hasRev {
			rev = w.ChunkRevision()
		}
		mask := m.kindMask()
		needScan := !m.hasNearScan || !hasRev || rev != m.nearScanRev || m.nearScanDim != dim || m.nearScanR != maxR || m.nearScanMask != mask || eye.Sub(m.nearScanEye).Len() >= storageespScanMoveThresh
		if needScan {
			hk := m.ensureHashKinds()
			hits := w.ScanBlocksNear(dim, eye.X(), eye.Y(), eye.Z(), maxR, func(id uint32) bool {
				k, ok := hk[id]
				return ok && m.kindEnabled(k)
			})
			for _, h := range hits {
				if k, ok := hk[h.ID]; ok {
					m.record(dim, storageespPos{h.X, h.Y, h.Z}, k)
				}
			}
			m.hasNearScan = hasRev
			m.nearScanRev = rev
			m.nearScanDim = dim
			m.nearScanR = maxR
			m.nearScanMask = mask
			m.nearScanEye = eye
		}
	}

	m.evictSeen(w)

	byDim := m.seen[dim]

	type candidate struct {
		pos    storageespPos
		center mgl32.Vec3
		kind   storageespKind
		dist   float32
	}
	var cands []candidate
	for pos, kind := range byDim {
		if name, ok := w.Block(pos.x, pos.y, pos.z); ok {
			curKind := storageespKindFromBlock(name)
			if curKind == storageespNone {
				delete(byDim, pos)
				continue
			}
			kind = curKind
			byDim[pos] = kind
		}
		if !m.kindEnabled(kind) {
			continue
		}
		center := mgl32.Vec3{float32(pos.x) + 0.5, float32(pos.y) + 0.5, float32(pos.z) + 0.5}
		dist := eye.Sub(center).Len()
		if dist <= maxR {
			cands = append(cands, candidate{pos: pos, center: center, kind: kind, dist: dist})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].dist != cands[j].dist {
			return cands[i].dist < cands[j].dist
		}
		if cands[i].pos.x != cands[j].pos.x {
			return cands[i].pos.x < cands[j].pos.x
		}
		if cands[i].pos.y != cands[j].pos.y {
			return cands[i].pos.y < cands[j].pos.y
		}
		return cands[i].pos.z < cands[j].pos.z
	})
	if len(cands) > storageespMaxShapes {
		cands = cands[:storageespMaxShapes]
	}

	coordKind := make(map[storageespPos]storageespKind, len(cands))
	for _, c := range cands {
		coordKind[c.pos] = c.kind
	}

	maxDist := maxR + 12
	walls := m.walls.Value
	style := m.style.Value
	if !walls {
		style = "box"
	}

	desired := make(map[uint64]storageespShapeSig, len(cands)*3)
	var updates []protocol.PrimitiveShape

	for _, c := range cands {
		col := storageespColor(c.kind)
		boxID := storageespShapeID(c.pos)
		if !walls || style == "box" || style == "cube" || c.dist <= storageespBoxDist {
			boxSig := storageespShapeSig{col: col, dim: dim, pos: c.center, style: "box"}
			desired[boxID] = boxSig
			if prev, ok := m.active[boxID]; !ok || prev != boxSig {
				updates = append(updates, xray.MakeBlockBoxShape(boxID, dim, c.center, col, maxDist))
			}
		}

		var hiddenMask uint8
		for idx, d := range xray.BlockFaceDirs {
			if nbKind, ok := coordKind[storageespPos{c.pos.x + d[0], c.pos.y + d[1], c.pos.z + d[2]}]; ok && nbKind == c.kind {
				hiddenMask |= 1 << uint(idx)
			}
		}

		switch style {
		case "3d":
			if c.dist <= storageespLODDist {
				for _, f := range xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), c.pos.x, c.pos.y, c.pos.z, hiddenMask, false) {
					fID := storageespFaceID(boxID, f.Index)
					fPos := c.center.Add(f.Offset)
					fSig := storageespShapeSig{col: col, dim: dim, pos: fPos, rot: f.Rotation, style: style}
					desired[fID] = fSig
					if prev, ok := m.active[fID]; !ok || prev != fSig {
						updates = append(updates, xray.MakeBlockFaceShape(fID, dim, fPos, f.Rotation, col, maxDist))
					}
				}
			} else if hiddenMask != 0x3F {
				wallID := storageespWallID(boxID)
				wSig := storageespShapeSig{col: col, dim: dim, pos: c.center, style: "frame"}
				desired[wallID] = wSig
				if prev, ok := m.active[wallID]; !ok || prev != wSig {
					updates = append(updates, xray.MakeBlockHollowFrameShape(wallID, dim, c.center, col, maxDist))
				}
			}
		case "cube":
			for _, f := range xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), c.pos.x, c.pos.y, c.pos.z, hiddenMask, true) {
				fID := storageespFaceID(boxID, f.Index)
				fPos := c.center.Add(f.Offset)
				fSig := storageespShapeSig{col: col, dim: dim, pos: fPos, rot: f.Rotation, style: style}
				desired[fID] = fSig
				if prev, ok := m.active[fID]; !ok || prev != fSig {
					updates = append(updates, xray.MakeBlockFaceShape(fID, dim, fPos, f.Rotation, col, maxDist))
				}
			}
		case "frame":
			wallID := storageespWallID(boxID)
			wSig := storageespShapeSig{col: col, dim: dim, pos: c.center, style: "frame"}
			desired[wallID] = wSig
			if prev, ok := m.active[wallID]; !ok || prev != wSig {
				updates = append(updates, xray.MakeBlockHollowFrameShape(wallID, dim, c.center, col, maxDist))
			}
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.active {
		if _, keep := desired[id]; !keep {
			delta = append(delta, storageespRemoveShape(id))
			delete(m.active, id)
		}
	}
	for _, sh := range updates {
		delta = append(delta, sh)
		m.active[sh.NetworkID] = desired[sh.NetworkID]
	}
	m.dirty = false
	return storageespSendBatched(ctx, delta)
}

func storageespKindFromBlock(name string) storageespKind {
	short := strings.TrimPrefix(strings.ToLower(name), "minecraft:")
	switch short {
	case "chest", "trapped_chest":
		return storageespChest
	case "barrel":
		return storageespBarrel
	case "ender_chest":
		return storageespEnder
	case "shulker_box", "undyed_shulker_box":
		return storageespShulker
	case "hopper":
		return storageespHopper
	case "furnace", "lit_furnace", "blast_furnace", "lit_blast_furnace", "smoker", "lit_smoker":
		return storageespFurnace
	}
	if strings.HasSuffix(short, "_shulker_box") {
		return storageespShulker
	}
	if strings.HasSuffix(short, "copper_chest") {
		return storageespChest
	}
	return storageespNone
}

func storageespKindFromActor(p *packet.BlockActorData) storageespKind {
	var raw any
	if p.NBTData != nil {
		raw = p.NBTData["id"]
	} else if fields, err := p.NBTFields("id"); err == nil {
		raw = fields["id"]
	}
	id, ok := raw.(string)
	if !ok {
		return storageespNone
	}
	switch strings.ToLower(id) {
	case "chest", "copperchest", "copper_chest":
		return storageespChest
	case "barrel":
		return storageespBarrel
	case "shulkerbox", "shulker_box":
		return storageespShulker
	case "enderchest", "ender_chest":
		return storageespEnder
	case "hopper":
		return storageespHopper
	case "furnace", "blastfurnace", "smoker":
		return storageespFurnace
	default:
		return storageespNone
	}
}

func storageespColor(k storageespKind) color.RGBA {
	switch k {
	case storageespChest:
		return storageespColorChest
	case storageespBarrel:
		return storageespColorBarrel
	case storageespShulker:
		return storageespColorShulker
	case storageespEnder:
		return storageespColorEnder
	case storageespHopper:
		return storageespColorHopper
	case storageespFurnace:
		return storageespColorFurnace
	default:
		return storageespColorChest
	}
}

func storageespShapeID(p storageespPos) uint64 {
	ux := uint64(p.x&0x3FFFF) << 30
	uy := uint64((p.y+256)&0xFFF) << 18
	uz := uint64(p.z & 0x3FFFF)
	return storageespBoxNS | ((ux | uy | uz) & storageespIDMask)
}

func storageespWallID(boxID uint64) uint64 { return storageespWallNS | (boxID & storageespIDMask) }

func storageespFaceID(boxID uint64, faceIdx uint8) uint64 {
	return ((storageespFaceBaseNS + uint64(faceIdx)) << 48) | (boxID & storageespIDMask)
}

func storageespRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{NetworkID: id, ExtraShapeData: &protocol.LastShape{}}
}

func storageespSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += storageespMaxPerPacket {
		end := min(i+storageespMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
