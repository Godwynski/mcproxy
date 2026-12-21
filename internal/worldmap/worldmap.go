// Package worldmap records a bounded top-down explored map from Bedrock chunk packets
// with LRU tile eviction to PNG files on disk.
package worldmap

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// TileChunks is the width and height of one map tile in chunks.
	TileChunks = 16
	// TileSize is the width and height of one map tile in blocks (16 chunks * 16 blocks).
	TileSize = TileChunks * 16
	// DefaultMaxTiles is the default hard cap on in-memory tiles.
	DefaultMaxTiles = 16
	// DefaultQueueSize is the bounded async worker channel capacity.
	DefaultQueueSize = 256
)

type tileKey struct {
	dim int32
	tx  int32
	tz  int32
}

type mapTile struct {
	key   tileKey
	img   *image.NRGBA
	topY  [TileSize * TileSize]int16
	dirty bool
}

func newMapTile(key tileKey) *mapTile {
	t := &mapTile{
		key: key,
		img: image.NewNRGBA(image.Rect(0, 0, TileSize, TileSize)),
	}
	for i := range t.topY {
		t.topY[i] = math.MinInt16
	}
	return t
}

// Config configures a WorldMap instance.
type Config struct {
	DataDir   string
	TargetID  string
	MaxTiles  int
	QueueSize int
	BlockName func(uint32) (string, bool)
}

// Stats reports operational counters for a WorldMap.
type Stats struct {
	InMemoryTiles int
	MaxTiles      int
	Evictions     uint64
	DiskLoads     uint64
	DiskSaves     uint64
	DiskMisses    uint64 // tile lookups that found no file
	DroppedJobs   uint64
	ProcessedJobs uint64
}

type mapJob struct {
	kind   byte
	dim    int32
	chunkX int32
	chunkZ int32
	subCnt int32
	raw    []byte
	subs   []subJob
	blocks []blockEdit
	flush  chan struct{}
}

type subJob struct {
	x, y, z int32
	raw     []byte
}

type blockEdit struct {
	x, y, z int32
	id      uint32
}

const (
	jobLevelChunk byte = iota + 1
	jobSubChunk
	jobBlockEdits
	jobSetDim
	jobFlush
)

// WorldMap tracks explored columns off the packet path with a bounded LRU tile cache
// and PNG persistence on disk. Safe for concurrent use.
type WorldMap struct {
	dataDir   string
	maxTiles  int
	blockName func(uint32) (string, bool)
	airIDs    map[uint32]bool

	enabled atomic.Bool
	curDim  atomic.Int32
	dropped atomic.Uint64
	done    atomic.Uint64

	ch        chan mapJob
	stopCh    chan struct{}
	stoppedCh chan struct{}
	closeOnce sync.Once

	mu         sync.Mutex
	tiles      map[tileKey]*list.Element
	order      *list.List // front = MRU, back = LRU
	evictions  uint64
	diskLoads  uint64
	diskSaves  uint64
	diskMisses uint64
}

// New creates and starts a WorldMap worker. Call Close() when done.
func New(cfg Config) *WorldMap {
	maxTiles := cfg.MaxTiles
	if maxTiles <= 0 {
		maxTiles = DefaultMaxTiles
	}
	qSize := cfg.QueueSize
	if qSize <= 0 {
		qSize = DefaultQueueSize
	}
	nameFn := cfg.BlockName
	if nameFn == nil {
		nameFn = xray.BlockName
	}
	dir := ""
	if strings.TrimSpace(cfg.DataDir) != "" {
		sub := sanitizeDirPart(cfg.TargetID)
		if sub == "" {
			sub = "default"
		}
		dir = filepath.Join(cfg.DataDir, "map", sub)
	}
	m := &WorldMap{
		dataDir:   dir,
		maxTiles:  maxTiles,
		blockName: nameFn,
		airIDs: map[uint32]bool{
			xray.Hash("minecraft:air", nil):      true,
			xray.Hash("minecraft:cave_air", nil): true,
			xray.Hash("minecraft:void_air", nil): true,
		},
		ch:        make(chan mapJob, qSize),
		stopCh:    make(chan struct{}),
		stoppedCh: make(chan struct{}),
		tiles:     make(map[tileKey]*list.Element, min(maxTiles, 32)),
		order:     list.New(),
	}
	m.enabled.Store(true)
	go m.worker()
	return m
}

