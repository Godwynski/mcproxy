package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Elytra helps with elytra flight. While you fly yourself it only shows things (speed, height,
// angle, rockets, warnings before walls and hard landings) and swaps elytras: it never changes
// the look or flags of your inputs, because the server re-simulates them and corrects your
// screen whenever its result differs from what your client predicted. That made gliding stutter
// (2026-12-18, Realm). Live on BDS with the real client: a changed look drew about 1.4 corrections
// a second, while a glide the server opened (the client follows it) and rockets drew 0-1. So only
// .efly (mod_elytra_pilot.go) changes the look; opening and rockets are opt-in helpers.
//
// Positions are never faked: server-authoritative movement corrects them and they never add
// distance (elytrabench drift mode).
type Elytra struct {
	*Base
	mgr *Manager

	hud, warn, autoOpen, autoRocket, keepHand, swapChest, spare *BoolSetting
	openAfter, minSpeed, cruiseY, maxRockets                    *IntSetting

	recent    []mgl32.Vec3 // eye positions of the last inputs, newest last
	airTop    float32      // highest feet Y since the player last stood or glided
	openWait  int          // inputs before the glide may be requested again
	sinceFire int          // inputs since the last rocket
	backSlot  int          // hotbar slot to go back to after rockets, -1 for none
	backWait  int          // ticks before going back
	pullUp    int          // inputs left of a wall-guard pull-up (autopilot only)
	fallJump  bool         // the player pressed jump during this fall, so opening the glide is theirs
	fallTried bool         // the glide was requested this fall; a second request would close it
	pitch     float32      // the player's own pitch in the last input
	warning   string       // what the flight path hits soon; shown instead of the flight line
	warned    bool         // the warning sound has played for the current warning
	openNext  bool         // the elytra was just swapped on for a takeoff: open the glide next input
	wasGlide  bool
	pilot     *elytraPilot
	kit       elytraKit
	hudShown  bool
	hudWait   int
	told      map[string]bool // one-time hints already said this flight
}

const (
	elytraHistory     = 6
	elytraOpenGap     = 10 // inputs between glide requests: the server's answer takes a round trip
	elytraRocketGap   = 20 // inputs between rockets at least
	elytraBackTicks   = 3  // ticks a rocket slot is held before switching back
	elytraPullUpTicks = 6
	elytraPullUpPitch = -40
	elytraFlarePitch  = -20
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
		"Shows speed, height and the best glide angle while you glide, warns before walls and hard landings, and swaps elytras. It does not steer while you fly yourself. To fly somewhere on its own, use Jobs → Elytra flight (.efly <x> <z>).")
	m := &Elytra{Base: b, backSlot: -1}
	b.Section("While you glide")
	m.hud = b.Bool("hud", "Show speed, height, angle and rockets", true)
	m.warn = b.Bool("warn", "Warn before walls and hard landings", true)
	// New ids on purpose: the old auto_open was on by default and saved as on.
	b.Section("Done for you")
	m.autoOpen = b.Bool("open_on_fall", "Open the elytra when you fall", false)
	m.openAfter = b.Int("fall_blocks", "After falling (blocks)", 8, 4, 30)
	m.autoRocket = b.Bool("auto_rocket", "Fire a rocket when you slow down", false)
	m.minSpeed = b.Int("min_speed", "Slow means under (blocks/s)", 20, 5, 60)
	m.keepHand = b.Bool("keep_hand", "Switch back to your item after a rocket", true)
	b.Section("Fly to (Jobs → Elytra flight)")
	m.cruiseY = b.Int("cruise_y", "Cruise height (Y)", 160, 70, 300)
	m.maxRockets = b.Int("max_rockets", "Rockets per flight at most", 64, 1, 512)
	b.Section("Elytra swap")
	m.swapChest = b.Bool("swap_chest", "Wear a chestplate when not flying (to fly: rockets in hand, jump, jump again)", false)
	m.spare = b.Bool("spare", "Swap in a spare elytra before it breaks", true)
	return m
}

func (m *Elytra) setManager(mgr *Manager) { m.mgr = mgr }

// Commands implements Commander: .efly flies somewhere, takes off, or stops.
func (m *Elytra) Commands() []string { return []string{".efly"} }

func (m *Elytra) OnEnable(_ Ctx, _ *World) error {
	m.recent, m.pullUp, m.openWait, m.sinceFire = m.recent[:0], 0, 0, elytraRocketGap
	m.told = map[string]bool{}
	return nil
}

