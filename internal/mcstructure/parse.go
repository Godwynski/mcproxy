package mcstructure

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

const (
	maxDecompressedSize = 64 << 20
	maxVolume           = 4_000_000
	maxBlocks           = 250_000
)

// Pos is an integer block coordinate.
type Pos struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
	Z int32 `json:"z"`
}

// Block is one survival-buildable block extracted from a parsed .mcstructure file.
type Block struct {
	X, Y, Z     int32
	Name        string
	States      map[string]any
	ItemName    string
	AltItems    []string
	DoublePlace bool
	NonSolid    bool
	Waterlogged bool // stands in a water source, set by FillFluids
	palette     int  // one-based palette index, when imported from NBT
}

// Structure holds the decoded, un-transformed contents of an .mcstructure file.
type Structure struct {
	Size          [3]int32
	Origin        [3]int32
	Blocks        []Block
	Linked        []Block // automatically created by placing a companion block
	Fluids        []Block // still water and lava, placed only after FillFluids
	Imported      int     // non-air primary cells, including unsupported blocks
	Skipped       int
	SkippedByName map[string]int
	Flows         []Pos // cells that water runs through by itself
	air           []uint64
	waterlogged   []int // indexes into Blocks, for FillFluids
}

// PlacedBlock is one survival block positioned and oriented in world coordinates.
type PlacedBlock struct {
	Pos         Pos
	Local       Pos
	Layer       int32
	Name        string
	States      map[string]any
	ExactHash   uint32
	DefaultHash uint32
	ItemName    string
	AltItems    []string
	DoublePlace bool
	NonSolid    bool
	Waterlogged bool // goes into a water source, see Water
	HingeRight  bool // a door hangs on its right side; only its upper half says so
}

// Blueprint is a Structure anchored at a world origin with rotation and mirror applied.
type Blueprint struct {
	Name              string
	Origin            Pos
	Rotation          int
	Mirror            string
	Size              [3]int32
	BoundsMin         Pos
	BoundsMax         Pos
	Blocks            []PlacedBlock
	Linked            []PlacedBlock
	Flows             map[Pos]bool // cells that water runs through by itself
	Imported          int
	ByPos             map[Pos]int
	Layers            [][]int
	PaletteHashToName map[uint32]string
	Skipped           int
	SkippedByName     map[string]int
}