// SetEnabled enables or disables packet ingestion. When disabled, Observe is a no-op.
func (m *WorldMap) SetEnabled(on bool) {
	if m == nil {
		return
	}
	m.enabled.Store(on)
}

// Enabled reports whether packet ingestion is enabled.
func (m *WorldMap) Enabled() bool {
	if m == nil {
		return false
	}
	return m.enabled.Load()
}

// Observe enqueues a Bedrock packet for asynchronous map processing without blocking.
// If the queue is full or the map is disabled/closed, work is dropped immediately.
func (m *WorldMap) Observe(pk packet.Packet) {
	if m == nil || pk == nil || !m.enabled.Load() {
		return
	}
	var job mapJob
	switch p := pk.(type) {
	case *packet.StartGame:
		m.curDim.Store(p.Dimension)
		job = mapJob{kind: jobSetDim, dim: p.Dimension}
	case *packet.ChangeDimension:
		m.curDim.Store(p.Dimension)
		job = mapJob{kind: jobSetDim, dim: p.Dimension}
	case *packet.LevelChunk:
		_, requestMode := p.SubChunkLimit.Value()
		if p.CacheEnabled || p.SubChunkCount == 0 || p.SubChunkCount > 64 || requestMode || len(p.RawPayload) == 0 {
			return
		}
		job = mapJob{
			kind:   jobLevelChunk,
			dim:    p.Dimension,
			chunkX: p.Position.X(),
			chunkZ: p.Position.Z(),
			subCnt: int32(p.SubChunkCount),
			raw:    bytes.Clone(p.RawPayload),
		}
	case *packet.SubChunk:
		if p.CacheEnabled || len(p.SubChunkEntries) == 0 {
			return
		}
		subs := make([]subJob, 0, len(p.SubChunkEntries))
		for _, e := range p.SubChunkEntries {
			if e.Result != protocol.SubChunkResultSuccess {
				continue
			}
			raw, ok := e.RawPayload.Value()
			if !ok || len(raw) == 0 {
				continue
			}
			subs = append(subs, subJob{
				x:   p.Position.X() + int32(e.Offset[0]),
				y:   p.Position.Y() + int32(e.Offset[1]),
				z:   p.Position.Z() + int32(e.Offset[2]),
				raw: bytes.Clone(raw),
			})
		}
		if len(subs) == 0 {
			return
		}
		job = mapJob{kind: jobSubChunk, dim: p.Dimension, subs: subs}
	case *packet.UpdateBlock:
		if p.Layer != 0 {
			return
		}
		job = mapJob{
			kind:   jobBlockEdits,
			dim:    m.curDim.Load(),
			blocks: []blockEdit{{x: p.Position.X(), y: p.Position.Y(), z: p.Position.Z(), id: p.NewBlockRuntimeID}},
		}
	case *packet.UpdateSubChunkBlocks:
		if len(p.Blocks) == 0 {
			return
		}
		edits := make([]blockEdit, 0, len(p.Blocks))
		for _, b := range p.Blocks {
			edits = append(edits, blockEdit{
				x:  b.BlockPos.X(),
				y:  b.BlockPos.Y(),
				z:  b.BlockPos.Z(),
				id: b.BlockRuntimeID,
			})
		}
		job = mapJob{kind: jobBlockEdits, dim: m.curDim.Load(), blocks: edits}
	default:
		return
	}
	select {
	case <-m.stopCh:
		return
	case m.ch <- job:
	default:
		m.dropped.Add(1)
	}
}

// Flush waits for all currently queued map updates to finish and persists dirty tiles to disk.
func (m *WorldMap) Flush() {
	if m == nil {
		return
	}
	done := make(chan struct{})
	select {
	case <-m.stopCh:
		return
	case m.ch <- mapJob{kind: jobFlush, flush: done}:
	}
	select {
	case <-done:
	case <-m.stoppedCh:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saveAllDirtyLocked()
}

// Close stops the worker goroutine and persists any dirty tiles to disk.
func (m *WorldMap) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		close(m.stopCh)
		<-m.stoppedCh
		m.mu.Lock()
		m.saveAllDirtyLocked()
		m.mu.Unlock()
	})
}

