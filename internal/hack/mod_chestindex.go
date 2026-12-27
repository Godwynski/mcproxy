package hack

import (
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	chestindexMaxEntries = 500
	doubleChestSlots     = 54
)

type indexedContainer struct {
	Dimension int32          `json:"dimension"`
	X         int32          `json:"x"`
	Y         int32          `json:"y"`
	Z         int32          `json:"z"`
	Type      byte           `json:"type"`
	Ender     bool           `json:"ender,omitempty"` // every ender chest holds the same items
	Items     map[string]int `json:"items"`
	UpdatedAt int64          `json:"updated_at"`
}

// ChestMatch describes one indexed container matching a query.
type ChestMatch struct {
	Dimension int32          `json:"dimension"`
	X         int32          `json:"x"`
	Y         int32          `json:"y"`
	Z         int32          `json:"z"`
	Type      byte           `json:"type"`
	Count     int            `json:"count"`
	Items     map[string]int `json:"items"`
	UpdatedAt int64          `json:"updated_at"`
}

type chestindexFile struct {
	Containers map[string]*indexedContainer `json:"containers"`
}

// ChestIndex remembers the contents of opened containers and provides `.find <item>`.
type ChestIndex struct {
	*Base
	mu       sync.RWMutex
	dir      string
	targetID string
	path     string
	entries  map[string]*indexedContainer
	dirty    bool
	flusher  *fsutil.Debouncer

	// The half that stands for the open double chest, so opening the other half does not count it twice.
	lead      protocol.BlockPos
	leadKnown bool
}

func init() { Register(func() Module { return NewChestIndex() }) }

// NewChestIndex returns a disabled ChestIndex module.
func NewChestIndex() *ChestIndex {
	return newChestIndexWithDelay(fsutil.DefaultFlushDelay)
}

func newChestIndexWithDelay(flushDelay time.Duration) *ChestIndex {
	m := &ChestIndex{
		Base:    NewBase("chestindex", "ChestIndex", CatOther, "Indexes opened container contents; search them in Map > Find an item."),
		entries: map[string]*indexedContainer{},
	}
	m.flusher = fsutil.NewDebouncer(flushDelay, m.flushToDisk)
	return m
}

func (m *ChestIndex) BackgroundService() {}

func (m *ChestIndex) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dir = dir
	m.path = m.resolvePathLocked()
	m.loadLocked()
}

// SetTarget scopes chest persistence to a specific Realm/server target ID.
// Passing an empty target ID uses the default shared chestindex.json path.
func (m *ChestIndex) SetTarget(targetID string) {
	_ = m.Flush()
	m.mu.Lock()
	defer m.mu.Unlock()
	clean := sanitizeChestTarget(targetID)
	if clean == m.targetID {
		return
	}
	m.targetID = clean
	m.entries = map[string]*indexedContainer{}
	if m.dir != "" {
		m.path = m.resolvePathLocked()
		m.loadLocked()
	}
}

func (m *ChestIndex) resolvePathLocked() string {
	if m.dir == "" {
		return ""
	}
	if m.targetID == "" {
		return filepath.Join(m.dir, "chestindex.json")
	}
	return filepath.Join(m.dir, "chestindex_"+m.targetID+".json")
}

func sanitizeChestTarget(targetID string) string {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(targetID))
	for _, r := range targetID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func (m *ChestIndex) Commands() []string { return []string{".find"} }

func (m *ChestIndex) OnDisable(Ctx, *World) error {
	return m.Flush()
}

func (m *ChestIndex) sessionClose() {
	if m.flusher != nil {
		_ = m.flusher.Stop()
	}
}

// Flush immediately persists any pending dirty chest index entries to disk.
func (m *ChestIndex) Flush() error {
	if m.flusher == nil {
		return nil
	}
	return m.flusher.Flush()
}

