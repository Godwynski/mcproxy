package hack

import (
	"fmt"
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
	"wither_skull", "wither_skull_dangerous", "thrown_trident",
	"llama_spit", "breeze_wind_charge_projectile", "wind_charge_projectile", "snowball", "egg",
)

const (
	// autoshieldUserCooldown is how long (ticks) hand-swap stays off after you attack, mine, use an
	// item or pick a slot.
	autoshieldUserCooldown = 20
	// autoshieldLowUses is the durability left at which AutoShield warns the shield is about to break.
	autoshieldLowUses = 30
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
	handSwap      *BoolSetting
	projRange     *FloatSetting
	meleeRange    *FloatSetting
	leadTicks     *IntSetting
	holdTicks     *IntSetting

	vt            velTracker
	blocking      bool
	sneaking      bool // true only when AutoShield itself is holding sneak
	holdLeft      int
	targetID      uint64
	aimYaw        float32
	aimPitch      float32
	equipCooldown int
	pending       map[int32]func()

	prevSlot   int  // hotbar slot to return to after a hand-swap block; -1 when not swapped
	shieldSlot int  // hotbar slot the shield was swapped into
	userQuiet  int  // ticks left before hand-swap may take the hand again
	fetching   bool // a stored shield is on its way to the hotbar; hold the hand until the server confirms
	warnedLow  bool // already warned about the current shield's durability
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
		handSwap:      b.Bool("hand_swap", "Swap Shield Into Hand (keeps totem in offhand)", true),
		projRange:     b.Float("proj_range", "Projectile Range", 10.0, 3.0, 24.0, 0.5),
		meleeRange:    b.Float("melee_range", "Melee Range", 3.8, 1.5, 6.0, 0.1),
		leadTicks:     b.Int("lead_ticks", "Lead Ticks", 10, 4, 25),
		holdTicks:     b.Int("hold_ticks", "Hold Ticks", 8, 2, 20),
		pending:       map[int32]func(){},
		prevSlot:      -1,
	}
}

func (m *AutoShield) resetState() {
	m.blocking = false
	m.sneaking = false
	m.holdLeft = 0
	m.targetID = 0
	m.equipCooldown = 0
	m.vt.reset()
}

func (m *AutoShield) OnDisable(ctx Ctx, w *World) error {
	m.returnHand(ctx, w)
	m.resetState()
	return nil
}

// dropHand forgets a hand-swap without switching back (the slot is gone or the player took over).
func (m *AutoShield) dropHand(w *World) {
	m.prevSlot = -1
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoShield, false)
	}
}

// returnHand switches back to the slot held before a hand-swap block, if the shield is still held.
func (m *AutoShield) returnHand(ctx Ctx, w *World) {
	prev := m.prevSlot
	m.dropHand(w)
	if prev < 0 || w == nil || w.Self.Dead || w.Self.HeldSlot != m.shieldSlot || prev >= min(9, len(w.Inventory)) {
		return
	}
	equipHotbarSlot(ctx, w, prev)
}

// swapIntoHand puts a shield in the main hand for a block when the offhand holds something else
// (a totem). A hotbar shield is selected at once. A stored one is first moved to the hotbar and
// selected on a later tick, once the server confirms the move (selecting it earlier would make the
// server see an empty hand).
func (m *AutoShield) swapIntoHand(ctx Ctx, w *World) bool {
	if !m.handSwap.Value || m.fetching || m.prevSlot >= 0 || m.userQuiet > 0 || w.Self.SlotBorrowedByOther(slotBorrowAutoShield) ||
		w.Self.Breaking() || (m.autoEquip.Value && w.Offhand.Stack.Count == 0) {
		return false
	}
	src := bestShieldSlot(w)
	if src < 0 {
		return false
	}
	if src >= 9 {
		if m.equipCooldown == 0 {
			m.equipCooldown = 9 // a refused move is retried at most every 9 ticks
			_ = m.fetchShield(ctx, w, src)
		}
		return false
	}
	m.prevSlot, m.shieldSlot = w.Self.HeldSlot, src
	w.Self.setSlotBorrow(slotBorrowAutoShield, true)
	equipHotbarSlot(ctx, w, src)
	return true
}

// fetchShield moves the shield from the main inventory to the hotbar: an empty slot if there is
// one, else swapped with the last slot that is not the one in hand.
func (m *AutoShield) fetchShield(ctx Ctx, w *World, src int) error {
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
		if w.Self.HeldSlot == 8 {
			dst = 7
		}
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
		m.fetching = false
		w.Inventory[src], w.Inventory[dst] = from, to
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: from})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: to})
	}
	done := func(r protocol.ItemStackResponse) {
		if r.Status != protocol.ItemStackResponseStatusOK {
			restore()
			return
		}
		m.fetching = false
		w.applyStackSlots(ctx, r)
	}
	reqID := w.Inv.NextRequestID()
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, restore, done); err != nil {
		return err
	}
	m.fetching = true
	w.Inventory[src], w.Inventory[dst] = to, from
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: to})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: from})
	return nil
}

