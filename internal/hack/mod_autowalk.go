package hack

import (
	"log/slog"
	"sync"
	"time"

	"mcproxy/internal/supervise"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Walker holds the game's walk-forward input down on the device running Minecraft (the MuMu
// emulator), so the client walks for real and nothing rubber-bands.
type Walker interface {
	HoldForward(on bool) error
}

// WalkRequest carries the active Bedrock input mode and configurable touch coordinates so
// a device Walker can hold forward without flipping Bedrock's input mode.
type WalkRequest struct {
	On        bool
	InputMode uint32  // packet.InputModeMouse, packet.InputModeTouch, etc. (0 = unknown)
	Mode      string  // "auto", "touch", "keyboard", or "keys"
	Keys      string  // Mode "keys": movement keys to hold, any of "WASDJ" (J = jump); "" releases all
	TouchX    float64 // normalized [0..1] screen X for touch DOWN
	TouchY    float64 // normalized [0..1] screen Y for touch DOWN
	TouchDrag float64 // normalized [0..1] upward drag for virtual joystick (0 = D-pad hold)
}

// ConfiguredWalker is an optional extension of Walker that accepts input-mode and touch
// coordinate settings. Walkers that only implement Walker continue to work via HoldForward.
type ConfiguredWalker interface {
	Walker
	HoldForwardWith(req WalkRequest) error
}

// autowalkStopTicks is how long forward input may be missing (after it was seen) before
// AutoWalk assumes the player let go of forward themselves and switches off.
const autowalkStopTicks = 4

// AutoWalk keeps walking forward until you press back, let go of forward, or toggle it again.
// With an emulator Walker it holds forward on the device (matching the client's touch or
// keyboard input mode so Bedrock doesn't flip modes); without one (or in packet mode) it
// injects forward input into PlayerAuthInput, which authoritative servers may correct.
type AutoWalk struct {
	*Base

	mode      *EnumSetting
	touchX    *FloatSetting
	touchY    *FloatSetting
	touchDrag *FloatSetting

	walker Walker
	mgr    *Manager
	onErr  func(error)

	sawForward bool
	missing    int
	stopping   bool
	holdActive bool

	ioMu         sync.Mutex // serialises device calls
	seqMu        sync.Mutex
	seq          uint64
	gen          uint64
	wantOn       bool
	lastHoldDone chan struct{}
}

func init() { Register(func() Module { return NewAutoWalk() }) }

// NewAutoWalk returns a disabled AutoWalk.
func NewAutoWalk() *AutoWalk {
	b := NewBase("autowalk", "AutoWalk", CatMovement,
		"Walks forward hands-free. Press back (S) or tap forward to stop. Bind it to a key or double-tap sneak.")
	return &AutoWalk{
		Base:      b,
		mode:      b.Enum("mode", "Input mode", "auto", "auto", "touch", "keyboard", "packet"),
		touchX:    b.Float("touch_x", "Touch X", 0.15, 0.01, 0.99, 0.01),
		touchY:    b.Float("touch_y", "Touch Y", 0.74, 0.01, 0.99, 0.01),
		touchDrag: b.Float("touch_drag", "Touch drag", 0.14, 0.0, 0.40, 0.01),
	}
}

// Transient: never resume walking on the next join.
func (m *AutoWalk) Transient() {}

func (m *AutoWalk) setManager(mgr *Manager) { m.mgr = mgr }

// SetWalker makes AutoWalk hold forward on the device instead of faking input.
// onErr (optional) receives device errors.
func (m *AutoWalk) SetWalker(w Walker, onErr func(error)) { m.walker, m.onErr = w, onErr }

func (m *AutoWalk) useWalker() bool {
	return m.walker != nil && m.mode.Value != "packet"
}

func (m *AutoWalk) walkRequest(on bool, w *World) WalkRequest {
	var inputMode uint32
	if w != nil {
		inputMode = w.Self.InputMode
	}
	return WalkRequest{
		On:        on,
		InputMode: inputMode,
		Mode:      m.mode.Value,
		TouchX:    m.touchX.Value,
		TouchY:    m.touchY.Value,
		TouchDrag: m.touchDrag.Value,
	}
}

func (m *AutoWalk) hold(ctx Ctx, req WalkRequest, enableGen uint64) {
	if m.walker == nil {
		return
	}
	done := make(chan struct{})
	m.seqMu.Lock()
	m.seq++
	seq := m.seq
	m.wantOn = req.On
	m.lastHoldDone = done
	m.seqMu.Unlock()
	go func() {
		defer close(done)
		_ = supervise.Run(slog.Default(), "autowalk.hold", func() error {
			m.ioMu.Lock()
			defer m.ioMu.Unlock()
			m.seqMu.Lock()
			latest := seq == m.seq
			m.seqMu.Unlock()
			if !latest {
				return nil // a newer request supersedes this one
			}
			var err error
			if cw, ok := m.walker.(ConfiguredWalker); ok {
				err = cw.HoldForwardWith(req)
			} else {
				err = m.walker.HoldForward(req.On)
			}
			if err != nil {
				if m.onErr != nil {
					m.onErr(err)
				}
				if req.On {
					if ctx != nil {
						_ = ctx.Say("AutoWalk error: " + err.Error())
					}
					m.stopSelfGen(enableGen)
				}
			}
			return nil
		})
	}()
}

// sessionClose waits briefly for any pending release call so a session disconnect or proxy
// shutdown doesn't leave forward held down on the emulator.
func (m *AutoWalk) sessionClose() {
	m.seqMu.Lock()
	done := m.lastHoldDone
	m.seqMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (m *AutoWalk) OnEnable(ctx Ctx, w *World) error {
	m.sawForward, m.missing, m.stopping = false, 0, false
	m.seqMu.Lock()
	m.gen++
	gen := m.gen
	m.seqMu.Unlock()
	if !m.useWalker() {
		m.holdActive = false
		return ctx.Say("AutoWalk on (packet mode: the server may pull you back). Press S to stop.")
	}
	m.holdActive = true
	m.hold(ctx, m.walkRequest(true, w), gen)
	return ctx.Say("AutoWalk on. Press S or tap forward to stop.")
}

func (m *AutoWalk) OnDisable(ctx Ctx, w *World) error {
	wasHeld := m.holdActive
	m.holdActive = false
	m.sawForward, m.missing, m.stopping = false, 0, false
	m.seqMu.Lock()
	m.gen++
	m.seqMu.Unlock()
	if wasHeld && m.walker != nil {
		m.hold(ctx, m.walkRequest(false, w), 0)
	}
	return nil
}

func (m *AutoWalk) stopSelf() {
	if m.stopping || m.mgr == nil {
		return
	}
	m.stopping = true
	m.seqMu.Lock()
	gen := m.gen
	m.seqMu.Unlock()
	m.stopSelfGen(gen)
}

func (m *AutoWalk) stopSelfGen(gen uint64) {
	if m.mgr == nil {
		return
	}
	go func() {
		_ = supervise.Run(slog.Default(), "autowalk.stopSelf", func() error {
			m.seqMu.Lock()
			same := m.gen == gen
			m.seqMu.Unlock()
			if !same {
				return nil
			}
			_ = m.mgr.SetEnabled(m.ID(), false) // hooks run under the manager lock
			return nil
		})
	}()
}

func (m *AutoWalk) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	if w.Self.Dead {
		m.stopSelf()
		return pk, false
	}
	back := (p.InputData.Present() && p.InputData.Len() > packet.InputFlagDown && p.InputData.Load(packet.InputFlagDown)) ||
		p.MoveVector.Y() < -0.5 || p.RawMoveVector.Y() < -0.5
	if back {
		m.stopSelf()
		return pk, false
	}
	forward := (p.InputData.Present() && p.InputData.Len() > packet.InputFlagUp && p.InputData.Load(packet.InputFlagUp)) ||
		p.MoveVector.Y() > 0.5 || p.RawMoveVector.Y() > 0.5 || p.AnalogueMoveVector.Y() > 0.5

	if m.holdActive {
		// The device holds forward. If forward input vanishes after we saw it, the player
		// released forward themselves, so follow them and switch off.
		if forward {
			m.sawForward, m.missing = true, 0
		} else if m.sawForward {
			if m.missing++; m.missing >= autowalkStopTicks {
				m.stopSelf()
			}
		}
		return pk, false
	}

	// Packet mode: make the server see forward input every tick.
	if p.InputData.Present() && p.InputData.Len() > packet.InputFlagUp {
		p.InputData.Set(packet.InputFlagUp)
	}
	p.MoveVector = mgl32.Vec2{p.MoveVector.X(), 1}
	p.RawMoveVector = mgl32.Vec2{p.RawMoveVector.X(), 1}
	if p.AnalogueMoveVector.Len() > 0 {
		p.AnalogueMoveVector = mgl32.Vec2{p.AnalogueMoveVector.X(), 1}
	}
	return p, false
}