func (m *ChestIndex) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		m.leadKnown = false
	case *packet.BlockEvent:
		if p.EventType == packet.BlockEventChangeChestState && p.EventData == 1 {
			m.chestOpened(w, p.Position)
		}
	case *packet.UpdateBlock:
		if p.Layer == 0 {
			m.blockChanged(w.Self.Dimension, p.Position, p.NewBlockRuntimeID)
		}
	case *packet.UpdateSubChunkBlocks:
		for _, ch := range p.Blocks {
			m.blockChanged(w.Self.Dimension, ch.BlockPos, ch.BlockRuntimeID)
		}
	case *packet.InventoryContent:
		if w.Container != nil && p.WindowID == uint32(w.Container.WindowID) {
			m.record(w, w.Container)
		}
	case *packet.InventorySlot:
		if w.Container != nil && p.WindowID == uint32(w.Container.WindowID) {
			m.record(w, w.Container)
		}
	}
	return pk, false
}

func chestindexKey(dim, x, y, z int32) string {
	return fmt.Sprintf("%d:%d:%d:%d", dim, x, y, z)
}

// chestOpened learns which half stands for a double chest: the server names the same half whichever
// one was clicked, right after it sent the items.
func (m *ChestIndex) chestOpened(w *World, lead protocol.BlockPos) {
	c := w.Container
	if c == nil || m.leadKnown || len(c.Content) != doubleChestSlots || lead[1] != c.Pos[1] {
		return
	}
	dx, dz := lead[0]-c.Pos[0], lead[2]-c.Pos[2]
	if dx*dx+dz*dz > 1 { // another chest opened nearby
		return
	}
	m.lead, m.leadKnown = lead, true
	if lead == c.Pos {
		return
	}
	m.mu.Lock()
	delete(m.entries, chestindexKey(w.Self.Dimension, c.Pos[0], c.Pos[1], c.Pos[2]))
	m.mu.Unlock()
	m.record(w, c)
}

// blockChanged forgets a container that was broken or picked up.
// shortcut: one broken while its chunk is unloaded stays until .find clear, compare loaded chunks if that bites.
func (m *ChestIndex) blockChanged(dim int32, pos protocol.BlockPos, rid uint32) {
	key := chestindexKey(dim, pos[0], pos[1], pos[2])
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[key] == nil {
		return
	}
	name, _ := xray.BlockName(rid)
	switch strings.TrimPrefix(name, "minecraft:") {
	case "air", "water", "flowing_water":
		delete(m.entries, key)
		m.changedLocked()
	}
}

func (m *ChestIndex) changedLocked() {
	if m.path == "" {
		return
	}
	m.dirty = true
	if m.flusher != nil {
		m.flusher.Trigger()
	}
}

func (m *ChestIndex) record(w *World, c *OpenContainer) {
	pos := c.Pos
	if m.leadKnown {
		pos = m.lead
	}
	ender := false
	if w.BlockAt != nil {
		name, _ := w.BlockAt(pos[0], pos[1], pos[2])
		ender = strings.TrimPrefix(name, "minecraft:") == "ender_chest"
	}
	items := map[string]int{}
	for _, it := range c.Content {
		if name := w.ItemName(it); name != "" && it.Stack.Count > 0 {
			items[name] += int(it.Stack.Count)
		}
	}
	key := chestindexKey(w.Self.Dimension, pos[0], pos[1], pos[2])

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = map[string]*indexedContainer{}
	}
	if ender {
		maps.DeleteFunc(m.entries, func(_ string, e *indexedContainer) bool { return e.Ender })
	}
	m.entries[key] = &indexedContainer{
		Dimension: w.Self.Dimension,
		X:         pos[0],
		Y:         pos[1],
		Z:         pos[2],
		Type:      c.Type,
		Ender:     ender,
		Items:     items,
		UpdatedAt: time.Now().UnixNano(),
	}
	m.evictExcess()
	m.changedLocked()
}

