package launcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/hack"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const guestRelay = "/data/local/tmp/mumu-relay"

var errADBMissing = errors.New("adb not found in PATH. Install Android Platform-Tools and add adb to PATH, then try again.")

// BridgeHealth summarizes the MuMu ADB, TCP signaling reverse, and UDP gameplay relay state.
type BridgeHealth struct {
	ADBConnected bool      `json:"adb_connected"`
	TCPReverse   bool      `json:"tcp_reverse"`
	UDPRelay     bool      `json:"udp_relay"`
	Status       string    `json:"status"` // "healthy", "degraded", "offline", "unknown", or "disabled"
	Detail       string    `json:"detail"`
	CheckedAt    time.Time `json:"checked_at,omitzero"`
}

type MuMu struct {
	Serial    string
	RelayPath string
	run       func(context.Context, ...string) ([]byte, error)
	lookPath  func(string) (string, error)
	exePath   func() (string, error)
	stat      func(string) (os.FileInfo, error)

	serialMu     sync.RWMutex
	activeSerial string

	bridgeMu       sync.Mutex
	bridgeOp       *bridgeOperation
	bridgePort     int
	bridgeSnapshot BridgeHealth

	walkMu      sync.Mutex
	walkKind    string // "", "keyboard", "keys", or "touch"
	walkDev     string // keyboard node AutoWalk pressed W on, for the matching release
	walkDisplay int    // display ID AutoWalk touched, for the matching UP
	walkX       int    // touch X coordinate for the matching UP
	walkY       int    // touch Y coordinate for the matching UP
	keysHeld    string // movement keys currently held (walkKind "keys"), see holdKeysLocked
	keysDev     string // keyboard node keysHeld is down on
	keyDev      string // cached /dev/input node of Minecraft's display keyboard
	keys        keyShell
}

// defaultMuMuSerials lists MuMu Player 12 ADB loopback ports for instances 0..3 (16384 + 32*n).
var defaultMuMuSerials = []string{
	"127.0.0.1:16384",
	"127.0.0.1:16416",
	"127.0.0.1:16448",
	"127.0.0.1:16480",
}

func (m *MuMu) serial() string {
	m.serialMu.RLock()
	active := m.activeSerial
	m.serialMu.RUnlock()
	if active != "" {
		return active
	}
	return m.Serial
}

func (m *MuMu) setActiveSerial(serial string) {
	m.serialMu.Lock()
	m.activeSerial = serial
	m.serialMu.Unlock()
}

// Close terminates the persistent ADB key shell subprocess if one is running.
func (m *MuMu) Close() error {
	if m == nil {
		return nil
	}
	m.keys.close()
	return nil
}

func (m *MuMu) checkADB() error {
	look := m.lookPath
	if look == nil {
		if m.run != nil {
			return nil // injected runner without injected lookPath: skip host PATH check
		}
		look = exec.LookPath
	}
	if _, err := look("adb"); err != nil {
		return errADBMissing
	}
	return nil
}

func (m *MuMu) call(ctx context.Context, args ...string) ([]byte, error) {
	if m.run != nil {
		return m.run(ctx, args...)
	}
	if err := m.checkADB(); err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, "adb", args...).Output()
}

func (m *MuMu) adb(ctx context.Context, args ...string) ([]byte, error) {
	return m.call(ctx, append([]string{"-s", m.serial()}, args...)...)
}

