package xray

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"math"
	"sort"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// DefaultOutlineRadius is the default block radius around the player for 3D wireframe outlines.
	DefaultOutlineRadius float32 = 36
	// DefaultOutlineLODDist switches blocks from 3D world-locked faces to a single billboard frame beyond this distance.
	DefaultOutlineLODDist float32 = 20
	// DefaultOutlineBoxDist limits depth-tested BoxShapes when through-wall shapes are active.
	DefaultOutlineBoxDist float32 = 32
	// MaxOutlineBoxes caps concurrent 3D BoxShape primitives to keep Bedrock client FPS smooth.
	MaxOutlineBoxes = 400
	// MaxOutlineLabels caps concurrent through-wall vein TextShape primitives.
	MaxOutlineLabels = 80
	// MaxOutlineFrames caps per-block through-wall frames (nearest/highest-priority blocks first).
	MaxOutlineFrames = 128
	// MaxShapesPerPacket bounds each outbound PrimitiveShapes packet size.
	MaxShapesPerPacket = 128

	// High private NetworkID namespaces so proxy outlines never collide with server/add-on shapes.
	boxShapeNamespace   uint64 = 0x5852 << 48
	labelShapeNamespace uint64 = 0x5853 << 48
	frameShapeNamespace uint64 = 0x5854 << 48
	// Six contiguous namespaces (0x5855..0x585A) for the 6 world-locked 3D block faces.
	faceShapeBaseNS uint64 = 0x5855

	// Face visibility bitmasks matching BlockFaceSpec.Index / BlockFaceDirs.
	FacePosZ uint8 = 1 << 0
	FaceNegZ uint8 = 1 << 1
	FacePosX uint8 = 1 << 2
	FaceNegX uint8 = 1 << 3
	FacePosY uint8 = 1 << 4
	FaceNegY uint8 = 1 << 5

	// Box shapes are always depth-tested by the client, so each nearby target also gets
	// world-locked hollow 3D face outlines drawn with box-drawing glyphs in TextShape
	// (the only Bedrock 1.26.66 primitive supporting DepthTest=false + UseRotation=true).
	// BackgroundColour is explicitly RGBA{0,0,0,0} so there is zero interior shading.
	// 6 ASCII spaces match the 3x8px horizontal bar glyph width in Bedrock's font so vertical
	// edges align squarely with the corners.
	BlockFrameText   = "┏━━━┓\n┃      ┃\n┗━━━┛"
	BlockFrameScale  = float32(1.98)
	BlockFaceLineGap = float32(-0.02)
	BlockFaceOffset  = float32(0.502)

	blockFrameText  = BlockFrameText
	blockFrameScale = BlockFrameScale
)

// XrayStyle controls how X-ray renders highlighted ores and containers on the client.
const (
	// StyleBoth renders 3D colored wireframe outlines + through-wall vein labels AND glass terrain.
	StyleBoth = "both"
	// StyleOutline renders 3D colored wireframe outlines + through-wall vein labels over normal terrain.
	StyleOutline = "outline"
	// StyleGlass renders glass terrain replacement only (no PrimitiveShapes overlays).
	StyleGlass = "glass"
)

// NormalizeStyle validates and normalizes an X-ray visual style.
func NormalizeStyle(style string) (string, bool) {
	// Glass X-ray was removed: every style, including old saved "both"/"glass", is frames now.
	switch style {
	case "", StyleBoth, StyleGlass, StyleOutline, "esp", "box", "boxes", "wireframe":
		return StyleOutline, true
	default:
		return "", false
	}
}

// StyleUsesGlass reports whether style rewrites terrain blocks to glass.
func StyleUsesGlass(style string) bool {
	return style == StyleBoth || style == StyleGlass || style == ""
}

// StyleUsesOutlines reports whether style emits 3D PrimitiveShapes outlines and vein labels.
func StyleUsesOutlines(style string) bool {
	return style == StyleBoth || style == StyleOutline || style == ""
}

// TargetKind identifies an ore family or container type for 3D outline coloring and labeling.
type TargetKind uint8

const (
	TargetNone TargetKind = iota
	TargetDiamond
	TargetEmerald
	TargetAncientDebris
	TargetGold
	TargetNetherGold
	TargetIron
	TargetRedstone
	TargetLapis
	TargetCopper
	TargetCoal
	TargetNetherQuartz
	TargetChest
	TargetEnderChest
	TargetSpawner
	TargetSearch
)

