package hack

import (
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// VoidRescue saves a player falling into the void: it opens the worn elytra, takes firework
// rockets in hand and boosts straight up until the feet reach a safe height.
//
// It fires when the player falls with no solid block known below and either sits within the
// void margin of the world floor, or has just joined (or switched the module on). The second
// case covers quitting mid-air over the void and rejoining.
//
// Only real inputs are used: the glide starts with PlayerAuthInput's StartGliding flag and each
// rocket is a normal item use carried on PlayerAuthInput. Server-authoritative movement simulates
// both (cmd/elytrabench -mode rescue on BDS 1.26.71: +178 blocks in 6 s with 6 rockets). The
// deploy input is only sent while the server says the player is not gliding: sent during a glide
// (for example after rejoining mid-glide) it switches the glide off and the rockets then fail.
type VoidRescue struct {
	*Base
	safeY      *IntSetting
	margin     *IntSetting
	joinWindow *IntSetting
	maxRockets *IntSetting

	state       voidRescueState
	joinTicks   int // ticks left in which any fall over the void triggers a rescue
	recentY     []float32
	rocketSlot  int
	needDeploy  bool
	needFire    bool
	stateTicks  int
	sinceFire   int
	fired       int
	cooldown    int
	warnedNoKit bool
	manual      bool
}

type voidRescueState uint8

const (
	voidRescueIdle voidRescueState = iota
	voidRescueDeploy
	voidRescueClimb
)

const (
	voidRescueFallWindow  = 5    // PlayerAuthInputs compared to detect a fall
	voidRescueMinDrop     = 1.5  // blocks dropped across the window that count as falling
	voidRescueClimbPitch  = -80  // look almost straight up while boosting (negative = up)
	voidRescueMinGap      = 10   // ticks between rockets at least
	voidRescueMaxGap      = 30   // ticks between rockets at most while still below safe height
	voidRescueSlowClimb   = 0.5  // blocks/tick: below this, the last boost has worn off
	voidRescueAssumeGlide = 10   // climb ticks after which the glide is assumed open
	voidRescueRedeploy    = 10   // inputs between glide requests while the server says not gliding
	voidRescueTimeout     = 1200 // ticks (60 s) for a whole rescue
	voidRescueCooldown    = 20
)

func init() { Register(func() Module { return NewVoidRescue() }) }

// NewVoidRescue returns a disabled VoidRescue module.
func NewVoidRescue() *VoidRescue {
	b := NewBase("voidrescue", "VoidRescue", CatMovement,
		"Falling into the void (or right after joining mid-air)? Opens your elytra and fires rockets straight up to a safe height. Needs a worn elytra and firework rockets.")
	return &VoidRescue{
		Base:       b,
		safeY:      b.Int("safe_y", "Climb to Y", 100, -40, 320),
		margin:     b.Int("margin", "Void margin (blocks above world floor)", 24, 0, 128),
		joinWindow: b.Int("join_window", "After join: rescue any void fall for (s)", 20, 0, 120),
		maxRockets: b.Int("max_rockets", "Max rockets per rescue", 16, 1, 64),
		rocketSlot: -1,
	}
}

// Commands implements Commander: .rescue forces a rescue now (for testing or a manual save).
func (m *VoidRescue) Commands() []string { return []string{".rescue"} }

func (m *VoidRescue) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) > 0 && strings.EqualFold(args[0], "stop") {
		if m.state == voidRescueIdle {
			return ctx.Say("VoidRescue: nothing to stop.")
		}
		m.finish(w)
		return ctx.Say("VoidRescue: stopped.")
	}
	if m.state != voidRescueIdle {
		return ctx.Say("VoidRescue: already rescuing.")
	}
	m.manual = true
	if err := m.begin(ctx, w); err != nil {
		m.manual = false
		return ctx.Say("VoidRescue: " + err.Error())
	}
	return nil
}

func (m *VoidRescue) OnEnable(_ Ctx, _ *World) error {
	m.reset()
	m.joinTicks = m.joinWindow.Value * 20
	m.warnedNoKit = false
	return nil
}