func (m *MuMu) connect(ctx context.Context) error {
	if err := m.checkADB(); err != nil {
		return err
	}
	ready := func(serial string) bool {
		if serial == "" {
			return false
		}
		out, err := m.call(ctx, "-s", serial, "get-state")
		return err == nil && strings.TrimSpace(string(out)) == "device"
	}
	cur := strings.TrimSpace(m.serial())
	if ready(cur) {
		return nil
	}
	cfg := strings.TrimSpace(m.Serial)
	if cfg != "" && cfg != cur && ready(cfg) {
		m.setActiveSerial(cfg)
		return nil
	}
	if strings.HasPrefix(cfg, "127.0.0.1:") {
		_, _ = m.call(ctx, "connect", cfg)
		if ready(cfg) {
			m.setActiveSerial(cfg)
			return nil
		}
		tried := map[string]bool{cfg: true, cur: true}
		if out, err := m.call(ctx, "devices"); err == nil {
			for _, cand := range parseOnlineADBDevices(out) {
				if tried[cand] {
					continue
				}
				tried[cand] = true
				if ready(cand) {
					m.setActiveSerial(cand)
					return nil
				}
			}
		}
		for _, cand := range defaultMuMuSerials {
			if tried[cand] {
				continue
			}
			tried[cand] = true
			_, _ = m.call(ctx, "connect", cand)
			if ready(cand) {
				m.setActiveSerial(cand)
				return nil
			}
		}
	}
	return errors.New("Start MuMu, then try again. Check that ADB is enabled if it is already open.")
}

func parseOnlineADBDevices(out []byte) []string {
	var loopback, emulators, other []string
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "device" {
			continue
		}
		serial := fields[0]
		switch {
		case strings.HasPrefix(serial, "127.0.0.1:"):
			loopback = append(loopback, serial)
		case strings.HasPrefix(serial, "emulator-"):
			emulators = append(emulators, serial)
		default:
			other = append(other, serial)
		}
	}
	res := make([]string, 0, len(loopback)+len(emulators)+len(other))
	res = append(res, loopback...)
	res = append(res, emulators...)
	res = append(res, other...)
	return res
}

func (m *MuMu) probeBridge(ctx context.Context, port int) BridgeHealth {
	if err := m.connect(ctx); err != nil {
		return BridgeHealth{
			Status: "offline",
			Detail: err.Error(),
		}
	}
	portText := strconv.Itoa(port)
	tcpOK := m.hasReverse(ctx, portText)

	listen, upstream := "127.0.0.1:"+portText, "10.0.2.2:"+portText
	wantRelay := guestRelay + " -listen " + listen + " -to " + upstream
	relayOut, relayErr := m.adb(ctx, "shell", "-T", "for p in $(pidof mumu-relay); do tr '\\000' '\\n' < /proc/$p/cmdline; done")
	udpOK := relayErr == nil && strings.Join(strings.Fields(string(relayOut)), " ") == wantRelay

	switch {
	case tcpOK && udpOK:
		return readyBridgeHealth(port)
	case !tcpOK && !udpOK:
		return BridgeHealth{
			ADBConnected: true,
			Status:       "degraded",
			Detail:       fmt.Sprintf("MuMu ADB connected, but signaling reverse and UDP relay for port %d are not active yet.", port),
		}
	case !tcpOK:
		return BridgeHealth{
			ADBConnected: true,
			UDPRelay:     true,
			Status:       "degraded",
			Detail:       fmt.Sprintf("UDP relay active, but TCP signaling reverse for port %d is missing.", port),
		}
	default:
		return BridgeHealth{
			ADBConnected: true,
			TCPReverse:   true,
			Status:       "degraded",
			Detail:       fmt.Sprintf("TCP signaling active, but UDP gameplay relay for port %d is not running.", port),
		}
	}
}

func (m *MuMu) hasReverse(ctx context.Context, portText string) bool {
	out, err := m.adb(ctx, "reverse", "--list")
	if err != nil {
		return false
	}
	want := "tcp:" + portText
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		n := len(fields)
		if n >= 2 && fields[n-2] == want && fields[n-1] == want {
			return true
		}
	}
	return false
}