// TargetMeta describes display properties of a highlighted TargetKind.
type TargetMeta struct {
	Kind     TargetKind
	OreID    string // empty for always-visible containers/spawners
	Label    string
	Color    color.RGBA
	Priority int // lower sorts first when label budget is tight
}

var targetMetaTable = map[TargetKind]TargetMeta{
	TargetDiamond:       {Kind: TargetDiamond, OreID: "diamond", Label: "Diamond", Color: color.RGBA{R: 0, G: 245, B: 255, A: 255}, Priority: 1},
	TargetAncientDebris: {Kind: TargetAncientDebris, OreID: "ancient_debris", Label: "Debris", Color: color.RGBA{R: 225, G: 70, B: 255, A: 255}, Priority: 1},
	TargetEmerald:       {Kind: TargetEmerald, OreID: "emerald", Label: "Emerald", Color: color.RGBA{R: 20, G: 255, B: 110, A: 255}, Priority: 2},
	TargetSpawner:       {Kind: TargetSpawner, Label: "Spawner", Color: color.RGBA{R: 255, G: 40, B: 200, A: 255}, Priority: 2},
	TargetEnderChest:    {Kind: TargetEnderChest, Label: "Ender/Shulker", Color: color.RGBA{R: 200, G: 80, B: 255, A: 255}, Priority: 3},
	TargetChest:         {Kind: TargetChest, Label: "Chest", Color: color.RGBA{R: 255, G: 175, B: 25, A: 255}, Priority: 3},
	TargetGold:          {Kind: TargetGold, OreID: "gold", Label: "Gold", Color: color.RGBA{R: 255, G: 215, B: 0, A: 255}, Priority: 4},
	TargetNetherGold:    {Kind: TargetNetherGold, OreID: "nether_gold", Label: "N.Gold", Color: color.RGBA{R: 255, G: 200, B: 30, A: 255}, Priority: 5},
	TargetLapis:         {Kind: TargetLapis, OreID: "lapis", Label: "Lapis", Color: color.RGBA{R: 55, G: 120, B: 255, A: 255}, Priority: 5},
	TargetRedstone:      {Kind: TargetRedstone, OreID: "redstone", Label: "Redstone", Color: color.RGBA{R: 255, G: 45, B: 45, A: 255}, Priority: 6},
	TargetIron:          {Kind: TargetIron, OreID: "iron", Label: "Iron", Color: color.RGBA{R: 235, G: 195, B: 155, A: 255}, Priority: 6},
	TargetCopper:        {Kind: TargetCopper, OreID: "copper", Label: "Copper", Color: color.RGBA{R: 255, G: 135, B: 45, A: 255}, Priority: 7},
	TargetNetherQuartz:  {Kind: TargetNetherQuartz, OreID: "nether_quartz", Label: "Quartz", Color: color.RGBA{R: 240, G: 240, B: 245, A: 255}, Priority: 7},
	TargetCoal:          {Kind: TargetCoal, OreID: "coal", Label: "Coal", Color: color.RGBA{R: 175, G: 175, B: 185, A: 255}, Priority: 8},
}

// TargetMetaFor returns metadata for kind.
func TargetMetaFor(kind TargetKind) (TargetMeta, bool) {
	m, ok := targetMetaTable[kind]
	return m, ok
}

var blockHashToTarget = buildBlockHashToTarget()

