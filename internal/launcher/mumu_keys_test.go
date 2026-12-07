package launcher

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"mcproxy/internal/hack"
)

func fakeKeyMuMu(kb *string, shell *[]string, mu *sync.Mutex, fail *bool) *MuMu {
	return &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			if strings.Contains(args[3], "/proc/bus/input/devices") {
				return []byte(*kb + "\n"), nil
			}
			if *fail {
				return nil, errors.New("adb shell died")
			}
			*shell = append(*shell, args[3])
			return nil, nil
		}
		return nil, errors.New("unexpected adb call")
	}}
}

func TestMuMuHoldKeysSendsOnlyChanges(t *testing.T) {
	var mu sync.Mutex
	var shell []string
	kb, fail := "event9", false
	m := fakeKeyMuMu(&kb, &shell, &mu, &fail)
	steps := []struct {
		req  hack.WalkRequest
		want string
	}{
		{hack.WalkRequest{On: true, Mode: "keys", Keys: "w"}, "sendevent /dev/input/event9 1 17 1; sendevent /dev/input/event9 0 0 0"},
		{hack.WalkRequest{On: true, Mode: "keys", Keys: "WA"}, "sendevent /dev/input/event9 1 30 1; sendevent /dev/input/event9 0 0 0"},
		{hack.WalkRequest{On: true, Mode: "keys", Keys: "AJ"}, "sendevent /dev/input/event9 1 17 0; sendevent /dev/input/event9 1 57 1; sendevent /dev/input/event9 0 0 0"},
		{hack.WalkRequest{On: true, Mode: "keys", Keys: "JA"}, ""}, // same set: nothing sent
		{hack.WalkRequest{On: false, Mode: "keys"}, "sendevent /dev/input/event9 1 30 0; sendevent /dev/input/event9 1 57 0; sendevent /dev/input/event9 0 0 0"},
	}
	for i, st := range steps {
		before := len(shell)
		if err := m.HoldForwardWith(st.req); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		got := ""
		if len(shell) > before {
			got = shell[len(shell)-1]
		}
		if got != st.want {
			t.Fatalf("step %d sent %q, want %q", i, got, st.want)
		}
	}
	if m.keysHeld != "" || m.walkKind != "" {
		t.Fatalf("after release keysHeld=%q walkKind=%q, want empty", m.keysHeld, m.walkKind)
	}
}

func TestMuMuHoldKeysIgnoresUnknownKeysAndReprobesAfterFailure(t *testing.T) {
	var mu sync.Mutex
	var shell []string
	kb, fail := "event9", false
	m := fakeKeyMuMu(&kb, &shell, &mu, &fail)
	if err := m.HoldForwardWith(hack.WalkRequest{On: true, Mode: "keys", Keys: "Wq!"}); err != nil {
		t.Fatal(err)
	}
	if m.keysHeld != "W" {
		t.Fatalf("keysHeld = %q, want W", m.keysHeld)
	}
	fail = true
	if err := m.HoldForwardWith(hack.WalkRequest{On: true, Mode: "keys", Keys: "S"}); err == nil {
		t.Fatal("expected error when the shell fails")
	}
	if m.keyDev != "" || m.keysHeld != "W" {
		t.Fatalf("after failure keyDev=%q keysHeld=%q, want re-probe and unchanged held keys", m.keyDev, m.keysHeld)
	}
	fail, kb = false, "event13" // display (and keyboard) changed
	if err := m.HoldForwardWith(hack.WalkRequest{On: true, Mode: "keys", Keys: "S"}); err != nil {
		t.Fatal(err)
	}
	if last := shell[len(shell)-1]; !strings.Contains(last, "/dev/input/event13 1 31 1") {
		t.Fatalf("after re-probe sent %q, want S down on event13", last)
	}
}

func TestMuMuKeysReleaseTouchHoldFirst(t *testing.T) {
	var mu sync.Mutex
	var shell []string
	kb, fail := "event9", false
	m := fakeKeyMuMu(&kb, &shell, &mu, &fail)
	m.walkKind, m.walkDisplay, m.walkX, m.walkY = "touch", 2, 100, 200
	if err := m.HoldForwardWith(hack.WalkRequest{On: true, Mode: "keys", Keys: "W"}); err != nil {
		t.Fatal(err)
	}
	if len(shell) < 2 || !strings.Contains(shell[0], "motionevent UP 100 200") {
		t.Fatalf("expected touch UP before keys, got %q", shell)
	}
}
