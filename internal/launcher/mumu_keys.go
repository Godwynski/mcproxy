package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
)

// Movement keys for WalkRequest.Keys: W A S D and J (jump/space). Linux input key codes.
var moveKeyCodes = map[rune]int{'W': 17, 'A': 30, 'S': 31, 'D': 32, 'J': 57}

// keyShell is a long-lived `adb shell` whose stdin takes sendevent lines, so a key change costs a
// write instead of a ~150 ms adb process start.
type keyShell struct {
	mu     sync.Mutex
	serial string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
}

func (k *keyShell) send(serial, line string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stdin != nil && k.serial != serial {
		k.closeLocked()
	}
	for attempt := 0; attempt < 2; attempt++ {
		if k.stdin == nil {
			cmd := exec.Command("adb", "-s", serial, "shell")
			in, err := cmd.StdinPipe()
			if err != nil {
				return err
			}
			if err := cmd.Start(); err != nil {
				return err
			}
			k.serial, k.cmd, k.stdin = serial, cmd, in
		}
		if _, err := io.WriteString(k.stdin, line+"\n"); err == nil {
			return nil
		}
		k.closeLocked()
	}
	return errors.New("adb key shell unavailable")
}

func (k *keyShell) closeLocked() {
	if k.stdin != nil {
		_ = k.stdin.Close()
	}
	if k.cmd != nil && k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
		_ = k.cmd.Wait()
	}
	k.serial, k.cmd, k.stdin = "", nil, nil
}

// normKeys keeps the known movement keys, upper-cased, de-duplicated and sorted.
func normKeys(keys string) string {
	set := map[rune]bool{}
	for _, r := range strings.ToUpper(keys) {
		if _, ok := moveKeyCodes[r]; ok {
			set[r] = true
		}
	}
	out := make([]rune, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return string(out)
}

// holdKeysLocked makes exactly `keys` held on Minecraft's display keyboard (releasing others).
// Keyboard input switches Bedrock to keyboard+mouse mode, which is what we want here: WASD move
// along world axes relative to the camera without any touch joystick. Caller holds walkMu.
func (m *MuMu) holdKeysLocked(ctx context.Context, keys string) error {
	keys = normKeys(keys)
	if m.walkKind == "touch" || (m.walkKind == "keyboard" && m.keysHeld == "") {
		_ = m.releaseWalkLocked(ctx, false)
	}
	if m.keyDev == "" {
		if keys == "" {
			return nil
		}
		if err := m.connect(ctx); err != nil {
			return err
		}
		out, err := m.adb(ctx, "shell", walkProbeScript)
		if err != nil {
			return fmt.Errorf("probe emulator keyboard: %w", err)
		}
		dev := parseWalkProbe(string(out)).pickKeyboard()
		if !strings.HasPrefix(dev, "event") {
			return errors.New("no emulator keyboard found for key movement")
		}
		m.keyDev = "/dev/input/" + dev
	}
	var parts []string
	for _, r := range m.keysHeld {
		if !strings.ContainsRune(keys, r) {
			parts = append(parts, fmt.Sprintf("sendevent %s 1 %d 0", m.keyDev, moveKeyCodes[r]))
		}
	}
	for _, r := range keys {
		if !strings.ContainsRune(m.keysHeld, r) {
			parts = append(parts, fmt.Sprintf("sendevent %s 1 %d 1", m.keyDev, moveKeyCodes[r]))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	parts = append(parts, fmt.Sprintf("sendevent %s 0 0 0", m.keyDev))
	line := strings.Join(parts, "; ")
	var err error
	if m.run != nil {
		_, err = m.adb(ctx, "shell", line) // tests inject adb; no persistent shell
	} else {
		err = m.keys.send(m.serial(), line)
	}
	if err != nil {
		dev := m.keyDev
		m.keyDev = "" // re-probe next time (display may have changed)
		return fmt.Errorf("key movement on %s: %w", dev, err)
	}
	m.keysHeld = keys
	if keys == "" {
		m.walkKind = ""
	} else {
		m.walkKind = "keys"
	}
	return nil
}
