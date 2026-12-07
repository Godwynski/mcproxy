package xray

import (
	"bytes"
	"container/list"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// DefaultMaxColumns is the default upper bound on cached LevelChunk columns.
const DefaultMaxColumns = 512

const subChunksPerColumnBudget = 24

// maxPublisherColumns caps how far PrunePublisher may grow the cache (a 31-chunk view radius).
const maxPublisherColumns = 64 * 64
const maxRedrawEntriesPerSubChunkPacket = 64
const maxBlockEdits = 50000

// ChunkKey uniquely identifies a cached chunk column within a dimension.
type ChunkKey struct {
	Dimension int32
	X         int32
	Z         int32
}

// SubChunkKey uniquely identifies one cached 16x16x16 sub-chunk within a dimension.
type SubChunkKey struct {
	Dimension int32
	X         int32
	Y         int32
	Z         int32
}

// CacheStats reports operational counters for a ChunkCache.
type CacheStats struct {
	Current         int
	Peak            int
	MaxColumns      int
	SubChunks       int
	PeakSubChunks   int
	Evictions       uint64
	DimensionClears uint64
	ParseFailures   uint64
	Redraws         uint64
}

type cacheEntry struct {
	key        ChunkKey
	pk         *packet.LevelChunk
	shadowedYs [4]uint64 // newer request responses supersede the older inline terrain
}

func (e *cacheEntry) shadow(y int32) {
	i := uint8(y)
	e.shadowedYs[i/64] |= uint64(1) << (i % 64)
}

func (e *cacheEntry) shadowed(y int32) bool {
	i := uint8(y)
	return e.shadowedYs[i/64]&(uint64(1)<<(i%64)) != 0
}

type subChunkCacheEntry struct {
	key   SubChunkKey
	entry protocol.SubChunkEntry // Offset zeroed; absolute coords live in key
}

// ChunkCache stores bounded raw LevelChunk and SubChunk payloads plus an indexed ore/container
// map for instant X-ray toggling, local SubChunkRequest replay, and 3D wireframe outlines.
// Safe for concurrent use.
type ChunkCache struct {
	mu              cacheMutex
	maxColumns      int
	maxSubChunks    int
	entries         map[ChunkKey]*list.Element
	order           *list.List // front = most recently used, back = least recently used
	subEntries      map[SubChunkKey]*list.Element
	subOrder        *list.List
	subStatus       map[SubChunkKey]protocol.SubChunkEntry // non-payload results (AllAir, OutOfBounds)
	targets         map[SubChunkKey]map[BlockCoord]TargetKind
	edits           map[SubChunkKey]map[BlockCoord]uint32
	editCount       int
	decoded         map[SubChunkKey]*list.Element
	decodedOrder    *list.List
	decoding        map[SubChunkKey]chan struct{}
	curDim          int32
	revision        uint64
	peak            int
	peakSubChunks   int
	evictions       uint64
	dimensionClears uint64
	parseFailures   uint64
	redraws         uint64
}

// NewChunkCache creates a ChunkCache bounded to maxColumns (defaults to DefaultMaxColumns if <= 0).
func NewChunkCache(maxColumns int) *ChunkCache {
	if maxColumns <= 0 {
		maxColumns = DefaultMaxColumns
	}
	return &ChunkCache{
		maxColumns:   maxColumns,
		maxSubChunks: maxColumns * subChunksPerColumnBudget,
		entries:      make(map[ChunkKey]*list.Element, min(maxColumns, 64)),
		order:        list.New(),
		subEntries:   make(map[SubChunkKey]*list.Element, min(maxColumns*4, 256)),
		subOrder:     list.New(),
		subStatus:    make(map[SubChunkKey]protocol.SubChunkEntry, 256),
		targets:      make(map[SubChunkKey]map[BlockCoord]TargetKind, 256),
		edits:        make(map[SubChunkKey]map[BlockCoord]uint32, 64),
		decoded:      make(map[SubChunkKey]*list.Element),
		decodedOrder: list.New(),
		decoding:     make(map[SubChunkKey]chan struct{}),
	}
}

// Observe inspects a server-to-client packet and updates chunk caches and ore/container indices:
//   - *packet.StartGame: records initial dimension for UpdateBlock indexing.
//   - *packet.LevelChunk: stores defensive raw copy and indexes inline sub-chunks.
//   - *packet.SubChunk: stores defensive raw copies, all-air statuses, and indexes ores/containers.
//   - *packet.UpdateBlock / *packet.UpdateSubChunkBlocks: updates indexed ores/containers live.
//   - *packet.NetworkChunkPublisherUpdate: prunes columns, sub-chunks, and targets outside radius.
//   - *packet.ChangeDimension: clears all cached data and updates current dimension.
func (c *ChunkCache) Observe(pk packet.Packet) {
	switch p := pk.(type) {
	case *packet.StartGame:
		c.mu.Lock()
		c.curDim = p.Dimension
		c.mu.Unlock()
	case *packet.LevelChunk:
		c.Put(p)
	case *packet.SubChunk:
		c.PutSubChunk(p)
	case *packet.UpdateBlock:
		c.ObserveUpdateBlock(p)
	case *packet.UpdateSubChunkBlocks:
		c.ObserveUpdateSubChunkBlocks(p)
	case *packet.NetworkChunkPublisherUpdate:
		c.PrunePublisher(p)
	case *packet.ChangeDimension:
		c.Clear()
		c.mu.Lock()
		c.curDim = p.Dimension
		c.mu.Unlock()
	}
}

// Put stores or updates a defensive raw copy of pk, evicting the least-recently-used column if full.
func (c *ChunkCache) Put(pk *packet.LevelChunk) {
	if pk == nil {
		return
	}
	stored := cloneLevelChunk(pk)
	key := ChunkKey{Dimension: stored.Dimension, X: stored.Position.X(), Z: stored.Position.Z()}

	inline := !stored.CacheEnabled && int32(stored.SubChunkCount) > 0 && len(stored.RawPayload) > 0
	var scanned map[SubChunkKey][]TargetBlock
	if inline {
		scanned, _ = ScanLevelChunkPayload(stored.RawPayload, stored.Dimension, stored.Position.X(), stored.Position.Z(), int(stored.SubChunkCount))
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.curDim = stored.Dimension
	c.revision++
	c.invalidateDecodedColumnLocked(key)
	if inline {
		c.dropEditsLocked(stored.Dimension, stored.Position.X(), stored.Position.Z(), nil)
		// A full payload replaces earlier per-sub-chunk responses for this
		// column, including terminal statuses such as all-air.
		inColumn := func(sk SubChunkKey) bool {
			return sk.Dimension == key.Dimension && sk.X == key.X && sk.Z == key.Z
		}
		for sk, elem := range c.subEntries {
			if inColumn(sk) {
				c.subOrder.Remove(elem)
				delete(c.subEntries, sk)
			}
		}
		for sk := range c.subStatus {
			if inColumn(sk) {
				delete(c.subStatus, sk)
			}
		}
		// Replace any previously indexed targets for this column.
		for tk := range c.targets {
			if tk.Dimension == stored.Dimension && tk.X == stored.Position.X() && tk.Z == stored.Position.Z() {
				delete(c.targets, tk)
			}
		}
		for sk, listBlocks := range scanned {
			c.setTargetsLocked(sk, listBlocks)
		}
	}

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*cacheEntry)
		entry.pk, entry.shadowedYs = stored, [4]uint64{}
		c.order.MoveToFront(elem)
		return
	}
	for len(c.entries) >= c.maxColumns {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := c.order.Remove(back).(*cacheEntry)
		delete(c.entries, evicted.key)
		c.invalidateDecodedColumnLocked(evicted.key)
		c.evictions++
	}
	elem := c.order.PushFront(&cacheEntry{key: key, pk: stored})
	c.entries[key] = elem
	if n := len(c.entries); n > c.peak {
		c.peak = n
	}
}