func buildBlockHashToTarget() map[uint32]TargetKind {
	m := make(map[uint32]TargetKind, 256)
	oreIDToKind := map[string]TargetKind{
		"coal":           TargetCoal,
		"copper":         TargetCopper,
		"iron":           TargetIron,
		"gold":           TargetGold,
		"redstone":       TargetRedstone,
		"lapis":          TargetLapis,
		"diamond":        TargetDiamond,
		"emerald":        TargetEmerald,
		"nether_quartz":  TargetNetherQuartz,
		"nether_gold":    TargetNetherGold,
		"ancient_debris": TargetAncientDebris,
	}
	for _, g := range oreCatalog {
		if k, ok := oreIDToKind[g.ID]; ok {
			for _, h := range g.Hashes {
				m[h] = k
			}
		}
	}

	add := func(name string, states map[string]any, kind TargetKind) {
		m[regHash(name, states)] = kind
	}
	cardinalDirs := []string{"north", "south", "east", "west"}
	chestBlocks := []string{
		"minecraft:chest", "minecraft:trapped_chest",
		"minecraft:copper_chest", "minecraft:exposed_copper_chest", "minecraft:weathered_copper_chest", "minecraft:oxidized_copper_chest",
		"minecraft:waxed_copper_chest", "minecraft:waxed_exposed_copper_chest", "minecraft:waxed_weathered_copper_chest", "minecraft:waxed_oxidized_copper_chest",
	}
	for _, name := range chestBlocks {
		add(name, nil, TargetChest)
		for _, dir := range cardinalDirs {
			add(name, map[string]any{"minecraft:cardinal_direction": dir}, TargetChest)
		}
		for dir := int32(0); dir <= 5; dir++ {
			add(name, map[string]any{"facing_direction": dir}, TargetChest)
		}
	}
	for dir := int32(0); dir <= 5; dir++ {
		add("minecraft:barrel", map[string]any{"facing_direction": dir, "open_bit": false}, TargetChest)
		add("minecraft:barrel", map[string]any{"facing_direction": dir, "open_bit": true}, TargetChest)
	}

	add("minecraft:ender_chest", nil, TargetEnderChest)
	for _, dir := range cardinalDirs {
		add("minecraft:ender_chest", map[string]any{"minecraft:cardinal_direction": dir}, TargetEnderChest)
	}
	for dir := int32(0); dir <= 5; dir++ {
		add("minecraft:ender_chest", map[string]any{"facing_direction": dir}, TargetEnderChest)
	}
	shulkerColors := []string{
		"white", "orange", "magenta", "light_blue", "yellow", "lime", "pink", "gray",
		"light_gray", "cyan", "purple", "blue", "brown", "green", "red", "black",
	}
	add("minecraft:undyed_shulker_box", nil, TargetEnderChest)
	add("minecraft:shulker_box", nil, TargetEnderChest)
	for _, c := range shulkerColors {
		add("minecraft:"+c+"_shulker_box", nil, TargetEnderChest)
	}

	add("minecraft:mob_spawner", nil, TargetSpawner)
	for state := int32(0); state <= 5; state++ {
		add("minecraft:trial_spawner", map[string]any{"trial_spawner_state": state, "ominous": false}, TargetSpawner)
		add("minecraft:trial_spawner", map[string]any{"trial_spawner_state": state, "ominous": true}, TargetSpawner)
	}
	for _, dir := range cardinalDirs {
		for _, vs := range []string{"inactive", "active", "unlocking", "ejecting"} {
			add("minecraft:vault", map[string]any{"minecraft:cardinal_direction": dir, "vault_state": vs, "ominous": false}, TargetSpawner)
			add("minecraft:vault", map[string]any{"minecraft:cardinal_direction": dir, "vault_state": vs, "ominous": true}, TargetSpawner)
		}
	}
	return m
}

// ClassifyBlock returns the TargetKind of a block network ID hash, or TargetNone if not highlighted.
func ClassifyBlock(id uint32) TargetKind {
	return blockHashToTarget[id]
}

// TargetBlock is one discovered ore or container at absolute block coordinates.
type TargetBlock struct {
	X, Y, Z int32
	Kind    TargetKind
}

// BlockCoord is a map key for one absolute block position within a dimension.
type BlockCoord struct {
	X, Y, Z int32
}

// ScanSubChunkPayload decodes one network-encoded sub-chunk (v1, v8, or v9) and returns
// all highlighted ore/container blocks found in layer 0.
func ScanSubChunkPayload(payload []byte, chunkX, subY, chunkZ int32) ([]TargetBlock, error) {
	r := bytes.NewBuffer(payload)
	found, _, err := scanOneSubChunk(r, chunkX, subY, chunkZ, true)
	return found, err
}

// ScanLevelChunkPayload decodes the first count inline sub-chunks of a LevelChunk payload
// and returns all highlighted ore/container blocks grouped by SubChunkKey.
func ScanLevelChunkPayload(payload []byte, dim, chunkX, chunkZ int32, count int) (map[SubChunkKey][]TargetBlock, error) {
	if count <= 0 {
		return nil, nil
	}
	r := bytes.NewBuffer(payload)
	baseSubY := int32(0)
	if dim == packet.DimensionOverworld {
		baseSubY = -4
	}
	out := make(map[SubChunkKey][]TargetBlock)
	for i := 0; i < count; i++ {
		fallbackY := baseSubY + int32(i)
		found, actualY, err := scanOneSubChunk(r, chunkX, fallbackY, chunkZ, false)
		if err != nil {
			return out, fmt.Errorf("sub-chunk %d: %w", i, err)
		}
		if len(found) > 0 {
			out[SubChunkKey{Dimension: dim, X: chunkX, Y: actualY, Z: chunkZ}] = found
		}
	}
	return out, nil
}

