package nav

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// PlayerEyeHeight is the standard Bedrock standing player eye offset above feet Y.
	PlayerEyeHeight float32 = 1.62

	// Dimension constants matching Bedrock protocol values.
	DimensionOverworld int32 = packet.DimensionOverworld
	DimensionNether    int32 = packet.DimensionNether
	DimensionEnd       int32 = packet.DimensionEnd

	maxSpeedSampleWindow = 2 * time.Second
)

var cardinals = [8]string{"S", "SW", "W", "NW", "N", "NE", "E", "SE"}

// DeathLocation stores the last observed death location for a session/world target.
type DeathLocation struct {
	X         float32   `json:"x"`
	Y         float32   `json:"y"`
	Z         float32   `json:"z"`
	Dimension int32     `json:"dimension"`
	Timestamp time.Time `json:"timestamp"`
	Valid     bool      `json:"valid"`
	KeptItems bool      `json:"kept_items,omitempty"` // the keepInventory game rule was on: nothing was dropped
}

// Snapshot is an immutable point-in-time view of tracked player navigation state.
type Snapshot struct {
	RuntimeEntityID uint64
	X               float32
	Y               float32
	Z               float32
	Yaw             float32
	Pitch           float32
	Heading         string
	Speed           float32
	Dimension       int32
	HasPosition     bool
	Predicted       bool
	LastDeath       DeathLocation
	UpdatedAt       time.Time
}

// Tracker maintains thread-safe per-session player navigation state.
// Create a fresh Tracker for each proxy session so state cannot leak across joins.
type Tracker struct {
	mu              sync.RWMutex
	runtimeEntityID uint64
	x, y, z         float32
	yaw, pitch      float32
	speed           float32
	dimension       int32
	hasPosition     bool
	predicted       bool
	dead            bool
	lastDeath       DeathLocation
	keepInventory   bool
	noticeOwed      bool // died this session, not alive again yet
	noticeDue       bool // alive again: TakeItemNotice has something to say
	updatedAt       time.Time
}

// NewTracker returns a clean session-scoped navigation tracker.
func NewTracker() *Tracker {
	return &Tracker{
		dimension: DimensionOverworld,
	}
}

// Snapshot returns a consistent copy of the current navigation state.
func (t *Tracker) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	heading := ""
	if t.hasPosition {
		heading = CardinalHeading(t.yaw)
	}
	return Snapshot{
		RuntimeEntityID: t.runtimeEntityID,
		X:               t.x,
		Y:               t.y,
		Z:               t.z,
		Yaw:             t.yaw,
		Pitch:           t.pitch,
		Heading:         heading,
		Speed:           t.speed,
		Dimension:       t.dimension,
		HasPosition:     t.hasPosition,
		Predicted:       t.predicted,
		LastDeath:       t.lastDeath,
		UpdatedAt:       t.updatedAt,
	}
}

// LastDeath returns the last recorded death location.
func (t *Tracker) LastDeath() DeathLocation {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.lastDeath
}

// SetLastDeath seeds a persisted last death location without marking the player dead in the current session.
func (t *Tracker) SetLastDeath(d DeathLocation) {
	if !d.Valid {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastDeath = d
}

// ObserveClientPacket updates tracked navigation state from a client-to-server packet.
func (t *Tracker) ObserveClientPacket(pk packet.Packet, now time.Time) {
	if pk == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		feetX := p.Position.X()
		feetY := p.Position.Y() - PlayerEyeHeight
		feetZ := p.Position.Z()
		t.updatePositionLocked(feetX, feetY, feetZ, now, false)
		t.yaw = p.Yaw
		t.pitch = p.Pitch
		t.predicted = true

	case *packet.MovePlayer:
		if t.runtimeEntityID != 0 && p.EntityRuntimeID != t.runtimeEntityID {
			return
		}
		if p.Mode == packet.MoveModeRotation && t.hasPosition {
			t.yaw = p.Yaw
			t.pitch = p.Pitch
			t.updatedAt = now
			return
		}
		resetSpeed := p.Mode == packet.MoveModeTeleport || p.Mode == packet.MoveModeReset
		t.updatePositionLocked(p.Position.X(), p.Position.Y()-PlayerEyeHeight, p.Position.Z(), now, resetSpeed)
		t.yaw = p.Yaw
		t.pitch = p.Pitch
		t.predicted = true
	}
}