func (m *AutoShield) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.vt.observe(w, pk)
	switch pk.(type) {
	case *packet.ChangeDimension, *packet.Respawn:
		m.fetching = false
		m.dropHand(w)
		m.resetState()
	}
	return pk, false
}

func (m *AutoShield) OnTick(ctx Ctx, w *World) error {
	if m.equipCooldown > 0 {
		m.equipCooldown--
	}
	if m.userQuiet > 0 {
		m.userQuiet--
	}
	if w == nil || w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator || w.Self.Tick == 0 {
		return nil
	}
	m.vt.prune(w)
	m.warnLowShield(ctx, w)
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

func (m *AutoShield) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w == nil {
		return pk, false
	}
	switch q := pk.(type) {
	case *packet.MobEquipment:
		// You picked a slot yourself: it wins over a hand-swap (the echo of our own switch does not count).
		if q.EntityRuntimeID == w.Self.RuntimeID && q.WindowID == protocol.WindowIDInventory &&
			(m.prevSlot < 0 || int(q.HotBarSlot) != m.shieldSlot) {
			m.dropHand(w)
			m.userQuiet = autoshieldUserCooldown
		}
		return pk, false
	case *packet.InventoryTransaction:
		if _, isUse := q.TransactionData.(*protocol.UseItemTransactionData); isUse {
			m.userQuiet = autoshieldUserCooldown // placing, eating, drawing a bow: leave the hand alone
			return pk, false
		}
		// You swung: put your weapon back first so the hit lands with it, then stay out of the way.
		d, isHit := q.TransactionData.(*protocol.UseItemOnEntityTransactionData)
		if !isHit || d.ActionType != protocol.UseItemOnEntityActionAttack {
			return pk, false
		}
		m.userQuiet = autoshieldUserCooldown
		if m.prevSlot >= 0 {
			m.returnHand(ctx, w)
			d.HotBarSlot, d.HeldItem = int32(w.Self.HeldSlot), w.HeldItem()
		}
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || w == nil || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStopSneaking {
		return pk, false
	}
	clientSneaking := p.InputData.Load(packet.InputFlagSneaking) || p.InputData.Load(packet.InputFlagSneakDown)

	release := func() (packet.Packet, bool) {
		m.blocking = false
		m.holdLeft = 0
		m.targetID = 0
		m.returnHand(ctx, w)
		if m.sneaking {
			if !clientSneaking {
				p.InputData.Set(packet.InputFlagStopSneaking)
			}
			m.sneaking = false
		}
		return p, false
	}

	if playerBreaking(p) {
		// You are mining by hand: give the hand back and keep it yours for a moment.
		m.userQuiet = autoshieldUserCooldown
		m.returnHand(ctx, w)
	}
	if w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator || w.Self.Eating {
		return release()
	}
	id, pos, found := m.findThreat(w, p.Position)
	if !hasShieldReady(w) && !(found && m.swapIntoHand(ctx, w)) {
		return release()
	}

	if found {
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

// shieldUses is how many hits a shield has left (a shield without durability data counts as full).
func shieldUses(w *World, it protocol.ItemInstance) int {
	if left, _, ok := itemDurabilityLeft(w, it); ok {
		return left
	}
	return 1 << 30
}

// bestShieldSlot is the inventory slot of the shield to block with: hotbar shields first (no
// inventory move needed), then the one with the most uses left; -1 when there is none.
func bestShieldSlot(w *World) int {
	best, bestHot, bestUses := -1, false, -1
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if w.ItemName(it) != autoshieldItemName {
			continue
		}
		hot, uses := i < 9, shieldUses(w, it)
		if best < 0 || (hot && !bestHot) || (hot == bestHot && uses > bestUses) {
			best, bestHot, bestUses = i, hot, uses
		}
	}
	return best
}

// warnLowShield says once when the shield AutoShield would raise next is about to break.
func (m *AutoShield) warnLowShield(ctx Ctx, w *World) {
	it := w.Offhand
	if w.ItemName(it) != autoshieldItemName {
		if it = w.HeldItem(); w.ItemName(it) != autoshieldItemName {
			slot := bestShieldSlot(w)
			if slot < 0 {
				return
			}
			it = w.Inventory[slot]
		}
	}
	uses := shieldUses(w, it)
	if uses > autoshieldLowUses {
		m.warnedLow = false
		return
	}
	if !m.warnedLow {
		m.warnedLow = true
		_ = ctx.Say(fmt.Sprintf("AutoShield: your shield is almost broken (%d uses left).", uses))
	}
}

// playerBreaking reports whether this input starts or continues breaking a block.
func playerBreaking(p *packet.PlayerAuthInput) bool {
	actions, ok := p.BlockActions.Value()
	if !ok {
		return false
	}
	for _, a := range actions {
		switch a.Action {
		case protocol.PlayerActionStartBreak, protocol.PlayerActionContinueDestroyBlock,
			protocol.PlayerActionCrackBreak, protocol.PlayerActionPredictDestroyBlock:
			return true
		}
	}
	return false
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
			v := m.vt.vel[e.RuntimeID]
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
