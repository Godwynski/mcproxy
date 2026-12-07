package hack

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// PacketMove walks the player by packets (the puppet, see puppet.go): ".goto x y z" pathfinds through
// open space and walks there, ".nudge <dir> [n]" walks n blocks in a straight line. The user can keep
// looking around (or touch anything) without changing where it goes.
type PacketMove struct {
	*Base
	sync *EnumSetting

	pup        *puppet
	mgr        *Manager
	route      []miner.Step
	idx        int
	line       bool // straight-line nudge toward lineTo
	lineTo     mgl32.Vec2
	label      string
	bestDist   float32
	bestIdx    int
	stuckTicks int

	clientYaw, clientPitch float32
}

const packetMoveStuckTicks = 60 // no progress for this long -> give up

func init() { Register(func() Module { return NewPacketMove() }) }

// NewPacketMove returns a disabled PacketMove module. Its commands enable it as needed.
func NewPacketMove() *PacketMove {
	b := NewBase("packetmove", "PacketMove", CatMovement,
		"Walk by packets: .goto x y z (pathfinds), .nudge north|south|east|west|forward|back|left|right [blocks], .goto stop. Mouse and touch can't steer it.")
	return &PacketMove{Base: b, pup: newPuppet(),
		sync: b.Enum("sync", "Client view sync", "correct", "correct", "reset", "none")}
}

// Transient keeps PacketMove off on join.
func (m *PacketMove) Transient() {}

func (m *PacketMove) setManager(mgr *Manager) { m.mgr = mgr }

func (m *PacketMove) Commands() []string { return []string{".goto", ".nudge"} }

func (m *PacketMove) busy() bool { return m.route != nil || m.line }

func (m *PacketMove) liveStatus() string {
	if !m.busy() {
		return m.pup.status
	}
	return m.label + ": " + m.pup.liveStatus()
}

// minerMoving reports whether the DiamondMiner currently owns movement.
func (m *PacketMove) minerMoving() bool {
	if m.mgr == nil {
		return false
	}
	if mod, ok := m.mgr.byID["diamondminer"]; ok {
		if dm, ok := mod.(*DiamondMiner); ok && dm.Enabled() && dm.state != minerStateHalted {
			return true
		}
	}
	if mod, ok := m.mgr.byID["autotunnel"]; ok {
		if at, ok := mod.(*AutoTunnel); ok && at.Enabled() && at.state != tunnelStateHalted {
			return true
		}
	}
	if mod, ok := m.mgr.byID["freecam"]; ok && mod.Enabled() {
		return true
	}
	return false
}

func (m *PacketMove) HandleCommand(ctx Ctx, w *World, cmd string, args []string) error {
	if len(args) == 1 && (args[0] == "stop" || args[0] == "cancel") {
		m.finish(ctx, w, "stopped")
		return nil
	}
	if m.minerMoving() {
		return ctx.Say("PacketMove: DiamondMiner or Freecam is controlling movement; stop it first.")
	}
	feet := w.Self.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0})
	if m.pup.engaged {
		feet = m.pup.body.feet
	}
	switch cmd {
	case ".goto":
		if len(args) != 3 {
			return ctx.Say("Usage: .goto <x> <y> <z> (~ for relative) | .goto stop")
		}
		var goal [3]int32
		for i, a := range args {
			v, err := parseCoord(a, feet[i])
			if err != nil {
				return ctx.Say("PacketMove: bad coordinate " + a)
			}
			goal[i] = v
		}
		start := minerFeetOf(feet)
		g := miner.Pos{X: goal[0], Y: goal[1], Z: goal[2]}
		plan, ok := miner.PlanTo(walkOnlyGrid{liveWorldGrid{w: w}}, start, miner.Pos{Z: 1}, g, miner.DefaultOptions())
		if !ok {
			return ctx.Say(fmt.Sprintf("PacketMove: no walkable path to %d %d %d (it never digs)", g.X, g.Y, g.Z))
		}
		m.route, m.idx, m.line = plan.Steps, 0, false
		m.label = fmt.Sprintf("goto %d %d %d", g.X, g.Y, g.Z)
		if len(plan.Steps) == 0 {
			m.route = []miner.Step{{Feet: g}}
		}
	case ".nudge":
		if len(args) < 1 || len(args) > 2 {
			return ctx.Say("Usage: .nudge north|south|east|west|forward|back|left|right [blocks]")
		}
		n := 1.0
		if len(args) == 2 {
			v, err := strconv.ParseFloat(args[1], 64)
			if err != nil || v <= 0 || v > 64 {
				return ctx.Say("PacketMove: blocks must be 0-64")
			}
			n = v
		}
		yaw, ok := nudgeYaw(args[0], w.Self.Yaw)
		if !ok {
			return ctx.Say("PacketMove: unknown direction " + args[0])
		}
		r := float64(yaw) * math.Pi / 180
		from := mgl32.Vec2{float32(math.Floor(float64(feet[0]))) + 0.5, float32(math.Floor(float64(feet[2]))) + 0.5}
		m.lineTo = from.Add(mgl32.Vec2{float32(-math.Sin(r) * n), float32(math.Cos(r) * n)})
		m.route, m.line = nil, true
		m.label = fmt.Sprintf("nudge %s %g", args[0], n)
	}
	m.pup.sync = m.sync.Value
	m.bestDist, m.bestIdx, m.stuckTicks = float32(math.MaxFloat32), -1, 0
	if !m.Enabled() {
		m.setEnabled(true)
	}
	return ctx.Say("PacketMove: " + m.label)
}