func scanOneSubChunk(r *bytes.Buffer, chunkX, fallbackSubY, chunkZ int32, forceSubY bool) ([]TargetBlock, int32, error) {
	ver, err := r.ReadByte()
	if err != nil {
		return nil, fallbackSubY, err
	}
	layers := byte(1)
	subY := fallbackSubY
	switch ver {
	case 1:
	case 8:
		l, err := r.ReadByte()
		if err != nil {
			return nil, subY, fmt.Errorf("truncated v8 header")
		}
		layers = l
	case 9:
		hdr := r.Next(2)
		if len(hdr) != 2 {
			return nil, subY, fmt.Errorf("truncated v9 header")
		}
		layers = hdr[0]
		if !forceSubY {
			subY = int32(int8(hdr[1]))
		}
	default:
		return nil, subY, fmt.Errorf("unknown sub-chunk version %d", ver)
	}

	var found []TargetBlock
	for l := byte(0); l < layers; l++ {
		blocks, err := scanStorage(r, chunkX, subY, chunkZ, l == 0)
		if err != nil {
			return nil, subY, fmt.Errorf("layer %d: %w", l, err)
		}
		if l == 0 && len(blocks) > 0 {
			found = blocks
		}
	}
	return found, subY, nil
}

func scanStorage(r *bytes.Buffer, chunkX, subY, chunkZ int32, collect bool) ([]TargetBlock, error) {
	head, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	if head&1 == 0 {
		return nil, fmt.Errorf("palette is NBT, not network IDs")
	}
	bits := int(head >> 1)
	words := 0
	perWord := 0
	switch bits {
	case 0:
	case 1, 2, 3, 4, 5, 6, 8, 16:
		perWord = 32 / bits
		words = (4096 + perWord - 1) / perWord
	default:
		return nil, fmt.Errorf("invalid bits per block %d", bits)
	}
	rawWords := r.Next(words * 4)
	if len(rawWords) != words*4 {
		return nil, fmt.Errorf("truncated block data")
	}

	n := int32(1)
	if bits != 0 {
		if err := protocol.Varint32(r, &n); err != nil {
			return nil, fmt.Errorf("palette size: %w", err)
		}
		if n <= 0 || n > 4096 {
			return nil, fmt.Errorf("invalid palette size %d", n)
		}
	}

	paletteKinds := make([]TargetKind, n)
	hasAnyTarget := false
	for i := int32(0); i < n; i++ {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			return nil, fmt.Errorf("palette entry: %w", err)
		}
		if collect {
			if k := ClassifyBlock(uint32(id)); k != TargetNone {
				paletteKinds[i] = k
				hasAnyTarget = true
			}
		}
	}

	if !collect || !hasAnyTarget {
		return nil, nil
	}

	baseX := chunkX << 4
	baseY := subY << 4
	baseZ := chunkZ << 4

	if bits == 0 {
		// Rare case: uniform 16x16x16 sub-chunk of a target block. Sample corners/surface only
		// to avoid flooding 4096 shapes from a single uniform block volume.
		k := paletteKinds[0]
		return []TargetBlock{{X: baseX + 8, Y: baseY + 8, Z: baseZ + 8, Kind: k}}, nil
	}

	mask := uint32((1 << bits) - 1)
	var found []TargetBlock
	for idx := 0; idx < 4096; idx++ {
		wIdx := idx / perWord
		shift := uint((idx % perWord) * bits)
		word := binary.LittleEndian.Uint32(rawWords[wIdx*4 : wIdx*4+4])
		pIdx := int((word >> shift) & mask)
		if pIdx < len(paletteKinds) {
			if k := paletteKinds[pIdx]; k != TargetNone {
				lx := int32((idx >> 8) & 0xF)
				lz := int32((idx >> 4) & 0xF)
				ly := int32(idx & 0xF)
				found = append(found, TargetBlock{
					X:    baseX + lx,
					Y:    baseY + ly,
					Z:    baseZ + lz,
					Kind: k,
				})
			}
		}
	}
	return found, nil
}

type shapeSig struct {
	kind  TargetKind
	label string
	pos   mgl32.Vec3
}

// OutlineTracker computes incremental *packet.PrimitiveShapes updates (colored 3D wireframe
// BoxShape cubes + through-wall vein TextShape markers) around the player's position.
type OutlineTracker struct {
	radius    float32
	maxBoxes  int
	maxLabels int
	maxFrames int
	active    map[uint64]shapeSig
	activeDim int32
	hasActive bool
}