// PutSubChunk stores or updates defensive raw copies of sub-chunk entries from pk,
// remembers all-air / out-of-bounds statuses for local SubChunkRequest replay, and
// indexes ores and containers for 3D outlines.
func (c *ChunkCache) PutSubChunk(pk *packet.SubChunk) {
	if pk == nil || pk.CacheEnabled {
		return
	}

	type parsedEntry struct {
		key    SubChunkKey
		entry  protocol.SubChunkEntry
		blocks []TargetBlock
	}
	parsed := make([]parsedEntry, 0, len(pk.SubChunkEntries))
	for _, e := range pk.SubChunkEntries {
		key := SubChunkKey{
			Dimension: pk.Dimension,
			X:         pk.Position.X() + int32(e.Offset[0]),
			Y:         pk.Position.Y() + int32(e.Offset[1]),
			Z:         pk.Position.Z() + int32(e.Offset[2]),
		}
		cloned := cloneSubChunkEntry(e)
		cloned.Offset = protocol.SubChunkOffset{0, 0, 0}
		var blocks []TargetBlock
		if e.Result == protocol.SubChunkResultSuccess {
			if raw, ok := e.RawPayload.Value(); ok && len(raw) > 0 {
				blocks, _ = ScanSubChunkPayload(raw, key.X, key.Y, key.Z)
			}
		}
		parsed = append(parsed, parsedEntry{key: key, entry: cloned, blocks: blocks})
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.curDim = pk.Dimension
	c.revision++

	for _, item := range parsed {
		key := item.key
		e := item.entry
		if e.Result == protocol.SubChunkResultSuccessAllAir || e.Result == protocol.SubChunkResultIndexOutOfBounds {
			c.invalidateDecodedLocked(key)
			c.shadowInlineLocked(key)
			c.dropEditsLocked(key.Dimension, key.X, key.Z, &key.Y)
			if elem, ok := c.subEntries[key]; ok {
				c.subOrder.Remove(elem)
				delete(c.subEntries, key)
			}
			delete(c.targets, key)
			c.subStatus[key] = e
			continue
		}
		if e.Result != protocol.SubChunkResultSuccess {
			continue
		}
		raw, ok := e.RawPayload.Value()
		if !ok || len(raw) == 0 {
			continue
		}

		c.invalidateDecodedLocked(key)
		c.shadowInlineLocked(key)
		delete(c.subStatus, key)
		c.setTargetsLocked(key, item.blocks)
		c.dropEditsLocked(key.Dimension, key.X, key.Z, &key.Y)

		if elem, exists := c.subEntries[key]; exists {
			elem.Value.(*subChunkCacheEntry).entry = e
			c.subOrder.MoveToFront(elem)
			continue
		}
		for len(c.subEntries) >= c.maxSubChunks {
			back := c.subOrder.Back()
			if back == nil {
				break
			}
			evicted := c.subOrder.Remove(back).(*subChunkCacheEntry)
			delete(c.subEntries, evicted.key)
			delete(c.targets, evicted.key)
			c.invalidateDecodedLocked(evicted.key)
			c.evictions++
		}
		elem := c.subOrder.PushFront(&subChunkCacheEntry{key: key, entry: e})
		c.subEntries[key] = elem
		if n := len(c.subEntries); n > c.peakSubChunks {
			c.peakSubChunks = n
		}
	}
}

func (c *ChunkCache) shadowInlineLocked(key SubChunkKey) {
	ck := ChunkKey{Dimension: key.Dimension, X: key.X, Z: key.Z}
	if elem := c.entries[ck]; elem != nil {
		elem.Value.(*cacheEntry).shadow(key.Y)
	}
}

// dropEditsLocked forgets block updates superseded by fresh chunk data for a column, or for
// one sub-chunk of it when subY is set.
func (c *ChunkCache) dropEditsLocked(dim, cx, cz int32, subY *int32) {
	if subY != nil {
		key := SubChunkKey{Dimension: dim, X: cx, Y: *subY, Z: cz}
		c.editCount -= len(c.edits[key])
		delete(c.edits, key)
		return
	}
	for k := range c.edits {
		if k.Dimension == dim && k.X == cx && k.Z == cz {
			c.editCount -= len(c.edits[k])
			delete(c.edits, k)
		}
	}
}

// ObserveUpdateBlock updates the indexed ore/container map when a single block changes.
func (c *ChunkCache) ObserveUpdateBlock(p *packet.UpdateBlock) {
	if p == nil || p.Layer != 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updateBlockLocked(c.curDim, p.Position.X(), p.Position.Y(), p.Position.Z(), p.NewBlockRuntimeID)
}

// ObserveUpdateSubChunkBlocks updates the indexed ore/container map for batched block changes.
func (c *ChunkCache) ObserveUpdateSubChunkBlocks(p *packet.UpdateSubChunkBlocks) {
	if p == nil || len(p.Blocks) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range p.Blocks {
		c.updateBlockLocked(c.curDim, b.BlockPos.X(), b.BlockPos.Y(), b.BlockPos.Z(), b.BlockRuntimeID)
	}
}

func (c *ChunkCache) updateBlockLocked(dim, x, y, z int32, blockID uint32) {
	c.revision++
	sk := SubChunkKey{Dimension: dim, X: x >> 4, Y: y >> 4, Z: z >> 4}
	coord := BlockCoord{X: x, Y: y, Z: z}
	_, alreadyEdited := c.edits[sk][coord]
	if c.editCount >= maxBlockEdits && !alreadyEdited {
		c.evictEditedSubChunkLocked()
	}
	if c.edits[sk] == nil {
		c.edits[sk] = make(map[BlockCoord]uint32, 4)
	}
	if !alreadyEdited {
		c.editCount++
	}
	c.edits[sk][coord] = blockID
	if elem := c.decoded[sk]; elem != nil {
		elem.Value.(*decodedSubChunk).ids = nil
	}
	kind := ClassifyBlock(blockID)
	if kind == TargetNone {
		if m, ok := c.targets[sk]; ok {
			delete(m, coord)
			if len(m) == 0 {
				delete(c.targets, sk)
			}
		}
		return
	}
	m, ok := c.targets[sk]
	if !ok {
		m = make(map[BlockCoord]TargetKind, 4)
		c.targets[sk] = m
	}
	m[coord] = kind
}

func (c *ChunkCache) evictEditedSubChunkLocked() {
	for sk, edits := range c.edits {
		// If the overlay goes away, old raw data must go with it. Keeping
		// the payload would expose changed blocks as known terrain again.
		if elem := c.subEntries[sk]; elem != nil {
			c.subOrder.Remove(elem)
			delete(c.subEntries, sk)
			c.evictions++
		}
		delete(c.subStatus, sk)
		delete(c.targets, sk)
		c.invalidateDecodedLocked(sk)
		ck := ChunkKey{Dimension: sk.Dimension, X: sk.X, Z: sk.Z}
		if elem := c.entries[ck]; elem != nil && elem.Value.(*cacheEntry).pk.SubChunkCount > 0 {
			c.order.Remove(elem)
			delete(c.entries, ck)
			c.invalidateDecodedColumnLocked(ck)
			c.evictions++
		}
		c.editCount -= len(edits)
		delete(c.edits, sk)
		return
	}
}

func (c *ChunkCache) setTargetsLocked(sk SubChunkKey, blocks []TargetBlock) {
	if len(blocks) == 0 {
		delete(c.targets, sk)
		return
	}
	m := make(map[BlockCoord]TargetKind, len(blocks))
	for _, b := range blocks {
		m[BlockCoord{X: b.X, Y: b.Y, Z: b.Z}] = b.Kind
	}
	c.targets[sk] = m
}

// TargetsNear returns all indexed ores/containers in dim within radius blocks of (px, py, pz).
func (c *ChunkCache) TargetsNear(dim int32, px, py, pz, radius float32) []TargetBlock {
	chunk := func(v float32) int32 { return int32(math.Floor(float64(v))) >> 4 } // floor, not truncate: negative coords
	minCX, maxCX := chunk(px-radius), chunk(px+radius)
	minCY, maxCY := chunk(py-radius), chunk(py+radius)
	minCZ, maxCZ := chunk(pz-radius), chunk(pz+radius)

	c.mu.Lock()
	defer c.mu.Unlock()

	var out []TargetBlock
	for sk, m := range c.targets {
		if sk.Dimension != dim {
			continue
		}
		if sk.X < minCX || sk.X > maxCX || sk.Y < minCY || sk.Y > maxCY || sk.Z < minCZ || sk.Z > maxCZ {
			continue
		}
		for coord, kind := range m {
			out = append(out, TargetBlock{X: coord.X, Y: coord.Y, Z: coord.Z, Kind: kind})
		}
	}
	return out
}

// AnswerSubChunkRequest attempts to fulfill req completely from cached sub-chunks (including
// cached all-air / out-of-bounds statuses). When all requested offsets are cached, it returns
// a filtered (or raw if filter == nil) *packet.SubChunk and true so the proxy can answer Bedrock
// locally without waiting on or spamming the upstream Realm.
func (c *ChunkCache) AnswerSubChunkRequest(req *packet.SubChunkRequest, filter *Filter) (*packet.SubChunk, bool) {
	if req == nil || len(req.Offsets) == 0 {
		return nil, false
	}

	c.mu.Lock()
	entries := make([]protocol.SubChunkEntry, 0, len(req.Offsets))
	for _, off := range req.Offsets {
		key := SubChunkKey{
			Dimension: req.Dimension,
			X:         req.Position.X() + int32(off[0]),
			Y:         req.Position.Y() + int32(off[1]),
			Z:         req.Position.Z() + int32(off[2]),
		}
		if len(c.edits[key]) > 0 {
			// Blocks changed since we cached it: let the server send the current version.
			c.mu.Unlock()
			return nil, false
		}
		if elem, ok := c.subEntries[key]; ok {
			e := cloneSubChunkEntry(elem.Value.(*subChunkCacheEntry).entry)
			e.Offset = off
			entries = append(entries, e)
			continue
		}
		if status, ok := c.subStatus[key]; ok {
			e := cloneSubChunkEntry(status)
			e.Offset = off
			entries = append(entries, e)
			continue
		}
		c.mu.Unlock()
		return nil, false
	}
	c.mu.Unlock()

	resp := &packet.SubChunk{
		CacheEnabled:    false,
		Dimension:       req.Dimension,
		Position:        req.Position,
		SubChunkEntries: entries,
	}
	if filter == nil {
		return resp, true
	}
	filtered, err := filter.FilterPacket(resp)
	if err != nil {
		c.RecordParseFailure()
	}
	if sc, ok := filtered.(*packet.SubChunk); ok {
		return sc, true
	}
	return resp, true
}

// PrunePublisher evicts cached columns, sub-chunks, statuses, and targets outside the publisher's chunk radius (+2 chunk margin).
func (c *ChunkCache) PrunePublisher(p *packet.NetworkChunkPublisherUpdate) {
	if p == nil {
		return
	}
	cx := p.Position.X() >> 4
	cz := p.Position.Z() >> 4
	r := int32(p.Radius>>4) + 2

	c.mu.Lock()
	defer c.mu.Unlock()
	c.revision++

	// Fit the cache to the server's view. The client loads the nearest chunks first, so with a
	// view wider than the cache, LRU evicted exactly the chunks around the player.
	span := 2*int(r) + 1
	if need := min(span*span, maxPublisherColumns); need > c.maxColumns {
		c.maxColumns = need
		c.maxSubChunks = need * subChunksPerColumnBudget
	}

	for k, elem := range c.entries {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			c.order.Remove(elem)
			delete(c.entries, k)
			c.evictions++
		}
	}
	for k, elem := range c.subEntries {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			c.subOrder.Remove(elem)
			delete(c.subEntries, k)
			c.evictions++
		}
	}
	for k := range c.subStatus {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			delete(c.subStatus, k)
		}
	}
	for k := range c.targets {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			delete(c.targets, k)
		}
	}
	for k, edits := range c.edits {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			c.editCount -= len(edits)
			delete(c.edits, k)
		}
	}
	for k := range c.decoded {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			c.invalidateDecodedLocked(k)
		}
	}
	for k := range c.decoding {
		if abs32(k.X-cx) > r || abs32(k.Z-cz) > r {
			delete(c.decoding, k)
		}
	}
}

