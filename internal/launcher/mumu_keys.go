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
	"time"
)

const defaultKeyShellWriteTimeout = 2 * time.Second

// Movement keys for WalkRequest.Keys: W A S D and J (jump/space). Linux input key codes.
var moveKeyCodes = map[rune]int{'W': 17, 'A': 30, 'S': 31, 'D': 32, 'J': 57}

// keyShell is a long-lived `adb shell` whose stdin takes sendevent lines, so a key change costs a
// write instead of a ~150 ms adb process start.
type keyShell struct {
	mu           sync.Mutex
	serial       string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	writeTimeout time.Duration
}

func writeWithTimeout(ctx context.Context, w io.Writer, line string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultKeyShellWriteTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.WriteString(w, line+"\n")
		done <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("adb key shell write timed out")
	}
}

func (k *keyShell) send(ctx context.Context, serial, line string) error {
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
		if err := writeWithTimeout(ctx, k.stdin, line, k.writeTimeout); err == nil {
			return nil
		}
		k.closeLocked()
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.New("adb key shell unavailable")
}

func (k *keyShell) close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closeLocked()
}

func (k *keyShell) closeLocked() {
	// Kill before closing stdin so a hung write on Windows/Unix unblocks immediately.
	if k.cmd != nil && k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
	}
	if k.stdin != nil {
		_ = k.stdin.Close()
	}
	if k.cmd != nil {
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
		if err := m.releaseWalkLocked(ctx, false); err != nil {
			return err // still held: taking over now would forget the finger or key that is down
		}
	}
	if m.keyDev == "" {
		if keys == "" && m.keysHeld == "" {
			return nil
		}
		info, err := m.probeWalkLocked(ctx)
		if err != nil {
			return err
		}
		dev := info.pickKeyboard()
		if !isInputEventName(dev) {
			return errors.New("no emulator keyboard found for key movement")
		}
		if m.keysHeld != "" && m.keysDev != dev {
			if !info.lostKeyboard(m.keysDev) {
				if err := m.sendKeysLocked(ctx, m.keysDev, m.keysHeld, ""); err != nil {
					return err
				}
			}
			m.keysHeld = "" // let go, or gone with the emulator that restarted
		}
		m.keyDev = dev
	}
	var up, down string
	for _, r := range m.keysHeld {
		if !strings.ContainsRune(keys, r) {
			up += string(r)
		}
	}
	for _, r := range keys {
		if !strings.ContainsRune(m.keysHeld, r) {
			down += string(r)
		}
	}
	if err := m.sendKeysLocked(ctx, m.keyDev, up, down); err != nil {
		m.keyDev = "" // re-probe next time (display may have changed)
		return err
	}
	m.keysHeld, m.keysDev = keys, m.keyDev
	if keys == "" {
		m.walkKind = ""
	} else {
		m.walkKind = "keys"
	}
	return nil
}

// sendKeysLocked lets go of the keys in up and presses those in down on keyboard dev.
func (m *MuMu) sendKeysLocked(ctx context.Context, dev, up, down string) error {
	if up+down == "" {
		return nil
	}
	node := "/dev/input/" + dev
	var parts []string
	for _, r := range up {
		parts = append(parts, fmt.Sprintf("sendevent %s 1 %d 0", node, moveKeyCodes[r]))
	}
	for _, r := range down {
		parts = append(parts, fmt.Sprintf("sendevent %s 1 %d 1", node, moveKeyCodes[r]))
	}
	line := strings.Join(append(parts, fmt.Sprintf("sendevent %s 0 0 0", node)), "; ")
	var err error
	if m.run != nil {
		_, err = m.adb(ctx, "shell", line) // tests inject adb; no persistent shell
	} else {
		err = m.keys.send(ctx, m.serial(), line)
	}
	if err != nil {
		return fmt.Errorf("key movement on %s: %w", node, err)
	}
	return nil
}
