package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	autoshieldItemName  = "minecraft:shield"
	autoshieldHitRadius = 1.35 // covers player 0.6x1.8 hitbox + projectile radius + gravity drop
)

var autoshieldProjectiles = setOf(
	"arrow", "shulker_bullet", "fireball", "small_fireball",
	"wither_skull", "wither_skull_dangerous", "trident",
	"llama_spit", "breeze_wind_charge", "snowball", "egg",
)

var autoshieldAxeMobs = setOf("piglin_brute", "vindicator")

// AutoShield silently turns server-side toward incoming projectiles and close-range
// hostile melee threats and raises a shield without moving the client's camera.
type AutoShield struct {
	*Base
	projectiles   *BoolSetting
	melee         *BoolSetting
	players       *BoolSetting
	ignoreFriends *BoolSetting
	avoidAxes     *BoolSetting
	autoEquip     *BoolSetting
	projRange   *FloatSetting
	meleeRange  *FloatSetting
	leadTicks   *IntSetting
	holdTicks   *IntSetting

	vel           map[uint64]mgl32.Vec3
	prevPos       map[uint64]mgl32.Vec3
	blocking      bool
	sneaking      bool // true only when AutoShield itself is holding sneak
	holdLeft      int
	targetID      uint64
	aimYaw        float32
	aimPitch      float32
	equipCooldown int
	pending       map[int32]func()
}

func init() { Register(func() Module { return NewAutoShield() }) }

// NewAutoShield returns a disabled AutoShield module.
func NewAutoShield() *AutoShield {
	b := NewBase("autoshield", "AutoShield", CatCombat,
		"Silently faces incoming projectiles and melee threats and raises your shield without moving your camera.")
	return &AutoShield{
		Base:          b,
		projectiles:   b.Bool("projectiles", "Block Projectiles", true),
		melee:         b.Bool("melee", "Block Melee", true),
		players:       b.Bool("players", "Block Players", true),
		ignoreFriends: b.Bool("ignore_friends", "Ignore Friends", true),
		avoidAxes:     b.Bool("avoid_axes", "Skip Axe Shield-Breakers", true),
		autoEquip:     b.Bool("auto_equip", "Auto-Equip Shield to Empty Offhand", true),
		projRange:   b.Float("proj_range", "Projectile Range", 10.0, 3.0, 24.0, 0.5),
		meleeRange:  b.Float("melee_range", "Melee Range", 3.8, 1.5, 6.0, 0.1),
		leadTicks:   b.Int("lead_ticks", "Lead Ticks", 10, 4, 25),
		holdTicks:   b.Int("hold_ticks", "Hold Ticks", 8, 2, 20),
		vel:         map[uint64]mgl32.Vec3{},
		prevPos:     map[uint64]mgl32.Vec3{},
		pending:     map[int32]func(){},
	}
}

func (m *AutoShield) resetState() {
	m.blocking = false
	m.sneaking = false
	m.holdLeft = 0
	m.targetID = 0
	m.equipCooldown = 0
	clear(m.vel)
	clear(m.prevPos)
}

func (m *AutoShield) OnDisable(Ctx, *World) error {
	m.resetState()
	return nil
}

func (m *AutoShield) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.vel == nil {
		m.vel = map[uint64]mgl32.Vec3{}
		m.prevPos = map[uint64]mgl32.Vec3{}
	}
	switch p := pk.(type) {
	case *packet.AddActor:
		m.vel[p.EntityRuntimeID] = p.Velocity
		m.prevPos[p.EntityRuntimeID] = p.Position
	case *packet.SetActorMotion:
		m.vel[p.EntityRuntimeID] = p.Velocity
	case *packet.MoveActorAbsolute:
		if prev, ok := m.prevPos[p.EntityRuntimeID]; ok {
			if d := p.Position.Sub(prev); d.LenSqr() > 1e-6 {
				m.vel[p.EntityRuntimeID] = d
			}
		}
		m.prevPos[p.EntityRuntimeID] = p.Position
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
			if prev, had := m.prevPos[p.EntityRuntimeID]; had {
				if d := pos.Sub(prev); d.LenSqr() > 1e-6 {
					m.vel[p.EntityRuntimeID] = d
				}
			}
			m.prevPos[p.EntityRuntimeID] = pos
		}
	case *packet.RemoveActor:
		if rt, ok := w.byUnique[p.EntityUniqueID]; ok {
			delete(m.vel, rt)
			delete(m.prevPos, rt)
		}
	case *packet.ChangeDimension, *packet.Respawn:
		m.resetState()
	}
	return pk, false
}

