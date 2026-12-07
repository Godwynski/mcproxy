package nav

import (
	"math"
	"strings"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// DefaultMaxEntities is the default upper bound on tracked entities in an EntityIndex.
const DefaultMaxEntities = 512

// EntityKind classifies tracked entities for proximity queries.
type EntityKind uint8

const (
	EntityKindOther EntityKind = iota
	EntityKindHostile
	EntityKindItem
)

// TrackedEntity stores the latest observed state of a single entity.
type TrackedEntity struct {
	UniqueID  int64
	RuntimeID uint64
	Type      string
	Kind      EntityKind
	X         float32
	Y         float32
	Z         float32
	ItemID    int32
	ItemCount uint16
	UpdatedAt time.Time
}

// NearbyEntity represents an entity matched by a radius query along with its 3D distance.
type NearbyEntity struct {
	UniqueID  int64
	RuntimeID uint64
	Type      string
	Kind      EntityKind
	X         float32
	Y         float32
	Z         float32
	Distance  float32
	ItemID    int32
	ItemCount uint16
}

var hostileEntityTypes = map[string]struct{}{
	"blaze":              {},
	"bogged":             {},
	"breeze":             {},
	"cave_spider":        {},
	"creaking":           {},
	"creeper":            {},
	"drowned":            {},
	"elder_guardian":     {},
	"ender_dragon":       {},
	"enderman":           {},
	"endermite":          {},
	"evocation_illager":  {},
	"ghast":              {},
	"guardian":           {},
	"hoglin":             {},
	"husk":               {},
	"magma_cube":         {},
	"phantom":            {},
	"piglin_brute":       {},
	"pillager":           {},
	"ravager":            {},
	"shulker":            {},
	"silverfish":         {},
	"skeleton":           {},
	"slime":              {},
	"spider":             {},
	"stray":              {},
	"vex":                {},
	"vindicator":         {},
	"warden":             {},
	"witch":              {},
	"wither":             {},
	"wither_skeleton":    {},
	"zoglin":             {},
	"zombie":             {},
	"zombie_villager":    {},
	"zombie_villager_v2": {},
}

// IsHostileEntityType reports whether entityType is a known vanilla Bedrock hostile mob.
func IsHostileEntityType(entityType string) bool {
	s := strings.ToLower(strings.TrimSpace(entityType))
	s = strings.TrimPrefix(s, "minecraft:")
	_, ok := hostileEntityTypes[s]
	return ok
}

type entityNode struct {
	entity TrackedEntity
	prev   *entityNode
	next   *entityNode
}

// EntityIndex tracks recently observed actors and dropped items within a strict memory cap.
// When capacity is reached, the least-recently-updated entry is evicted in O(1).
type EntityIndex struct {
	mu         sync.RWMutex
	maxEntries int
	byRuntime  map[uint64]*entityNode
	byUnique   map[int64]uint64
	head       *entityNode // most recently updated
	tail       *entityNode // least recently updated (eviction candidate)
}

// NewEntityIndex creates a bounded EntityIndex (defaults to DefaultMaxEntities if maxEntries <= 0).
func NewEntityIndex(maxEntries int) *EntityIndex {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntities
	}
	return &EntityIndex{
		maxEntries: maxEntries,
		byRuntime:  make(map[uint64]*entityNode, min(maxEntries, 64)),
		byUnique:   make(map[int64]uint64, min(maxEntries, 64)),
	}
}

// MaxEntries returns the configured capacity bound of the index.
func (idx *EntityIndex) MaxEntries() int {
	return idx.maxEntries
}

// Len returns the number of entities currently tracked.
func (idx *EntityIndex) Len() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.byRuntime)
}

// Clear removes all tracked entities from the index.
func (idx *EntityIndex) Clear() {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.clearLocked()
}

func (idx *EntityIndex) clearLocked() {
	clear(idx.byRuntime)
	clear(idx.byUnique)
	idx.head = nil
	idx.tail = nil
}

// Get looks up a tracked entity by its runtime entity ID.
func (idx *EntityIndex) Get(runtimeID uint64) (TrackedEntity, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	n, ok := idx.byRuntime[runtimeID]
	if !ok {
		return TrackedEntity{}, false
	}
	return n.entity, true
}

