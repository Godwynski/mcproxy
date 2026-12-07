package hack

import (
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// DangerAlert warns via actionbar and sound when a creeper, warden, or player comes too close.
type DangerAlert struct {
	*Base
	radius   *IntSetting
	creepers *BoolSetting
	wardens  *BoolSetting
	players  *BoolSetting
	sound    *BoolSetting

	alerted map[uint64]bool
}

func init() { Register(func() Module { return NewDangerAlert() }) }

// NewDangerAlert returns a disabled DangerAlert module.
func NewDangerAlert() *DangerAlert {
	b := NewBase("dangeralert", "DangerAlert", CatOther, "Alerts via actionbar and sound when creepers, wardens, or players come near.")
	return &DangerAlert{
		Base:     b,
		radius:   b.Int("radius", "Radius", 12, 4, 64),
		creepers: b.Bool("creepers", "Creepers", true),
		wardens:  b.Bool("wardens", "Wardens", true),
		players:  b.Bool("players", "Players", false),
		sound:    b.Bool("sound", "Sound", true),
		alerted:  map[uint64]bool{},
	}
}

func (m *DangerAlert) OnEnable(Ctx, *World) error {
	clear(m.alerted)
	return nil
}

func (m *DangerAlert) OnDisable(Ctx, *World) error {
	clear(m.alerted)
	return nil
}

func (m *DangerAlert) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.alerted)
	}
	return pk, false
}

func (m *DangerAlert) matches(e *Entity) bool {
	if e.IsPlayer {
		return m.players.Value
	}
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "creeper":
		return m.creepers.Value
	case "warden":
		return m.wardens.Value
	default:
		return false
	}
}

func dangerLabel(e *Entity) string {
	if e.IsPlayer {
		if e.Name != "" {
			return e.Name
		}
		return "Player"
	}
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "creeper":
		return "Creeper"
	case "warden":
		return "Warden"
	default:
		return strings.TrimPrefix(e.Type, "minecraft:")
	}
}

func (m *DangerAlert) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		return nil
	}
	r := float32(m.radius.Value)
	clearDist := r + 2

	for id := range m.alerted {
		e, ok := w.Entities[id]
		if !ok || !m.matches(e) || w.DistanceToBox(e) > clearDist {
			delete(m.alerted, id)
		}
	}

	nearby := w.Nearby(r, m.matches)
	var parts []string
	for _, e := range nearby {
		if m.alerted[e.RuntimeID] {
			continue
		}
		m.alerted[e.RuntimeID] = true
		parts = append(parts, fmt.Sprintf("%s (%.1fm)", dangerLabel(e), w.DistanceToBox(e)))
	}
	if len(parts) == 0 {
		return nil
	}

	if err := ctx.SendToClient(&packet.SetTitle{
		ActionType:      packet.TitleActionSetActionBar,
		Text:            "§c! " + strings.Join(parts, ", ") + " !",
		FadeInDuration:  0,
		RemainDuration:  40,
		FadeOutDuration: 10,
	}); err != nil {
		return err
	}

	if m.sound.Value {
		return ctx.SendToClient(&packet.PlaySound{
			SoundName:                "note.pling",
			Position:                 w.Self.Pos,
			Volume:                   1.0,
			Pitch:                    1.2,
			LoopCount:                -1,
			BypassListenerRangeCheck: true,
		})
	}
	return nil
}