func (m *AutoShield) OnTick(ctx Ctx, w *World) error {
	if m.equipCooldown > 0 {
		m.equipCooldown--
	}
	if w == nil || w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator || w.Self.Tick == 0 {
		return nil
	}
	// Prune stale velocity entries for despawned entities.
	for id := range m.vel {
		if _, ok := w.Entities[id]; !ok {
			delete(m.vel, id)
			delete(m.prevPos, id)
		}
	}
	if !m.autoEquip.Value || hasShieldReady(w) || m.equipCooldown > 0 {
		return nil
	}
	// Only auto-equip into an empty offhand (never overwrite a totem or other held offhand item).
	if w.Offhand.Stack.Count > 0 && w.Offhand.Stack.NetworkID != 0 {
		return nil
	}
	if _, _, found := m.findThreat(w, w.Self.Pos); !found {
		return nil
	}
	return m.equipShield(ctx, w)
}

func (m *AutoShield) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || w == nil || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStopSneaking {
		return pk, false
	}
	clientSneaking := p.InputData.Load(packet.InputFlagSneaking) || p.InputData.Load(packet.InputFlagSneakDown)

	release := func() (packet.Packet, bool) {
		m.blocking = false
		m.holdLeft = 0
		m.targetID = 0
		if m.sneaking {
			if !clientSneaking {
				p.InputData.Set(packet.InputFlagStopSneaking)
			}
			m.sneaking = false
		}
		return p, false
	}

	if w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator || w.Self.Eating || !hasShieldReady(w) {
		return release()
	}

	if id, pos, found := m.findThreat(w, p.Position); found {
		yaw, pitch := lookAngles(p.Position, pos)
		m.blocking = true
		m.holdLeft = m.holdTicks.Value
		m.targetID = id
		m.aimYaw = yaw
		m.aimPitch = pitch
	} else if m.blocking && m.holdLeft > 0 {
		m.holdLeft--
		if e, exists := w.Entities[m.targetID]; exists {
			targetPos := e.Pos
			if e.IsHostile() || e.IsPlayer {
				targetPos = minerMobEye(e)
			}
			m.aimYaw, m.aimPitch = lookAngles(p.Position, targetPos)
		}
	} else if m.blocking {
		return release()
	}

	if !m.blocking {
		return p, false
	}

	// Silent server-side rotation: rewrite only the server-bound packet; client camera stays untouched.
	p.Yaw = m.aimYaw
	p.Pitch = m.aimPitch
	p.HeadYaw = m.aimYaw

	if !clientSneaking {
		if !m.sneaking {
			p.InputData.Set(packet.InputFlagStartSneaking)
			m.sneaking = true
		}
		p.InputData.Set(packet.InputFlagSneaking)
		p.InputData.Set(packet.InputFlagSneakDown)
		p.InputData.Unset(packet.InputFlagSprinting)
		p.InputData.Unset(packet.InputFlagSprintDown)
	} else {
		m.sneaking = false
	}
	return p, false
}

func hasShieldReady(w *World) bool {
	if w == nil {
		return false
	}
	if w.Offhand.Stack.Count > 0 && w.ItemName(w.Offhand) == autoshieldItemName {
		return true
	}
	held := w.HeldItem()
	return held.Stack.Count > 0 && w.ItemName(held) == autoshieldItemName
}