func (m *WorldMap) worker() {
	defer close(m.stoppedCh)
	for {
		select {
		case <-m.stopCh:
			// Drain already-queued jobs quickly without blocking.
			for {
				select {
				case job := <-m.ch:
					m.handleJob(job)
				default:
					return
				}
			}
		case job := <-m.ch:
			m.handleJob(job)
		}
	}
}

func (m *WorldMap) handleJob(job mapJob) {
	switch job.kind {
	case jobSetDim:
		m.done.Add(1)
	case jobFlush:
		if job.flush != nil {
			close(job.flush)
		}
	case jobLevelChunk:
		m.processLevelChunk(job)
		m.done.Add(1)
	case jobSubChunk:
		m.processSubChunk(job)
		m.done.Add(1)
	case jobBlockEdits:
		m.processBlockEdits(job)
		m.done.Add(1)
	}
}

func (m *WorldMap) isAir(id uint32) bool {
	if m.airIDs[id] {
		return true
	}
	if name, ok := m.blockName(id); ok {
		return IsAirName(name)
	}
	return false
}

func (m *WorldMap) colorFor(id uint32) color.NRGBA {
	if name, ok := m.blockName(id); ok {
		return BlockColor(name)
	}
	return DefaultBlockColor
}

func (m *WorldMap) processLevelChunk(job mapJob) {
	base := int32(0)
	if job.dim == packet.DimensionOverworld {
		base = -4
	}
	var merged [256]columnTop
	r := bytes.NewBuffer(job.raw)
	for i := int32(0); i < job.subCnt; i++ {
		_, tops, err := decodeSubChunkTops(r, base+i, false, m.isAir)
		if err != nil {
			break
		}
		for idx, ct := range tops {
			if ct.found && (!merged[idx].found || ct.y >= merged[idx].y) {
				merged[idx] = ct
			}
		}
	}
	m.applyChunkTops(job.dim, job.chunkX, job.chunkZ, merged, true)
}

func (m *WorldMap) processSubChunk(job mapJob) {
	for _, sub := range job.subs {
		_, tops, err := decodeSubChunkTops(bytes.NewBuffer(sub.raw), sub.y, true, m.isAir)
		if err != nil {
			continue
		}
		m.applyChunkTops(job.dim, sub.x, sub.z, tops, false)
	}
}

func (m *WorldMap) processBlockEdits(job mapJob) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range job.blocks {
		tx, tz := e.x>>8, e.z>>8
		lx, lz := int(e.x&255), int(e.z&255)
		idx := lz*TileSize + lx
		y16 := int16(e.y)
		if m.isAir(e.id) {
			tile := m.getOrLoadTileLocked(tileKey{dim: job.dim, tx: tx, tz: tz}, false)
			if tile == nil || tile.topY[idx] == math.MinInt16 || y16 != tile.topY[idx] {
				continue
			}
			// Clear the removed surface block so it doesn't stay stale; a subsequent
			// sub-chunk or lower block edit will populate the true new surface.
			tile.topY[idx] = math.MinInt16
			tile.img.SetNRGBA(lx, lz, color.NRGBA{})
			tile.dirty = true
			continue
		}
		tile := m.getOrLoadTileLocked(tileKey{dim: job.dim, tx: tx, tz: tz}, true)
		if y16 >= tile.topY[idx] {
			tile.topY[idx] = y16
			tile.img.SetNRGBA(lx, lz, m.colorFor(e.id))
			tile.dirty = true
		}
	}
}

func (m *WorldMap) applyChunkTops(dim, chunkX, chunkZ int32, tops [256]columnTop, fullColumn bool) {
	baseX, baseZ := chunkX<<4, chunkZ<<4
	key := tileKey{dim: dim, tx: baseX >> 8, tz: baseZ >> 8}

	m.mu.Lock()
	defer m.mu.Unlock()
	tile := m.getOrLoadTileLocked(key, true)
	ox, oz := int(baseX&255), int(baseZ&255)
	for z := 0; z < 16; z++ {
		for x := 0; x < 16; x++ {
			ct := tops[(z<<4)|x]
			if !ct.found {
				continue
			}
			lx, lz := ox+x, oz+z
			idx := lz*TileSize + lx
			if fullColumn || ct.y >= tile.topY[idx] {
				tile.topY[idx] = ct.y
				tile.img.SetNRGBA(lx, lz, m.colorFor(ct.blockID))
				tile.dirty = true
			}
		}
	}
}