// Clear removes all cached columns, sub-chunks, statuses, and targets while preserving Peak and counters.
func (c *ChunkCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revision++

	clear(c.entries)
	c.order.Init()
	clear(c.subEntries)
	c.subOrder.Init()
	clear(c.subStatus)
	clear(c.targets)
	clear(c.edits)
	c.editCount = 0
	clear(c.decoded)
	c.decodedOrder.Init()
	clear(c.decoding)
	c.dimensionClears++
}

// RedrawPackets builds the slice of LevelChunk (and fallback SubChunk) packets to re-send to the client
// on toggle or preset change.
//
// For inline columns (SubChunkCount > 0), packets are filtered on the fly (or raw if filter == nil).
// For Bedrock sub-chunk request-mode columns (SubChunkCount == 0), re-sending the request-mode LevelChunk
// shell instructs the Bedrock client to mark the column as NeedsRequest and issue SubChunkRequest packets,
// which the proxy answers instantly via AnswerSubChunkRequest.
func (c *ChunkCache) RedrawPackets(filter *Filter) []packet.Packet {
	c.mu.Lock()
	rawCols := make([]*packet.LevelChunk, 0, len(c.entries))
	colKeys := make(map[ChunkKey]bool, len(c.entries))
	for elem := c.order.Front(); elem != nil; elem = elem.Next() {
		pk := elem.Value.(*cacheEntry).pk
		rawCols = append(rawCols, pk)
		colKeys[ChunkKey{Dimension: pk.Dimension, X: pk.Position.X(), Z: pk.Position.Z()}] = true
	}
	orphanSubs := make([]subChunkCacheEntry, 0)
	for elem := c.subOrder.Front(); elem != nil; elem = elem.Next() {
		se := elem.Value.(*subChunkCacheEntry)
		if !colKeys[ChunkKey{Dimension: se.key.Dimension, X: se.key.X, Z: se.key.Z}] {
			orphanSubs = append(orphanSubs, *se)
		}
	}
	c.mu.Unlock()

	out := make([]packet.Packet, 0, len(rawCols)+len(orphanSubs)/8+1)
	var failures uint64

	for _, pk := range rawCols {
		if pk.SubChunkCount == 0 {
			// Request-mode shell: re-sending triggers Bedrock to issue SubChunkRequest for fresh blocks.
			out = append(out, cloneLevelChunk(pk))
			continue
		}
		if filter == nil {
			out = append(out, cloneLevelChunk(pk))
			continue
		}
		filtered, err := filter.FilterPacket(pk)
		if err != nil {
			failures++
			out = append(out, cloneLevelChunk(pk))
			continue
		}
		out = append(out, filtered)
	}

	if len(orphanSubs) > 0 {
		for _, batch := range batchSubChunks(orphanSubs) {
			if filter == nil {
				out = append(out, batch)
				continue
			}
			filtered, err := filter.FilterPacket(batch)
			if err != nil {
				failures++
			}
			out = append(out, filtered)
		}
	}

	c.mu.Lock()
	c.parseFailures += failures
	c.redraws += uint64(len(out))
	c.mu.Unlock()
	return out
}

