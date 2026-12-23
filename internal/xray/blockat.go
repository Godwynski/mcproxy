package xray

import (
	"bytes"
	"container/list"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// BlockAt returns the real (unfiltered) layer-0 block runtime ID at x, y, z in the current
// dimension, from block updates and cached chunk data. ok is false when it is not cached.
func (c *ChunkCache) BlockAt(x, y, z int32) (uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blockAtLocked(x, y, z)
}

func (c *ChunkCache) blockAtLocked(x, y, z int32) (uint32, bool) {
	dim := c.curDim
	sk := SubChunkKey{Dimension: dim, X: x >> 4, Y: y >> 4, Z: z >> 4}
	if id, ok := c.edits[sk][BlockCoord{X: x, Y: y, Z: z}]; ok {
		return id, true
	}
	idx := blockStorageIndex(x, y, z)
	if elem, ok := c.decoded[sk]; ok {
		c.decodedOrder.MoveToFront(elem)
		dec := elem.Value.(*decodedSubChunk)
		if dec.ids != nil {
			return dec.ids[idx], true
		}
		if dec.base != nil {
			return dec.base[idx], true
		}
	}
	if elem, ok := c.subEntries[sk]; ok {
		raw, ok := elem.Value.(*subChunkCacheEntry).entry.RawPayload.Value()
		if !ok {
			return 0, false
		}
		_, id, err := readSubChunkBlock(bytes.NewBuffer(raw), sk.Y, idx)
		return id, err == nil
	}
	if status, ok := c.subStatus[sk]; ok {
		if status.Result == protocol.SubChunkResultSuccessAllAir {
			return airBlockID, true
		}
		return 0, false
	}
	elem, ok := c.entries[ChunkKey{Dimension: dim, X: x >> 4, Z: z >> 4}]
	if !ok {
		return 0, false
	}
	entry := elem.Value.(*cacheEntry)
	pk := entry.pk
	if pk == nil || pk.CacheEnabled || entry.shadowed(sk.Y) {
		return 0, false
	}
	lo, hi := subChunkRange(dim)
	if pk.SubChunkCount == 0 {
		if sk.Y >= lo && sk.Y < hi {
			if limit, requestMode := pk.SubChunkLimit.Value(); requestMode && limit >= 0 && sk.Y >= lo+limit {
				return airBlockID, true
			}
		}
		return 0, false
	}
	highest := lo - 1
	r := bytes.NewBuffer(pk.RawPayload)
	for i := int32(0); i < int32(pk.SubChunkCount); i++ {
		subY, id, err := readSubChunkBlock(r, lo+i, idx)
		if err != nil {
			return 0, false
		}
		if subY == sk.Y {
			return id, true
		}
		highest = max(highest, subY)
	}
	if sk.Y >= lo && sk.Y < hi && sk.Y > highest {
		return airBlockID, true
	}
	return 0, false
}

// subChunkRange returns the lowest and one-past-highest sub-chunk Y index of dim.
func subChunkRange(dim int32) (lo, hi int32) {
	switch dim {
	case packet.DimensionOverworld:
		return -4, 20 // y -64..319
	case packet.DimensionNether:
		return 0, 8 // y 0..127
	default:
		return 0, 16 // the End: y 0..255
	}
}

// declaredAirAbove reports whether sub-chunk subY of a cached column is air because the
// server sent nothing that high. Bedrock leaves out the empty sub-chunks above the highest
// non-empty one, both in an inline column and in request mode (the column's SubChunkLimit),
// so a build in open sky would otherwise read as "not loaded" forever.
func declaredAirAbove(entry *cacheEntry, dim, subY int32) bool {
	pk := entry.pk
	if pk == nil || pk.CacheEnabled || entry.shadowed(subY) {
		return false
	}
	lo, hi := subChunkRange(dim)
	if subY < lo || subY >= hi {
		return false
	}
	if pk.SubChunkCount == 0 {
		limit, requestMode := pk.SubChunkLimit.Value()
		return requestMode && limit >= 0 && subY >= lo+limit
	}
	highest := lo - 1
	r := bytes.NewBuffer(pk.RawPayload)
	for i := int32(0); i < int32(pk.SubChunkCount); i++ {
		y, _, err := readSubChunkBlock(r, lo+i, 0)
		if err != nil {
			return false
		}
		highest = max(highest, y)
	}
	return subY > highest
}

// readSubChunkBlock consumes one serialised sub-chunk from r and returns its Y index and the
// layer-0 block at storage index idx ((x<<8)|(z<<4)|y).
func readSubChunkBlock(r *bytes.Buffer, fallbackY int32, idx int) (int32, uint32, error) {
	subY, layers, err := ReadSubChunkHeader(r, fallbackY)
	if err != nil {
		return subY, 0, err
	}
	id := uint32(airBlockID) // a sub-chunk with no layers is all air
	for l := byte(0); l < layers; l++ {
		got, err := readStorageBlock(r, idx)
		if err != nil {
			return subY, 0, fmt.Errorf("layer %d: %w", l, err)
		}
		if l == 0 {
			id = got
		}
	}
	return subY, id, nil
}

// readStorageBlock consumes one block storage from r and returns the palette entry at idx.
func readStorageBlock(r *bytes.Buffer, idx int) (uint32, error) {
	bits, perWord, n, data, err := ReadStoragePrefix(r)
	if err != nil {
		return 0, err
	}
	want := 0
	if bits != 0 {
		word := binary.LittleEndian.Uint32(data[(idx/perWord)*4:])
		want = int(word >> uint((idx%perWord)*bits) & (1<<bits - 1))
	}
	var out uint32
	found := false
	for i := int32(0); i < n; i++ {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			return 0, fmt.Errorf("palette entry: %w", err)
		}
		if int(i) == want {
			out, found = uint32(id), true
		}
	}
	if !found {
		return 0, fmt.Errorf("palette index %d out of range", want)
	}
	return out, nil
}

