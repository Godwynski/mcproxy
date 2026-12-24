package hack

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// minerYawTest is a live diagnostic (`.miner yawtest <mode> <yaw>`): it sends one client-bound
// MovePlayer with the given mode and records the yaw the client reports for the next 40 ticks, to
// find which mode actually turns the player's own camera.
type minerYawTest struct {
	mode   byte
	target float32
	ticks  int
	seen   []string
}

func (m *DiamondMiner) startYawTest(ctx Ctx, w *World, args []string) error {
	if w == nil || len(args) < 2 {
		return ctx.Say("Diamond Miner: the turn test needs a method from 0 to 3 and an angle.")
	}
	mode, err1 := strconv.Atoi(args[0])
	yaw, err2 := strconv.ParseFloat(args[1], 32)
	if err1 != nil || err2 != nil || mode < 0 || mode > 3 {
		return ctx.Say("Diamond Miner: the turn test needs a method from 0 to 3 and an angle.")
	}
	m.cancelPlan()
	m.setForward(ctx, w, false)
	if !m.Enabled() {
		m.setEnabled(true)
	}
	m.yawTest = &minerYawTest{mode: byte(mode), target: float32(yaw)}
	return ctx.SendToClient(&packet.MovePlayer{
		EntityRuntimeID: w.Self.RuntimeID, Position: w.Self.Pos,
		Pitch: w.Self.Pitch, Yaw: float32(yaw), HeadYaw: float32(yaw),
		Mode: byte(mode), OnGround: true, Tick: w.Self.Tick,
	})
}

func (m *DiamondMiner) stepYawTest(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	yt := m.yawTest
	yt.ticks++
	if yt.ticks%4 == 1 {
		yt.seen = append(yt.seen, fmt.Sprintf("%.1f", p.Yaw))
	}
	if yt.ticks < 40 {
		return
	}
	msg := fmt.Sprintf("yawtest mode=%d target=%.0f yaws=[%s]", yt.mode, yt.target, strings.Join(yt.seen, " "))
	slog.Info(msg)
	_ = ctx.Say(msg)
	m.yawTest = nil
	_ = m.OnDisable(ctx, w)
	m.setEnabled(false)
}

// minerWalkTest is a live diagnostic (`.miner walktest`): for each heading it servos the camera there,
// holds forward through the Walker for a fixed time and logs the displacement and the client's
// MoveVector, to check that "forward" really walks along the camera heading after a turn.
type minerWalkTest struct {
	yaws  []float32
	idx   int
	phase int // 0 turning, 1 holding, 2 settling
	ticks int
	start mgl32.Vec3
	moves []string
}

const (
	walkTestTurnTicks   = 40
	walkTestHoldTicks   = 12
	walkTestSettleTicks = 8
)

func (m *DiamondMiner) startWalkTest(ctx Ctx, w *World) error {
	if w == nil || m.walker == nil {
		return ctx.Say("walktest: needs the emulator walker")
	}
	m.cancelPlan()
	m.setForward(ctx, w, false)
	if !m.Enabled() {
		m.setEnabled(true)
	}
	m.walkTest = &minerWalkTest{yaws: []float32{0, 90, 180, -90, 0}}
	m.yaw.aim(0, 0)
	return nil
}

func (m *DiamondMiner) stepWalkTest(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	wt := m.walkTest
	wt.ticks++
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	switch wt.phase {
	case 0:
		m.yaw.aim(wt.yaws[wt.idx], 0)
		m.yawErr = m.yaw.track(ctx, w, p.Yaw, p.Tick)
		if m.yawErr <= yawServoTolDeg || wt.ticks >= walkTestTurnTicks {
			wt.phase, wt.ticks, wt.start, wt.moves = 1, 0, feet, nil
			m.setForward(ctx, w, true)
		}
	case 1:
		if wt.ticks%3 == 0 {
			wt.moves = append(wt.moves, fmt.Sprintf("(%.2f,%.2f)", p.MoveVector.X(), p.MoveVector.Y()))
		}
		if wt.ticks >= walkTestHoldTicks {
			m.setForward(ctx, w, false)
			wt.phase, wt.ticks = 2, 0
		}
	case 2:
		if wt.ticks < walkTestSettleTicks {
			return
		}
		d := feet.Sub(wt.start)
		dx, dz := cardinalForward(wt.yaws[wt.idx])
		msg := fmt.Sprintf("walktest yaw=%.0f (expect dx=%d dz=%d) got yaw=%.1f d=(%.2f,%.2f) move=%s",
			wt.yaws[wt.idx], dx, dz, p.Yaw, d.X(), d.Z(), strings.Join(wt.moves, " "))
		slog.Info(msg)
		_ = ctx.Say(msg)
		wt.idx++
		wt.phase, wt.ticks = 0, 0
		if wt.idx >= len(wt.yaws) {
			m.walkTest = nil
			_ = m.OnDisable(ctx, w)
			m.setEnabled(false)
		}
	}
}