// NewOutlineTracker creates an OutlineTracker with safe defaults.
func NewOutlineTracker() *OutlineTracker {
	return &OutlineTracker{
		radius:    DefaultOutlineRadius,
		maxBoxes:  MaxOutlineBoxes,
		maxLabels: MaxOutlineLabels,
		maxFrames: MaxOutlineFrames,
		active:    make(map[uint64]shapeSig, 256),
	}
}

// ActiveCount returns the number of PrimitiveShapes currently displayed on the client.
func (o *OutlineTracker) ActiveCount() int {
	return len(o.active)
}

// Clear returns PrimitiveShapes removal packets for every active shape and resets tracker state.
func (o *OutlineTracker) Clear() []packet.Packet {
	if len(o.active) == 0 {
		o.hasActive = false
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(o.active))
	for id := range o.active {
		removals = append(removals, removeShape(id))
	}
	clear(o.active)
	o.hasActive = false
	return batchPrimitiveShapes(removals)
}

// Sync scans targets from cache within radius of (px, py, pz) in dim, filters them by filter's
// selected ores (always including chests/containers/spawners), and returns minimal diff packets.
func (o *OutlineTracker) Sync(cache *ChunkCache, filter *Filter, dim int32, px, py, pz float32) []packet.Packet {
	if cache == nil {
		return o.Clear()
	}

	var delta []protocol.PrimitiveShape
	if o.hasActive && o.activeDim != dim {
		for id := range o.active {
			delta = append(delta, removeShape(id))
		}
		clear(o.active)
	}

	type scoredTarget struct {
		blk   TargetBlock
		dist2 float32
		meta  TargetMeta
	}
	r2 := o.radius * o.radius
	var scored []scoredTarget
	if filter != nil && filter.SearchBlock() != "" {
		coords := cache.BlocksMatchingNear(dim, px, py, pz, o.radius, filter.MatchesSearch)
		meta := filter.searchMeta
		scored = make([]scoredTarget, 0, len(coords))
		for _, c := range coords {
			dx := float32(c.X) + 0.5 - px
			dy := float32(c.Y) + 0.5 - py
			dz := float32(c.Z) + 0.5 - pz
			d2 := dx*dx + dy*dy + dz*dz
			if d2 > r2 {
				continue
			}
			scored = append(scored, scoredTarget{
				blk:   TargetBlock{X: c.X, Y: c.Y, Z: c.Z, Kind: TargetSearch},
				dist2: d2,
				meta:  meta,
			})
		}
	} else {
		selected := map[string]bool(nil)
		if filter != nil {
			selected = filter.SelectedOres()
		}
		rawTargets := cache.TargetsNear(dim, px, py, pz, o.radius)
		scored = make([]scoredTarget, 0, len(rawTargets))
		for _, tb := range rawTargets {
			meta, ok := TargetMetaFor(tb.Kind)
			if !ok {
				continue
			}
			if meta.OreID != "" && selected != nil && !selected[meta.OreID] {
				continue
			}
			dx := float32(tb.X) + 0.5 - px
			dy := float32(tb.Y) + 0.5 - py
			dz := float32(tb.Z) + 0.5 - pz
			d2 := dx*dx + dy*dy + dz*dz
			if d2 > r2 {
				continue
			}
			scored = append(scored, scoredTarget{blk: tb, dist2: d2, meta: meta})
		}
	}

	const proxR2 float32 = 10 * 10
	sort.Slice(scored, func(i, j int) bool {
		iNear, jNear := scored[i].dist2 <= proxR2, scored[j].dist2 <= proxR2
		if iNear != jNear {
			return iNear
		}
		if !iNear && scored[i].meta.Priority != scored[j].meta.Priority {
			return scored[i].meta.Priority < scored[j].meta.Priority
		}
		if scored[i].dist2 != scored[j].dist2 {
			return scored[i].dist2 < scored[j].dist2
		}
		if scored[i].blk.X != scored[j].blk.X {
			return scored[i].blk.X < scored[j].blk.X
		}
		if scored[i].blk.Y != scored[j].blk.Y {
			return scored[i].blk.Y < scored[j].blk.Y
		}
		return scored[i].blk.Z < scored[j].blk.Z
	})
	if len(scored) > o.maxBoxes {
		scored = scored[:o.maxBoxes]
	}

	desired := make(map[uint64]shapeSig, len(scored)*2+o.maxLabels)
	desiredShapes := make(map[uint64]protocol.PrimitiveShape, len(scored)*2+o.maxLabels)

	byCoord := make(map[BlockCoord]TargetKind, len(scored))
	for _, s := range scored {
		byCoord[BlockCoord{X: s.blk.X, Y: s.blk.Y, Z: s.blk.Z}] = s.blk.Kind
	}

	lodDist2 := DefaultOutlineLODDist * DefaultOutlineLODDist
	boxDist2 := DefaultOutlineBoxDist * DefaultOutlineBoxDist
	for i, s := range scored {
		pos := mgl32.Vec3{float32(s.blk.X) + 0.5, float32(s.blk.Y) + 0.5, float32(s.blk.Z) + 0.5}
		if i < o.maxFrames {
			var hiddenMask uint8
			for idx, d := range BlockFaceDirs {
				nb := BlockCoord{X: s.blk.X + d[0], Y: s.blk.Y + d[1], Z: s.blk.Z + d[2]}
				if byCoord[nb] == s.blk.Kind {
					hiddenMask |= 1 << uint(idx)
				}
			}
			if s.dist2 <= lodDist2 {
				for _, face := range VisibleBlockFaces(px, py, pz, s.blk.X, s.blk.Y, s.blk.Z, hiddenMask, false) {
					fid := blockShapeID((faceShapeBaseNS+uint64(face.Index))<<48, dim, s.blk.X, s.blk.Y, s.blk.Z)
					fpos := pos.Add(face.Offset)
					fsig := shapeSig{kind: s.blk.Kind, label: "face", pos: fpos}
					desired[fid] = fsig
					if prev, ok := o.active[fid]; !ok || prev != fsig {
						desiredShapes[fid] = MakeBlockFaceShape(fid, dim, fpos, face.Rotation, s.meta.Color, o.radius+12)
					}
				}
			} else if hiddenMask != 0x3F {
				fid := blockShapeID(frameShapeNamespace, dim, s.blk.X, s.blk.Y, s.blk.Z)
				fsig := shapeSig{kind: s.blk.Kind, label: "frame", pos: pos}
				desired[fid] = fsig
				if prev, ok := o.active[fid]; !ok || prev != fsig {
					desiredShapes[fid] = MakeBlockHollowFrameShape(fid, dim, pos, s.meta.Color, o.radius+12)
				}
			}
		}
		if s.dist2 <= boxDist2 || i < o.maxFrames {
			id := blockShapeID(boxShapeNamespace, dim, s.blk.X, s.blk.Y, s.blk.Z)
			sig := shapeSig{kind: s.blk.Kind, pos: pos}
			desired[id] = sig
			if prev, ok := o.active[id]; !ok || prev != sig {
				desiredShapes[id] = MakeBlockBoxShape(id, dim, pos, s.meta.Color, o.radius+12)
			}
		}
	}

	// Cluster connected blocks of the same kind into veins for crisp through-wall labels.
	type vein struct {
		anchor BlockCoord
		center mgl32.Vec3
		kind   TargetKind
		meta   TargetMeta
		count  int
		dist2  float32
	}
	visited := make(map[BlockCoord]bool, len(byCoord))
	var veins []vein
	neighbors := [6]BlockCoord{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}}

	for _, s := range scored {
		start := BlockCoord{X: s.blk.X, Y: s.blk.Y, Z: s.blk.Z}
		if visited[start] {
			continue
		}
		visited[start] = true
		queue := []BlockCoord{start}
		var sumX, sumY, sumZ float64
		count := 0
		anchor := start
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			count++
			sumX += float64(cur.X) + 0.5
			sumY += float64(cur.Y) + 0.5
			sumZ += float64(cur.Z) + 0.5
			if cur.X < anchor.X || (cur.X == anchor.X && (cur.Y < anchor.Y || (cur.Y == anchor.Y && cur.Z < anchor.Z))) {
				anchor = cur
			}
			for _, d := range neighbors {
				nb := BlockCoord{X: cur.X + d.X, Y: cur.Y + d.Y, Z: cur.Z + d.Z}
				if !visited[nb] && byCoord[nb] == s.blk.Kind {
					visited[nb] = true
					queue = append(queue, nb)
				}
			}
		}
		center := mgl32.Vec3{
			float32(sumX / float64(count)),
			float32(sumY / float64(count)),
			float32(sumZ / float64(count)),
		}
		dx, dy, dz := center[0]-px, center[1]-py, center[2]-pz
		veins = append(veins, vein{
			anchor: anchor,
			center: center,
			kind:   s.blk.Kind,
			meta:   s.meta,
			count:  count,
			dist2:  dx*dx + dy*dy + dz*dz,
		})
	}

	sort.Slice(veins, func(i, j int) bool {
		if veins[i].meta.Priority != veins[j].meta.Priority {
			return veins[i].meta.Priority < veins[j].meta.Priority
		}
		return veins[i].dist2 < veins[j].dist2
	})
	if len(veins) > o.maxLabels {
		veins = veins[:o.maxLabels]
	}

	for _, v := range veins {
		id := blockShapeID(labelShapeNamespace, dim, v.anchor.X, v.anchor.Y, v.anchor.Z)
		label := v.meta.Label
		if v.count > 1 {
			label = fmt.Sprintf("%s x%d", v.meta.Label, v.count)
		}
		sig := shapeSig{kind: v.kind, label: label, pos: v.center}
		desired[id] = sig
		if prev, ok := o.active[id]; !ok || prev != sig {
			desiredShapes[id] = makeThroughWallLabelShape(id, dim, v.center, label, v.meta.Color, o.radius+12)
		}
	}

	// Emit removals first for any shape no longer desired.
	for id := range o.active {
		if _, keep := desired[id]; !keep {
			delta = append(delta, removeShape(id))
			delete(o.active, id)
		}
	}
	// Emit additions/updates.
	for id, shape := range desiredShapes {
		delta = append(delta, shape)
		o.active[id] = desired[id]
	}
	o.activeDim = dim
	o.hasActive = len(o.active) > 0

	return batchPrimitiveShapes(delta)
}