// nudgeYaw maps a direction word to a world yaw (Bedrock: south +Z = 0, west -X = 90).
func nudgeYaw(dir string, camYaw float32) (float32, bool) {
	switch strings.ToLower(dir) {
	case "south", "s":
		return 0, true
	case "west", "w":
		return 90, true
	case "north", "n":
		return 180, true
	case "east", "e":
		return -90, true
	case "forward", "f":
		return snapCardinalYaw(camYaw), true
	case "back", "b":
		return wrapYaw(snapCardinalYaw(camYaw) + 180), true
	case "left", "l":
		return wrapYaw(snapCardinalYaw(camYaw) - 90), true
	case "right", "r":
		return wrapYaw(snapCardinalYaw(camYaw) + 90), true
	}
	return 0, false
}

// parseCoord reads an absolute block coordinate or a "~" / "~n" relative one.
func parseCoord(s string, cur float32) (int32, error) {
	base := float64(0)
	if strings.HasPrefix(s, "~") {
		base = math.Floor(float64(cur))
		s = strings.TrimPrefix(s, "~")
		if s == "" {
			return int32(base), nil
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return int32(math.Floor(base + v)), nil
}

func minerFeetOf(feet mgl32.Vec3) miner.Pos {
	return miner.Pos{X: int32(math.Floor(float64(feet[0]))), Y: int32(math.Floor(float64(feet[1]) + 1e-3)), Z: int32(math.Floor(float64(feet[2])))}
}

// walkOnlyGrid makes every breakable block unbreakable, so plans only use open space.
type walkOnlyGrid struct{ g miner.Grid }

func (g walkOnlyGrid) Class(p miner.Pos) miner.Class {
	switch c := g.g.Class(p); c {
	case miner.Solid, miner.Ore, miner.Falling:
		return miner.Unbreakable
	default:
		return c
	}
}

func (g walkOnlyGrid) BreakTicks(miner.Pos) int { return 0 }

func (m *PacketMove) OnEnable(Ctx, *World) error { return nil }

func (m *PacketMove) OnDisable(ctx Ctx, w *World) error {
	m.route, m.line = nil, false
	if m.pup.engaged {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
	return nil
}

func (m *PacketMove) OnTick(Ctx, *World) error { return nil }

// finish ends the walk and hands control back.
func (m *PacketMove) finish(ctx Ctx, w *World, why string) {
	wasBusy := m.busy()
	m.route, m.line = nil, false
	if m.pup.engaged {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
	f := m.pup.body.feet
	m.pup.status = fmt.Sprintf("%s %s at (%.1f, %.1f, %.1f)", m.label, why, f[0], f[1], f[2])
	if wasBusy && ctx != nil {
		_ = ctx.Say("PacketMove: " + m.pup.status)
	}
}

func (m *PacketMove) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.busy() {
		return pk, false
	}
	if w.Self.Dead || m.minerMoving() {
		m.finish(ctx, w, "interrupted")
		return pk, false
	}
	if !m.pup.engaged {
		m.pup.engage(w, p.Position, p.Yaw)
	}
	feet := m.pup.body.feet
	var g puppetGoal
	var dist, progress float32 // distance to the end; to the current waypoint (for stuck detection)
	if m.line {
		g = puppetGoal{active: true, target: m.lineTo, stop: true}
		dist = m.lineTo.Sub(mgl32.Vec2{feet[0], feet[2]}).Len()
		progress = dist
	} else {
		cell := minerFeetOf(feet)
		for m.idx < len(m.route)-1 && cell == m.route[m.idx].Feet {
			m.idx++
		}
		step := m.route[m.idx]
		var next *miner.Step
		if m.idx+1 < len(m.route) {
			next = &m.route[m.idx+1]
		}
		g = routeGoal(feet, step, next)
		progress = g.target.Sub(mgl32.Vec2{feet[0], feet[2]}).Len()
		if m.idx > m.bestIdx {
			m.bestIdx, m.bestDist = m.idx, float32(math.MaxFloat32)
		}
		end := m.route[len(m.route)-1].Feet
		dist = mgl32.Vec3{float32(end.X) + 0.5, float32(end.Y), float32(end.Z) + 0.5}.Sub(feet).Len()
	}
	out := m.pup.apply(ctx, w, p, g)
	if m.pup.failed != "" {
		m.finish(ctx, w, "rejected by the server ("+m.pup.failed+")")
		return out, false
	}
	if progress < m.bestDist-0.01 {
		m.bestDist, m.stuckTicks = progress, 0
	} else if m.stuckTicks++; m.stuckTicks > packetMoveStuckTicks {
		m.finish(ctx, w, "stuck")
		return out, false
	}
	v := m.pup.body.vel
	if dist <= puppetArriveDist+0.02 && math.Abs(float64(v[0]))+math.Abs(float64(v[2])) < 0.01 && m.pup.body.onGround {
		m.finish(ctx, w, "arrived")
	}
	return out, false
}

func (m *PacketMove) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.pup.onServer(w, pk) {
		return nil, true
	}
	return pk, false
}