func (m *MuMu) repairBridge(ctx context.Context, port int) error {
	if err := m.connect(ctx); err != nil {
		return err
	}
	portText := strconv.Itoa(port)
	if !m.hasReverse(ctx, portText) {
		if _, err := m.adb(ctx, "reverse", "tcp:"+portText, "tcp:"+portText); err != nil {
			return errors.New("Could not connect MuMu's signaling port. Check the emulator and retry.")
		}
	}
	listen, upstream := "127.0.0.1:"+portText, "10.0.2.2:"+portText
	args := func() (string, error) {
		out, err := m.adb(ctx, "shell", "-T", "for p in $(pidof mumu-relay); do tr '\\000' '\\n' < /proc/$p/cmdline; done")
		return strings.Join(strings.Fields(string(out)), " "), err
	}
	want := guestRelay + " -listen " + listen + " -to " + upstream
	current, err := args()
	switch {
	case err != nil:
		return errors.New("Could not check the MuMu gameplay relay.")
	case current == want:
		return nil
	case current != "":
		if _, err := m.adb(ctx, "shell", "-T", "kill $(pidof mumu-relay) 2>/dev/null || true; sleep 0.2"); err != nil {
			return fmt.Errorf("Could not stop the stale MuMu gameplay relay for port %d.", port)
		}
	}
	abiOut, _ := m.adb(ctx, "shell", "getprop", "ro.product.cpu.abi")
	relayPath, err := m.resolveRelayPath(strings.TrimSpace(string(abiOut)))
	if err != nil {
		return err
	}
	if _, err := m.adb(ctx, "push", relayPath, guestRelay); err != nil {
		return fmt.Errorf("Could not install the MuMu gameplay relay from %s.", relayPath)
	}
	start := "chmod 755 " + guestRelay + " && (setsid nohup " + want + " >> /data/local/tmp/mumu-relay.log 2>&1 < /dev/null & sleep 0.2)"
	if _, err := m.adb(ctx, "shell", "-T", start); err != nil {
		return errors.New("Could not start the MuMu gameplay relay.")
	}
	if current, err = args(); err != nil || current != want {
		return errors.New("The MuMu gameplay relay did not stay running.")
	}
	return nil
}

func (m *MuMu) resolveRelayPath(abi string) (string, error) {
	statFn := m.stat
	if statFn == nil {
		statFn = os.Stat
	}
	exeFn := m.exePath
	if exeFn == nil {
		exeFn = os.Executable
	}
	exeDir := ""
	if exe, err := exeFn(); err == nil && exe != "" {
		exeDir = filepath.Dir(exe)
	}
	exists := func(p string) bool {
		info, err := statFn(p)
		return err == nil && !info.IsDir()
	}
	return resolveRelayBinary(m.RelayPath, abi, exeDir, exists)
}

func resolveRelayBinary(relayPath, abi, exeDir string, exists func(string) bool) (string, error) {
	relayPath = strings.TrimSpace(relayPath)
	if relayPath == "" {
		relayPath = "mumu-relay"
	}
	normABI := strings.ToLower(strings.TrimSpace(abi))
	isArm64 := normABI == "arm64-v8a" || normABI == "aarch64"

	candidate := relayPath
	if isArm64 && !strings.Contains(strings.ToLower(filepath.Base(relayPath)), "arm64") {
		candidate = filepath.Join(filepath.Dir(relayPath), "mumu-relay-arm64")
	}

	if exists(candidate) {
		return candidate, nil
	}
	if !filepath.IsAbs(candidate) && exeDir != "" {
		alt := filepath.Join(exeDir, candidate)
		if exists(alt) {
			return alt, nil
		}
	}
	if normABI != "" {
		return "", fmt.Errorf("MuMu relay binary %q not found for device ABI %s. Rebuild with build.ps1.", candidate, normABI)
	}
	return "", fmt.Errorf("MuMu relay binary %q not found (device ABI unknown). Rebuild with build.ps1.", candidate)
}

func (m *MuMu) Open(ctx context.Context, link string) error {
	if err := m.connect(ctx); err != nil {
		return err
	}
	return m.openConnected(ctx, link)
}

