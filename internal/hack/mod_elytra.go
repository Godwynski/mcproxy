package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Elytra flies for you: .efly takes off and flies where you look, .efly <x> <z> flies to a place and lands
// (mod_elytra_pilot.go). While you fly yourself it only shows things (speed, height, angle, rockets,
// warnings before walls and hard landings) and swaps elytras: it never changes the look or flags of your
// inputs, because the server simulates them again and corrects your screen whenever its result differs from
// what your client predicted. When the pilot flies, the puppet owns the position instead, on the server's
// own formulas, and the client is a viewer.
//
// Positions are never faked: the server takes back all but 0.05 blocks of it per tick (docs/rd/elytra-flight.md).
type Elytra struct {
	*Base
	mgr *Manager

	hud, warn, autoOpen, swapChest, spare *BoolSetting
	openAfter, flyAbove                   *IntSetting

	recent    []mgl32.Vec3 // eye positions of the last inputs, newest last
	eye, vel  mgl32.Vec3   // where the client was after the input before this one, and its speed
	lastEye   mgl32.Vec3   // the same after this input
	lastVel   mgl32.Vec3
	airTop    float32 // highest feet Y since the player last stood or glided
	openWait  int     // inputs before the glide may be requested again
	sinceFire int     // inputs since the last rocket
	backSlot  int     // hotbar slot to go back to after rockets, -1 for none
	fallJump  bool    // the player pressed jump during this fall, so opening the glide is theirs
	fallTried bool    // the glide was requested this fall; a second request would close it
	pitch     float32 // the player's own pitch in the last input
	warning   string  // what the flight path hits soon; shown instead of the flight line
	warned    bool    // the warning sound has played for the current warning
	openNext  bool    // the elytra was just swapped on for a takeoff: open the glide next input
	wasGlide  bool
	pilot     *elytraPilot
	tower     elytraTower // the last one, to go on with after a stop
	kit       elytraKit
	hudShown  bool
	hudWait   int
	told      map[string]bool // one-time hints already said this flight
}

const (
	elytraHistory   = 6
	elytraOpenGap   = 10 // inputs between glide requests: the server's answer takes a round trip
	elytraRocketGap = 20 // inputs between rockets at least
	// elytraGlidePitch is the pitch that glides furthest per block of height (about 9.6:1 at
	// 30 blocks/s in the vanilla glide physics; 0-5° are all within 1%, nose up stalls).
	elytraGlidePitch = 3
	elytraHUDTicks   = 10
	elytraWarnTicks  = 20   // warn about what the path hits within a second
	elytraHardWall   = 0.4  // blocks/tick sideways into a wall that hurts (about 8 blocks/s)
	elytraHardSink   = -0.5 // blocks/tick down onto the ground that hurts while gliding
)

func init() { Register(func() Module { return NewElytra() }) }

// NewElytra returns a disabled Elytra module.
func NewElytra() *Elytra {
	b := NewBase("elytra", "Elytra", CatMovement,
		"Flies for you, without rockets once it is up: .efly flies where you look, .efly <x> <z> flies to a place and lands (Jobs → Elytra flight). While you fly yourself it shows speed, height and the best glide angle, and warns before walls and hard landings.")
	m := &Elytra{Base: b, backSlot: -1}
	b.Section("Flying for you (Jobs → Elytra flight)")
	m.flyAbove = b.Int("fly_above", "Stay above Y on the way to a place", 100, 0, 300)
	b.Section("While you fly yourself")
	m.hud = b.Bool("hud", "Show speed, height, angle and rockets", true)
	m.warn = b.Bool("warn", "Warn before walls and hard landings", true)
	// New ids on purpose: the old auto_open was on by default and saved as on.
	m.autoOpen = b.Bool("open_on_fall", "Open the elytra when you fall", false)
	m.openAfter = b.Int("fall_blocks", "After falling (blocks)", 8, 4, 30)
	b.Section("Elytra swap")
	m.swapChest = b.Bool("swap_chest", "Wear a chestplate when not flying (to fly: rockets in hand, jump, jump again)", false)
	m.spare = b.Bool("spare", "Swap in a spare elytra before it breaks", true)
	return m
}

func (m *Elytra) setManager(mgr *Manager) { m.mgr = mgr }

// Commands implements Commander: .efly flies where you look, somewhere, lands, or stops.
func (m *Elytra) Commands() []string { return []string{".efly"} }

