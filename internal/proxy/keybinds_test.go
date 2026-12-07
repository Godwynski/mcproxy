package proxy

import (
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/keybind"
)

func sneakInput(tick uint64, held bool) *packet.PlayerAuthInput {
	in := protocol.NewInputFlags(packet.InputFlagCount)
	if held {
		in.Set(packet.InputFlagSneakDown)
		in.Set(packet.InputFlagSneaking)
	}
	return &packet.PlayerAuthInput{Tick: tick, InputData: in}
}

func TestSneakDoubleTapRunsBoundAction(t *testing.T) {
	store, _ := keybind.Open("")
	p := &Proxy{}
	p.SetBinds(store)
	var ran []string
	s := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sneakAction: p.sneakAction,
		gestureRun: func(line string) error { ran = append(ran, line); return nil }}

	for _, in := range []*packet.PlayerAuthInput{sneakInput(1, true), sneakInput(2, false), sneakInput(4, true)} {
		s.observeSneakGesture(in)
	}
	if len(ran) != 1 || ran[0] != ".t autowalk" {
		t.Fatalf("ran = %v, want [.t autowalk] (default gesture)", ran)
	}
	// Holding sneak (one long press) never fires.
	for tick := uint64(20); tick < 40; tick++ {
		s.observeSneakGesture(sneakInput(tick, true))
	}
	if len(ran) != 1 {
		t.Fatalf("long sneak fired: %v", ran)
	}
	// Gesture off.
	if err := p.SetSneakBind(""); err != nil {
		t.Fatal(err)
	}
	for _, in := range []*packet.PlayerAuthInput{sneakInput(50, false), sneakInput(51, true), sneakInput(52, false), sneakInput(53, true)} {
		s.observeSneakGesture(in)
	}
	if len(ran) != 1 {
		t.Fatalf("disabled gesture fired: %v", ran)
	}
	// Errors are logged, not returned (the session must keep running).
	_ = p.SetSneakBind(".panic")
	s.gestureRun = func(string) error { return errors.New("boom") }
	for _, in := range []*packet.PlayerAuthInput{sneakInput(60, false), sneakInput(61, true), sneakInput(62, false), sneakInput(63, true)} {
		s.observeSneakGesture(in)
	}
}

func authWithFlags(tick uint64, mode uint32, flags ...int) *packet.PlayerAuthInput {
	in := protocol.NewInputFlags(packet.InputFlagCount)
	for _, f := range flags {
		in.Set(f)
	}
	return &packet.PlayerAuthInput{Tick: tick, InputMode: mode, InputData: in}
}