func batchSubChunks(entries []subChunkCacheEntry) []*packet.SubChunk {
	var batches []*packet.SubChunk
	for _, item := range entries {
		var target *packet.SubChunk
		for i := len(batches) - 1; i >= 0; i-- {
			b := batches[i]
			if b.Dimension != item.key.Dimension || len(b.SubChunkEntries) >= maxRedrawEntriesPerSubChunkPacket {
				continue
			}
			dx := item.key.X - b.Position.X()
			dy := item.key.Y - b.Position.Y()
			dz := item.key.Z - b.Position.Z()
			if dx >= -120 && dx <= 120 && dy >= -120 && dy <= 120 && dz >= -120 && dz <= 120 {
				target = b
				break
			}
		}
		if target == nil {
			target = &packet.SubChunk{
				CacheEnabled: false,
				Dimension:    item.key.Dimension,
				Position:     protocol.SubChunkPos{item.key.X, item.key.Y, item.key.Z},
			}
			batches = append(batches, target)
		}
		e := cloneSubChunkEntry(item.entry)
		e.Offset = protocol.SubChunkOffset{
			int8(item.key.X - target.Position.X()),
			int8(item.key.Y - target.Position.Y()),
			int8(item.key.Z - target.Position.Z()),
		}
		target.SubChunkEntries = append(target.SubChunkEntries, e)
	}
	return batches
}