// LoadFile reads and parses a Bedrock .mcstructure file from disk.
func LoadFile(path string) (*Structure, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := readStructureBytes(file)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func readStructureBytes(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxDecompressedSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxDecompressedSize {
		return nil, fmt.Errorf("mcstructure: data exceeds %d bytes", maxDecompressedSize)
	}
	return raw, nil
}

func decodeCompound(raw []byte) (map[string]any, error) {
	var doc map[string]any
	r := bytes.NewReader(raw)
	d := nbt.NewDecoderWithEncoding(r, nbt.LittleEndian)
	d.CompoundListLimits = map[string]int32{"block_palette": 65_536, "entities": 65_536}
	if err := d.Decode(&doc); err != nil {
		return nil, fmt.Errorf("mcstructure: nbt decode: %w", err)
	}
	if r.Len() != 0 {
		return nil, errors.New("mcstructure: trailing NBT data")
	}
	return doc, nil
}

func arraySlice[T byte | int32 | int64](value any, limit int) []T {
	if list, ok := value.([]T); ok && len(list) <= limit {
		return list
	}
	v := reflect.ValueOf(value)
	if v.Kind() != reflect.Array || v.Type().Elem() != reflect.TypeFor[T]() || v.Len() > limit {
		return nil
	}
	out := make([]T, v.Len())
	reflect.Copy(reflect.ValueOf(out), v)
	return out
}

// Parse decodes version 1 and 2 Bedrock structures, including native zlib exports.
func Parse(data []byte) (*Structure, error) {
	if len(data) == 0 {
		return nil, errors.New("mcstructure: empty data")
	}
	if len(data) > maxDecompressedSize {
		return nil, fmt.Errorf("mcstructure: data exceeds %d bytes", maxDecompressedSize)
	}
	raw := data
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("mcstructure: gzip header: %w", err)
		}
		defer gz.Close()
		decompressed, err := readStructureBytes(gz)
		if err != nil {
			return nil, fmt.Errorf("mcstructure: gzip read: %w", err)
		}
		raw = decompressed
	}

	doc, err := decodeCompound(raw)
	if err != nil {
		return nil, err
	}
	version := int32(1)
	if tag, exists := doc["format_version"]; exists {
		version, _ = tag.(int32)
	}
	if version != 1 && version != 2 {
		return nil, fmt.Errorf("mcstructure: unsupported version %d", version)
	}
	size := arraySlice[int32](doc["size"], 3)
	if len(size) != 3 {
		return nil, errors.New("mcstructure: size must contain three integers")
	}
	sx, sy, sz := size[0], size[1], size[2]
	if sx <= 0 || sy <= 0 || sz <= 0 {
		return nil, fmt.Errorf("mcstructure: non-positive size %v", size)
	}
	if sy > 512 {
		return nil, errors.New("mcstructure: height exceeds 512 blocks")
	}
	if int64(sx)*int64(sy) > maxVolume || int64(sx)*int64(sy)*int64(sz) > maxVolume {
		return nil, fmt.Errorf("mcstructure: volume exceeds limit %d", maxVolume)
	}
	vol := int(int64(sx) * int64(sy) * int64(sz))
	body, _ := doc["structure"].(map[string]any)
	if tag, exists := doc["compression"]; exists {
		compression, ok := tag.(int32)
		switch {
		case !ok || compression < 0 || compression > 1 || (version == 1 && compression != 0):
			return nil, errors.New("mcstructure: unsupported compression")
		case compression == 1:
			z, err := zlib.NewReader(bytes.NewReader(arraySlice[byte](doc["structure"], maxDecompressedSize)))
			if err != nil {
				return nil, fmt.Errorf("mcstructure: zlib header: %w", err)
			}
			decompressed, readErr := readStructureBytes(z)
			_ = z.Close()
			if readErr != nil {
				return nil, fmt.Errorf("mcstructure: zlib read: %w", readErr)
			}
			body, err = decodeCompound(decompressed)
			if err != nil {
				return nil, err
			}
		}
	}

	layers, _ := body["block_indices"].([]any)
	if len(layers) < 1 || len(layers) > 2 {
		return nil, errors.New("mcstructure: expected one or two block index layers")
	}
	var indices [2][]int32
	for i, layer := range layers {
		indices[i] = arraySlice[int32](layer, vol)
		if len(indices[i]) != vol {
			return nil, fmt.Errorf("mcstructure: block_indices[%d] length does not match volume %d", i, vol)
		}
	}
	palettes, _ := body["palette"].(map[string]any)
	palette := selectPalette(palettes)
	entries, _ := palette["block_palette"].([]any)
	if len(entries) == 0 {
		return nil, errors.New("mcstructure: empty block palette")
	}
	blocks := make([]Block, len(entries))
	for i, rawEntry := range entries {
		entry, _ := rawEntry.(map[string]any)
		name, _ := entry["name"].(string)
		if name == "" {
			return nil, fmt.Errorf("mcstructure: missing name at palette index %d", i)
		}
		name = normalizeBlockName(name)
		states, _ := entry["states"].(map[string]any)
		states = normalizeStates(states)
		name, states = UpgradeBlockState(name, states)
		item, alts, dbl, _ := ResolveSurvivalItem(name, states)
		if known := vanillaByName(); known != nil && known[name] == nil && strings.HasPrefix(name, "minecraft:") {
			item = "" // this version has no such block, so there is nothing to place
		}
		blocks[i] = Block{Name: name, States: states, ItemName: item, AltItems: alts, DoublePlace: dbl, NonSolid: IsNonSolidBlock(name), palette: i + 1}
	}

	var origin [3]int32
	if v := arraySlice[int32](doc["structure_world_origin"], 3); len(v) == 3 {
		copy(origin[:], v)
	}

	st := &Structure{
		Size:          [3]int32{sx, sy, sz},
		Origin:        origin,
		SkippedByName: map[string]int{},
	}

	entities, _ := body["entities"].([]any)
	positionData, _ := palette["block_position_data"].(map[string]any)
	for label, count := range map[string]int{"entities": len(entities), "block entity data": len(positionData)} {
		if count != 0 {
			st.SkippedByName[label] = count
		}
	}
	placed := map[int]int{} // cell to index into st.Blocks
	for layer, cells := range indices {
		for idx, pIdx := range cells {
			if pIdx < -1 || int(pIdx) >= len(blocks) {
				return nil, fmt.Errorf("mcstructure: invalid palette index %d at layer %d offset %d", pIdx, layer, idx)
			}
			if pIdx == -1 {
				continue
			}
			b := blocks[pIdx]
			if isAirName(strings.TrimPrefix(b.Name, "minecraft:")) {
				if layer == 0 {
					if st.air == nil {
						st.air = make([]uint64, (vol+63)/64)
					}
					st.air[idx/64] |= uint64(1) << (idx % 64)
				}
				continue
			}
			b.X, b.Y, b.Z = int32(idx)/(sy*sz), int32(idx)/sz%sy, int32(idx)%sz
			depth, _ := stateInt(b.States["liquid_depth"])
			fluid := Fluid(b.Name)
			if layer == 1 {
				i, stands := placed[idx]
				switch {
				case fluid != "water":
					st.SkippedByName["extra layer: "+b.Name]++
				case depth != 0:
					st.SkippedByName[skipFlowing]++
					st.Flows = append(st.Flows, Pos{b.X, b.Y, b.Z})
				case !stands: // the block it goes with is left out too
				case isPair(st.Blocks[i].Name):
					st.SkippedByName[skipWetDoor]++
				default:
					st.SkippedByName[skipWaterlogged]++
					st.waterlogged = append(st.waterlogged, i)
				}
				continue
			}
			st.Imported++
			if st.Imported > maxBlocks {
				return nil, fmt.Errorf("mcstructure: more than %d non-air blocks", maxBlocks)
			}
			switch {
			case b.ItemName == "":
				st.Skipped++
				if fluid != "" && depth != 0 {
					st.SkippedByName[skipFlowing]++
					if fluid == "water" {
						st.Flows = append(st.Flows, Pos{b.X, b.Y, b.Z})
					}
					break
				}
				if fluid != "" {
					b.Name, b.ItemName, b.NonSolid = "minecraft:"+fluid, "minecraft:"+fluid+"_bucket", true
				}
				st.SkippedByName[b.Name]++
				if fluid != "" {
					st.Fluids = append(st.Fluids, b)
				}
			case stateBool(b.States, "upper_block_bit") || stateBool(b.States, "head_piece_bit"):
				st.Linked = append(st.Linked, b)
			default:
				if len(indices) > 1 {
					placed[idx] = len(st.Blocks)
				}
				st.Blocks = append(st.Blocks, b)
			}
		}
	}
	return st, nil
}