func (m *Elytra) OnDisable(ctx Ctx, w *World) error {
	if m.pilot != nil {
		m.endFlight(ctx, w, "")
	}
	m.returnSlot(ctx, w)
	m.clearHUD(ctx)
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

// otherMover names a module that walks the player by packets, or "".
func (m *Elytra) otherMover() string {
	if m.mgr == nil {
		return ""
	}
	if pm, ok := m.mgr.byID["packetmove"].(*PacketMove); ok && pm.Enabled() && (pm.busy() || pm.minerMoving()) {
		return "PacketMove, DiamondMiner or AutoTunnel"
	}
	return ""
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

func setLook(p *packet.PlayerAuthInput, pitch, yaw float32) {
	p.Pitch, p.InteractPitch = pitch, pitch
	p.Yaw, p.HeadYaw, p.InteractYaw = yaw, yaw, yaw
}

func setPitch(p *packet.PlayerAuthInput, pitch float32) { p.Pitch, p.InteractPitch = pitch, pitch }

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

// OnClientPacket steers: the autopilot when flying somewhere, else the assists the player chose.
// The wall guard goes last so it can overrule any pitch.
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
	if m.yield() || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartGliding {
		return p, false
	}
	gliding := w.Self.Gliding
	m.warning = ""
	if m.pilot != nil {
		if done, msg := m.pilot.steer(m, ctx, w, p); done {
			m.endFlight(ctx, w, msg)
		}
		if gliding && m.pilot != nil && m.pilot.phase < pilotLand {
			m.guard(w, p)
		}
		return p, false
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
	if gliding && m.autoRocket.Value && p.Pitch < 25 && m.speed(w) < float32(m.minSpeed.Value) {
		if m.fire(ctx, w, p) {
			m.backWait = elytraBackTicks
		}
	}
	return p, false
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

// guard pulls up when a known solid block lies in the flight path within about a second.
func (m *Elytra) guard(w *World, p *packet.PlayerAuthInput) {
	if m.pullUp == 0 && wallAhead(w, m.feet(w), m.velocity()) {
		m.pullUp = elytraPullUpTicks
	}
	if m.pullUp > 0 {
		m.pullUp--
		setPitch(p, min(p.Pitch, elytraPullUpPitch))
	}
}

// wallAhead looks along the horizontal flight direction, a second of flight far (at least 6
// blocks), at feet and head height, for a known solid block.
func wallAhead(w *World, feet, vel mgl32.Vec3) bool {
	h := mgl32.Vec2{vel.X(), vel.Z()}
	speed := h.Len()
	if speed < 0.3 {
		return false
	}
	dir := h.Mul(1 / speed)
	reach := max(6, speed*20)
	for d := float32(1); d <= reach; d++ {
		x, z := feet.X()+dir.X()*d, feet.Z()+dir.Y()*d
		for dy := float32(0); dy <= 1; dy++ {
			if name, ok := w.Block(int32(floorF(x)), int32(floorF(feet.Y()+dy)), int32(floorF(z))); ok && isSolidGround(name) {
				return true
			}
		}
	}
	return false
}

// heightAboveGround is how far the feet are above the first known solid block below, looking at
// most limit blocks down; ok is false when nothing solid is known that close.
func heightAboveGround(w *World, feet mgl32.Vec3, limit int) (float32, bool) {
	x, z := int32(floorF(feet.X())), int32(floorF(feet.Z()))
	top := int32(floorF(feet.Y()))
	for y := top; y >= top-int32(limit); y-- {
		if name, ok := w.Block(x, y, z); ok && isSolidGround(name) {
			return feet.Y() - float32(y+1), true
		}
	}
	return 0, false
}

func (m *Elytra) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		if m.pilot != nil {
			m.endFlight(ctx, w, "Elytra: flight stopped (respawn or dimension change).")
		}
		m.recent = m.recent[:0]
	}
	return pk, false
}

func (m *Elytra) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead && m.pilot != nil {
		m.endFlight(ctx, w, "Elytra: flight stopped, you died.")
	}
	if m.backSlot >= 0 && m.pilot == nil {
		if m.backWait > 0 {
			m.backWait--
		} else {
			m.returnSlot(ctx, w)
		}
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
	if m.backSlot >= 0 && m.keepHand.Value && w.Self.HeldSlot != m.backSlot {
		equipHotbarSlot(ctx, w, m.backSlot)
	}
	m.backSlot = -1
	w.Self.setSlotBorrow(slotBorrowElytra, false)
}

// statusLine is the flight summary for the web UI's Jobs panel and Home, "" when not flying.
func (m *Elytra) statusLine(w *World) string {
	feet := m.feet(w)
	var parts []string
	switch {
	case m.pilot != nil:
		parts = append(parts, m.pilot.status(feet))
	case w.Self.Gliding:
		parts = append(parts, "Gliding")
	default:
		return ""
	}
	parts = append(parts, fmt.Sprintf("%.0f blocks/s", m.speed(w)), fmt.Sprintf("Y %.0f", feet.Y()))
	if m.pilot == nil {
		parts = append(parts, noseWord(m.pitch))
	}
	parts = append(parts, rocketsWord(countItem(w, "firework_rocket")))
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
		m.clearHUD(ctx)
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
	return ctx.SendToClient(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: text, RemainDuration: 30, FadeOutDuration: 5})
}

