package proxy

import (
	"errors"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/hack"
	"mcproxy/internal/keybind"
)

// SetBinds sets the keybind store used by the launcher and the double-tap-sneak gesture.
func (p *Proxy) SetBinds(s *keybind.Store) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.binds = s
}

// SetWalker lets AutoWalk hold W on the emulator instead of faking input.
func (p *Proxy) SetWalker(w hack.Walker) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.walker = w
}

// SetEmergencyShutdown registers a callback used by safety modules (such as AutoTotem on_pop_quit)
// to gracefully shut down the proxy after disconnecting the player.
func (p *Proxy) SetEmergencyShutdown(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.emergencyShutdown = fn
}

func (p *Proxy) emergencyShutdownFunc() func() {
	p.mu.RLock()
	fn := p.emergencyShutdown
	p.mu.RUnlock()
	return fn
}

// Walker returns the configured AutoWalk device walker, or nil if none is wired.
func (p *Proxy) Walker() hack.Walker {
	return p.walkerOrNil()
}

func (p *Proxy) walkerOrNil() hack.Walker {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.walker
}

func (p *Proxy) bindStore() (*keybind.Store, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.binds == nil {
		return nil, errors.New("keybinds are not set up")
	}
	return p.binds, nil
}

func (p *Proxy) sneakAction() string {
	s, err := p.bindStore()
	if err != nil {
		return ""
	}
	return s.SneakAction()
}

// Keybinds returns the saved binds and whether PC hotkeys work on this OS.
func (p *Proxy) Keybinds() (keybind.Binds, bool, error) {
	s, err := p.bindStore()
	if err != nil {
		return keybind.Binds{}, false, err
	}
	return s.Snapshot(), keybind.Supported(), nil
}

// BindKey binds action (module id or dot-command) to key; an empty key unbinds the action.
// It returns the canonical key.
func (p *Proxy) BindKey(action, key string) (string, error) {
	s, err := p.bindStore()
	if err != nil {
		return "", err
	}
	return s.Bind(action, key)
}

// UnbindKey removes the bind on key.
func (p *Proxy) UnbindKey(key string) error {
	s, err := p.bindStore()
	if err != nil {
		return err
	}
	return s.Unbind(key)
}

// SetSneakBind sets the double-tap-sneak action ("" = off).
func (p *Proxy) SetSneakBind(action string) error {
	s, err := p.bindStore()
	if err != nil {
		return err
	}
	return s.SetSneakDoubleTap(action)
}

// RunBind runs a bind action in the live session (a module id toggles it).
func (p *Proxy) RunBind(action string) error {
	line := keybind.ActionLine(action)
	if line == "" {
		return nil
	}
	return p.RunCommand(line)
}

func hasInputFlag(pk *packet.PlayerAuthInput, flag int) bool {
	return pk.InputData.Present() && pk.InputData.Len() > flag && pk.InputData.Load(flag)
}

// observeSneakGesture runs the double-tap-sneak bind. It reads the client's own input before
// any hack (SafeWalk, for one) rewrites the sneak flags.
//
// On Bedrock 1.26, touch sneak is a toggle button (tap 1 = crouch ON, tap 2 = crouch OFF)
// whereas keyboard sneak is usually hold-to-crouch. Preferring InputFlagSneakPressedRaw (and
// touch toggle transitions when raw flags aren't present) lets double-tapping crouch fire
// reliably in both Touch and KBM modes, and leaves touch players standing after the 2nd tap.
func (s *session) observeSneakGesture(pk *packet.PlayerAuthInput) {
	if s.sneakAction == nil || !pk.InputData.Present() || pk.InputData.Len() <= packet.InputFlagSneakDown {
		return
	}

	if pk.InputMode != s.lastSneakMode {
		s.lastSneakMode = pk.InputMode
		s.sawRawSneak = false
		s.sawToggleSneak = false
	}

	rawPressed := hasInputFlag(pk, packet.InputFlagSneakPressedRaw)
	rawReleased := hasInputFlag(pk, packet.InputFlagSneakReleasedRaw)
	rawCurrent := hasInputFlag(pk, packet.InputFlagSneakCurrentRaw)
	if rawPressed || rawReleased || rawCurrent {
		s.sawRawSneak = true
	}

	var fired bool
	switch {
	case s.sawRawSneak:
		if rawPressed {
			fired = s.sneakTap.ObservePress(pk.Tick)
		}
	case hasInputFlag(pk, packet.InputFlagSneakToggleDown) || s.sawToggleSneak:
		s.sawToggleSneak = true
		fired = s.sneakTap.Observe(pk.Tick, hasInputFlag(pk, packet.InputFlagSneakToggleDown))
	case pk.InputMode == packet.InputModeTouch:
		// Touch sneak without raw/toggle flags: each tap alternates StartSneaking / StopSneaking.
		if hasInputFlag(pk, packet.InputFlagStartSneaking) || hasInputFlag(pk, packet.InputFlagStopSneaking) {
			fired = s.sneakTap.ObservePress(pk.Tick)
		} else {
			fired = s.sneakTap.Observe(pk.Tick, hasInputFlag(pk, packet.InputFlagSneakDown))
		}
	default:
		held := hasInputFlag(pk, packet.InputFlagSneakDown) || hasInputFlag(pk, packet.InputFlagStartSneaking)
		fired = s.sneakTap.Observe(pk.Tick, held)
	}
	if !fired {
		return
	}

	action := strings.TrimSpace(s.sneakAction())
	if action == "" {
		return
	}
	run := s.command
	if s.gestureRun != nil {
		run = s.gestureRun
	}
	if err := run(keybind.ActionLine(action)); err != nil {
		s.log.Warn("sneak gesture", "action", action, "err", err)
	}
}