func (m *Elytra) OnEnable(_ Ctx, _ *World) error {
	m.eye, m.lastEye = mgl32.Vec3{}, mgl32.Vec3{}
	m.recent, m.openWait, m.sinceFire = m.recent[:0], 0, elytraRocketGap
	m.told = map[string]bool{}
	return nil
}

func (m *Elytra) OnDisable(ctx Ctx, w *World) error {
	if m.pilot != nil {
		m.endFlight(ctx, w, "")
	}
	m.syncWorldState(w)
	m.returnSlot(ctx, w)
	m.clearHUD(w)
	return nil
}

// yield reports whether another module owns the player's movement right now.
func (m *Elytra) yield() bool {
	if m.mgr == nil {
		return false
	}
	if vr, ok := m.mgr.byID["voidrescue"].(*VoidRescue); ok && vr.Enabled() && vr.state != voidRescueIdle {
		return true
	}
	return false
}

func (m *Elytra) syncWorldState(w *World) {
	if w == nil {
		return
	}
	w.Self.setMoveOwner(moveOwnerElytra, m.Enabled() && m.pilot != nil)
}

// otherMover names a module that owns player movement right now, or "".
func (m *Elytra) otherMover(w *World) string {
	if w == nil {
		return ""
	}
	return w.Self.MoveConflictName(moveOwnerElytra)
}

func (m *Elytra) feet(w *World) mgl32.Vec3 { return w.Self.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0}) }

// velocity is the average movement per input over the remembered inputs.
func (m *Elytra) velocity() mgl32.Vec3 {
	n := len(m.recent)
	if n < 2 {
		return mgl32.Vec3{}
	}
	return m.recent[n-1].Sub(m.recent[0]).Mul(1 / float32(n-1))
}

// step is the movement of the last input alone, for quick changes such as the top of a jump.
func (m *Elytra) step() mgl32.Vec3 {
	n := len(m.recent)
	if n < 2 {
		return mgl32.Vec3{}
	}
	return m.recent[n-1].Sub(m.recent[n-2])
}

// speed is blocks per second.
func (m *Elytra) speed(*World) float32 { return m.velocity().Len() * 20 }

func (m *Elytra) track(w *World, p *packet.PlayerAuthInput) {
	m.recent = append(m.recent, p.Position)
	if len(m.recent) > elytraHistory {
		m.recent = m.recent[1:]
	}
	m.eye, m.vel, m.lastEye, m.lastVel = m.lastEye, m.lastVel, p.Position, p.Delta
	m.pitch = p.Pitch
	feet := p.Position.Y() - EyeHeight
	if w.Self.OnGround || w.Self.Gliding || feet > m.airTop {
		m.airTop = feet
	}
	if w.Self.OnGround || w.Self.Gliding {
		m.fallJump, m.fallTried = false, false
	} else if inputHas(p, packet.InputFlagJumpPressedRaw) || inputHas(p, packet.InputFlagStartJumping) || inputHas(p, packet.InputFlagStartGliding) {
		m.fallJump = true
	}
}

// inputHas reports whether the input carries flag (false when its flag set is too short).
func inputHas(p *packet.PlayerAuthInput, flag int) bool {
	return p.InputData.Present() && p.InputData.Len() > flag && p.InputData.Load(flag)
}

// requestOpen asks the server to open the glide. Sent while the server already says gliding it
// would close it instead (elytrabench rescue), so it is only sent when it says not.
func (m *Elytra) requestOpen(w *World, p *packet.PlayerAuthInput) bool {
	if w.Self.Gliding || m.openWait > 0 || !elytraWorn(w) {
		return false
	}
	p.InputData.Set(packet.InputFlagStartJumping)
	p.InputData.Set(packet.InputFlagJumping)
	p.InputData.Set(packet.InputFlagStartGliding)
	m.openWait = elytraOpenGap
	return true
}

// falling reports a fall worth opening the elytra for: in the air, dropping, far enough down.
func (m *Elytra) falling(w *World) bool {
	if w.Self.OnGround || w.Self.Gliding || m.velocity().Y() > -0.3 {
		return false
	}
	feet := m.feet(w)
	if name, ok := w.Block(int32(floorF(feet.X())), int32(floorF(feet.Y())), int32(floorF(feet.Z()))); ok && isLiquid(name) {
		return false
	}
	return m.airTop-feet.Y() >= float32(m.openAfter.Value)
}