// OpenCold force-stops Minecraft before opening link so Bedrock performs a fresh connection
// rather than timing out on a stale warm rejoin after a proxy restart.
func (m *MuMu) OpenCold(ctx context.Context, link string) error {
	if err := m.connect(ctx); err != nil {
		return err
	}
	if _, err := m.adb(ctx, "shell", "-T", "am force-stop com.mojang.minecraftpe"); err != nil {
		return errors.New("Minecraft could not be restarted in MuMu. Check that ADB is connected.")
	}
	return m.openConnected(ctx, link)
}

func (m *MuMu) openConnected(ctx context.Context, link string) error {
	intent := "am start -W -n com.mojang.minecraftpe/.MainActivity"
	if link != "" {
		intent = "am start -W -a android.intent.action.VIEW -p com.mojang.minecraftpe -d " + shellQuote(link)
	}
	out, err := m.adb(ctx, "shell", "-T", intent)
	if err != nil || !strings.Contains(string(out), "Status: ok") {
		return errors.New("Minecraft could not open in MuMu. Check that Minecraft Bedrock is installed.")
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

const listWorlds = `
for root in /sdcard/Android/data/com.mojang.minecraftpe/files/games/com.mojang/minecraftWorlds /sdcard/games/com.mojang/minecraftWorlds; do
	for world in "$root"/*; do
		[ -f "$world/level.dat" ] || continue
		printf '%s\000' "${world##*/}"
		if [ -f "$world/levelname.txt" ]; then
			head -c 1024 "$world/levelname.txt" | tr -d '\000'
		fi
		printf '\000'
	done
done
`

func (m *MuMu) Worlds(ctx context.Context) ([]World, error) {
	if err := m.connect(ctx); err != nil {
		return nil, err
	}
	out, err := m.adb(ctx, "shell", "-T", listWorlds)
	if err != nil {
		return nil, errors.New("Could not read local saves from MuMu. Open Minecraft to see your Worlds tab.")
	}
	items := strings.Split(string(out), "\x00")
	seen := make(map[string]bool)
	var worlds []World
	for i := 0; i+1 < len(items); i += 2 {
		id := items[i]
		if id == "" || len(id) > 255 || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(strings.TrimPrefix(items[i+1], "\ufeff"))
		if name == "" {
			name = id
		}
		worlds = append(worlds, World{ID: id, Name: name})
	}
	return worlds, nil
}

// BridgeWatchdog periodically checks MuMu's ADB reverse and UDP relay and recovers them when degraded.
// It is a no-op when Device is nil, Device.Serial is empty, or Interval <= 0.
type BridgeWatchdog struct {
	Device     *MuMu
	Port       int
	Interval   time.Duration
	Log        *slog.Logger
	CanRecover func() bool
	OnStatus   func(BridgeHealth, error)
}

// Enabled reports whether the watchdog has a configured MuMu device and positive check interval.
func (w *BridgeWatchdog) Enabled() bool {
	return w != nil && w.Device != nil && strings.TrimSpace(w.Device.Serial) != "" && w.Interval > 0 && w.Port > 0
}

// CheckOnce inspects bridge health and runs PrepareRealm when ADB is online but reverse or relay is missing.
func (w *BridgeWatchdog) CheckOnce(ctx context.Context) (BridgeHealth, error) {
	if !w.Enabled() {
		return BridgeHealth{Status: "disabled", Detail: "MuMu watchdog disabled."}, nil
	}
	health := w.Device.Health(ctx, w.Port)
	var recErr error
	if health.Status == "degraded" {
		if w.CanRecover == nil || w.CanRecover() {
			if w.Log != nil {
				w.Log.Warn("MuMu bridge degraded; attempting recovery", "port", w.Port, "tcp_reverse", health.TCPReverse, "udp_relay", health.UDPRelay)
			}
			recErr = w.Device.prepareRealmWhen(ctx, w.Port, w.CanRecover)
			if errors.Is(recErr, errBridgeInUse) {
				recErr = nil
			} else if recErr == nil {
				health = w.Device.Health(ctx, w.Port)
				if w.Log != nil {
					w.Log.Info("MuMu bridge recovered", "port", w.Port, "status", health.Status)
				}
			} else if w.Log != nil {
				w.Log.Error("MuMu bridge recovery failed", "port", w.Port, "err", recErr)
			}
		}
	} else if health.Status == "offline" && w.Log != nil {
		w.Log.Debug("MuMu bridge offline", "port", w.Port, "detail", health.Detail)
	}

	if w.OnStatus != nil {
		w.OnStatus(health, recErr)
	}
	return health, recErr
}

// Run ticks until ctx is cancelled. Returns immediately when disabled.
func (w *BridgeWatchdog) Run(ctx context.Context) {
	if !w.Enabled() {
		return
	}
	ticker := time.NewTicker(w.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkCtx, cancel := context.WithTimeout(ctx, w.Interval)
			_, _ = w.CheckOnce(checkCtx)
			cancel()
		}
	}
}

// walkProbeScript inspects Android's logical displays, touch mode per display, and Linux
// input devices in a single read-only shell call so AutoWalk can target the exact display
// hosting com.mojang.minecraftpe without relying on /dev/input inode creation mtimes.
const walkProbeScript = `dumpsys window displays 2>/dev/null | grep -E 'Display: mDisplayId=|cur=|mCurrentFocus|com\.mojang\.minecraftpe'; echo '---INPUT---'; dumpsys input 2>/dev/null | grep -E 'FocusedDisplayId:|Display: [0-9]+ TouchMode:'; echo '---DEVICES---'; cat /proc/bus/input/devices 2>/dev/null`

// keyW is the Linux input key code for W (forward in Minecraft).
const keyW = 17

const (
	defaultTouchX    = 0.15
	defaultTouchY    = 0.74
	defaultTouchDrag = 0.14
	defaultDispW     = 1920
	defaultDispH     = 1080
)

type walkProbeInfo struct {
	displays   []int // every display there is; none = the probe did not say
	displayID  int
	hasDisplay bool
	width      int
	height     int
	touchMode  int // -1 unknown, 0 keyboard/mouse, 1 touch
	keyboards  []evdevKeyboard
	bareEvent  string // fallback for mocks returning a single "eventN" line
}

type evdevKeyboard struct {
	event   string
	version int
	hasVer  bool
	xiaomi  bool
}

func isInputEventName(dev string) bool {
	rest, ok := strings.CutPrefix(dev, "event")
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func parseWalkProbe(raw string) walkProbeInfo {
	info := walkProbeInfo{
		width:     defaultDispW,
		height:    defaultDispH,
		touchMode: -1,
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return info
	}
	// Legacy/test fallback: a bare "eventN" line with no sections.
	if !strings.Contains(trimmed, "\n") && isInputEventName(trimmed) {
		info.bareEvent = trimmed
		return info
	}

	var dispSec, inputSec, devSec string
	if before, after, ok := strings.Cut(raw, "---INPUT---"); ok {
		dispSec = before
		if in, dev, ok2 := strings.Cut(after, "---DEVICES---"); ok2 {
			inputSec, devSec = in, dev
		} else {
			inputSec = after
		}
	} else if before, after, ok := strings.Cut(raw, "---DEVICES---"); ok {
		dispSec, devSec = before, after
	} else {
		devSec = raw
	}

	type dispEntry struct {
		id      int
		w, h    int
		hasSize bool
		mcFocus bool
	}
	displays := map[int]*dispEntry{}
	var curDisp *dispEntry
	for _, line := range strings.Split(dispSec, "\n") {
		l := strings.TrimSpace(line)
		if idx := strings.Index(l, "mDisplayId="); idx >= 0 {
			idStr := l[idx+len("mDisplayId="):]
			if sp := strings.IndexAny(idStr, " \t()"); sp >= 0 {
				idStr = idStr[:sp]
			}
			if id, err := strconv.Atoi(idStr); err == nil {
				info.displays = append(info.displays, id)
				curDisp = &dispEntry{id: id}
				displays[id] = curDisp
			}
			continue
		}
		if curDisp == nil {
			continue
		}
		if idx := strings.Index(l, "cur="); idx >= 0 {
			sz := l[idx+len("cur="):]
			if sp := strings.IndexAny(sz, " \t"); sp >= 0 {
				sz = sz[:sp]
			}
			if ws, hs, ok := strings.Cut(sz, "x"); ok {
				if w, err1 := strconv.Atoi(ws); err1 == nil && w > 0 {
					if h, err2 := strconv.Atoi(hs); err2 == nil && h > 0 {
						curDisp.w, curDisp.h, curDisp.hasSize = w, h, true
					}
				}
			}
		}
		if strings.Contains(l, "com.mojang.minecraftpe") {
			curDisp.mcFocus = true
		}
	}

	focusedDisp := -1
	touchModes := map[int]int{}
	for _, line := range strings.Split(inputSec, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "FocusedDisplayId:") {
			if id, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(l, "FocusedDisplayId:"))); err == nil {
				focusedDisp = id
			}
		} else if strings.HasPrefix(l, "Display:") && strings.Contains(l, "TouchMode:") {
			fields := strings.Fields(l)
			// Display: 7 TouchMode: 0
			if len(fields) >= 4 {
				if id, err1 := strconv.Atoi(fields[1]); err1 == nil {
					if tm, err2 := strconv.Atoi(fields[3]); err2 == nil {
						touchModes[id] = tm
					}
				}
			}
		}
	}

	var chosen *dispEntry
	for _, d := range displays {
		if d.mcFocus {
			if chosen == nil ||
				(d.id == focusedDisp && chosen.id != focusedDisp) ||
				(chosen.id != focusedDisp && d.id > chosen.id) {
				chosen = d
			}
		}
	}
	if chosen == nil && focusedDisp >= 0 {
		chosen = displays[focusedDisp]
	}
	if chosen != nil {
		info.displayID = chosen.id
		info.hasDisplay = true
		if chosen.hasSize {
			info.width, info.height = chosen.w, chosen.h
		}
	} else if focusedDisp >= 0 {
		info.displayID = focusedDisp
		info.hasDisplay = true
	}
	if info.hasDisplay {
		if tm, ok := touchModes[info.displayID]; ok {
			info.touchMode = tm
		}
	}

	// Parse /proc/bus/input/devices stanzas.
	var (
		ver       int
		hasVer    bool
		isKbd     bool
		isXiaomi  bool
		eventNode string
	)
	flush := func() {
		if isKbd && eventNode != "" {
			info.keyboards = append(info.keyboards, evdevKeyboard{
				event:   eventNode,
				version: ver,
				hasVer:  hasVer,
				xiaomi:  isXiaomi,
			})
		}
		ver, hasVer, isKbd, isXiaomi, eventNode = 0, false, false, false, ""
	}
	for _, line := range strings.Split(devSec, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(l, "I:"):
			flush()
			if idx := strings.Index(l, "Version="); idx >= 0 {
				vStr := l[idx+len("Version="):]
				if sp := strings.IndexAny(vStr, " \t"); sp >= 0 {
					vStr = vStr[:sp]
				}
				if v, err := strconv.ParseInt(vStr, 16, 32); err == nil {
					ver, hasVer = int(v), true
				}
			}
		case strings.HasPrefix(l, "N:"):
			if strings.Contains(l, `Keyboard"`) {
				isKbd = true
				isXiaomi = strings.Contains(l, `"Xiaomi Keyboard"`)
			}
		case strings.HasPrefix(l, "H:"):
			for _, f := range strings.Fields(l) {
				if isInputEventName(f) {
					eventNode = f
					break
				}
			}
		}
	}
	flush()
	return info
}