// ObserveServerPacket updates tracked navigation state from a server-to-client packet.
func (t *Tracker) ObserveServerPacket(pk packet.Packet, now time.Time) {
	if pk == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	switch p := pk.(type) {
	case *packet.StartGame:
		t.runtimeEntityID = p.EntityRuntimeID
		t.x = p.PlayerPosition.X()
		t.y = p.PlayerPosition.Y()
		t.z = p.PlayerPosition.Z()
		t.yaw = p.Yaw
		t.pitch = p.Pitch
		t.dimension = p.Dimension
		t.hasPosition = true
		t.predicted = false
		t.speed = 0
		t.dead = false
		t.updatedAt = now
		t.observeRulesLocked(p.GameRules)

	case *packet.GameRulesChanged:
		t.observeRulesLocked(p.GameRules)

	case *packet.MovePlayer:
		if t.runtimeEntityID != 0 && p.EntityRuntimeID != t.runtimeEntityID {
			return
		}
		if p.Mode == packet.MoveModeRotation && t.hasPosition {
			t.yaw = p.Yaw
			t.pitch = p.Pitch
			t.updatedAt = now
			return
		}
		resetSpeed := p.Mode == packet.MoveModeTeleport || p.Mode == packet.MoveModeReset
		t.updatePositionLocked(p.Position.X(), p.Position.Y()-PlayerEyeHeight, p.Position.Z(), now, resetSpeed)
		t.yaw = p.Yaw
		t.pitch = p.Pitch
		t.predicted = false

	case *packet.CorrectPlayerMovePrediction:
		if p.PredictionType != packet.PredictionTypePlayer {
			return
		}
		t.updatePositionLocked(p.Position.X(), p.Position.Y()-PlayerEyeHeight, p.Position.Z(), now, true)
		t.predicted = false

	case *packet.ChangeDimension:
		if p.Respawn {
			t.recordDeathLocked(now)
			t.dead = false
		}
		t.dimension = p.Dimension
		t.x = p.Position.X()
		t.y = p.Position.Y()
		t.z = p.Position.Z()
		t.hasPosition = true
		t.predicted = false
		t.speed = 0
		t.updatedAt = now

	case *packet.DeathInfo:
		t.recordDeathLocked(now)

	case *packet.Respawn:
		if t.runtimeEntityID != 0 && p.EntityRuntimeID != 0 && p.EntityRuntimeID != t.runtimeEntityID {
			return
		}
		if p.State == packet.RespawnStateReadyToSpawn {
			t.x = p.Position.X()
			t.y = p.Position.Y()
			t.z = p.Position.Z()
			t.hasPosition = true
			t.predicted = false
			t.speed = 0
			t.dead = false
			t.updatedAt = now
		}

	case *packet.UpdateAttributes:
		if p.EntityRuntimeID != t.runtimeEntityID {
			return
		}
		for _, attr := range p.Attributes {
			if attr.Name == "minecraft:health" {
				if attr.Value <= 0 {
					t.recordDeathLocked(now)
				} else {
					t.dead = false
					t.noticeDue = t.noticeDue || t.noticeOwed
					t.noticeOwed = false
				}
			}
		}
	}
}

func (t *Tracker) recordDeathLocked(now time.Time) {
	if t.dead || !t.hasPosition {
		return
	}
	t.lastDeath = DeathLocation{
		X:         t.x,
		Y:         t.y,
		Z:         t.z,
		Dimension: t.dimension,
		Timestamp: now,
		Valid:     true,
		KeptItems: t.keepInventory,
	}
	t.dead = true
	t.noticeOwed = true
}

func (t *Tracker) updatePositionLocked(newX, newY, newZ float32, now time.Time, resetSpeed bool) {
	if resetSpeed || !t.hasPosition {
		t.speed = 0
	} else {
		dt := now.Sub(t.updatedAt)
		if dt > 0 && dt <= maxSpeedSampleWindow {
			dx := float64(newX - t.x)
			dz := float64(newZ - t.z)
			dist := math.Hypot(dx, dz)
			t.speed = float32(dist / dt.Seconds())
		} else if dt > maxSpeedSampleWindow {
			t.speed = 0
		}
	}
	t.x = newX
	t.y = newY
	t.z = newZ
	t.hasPosition = true
	t.updatedAt = now
}

