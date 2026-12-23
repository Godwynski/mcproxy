package xray

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const maxDecodedSubChunks = 512

var airBlockID = Hash("minecraft:air", nil)

func blockStorageIndex(x, y, z int32) int {
	return int((x&15)<<8 | (z&15)<<4 | (y & 15))
}

// Instrument hold time only during a benchmark, after acquisition and before release.
type cacheMutex struct {
	sync.Mutex
	clock    func() time.Duration
	acquired time.Duration
	maxHold  time.Duration
}

func (m *cacheMutex) Lock() {
	m.Mutex.Lock()
	if m.clock != nil {
		m.acquired = m.clock()
	}
}

func (m *cacheMutex) Unlock() {
	if m.clock != nil {
		m.maxHold = max(m.maxHold, m.clock()-m.acquired)
	}
	m.Mutex.Unlock()
}

type decodedSubChunk struct {
	key  SubChunkKey
	base *[4096]uint32
	ids  *[4096]uint32
	wet  [4096]bool // cells with a water source in the second block layer
}

// SubChunkIDs returns an immutable snapshot of layer-0 network runtime IDs
// indexed by (localX<<8)|(localZ<<4)|localY. Callers may retain it but must not
// modify it. False means no complete sub-chunk is available, so individual
// edits may still be available through BlockAt.
func (c *ChunkCache) SubChunkIDs(dim, sx, sy, sz int32) (*[4096]uint32, bool) {
	key := SubChunkKey{Dimension: dim, X: sx, Y: sy, Z: sz}
	for {
		c.mu.Lock()
		if elem := c.decoded[key]; elem != nil {
			c.decodedOrder.MoveToFront(elem)
			ids := c.snapshotIDsLocked(elem.Value.(*decodedSubChunk))
			c.mu.Unlock()
			return ids, ids != nil
		}
		if done := c.decoding[key]; done != nil {
			c.mu.Unlock()
			<-done
			continue
		}
		src, ok := c.decodedSourceLocked(key)
		if !ok {
			c.mu.Unlock()
			return nil, false
		}
		done := make(chan struct{})
		c.decoding[key] = done
		c.mu.Unlock()

		// Raw bytes were copied on insertion. They stay valid after a
		// replacement, but only the current source may populate the LRU.
		entry := &decodedSubChunk{key: key}
		entry.base = src.decode(sy, &entry.wet)
		c.mu.Lock()
		if c.decoding[key] != done {
			c.mu.Unlock()
			close(done)
			continue
		}
		delete(c.decoding, key)
		if len(c.decoded) == maxDecodedSubChunks {
			evicted := c.decodedOrder.Remove(c.decodedOrder.Back()).(*decodedSubChunk)
			delete(c.decoded, evicted.key)
		}
		c.decoded[key] = c.decodedOrder.PushFront(entry)
		ids := c.snapshotIDsLocked(entry)
		c.mu.Unlock()
		close(done)
		return ids, ids != nil
	}
}

func (c *ChunkCache) snapshotIDsLocked(entry *decodedSubChunk) *[4096]uint32 {
	if entry.ids == nil && entry.base != nil {
		entry.ids = entry.base
		if edits := c.edits[entry.key]; len(edits) > 0 {
			snapshot := *entry.base
			for p, id := range edits {
				snapshot[blockStorageIndex(p.X, p.Y, p.Z)] = id
			}
			entry.ids = &snapshot
		}
	}
	return entry.ids
}

func (c *ChunkCache) invalidateDecodedLocked(key SubChunkKey) {
	if elem := c.decoded[key]; elem != nil {
		c.decodedOrder.Remove(elem)
		delete(c.decoded, key)
	}
	delete(c.decoding, key)
}

func (c *ChunkCache) invalidateDecodedColumnLocked(key ChunkKey) {
	match := func(sub SubChunkKey) bool {
		return sub.Dimension == key.Dimension && sub.X == key.X && sub.Z == key.Z
	}
	for sub := range c.decoded {
		if match(sub) {
			c.invalidateDecodedLocked(sub)
		}
	}
	for sub := range c.decoding {
		if match(sub) {
			delete(c.decoding, sub)
		}
	}
}

type subChunkSource struct {
	raw            []byte
	baseY, count   int32
	exactY, allAir bool
}

func (c *ChunkCache) decodedSourceLocked(key SubChunkKey) (subChunkSource, bool) {
	if elem := c.subEntries[key]; elem != nil {
		raw, ok := elem.Value.(*subChunkCacheEntry).entry.RawPayload.Value()
		return subChunkSource{raw: raw, baseY: key.Y, count: 1, exactY: true}, ok
	}
	if status, ok := c.subStatus[key]; ok {
		return subChunkSource{allAir: true}, status.Result == protocol.SubChunkResultSuccessAllAir
	}
	if elem := c.entries[ChunkKey{Dimension: key.Dimension, X: key.X, Z: key.Z}]; elem != nil {
		entry := elem.Value.(*cacheEntry)
		if declaredAirAbove(entry, key.Dimension, key.Y) {
			return subChunkSource{allAir: true}, true
		}
		pk := entry.pk
		baseY := int32(0)
		if key.Dimension == packet.DimensionOverworld {
			baseY = -4
		}
		if count := int32(pk.SubChunkCount); !pk.CacheEnabled && count > 0 && !entry.shadowed(key.Y) {
			return subChunkSource{raw: pk.RawPayload, baseY: baseY, count: count}, true
		}
	}
	return subChunkSource{}, false
}

