package launcher

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/hack"
)

// fakeEmulator is an emulator with the given input nodes and displays. adbDown makes every call fail.
type fakeEmulator struct {
	keyboards []string
	displays  []int
	adbDown   bool
	refuse    bool // the shell answers, but input commands fail
	sent      []string
}

func (f *fakeEmulator) mumu() *MuMu {
	return &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		if f.adbDown {
			return nil, errors.New("device offline")
		}
		if args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		cmd := args[3]
		if cmd == walkProbeScript {
			var b strings.Builder
			for _, id := range f.displays {
				fmt.Fprintf(&b, "  Display: mDisplayId=%d\n    cur=1920x1080 app=1920x1080\n    mCurrentFocus=com.mojang.minecraftpe\n", id)
			}
			b.WriteString("---INPUT---\n---DEVICES---\n")
			for _, ev := range f.keyboards {
				fmt.Fprintf(&b, "I: Bus=0003 Version=0000\nN: Name=\"Xiaomi Keyboard\"\nH: Handlers=kbd %s\n\n", ev)
			}
			return []byte(b.String()), nil
		}
		if f.refuse {
			return nil, errors.New("exit status 1")
		}
		for word := range strings.FieldsSeq(cmd) {
			if ev, ok := strings.CutPrefix(word, "/dev/input/"); ok && !slices.Contains(f.keyboards, ev) {
				return nil, fmt.Errorf("could not open %s", word)
			}
		}
		if _, after, ok := strings.Cut(cmd, "touchscreen -d "); ok {
			var id int
			if _, err := fmt.Sscan(after, &id); err != nil || !slices.Contains(f.displays, id) {
				return nil, fmt.Errorf("invalid display %d", id)
			}
		}
		f.sent = append(f.sent, cmd)
		return nil, nil
	}}
}

var (
	pressW   = hack.WalkRequest{On: true, Mode: "keys", Keys: "W"}
	letGo    = hack.WalkRequest{On: false, Mode: "keys"}
	stopWalk = hack.WalkRequest{On: false}
)

func TestMuMuFailedKeyReleaseIsSentAgain(t *testing.T) {
	f := &fakeEmulator{keyboards: []string{"event9"}}
	m := f.mumu()
	if err := m.HoldForwardWith(pressW); err != nil {
		t.Fatal(err)
	}
	for _, broken := range []*bool{&f.refuse, &f.adbDown} {
		*broken = true
		for range 2 { // the second failure must not read as a success either
			if err := m.HoldForwardWith(letGo); err == nil {
				t.Fatal("a release that failed was reported as done")
			}
		}
		*broken = false
	}
	if err := m.HoldForwardWith(letGo); err != nil {
		t.Fatal(err)
	}
	if last := f.sent[len(f.sent)-1]; !strings.Contains(last, "event9 1 17 0") || m.keysHeld != "" || m.walkKind != "" {
		t.Fatalf("W is still down: sent %q, keysHeld=%q walkKind=%q", f.sent, m.keysHeld, m.walkKind)
	}
	n := len(f.sent)
	if err := m.HoldForwardWith(letGo); err != nil || len(f.sent) != n {
		t.Fatalf("nothing held: err=%v sent %q", err, f.sent[n:])
	}
}

// What was held before the emulator restarted went with it; only a new press counts.
func TestMuMuKeysAfterTheEmulatorRestarted(t *testing.T) {
	for name, hold := range map[string]func(m *MuMu){
		"AutoWalk key": func(m *MuMu) { m.walkKind, m.walkDev = "keyboard", "event9" },
		"touch":        func(m *MuMu) { m.walkKind, m.walkDisplay, m.walkX, m.walkY = "touch", 7, 100, 200 },
		"keys":         func(m *MuMu) { m.walkKind, m.keysHeld, m.keysDev = "keys", "W", "event9" },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeEmulator{keyboards: []string{"event5"}, displays: []int{0}}
			m := f.mumu()
			hold(m)
			if err := m.HoldForwardWith(pressW); err != nil {
				t.Fatalf("key walking is refused: %v", err)
			}
			if len(f.sent) != 1 || !strings.Contains(f.sent[0], "event5 1 17 1") || m.keysHeld != "W" {
				t.Fatalf("sent %q, keysHeld=%q, want W pressed on event5", f.sent, m.keysHeld)
			}

			f.sent, m = nil, f.mumu()
			hold(m)
			if err := m.HoldForwardWith(stopWalk); err != nil || m.walkKind != "" || m.keysHeld != "" || len(f.sent) != 0 {
				t.Fatalf("stop: err=%v walkKind=%q keysHeld=%q sent %q", err, m.walkKind, m.keysHeld, f.sent)
			}
		})
	}
}

// Only a device that is really gone is forgotten: anything else may still have the key or finger down.
func TestMuMuHoldIsKeptWhileItsDeviceMayStillBeThere(t *testing.T) {
	for name, f := range map[string]*fakeEmulator{
		"adb is down":           {keyboards: []string{"event5"}, displays: []int{0}, adbDown: true},
		"still there, refused":  {keyboards: []string{"event9", "event5"}, displays: []int{0, 7}, refuse: true},
		"the probe saw nothing": {refuse: true},
	} {
		for kind, hold := range map[string]func(m *MuMu){
			"keyboard": func(m *MuMu) { m.walkDev = "event9" },
			"touch":    func(m *MuMu) { m.walkDisplay = 7 },
			"keys":     func(m *MuMu) { m.keysHeld, m.keysDev = "W", "event9" },
		} {
			m := f.mumu()
			m.walkKind = kind
			hold(m)
			if err := m.HoldForwardWith(stopWalk); err == nil || m.walkKind != kind {
				t.Errorf("%s, %s: err=%v walkKind=%q, want the hold kept", name, kind, err, m.walkKind)
			}
		}
	}
}

// With two displays the keys may be down on a keyboard that is no longer the one to press.
func TestMuMuKeysAreReleasedOnTheKeyboardTheyWerePressedOn(t *testing.T) {
	f := &fakeEmulator{keyboards: []string{"event9", "event5"}}
	m := f.mumu()
	m.walkKind, m.keysHeld, m.keysDev = "keys", "AW", "event9"
	if err := m.HoldForwardWith(pressW); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 2 || !strings.Contains(f.sent[0], "event9 1 30 0") || !strings.Contains(f.sent[0], "event9 1 17 0") || !strings.Contains(f.sent[1], "event5 1 17 1") {
		t.Fatalf("sent %q, want A and W up on event9, then W down on event5", f.sent)
	}
}
