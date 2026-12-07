package xray

import "github.com/sandertv/gophertunnel/minecraft/protocol/packet"

const (
	// DaylightNoonTime is the Minecraft world tick representing bright noon sunlight.
	DaylightNoonTime int32 = 6000
	// NightVisionDuration is a negative Bedrock effect duration meaning non-expiring client-side.
	NightVisionDuration int32 = -1
)

// Visuals manages reversible client-only visual overrides independently of X-ray:
//   - Local Daylight (overrides SetTime to noon while recording newest upstream time)
//   - Clear Weather (overrides rain/thunder LevelEvents while recording newest upstream state)
//   - Client-Only Night Vision (synthesizes MobEffect Night Vision without clobbering genuine potions)
//
// Callers (such as proxy.session) should hold their session mutex around calls to Visuals.
type Visuals struct {
	daylight        bool
	hasUpstreamTime bool
	upstreamTime    int32

	clearWeather        bool
	upstreamRaining     bool
	upstreamRainData    int32
	upstreamThunder     bool
	upstreamThunderData int32

	nightVision     bool
	entityRuntimeID uint64
	hasGenuineNV    bool
	genuineNV       packet.MobEffect
}

// NewVisuals creates a Visuals state controller with all overrides disabled.
func NewVisuals() *Visuals {
	return &Visuals{}
}

// Daylight reports whether local daylight override is enabled.
func (v *Visuals) Daylight() bool { return v.daylight }

// ClearWeather reports whether local clear-weather override is enabled.
func (v *Visuals) ClearWeather() bool { return v.clearWeather }

// NightVision reports whether client-only night vision override is enabled.
func (v *Visuals) NightVision() bool { return v.nightVision }

// HasGenuineNightVision reports whether upstream currently has an active genuine Night Vision effect.
func (v *Visuals) HasGenuineNightVision() bool { return v.hasGenuineNV }

// SetEntityRuntimeID records the local player's entity runtime ID for scoping MobEffect tracking.
func (v *Visuals) SetEntityRuntimeID(id uint64) {
	if id != 0 {
		v.entityRuntimeID = id
	}
}

// ObserveStartGame seeds initial world time, weather, and player entity runtime ID from StartGame.
func (v *Visuals) ObserveStartGame(sg *packet.StartGame) {
	if sg == nil {
		return
	}
	v.hasUpstreamTime = true
	v.upstreamTime = int32(sg.Time)

	if sg.RainLevel > 0 {
		v.upstreamRaining = true
		v.upstreamRainData = int32(sg.RainLevel * 65535)
	} else {
		v.upstreamRaining = false
		v.upstreamRainData = 0
	}
	if sg.LightningLevel > 0 {
		v.upstreamThunder = true
		v.upstreamThunderData = int32(sg.LightningLevel * 65535)
	} else {
		v.upstreamThunder = false
		v.upstreamThunderData = 0
	}
	if sg.EntityRuntimeID != 0 {
		v.entityRuntimeID = sg.EntityRuntimeID
	}
}

// FilterServerPacket inspects an upstream server-to-client packet, records authoritative state,
// and returns (replacementOrOriginal, drop). When drop is true, callers must not forward the packet.
func (v *Visuals) FilterServerPacket(pk packet.Packet) (out packet.Packet, drop bool) {
	switch p := pk.(type) {
	case *packet.StartGame:
		v.ObserveStartGame(p)
		return pk, false

	case *packet.SetTime:
		v.hasUpstreamTime = true
		v.upstreamTime = p.Time
		if v.daylight {
			return nil, true
		}
		return pk, false

	case *packet.LevelEvent:
		switch p.EventType {
		case packet.LevelEventStartRaining:
			v.upstreamRaining = true
			v.upstreamRainData = p.EventData
			if v.clearWeather {
				return nil, true
			}
		case packet.LevelEventStopRaining:
			v.upstreamRaining = false
			v.upstreamRainData = p.EventData
			if v.clearWeather {
				return nil, true
			}
		case packet.LevelEventStartThunderstorm:
			v.upstreamThunder = true
			v.upstreamThunderData = p.EventData
			if v.clearWeather {
				return nil, true
			}
		case packet.LevelEventStopThunderstorm:
			v.upstreamThunder = false
			v.upstreamThunderData = p.EventData
			if v.clearWeather {
				return nil, true
			}
		}
		return pk, false

	case *packet.MobEffect:
		if p.EffectType != packet.EffectNightVision {
			return pk, false
		}
		if v.entityRuntimeID != 0 && p.EntityRuntimeID != v.entityRuntimeID {
			return pk, false
		}
		switch p.Operation {
		case packet.MobEffectAdd, packet.MobEffectModify:
			v.hasGenuineNV = true
			v.genuineNV = *p
			return pk, false
		case packet.MobEffectRemove:
			v.hasGenuineNV = false
			v.genuineNV = packet.MobEffect{}
			if v.nightVision {
				eid := p.EntityRuntimeID
				if eid == 0 {
					eid = v.entityRuntimeID
				}
				return syntheticNightVisionAdd(eid), false
			}
			return pk, false
		}
		return pk, false

	default:
		return pk, false
	}
}