func isLiquid(name string) bool {
	n := strings.TrimPrefix(name, "minecraft:")
	return strings.Contains(n, "water") || strings.Contains(n, "lava")
}

// OnClientPacket flies: the pilot when it has the controls, else the help the player chose.
func (m *Elytra) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.track(w, p)
	if m.openWait > 0 {
		m.openWait--
	}
	m.sinceFire++
	if m.yield() {
		m.endFlight(ctx, w, "Elytra: flight stopped, VoidRescue has the controls.")
		return p, false
	}
	if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartGliding {
		return p, false
	}
	gliding := w.Self.Gliding
	m.warning = ""
	if m.pilot != nil {
		return m.fly(ctx, w, p), false
	}
	// You fly yourself: never change where the input looks (that is what made the game stutter).
	if gliding && m.warn.Value {
		m.warning = hazardAhead(w, m.feet(w), m.velocity())
	}
	m.takeoff(ctx, w, p)
	if m.falling(w) {
		if !elytraWorn(w) && m.swapChest.Value {
			m.kit.wearElytra(ctx, w)
		} else if m.autoOpen.Value && !m.fallJump && !m.fallTried && m.requestOpen(w, p) {
			m.fallTried = true
		}
	}
	return p, false
}

// fly lets the pilot make this input. The proxy owns the player's position while it does.
func (m *Elytra) fly(ctx Ctx, w *World, p *packet.PlayerAuthInput) *packet.PlayerAuthInput {
	pl := m.pilot
	if !pl.pup.engaged {
		if m.eye == (mgl32.Vec3{}) {
			return p // just switched on: the flight starts from the input before, so with the next one
		}
		pl.pup.takeWing(w, m.eye, m.vel, p.Yaw)
		pl.pitch, pl.yaw = p.Pitch, p.Yaw
		pl.crest = pl.pup.body.feet[1]
		pl.hold = pl.crest
		pl.best = pl.distance()
		if !pl.free && pl.pup.body.onGround { // standing still: turn the view to where the flight goes
			pl.yaw = bearingYaw(pl.x-pl.pup.body.feet[0], pl.z-pl.pup.body.feet[2])
			_ = ctx.SendToClient(&packet.MovePlayer{
				EntityRuntimeID: w.Self.RuntimeID, Position: pl.pup.eye(), Yaw: pl.yaw, HeadYaw: pl.yaw,
				Mode: packet.MoveModeReset, OnGround: true, Tick: p.Tick,
			})
		}
	}
	if why := m.landedShort(ctx, w); why != "" {
		out := pl.pup.fly(ctx, w, p, flyInput{pitch: p.Pitch, yaw: p.Yaw})
		m.endFlight(ctx, w, "Elytra: "+why)
		return out
	}
	if pl.towering {
		if out, end := m.climbTower(ctx, w, p); end != "" {
			out = pl.pup.fly(ctx, w, p, flyInput{pitch: p.Pitch, yaw: p.Yaw})
			m.endFlight(ctx, w, end)
			return out
		} else if out != nil {
			return out
		}
	}
	in, done, msg := pl.steer(m, ctx, w, p)
	if done {
		in = flyInput{pitch: pl.pitch, yaw: pl.yaw}
	}
	out := pl.pup.fly(ctx, w, p, in)
	if done {
		m.endFlight(ctx, w, msg)
	}
	return out
}

// takeoff makes the vanilla takeoff work with a chestplate on (swap_chest):
//   - Jumping from the ground with firework rockets in hand puts the elytra on at once, so the
//     second press in the air opens it the vanilla way. A swap takes the server about two ticks
//     to answer (live BDS), too long to wait for within one standing jump.
//   - A jump press in the air without an elytra (a fall, a cliff) puts it on, and once the server
//     has answered the swap the glide opens (the client follows a server-opened glide: live, 0
//     corrections).
//
// JumpPressedRaw is the button press itself; Jumping is movement state, set while rising. Plain
// jumping with anything but rockets in hand never swaps.
func (m *Elytra) takeoff(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	airborne := !w.Self.OnGround && !w.Self.Gliding
	if m.openNext && m.kit.busy == 0 { // the server has answered the swap
		m.openNext = false
		opened := airborne && elytraWorn(w) && m.requestOpen(w, p)
		if opened {
			m.fallTried = true
		}
		slog.Debug("elytra: takeoff open", "sent", opened, "airborne", airborne, "worn", elytraWorn(w), "y", p.Position.Y()-EyeHeight)
	}
	if !m.swapChest.Value || elytraWorn(w) {
		return
	}
	switch {
	case inputHas(p, packet.InputFlagStartJumping):
		if strings.Contains(w.ItemName(w.HeldItem()), "firework_rocket") && m.kit.wearElytra(ctx, w) {
			slog.Debug("elytra: rockets in hand at a jump, elytra on")
		}
	case airborne && inputHas(p, packet.InputFlagJumpPressedRaw) && m.kit.wearElytra(ctx, w):
		m.openNext = true
		slog.Debug("elytra: jump in the air, elytra on", "y", p.Position.Y()-EyeHeight)
	}
}