// BlockFaceSpec describes one face of a 1x1x1 block cube for world-locked 3D outlines.
type BlockFaceSpec struct {
	Index    uint8      // 0=+Z, 1=-Z, 2=+X, 3=-X, 4=+Y, 5=-Y
	Offset   mgl32.Vec3 // offset from block center (bx+0.5, by+0.5, bz+0.5)
	Rotation mgl32.Vec3 // Euler angles (pitch, yaw, roll) in degrees
}

// BlockFaceDirs holds the 6 cardinal neighbor coordinate offsets corresponding to FacePosZ..FaceNegY.
var BlockFaceDirs = [6][3]int32{
	{0, 0, 1}, {0, 0, -1},
	{1, 0, 0}, {-1, 0, 0},
	{0, 1, 0}, {0, -1, 0},
}

var allBlockFaces = [6]BlockFaceSpec{
	{Index: 0, Offset: mgl32.Vec3{0, 0, BlockFaceOffset}, Rotation: mgl32.Vec3{0, 0, 0}},
	{Index: 1, Offset: mgl32.Vec3{0, 0, -BlockFaceOffset}, Rotation: mgl32.Vec3{0, 180, 0}},
	{Index: 2, Offset: mgl32.Vec3{BlockFaceOffset, 0, 0}, Rotation: mgl32.Vec3{0, 90, 0}},
	{Index: 3, Offset: mgl32.Vec3{-BlockFaceOffset, 0, 0}, Rotation: mgl32.Vec3{0, -90, 0}},
	{Index: 4, Offset: mgl32.Vec3{0, BlockFaceOffset, 0}, Rotation: mgl32.Vec3{90, 0, 0}},
	{Index: 5, Offset: mgl32.Vec3{0, -BlockFaceOffset, 0}, Rotation: mgl32.Vec3{-90, 0, 0}},
}

