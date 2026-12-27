package launcher

import (
	"strings"
	"sync"
	"testing"

	"mcproxy/internal/hack"
)

// A release that never reached the emulator leaves the key or finger down, so the next one must try again.
func TestMuMuReleaseIsRetriedAfterAdbFails(t *testing.T) {
	for kind, want := range map[string]string{"touch": "motionevent UP 100 200", "keyboard": "sendevent /dev/input/event9 1 17 0"} {
		t.Run(kind, func(t *testing.T) {
			var mu sync.Mutex
			var shell []string
			kb, fail := "event9", true
			m := fakeKeyMuMu(&kb, &shell, &mu, &fail)
			m.walkKind, m.walkDev, m.walkX, m.walkY = kind, "event9", 100, 200
			release := func() error { return m.HoldForwardWith(hack.WalkRequest{On: false}) }

			if err := release(); err == nil || m.walkKind != kind {
				t.Fatalf("failed release: err=%v walkKind=%q, want it still held", err, m.walkKind)
			}
			fail = false
			if err := release(); err != nil || len(shell) != 1 || !strings.Contains(shell[0], want) {
				t.Fatalf("retry: err=%v sent %q, want %q", err, shell, want)
			}
			if err := release(); err != nil || len(shell) != 1 || m.walkKind != "" {
				t.Fatalf("after it worked: err=%v walkKind=%q sent %q", err, m.walkKind, shell)
			}
		})
	}
}

// Taking over from a touch walk must not forget a finger whose release never arrived.
func TestMuMuKeysWaitForTheTouchRelease(t *testing.T) {
	var mu sync.Mutex
	var shell []string
	kb, fail := "event9", true
	m := fakeKeyMuMu(&kb, &shell, &mu, &fail)
	m.walkKind, m.walkX, m.walkY = "touch", 100, 200
	press := func() error { return m.HoldForwardWith(hack.WalkRequest{On: true, Mode: "keys", Keys: "W"}) }
	if err := press(); err == nil || m.walkKind != "touch" || m.keysHeld != "" {
		t.Fatalf("release failed: err=%v walkKind=%q keysHeld=%q, want the touch still held", err, m.walkKind, m.keysHeld)
	}
	fail = false
	if err := press(); err != nil || m.walkKind != "keys" || m.keysHeld != "W" {
		t.Fatalf("retry: err=%v walkKind=%q keysHeld=%q", err, m.walkKind, m.keysHeld)
	}
	if len(shell) < 2 || !strings.Contains(shell[0], "motionevent UP 100 200") {
		t.Fatalf("sent %q, want the finger lifted before the key goes down", shell)
	}
}