func (m *Elytra) clearHUD(ctx Ctx) {
	if m.hudShown {
		m.hudShown = false
		m.hudWait = 0
		_ = ctx.SendToClient(&packet.SetTitle{ActionType: packet.TitleActionClear})
	}
}

// HandleCommand: .efly <x> <z> | .efly up | .efly stop.
func (m *Elytra) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	usage := "Usage: .efly <x> <z> (fly there) | .efly up (take off) | .efly stop"
	if len(args) == 1 && (args[0] == "stop" || args[0] == "cancel") {
		if m.pilot == nil {
			return ctx.Say("Elytra: not flying anywhere.")
		}
		m.endFlight(ctx, w, "Elytra: flight stopped. You're still gliding: steer to land.")
		return nil
	}
	var pl *elytraPilot
	feet := m.feet(w)
	switch {
	case len(args) == 1 && args[0] == "up":
		pl = &elytraPilot{takeoffOnly: true}
	case len(args) == 2:
		x, errX := parseCoord(args[0], feet.X())
		z, errZ := parseCoord(args[1], feet.Z())
		if errX != nil || errZ != nil {
			return ctx.Say("Elytra: bad coordinates. " + usage)
		}
		pl = &elytraPilot{x: float32(x) + 0.5, z: float32(z) + 0.5}
	default:
		if m.pilot != nil {
			return ctx.Say("Elytra: " + m.pilot.status(feet) + ". " + usage)
		}
		return ctx.Say(usage)
	}
	if err := m.canFly(w, pl.takeoffOnly); err != "" {
		return ctx.Say("Elytra: " + err)
	}
	if !m.Enabled() { // the manager holds its lock while a command runs: switch on directly
		_ = m.OnEnable(ctx, w)
		m.setEnabled(true)
	}
	if m.pilot != nil {
		m.endFlight(ctx, w, "")
	}
	pl.best, pl.phase = float32(math.Inf(1)), pilotTakeoff
	if w.Self.Gliding {
		pl.phase = pilotClimb
	}
	m.pilot = pl
	m.told = map[string]bool{}
	if !elytraWorn(w) {
		m.kit.wearElytra(ctx, w)
	}
	if pl.takeoffOnly {
		return ctx.Say("Elytra: taking off.")
	}
	return ctx.Say(fmt.Sprintf("Elytra: flying to %d %d (%.0f blocks) at Y %d. .efly stop to take over.",
		int(floorF(pl.x)), int(floorF(pl.z)), pl.distance(feet), m.cruiseY.Value))
}

// canFly says why a flight cannot start, or "".
func (m *Elytra) canFly(w *World, takeoffOnly bool) string {
	switch {
	case w.Self.Dead:
		return "you are dead."
	case !takeoffOnly && w.Self.Dimension == 1:
		return "flying somewhere works in the Overworld and the End, not the Nether (too many walls). .efly up still takes off."
	case !elytraWorn(w) && findItem(w, "elytra", 0, len(w.Inventory)) < 0:
		return "no elytra worn or in your inventory."
	case countItem(w, "firework_rocket") == 0:
		return "no firework rockets: it needs them to take off and climb."
	case m.otherMover() != "":
		return m.otherMover() + " is moving you; stop it first."
	case m.yield():
		return "VoidRescue is busy saving you."
	}
	return ""
}

// endFlight stops the autopilot, says msg (if any) and gives the hand back.
func (m *Elytra) endFlight(ctx Ctx, w *World, msg string) {
	m.pilot = nil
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

func countItem(w *World, sub string) int {
	n := 0
	for _, it := range w.Inventory {
		if strings.Contains(w.ItemName(it), sub) {
			n += int(it.Stack.Count)
		}
	}
	return n
}