func (m *VoidRescue) OnDisable(_ Ctx, w *World) error {
	m.finish(w)
	m.joinTicks = 0
	return nil
}

func (m *VoidRescue) reset() {
	m.state = voidRescueIdle
	m.recentY = m.recentY[:0]
	m.rocketSlot = -1
	m.needDeploy, m.needFire, m.manual = false, false, false
	m.stateTicks, m.sinceFire, m.fired = 0, 0, 0
}

func (m *VoidRescue) finish(w *World) {
	w.Self.setSlotBorrow(slotBorrowVoidRescue, false)
	m.reset()
	m.cooldown = voidRescueCooldown
}

// voidFloor is the lowest buildable Y of a dimension; void damage starts 64 blocks below it.
func voidFloor(dim int32) int32 {
	if dim == 0 {
		return -64
	}
	return 0
}

// solidBelow reports whether any known solid block lies between the feet and the world floor.
// Unknown cells (chunk not cached) never count as solid.
func solidBelow(w *World, x, feetY, z float32) bool {
	bx, bz := int32(floorF(x)), int32(floorF(z))
	floor := voidFloor(w.Self.Dimension)
	for y := int32(floorF(feetY)) - 1; y >= floor; y-- {
		if name, ok := w.Block(bx, y, bz); ok && isSolidGround(name) {
			return true
		}
	}
	return false
}

func floorF(v float32) float32 {
	i := float32(int32(v))
	if v < i {
		i--
	}
	return i
}

// inVoidDanger is the pure trigger: falling (or gliding, which sinks too slowly to look like a
// fall), nothing solid below, and either in the void margin above the floor or inside the join
// window.
func inVoidDanger(feetY float32, dim int32, drop float32, onGround, gliding, solid, joinWindow bool, margin int) bool {
	if onGround || solid || (drop < voidRescueMinDrop && !gliding) {
		return false
	}
	return joinWindow || feetY < float32(voidFloor(dim))+float32(margin)
}

func (m *VoidRescue) feetY(w *World) float32 { return w.Self.Pos.Y() - EyeHeight }

func (m *VoidRescue) drop() float32 {
	if len(m.recentY) < voidRescueFallWindow {
		return 0
	}
	return m.recentY[0] - m.recentY[len(m.recentY)-1]
}

// kit finds a worn elytra and rockets. It returns the hotbar rocket slot, or -1 with the main
// inventory slot holding rockets when none sit in the hotbar.
func voidRescueKit(w *World) (hotbar, stored int, err error) {
	if len(w.Armour) < 2 || !strings.Contains(w.ItemName(w.Armour[1]), "elytra") {
		return -1, -1, fmt.Errorf("no elytra worn, can't glide")
	}
	hotbar, stored = -1, -1
	for i, it := range w.Inventory {
		if !strings.Contains(w.ItemName(it), "firework_rocket") {
			continue
		}
		if i < 9 {
			if hotbar < 0 || i == w.Self.HeldSlot {
				hotbar = i
			}
		} else if stored < 0 {
			stored = i
		}
	}
	if hotbar < 0 && stored < 0 {
		return -1, -1, fmt.Errorf("no firework rockets, can't climb")
	}
	return hotbar, stored, nil
}

// begin starts a rescue: rockets to the hotbar if needed, rockets in hand, glide requested.
func (m *VoidRescue) begin(ctx Ctx, w *World) error {
	if w.Self.Dead {
		return fmt.Errorf("you are dead")
	}
	hotbar, stored, err := voidRescueKit(w)
	if err != nil {
		return err
	}
	if hotbar < 0 {
		if hotbar, err = m.fetchRockets(ctx, w, stored); err != nil {
			return err
		}
	}
	m.rocketSlot = hotbar
	w.Self.setSlotBorrow(slotBorrowVoidRescue, true)
	if w.Self.HeldSlot != hotbar {
		equipHotbarSlot(ctx, w, hotbar)
	}
	m.state, m.stateTicks, m.needDeploy = voidRescueDeploy, 0, !w.Self.Gliding
	m.joinTicks = 0
	_ = ctx.Say(fmt.Sprintf("VoidRescue: falling into the void at Y=%d, opening elytra and boosting up.", int(m.feetY(w))))
	return nil
}

