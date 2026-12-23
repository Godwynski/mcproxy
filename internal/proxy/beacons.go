package proxy

import (
	"fmt"
	"image/color"
	"math"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// High private NetworkID namespace ("WP") so waypoint beacons never collide with
	// server shapes, X-ray outlines (0x5852-0x5854), or ESP (0x4553/0x4557).
	beaconShapeNamespace uint64  = 0x5750 << 48
	beaconClampDist      float64 = 64.0
	beaconRenderDist     float32 = 96.0
	// Label scale per block of distance, so a label is as easy to read at 64 blocks as at 10.
	beaconLabelScale    float32 = 0.17
	beaconSelectedScale float32 = 0.22
	beaconMinScale      float32 = 1
	beaconMoveThreshold float32 = 4.0
	beaconMinInterval           = time.Second
)

var (
	beaconColorDefault  = color.RGBA{R: 80, G: 230, B: 255, A: 255}
	beaconColorSelected = color.RGBA{R: 255, G: 215, B: 0, A: 255}
	beaconColorDeath    = color.RGBA{R: 255, G: 75, B: 75, A: 255}
	beaconBgColor       = color.RGBA{R: 0, G: 0, B: 0, A: 190}
)

type beaconTarget struct {
	key  string
	name string
	x    float32
	y    float32
	z    float32
	col  color.RGBA
}

type beaconSig struct {
	dim  int32
	text string
	pos  mgl32.Vec3
	col  color.RGBA
	size float32
}

type beaconEntry struct {
	id  uint64
	sig beaconSig
}

// beaconTracker manages incremental PrimitiveShapes TextShape updates for waypoint and death beacons.
type beaconTracker struct {
	nextSeq uint64
	active  map[string]beaconEntry
}

func newBeaconTracker() *beaconTracker {
	return &beaconTracker{
		active: make(map[string]beaconEntry),
	}
}

func (b *beaconTracker) allocID() uint64 {
	b.nextSeq++
	return beaconShapeNamespace | (b.nextSeq & 0x0000FFFFFFFFFFFF)
}

// Clear returns LastShape removal packets for all currently drawn beacons and resets tracker state.
func (b *beaconTracker) Clear() []packet.Packet {
	if len(b.active) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(b.active))
	for _, e := range b.active {
		removals = append(removals, protocol.PrimitiveShape{
			NetworkID:      e.id,
			ExtraShapeData: &protocol.LastShape{},
		})
	}
	clear(b.active)
	return []packet.Packet{&packet.PrimitiveShapes{Shapes: removals}}
}

// Sync computes incremental PrimitiveShapes updates for targets relative to the player's position.
func (b *beaconTracker) Sync(dim int32, px, py, pz float32, targets []beaconTarget) []packet.Packet {
	desired := make(map[string]beaconSig, len(targets))
	for _, t := range targets {
		dx := float64(t.x - px)
		dy := float64(t.y - py)
		dz := float64(t.z - pz)
		dist := math.Sqrt(dx*dx + dy*dy + dz*dz)

		pos := mgl32.Vec3{t.x, t.y, t.z}
		if dist > beaconClampDist {
			scale := beaconClampDist / dist
			pos = mgl32.Vec3{
				px + float32(dx*scale),
				py + float32(dy*scale),
				pz + float32(dz*scale),
			}
		}
		text := fmt.Sprintf("%s %dm", t.name, int(math.Round(dist)))
		perBlock := beaconLabelScale
		if t.col == beaconColorSelected {
			perBlock = beaconSelectedScale
		}
		size := max(beaconMinScale, perBlock*float32(min(math.Round(dist), beaconClampDist)))
		desired[t.key] = beaconSig{dim: dim, text: text, pos: pos, col: t.col, size: size}
	}

	var delta []protocol.PrimitiveShape
	for key, e := range b.active {
		if _, keep := desired[key]; !keep {
			delta = append(delta, protocol.PrimitiveShape{
				NetworkID:      e.id,
				ExtraShapeData: &protocol.LastShape{},
			})
			delete(b.active, key)
		}
	}
	for key, sig := range desired {
		e, exists := b.active[key]
		if exists && e.sig == sig {
			continue
		}
		id := e.id
		if !exists {
			id = b.allocID()
		}
		b.active[key] = beaconEntry{id: id, sig: sig}
		delta = append(delta, protocol.PrimitiveShape{
			NetworkID:         id,
			DimensionID:       protocol.Option(sig.dim),
			Type:              protocol.Option(protocol.PrimitiveShapeText),
			Location:          protocol.Option(sig.pos),
			Scale:             protocol.Option(sig.size),
			MaxRenderDistance: protocol.Option(beaconRenderDist),
			Colour:            protocol.Option(sig.col),
			ExtraShapeData: &protocol.TextShape{
				Text:             sig.text,
				UseRotation:      false,
				BackgroundColour: protocol.Option(beaconBgColor),
				DepthTest:        false,
				ShowBackface:     true,
				ShowBackfaceText: true,
			},
		})
	}
	if len(delta) == 0 {
		return nil
	}
	return []packet.Packet{&packet.PrimitiveShapes{Shapes: delta}}
}

func (s *session) syncBeaconsLocked() error {
	if !s.beaconsEnabled || !s.privateAllowed || s.client == nil || s.nav == nil {
		return nil
	}
	snap := s.nav.Snapshot()
	if !snap.HasPosition {
		return nil
	}
	if s.beacons == nil {
		s.beacons = newBeaconTracker()
	}

	var targets []beaconTarget
	if s.waypoints != nil && s.target.ID != "" {
		for _, wp := range s.waypoints.ListInDimension(s.target.ID, snap.Dimension) {
			col := beaconColorDefault
			if s.selectedWP != nil && (s.selectedWP.ID == wp.ID || s.selectedWP.Name == wp.Name) {
				col = beaconColorSelected
			}
			targets = append(targets, beaconTarget{
				key:  "wp:" + wp.ID,
				name: wp.Name,
				x:    wp.X,
				y:    wp.Y,
				z:    wp.Z,
				col:  col,
			})
		}
	}
	if snap.LastDeath.Valid && snap.LastDeath.Dimension == snap.Dimension {
		targets = append(targets, beaconTarget{
			key:  "death",
			name: "Death",
			x:    snap.LastDeath.X,
			y:    snap.LastDeath.Y,
			z:    snap.LastDeath.Z,
			col:  beaconColorDeath,
		})
	}

	pks := s.beacons.Sync(snap.Dimension, snap.X, snap.Y, snap.Z, targets)
	s.lastBeaconPos = [3]float32{snap.X, snap.Y, snap.Z}
	s.hasBeaconPos = true
	s.lastBeaconSync = time.Now()
	for _, pk := range pks {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) clearBeaconsLocked() error {
	s.hasBeaconPos = false
	if s.beacons == nil || s.client == nil {
		return nil
	}
	for _, pk := range s.beacons.Clear() {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

// beaconNeedsMoveSync reports whether the player moved more than beaconMoveThreshold blocks
// since the last beacon sync.
func beaconNeedsMoveSync(x1, y1, z1, x2, y2, z2 float32) bool {
	dx, dy, dz := float64(x1-x2), float64(y1-y2), float64(z1-z2)
	return math.Sqrt(dx*dx+dy*dy+dz*dz) > float64(beaconMoveThreshold)
}