// SetDaylight toggles local noon daylight. Returns packets to write to the client.
func (v *Visuals) SetDaylight(enabled bool) []packet.Packet {
	if v.daylight == enabled {
		return nil
	}
	v.daylight = enabled
	if enabled {
		return []packet.Packet{&packet.SetTime{Time: DaylightNoonTime}}
	}
	if !v.hasUpstreamTime {
		return nil
	}
	return []packet.Packet{&packet.SetTime{Time: v.upstreamTime}}
}

// SetClearWeather toggles client-side clear skies. Returns packets to write to the client.
func (v *Visuals) SetClearWeather(enabled bool) []packet.Packet {
	if v.clearWeather == enabled {
		return nil
	}
	v.clearWeather = enabled
	if enabled {
		return []packet.Packet{
			&packet.LevelEvent{EventType: packet.LevelEventStopRaining},
			&packet.LevelEvent{EventType: packet.LevelEventStopThunderstorm},
		}
	}
	var restore []packet.Packet
	if v.upstreamRaining {
		restore = append(restore, &packet.LevelEvent{
			EventType: packet.LevelEventStartRaining,
			EventData: v.upstreamRainData,
		})
	}
	if v.upstreamThunder {
		restore = append(restore, &packet.LevelEvent{
			EventType: packet.LevelEventStartThunderstorm,
			EventData: v.upstreamThunderData,
		})
	}
	return restore
}

// SetNightVision toggles client-only Night Vision while preserving any genuine upstream Night Vision effect.
// Returns packets to write to the client.
func (v *Visuals) SetNightVision(enabled bool, entityRuntimeID uint64) []packet.Packet {
	if entityRuntimeID != 0 {
		v.entityRuntimeID = entityRuntimeID
	} else {
		entityRuntimeID = v.entityRuntimeID
	}
	if v.nightVision == enabled {
		return nil
	}
	v.nightVision = enabled
	if enabled {
		if v.hasGenuineNV {
			return nil
		}
		return []packet.Packet{syntheticNightVisionAdd(entityRuntimeID)}
	}
	if v.hasGenuineNV {
		restored := v.genuineNV
		restored.Operation = packet.MobEffectAdd
		if restored.EntityRuntimeID == 0 {
			restored.EntityRuntimeID = entityRuntimeID
		}
		return []packet.Packet{&restored}
	}
	return []packet.Packet{
		&packet.MobEffect{
			EntityRuntimeID: entityRuntimeID,
			Operation:       packet.MobEffectRemove,
			EffectType:      packet.EffectNightVision,
		},
	}
}

// ResetAll disables all active visual overrides and returns the ordered restoration packets.
func (v *Visuals) ResetAll(entityRuntimeID uint64) []packet.Packet {
	var out []packet.Packet
	out = append(out, v.SetDaylight(false)...)
	out = append(out, v.SetClearWeather(false)...)
	out = append(out, v.SetNightVision(false, entityRuntimeID)...)
	return out
}

func syntheticNightVisionAdd(entityRuntimeID uint64) *packet.MobEffect {
	return &packet.MobEffect{
		EntityRuntimeID: entityRuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectNightVision,
		Amplifier:       0,
		Particles:       false,
		Duration:        NightVisionDuration,
		Ambient:         true,
	}
}