func (m *ChestIndex) evictExcess() {
	for len(m.entries) > chestindexMaxEntries {
		var oldestKey string
		var oldestTime int64
		first := true
		for k, e := range m.entries {
			if first || e.UpdatedAt < oldestTime || (e.UpdatedAt == oldestTime && k < oldestKey) {
				oldestKey, oldestTime, first = k, e.UpdatedAt, false
			}
		}
		delete(m.entries, oldestKey)
	}
}

func (m *ChestIndex) loadLocked() {
	var f chestindexFile
	ok, err := fsutil.ReadJSON(m.path, &f)
	if err != nil {
		slog.Warn("chest index unreadable; not saving it this session", "err", err)
		m.path = "" // flushToDisk skips an empty path
		return
	}
	if !ok || f.Containers == nil {
		return
	}
	m.entries = f.Containers
	m.evictExcess()
}

func (m *ChestIndex) flushToDisk() error {
	m.mu.Lock()
	if m.path == "" || !m.dirty {
		m.mu.Unlock()
		return nil
	}
	path := m.path
	snap := make(map[string]*indexedContainer, len(m.entries))
	for k, e := range m.entries {
		items := make(map[string]int, len(e.Items))
		for iname, cnt := range e.Items {
			items[iname] = cnt
		}
		cp := *e
		cp.Items = items
		snap[k] = &cp
	}
	m.dirty = false
	m.mu.Unlock()

	if err := fsutil.WriteJSONAtomic(path, chestindexFile{Containers: snap}, 0o600); err != nil {
		m.mu.Lock()
		m.dirty = true // keep the changes so the next flush retries them
		m.mu.Unlock()
		return err // the debouncer logs it
	}
	return nil
}

func (m *ChestIndex) saveLocked() {
	if m.path == "" {
		return
	}
	if err := fsutil.WriteJSONAtomic(m.path, chestindexFile{Containers: m.entries}, 0o600); err != nil {
		slog.Warn("chest index save failed", "path", m.path, "err", err)
		return
	}
	m.dirty = false
}

// Forget drops the container at this position and saves, reporting whether it was indexed.
func (m *ChestIndex) Forget(dim, x, y, z int32) (bool, error) {
	key := chestindexKey(dim, x, y, z)
	m.mu.Lock()
	_, ok := m.entries[key]
	if ok {
		delete(m.entries, key)
		m.changedLocked()
	}
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, m.Flush()
}

