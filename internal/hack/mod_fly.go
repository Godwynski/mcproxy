package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Fly grants client-side flight abilities and custom fly speed.
type Fly struct {
	*Base
	speed *FloatSetting

	lastServer *packet.UpdateAbilities
	lastSpeed  float32
}

func init() { Register(func() Module { return NewFly() }) }

// NewFly returns a disabled Fly module.
func NewFly() *Fly {
	b := NewBase("fly", "Fly", CatMovement, "Fly on your screen. Realms and current servers pull you back; for real flight use Elytra.")
	return &Fly{
		Base:  b,
		speed: b.Float("speed", "Fly speed", 0.05, 0.01, 0.5, 0.01),
	}
}

func flyCloneAbilities(src *packet.UpdateAbilities) *packet.UpdateAbilities {
	cp := *src
	cp.AbilityData.Layers = append([]protocol.AbilityLayer(nil), src.AbilityData.Layers...)
	return &cp
}

// flyDefaultAbilities is a normal survival member's abilities, used when the server has not
// sent any yet. The base layer must define every ability (mask AbilityCount-1): an ability
// left out of the mask, such as walk speed, is treated as zero by the client.
func flyDefaultAbilities(w *World) *packet.UpdateAbilities {
	if w.Abilities != nil {
		return flyCloneAbilities(w.Abilities)
	}
	const survival = protocol.AbilityBuild | protocol.AbilityMine | protocol.AbilityDoorsAndSwitches |
		protocol.AbilityOpenContainers | protocol.AbilityAttackPlayers | protocol.AbilityAttackMobs
	return &packet.UpdateAbilities{
		AbilityData: protocol.AbilityData{
			EntityUniqueID:    w.Self.UniqueID,
			PlayerPermissions: 1, // member
			Layers: []protocol.AbilityLayer{{
				Type:             protocol.AbilityLayerTypeBase,
				Abilities:        protocol.AbilityCount - 1,
				Values:           survival,
				FlySpeed:         protocol.AbilityBaseFlySpeed,
				VerticalFlySpeed: protocol.AbilityBaseVerticalFlySpeed,
				WalkSpeed:        protocol.AbilityBaseWalkSpeed,
			}},
		},
	}
}

func flyApply(data *protocol.AbilityData, speed float32) {
	const flyBits = protocol.AbilityMayFly | protocol.AbilityFlying
	for i := range data.Layers {
		if data.Layers[i].Type == protocol.AbilityLayerTypeBase {
			data.Layers[i].Abilities |= flyBits
			data.Layers[i].Values |= flyBits
			data.Layers[i].FlySpeed = speed
			return
		}
	}
	data.Layers = append(data.Layers, protocol.AbilityLayer{
		Type:             protocol.AbilityLayerTypeBase,
		Abilities:        flyBits,
		Values:           flyBits,
		FlySpeed:         speed,
		VerticalFlySpeed: protocol.AbilityBaseVerticalFlySpeed,
		WalkSpeed:        protocol.AbilityBaseWalkSpeed,
	})
}

func (m *Fly) baseAbilities(w *World) *packet.UpdateAbilities {
	if m.lastServer != nil {
		return flyCloneAbilities(m.lastServer)
	}
	return flyDefaultAbilities(w)
}

func (m *Fly) OnEnable(ctx Ctx, w *World) error {
	spd := float32(m.speed.Value)
	m.lastSpeed = spd
	out := m.baseAbilities(w)
	flyApply(&out.AbilityData, spd)
	return ctx.SendToClient(out)
}

func (m *Fly) OnDisable(ctx Ctx, w *World) error {
	return ctx.SendToClient(m.baseAbilities(w))
}

func (m *Fly) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.UpdateAbilities)
	if !ok || p.AbilityData.EntityUniqueID != w.Self.UniqueID {
		return pk, false
	}
	m.lastServer = flyCloneAbilities(p)
	out := flyCloneAbilities(p)
	spd := float32(m.speed.Value)
	m.lastSpeed = spd
	flyApply(&out.AbilityData, spd)
	return out, false
}

func (m *Fly) OnTick(ctx Ctx, w *World) error {
	spd := float32(m.speed.Value)
	if spd == m.lastSpeed {
		return nil
	}
	m.lastSpeed = spd
	out := m.baseAbilities(w)
	flyApply(&out.AbilityData, spd)
	return ctx.SendToClient(out)
}
