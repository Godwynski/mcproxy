package mcstructure

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// Reading Java Edition files: Sponge .schem (versions 2 and 3), Litematica .litematic and the
// vanilla .nbt structure format. They all become cells; EncodeCells turns those into a
// .mcstructure. Chest contents, sign text and entities are not read.
//
// Formats: github.com/SpongePowered/Schematic-Specification and
// github.com/sakura-ryoko/litematica (LitematicaSchematic, LitematicaBitArray).

const (
	maxPaletteEntries = 65_536
	maxRegions        = 1024
	maxCoordinate     = 1 << 24
)

var errDamaged = errors.New("the file is damaged or cut short")

var errTooBig = fmt.Errorf("the build is too big (at most %d cells, %d blocks and 512 high)", maxVolume, maxBlocks)

// javaParsers holds the Java file endings Import accepts.
var javaParsers = map[string]func(map[string]any, *javaBuild) error{
	".schem":     readSchem,
	".litematic": readLitematic,
	".nbt":       readVanillaNBT,
}

// javaState is one translated palette entry.
type javaState struct {
	name   string
	states map[string]any
	wet    bool
}

func (s javaState) air() bool { return isAirName(strings.TrimPrefix(s.name, "minecraft:")) }

// javaBuild collects cells and holds the limits.
type javaBuild struct {
	cells  []Cell
	at     map[Pos]int  // only when regions may overlap
	wet    map[int]bool // waterlogged cells
	blocks int
	low    [3]int64
	high   [3]int64
}

func (b *javaBuild) add(x, y, z int64, s javaState) error {
	p := [3]int64{x, y, z}
	for i, v := range p {
		if v < -maxCoordinate || v > maxCoordinate {
			return errTooBig
		}
		if len(b.cells) == 0 || v < b.low[i] {
			b.low[i] = v
		}
		if len(b.cells) == 0 || v > b.high[i] {
			b.high[i] = v
		}
	}
	cell := Cell{Pos: Pos{int32(x), int32(y), int32(z)}, Name: s.name, States: s.states}
	if b.at != nil {
		if i, ok := b.at[cell.Pos]; ok {
			if s.air() {
				return nil // one region's air does not erase another's block
			}
			if !isAirName(strings.TrimPrefix(b.cells[i].Name, "minecraft:")) {
				b.blocks--
				delete(b.wet, i)
			}
			b.cells[i] = cell
			return b.count(i, s)
		}
		b.at[cell.Pos] = len(b.cells)
	}
	if len(b.cells) >= maxVolume {
		return errTooBig
	}
	b.cells = append(b.cells, cell)
	return b.count(len(b.cells)-1, s)
}

func (b *javaBuild) count(cell int, s javaState) error {
	if s.air() {
		return nil
	}
	if s.wet {
		if b.wet == nil {
			b.wet = map[int]bool{}
		}
		b.wet[cell] = true
	}
	if b.blocks++; b.blocks > maxBlocks {
		return errTooBig
	}
	return nil
}

// parseJava reads a Java file of the kind its ending names.
func parseJava(ext string, data []byte) (b *javaBuild, err error) {
	read := javaParsers[ext]
	if read == nil {
		return nil, errors.New("this kind of file is not supported")
	}
	defer func() { // the files are untrusted: a fault in decoding is a bad file, not a crash
		if recover() != nil {
			b, err = nil, errDamaged
		}
	}()
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, gzErr := gzip.NewReader(bytes.NewReader(data))
		if gzErr != nil {
			return nil, errDamaged
		}
		defer gz.Close()
		if data, err = readStructureBytes(gz); err != nil {
			return nil, errors.New("the file is damaged, or far too big once unpacked")
		}
	}
	var doc map[string]any
	d := nbt.NewDecoderWithEncoding(bytes.NewReader(data), nbt.BigEndian)
	d.CompoundListLimits = map[string]int32{"palette": maxPaletteEntries, "BlockStatePalette": maxPaletteEntries,
		"blocks": maxVolume, "entities": maxPaletteEntries, "Entities": maxPaletteEntries,
		"BlockEntities": maxBlocks, "TileEntities": maxBlocks}
	if d.Decode(&doc) != nil {
		return nil, errDamaged
	}
	b = &javaBuild{}
	if err := read(doc, b); err != nil {
		return nil, err
	}
	if b.blocks == 0 {
		return nil, errors.New("the file holds no blocks")
	}
	w, h, l := b.high[0]-b.low[0]+1, b.high[1]-b.low[1]+1, b.high[2]-b.low[2]+1
	if h > 512 || w > maxVolume || l > maxVolume || w*h > maxVolume || w*h*l > maxVolume {
		return nil, errTooBig
	}
	// Waterlogged blocks get water after them; EncodeCells puts it in the second layer.
	for i, c := range b.cells {
		if b.wet[i] {
			b.cells = append(b.cells, Cell{Pos: c.Pos, Name: "minecraft:water", States: map[string]any{"liquid_depth": int32(0)}})
		}
	}
	return b, nil
}