// decode returns the first block layer of the sub-chunk and marks in wet where the second holds a water source.
func (src subChunkSource) decode(targetY int32, wet *[4096]bool) *[4096]uint32 {
	if src.allAir {
		ids := new([4096]uint32)
		for i := range ids {
			ids[i] = airBlockID
		}
		return ids
	}
	r := bytes.NewBuffer(src.raw)
	for i := int32(0); i < src.count; i++ {
		y, layers, err := ReadSubChunkHeader(r, src.baseY+i)
		if err != nil {
			return nil
		}
		var ids *[4096]uint32
		if src.exactY || y == targetY {
			ids = new([4096]uint32)
		}
		if layers == 0 && ids != nil {
			for i := range ids {
				ids[i] = airBlockID
			}
		}
		for layer := byte(0); layer < layers; layer++ {
			var dest *[4096]uint32
			switch {
			case layer == 0:
				dest = ids
			case layer == 1 && ids != nil:
				dest = new([4096]uint32)
			}
			if !decodeStorageIDs(r, dest) {
				return nil
			}
			if layer == 1 && ids != nil {
				source := map[uint32]bool{}
				for i, id := range dest {
					is, seen := source[id]
					if !seen {
						is = isWaterSource(id)
						source[id] = is
					}
					wet[i] = is
				}
			}
		}
		if ids != nil {
			return ids
		}
	}
	return nil
}

func decodeStorageIDs(r *bytes.Buffer, ids *[4096]uint32) bool {
	bits, perWord, n, raw, err := ReadStoragePrefix(r)
	if err != nil {
		return false
	}
	var palette [4096]uint32
	for i := range n {
		var id int32
		if protocol.Varint32(r, &id) != nil {
			return false
		}
		palette[i] = uint32(id)
	}
	if ids == nil {
		return true
	}
	if bits == 0 {
		for i := range ids {
			ids[i] = palette[0]
		}
		return true
	}
	mask := uint32(1<<bits - 1)
	for start, off := 0, 0; start < len(ids); start, off = start+perWord, off+4 {
		word := binary.LittleEndian.Uint32(raw[off : off+4])
		for index := start; index < min(start+perWord, len(ids)); index++ {
			lookup := word & mask
			if int32(lookup) >= n {
				return false
			}
			ids[index] = palette[lookup]
			word >>= bits
		}
	}
	return true
}

// ReadSubChunkHeader consumes a v1/v8/v9 sub-chunk header from r and returns its Y index (v9
// carries one; otherwise fallbackY) and its layer count. Every sub-chunk decoder uses this.
func ReadSubChunkHeader(r *bytes.Buffer, fallbackY int32) (int32, byte, error) {
	ver, err := r.ReadByte()
	if err != nil {
		return fallbackY, 0, err
	}
	layers, subY := byte(1), fallbackY
	switch ver {
	case 1:
	case 8:
		if layers, err = r.ReadByte(); err != nil {
			return subY, 0, fmt.Errorf("truncated header")
		}
	case 9:
		hdr := r.Next(2)
		if len(hdr) != 2 {
			return subY, 0, fmt.Errorf("truncated header")
		}
		layers, subY = hdr[0], int32(int8(hdr[1]))
	default:
		return subY, 0, fmt.Errorf("unknown version %d", ver)
	}
	return subY, layers, nil // zero layers: an empty (all-air) sub-chunk
}

// ReadStoragePrefix consumes the header, packed block-index words, and palette length of one
// network-paletted Bedrock 16x16x16 sub-chunk storage layer from r.
func ReadStoragePrefix(r *bytes.Buffer) (bits, perWord int, n int32, data []byte, err error) {
	head, err := r.ReadByte()
	if err != nil {
		return 0, 0, 0, nil, err
	}
	if head&1 == 0 {
		return 0, 0, 0, nil, fmt.Errorf("palette is NBT, not network IDs")
	}
	bits = int(head >> 1)
	words := 0
	switch bits {
	case 0:
	case 1, 2, 3, 4, 5, 6, 8, 16:
		perWord = 32 / bits
		words = (4096 + perWord - 1) / perWord
	default:
		return 0, 0, 0, nil, fmt.Errorf("invalid bits per block %d", bits)
	}
	data = r.Next(words * 4)
	if len(data) != words*4 {
		return 0, 0, 0, nil, fmt.Errorf("truncated block data")
	}
	n = 1
	if bits != 0 {
		if err := protocol.Varint32(r, &n); err != nil {
			return 0, 0, 0, nil, fmt.Errorf("palette size: %w", err)
		}
		if n <= 0 || n > 4096 {
			return 0, 0, 0, nil, fmt.Errorf("invalid palette size %d", n)
		}
	}
	return bits, perWord, n, data, nil
}