// VisibleBlockFaces returns exposed cube faces for block (bx, by, bz) excluding any faces set in
// hiddenMask. When allSix is false, only front-facing faces visible from viewer eye (px, py, pz) are
// returned (1-3 faces when outside the block, nil when inside).
func VisibleBlockFaces(px, py, pz float32, bx, by, bz int32, hiddenMask uint8, allSix bool) []BlockFaceSpec {
	var out [6]BlockFaceSpec
	n := 0
	if allSix {
		for _, f := range allBlockFaces {
			if hiddenMask&(1<<f.Index) == 0 {
				out[n] = f
				n++
			}
		}
		return out[:n]
	}
	fbx, fby, fbz := float32(bx), float32(by), float32(bz)
	if pz > fbz+1 && hiddenMask&FacePosZ == 0 {
		out[n] = allBlockFaces[0]
		n++
	} else if pz < fbz && hiddenMask&FaceNegZ == 0 {
		out[n] = allBlockFaces[1]
		n++
	}
	if px > fbx+1 && hiddenMask&FacePosX == 0 {
		out[n] = allBlockFaces[2]
		n++
	} else if px < fbx && hiddenMask&FaceNegX == 0 {
		out[n] = allBlockFaces[3]
		n++
	}
	if py > fby+1 && hiddenMask&FacePosY == 0 {
		out[n] = allBlockFaces[4]
		n++
	} else if py < fby && hiddenMask&FaceNegY == 0 {
		out[n] = allBlockFaces[5]
		n++
	}
	if n == 0 {
		return nil
	}
	return out[:n]
}