// javaToStructure turns a Java file into the bytes of a .mcstructure file.
func javaToStructure(ext string, data []byte) ([]byte, error) {
	b, err := parseJava(ext, data)
	if err != nil {
		return nil, err
	}
	raw, _, err := EncodeCells(b.cells)
	return raw, err
}

// readSchem reads Sponge versions 2 (fields at the root) and 3 (under "Schematic", with "Blocks").
func readSchem(doc map[string]any, b *javaBuild) error {
	if inner, ok := doc["Schematic"].(map[string]any); ok {
		doc = inner
	}
	version, _ := nbtInt(doc["Version"])
	blocks, dataKey := doc, "BlockData"
	switch version {
	case 2:
	case 3:
		blocks, _ = doc["Blocks"].(map[string]any)
		dataKey = "Data"
	default:
		return fmt.Errorf("only .schem versions 2 and 3 can be read, this one is version %d", version)
	}
	var size [3]int64
	for i, key := range []string{"Width", "Height", "Length"} {
		v, ok := nbtInt(doc[key])
		size[i] = int64(uint16(v))
		if !ok || size[i] == 0 {
			return errDamaged
		}
	}
	volume, err := javaVolume(size)
	if err != nil {
		return err
	}
	names, _ := blocks["Palette"].(map[string]any)
	if len(names) == 0 || len(names) > maxPaletteEntries {
		return errDamaged
	}
	palette := make(map[uint64]javaState, len(names))
	for key, value := range names {
		index, ok := nbtInt(value)
		if !ok || index < 0 {
			return errDamaged
		}
		palette[uint64(index)] = parseStateString(key)
	}
	data := arraySlice[byte](blocks[dataKey], maxDecompressedSize)
	for i := range volume {
		index, n := binary.Uvarint(data) // Sponge's varints are the same as Go's unsigned ones
		s, ok := palette[index]
		if n <= 0 || !ok {
			return errDamaged
		}
		data = data[n:]
		if err := b.add(i%size[0], i/(size[0]*size[2]), i/size[0]%size[2], s); err != nil {
			return err
		}
	}
	if len(data) != 0 {
		return errDamaged
	}
	return nil
}

// parseStateString reads "minecraft:oak_stairs[facing=east,half=top]".
func parseStateString(key string) javaState {
	name, rest, _ := strings.Cut(key, "[")
	props := map[string]string{}
	for _, pair := range strings.Split(strings.TrimSuffix(rest, "]"), ",") {
		if k, v, ok := strings.Cut(pair, "="); ok {
			props[k] = v
		}
	}
	return newJavaState(name, props)
}

func newJavaState(name string, props map[string]string) javaState {
	n, s, wet := javaBlock(name, props)
	return javaState{n, s, wet}
}

// readPalette reads a list of {Name, Properties}, as litematic and vanilla structures use.
func readPalette(value any) ([]javaState, error) {
	entries := nbtList(value)
	if len(entries) == 0 || len(entries) > maxPaletteEntries {
		return nil, errDamaged
	}
	palette := make([]javaState, len(entries))
	for i, raw := range entries {
		entry, _ := raw.(map[string]any)
		name, _ := entry["Name"].(string)
		if name == "" || len(name) > 256 {
			return nil, errDamaged
		}
		props := map[string]string{}
		tags, _ := entry["Properties"].(map[string]any)
		for k, v := range tags {
			switch v := v.(type) {
			case string:
				props[k] = v
			case int32:
				props[k] = strconv.Itoa(int(v))
			}
		}
		palette[i] = newJavaState(name, props)
	}
	return palette, nil
}