// ObserveServerPacket updates the bounded entity index from server-to-client entity packets.
func (idx *EntityIndex) ObserveServerPacket(pk packet.Packet, now time.Time) {
	if pk == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()

	switch p := pk.(type) {
	case *packet.AddActor:
		kind := EntityKindOther
		if IsHostileEntityType(p.EntityType) {
			kind = EntityKindHostile
		}
		idx.upsertLocked(TrackedEntity{
			UniqueID:  p.EntityUniqueID,
			RuntimeID: p.EntityRuntimeID,
			Type:      p.EntityType,
			Kind:      kind,
			X:         p.Position.X(),
			Y:         p.Position.Y(),
			Z:         p.Position.Z(),
			UpdatedAt: now,
		})

	case *packet.AddItemActor:
		idx.upsertLocked(TrackedEntity{
			UniqueID:  p.EntityUniqueID,
			RuntimeID: p.EntityRuntimeID,
			Type:      "minecraft:item",
			Kind:      EntityKindItem,
			X:         p.Position.X(),
			Y:         p.Position.Y(),
			Z:         p.Position.Z(),
			ItemID:    p.Item.Stack.NetworkID,
			ItemCount: p.Item.Stack.Count,
			UpdatedAt: now,
		})

	case *packet.MoveActorAbsolute:
		n, ok := idx.byRuntime[p.EntityRuntimeID]
		if !ok {
			return
		}
		n.entity.X = p.Position.X()
		n.entity.Y = p.Position.Y()
		n.entity.Z = p.Position.Z()
		n.entity.UpdatedAt = now
		idx.moveToFrontLocked(n)

	case *packet.MoveActorDelta:
		n, ok := idx.byRuntime[p.EntityRuntimeID]
		if !ok {
			return
		}
		if x, hasX := p.PositionX.Value(); hasX {
			n.entity.X = x
		}
		if y, hasY := p.PositionY.Value(); hasY {
			n.entity.Y = y
		}
		if z, hasZ := p.PositionZ.Value(); hasZ {
			n.entity.Z = z
		}
		n.entity.UpdatedAt = now
		idx.moveToFrontLocked(n)

	case *packet.RemoveActor:
		if rtID, ok := idx.byUnique[p.EntityUniqueID]; ok {
			if n, exists := idx.byRuntime[rtID]; exists {
				idx.removeNodeLocked(n)
			}
			delete(idx.byUnique, p.EntityUniqueID)
		}

	case *packet.ChangeDimension:
		idx.clearLocked()
	}
}

func (idx *EntityIndex) upsertLocked(e TrackedEntity) {
	if existing, ok := idx.byRuntime[e.RuntimeID]; ok {
		if existing.entity.UniqueID != e.UniqueID {
			if mappedRT, exists := idx.byUnique[existing.entity.UniqueID]; exists && mappedRT == e.RuntimeID {
				delete(idx.byUnique, existing.entity.UniqueID)
			}
		}
		existing.entity = e
		idx.byUnique[e.UniqueID] = e.RuntimeID
		idx.moveToFrontLocked(existing)
		return
	}

	// If another runtime entry held this UniqueID, remove the stale mapping first.
	if oldRT, ok := idx.byUnique[e.UniqueID]; ok {
		if oldNode, exists := idx.byRuntime[oldRT]; exists {
			idx.removeNodeLocked(oldNode)
		}
	}

	if len(idx.byRuntime) >= idx.maxEntries && idx.tail != nil {
		idx.removeNodeLocked(idx.tail)
	}

	n := &entityNode{entity: e}
	idx.pushFrontLocked(n)
	idx.byRuntime[e.RuntimeID] = n
	idx.byUnique[e.UniqueID] = e.RuntimeID
}

func (idx *EntityIndex) pushFrontLocked(n *entityNode) {
	n.prev = nil
	n.next = idx.head
	if idx.head != nil {
		idx.head.prev = n
	} else {
		idx.tail = n
	}
	idx.head = n
}

func (idx *EntityIndex) moveToFrontLocked(n *entityNode) {
	if idx.head == n {
		return
	}
	idx.unlinkLocked(n)
	idx.pushFrontLocked(n)
}

func (idx *EntityIndex) unlinkLocked(n *entityNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		idx.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		idx.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (idx *EntityIndex) removeNodeLocked(n *entityNode) {
	idx.unlinkLocked(n)
	delete(idx.byRuntime, n.entity.RuntimeID)
	if mappedRT, ok := idx.byUnique[n.entity.UniqueID]; ok && mappedRT == n.entity.RuntimeID {
		delete(idx.byUnique, n.entity.UniqueID)
	}
}

// NearbyHostiles returns the number of hostile mobs within maxRadius of (x, y, z)
// and the nearest hostile mob (or nil if none are in range).
func (idx *EntityIndex) NearbyHostiles(x, y, z, maxRadius float32) (int, *NearbyEntity) {
	return idx.nearbyByKind(EntityKindHostile, x, y, z, maxRadius)
}

// NearbyItems returns the number of dropped items within maxRadius of (x, y, z)
// and the nearest dropped item (or nil if none are in range).
func (idx *EntityIndex) NearbyItems(x, y, z, maxRadius float32) (int, *NearbyEntity) {
	return idx.nearbyByKind(EntityKindItem, x, y, z, maxRadius)
}

func (idx *EntityIndex) nearbyByKind(kind EntityKind, x, y, z, maxRadius float32) (int, *NearbyEntity) {
	r := float64(maxRadius)
	if r < 0 || math.IsNaN(r) || math.IsInf(r, 0) {
		return 0, nil
	}
	maxDistSq := r * r

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	count := 0
	bestDistSq := math.Inf(1)
	var best TrackedEntity
	found := false

	for n := idx.head; n != nil; n = n.next {
		if n.entity.Kind != kind {
			continue
		}
		dx := float64(n.entity.X - x)
		dy := float64(n.entity.Y - y)
		dz := float64(n.entity.Z - z)
		distSq := dx*dx + dy*dy + dz*dz
		if distSq > maxDistSq {
			continue
		}
		count++
		if !found || distSq < bestDistSq {
			found = true
			bestDistSq = distSq
			best = n.entity
		}
	}

	if !found {
		return 0, nil
	}
	return count, &NearbyEntity{
		UniqueID:  best.UniqueID,
		RuntimeID: best.RuntimeID,
		Type:      best.Type,
		Kind:      best.Kind,
		X:         best.X,
		Y:         best.Y,
		Z:         best.Z,
		Distance:  float32(math.Sqrt(bestDistSq)),
		ItemID:    best.ItemID,
		ItemCount: best.ItemCount,
	}
}