// BlockMatch is one matched block coordinate and its layer-0 block runtime ID hash.
type BlockMatch struct {
	X, Y, Z int32
	ID      uint32
}

// BlocksMatchingNear scans cached sub-chunks, inline columns, and live edits in dim within
// radius blocks of (px, py, pz) and returns layer-0 coordinates whose block ID satisfies match.
func (c *ChunkCache) BlocksMatchingNear(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockCoord {
	hits := c.BlocksMatchingWithIDNear(dim, px, py, pz, radius, match)
	out := make([]BlockCoord, len(hits))
	for i, h := range hits {
		out[i] = BlockCoord{X: h.X, Y: h.Y, Z: h.Z}
	}
	return out
}

// subChunkWithinSphere reports whether the 16x16x16 sub-chunk at (sx, sy, sz) intersects
// the sphere centered at (px, py, pz) with squared radius r2.
func subChunkWithinSphere(sx, sy, sz int32, px, py, pz, r2 float32) bool {
	minX, minY, minZ := float32(sx<<4), float32(sy<<4), float32(sz<<4)
	maxX, maxY, maxZ := minX+16, minY+16, minZ+16
	cx := px
	if cx < minX {
		cx = minX
	} else if cx > maxX {
		cx = maxX
	}
	cy := py
	if cy < minY {
		cy = minY
	} else if cy > maxY {
		cy = maxY
	}
	cz := pz
	if cz < minZ {
		cz = minZ
	} else if cz > maxZ {
		cz = maxZ
	}
	dx, dy, dz := px-cx, py-cy, pz-cz
	return dx*dx+dy*dy+dz*dz <= r2
}

// BlocksMatchingWithIDNear scans cached sub-chunks, inline columns, and live edits in dim within
// radius blocks of (px, py, pz) and returns layer-0 coordinates and runtime ID hashes matching match.
func (c *ChunkCache) BlocksMatchingWithIDNear(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockMatch {
	if match == nil {
		return nil
	}
	chunk := func(v float32) int32 { return int32(math.Floor(float64(v))) >> 4 }
	minCX, maxCX := chunk(px-radius), chunk(px+radius)
	minCY, maxCY := chunk(py-radius), chunk(py+radius)
	minCZ, maxCZ := chunk(pz-radius), chunk(pz+radius)
	r2 := radius * radius

	c.mu.Lock()
	defer c.mu.Unlock()

	found := make(map[BlockCoord]uint32)
	seenSub := make(map[SubChunkKey]bool)

	base := int32(0)
	if dim == packet.DimensionOverworld {
		base = -4
	}

	dx := int64(maxCX) - int64(minCX) + 1
	dy := int64(maxCY) - int64(minCY) + 1
	dz := int64(maxCZ) - int64(minCZ) + 1
	useBounds := dx > 0 && dy > 0 && dz > 0 && dx <= 256 && dy <= 256 && dz <= 256

	scanSub := func(sk SubChunkKey, elem *list.Element) {
		if !subChunkWithinSphere(sk.X, sk.Y, sk.Z, px, py, pz, r2) {
			return
		}
		seenSub[sk] = true
		raw, ok := elem.Value.(*subChunkCacheEntry).entry.RawPayload.Value()
		if !ok || len(raw) == 0 {
			return
		}
		_, hits, err := scanOneSubChunkMatching(bytes.NewBuffer(raw), sk.X, sk.Y, sk.Z, true, match)
		if err != nil {
			return
		}
		for _, h := range hits {
			found[BlockCoord{X: h.X, Y: h.Y, Z: h.Z}] = h.ID
		}
	}
	scanCol := func(ck ChunkKey, elem *list.Element) {
		entry := elem.Value.(*cacheEntry)
		pk := entry.pk
		if pk == nil || pk.CacheEnabled || pk.SubChunkCount == 0 || len(pk.RawPayload) == 0 {
			return
		}
		r := bytes.NewBuffer(pk.RawPayload)
		for i := int32(0); i < int32(pk.SubChunkCount); i++ {
			subY, hits, err := scanOneSubChunkMatching(r, ck.X, base+i, ck.Z, false, match)
			if err != nil {
				break
			}
			sk := SubChunkKey{Dimension: dim, X: ck.X, Y: subY, Z: ck.Z}
			if seenSub[sk] || entry.shadowed(subY) || subY < minCY || subY > maxCY {
				continue
			}
			if !subChunkWithinSphere(ck.X, subY, ck.Z, px, py, pz, r2) {
				continue
			}
			for _, h := range hits {
				found[BlockCoord{X: h.X, Y: h.Y, Z: h.Z}] = h.ID
			}
		}
	}
	scanEdits := func(sk SubChunkKey, blocks map[BlockCoord]uint32) {
		if !subChunkWithinSphere(sk.X, sk.Y, sk.Z, px, py, pz, r2) {
			return
		}
		for coord, id := range blocks {
			if match(id) {
				found[coord] = id
			} else {
				delete(found, coord)
			}
		}
	}

	if useBounds && dx*dy*dz <= int64(len(c.subEntries)+len(c.entries)+len(c.edits))+4096 {
		for cx := minCX; cx <= maxCX; cx++ {
			for cz := minCZ; cz <= maxCZ; cz++ {
				for cy := minCY; cy <= maxCY; cy++ {
					sk := SubChunkKey{Dimension: dim, X: cx, Y: cy, Z: cz}
					if elem, ok := c.subEntries[sk]; ok {
						scanSub(sk, elem)
					}
				}
				ck := ChunkKey{Dimension: dim, X: cx, Z: cz}
				if elem, ok := c.entries[ck]; ok {
					scanCol(ck, elem)
				}
				for cy := minCY; cy <= maxCY; cy++ {
					sk := SubChunkKey{Dimension: dim, X: cx, Y: cy, Z: cz}
					if blocks, ok := c.edits[sk]; ok {
						scanEdits(sk, blocks)
					}
				}
			}
		}
	} else {
		for sk, elem := range c.subEntries {
			if sk.Dimension != dim || sk.X < minCX || sk.X > maxCX || sk.Y < minCY || sk.Y > maxCY || sk.Z < minCZ || sk.Z > maxCZ {
				continue
			}
			scanSub(sk, elem)
		}
		for ck, elem := range c.entries {
			if ck.Dimension != dim || ck.X < minCX || ck.X > maxCX || ck.Z < minCZ || ck.Z > maxCZ {
				continue
			}
			scanCol(ck, elem)
		}
		for sk, blocks := range c.edits {
			if sk.Dimension != dim || sk.X < minCX || sk.X > maxCX || sk.Y < minCY || sk.Y > maxCY || sk.Z < minCZ || sk.Z > maxCZ {
				continue
			}
			scanEdits(sk, blocks)
		}
	}

	out := make([]BlockMatch, 0, len(found))
	for pos, id := range found {
		dx := float32(pos.X) + 0.5 - px
		dy := float32(pos.Y) + 0.5 - py
		dz := float32(pos.Z) + 0.5 - pz
		if dx*dx+dy*dy+dz*dz > r2 {
			continue
		}
		out = append(out, BlockMatch{X: pos.X, Y: pos.Y, Z: pos.Z, ID: id})
	}
	return out
}

func scanOneSubChunkMatching(r *bytes.Buffer, chunkX, fallbackSubY, chunkZ int32, forceSubY bool, match func(uint32) bool) (int32, []BlockMatch, error) {
	subY, layers, err := ReadSubChunkHeader(r, fallbackSubY)
	if err != nil {
		return fallbackSubY, nil, err
	}
	if forceSubY {
		subY = fallbackSubY
	}
	var out []BlockMatch
	for l := byte(0); l < layers; l++ {
		hits, err := scanStorageMatching(r, chunkX, subY, chunkZ, l == 0, match)
		if err != nil {
			return subY, nil, fmt.Errorf("layer %d: %w", l, err)
		}
		if l == 0 {
			out = hits
		}
	}
	return subY, out, nil
}

func scanStorageMatching(r *bytes.Buffer, chunkX, subY, chunkZ int32, collect bool, match func(uint32) bool) ([]BlockMatch, error) {
	bits, perWord, n, rawWords, err := ReadStoragePrefix(r)
	if err != nil {
		return nil, err
	}
	matched := make([]bool, n)
	paletteIDs := make([]uint32, n)
	hasAny := false
	for i := int32(0); i < n; i++ {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			return nil, fmt.Errorf("palette entry: %w", err)
		}
		paletteIDs[i] = uint32(id)
		if collect && match(uint32(id)) {
			matched[i] = true
			hasAny = true
		}
	}
	if !collect || !hasAny {
		return nil, nil
	}
	baseX, baseY, baseZ := chunkX<<4, subY<<4, chunkZ<<4
	if bits == 0 {
		return []BlockMatch{{X: baseX + 8, Y: baseY + 8, Z: baseZ + 8, ID: paletteIDs[0]}}, nil
	}
	mask := uint32((1 << bits) - 1)
	var out []BlockMatch
	for idx := 0; idx < 4096; idx++ {
		wIdx := idx / perWord
		shift := uint((idx % perWord) * bits)
		word := binary.LittleEndian.Uint32(rawWords[wIdx*4 : wIdx*4+4])
		pIdx := int((word >> shift) & mask)
		if pIdx < len(matched) && matched[pIdx] {
			out = append(out, BlockMatch{
				X:  baseX + int32((idx>>8)&0xF),
				Y:  baseY + int32(idx&0xF),
				Z:  baseZ + int32((idx>>4)&0xF),
				ID: paletteIDs[pIdx],
			})
		}
	}
	return out, nil
}