func readLitematic(doc map[string]any, b *javaBuild) error {
	regions, _ := doc["Regions"].(map[string]any)
	if len(regions) == 0 || len(regions) > maxRegions {
		return errDamaged
	}
	if len(regions) > 1 {
		b.at = map[Pos]int{}
	}
	names := make([]string, 0, len(regions))
	for name := range regions {
		names = append(names, name)
	}
	slices.Sort(names)
	var total int64
	for _, name := range names {
		region, _ := regions[name].(map[string]any)
		position, size, ok := [3]int64{}, [3]int64{}, true
		for key, into := range map[string]*[3]int64{"Position": &position, "Size": &size} {
			tag, _ := region[key].(map[string]any)
			for i, axis := range []string{"x", "y", "z"} {
				v, found := nbtInt(tag[axis])
				into[i], ok = v, ok && found
			}
		}
		if !ok {
			return errDamaged
		}
		// A negative size runs backwards from the position; blocks are stored from the low corner.
		for i := range size {
			if size[i] < 0 {
				position[i] += size[i] + 1
				size[i] = -size[i]
			}
		}
		volume, err := javaVolume(size)
		if err != nil {
			return err
		}
		if total += volume; total > maxVolume {
			return errTooBig
		}
		palette, err := readPalette(region["BlockStatePalette"])
		if err != nil {
			return err
		}
		width := int64(max(2, bits.Len(uint(len(palette)-1))))
		need := int((volume*width + 63) / 64)
		longs := arraySlice[int64](region["BlockStates"], need+1)
		if len(longs) < need {
			return errDamaged
		}
		for i := range volume {
			bit := i * width
			at, off := bit/64, bit%64
			v := uint64(longs[at]) >> off
			if off+width > 64 { // entries run over from one long into the next
				v |= uint64(longs[at+1]) << (64 - off)
			}
			v &= 1<<width - 1
			if v >= uint64(len(palette)) {
				return errDamaged
			}
			err := b.add(position[0]+i%size[0], position[1]+i/(size[0]*size[2]), position[2]+i/size[0]%size[2], palette[v])
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// readVanillaNBT reads what a Java structure block saves. Cells it does not list are left alone.
func readVanillaNBT(doc map[string]any, b *javaBuild) error {
	list := doc["palette"]
	if list == nil { // shipwrecks and the like carry several looks; take the first
		if all := nbtList(doc["palettes"]); len(all) > 0 {
			list = all[0]
		}
	}
	palette, err := readPalette(list)
	if err != nil {
		return err
	}
	blocks := nbtList(doc["blocks"])
	if len(blocks) == 0 {
		return errDamaged
	}
	seen := make(map[Pos]bool, min(len(blocks), maxBlocks))
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		pos := nbtList(block["pos"])
		index, ok := nbtInt(block["state"])
		if len(pos) != 3 || !ok || index < 0 || index >= int64(len(palette)) {
			return errDamaged
		}
		var p [3]int64
		for i := range p {
			if p[i], ok = nbtInt(pos[i]); !ok || p[i] < -maxCoordinate || p[i] > maxCoordinate {
				return errDamaged
			}
		}
		if at := (Pos{int32(p[0]), int32(p[1]), int32(p[2])}); seen[at] {
			return errDamaged
		} else {
			seen[at] = true
		}
		s := palette[index]
		if s.name == "minecraft:structure_void" {
			continue
		}
		if err := b.add(p[0], p[1], p[2], s); err != nil {
			return err
		}
	}
	return nil
}

func javaVolume(size [3]int64) (int64, error) {
	volume := int64(1)
	for _, v := range size {
		if v <= 0 {
			return 0, errDamaged
		}
		if v > maxVolume || volume*v > maxVolume {
			return 0, errTooBig
		}
		volume *= v
	}
	return volume, nil
}

func nbtInt(v any) (int64, bool) {
	switch n := v.(type) {
	case uint8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

// nbtList returns the elements of a TAG_List, or of an int array.
func nbtList(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	v := reflect.ValueOf(value)
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		return nil
	}
	out := make([]any, v.Len())
	for i := range out {
		out[i] = v.Index(i).Interface()
	}
	return out
}