// hazardAhead names what the straight flight path hits within a second when it would hurt: a
// wall at speed, or the ground while sinking fast. A shallow touchdown is fine and says nothing.
func hazardAhead(w *World, feet, vel mgl32.Vec3) string {
	speed := vel.Len()
	if speed < 0.05 {
		return ""
	}
	n := int(speed*elytraWarnTicks/0.5) + 1 // half-block steps, so a thin wall is not skipped
	step := vel.Mul(elytraWarnTicks / float32(n))
	sideways := mgl32.Vec2{vel.X(), vel.Z()}.Len()
	prev := feet
	for i := 1; i <= n; i++ {
		at := feet.Add(step.Mul(float32(i)))
		if !solidAt(w, at) {
			prev = at
			continue
		}
		secs := float32(i) * elytraWarnTicks / float32(n) / 20
		if solidAt(w, mgl32.Vec3{at.X(), prev.Y(), at.Z()}) { // came in from the side: a wall
			if sideways >= elytraHardWall {
				return fmt.Sprintf("§c⚠ PULL UP: wall in %.1f s", secs)
			}
			return ""
		}
		if vel.Y() <= elytraHardSink {
			return fmt.Sprintf("§c⚠ Ground in %.1f s: level out", secs)
		}
		return ""
	}
	return ""
}

func solidAt(w *World, at mgl32.Vec3) bool {
	name, ok := w.Block(int32(floorF(at.X())), int32(floorF(at.Y())), int32(floorF(at.Z())))
	return ok && isSolidGround(name)
}

func (m *Elytra) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID { // moved by the server: the last inputs say nothing any more
			m.recent = m.recent[:0]
			m.eye, m.lastEye = mgl32.Vec3{}, mgl32.Vec3{}
		}
	case *packet.Respawn, *packet.ChangeDimension:
		if m.pilot != nil {
			m.endFlight(ctx, w, "Elytra: flight stopped (respawn or dimension change).")
		}
		m.recent = m.recent[:0]
		m.eye, m.lastEye = mgl32.Vec3{}, mgl32.Vec3{}
	}
	if m.pilot != nil {
		m.pilot.pup.onFlight(w, pk)
		if m.pilot.pup.onServer(w, pk) {
			return nil, true
		}
	}
	return pk, false
}

func (m *Elytra) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead && m.pilot != nil {
		m.endFlight(ctx, w, "Elytra: flight stopped, you died.")
	}
	if m.backSlot >= 0 && m.pilot == nil {
		m.returnSlot(ctx, w)
	}
	m.kit.tick(m, ctx, w)
	if w.Self.Gliding != m.wasGlide {
		m.wasGlide = w.Self.Gliding
		if !w.Self.Gliding {
			m.told = map[string]bool{}
		}
	}
	return m.drawHUD(ctx, w)
}

// returnSlot switches back to the item held before the rockets.
func (m *Elytra) returnSlot(ctx Ctx, w *World) {
	if m.backSlot >= 0 && w.Self.HeldSlot != m.backSlot {
		equipHotbarSlot(ctx, w, m.backSlot)
	}
	m.backSlot = -1
	w.Self.setSlotBorrow(slotBorrowElytra, false)
}

// statusLine is the flight summary for the web UI's Jobs panel and Home, "" when not flying.
func (m *Elytra) statusLine(w *World) string {
	feet, speed := m.feet(w), m.speed(w)
	var parts []string
	switch {
	case m.pilot != nil && m.pilot.towering:
		return fmt.Sprintf("Building a tower to jump off, %d of %d blocks", m.tower.col.Y-m.tower.base, m.tower.top-m.tower.base)
	case m.pilot != nil:
		feet, speed = m.pilot.pup.body.feet, m.pilot.speed()*20
		parts = append(parts, m.pilot.status())
	case w.Self.Gliding:
		parts = append(parts, "Gliding")
	default:
		return ""
	}
	parts = append(parts, fmt.Sprintf("%.0f blocks/s", speed), fmt.Sprintf("Y %.0f", feet.Y()))
	if m.pilot == nil {
		parts = append(parts, noseWord(m.pitch))
	}
	parts = append(parts, Count(w.CountItem("firework_rocket"), "rocket"))
	if left, maxDur, ok := wornElytraDurability(w); ok {
		parts = append(parts, fmt.Sprintf("elytra %d%%", left*100/maxDur))
	}
	return strings.Join(parts, ", ")
}