// isPair reports whether a block fills two cells.
func isPair(name string) bool {
	name = strings.TrimPrefix(name, "minecraft:")
	return strings.HasSuffix(name, "_door") || name == "bed" || strings.HasSuffix(name, "_bed")
}

func selectPalette(palettes map[string]any) map[string]any {
	if def, ok := palettes["default"].(map[string]any); ok && def["block_palette"] != nil {
		return def
	}
	names := make([]string, 0, len(palettes))
	for k := range palettes {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if palette, ok := palettes[k].(map[string]any); ok && palette["block_palette"] != nil {
			return palette
		}
	}
	return nil
}

func normalizeStates(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch tv := v.(type) {
		case uint8:
			out[k] = tv != 0
		case int8:
			out[k] = tv != 0
		case bool:
			out[k] = tv
		case int16:
			out[k] = int32(tv)
		case int32:
			out[k] = tv
		case int64:
			out[k] = int32(tv)
		case int:
			out[k] = int32(tv)
		case string:
			out[k] = tv
		default:
			out[k] = tv
		}
	}
	return out
}

// HashBlockState computes the Bedrock FNV-1a 32 network block ID hash for {name, states}
// without panicking on integer or uint8 NBT state types.
func HashBlockState(name string, states map[string]any) uint32 {
	return xray.Hash(name, states)
}

// NormalizeRotation snaps rotation in degrees to 0, 90, 180, or 270.
func NormalizeRotation(rot int) int {
	r := ((rot % 360) + 360) % 360
	switch {
	case r >= 45 && r < 135:
		return 90
	case r >= 135 && r < 225:
		return 180
	case r >= 225 && r < 315:
		return 270
	default:
		return 0
	}
}

// NormalizeMirror normalizes a mirror axis string to "none", "x", or "z".
func NormalizeMirror(mirror string) string {
	switch strings.ToLower(strings.TrimSpace(mirror)) {
	case "x":
		return "x"
	case "z":
		return "z"
	default:
		return "none"
	}
}

