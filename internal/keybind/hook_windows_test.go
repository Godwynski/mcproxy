//go:build windows

package keybind

import (
	"context"
	"testing"
	"time"
)

var procKeybdEvent = user32.NewProc("keybd_event")

func pressKey(vk byte) {
	procKeybdEvent.Call(uintptr(vk), 0, 0, 0)
	procKeybdEvent.Call(uintptr(vk), 0, 2, 0) // KEYEVENTF_KEYUP
}

// Installs the real low-level hook and injects an F24 press (a key nothing else uses).
func TestRunHookFiresBoundKey(t *testing.T) {
	s, _ := Open("")
	if _, err := s.Bind("testaction", "F24"); err != nil {
		t.Fatal(err)
	}
	m := &Matcher{Lookup: s.Lookup, Bound: s.Bound, IsTarget: func() bool { return true }, Mods: CurrentMods}
	fired := make(chan string, 4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, m, func(a string) { fired <- a }) }()
	time.Sleep(200 * time.Millisecond) // let the hook install

	pressKey(0x87) // F24
	select {
	case a := <-fired:
		if a != "testaction" {
			t.Fatalf("fired %q", a)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hook never fired for F24 (no interactive desktop?)")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