// findThreat returns the highest-priority incoming projectile or close-range melee threat.
// Imminent projectiles take priority over melee attackers.
func (m *AutoShield) findThreat(w *World, eye mgl32.Vec3) (uint64, mgl32.Vec3, bool) {
	bodyCenter := eye.Sub(mgl32.Vec3{0, EyeHeight - 0.9, 0})
	projRange := float32(m.projRange.Value)
	leadTicks := float32(m.leadTicks.Value)
	meleeRange := float32(m.meleeRange.Value)

	var bestProjID uint64
	var bestProjPos mgl32.Vec3
	bestProjTTC := float32(math.MaxFloat32)

	var bestMeleeID uint64
	var bestMeleePos mgl32.Vec3
	bestMeleeDist := float32(math.MaxFloat32)

	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID {
			continue
		}
		short := strings.TrimPrefix(e.Type, "minecraft:")

		if m.projectiles.Value && autoshieldProjectiles[short] {
			toPlayer := bodyCenter.Sub(e.Pos)
			dist := toPlayer.Len()
			if dist > projRange {
				continue
			}
			v := m.vel[e.RuntimeID]
			spd := v.Len()
			var ttc float32
			imminent := false
			if spd > 0.05 {
				dot := toPlayer.Dot(v)
				if dot > 0 {
					t := dot / (spd * spd)
					if t <= leadTicks {
						closest := e.Pos.Add(v.Mul(t))
						if bodyCenter.Sub(closest).Len() <= autoshieldHitRadius {
							imminent = true
							ttc = t
						}
					}
				}
			} else if short == "shulker_bullet" && dist <= 3.5 {
				// Shulker bullets are homing and move slowly; block whenever close.
				imminent = true
				ttc = dist / 0.2
			}
			if imminent && minerSees(w, eye, e.Pos) {
				if ttc < bestProjTTC || (ttc == bestProjTTC && e.RuntimeID < bestProjID) {
					bestProjID, bestProjPos, bestProjTTC = e.RuntimeID, e.Pos, ttc
				}
			}
			continue
		}

		if m.melee.Value {
			isHostile := e.IsHostile()
			isEnemyPlayer := e.IsPlayer && m.players.Value && !(m.ignoreFriends.Value && IsFriend(e.Name))
			if !isHostile && !isEnemyPlayer {
				continue
			}
			if isHostile && m.avoidAxes.Value && autoshieldAxeMobs[short] {
				continue
			}
			d := w.DistanceToBox(e)
			if d > meleeRange {
				continue
			}
			aim := minerMobEye(e)
			if !minerSees(w, eye, aim) {
				continue
			}
			if d < bestMeleeDist || (d == bestMeleeDist && e.RuntimeID < bestMeleeID) {
				bestMeleeID, bestMeleePos, bestMeleeDist = e.RuntimeID, aim, d
			}
		}
	}

	if bestProjID != 0 {
		return bestProjID, bestProjPos, true
	}
	if bestMeleeID != 0 {
		return bestMeleeID, bestMeleePos, true
	}
	return 0, mgl32.Vec3{}, false
}

func (m *AutoShield) equipShield(ctx Ctx, w *World) error {
	slot := -1
	var shield protocol.ItemInstance
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && w.ItemName(it) == autoshieldItemName {
			slot = i
			shield = it
			break
		}
	}
	if slot < 0 {
		return nil
	}

	srcContainer := byte(protocol.ContainerInventory)
	if slot < 9 {
		srcContainer = protocol.ContainerHotBar
	}
	reqID := w.Inv.NextRequestID()
	if m.pending == nil {
		m.pending = map[int32]func(){}
	}
	m.equipCooldown = 9

	act := &protocol.PlaceStackRequestAction{}
	act.Count = byte(shield.Stack.Count)
	act.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: srcContainer},
		Slot:           byte(slot),
		StackNetworkID: shield.StackNetworkID,
	}
	act.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerOffhand},
		Slot:      1,
	}

	undo := func() {
		delete(m.pending, reqID)
		w.Inventory[slot], w.Offhand = shield, protocol.ItemInstance{}
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: shield})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDOffHand, Slot: 0})
	}
	m.pending[reqID] = undo
	done := func(r protocol.ItemStackResponse) {
		if _, mine := m.pending[reqID]; !mine {
			return
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		delete(m.pending, reqID)
		w.applyStackSlots(ctx, r)
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, undo, done); err != nil {
		delete(m.pending, reqID)
		return err
	}

	w.Inventory[slot] = protocol.ItemInstance{}
	w.Offhand = shield

	if err := ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDInventory,
		Slot:     uint32(slot),
		NewItem:  protocol.ItemInstance{},
	}); err != nil {
		return err
	}
	return ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDOffHand,
		Slot:     0,
		NewItem:  shield,
	})
}