// Search returns all indexed containers matching query (fuzzy/partial item name).
// If query is empty, all non-empty containers are returned. If dim is non-nil, results are filtered to *dim.
func (m *ChestIndex) Search(query string, dim *int32) []ChestMatch {
	q := strings.TrimSpace(query)
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []ChestMatch
	for _, e := range m.entries {
		if dim != nil && e.Dimension != *dim {
			continue
		}
		total := 0
		matchedItems := map[string]int{}
		for name, cnt := range e.Items {
			if cnt <= 0 {
				continue
			}
			if q == "" || matchItemName(name, q) {
				total += cnt
				matchedItems[name] = cnt
			}
		}
		if total > 0 {
			out = append(out, ChestMatch{
				Dimension: e.Dimension,
				X:         e.X,
				Y:         e.Y,
				Z:         e.Z,
				Type:      e.Type,
				Count:     total,
				Items:     matchedItems,
				UpdatedAt: e.UpdatedAt,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Dimension != out[j].Dimension {
			return out[i].Dimension < out[j].Dimension
		}
		if out[i].X != out[j].X {
			return out[i].X < out[j].X
		}
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		return out[i].Z < out[j].Z
	})
	return out
}

// matchItemName performs partial, multi-token, subsequence, and 1-edit typo matching on item names.
func matchItemName(itemName, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	full := strings.ToLower(itemName)
	short := strings.TrimPrefix(full, "minecraft:")
	qNorm := strings.ReplaceAll(strings.ReplaceAll(q, "-", "_"), " ", "_")

	if strings.Contains(full, q) || strings.Contains(full, qNorm) || strings.Contains(short, qNorm) {
		return true
	}

	// Multi-token match: every whitespace/underscore token in query must match a substring or 1-edit word.
	qTokens := strings.FieldsFunc(q, func(r rune) bool { return r == ' ' || r == '_' || r == '-' })
	nameWords := strings.FieldsFunc(short, func(r rune) bool { return r == '_' || r == ' ' || r == '-' })
	if len(qTokens) > 1 {
		for _, tok := range qTokens {
			if !tokenMatches(short, nameWords, tok) {
				return false
			}
		}
		return true
	}

	// Single-token fuzzy match: 1-edit typo against any word in item name, or ordered subsequence (>=3 chars).
	if len(qTokens) == 1 {
		tok := qTokens[0]
		if tokenMatches(short, nameWords, tok) {
			return true
		}
		if len(tok) >= 3 && isSubsequence(tok, strings.ReplaceAll(short, "_", "")) {
			return true
		}
	}
	return false
}

func tokenMatches(short string, words []string, tok string) bool {
	if strings.Contains(short, tok) {
		return true
	}
	if len(tok) >= 4 {
		for _, w := range words {
			if editDistanceAtMostOne(tok, w) {
				return true
			}
		}
	}
	return false
}

func isSubsequence(needle, haystack string) bool {
	ni := 0
	for hi := 0; hi < len(haystack) && ni < len(needle); hi++ {
		if haystack[hi] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func editDistanceAtMostOne(a, b string) bool {
	la, lb := len(a), len(b)
	if la-lb > 1 || lb-la > 1 {
		return false
	}
	i, j, diffs := 0, 0, 0
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		diffs++
		if diffs > 1 {
			return false
		}
		if la > lb {
			i++
		} else if lb > la {
			j++
		} else {
			i++
			j++
		}
	}
	if i < la || j < lb {
		diffs++
	}
	return diffs <= 1
}

func (m *ChestIndex) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say("Find: which item?")
	}
	if len(args) == 1 && strings.EqualFold(args[0], "clear") {
		m.mu.Lock()
		m.entries = map[string]*indexedContainer{}
		m.saveLocked()
		m.mu.Unlock()
		return ctx.Say("Chest index cleared.")
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	dim := w.Self.Dimension
	found := m.Search(raw, &dim)
	if len(found) == 0 {
		return ctx.Say(fmt.Sprintf("No containers with %q found.", raw))
	}

	type match struct {
		entry ChestMatch
		dist  float32
	}
	matches := make([]match, 0, len(found))
	totalItems := 0
	for _, e := range found {
		totalItems += e.Count
		center := mgl32.Vec3{float32(e.X) + 0.5, float32(e.Y) + 0.5, float32(e.Z) + 0.5}
		matches = append(matches, match{
			entry: e,
			dist:  w.Self.Pos.Sub(center).Len(),
		})
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		if matches[i].entry.X != matches[j].entry.X {
			return matches[i].entry.X < matches[j].entry.X
		}
		if matches[i].entry.Y != matches[j].entry.Y {
			return matches[i].entry.Y < matches[j].entry.Y
		}
		return matches[i].entry.Z < matches[j].entry.Z
	})
	totalContainers := len(matches)
	shown := matches
	if len(shown) > 5 {
		shown = shown[:5]
	}

	order := "nearest first"
	if len(shown) < totalContainers {
		order = fmt.Sprintf("the nearest %d", len(shown))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d %q in %s, %s:", totalItems, raw, Count(totalContainers, "container"), order)
	for _, r := range shown {
		fmt.Fprintf(&b, "\n  x%d at %d %d %d [%.1fm]", r.entry.Count, r.entry.X, r.entry.Y, r.entry.Z, r.dist)
	}
	return ctx.Say(b.String())
}