// BlockFaces returns either all 6 cube faces (allSix=true) or the front-facing cube faces
// visible from viewer eye position (px, py, pz) for block (bx, by, bz).
func BlockFaces(px, py, pz float32, bx, by, bz int32, allSix bool) []BlockFaceSpec {
	return VisibleBlockFaces(px, py, pz, bx, by, bz, 0, allSix)
}

// MakeBlockBoxShape builds a depth-tested 12-edge 3D wireframe cube around one block.
func MakeBlockBoxShape(id uint64, dim int32, center mgl32.Vec3, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeBox),
		Location:          protocol.Option(center),
		Scale:             protocol.Option(float32(1.0)),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.BoxShape{
			BoxBound: mgl32.Vec3{1.01, 1.01, 1.01},
		},
	}
}

// MakeBlockFaceShape builds one world-locked, zero-shading hollow square outline placed
// directly on a block face, visible through walls (DepthTest=false).
func MakeBlockFaceShape(id uint64, dim int32, facePos, faceRot mgl32.Vec3, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeText),
		Location:          protocol.Option(facePos),
		Rotation:          protocol.Option(faceRot),
		Scale:             protocol.Option(BlockFrameScale),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.TextShape{
			Text:             BlockFrameText,
			UseRotation:      true,
			BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 0}),
			LineGapHeight:    BlockFaceLineGap,
			DepthTest:        false,
			ShowBackface:     false,
			ShowBackfaceText: true,
		},
	}
}

// MakeBlockHollowFrameShape builds a lightweight single camera-facing hollow outline
// (zero background shading) visible through walls.
func MakeBlockHollowFrameShape(id uint64, dim int32, center mgl32.Vec3, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeText),
		Location:          protocol.Option(center),
		Scale:             protocol.Option(BlockFrameScale),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.TextShape{
			Text:             BlockFrameText,
			UseRotation:      false,
			BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 0}),
			LineGapHeight:    BlockFaceLineGap,
			DepthTest:        false,
			ShowBackface:     false,
			ShowBackfaceText: true,
		},
	}
}

func makeThroughWallLabelShape(id uint64, dim int32, pos mgl32.Vec3, text string, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeText),
		Location:          protocol.Option(pos),
		Scale:             protocol.Option(float32(0.75)),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.TextShape{
			Text:             text,
			UseRotation:      false,
			BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 110}),
			DepthTest:        false, // Always renders through walls in Bedrock 26.20+
			ShowBackface:     true,
			ShowBackfaceText: true,
		},
	}
}

func removeShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:      id,
		ExtraShapeData: &protocol.LastShape{},
	}
}

func blockShapeID(namespace uint64, dim, x, y, z int32) uint64 {
	// Pack dimension (2 bits) + signed x (19 bits) + y (11 bits) + z (16 bits) into 48 low bits,
	// XOR-folded safely to avoid negative-coord collisions across typical world coordinates.
	ux := uint64(uint32(x)) & 0x7FFFF
	uy := uint64(uint32(y+256)) & 0x7FF
	uz := uint64(uint32(z)) & 0xFFFF
	ud := uint64(uint32(dim+1)) & 0x3
	return namespace | (ud << 46) | (ux << 27) | (uy << 16) | uz
}

func batchPrimitiveShapes(shapes []protocol.PrimitiveShape) []packet.Packet {
	if len(shapes) == 0 {
		return nil
	}
	out := make([]packet.Packet, 0, (len(shapes)+MaxShapesPerPacket-1)/MaxShapesPerPacket)
	for i := 0; i < len(shapes); i += MaxShapesPerPacket {
		end := min(i+MaxShapesPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		out = append(out, &packet.PrimitiveShapes{Shapes: chunk})
	}
	return out
}

// MovedEnough reports whether (x1,y1,z1) is at least threshold blocks away from (x2,y2,z2).
func MovedEnough(x1, y1, z1, x2, y2, z2, threshold float32) bool {
	dx, dy, dz := x1-x2, y1-y2, z1-z2
	return float32(math.Sqrt(float64(dx*dx+dy*dy+dz*dz))) >= threshold
}