func (p walkProbeInfo) pickKeyboard() string {
	if p.bareEvent != "" {
		return p.bareEvent
	}
	if len(p.keyboards) == 0 {
		return ""
	}
	// 1. Exact Xiaomi Keyboard matching Minecraft's logical display ID (Version == displayID).
	if p.hasDisplay {
		for _, kb := range p.keyboards {
			if kb.xiaomi && kb.hasVer && kb.version == p.displayID {
				return kb.event
			}
		}
		for _, kb := range p.keyboards {
			if kb.hasVer && kb.version == p.displayID {
				return kb.event
			}
		}
	}
	// 2. Fallback: last Xiaomi Keyboard, else last Keyboard.
	for i := len(p.keyboards) - 1; i >= 0; i-- {
		if p.keyboards[i].xiaomi {
			return p.keyboards[i].event
		}
	}
	return p.keyboards[len(p.keyboards)-1].event
}

// lostKeyboard reports whether dev went away, as after an emulator restart. A probe that lists no
// keyboard at all proves nothing.
func (p walkProbeInfo) lostKeyboard(dev string) bool {
	return p.pickKeyboard() != "" && p.bareEvent != dev &&
		!slices.ContainsFunc(p.keyboards, func(kb evdevKeyboard) bool { return kb.event == dev })
}