// fetchRockets moves the rocket stack from the main inventory into the hotbar: into an empty
// slot when there is one, else swapped with the last hotbar slot.
func (m *VoidRescue) fetchRockets(ctx Ctx, w *World, src int) (int, error) {
	dst := -1
	for i := 0; i < 9 && i < len(w.Inventory); i++ {
		if w.ItemName(w.Inventory[i]) == "" {
			dst = i
			break
		}
	}
	swap := dst < 0
	if swap {
		dst = 8
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	srcInfo := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerInventory}, Slot: byte(src), StackNetworkID: from.StackNetworkID}
	dstInfo := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar}, Slot: byte(dst), StackNetworkID: to.StackNetworkID}
	var act protocol.StackRequestAction
	if swap {
		act = &protocol.SwapStackRequestAction{Source: srcInfo, Destination: dstInfo}
	} else {
		place := &protocol.PlaceStackRequestAction{}
		place.Count, place.Source, place.Destination = byte(from.Stack.Count), srcInfo, dstInfo
		act = place
	}
	restore := func() {
		w.Inventory[src], w.Inventory[dst] = from, to
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: from})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: to})
	}
	reqID := w.Inv.NextRequestID()
	done := func(r protocol.ItemStackResponse) {
		if r.Status != protocol.ItemStackResponseStatusOK {
			restore()
			_ = ctx.Say("VoidRescue: the server refused moving rockets to the hotbar.")
			return
		}
		w.applyStackSlots(ctx, r)
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, restore, done); err != nil {
		return -1, fmt.Errorf("could not move rockets to the hotbar: %v", err)
	}
	w.Inventory[src], w.Inventory[dst] = to, from
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: to})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: from})
	return dst, nil
}

func (m *VoidRescue) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		if m.state != voidRescueIdle {
			m.finish(w)
		}
		m.recentY = m.recentY[:0]
	}
	return pk, false
}

// OnClientPacket tracks the fall and, during a rescue, rewrites the player's input: the glide
// start, a near-vertical look, and the rocket use.
func (m *VoidRescue) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.recentY = append(m.recentY, p.Position.Y())
	if len(m.recentY) > voidRescueFallWindow {
		m.recentY = m.recentY[1:]
	}
	if m.state == voidRescueIdle || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartGliding {
		return pk, false
	}
	p.Pitch, p.InteractPitch = voidRescueClimbPitch, voidRescueClimbPitch
	// Never send the deploy during a glide: the server reads it as a toggle and ends the glide.
	if w.Self.Gliding {
		m.needDeploy = false
	} else if m.state == voidRescueClimb && m.stateTicks >= voidRescueRedeploy && m.stateTicks%voidRescueRedeploy == 0 {
		// Re-ask rarely: the server's answer to the last request may still be on its way.
		m.needDeploy = true
	}
	if m.needDeploy {
		p.InputData.Set(packet.InputFlagStartJumping)
		p.InputData.Set(packet.InputFlagJumping)
		p.InputData.Set(packet.InputFlagStartGliding)
		m.needDeploy = false
	}
	if m.needFire && w.Self.HeldSlot == m.rocketSlot {
		if _, already := p.ItemInteractionData.Value(); !already && !p.InputData.Load(packet.InputFlagPerformItemInteraction) {
			p.InputData.Set(packet.InputFlagPerformItemInteraction)
			p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
				ActionType:       protocol.UseItemActionClickAir,
				TriggerType:      protocol.TriggerTypePlayerInput,
				HotBarSlot:       int32(m.rocketSlot),
				Hand:             protocol.HandSlotMainHand,
				HeldItem:         w.Inventory[m.rocketSlot],
				Position:         w.Self.Pos,
				ClientPrediction: protocol.ClientPredictionSuccess,
			})
			m.needFire = false
			m.fired++
			m.sinceFire = 0
		}
	}
	return p, false
}