// noseWord says where the player looks, in green inside the band that glides furthest.
func noseWord(pitch float32) string {
	switch {
	case pitch >= 0 && pitch <= 2*elytraGlidePitch:
		return fmt.Sprintf("§anose %.0f° down (best glide)§e", pitch)
	case pitch > 0:
		return fmt.Sprintf("nose %.0f° down", pitch)
	default:
		return fmt.Sprintf("nose %.0f° up", -pitch)
	}
}

// drawHUD keeps the flight line on the action bar while gliding and clears it after.
func (m *Elytra) drawHUD(ctx Ctx, w *World) error {
	if !w.Self.Gliding || (!m.hud.Value && m.warning == "") {
		m.warned = false
		m.clearHUD(w)
		return nil
	}
	text := "§e" + m.statusLine(w)
	if m.warning != "" {
		text = m.warning
		if !m.warned { // a new warning: show it now, with a sound
			m.warned, m.hudWait = true, 0
			_ = ctx.SendToClient(&packet.PlaySound{SoundName: "note.bass", Position: w.Self.Pos, Volume: 1, Pitch: 1})
		}
	} else if m.warned {
		m.warned, m.hudWait = false, 0 // the way is clear again: back to the flight line at once
	}
	if m.hudWait > 0 {
		m.hudWait--
		return nil
	}
	m.hudWait = elytraHUDTicks
	if m.warning != "" {
		m.hudWait = elytraHUDTicks / 2
	}
	m.hudShown = true
	prio := ActionbarTask
	if m.warning != "" {
		prio = ActionbarWarn
	}
	return w.ShowActionbar(ctx, prio, text, 30, 5)
}

func (m *Elytra) clearHUD(w *World) {
	if m.hudShown {
		m.hudShown = false
		m.hudWait = 0
		w.ReleaseActionbar(ActionbarTask)
	}
}

// HandleCommand: .efly | .efly <x> <z> | .efly land | .efly stop. The session turns a waypoint's name into x and z.
func (m *Elytra) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	const usage = "Usage: .efly (fly where you look, again to stop) | .efly <x> <z> or .efly <waypoint> (fly there and land) | .efly land | .efly stop"
	pl := &elytraPilot{pup: newPuppet()}
	feet := m.feet(w)
	word := ""
	if len(args) == 1 {
		word = strings.ToLower(args[0]) // phone keyboards start with a capital
	}
	switch {
	case word == "stop" || word == "cancel" || len(args) == 0 && m.pilot != nil || word == "land" && m.pilot != nil && m.pilot.towering:
		if m.pilot == nil {
			return ctx.Say("Elytra: not flying.")
		}
		if up := m.tower.col.Y - m.tower.base; m.pilot.towering && up > 0 {
			m.endFlight(ctx, w, fmt.Sprintf("Elytra: stopped on a tower %s high. Dig down, or start again here to go on with it.", Count(int(up), "block")))
			return nil
		}
		m.endFlight(ctx, w, "Elytra: flight stopped. You have the controls.")
		return nil
	case word == "land":
		if m.pilot != nil {
			m.pilot.down = true
			return ctx.Say("Elytra: landing.")
		}
		if !w.Self.Gliding {
			return ctx.Say("Elytra: not flying.")
		}
		pl.down, pl.free = true, true
	case len(args) == 0:
		pl.free = true
	case len(args) == 2:
		x, errX := parseCoord(args[0], feet.X())
		z, errZ := parseCoord(args[1], feet.Z())
		if errX != nil || errZ != nil {
			return ctx.Say("Elytra: bad coordinates. " + usage)
		}
		pl.x, pl.z = float32(x)+0.5, float32(z)+0.5
	default:
		return ctx.Say(usage)
	}
	if err := m.canFly(w, pl); err != "" {
		return ctx.Say("Elytra: " + err)
	}
	if !m.Enabled() { // the manager holds its lock while a command runs: switch on directly
		_ = m.OnEnable(ctx, w)
		m.setEnabled(true)
	}
	if old := m.pilot; old != nil { // a new destination in the air: go on from here
		pl.pup, pl.phase, pl.pitch, pl.yaw, pl.crest, pl.hold = old.pup, old.phase, old.pitch, old.yaw, old.crest, old.pup.body.feet[1]
		pl.columns, pl.tower, pl.rising, pl.since, pl.used, pl.towering = old.columns, old.tower, old.rising, old.since, old.used, old.towering
		if pl.phase == pilotLand {
			pl.phase = pilotCruise
		}
		pl.best = float32(math.Inf(1))
	}
	if m.pilot == nil && w.Self.OnGround && !w.Self.Gliding && w.CountItem("firework_rocket") == 0 {
		m.tower, pl.towering = m.towerFor(w, pl, footCell(w, feet)), true
	}
	m.pilot = pl
	m.syncWorldState(w)
	m.told = map[string]bool{}
	if !elytraWorn(w) {
		m.kit.wearElytra(ctx, w)
	}
	if pl.towering {
		m.sayTower(ctx)
	}
	switch {
	case pl.down:
		return ctx.Say("Elytra: landing.")
	case pl.free:
		return ctx.Say("Elytra: flying where you look. Look up to climb, down to sink. .efly land to land, .efly to take over.")
	}
	d := float32(math.Hypot(float64(pl.x-feet.X()), float64(pl.z-feet.Z())))
	return ctx.Say(fmt.Sprintf("Elytra: flying to %d %d, %.0f blocks, %s. .efly stop to take over.",
		int(floorF(pl.x)), int(floorF(pl.z)), d, flightTime(d)))
}