func (p walkProbeInfo) lostDisplay(id int) bool {
	return len(p.displays) > 0 && !slices.Contains(p.displays, id)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// HoldForward presses (on) or releases W on the emulator keyboard so Minecraft walks forward
// for real. The release goes to the same keyboard (or touch hold) that the press used.
func (m *MuMu) HoldForward(on bool) error {
	return m.HoldForwardWith(hack.WalkRequest{On: on, Mode: "keyboard"})
}

// HoldForwardWith presses or releases forward movement on the emulator using the mode that
// matches Bedrock's active input scheme (touch motionevent for Touch mode, display-matched
// Xiaomi Keyboard sendevent for Keyboard+Mouse mode), preventing unwanted input-mode flips.
func (m *MuMu) HoldForwardWith(req hack.WalkRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.walkMu.Lock()
	defer m.walkMu.Unlock()

	if req.Mode == "keys" {
		keys := req.Keys
		if !req.On {
			keys = ""
		}
		return m.holdKeysLocked(ctx, keys)
	}
	if !req.On {
		return m.releaseWalkLocked(ctx, req.Mode == "keyboard")
	}

	// Release any prior active hold before starting a new one so nothing gets stuck.
	if m.walkKind != "" {
		_ = m.releaseWalkLocked(ctx, false)
	}

	if err := m.connect(ctx); err != nil {
		return err
	}
	out, err := m.adb(ctx, "shell", walkProbeScript)
	if err != nil {
		return fmt.Errorf("probe emulator input for AutoWalk: %w", err)
	}
	info := parseWalkProbe(string(out))

	kind := req.Mode
	if kind == "" || kind == "auto" {
		switch req.InputMode {
		case packet.InputModeTouch:
			kind = "touch"
		case packet.InputModeMouse:
			kind = "keyboard"
		default:
			if info.touchMode == 0 && info.pickKeyboard() != "" {
				kind = "keyboard"
			} else {
				kind = "touch"
			}
		}
	}

	if kind == "touch" {
		tx, ty, drag := req.TouchX, req.TouchY, req.TouchDrag
		if tx <= 0 || tx >= 1 {
			tx = defaultTouchX
		}
		if ty <= 0 || ty >= 1 {
			ty = defaultTouchY
		}
		if drag < 0 {
			drag = defaultTouchDrag
		}
		disp := info.displayID
		x := clampInt(int(math.Round(tx*float64(info.width))), 0, info.width-1)
		y0 := clampInt(int(math.Round(ty*float64(info.height))), 0, info.height-1)
		y1 := clampInt(int(math.Round((ty-drag)*float64(info.height))), 0, info.height-1)
		cmd := fmt.Sprintf("input touchscreen -d %d motionevent DOWN %d %d", disp, x, y0)
		if y1 != y0 {
			cmd = fmt.Sprintf("input touchscreen -d %d motionevent DOWN %d %d && input touchscreen -d %d motionevent MOVE %d %d", disp, x, y0, disp, x, y1)
		}
		if _, err := m.adb(ctx, "shell", cmd); err != nil {
			return fmt.Errorf("touch forward on display %d: %w", disp, err)
		}
		m.walkKind = "touch"
		m.walkDisplay = disp
		m.walkX = x
		m.walkY = y1
		m.walkDev = ""
		return nil
	}

	dev := info.pickKeyboard()
	if !isInputEventName(dev) {
		return errors.New("no emulator keyboard found for AutoWalk")
	}
	node := "/dev/input/" + dev
	if _, err := m.adb(ctx, "shell", fmt.Sprintf("sendevent %s 1 %d 1 && sendevent %s 0 0 0", node, keyW, node)); err != nil {
		return fmt.Errorf("hold W on %s: %w", node, err)
	}
	m.walkKind = "keyboard"
	m.walkDev = dev
	return nil
}

// probeWalkLocked looks at the emulator's displays and keyboards.
func (m *MuMu) probeWalkLocked(ctx context.Context) (walkProbeInfo, error) {
	if err := m.connect(ctx); err != nil {
		return walkProbeInfo{}, err
	}
	out, err := m.adb(ctx, "shell", walkProbeScript)
	if err != nil {
		return walkProbeInfo{}, fmt.Errorf("probe emulator input: %w", err)
	}
	return parseWalkProbe(string(out)), nil
}

func (m *MuMu) releaseWalkLocked(ctx context.Context, probeKeyboardIfIdle bool) error {
	switch m.walkKind {
	case "keys":
		return m.holdKeysLocked(ctx, "")
	case "touch":
		disp, x, y := m.walkDisplay, m.walkX, m.walkY
		cmd := fmt.Sprintf("input touchscreen -d %d motionevent UP %d %d", disp, x, y)
		if _, err := m.adb(ctx, "shell", cmd); err != nil {
			if info, probeErr := m.probeWalkLocked(ctx); probeErr != nil || !info.lostDisplay(disp) {
				return fmt.Errorf("release touch on display %d: %w", disp, err) // still held: the next release tries again
			}
		}
		m.walkKind = ""
		return nil
	case "keyboard":
		dev := m.walkDev
		if !isInputEventName(dev) {
			m.walkKind, m.walkDev = "", ""
			return nil
		}
		node := "/dev/input/" + dev
		if _, err := m.adb(ctx, "shell", fmt.Sprintf("sendevent %s 1 %d 0 && sendevent %s 0 0 0", node, keyW, node)); err != nil {
			if info, probeErr := m.probeWalkLocked(ctx); probeErr != nil || !info.lostKeyboard(dev) {
				return fmt.Errorf("release W on %s: %w", node, err)
			}
		}
		m.walkKind, m.walkDev = "", ""
		return nil
	default:
		if !probeKeyboardIfIdle {
			return nil
		}
		if err := m.connect(ctx); err != nil {
			return err
		}
		out, err := m.adb(ctx, "shell", walkProbeScript)
		if err != nil {
			return err
		}
		dev := parseWalkProbe(string(out)).pickKeyboard()
		if !isInputEventName(dev) {
			return errors.New("no emulator keyboard found for AutoWalk")
		}
		node := "/dev/input/" + dev
		if _, err := m.adb(ctx, "shell", fmt.Sprintf("sendevent %s 1 %d 0 && sendevent %s 0 0 0", node, keyW, node)); err != nil {
			return fmt.Errorf("release W on %s: %w", node, err)
		}
		return nil
	}
}