// getOrLoadTileLocked returns the tile from RAM or disk, evicting the LRU tile if at cap.
// If create is false and the tile does not exist in RAM or on disk, returns nil.
func (m *WorldMap) getOrLoadTileLocked(key tileKey, create bool) *mapTile {
	if elem, ok := m.tiles[key]; ok {
		m.order.MoveToFront(elem)
		return elem.Value.(*mapTile)
	}
	loaded := m.loadTileFromDiskLocked(key)
	if loaded == nil {
		if !create {
			return nil
		}
		loaded = newMapTile(key)
	}
	m.evictIfNeededLocked()
	elem := m.order.PushFront(loaded)
	m.tiles[key] = elem
	return loaded
}

func (m *WorldMap) evictIfNeededLocked() {
	for len(m.tiles) >= m.maxTiles {
		back := m.order.Back()
		if back == nil {
			break
		}
		evicted := m.order.Remove(back).(*mapTile)
		delete(m.tiles, evicted.key)
		m.evictions++
		if evicted.dirty {
			m.saveTileToDiskLocked(evicted)
		}
	}
}

func (m *WorldMap) tilePath(key tileKey) string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, fmt.Sprintf("dim_%d", key.dim), fmt.Sprintf("t_%d_%d.png", key.tx, key.tz))
}

func tileTopPath(pngPath string) string {
	if pngPath == "" {
		return ""
	}
	return strings.TrimSuffix(pngPath, ".png") + ".top"
}

func loadTileTopY(path string, dst *[TileSize * TileSize]int16) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	defer gr.Close()
	const wantLen = TileSize * TileSize * 2
	raw, err := io.ReadAll(io.LimitReader(gr, wantLen+1))
	if err != nil || len(raw) != wantLen {
		return false
	}
	for i := range dst {
		dst[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	return true
}

func saveTileTopY(path string, src *[TileSize * TileSize]int16) error {
	var raw [TileSize * TileSize * 2]byte
	for i, y := range src {
		binary.LittleEndian.PutUint16(raw[i*2:], uint16(y))
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw[:]); err != nil {
		_ = gw.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, buf.Bytes(), 0o600)
}

func (m *WorldMap) loadTileFromDiskLocked(key tileKey) *mapTile {
	path := m.tilePath(key)
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		m.diskMisses++
		return nil
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() != TileSize || b.Dy() != TileSize {
		return nil
	}
	tile := newMapTile(key)
	hasTopY := loadTileTopY(tileTopPath(path), &tile.topY)
	for y := 0; y < TileSize; y++ {
		for x := 0; x < TileSize; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			if c.A > 0 {
				tile.img.SetNRGBA(x, y, c)
				if !hasTopY {
					tile.topY[y*TileSize+x] = math.MaxInt16
				}
			}
		}
	}
	m.diskLoads++
	return tile
}

