package hack

import (
	"fmt"
	"math"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	minerSelfTestCells = 3
	minerSelfTestTicks = 200 // per leg
)

// minerSelfTest (`.miner selftest`) checks packet movement on this server before a real run: the puppet
// walks 3 clear blocks out and back, and any server correction fails it. Nothing is dug or placed.
type minerSelfTest struct {
	origin, out mgl32.Vec2 // cell centres
	leg         int        // 0 out, 1 back
	ticks       int
	corrBase    int
	wasEnabled  bool
}

func (m *DiamondMiner) startSelfTest(ctx Ctx, w *World) error {
	switch {
	case w == nil || w.Self.Dead:
		return ctx.Say("Diamond Miner selftest: not while dead or disconnected.")
	case !m.packetMode():
		return ctx.Say("Diamond Miner selftest: tests packet movement; set movement to packet first.")
	case m.Enabled() && m.state != minerStateHalted:
		return ctx.Say("Diamond Miner selftest: stop the miner first (.miner stop).")
	}
	feet := selfFeetPos(w)
	g := liveWorldGrid{w: w}
	fx, fz := cardinalForward(w.Self.Yaw)
	dirs := [][2]int32{{fx, fz}, {-fz, fx}, {fz, -fx}, {-fx, -fz}} // ahead, sides, behind
	for _, d := range dirs {
		clear := miner.Standable(g, feet)
		for k := int32(1); k <= minerSelfTestCells && clear; k++ {
			clear = miner.Standable(g, miner.Pos{X: feet.X + d[0]*k, Y: feet.Y, Z: feet.Z + d[1]*k})
		}
		if !clear {
			continue
		}
		if m.pup == nil {
			m.pup = newPuppet()
		}
		end := miner.Pos{X: feet.X + d[0]*minerSelfTestCells, Z: feet.Z + d[1]*minerSelfTestCells}
		m.selfTest = &minerSelfTest{
			origin:     mgl32.Vec2{float32(feet.X) + 0.5, float32(feet.Z) + 0.5},
			out:        mgl32.Vec2{float32(end.X) + 0.5, float32(end.Z) + 0.5},
			corrBase:   m.pup.corrTotal,
			wasEnabled: m.Enabled(),
		}
		m.setEnabled(true)
		return ctx.Say(fmt.Sprintf("Diamond Miner selftest: walking %d blocks out and back...", minerSelfTestCells))
	}
	return ctx.Say("Diamond Miner selftest: need 3 clear, flat blocks in a straight line next to you.")
}

func (m *DiamondMiner) stepSelfTest(ctx Ctx, w *World, p *packet.PlayerAuthInput) packet.Packet {
	st := m.selfTest
	if !m.pup.engaged {
		m.pup.engage(w, p.Position, p.Yaw)
		st.corrBase = m.pup.corrTotal
	}
	target := st.out
	if st.leg == 1 {
		target = st.origin
	}
	out := m.pup.apply(ctx, w, p, puppetGoal{active: true, stop: true, target: target})
	st.ticks++
	f := m.pup.body.feet
	if (mgl32.Vec2{f[0], f[2]}).Sub(target).Len() < 0.1 && math.Abs(float64(m.pup.body.vel[0]))+math.Abs(float64(m.pup.body.vel[2])) < 0.01 {
		st.leg++
		st.ticks = 0
	}
	corrs := m.pup.corrTotal - st.corrBase
	switch {
	case corrs > 0:
		m.finishSelfTest(ctx, w, fmt.Sprintf("FAIL: the server corrected the movement %s. Don't use packet movement here; use keys.", Count(corrs, "time")))
	case m.pup.failed != "":
		m.finishSelfTest(ctx, w, "FAIL: "+m.pup.failed)
	case st.leg >= 2:
		m.finishSelfTest(ctx, w, "PASS: walked out and back with no server corrections.")
	case st.ticks > minerSelfTestTicks:
		m.finishSelfTest(ctx, w, "FAIL: did not arrive in time (blocked or lagging).")
	}
	return out
}

func (m *DiamondMiner) finishSelfTest(ctx Ctx, w *World, result string) {
	st := m.selfTest
	m.selfTest = nil
	m.lastSelfTest = result
	m.releasePuppet(ctx, w)
	if !st.wasEnabled {
		m.setEnabled(false)
	}
	if ctx != nil {
		_ = ctx.Say("Diamond Miner selftest " + result)
	}
}