// FilterPacket filters a live server-to-client packet with filter and records any parse failure.
// When filter is nil, pk is returned unchanged.
func (c *ChunkCache) FilterPacket(filter *Filter, pk packet.Packet) packet.Packet {
	if filter == nil {
		return pk
	}
	out, err := filter.FilterPacket(pk)
	if err != nil {
		c.RecordParseFailure()
	}
	return out
}

// RecordParseFailure increments the parse-failure counter.
func (c *ChunkCache) RecordParseFailure() {
	c.mu.Lock()
	c.parseFailures++
	c.mu.Unlock()
}

// Revision returns a monotonically increasing counter bumped on chunk, sub-chunk, and block updates.
func (c *ChunkCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Len returns the current number of cached chunk columns.
func (c *ChunkCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// SubChunkLen returns the current number of cached non-air sub-chunk terrain entries.
func (c *ChunkCache) SubChunkLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subEntries)
}

// Peak returns the highest number of cached chunk columns ever observed.
func (c *ChunkCache) Peak() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peak
}

// Stats returns a snapshot of the cache's operational metrics.
func (c *ChunkCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{
		Current:         len(c.entries),
		Peak:            c.peak,
		MaxColumns:      c.maxColumns,
		SubChunks:       len(c.subEntries),
		PeakSubChunks:   c.peakSubChunks,
		Evictions:       c.evictions,
		DimensionClears: c.dimensionClears,
		ParseFailures:   c.parseFailures,
		Redraws:         c.redraws,
	}
}

func cloneLevelChunk(pk *packet.LevelChunk) *packet.LevelChunk {
	cp := *pk
	cp.RawPayload = bytes.Clone(pk.RawPayload)
	if len(pk.BlobHashes) > 0 {
		cp.BlobHashes = append([]uint64(nil), pk.BlobHashes...)
	}
	return &cp
}

func cloneSubChunkEntry(e protocol.SubChunkEntry) protocol.SubChunkEntry {
	cp := e
	if raw, ok := e.RawPayload.Value(); ok {
		cp.RawPayload = protocol.Option(bytes.Clone(raw))
	}
	return cp
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
