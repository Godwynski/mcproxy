package hack

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// velTracker estimates each entity's motion per tick from server packets: the spawn and motion
// packets carry it, and position updates give it as the step since the last one.
type velTracker struct {
	vel  map[uint64]mgl32.Vec3
	prev map[uint64]mgl32.Vec3
}

func (t *velTracker) reset() {
	clear(t.vel)
	clear(t.prev)
}

func (t *velTracker) moved(id uint64, pos mgl32.Vec3) {
	if prev, ok := t.prev[id]; ok {
		if d := pos.Sub(prev); d.LenSqr() > 1e-6 {
			t.vel[id] = d
		}
	}
	t.prev[id] = pos
}

// observe updates the estimate from one server packet.
func (t *velTracker) observe(w *World, pk packet.Packet) {
	if t.vel == nil {
		t.vel, t.prev = map[uint64]mgl32.Vec3{}, map[uint64]mgl32.Vec3{}
	}
	switch p := pk.(type) {
	case *packet.AddActor:
		t.vel[p.EntityRuntimeID] = p.Velocity
		t.prev[p.EntityRuntimeID] = p.Position
	case *packet.SetActorMotion:
		t.vel[p.EntityRuntimeID] = p.Velocity
	case *packet.MoveActorAbsolute:
		t.moved(p.EntityRuntimeID, p.Position)
	case *packet.MoveActorDelta:
		if e, ok := w.Entities[p.EntityRuntimeID]; ok {
			pos := e.Pos
			if v, has := p.PositionX.Value(); has {
				pos[0] = v
			}
			if v, has := p.PositionY.Value(); has {
				pos[1] = v
			}
			if v, has := p.PositionZ.Value(); has {
				pos[2] = v
			}
			t.moved(p.EntityRuntimeID, pos)
		}
	case *packet.RemoveActor:
		if rt, ok := w.byUnique[p.EntityUniqueID]; ok {
			delete(t.vel, rt)
			delete(t.prev, rt)
		}
	case *packet.ChangeDimension, *packet.Respawn:
		t.reset()
	}
}

// prune drops entries for entities the world no longer tracks.
func (t *velTracker) prune(w *World) {
	for id := range t.vel {
		if _, ok := w.Entities[id]; !ok {
			delete(t.vel, id)
			delete(t.prev, id)
		}
	}
}