// NormalizeYaw wraps any yaw angle in degrees into [0, 360).
func NormalizeYaw(yaw float32) float32 {
	if math.IsNaN(float64(yaw)) || math.IsInf(float64(yaw), 0) {
		return 0
	}
	y := math.Mod(float64(yaw), 360.0)
	if y < 0 {
		y += 360.0
	}
	if y >= 360.0 {
		y = 0
	}
	return float32(y)
}

// CardinalHeading converts Minecraft yaw degrees into an 8-way cardinal heading.
// Yaw 0 faces South (+Z), 90 West (-X), 180 North (-Z), 270 East (+X).
func CardinalHeading(yaw float32) string {
	y := float64(NormalizeYaw(yaw))
	idx := int(math.Floor((y+22.5)/45.0)) % 8
	return cardinals[idx]
}

// DimensionTag returns a short human-readable tag for a Bedrock dimension ID.
func DimensionTag(dim int32) string {
	switch dim {
	case DimensionOverworld:
		return "OW"
	case DimensionNether:
		return "Nether"
	case DimensionEnd:
		return "End"
	default:
		return fmt.Sprintf("Dim%d", dim)
	}
}

// ToNether converts Overworld X/Z coordinates to Nether X/Z using mathematical floor division by 8.
func ToNether(x, z float32) (int, int) {
	return int(math.Floor(float64(x) / 8.0)), int(math.Floor(float64(z) / 8.0))
}

// ToOverworld converts Nether X/Z coordinates to Overworld X/Z using mathematical floor scaling by 8.
func ToOverworld(x, z float32) (int, int) {
	return int(math.Floor(float64(x) * 8.0)), int(math.Floor(float64(z) * 8.0))
}

// ConvertCoords converts Overworld <-> Nether coordinates and returns ok=false for End or unknown dimensions.
func ConvertCoords(x, z float32, dim int32) (convX, convZ int, targetDim int32, ok bool) {
	switch dim {
	case DimensionOverworld:
		nx, nz := ToNether(x, z)
		return nx, nz, DimensionNether, true
	case DimensionNether:
		ox, oz := ToOverworld(x, z)
		return ox, oz, DimensionOverworld, true
	default:
		return 0, 0, dim, false
	}
}

// FormatHUD renders a compact actionbar string containing coordinates, heading,
// dimension, horizontal speed, measured latency, and optional waypoint guidance.
func (t *Tracker) FormatHUD(selected *Waypoint, latency time.Duration, hasLatency bool) string {
	snap := t.Snapshot()

	ping := ""
	if hasLatency && latency >= 0 {
		ping = fmt.Sprintf(" | %dms", latency.Round(time.Millisecond).Milliseconds())
	}

	dimTag := DimensionTag(snap.Dimension)
	if !snap.HasPosition {
		return fmt.Sprintf("XYZ: -- | %s%s", dimTag, ping)
	}

	bx := int(math.Floor(float64(snap.X)))
	by := int(math.Floor(float64(snap.Y)))
	bz := int(math.Floor(float64(snap.Z)))

	base := fmt.Sprintf("XYZ: %d, %d, %d | %s | %s | %.1f b/s%s",
		bx, by, bz, snap.Heading, dimTag, snap.Speed, ping)

	if selected == nil {
		return base
	}

	g := Guidance(snap.X, snap.Y, snap.Z, snap.Yaw, snap.Dimension, *selected)
	if g.SameDimension {
		return fmt.Sprintf("%s | %s: %dm %s (%s)",
			base, selected.Name, int(math.Round(float64(g.Distance))), g.Cardinal, g.Relative)
	}
	if g.HasConverted {
		return fmt.Sprintf("%s | %s [%s->%s ~%d, %d]",
			base, selected.Name, DimensionTag(selected.Dimension), dimTag, g.ConvertedX, g.ConvertedZ)
	}
	return base
}
