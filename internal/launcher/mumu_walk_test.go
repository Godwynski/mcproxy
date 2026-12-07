package launcher

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"mcproxy/internal/hack"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestMuMuHoldForwardPressesAndReleasesSameKeyboard(t *testing.T) {
	var mu sync.Mutex
	var shell []string
	kb := "event17"
	m := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			shell = append(shell, args[3])
			if strings.Contains(args[3], "/proc/bus/input/devices") {
				return []byte(kb + "\n"), nil
			}
			return nil, nil
		}
		return nil, errors.New("unexpected adb call")
	}}
	if err := m.HoldForward(true); err != nil {
		t.Fatal(err)
	}
	kb = "event5" // a different keyboard becomes "most recent": release must still hit event17
	if err := m.HoldForward(false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"sendevent /dev/input/event17 1 17 1 && sendevent /dev/input/event17 0 0 0",
		"sendevent /dev/input/event17 1 17 0 && sendevent /dev/input/event17 0 0 0",
	}
	var sends []string
	for _, c := range shell {
		if strings.HasPrefix(c, "sendevent") {
			sends = append(sends, c)
		}
	}
	if len(sends) != 2 || sends[0] != want[0] || sends[1] != want[1] {
		t.Fatalf("sendevent calls = %q, want %q", sends, want)
	}
}

func TestMuMuHoldForwardErrorsWithoutKeyboardOrDevice(t *testing.T) {
	noKb := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		return []byte("\n"), nil
	}}
	if err := noKb.HoldForward(true); err == nil || !strings.Contains(err.Error(), "keyboard") {
		t.Fatalf("err = %v, want no-keyboard error", err)
	}
	offline := &MuMu{Serial: "dev", run: func(context.Context, ...string) ([]byte, error) { return nil, errors.New("adb down") }}
	if err := offline.HoldForward(true); err == nil {
		t.Fatal("offline emulator accepted")
	}
}

const sampleMuMuMultiDisplayProbe = `  Display: mDisplayId=8 (organized)
 cur=1920x1080 app=1920x1080 rng=1080x1080-1920x1920
  mCurrentFocus=null
  Display: mDisplayId=0 (organized)
 cur=1920x1080 app=1920x1080 rng=1080x1080-1920x1920
  mCurrentFocus=null
  Display: mDisplayId=7 (organized)
 cur=1920x1080 app=1920x1080 rng=1080x1080-1920x1920
  mCurrentFocus=Window{1daaca3 u0 com.mojang.minecraftpe/com.mojang.minecraftpe.MainActivity}
---INPUT---
  FocusedDisplayId: 7
    Display: 0 TouchMode: 0
    Display: 7 TouchMode: 0
    Display: 8 TouchMode: 0
---DEVICES---
I: Bus=0003 Vendor=1236 Product=0001 Version=0000
N: Name="Xiaomi Keyboard"
H: Handlers=rfkill kbd event5

I: Bus=0003 Vendor=1236 Product=0001 Version=0007
N: Name="Xiaomi Keyboard"
H: Handlers=rfkill kbd event17

I: Bus=0003 Vendor=1236 Product=0001 Version=0008
N: Name="Xiaomi Keyboard"
H: Handlers=rfkill kbd event9
`

func TestMuMuHoldForwardWithPicksKeyboardMatchingMinecraftDisplay(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	m := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			if strings.Contains(args[3], "/proc/bus/input/devices") {
				return []byte(sampleMuMuMultiDisplayProbe), nil
			}
			cmds = append(cmds, args[3])
			return nil, nil
		}
		return nil, errors.New("unexpected adb call")
	}}

	// Display 7 hosts Minecraft (Version=0007 -> event17), even though Display 8 (event9) is newer.
	if err := m.HoldForwardWith(hack.WalkRequest{On: true, InputMode: packet.InputModeMouse, Mode: "auto"}); err != nil {
		t.Fatal(err)
	}
	if err := m.HoldForwardWith(hack.WalkRequest{On: false, InputMode: packet.InputModeMouse, Mode: "auto"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"sendevent /dev/input/event17 1 17 1 && sendevent /dev/input/event17 0 0 0",
		"sendevent /dev/input/event17 1 17 0 && sendevent /dev/input/event17 0 0 0",
	}
	if len(cmds) != 2 || cmds[0] != want[0] || cmds[1] != want[1] {
		t.Fatalf("cmds = %q, want %q", cmds, want)
	}
}

func TestMuMuHoldForwardWithTouchModeUsesScaledMotionEvent(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	probe := sampleMuMuMultiDisplayProbe
	m := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			if strings.Contains(args[3], "/proc/bus/input/devices") {
				return []byte(probe), nil
			}
			cmds = append(cmds, args[3])
			return nil, nil
		}
		return nil, errors.New("unexpected adb call")
	}}

	// Touch mode with virtual joystick drag (0.15, 0.74) -> drag up 0.14 on 1920x1080 display 7.
	if err := m.HoldForwardWith(hack.WalkRequest{
		On: true, InputMode: packet.InputModeTouch, Mode: "auto",
		TouchX: 0.15, TouchY: 0.74, TouchDrag: 0.14,
	}); err != nil {
		t.Fatal(err)
	}
	// Release must send UP on the exact same display and target coordinates, even if requested as keyboard.
	if err := m.HoldForwardWith(hack.WalkRequest{On: false, Mode: "keyboard"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"input touchscreen -d 7 motionevent DOWN 288 799 && input touchscreen -d 7 motionevent MOVE 288 648",
		"input touchscreen -d 7 motionevent UP 288 648",
	}
	if len(cmds) != 2 || cmds[0] != want[0] || cmds[1] != want[1] {
		t.Fatalf("touch joystick cmds = %q, want %q", cmds, want)
	}

	// D-pad mode (TouchDrag == 0) on a 1280x720 display sends DOWN only (no MOVE) and matching UP.
	cmds = nil
	probe = strings.ReplaceAll(sampleMuMuMultiDisplayProbe, "cur=1920x1080", "cur=1280x720")
	if err := m.HoldForwardWith(hack.WalkRequest{
		On: true, Mode: "touch",
		TouchX: 0.25, TouchY: 0.50, TouchDrag: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.HoldForwardWith(hack.WalkRequest{On: false, Mode: "touch"}); err != nil {
		t.Fatal(err)
	}
	wantDpad := []string{
		"input touchscreen -d 7 motionevent DOWN 320 360",
		"input touchscreen -d 7 motionevent UP 320 360",
	}
	if len(cmds) != 2 || cmds[0] != wantDpad[0] || cmds[1] != wantDpad[1] {
		t.Fatalf("touch dpad cmds = %q, want %q", cmds, wantDpad)
	}
}