// canFly says why a flight cannot start, or "".
func (m *Elytra) canFly(w *World, pl *elytraPilot) string {
	feet := m.feet(w)
	standing := w.Self.OnGround && !w.Self.Gliding
	_, floating := w.Effect(packet.EffectSlowFalling)
	at := posFromVec3(feet)
	in, _ := w.Block(at.X, at.Y, at.Z)
	switch {
	case w.Self.Dead:
		return "you are dead."
	case w.Self.Dimension == 1:
		return "there is no room to fly in the Nether: it needs open sky."
	case !elytraWorn(w) && findItem(w, "elytra", 0, len(w.Inventory)) < 0:
		return "no elytra worn or in your inventory."
	case !w.Self.Gliding && isLiquid(in):
		return "you are in " + plainName(strings.Replace(in, "flowing_", "", 1)) + ". Get out first."
	case standing && roofAbove(w, feet):
		return "there is a roof above you. Go outside first."
	case floating:
		return "Slow Falling makes the elytra crawl. Drink milk or wait until it ends."
	case m.otherMover(w) != "":
		return m.otherMover(w) + " is moving you; stop it first."
	case m.yield():
		return "VoidRescue is busy saving you."
	case standing && w.CountItem("firework_rocket") == 0:
		return m.noTower(w, pl, footCell(w, feet))
	}
	return ""
}

// roofAbove reports a known block that a takeoff would hit.
func roofAbove(w *World, feet mgl32.Vec3) bool {
	x, y, z := int32(floorF(feet.X())), int32(floorF(feet.Y())), int32(floorF(feet.Z()))
	for up := int32(2); up <= 60; up++ {
		if name, ok := w.Block(x, y+up, z); ok && isSolidGround(name) {
			return true
		}
	}
	return false
}

// endFlight stops the autopilot, says msg (if any) and gives the hand back.
func (m *Elytra) endFlight(ctx Ctx, w *World, msg string) {
	if m.pilot == nil {
		return
	}
	pup := m.pilot.pup
	if pup.engaged && pup.body.onGround {
		pup.release(ctx, w, w.Self.Yaw, w.Self.Pitch)
	}
	pup.engaged = false // in the air the client is in step already and glides on
	m.pilot = nil
	m.syncWorldState(w)
	m.returnSlot(ctx, w)
	if msg != "" {
		_ = ctx.Say(msg)
	}
}

// liveFlight reports the flight for the web UI: the status line, and whether a flight runs.
func (m *Elytra) liveFlight(w *World) (string, bool) {
	if !m.Enabled() {
		return "", false
	}
	return m.statusLine(w), m.pilot != nil
}

func countItem(w *World, sub string) int { return w.CountItem(sub) }