// Transform converts the Structure into a world-anchored Blueprint with mirror and clockwise Y rotation.
func (s *Structure) Transform(name string, origin Pos, rotation int, mirror string) *Blueprint {
	rot := NormalizeRotation(rotation)
	mir := NormalizeMirror(mirror)
	sx, sy, sz := s.Size[0], s.Size[1], s.Size[2]

	outSX, outSZ := sx, sz
	if rot == 90 || rot == 270 {
		outSX, outSZ = sz, sx
	}

	bp := &Blueprint{
		Name:              name,
		Origin:            origin,
		Rotation:          rot,
		Mirror:            mir,
		Size:              [3]int32{outSX, sy, outSZ},
		BoundsMin:         origin,
		BoundsMax:         Pos{X: origin.X + outSX - 1, Y: origin.Y + sy - 1, Z: origin.Z + outSZ - 1},
		Blocks:            make([]PlacedBlock, 0, len(s.Blocks)),
		ByPos:             make(map[Pos]int, len(s.Blocks)),
		Layers:            make([][]int, sy),
		PaletteHashToName: make(map[uint32]string),
		Imported:          s.Imported,
		Skipped:           s.Skipped,
		SkippedByName:     maps.Clone(s.SkippedByName),
	}

	variants := make(map[int]PlacedBlock)
	transform := func(b Block) PlacedBlock {
		p, cached := variants[b.palette]
		if !cached {
			states := transformStates(b.Name, b.States, rot, mir)
			p = PlacedBlock{Name: b.Name, States: states, ExactHash: HashBlockState(b.Name, states),
				DefaultHash: HashBlockState(b.Name, nil), ItemName: b.ItemName, AltItems: b.AltItems,
				DoublePlace: b.DoublePlace, NonSolid: b.NonSolid}
			if b.palette != 0 {
				variants[b.palette] = p
			}
			bp.PaletteHashToName[p.ExactHash] = b.Name
			bp.PaletteHashToName[p.DefaultHash] = b.Name
		}
		p.Local = s.TransformLocal(Pos{b.X, b.Y, b.Z}, rot, mir)
		p.Pos = Pos{origin.X + p.Local.X, origin.Y + p.Local.Y, origin.Z + p.Local.Z}
		p.Layer = b.Y
		p.Waterlogged = b.Waterlogged
		return p
	}
	for _, at := range s.Flows {
		local := s.TransformLocal(at, rot, mir)
		if bp.Flows == nil {
			bp.Flows = make(map[Pos]bool, len(s.Flows))
		}
		bp.Flows[Pos{origin.X + local.X, origin.Y + local.Y, origin.Z + local.Z}] = true
	}
	for _, b := range s.Blocks {
		p := transform(b)
		idx := len(bp.Blocks)
		bp.Blocks = append(bp.Blocks, p)
		bp.ByPos[p.Pos] = idx
		if b.Y >= 0 && b.Y < sy {
			bp.Layers[b.Y] = append(bp.Layers[b.Y], idx)
		}
	}
	for _, b := range s.Linked {
		p := transform(b)
		bp.Linked = append(bp.Linked, p)
		if i, ok := bp.ByPos[Pos{X: p.Pos.X, Y: p.Pos.Y - 1, Z: p.Pos.Z}]; ok && strings.HasSuffix(p.Name, "_door") {
			bp.Blocks[i].HingeRight = stateBool(p.States, "door_hinge_bit")
		}
	}
	return bp
}

// TransformLocal turns a coordinate in the source into a coordinate in the rotated bounds.
func (s *Structure) TransformLocal(pos Pos, rot int, mir string) Pos {
	x, z := pos.X, pos.Z
	if mir == "x" {
		x = s.Size[0] - 1 - x
	} else if mir == "z" {
		z = s.Size[2] - 1 - z
	}
	switch rot {
	case 90:
		x, z = s.Size[2]-1-z, x
	case 180:
		x, z = s.Size[0]-1-x, s.Size[2]-1-z
	case 270:
		x, z = z, s.Size[0]-1-x
	}
	return Pos{x, pos.Y, z}
}