func TestSneakDoubleTapTouchToggleAndRawFlags(t *testing.T) {
	store, _ := keybind.Open("")
	p := &Proxy{}
	p.SetBinds(store)

	// Case 1: Bedrock 1.26 raw flags on Touch toggle-sneak.
	// Tap 1 toggles crouch ON (Sneaking=true, SneakDown=true, SneakPressedRaw=true).
	// Tap 2 toggles crouch OFF (Sneaking=false, SneakDown=false, SneakPressedRaw=true) -> fires on Tap 2
	// and leaves the player standing!
	var ran []string
	s := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sneakAction: p.sneakAction,
		gestureRun: func(line string) error { ran = append(ran, line); return nil }}
	for _, pk := range []*packet.PlayerAuthInput{
		authWithFlags(1, packet.InputModeTouch, packet.InputFlagSneakPressedRaw, packet.InputFlagSneakReleasedRaw, packet.InputFlagSneakDown, packet.InputFlagSneaking, packet.InputFlagStartSneaking),
		authWithFlags(2, packet.InputModeTouch, packet.InputFlagSneakDown, packet.InputFlagSneaking),
		authWithFlags(3, packet.InputModeTouch, packet.InputFlagSneakDown, packet.InputFlagSneaking),
		authWithFlags(5, packet.InputModeTouch, packet.InputFlagSneakPressedRaw, packet.InputFlagSneakReleasedRaw, packet.InputFlagStopSneaking),
	} {
		s.observeSneakGesture(pk)
	}
	if len(ran) != 1 || ran[0] != ".t autowalk" {
		t.Fatalf("touch raw double-tap ran = %v, want [.t autowalk]", ran)
	}
	// Holding sneak on KBM with raw flags never double-fires.
	for tick := uint64(20); tick < 30; tick++ {
		flags := []int{packet.InputFlagSneakCurrentRaw, packet.InputFlagSneakDown, packet.InputFlagSneaking}
		if tick == 20 {
			flags = append(flags, packet.InputFlagSneakPressedRaw, packet.InputFlagStartSneaking)
		}
		s.observeSneakGesture(authWithFlags(tick, packet.InputModeMouse, flags...))
	}
	s.observeSneakGesture(authWithFlags(30, packet.InputModeMouse, packet.InputFlagSneakReleasedRaw, packet.InputFlagStopSneaking))
	if len(ran) != 1 {
		t.Fatalf("holding sneak with raw flags fired: %v", ran)
	}

	// Case 2: Touch mode without raw flags, using InputFlagSneakToggleDown.
	ran = nil
	s2 := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sneakAction: p.sneakAction,
		gestureRun: func(line string) error { ran = append(ran, line); return nil }}
	for _, pk := range []*packet.PlayerAuthInput{
		authWithFlags(1, packet.InputModeTouch, packet.InputFlagSneakToggleDown, packet.InputFlagSneaking),
		authWithFlags(2, packet.InputModeTouch, packet.InputFlagSneaking),
		authWithFlags(4, packet.InputModeTouch, packet.InputFlagSneakToggleDown),
	} {
		s2.observeSneakGesture(pk)
	}
	if len(ran) != 1 {
		t.Fatalf("touch toggle flag double-tap ran = %v, want 1", ran)
	}

	// Case 3: Touch mode without raw or toggle flags (StartSneaking on tap 1, StopSneaking on tap 2).
	ran = nil
	s3 := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sneakAction: p.sneakAction,
		gestureRun: func(line string) error { ran = append(ran, line); return nil }}
	for _, pk := range []*packet.PlayerAuthInput{
		authWithFlags(1, packet.InputModeTouch, packet.InputFlagStartSneaking, packet.InputFlagSneaking),
		authWithFlags(2, packet.InputModeTouch, packet.InputFlagSneaking),
		authWithFlags(5, packet.InputModeTouch, packet.InputFlagStopSneaking),
	} {
		s3.observeSneakGesture(pk)
	}
	if len(ran) != 1 {
		t.Fatalf("touch start/stop double-tap ran = %v, want 1", ran)
	}

	// Case 4: KBM mode short single Shift hold (StartSneaking -> StopSneaking) must NOT fire!
	ran = nil
	s4 := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sneakAction: p.sneakAction,
		gestureRun: func(line string) error { ran = append(ran, line); return nil }}
	for _, pk := range []*packet.PlayerAuthInput{
		authWithFlags(1, packet.InputModeMouse, packet.InputFlagStartSneaking, packet.InputFlagSneakDown, packet.InputFlagSneaking),
		authWithFlags(2, packet.InputModeMouse, packet.InputFlagSneakDown, packet.InputFlagSneaking),
		authWithFlags(4, packet.InputModeMouse, packet.InputFlagStopSneaking),
	} {
		s4.observeSneakGesture(pk)
	}
	if len(ran) != 0 {
		t.Fatalf("single KBM sneak hold fired double-tap: %v", ran)
	}
}

func TestProxyKeybindAPI(t *testing.T) {
	p := &Proxy{}
	if _, _, err := p.Keybinds(); err == nil {
		t.Fatal("keybinds without a store must error")
	}
	if _, err := p.BindKey("fly", "F1"); err == nil {
		t.Fatal("BindKey without a store must error")
	}
	store, _ := keybind.Open(filepath.Join(t.TempDir(), "binds.json"))
	p.SetBinds(store)
	key, err := p.BindKey("fly", "ctrl+f")
	if err != nil || key != "Ctrl+F" {
		t.Fatalf("BindKey = %q %v", key, err)
	}
	b, supported, err := p.Keybinds()
	if err != nil || b.Keys["Ctrl+F"] != "fly" || supported != keybind.Supported() {
		t.Fatalf("Keybinds = %+v %v %v", b, supported, err)
	}
	if err := p.UnbindKey("Ctrl+F"); err != nil {
		t.Fatal(err)
	}
	if b, _, _ := p.Keybinds(); b.Keys["Ctrl+F"] != "" {
		t.Fatal("unbind failed")
	}
	if err := p.RunBind("killaura"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("RunBind with nobody online = %v, want ErrNotInGame", err)
	}
	if err := p.RunBind(""); err != nil {
		t.Fatalf("empty bind should be a no-op: %v", err)
	}
}
