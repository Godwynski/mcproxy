package hack

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Freecam detaches the camera from the player. The client is put in spectator mode locally
// (flying, no-clip) while every PlayerAuthInput sent to the server is rewritten to the
// position where Freecam was enabled, so the server and other players see you standing
// still. Turning it off teleports the client back and restores its game mode and abilities.
type Freecam struct {
	*Base
	speed *FloatSetting

	frozen     mgl32.Vec3
	yaw, pitch float32
	lastServer *packet.UpdateAbilities
	lastSpeed  float32
}

func init() { Register(func() Module { return NewFreecam() }) }

// NewFreecam returns a disabled Freecam module.
func NewFreecam() *Freecam {
	b := NewBase("freecam", "Freecam", CatRender,
		"Fly the camera through blocks while the server sees you standing still. Turning it off snaps you back.")
	return &Freecam{Base: b, speed: b.Float("speed", "Fly speed", 0.1, 0.02, 0.5, 0.01)}
}

// Transient keeps Freecam off on join: rejoining in spectator would be confusing.
func (m *Freecam) Transient() {}

func (m *Freecam) abilities(w *World, fly bool) *packet.UpdateAbilities {
	var out *packet.UpdateAbilities
	if m.lastServer != nil {
		out = flyCloneAbilities(m.lastServer)
	} else {
		out = flyDefaultAbilities(w)
	}
	if !fly {
		return out
	}
	spd := float32(m.speed.Value)
	m.lastSpeed = spd
	flyApply(&out.AbilityData, spd)
	for i := range out.AbilityData.Layers {
		if out.AbilityData.Layers[i].Type == protocol.AbilityLayerTypeBase {
			out.AbilityData.Layers[i].Abilities |= protocol.AbilityNoClip
			out.AbilityData.Layers[i].Values |= protocol.AbilityNoClip
		}
	}
	return out
}

func (m *Freecam) OnEnable(ctx Ctx, w *World) error {
	m.frozen, m.yaw, m.pitch = w.Self.Pos, w.Self.Yaw, w.Self.Pitch
	if err := ctx.SendToClient(&packet.SetPlayerGameType{GameType: packet.GameTypeSpectator}); err != nil {
		return err
	}
	return ctx.SendToClient(m.abilities(w, true))
}

func (m *Freecam) OnDisable(ctx Ctx, w *World) error {
	w.Self.Pos = m.frozen
	if err := ctx.SendToClient(&packet.MovePlayer{
		EntityRuntimeID: w.Self.RuntimeID, Position: m.frozen,
		Pitch: m.pitch, Yaw: m.yaw, HeadYaw: m.yaw,
		Mode: packet.MoveModeReset, OnGround: true, Tick: w.Self.Tick,
	}); err != nil {
		return err
	}
	if err := ctx.SendToClient(&packet.SetPlayerGameType{GameType: w.Self.GameMode}); err != nil {
		return err
	}
	return ctx.SendToClient(m.abilities(w, false))
}

func (m *Freecam) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		out := *p
		out.Position = m.frozen
		out.Pitch, out.Yaw, out.HeadYaw = m.pitch, m.yaw, m.yaw
		out.Delta = mgl32.Vec3{}
		out.MoveVector, out.AnalogueMoveVector, out.RawMoveVector = mgl32.Vec2{}, mgl32.Vec2{}, mgl32.Vec2{}
		out.InputData = protocol.NewInputFlags(packet.InputFlagCount)
		out.ItemInteractionData = protocol.Optional[protocol.UseItemTransactionData]{}
		out.ItemStackRequest = protocol.Optional[protocol.ItemStackRequest]{}
		out.BlockActions = protocol.Optional[[]protocol.PlayerBlockAction]{}
		w.Self.Pos = m.frozen // later modules act from the real body, not the camera
		return &out, false
	case *packet.MovePlayer:
		return nil, true
	case *packet.InventoryTransaction:
		switch p.TransactionData.(type) {
		case *protocol.UseItemTransactionData, *protocol.UseItemOnEntityTransactionData, *protocol.ReleaseItemTransactionData:
			return nil, true // no clicks from a body that is somewhere else
		}
	case *packet.PlayerAction:
		switch p.ActionType {
		case protocol.PlayerActionRespawn, protocol.PlayerActionDimensionChangeDone:
			return pk, false // never trap the player on the death screen or in a portal
		}
		return nil, true
	case *packet.Interact:
		return nil, true
	}
	return pk, false
}

func (m *Freecam) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.SetPlayerGameType:
		return nil, true // remembered by World; restored on disable
	case *packet.UpdateAbilities:
		if p.AbilityData.EntityUniqueID == w.Self.UniqueID {
			m.lastServer = flyCloneAbilities(p)
			return m.abilities(w, true), false
		}
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			m.frozen = p.Position // the server moved the body; keep the camera where it is
			return nil, true
		}
	case *packet.CorrectPlayerMovePrediction:
		return nil, true
	case *packet.ChangeDimension:
		m.frozen = p.Position
	case *packet.Respawn:
		if p.State == packet.RespawnStateReadyToSpawn {
			m.frozen = p.Position // the body is at the respawn point now
		}
	}
	return pk, false
}

func (m *Freecam) OnTick(ctx Ctx, w *World) error {
	if float32(m.speed.Value) == m.lastSpeed {
		return nil
	}
	return ctx.SendToClient(m.abilities(w, true))
}