func transformStates(name string, in map[string]any, rot int, mir string) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out, across := maps.Clone(in), mir
	if strings.HasSuffix(name, "_door") || strings.HasSuffix(name, "anvil") { // named a quarter turn off the way they face
		across = map[string]string{"x": "z", "z": "x"}[mir]
	}
	for _, key := range []string{"minecraft:cardinal_direction", "minecraft:facing_direction", "minecraft:block_face"} {
		if v, ok := out[key].(string); ok {
			out[key] = transformCardinalName(v, rot, across)
		}
	}
	if v, ok := out["torch_facing_direction"].(string); ok {
		out["torch_facing_direction"] = transformCardinalName(v, rot, mir)
	}
	if v, ok := stateInt(out["facing_direction"]); ok && v >= 2 && v <= 5 {
		out["facing_direction"] = transformFacingDir(v, rot, mir)
	}
	if v, ok := out["pillar_axis"].(string); ok {
		if (rot == 90 || rot == 270) && (v == "x" || v == "z") {
			if v == "x" {
				out["pillar_axis"] = "z"
			} else {
				out["pillar_axis"] = "x"
			}
		}
	}
	if v, ok := stateInt(out["weirdo_direction"]); ok && v >= 0 && v <= 3 {
		out["weirdo_direction"] = transformWeirdoDir(v, rot, mir)
	}
	if v, ok := stateInt(out["direction"]); ok && v >= 0 && v <= 3 {
		if strings.HasSuffix(name, "trapdoor") {
			out["direction"] = transformSideDir(v, rot, mir)
		} else {
			out["direction"] = transformLegacyDir(v, rot, mir)
		}
	}
	if v, ok := stateInt(out["coral_direction"]); ok && v >= 0 && v <= 3 {
		out["coral_direction"] = transformSideDir(v, rot, mir)
	}
	for key, first := range map[string]int32{"vine_direction_bits": 0, "multi_face_direction_bits": 2} {
		if set, ok := stateInt(out[key]); ok {
			turned := set & (1<<first - 1) // up and down stay
			for d := range int32(4) {
				if set&(1<<(first+d)) != 0 {
					turned |= 1 << (first + transformLegacyDir(d, rot, mir))
				}
			}
			out[key] = turned
		}
	}
	if v, ok := stateInt(out["rail_direction"]); ok && v >= 0 && v <= 9 {
		out["rail_direction"] = transformRailDir(v, rot, mir)
	}
	if v, ok := out["lever_direction"].(string); ok {
		out["lever_direction"] = transformLeverDir(v, rot, mir)
	}
	if v, ok := stateInt(out["ground_sign_direction"]); ok {
		out["ground_sign_direction"] = transformSignDir(v, rot, mir)
	}
	if _, ok := out["door_hinge_bit"]; ok && mir != "none" {
		out["door_hinge_bit"] = !stateBool(in, "door_hinge_bit")
	}
	for _, prefix := range []string{"minecraft:connection_", "wall_connection_type_"} {
		for _, dir := range []string{"north", "east", "south", "west"} {
			delete(out, prefix+dir)
		}
		for _, dir := range []string{"north", "east", "south", "west"} {
			if v, ok := in[prefix+dir]; ok {
				out[prefix+transformCardinalName(dir, rot, mir)] = v
			}
		}
	}
	return out
}

func transformVecXZ(dx, dz int32, rot int, mir string) (int32, int32) {
	switch mir {
	case "x":
		dx = -dx
	case "z":
		dz = -dz
	}
	switch rot {
	case 90:
		return -dz, dx
	case 180:
		return -dx, -dz
	case 270:
		return dz, -dx
	default:
		return dx, dz
	}
}

func cardinalVec(dir string) (int32, int32, bool) {
	switch dir {
	case "north":
		return 0, -1, true
	case "south":
		return 0, 1, true
	case "west":
		return -1, 0, true
	case "east":
		return 1, 0, true
	default:
		return 0, 0, false
	}
}

func vecToCardinal(dx, dz int32) string {
	switch {
	case dz < 0:
		return "north"
	case dz > 0:
		return "south"
	case dx < 0:
		return "west"
	default:
		return "east"
	}
}

func transformCardinalName(dir string, rot int, mir string) string {
	dx, dz, ok := cardinalVec(dir)
	if !ok {
		return dir
	}
	tx, tz := transformVecXZ(dx, dz, rot, mir)
	return vecToCardinal(tx, tz)
}

func transformFacingDir(v int32, rot int, mir string) int32 {
	var dx, dz int32
	switch v {
	case 2:
		dz = -1
	case 3:
		dz = 1
	case 4:
		dx = -1
	case 5:
		dx = 1
	default:
		return v
	}
	tx, tz := transformVecXZ(dx, dz, rot, mir)
	switch {
	case tz < 0:
		return 2
	case tz > 0:
		return 3
	case tx < 0:
		return 4
	default:
		return 5
	}
}