func (m *VoidRescue) OnTick(ctx Ctx, w *World) error {
	if m.joinTicks > 0 {
		m.joinTicks--
	}
	if w.Self.Dead {
		if m.state != voidRescueIdle {
			m.finish(w)
		}
		return nil
	}
	switch m.state {
	case voidRescueIdle:
		if m.cooldown > 0 {
			m.cooldown--
			return nil
		}
		pos := w.Self.Pos
		feet := m.feetY(w)
		drop := m.drop()
		if (drop < voidRescueMinDrop && !w.Self.Gliding) || w.Self.OnGround {
			return nil // cheap exit before the column scan
		}
		if !inVoidDanger(feet, w.Self.Dimension, drop, w.Self.OnGround, w.Self.Gliding, solidBelow(w, pos.X(), feet, pos.Z()), m.joinTicks > 0, m.margin.Value) {
			return nil
		}
		if err := m.begin(ctx, w); err != nil {
			if !m.warnedNoKit {
				m.warnedNoKit = true
				_ = ctx.Say("VoidRescue: falling into the void but " + err.Error() + "!")
			}
			m.cooldown = voidRescueCooldown
		}
		return nil

	case voidRescueDeploy:
		m.stateTicks++
		// Two inputs after the glide request, rockets start; the climb keeps re-requesting the
		// glide until the server confirms it.
		if m.stateTicks >= 2 {
			m.state, m.stateTicks, m.sinceFire = voidRescueClimb, 0, voidRescueMaxGap
		}
		return nil

	case voidRescueClimb:
		m.stateTicks++
		m.sinceFire++
		feet := m.feetY(w)
		switch {
		case feet >= float32(m.safeY.Value):
			_ = ctx.Say(fmt.Sprintf("VoidRescue: safe at Y=%d (%d rocket(s) used). You're gliding: steer to land.", int(feet), m.fired))
			m.finish(w)
			return nil
		case w.Self.OnGround && m.stateTicks > 5:
			_ = ctx.Say(fmt.Sprintf("VoidRescue: landed at Y=%d.", int(feet)))
			m.finish(w)
			return nil
		case m.stateTicks > voidRescueTimeout:
			_ = ctx.Say(fmt.Sprintf("VoidRescue: gave up after 60 s at Y=%d.", int(feet)))
			m.finish(w)
			return nil
		}
		if w.Self.HeldSlot != m.rocketSlot || !strings.Contains(w.ItemName(w.Inventory[m.rocketSlot]), "firework_rocket") {
			hotbar, stored, err := voidRescueKit(w)
			if err != nil || (hotbar < 0 && stored < 0) {
				_ = ctx.Say(fmt.Sprintf("VoidRescue: out of rockets at Y=%d. Glide toward land!", int(feet)))
				m.finish(w)
				return nil
			}
			if hotbar < 0 {
				if hotbar, err = m.fetchRockets(ctx, w, stored); err != nil {
					_ = ctx.Say("VoidRescue: " + err.Error())
					m.finish(w)
					return nil
				}
			}
			m.rocketSlot = hotbar
			equipHotbarSlot(ctx, w, hotbar)
			return nil
		}
		if m.fired >= m.maxRockets.Value {
			_ = ctx.Say(fmt.Sprintf("VoidRescue: used the %d-rocket limit at Y=%d.", m.fired, int(feet)))
			m.finish(w)
			return nil
		}
		climb := float32(0)
		if n := len(m.recentY); n >= 2 {
			climb = (m.recentY[n-1] - m.recentY[0]) / float32(n-1)
		}
		// A rocket only boosts a glide: wait for the server's glide flag, or a few inputs when the
		// server never echoes it for the local player.
		glideReady := w.Self.Gliding || m.stateTicks >= voidRescueAssumeGlide
		if glideReady && !m.needFire && m.sinceFire >= voidRescueMinGap && (climb < voidRescueSlowClimb || m.sinceFire >= voidRescueMaxGap) {
			m.needFire = true
		}
	}
	return nil
}