func (m *WorldMap) saveTileToDiskLocked(t *mapTile) {
	path := m.tilePath(t.key)
	if path == "" {
		return
	}
	if topPath := tileTopPath(path); topPath != "" {
		if err := saveTileTopY(topPath, &t.topY); err != nil {
			slog.Warn("worldmap: save tile topY sidecar failed", "path", topPath, "err", err)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, t.img); err != nil {
		slog.Warn("worldmap: encode tile PNG failed", "path", path, "err", err)
		return
	}
	if err := fsutil.WriteFileAtomic(path, buf.Bytes(), 0o600); err != nil {
		slog.Warn("worldmap: save tile failed", "path", path, "err", err)
		return
	}
	t.dirty = false
	m.diskSaves++
}

// readTileLocked returns a tile from RAM or disk without evicting any tile from the write LRU.
// If a cold tile is loaded while RAM is already at maxTiles, it is returned for read-only use only.
func (m *WorldMap) readTileLocked(key tileKey) *mapTile {
	if elem, ok := m.tiles[key]; ok {
		return elem.Value.(*mapTile)
	}
	loaded := m.loadTileFromDiskLocked(key)
	if loaded == nil {
		return nil
	}
	if len(m.tiles) < m.maxTiles {
		elem := m.order.PushFront(loaded)
		m.tiles[key] = elem
	}
	return loaded
}

func (m *WorldMap) saveAllDirtyLocked() {
	for elem := m.order.Front(); elem != nil; elem = elem.Next() {
		t := elem.Value.(*mapTile)
		if t.dirty {
			m.saveTileToDiskLocked(t)
		}
	}
}

// RenderPNG renders a top-down PNG centred on (centerX, centerZ) in dim.
// scale is pixels per block (default 1.0, clamped to [0.25, 8.0]).
func (m *WorldMap) RenderPNG(dim, centerX, centerZ int32, width, height int, scale float64) ([]byte, error) {
	if width <= 0 {
		width = 256
	}
	if height <= 0 {
		height = 256
	}
	width = min(max(width, 16), 1024)
	height = min(max(height, 16), 1024)
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		scale = 1.0
	}
	if scale < 0.25 {
		scale = 0.25
	} else if scale > 8.0 {
		scale = 8.0
	}

	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	halfW := float64(width) / 2.0
	halfH := float64(height) / 2.0

	if m == nil {
		fillBackground(out)
		var buf bytes.Buffer
		err := png.Encode(&buf, out)
		return buf.Bytes(), err
	}

	// Group contiguous pixel columns and rows by tile so each intersecting tile is loaded once.
	type tileRun struct {
		tile  int32
		start int
		end   int // exclusive
	}
	lx := make([]int, width)
	var xRuns []tileRun
	for px := 0; px < width; px++ {
		wx := centerX + int32(math.Floor((float64(px)-halfW)/scale))
		tx := wx >> 8
		lx[px] = int(wx & 255)
		if n := len(xRuns); n > 0 && xRuns[n-1].tile == tx {
			xRuns[n-1].end = px + 1
		} else {
			xRuns = append(xRuns, tileRun{tile: tx, start: px, end: px + 1})
		}
	}
	lz := make([]int, height)
	var zRuns []tileRun
	for py := 0; py < height; py++ {
		wz := centerZ + int32(math.Floor((float64(py)-halfH)/scale))
		tz := wz >> 8
		lz[py] = int(wz & 255)
		if n := len(zRuns); n > 0 && zRuns[n-1].tile == tz {
			zRuns[n-1].end = py + 1
		} else {
			zRuns = append(zRuns, tileRun{tile: tz, start: py, end: py + 1})
		}
	}

	fillBackground(out)

	m.mu.Lock()
	for _, zr := range zRuns {
		for _, xr := range xRuns {
			tile := m.readTileLocked(tileKey{dim: dim, tx: xr.tile, tz: zr.tile})
			if tile == nil {
				continue
			}
			for py := zr.start; py < zr.end; py++ {
				rowZ := lz[py]
				for px := xr.start; px < xr.end; px++ {
					c := tile.img.NRGBAAt(lx[px], rowZ)
					if c.A > 0 {
						out.SetNRGBA(px, py, c)
					}
				}
			}
		}
	}
	m.mu.Unlock()

	var buf bytes.Buffer
	if err := mapEncoder.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mapEncoder trades a slightly larger PNG for a faster encode: the map is re-rendered every
// few seconds and served over loopback.
var mapEncoder = png.Encoder{CompressionLevel: png.BestSpeed}

func fillBackground(img *image.NRGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			img.SetNRGBA(x, y, BackgroundColor)
		}
	}
}

// Stats returns operational metrics for the WorldMap.
func (m *WorldMap) Stats() Stats {
	if m == nil {
		return Stats{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return Stats{
		InMemoryTiles: len(m.tiles),
		MaxTiles:      m.maxTiles,
		Evictions:     m.evictions,
		DiskLoads:     m.diskLoads,
		DiskSaves:     m.diskSaves,
		DiskMisses:    m.diskMisses,
		DroppedJobs:   m.dropped.Load(),
		ProcessedJobs: m.done.Load(),
	}
}

func sanitizeDirPart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}