func transformWeirdoDir(v int32, rot int, mir string) int32 {
	// 0=east, 1=west, 2=south, 3=north
	var dx, dz int32
	switch v {
	case 0:
		dx = 1
	case 1:
		dx = -1
	case 2:
		dz = 1
	case 3:
		dz = -1
	}
	tx, tz := transformVecXZ(dx, dz, rot, mir)
	switch {
	case tx > 0:
		return 0
	case tx < 0:
		return 1
	case tz > 0:
		return 2
	default:
		return 3
	}
}

// transformSideDir turns the direction of trapdoors and coral wall fans.
func transformSideDir(v int32, rot int, mir string) int32 {
	sides := []string{"west", "east", "north", "south"}
	return int32(slices.Index(sides, transformCardinalName(sides[v], rot, mir)))
}

func transformLegacyDir(v int32, rot int, mir string) int32 {
	// 0=south, 1=west, 2=north, 3=east
	var dx, dz int32
	switch v {
	case 0:
		dz = 1
	case 1:
		dx = -1
	case 2:
		dz = -1
	case 3:
		dx = 1
	}
	tx, tz := transformVecXZ(dx, dz, rot, mir)
	switch {
	case tz > 0:
		return 0
	case tx < 0:
		return 1
	case tz < 0:
		return 2
	default:
		return 3
	}
}

func transformRailDir(v int32, rot int, mir string) int32 {
	switch v {
	case 0, 1:
		if rot == 90 || rot == 270 {
			return 1 - v
		}
		return v
	case 2, 3, 4, 5:
		// ascending: 2=east, 3=west, 4=north, 5=south
		var dx, dz int32
		switch v {
		case 2:
			dx = 1
		case 3:
			dx = -1
		case 4:
			dz = -1
		case 5:
			dz = 1
		}
		tx, tz := transformVecXZ(dx, dz, rot, mir)
		switch {
		case tx > 0:
			return 2
		case tx < 0:
			return 3
		case tz < 0:
			return 4
		default:
			return 5
		}
	case 6, 7, 8, 9:
		// curved corners: 6=SE(+X,+Z), 7=SW(-X,+Z), 8=NW(-X,-Z), 9=NE(+X,-Z)
		var dx, dz int32
		switch v {
		case 6:
			dx, dz = 1, 1
		case 7:
			dx, dz = -1, 1
		case 8:
			dx, dz = -1, -1
		case 9:
			dx, dz = 1, -1
		}
		tx, tz := transformVecXZ(dx, dz, rot, mir)
		switch {
		case tx > 0 && tz > 0:
			return 6
		case tx < 0 && tz > 0:
			return 7
		case tx < 0 && tz < 0:
			return 8
		default:
			return 9
		}
	}
	return v
}

func transformLeverDir(v string, rot int, mir string) string {
	switch v {
	case "down_east_west":
		if rot == 90 || rot == 270 {
			return "down_north_south"
		}
		return v
	case "down_north_south":
		if rot == 90 || rot == 270 {
			return "down_east_west"
		}
		return v
	case "up_east_west":
		if rot == 90 || rot == 270 {
			return "up_north_south"
		}
		return v
	case "up_north_south":
		if rot == 90 || rot == 270 {
			return "up_east_west"
		}
		return v
	default:
		return transformCardinalName(v, rot, mir)
	}
}

func transformSignDir(v int32, rot int, mir string) int32 {
	d := ((v % 16) + 16) % 16
	switch mir {
	case "x":
		d = (16 - d) % 16
	case "z":
		d = (8 - d + 16) % 16
	}
	d = (d + int32(rot/90)*4) % 16
	return d
}

func stateBool(states map[string]any, key string) bool {
	if len(states) == 0 {
		return false
	}
	switch v := states[key].(type) {
	case bool:
		return v
	case uint8:
		return v != 0
	case int8:
		return v != 0
	case int32:
		return v != 0
	case int:
		return v != 0
	default:
		return false
	}
}

func stateString(states map[string]any, key, def string) string {
	if len(states) == 0 {
		return def
	}
	if v, ok := states[key].(string); ok && v != "" {
		return v
	}
	return def
}

func stateInt(v any) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case int16:
		return int32(n), true
	default:
		return 0, false
	}
}
