package hack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/supervise"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TickInterval is how often OnTick runs (20 TPS, like the game).
const TickInterval = 50 * time.Millisecond

// FormIDBase is the first form ID the ClickGUI uses. Session form IDs count up from 1, so this
// high range never collides with them.
const FormIDBase uint32 = 0x7E000000

// Factory builds a fresh module set. Each session gets its own modules.
type Factory func() []Module

var (
	registryMu sync.Mutex
	registry   []func() Module
)

// Register adds a module constructor to the global registry. Call it from an init() in the
// module's file so new modules need no wiring elsewhere.
func Register(newModule func() Module) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, newModule)
}

// All builds one instance of every registered module, sorted by category then name.
func All() []Module {
	registryMu.Lock()
	ctors := append([]func() Module(nil), registry...)
	registryMu.Unlock()
	mods := make([]Module, 0, len(ctors))
	for _, c := range ctors {
		mods = append(mods, c())
	}
	sortModules(mods)
	return mods
}

func sortModules(mods []Module) {
	catIdx := func(c string) int {
		for i, x := range Categories {
			if x == c {
				return i
			}
		}
		return len(Categories)
	}
	sort.SliceStable(mods, func(i, j int) bool {
		ci, cj := catIdx(mods[i].Category()), catIdx(mods[j].Category())
		if ci != cj {
			return ci < cj
		}
		return mods[i].Name() < mods[j].Name()
	})
}

// Manager runs a session's modules.
type Manager struct {
	mu       sync.Mutex
	ctx      Ctx
	world    *World
	modules  []Module
	byID     map[string]Module
	path     string // config file; "" = no persistence
	keepFile bool   // path could not be read: never overwrite it this session
	presets  map[string]savedFile
	// The proxy's built-in world tools (X-ray, HUD, ...), so a preset covers them too. Both are
	// called without mu held; nil when there are none.
	worldTools    func() map[string]bool
	setWorldTools func(map[string]bool)

	stop    chan struct{}
	stopped bool
	errs    map[string]time.Time // throttles repeated module error messages

	saveSeq    uint64     // guarded by mu: monotonic sequence for settings snapshots
	saveMu     sync.Mutex // serializes disk writes outside mu
	writtenSeq uint64     // guarded by saveMu: highest saveSeq written to disk

	tickGID  atomic.Uint64 // goroutine ID currently inside tickOnce (0 when not ticking)
	queueMu  sync.Mutex
	postTick []func()

	formSeq     uint32
	formID      uint32
	formHandler func(raw []byte) error
	formReopen  func(retries int) error
	formRetries int
}

// NewManager wires modules to a session. path is the JSON settings file ("" disables saving).
func NewManager(ctx Ctx, w *World, path string, mods []Module) *Manager {
	sortModules(mods)
	m := &Manager{ctx: ctx, world: w, modules: mods, byID: map[string]Module{}, path: path,
		stop: make(chan struct{}), errs: map[string]time.Time{}}
	for _, mod := range mods {
		m.byID[mod.ID()] = mod
		if path != "" {
			if p, ok := mod.(interface{ setConfigDir(string) }); ok {
				p.setConfigDir(filepath.Dir(path))
			}
		}
		if p, ok := mod.(interface{ setManager(*Manager) }); ok {
			p.setManager(m)
		}
	}
	return m
}

// SetWorldTools connects the built-in world tools that presets save and load with the modules.
// Call it before Start.
func (m *Manager) SetWorldTools(get func() map[string]bool, set func(map[string]bool)) {
	m.worldTools, m.setWorldTools = get, set
}

// World returns the tracked world. Only touch it while holding no expectations of thread safety
// unless you are a module hook.
func (m *Manager) World() *World { return m.world }

// Modules returns the modules in display order.
func (m *Manager) Modules() []Module { return m.modules }

// Module looks up a module by ID (case-insensitive, also matches the name without spaces).
func (m *Manager) Module(id string) (Module, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if mod, ok := m.byID[id]; ok {
		return mod, true
	}
	for _, mod := range m.modules {
		if strings.EqualFold(strings.ReplaceAll(mod.Name(), " ", ""), strings.ReplaceAll(id, " ", "")) {
			return mod, true
		}
	}
	return nil, false
}

// Start loads saved settings, re-enables saved modules and starts the tick loop.
// Transient is implemented by modules that must start off on every join even if they were
// on when the last session ended (their settings are still saved).
type Transient interface{ Transient() }

func (m *Manager) Start() {
	m.mu.Lock()
	enabled := m.load()
	for _, id := range enabled {
		if mod, ok := m.byID[id]; ok {
			if _, transient := mod.(Transient); transient {
				continue
			}
			m.setEnabledLocked(mod, true, false)
		}
	}
	// Always-on background services (ChatLog, Social, ChestIndex, Friends) stay enabled.
	for _, mod := range m.modules {
		if _, svc := mod.(Service); svc && !mod.Enabled() {
			m.setEnabledLocked(mod, true, false)
		}
	}
	m.mu.Unlock()
	go m.tickLoop()
}

// Stop disables every module (undoing client effects where the connection is still alive) and
// stops ticking. Enabled state is saved first so it comes back next join.
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	path, seq, f, save := m.prepareSaveLocked()
	m.stopped = true // after this nothing may save: the session's modules are all forced off
	close(m.stop)
	for _, mod := range m.modules {
		if mod.Enabled() {
			_ = safeCall(func() error { return mod.OnDisable(m.ctx, m.world) })
			mod.setEnabled(false)
		}
		if c, ok := mod.(interface{ sessionClose() }); ok {
			_ = safeCall(func() error { c.sessionClose(); return nil })
		} else if f, ok := mod.(interface{ Flush() error }); ok {
			_ = safeCall(f.Flush)
		}
	}
	m.mu.Unlock()
	if save {
		m.writeSave(path, seq, f)
	}
}

// Stopped reports whether Stop has already saved state and shut down this manager.
func (m *Manager) Stopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

// Panic turns every module off, stops all running macros, and saves that.
func (m *Manager) Panic() {
	if m.inTickGoroutine() {
		m.enqueuePostTick(m.Panic)
		return
	}
	m.mu.Lock()
	for _, mod := range m.modules {
		if _, svc := mod.(Service); svc {
			continue
		}
		if mod.Enabled() {
			m.setEnabledLocked(mod, false, false)
		}
		if mm, ok := mod.(*MacroMod); ok {
			mm.engine.StopAll()
		}
	}
	path, seq, f, save := m.prepareSaveLocked()
	m.mu.Unlock()
	if save {
		m.writeSave(path, seq, f)
	}
}

func curGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	b := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	i := bytes.IndexByte(b, ' ')
	if i <= 0 {
		return 0
	}
	id, _ := strconv.ParseUint(string(b[:i]), 10, 64)
	return id
}

func (m *Manager) inTickGoroutine() bool {
	gid := m.tickGID.Load()
	return gid != 0 && curGoroutineID() == gid
}

func (m *Manager) enqueuePostTick(fn func()) {
	m.queueMu.Lock()
	m.postTick = append(m.postTick, fn)
	m.queueMu.Unlock()
}

func (m *Manager) drainPostTick() {
	for range 16 {
		m.queueMu.Lock()
		if len(m.postTick) == 0 {
			m.queueMu.Unlock()
			return
		}
		batch := m.postTick
		m.postTick = nil
		m.queueMu.Unlock()
		for _, fn := range batch {
			_ = safeCall(func() error { fn(); return nil })
		}
	}
}

func (m *Manager) tickOnce() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.tickGID.Store(curGoroutineID())
	func() {
		defer func() {
			m.tickGID.Store(0)
			m.mu.Unlock()
		}()
		if err := safeCall(func() error { m.world.Inv.Tick(); return nil }); err != nil {
			slog.Error("inventory tick panic", "err", err)
		}
		for _, mod := range m.modules {
			if mod.Enabled() {
				m.report(mod, safeCall(func() error { return mod.OnTick(m.ctx, m.world) }))
			}
		}
	}()
	m.drainPostTick()
}

func (m *Manager) tickLoop() {
	for {
		err := supervise.Run(slog.Default(), "hack.tickLoop", func() error {
			t := time.NewTicker(TickInterval)
			defer t.Stop()
			for {
				select {
				case <-m.stop:
					return nil
				case <-t.C:
					m.tickOnce()
				}
			}
		})
		if err == nil {
			return
		}
		select {
		case <-m.stop:
			return
		case <-time.After(TickInterval):
		}
	}
}

// safeCall turns a module panic into an error so one buggy module cannot kill the session.
func safeCall(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("module panic", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return f()
}

// report prints a module error to chat at most once every 5s per module.
func (m *Manager) report(mod Module, err error) {
	if err == nil {
		return
	}
	if last, ok := m.errs[mod.ID()]; ok && time.Since(last) < 5*time.Second {
		return
	}
	m.errs[mod.ID()] = time.Now()
	_ = m.ctx.Say(fmt.Sprintf("§c%s error:§r %v", mod.Name(), err))
}

// HandleClient updates the world and runs client->server hooks. drop=true means swallow pk.
func (m *Manager) HandleClient(pk packet.Packet) (packet.Packet, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.world.isOwnEquipEcho(pk) {
		return nil, true
	}
	_ = safeCall(func() error { m.world.Inv.ObserveClient(pk); return nil })
	_ = safeCall(func() error { m.world.ObserveClient(pk); return nil })
	for _, mod := range m.modules {
		if !mod.Enabled() {
			if p, ok := pk.(*packet.PlayerAuthInput); ok {
				if d, ok := mod.(digger); ok { // stopped half way through a block
					d.digging().flushAbort(p)
				}
			}
			if obs, ok := mod.(passiveClientObserver); ok {
				if err := safeCall(func() error { obs.observeClientPacket(m.ctx, m.world, pk); return nil }); err != nil {
					m.report(mod, err)
				}
			}
			continue
		}
		var out packet.Packet
		var drop bool
		err := safeCall(func() error { out, drop = mod.OnClientPacket(m.ctx, m.world, pk); return nil })
		if err != nil {
			m.report(mod, err)
			continue
		}
		if drop {
			return nil, true
		}
		if out != nil {
			pk = out
		}
	}
	return pk, false
}

// digger is a module that breaks blocks. When it is turned off in the middle of one, the manager still
// sends the server the abort, on the player's next input.
type digger interface{ digging() *blockBreaker }

func (b *AutoBuilder) digging() *blockBreaker  { return &b.excavation.breaker }
func (m *AutoTunnel) digging() *blockBreaker   { return &m.breaker }
func (m *DiamondMiner) digging() *blockBreaker { return &m.breaker }
func (m *Surface) digging() *blockBreaker      { return &m.breaker }
func (m *TreeChop) digging() *blockBreaker     { return &m.breaker }
func (m *VeinMiner) digging() *blockBreaker    { return &m.breaker }

// passiveClientObserver lets a disabled module watch client packets read-only (e.g. the miner's
// area selection taps). Enabled modules see them through OnClientPacket instead.
type passiveClientObserver interface {
	observeClientPacket(ctx Ctx, w *World, pk packet.Packet)
}

// passiveServerObserver is an optional hook for disabled modules that still need to keep
// passive read-only state (e.g. online player list) current without sending alerts or packets.
type passiveServerObserver interface {
	observeServerPacket(w *World, pk packet.Packet)
}

// HandleServer updates the world and runs server->client hooks. drop=true means swallow pk.
func (m *Manager) HandleServer(pk packet.Packet) (packet.Packet, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var dropInv bool
	if err := safeCall(func() error { dropInv = m.world.Inv.ObserveServer(m.ctx, pk); return nil }); err == nil && dropInv {
		return nil, true
	}
	_ = safeCall(func() error { m.world.ObserveServer(pk); return nil })
	for _, mod := range m.modules {
		if !mod.Enabled() {
			if obs, ok := mod.(passiveServerObserver); ok {
				if err := safeCall(func() error { obs.observeServerPacket(m.world, pk); return nil }); err != nil {
					m.report(mod, err)
				}
			}
			continue
		}
		var out packet.Packet
		var drop bool
		err := safeCall(func() error { out, drop = mod.OnServerPacket(m.ctx, m.world, pk); return nil })
		if err != nil {
			m.report(mod, err)
			continue
		}
		if drop {
			return nil, true
		}
		if out != nil {
			pk = out
		}
	}
	return pk, false
}

// SetEnabled turns a module on or off and saves. It returns why a module would not start.
func (m *Manager) SetEnabled(id string, on bool) error {
	if m.inTickGoroutine() {
		m.enqueuePostTick(func() { _ = m.SetEnabled(id, on) })
		return nil
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errStopped
	}
	mod, ok := m.Module(id)
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown module %q", id)
	}
	err := m.setEnabledLocked(mod, on, true)
	path, seq, f, save := m.prepareSaveLocked()
	m.mu.Unlock()
	if save {
		m.writeSave(path, seq, f)
	}
	return err
}

// Toggle flips a module and saves.
func (m *Manager) Toggle(id string) error {
	if m.inTickGoroutine() {
		m.enqueuePostTick(func() { _ = m.Toggle(id) })
		return nil
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errStopped
	}
	mod, ok := m.Module(id)
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown module %q", id)
	}
	err := m.setEnabledLocked(mod, !mod.Enabled(), true)
	path, seq, f, save := m.prepareSaveLocked()
	m.mu.Unlock()
	if save {
		m.writeSave(path, seq, f)
	}
	return err
}

var errStopped = errors.New("that game session has ended; join again")

// ShownError is a module failure the player has already been told about in chat.
type ShownError struct{ error }

func (e ShownError) Unwrap() error { return e.error }

// setEnabledLocked switches a module and says in chat when that fails (or, with announce, works).
func (m *Manager) setEnabledLocked(mod Module, on, announce bool) error {
	if mod.Enabled() == on {
		return nil
	}
	if err := m.switchLocked(mod, on); err != nil {
		_ = m.ctx.Say(fmt.Sprintf("§c%s:§r %v", mod.Name(), err))
		return ShownError{fmt.Errorf("%s: %w", mod.Name(), err)}
	}
	if announce {
		state := "§cOFF"
		if on {
			state = "§aON"
			if nothingToTarget(mod) {
				state += "§r, but it has nothing to do: Players, Hostile mobs and Passive mobs are all off in its settings."
			}
		}
		_ = m.ctx.Say(mod.Name() + " " + state)
	}
	return nil
}

// nothingToTarget reports whether every kind of target a module could act on is switched off.
func nothingToTarget(mod Module) bool {
	asks := false
	for _, s := range mod.Settings() {
		b, ok := s.(*BoolSetting)
		if !ok {
			continue
		}
		switch b.ID() {
		case "players", "hostile", "passive", "items":
			if b.Value {
				return false
			}
			asks = asks || b.ID() == "players"
		}
	}
	return asks
}

func (m *Manager) switchLocked(mod Module, on bool) error {
	if mod.Enabled() == on {
		return nil
	}
	var err error
	if on {
		mod.setEnabled(true)
		err = safeCall(func() error { return mod.OnEnable(m.ctx, m.world) })
		if err != nil {
			mod.setEnabled(false)
		}
	} else {
		err = safeCall(func() error { return mod.OnDisable(m.ctx, m.world) })
		mod.setEnabled(false)
	}
	return err
}

// Set changes one setting and saves.
func (m *Manager) Set(id, setting, value string) error {
	if m.inTickGoroutine() {
		m.enqueuePostTick(func() { _ = m.Set(id, setting, value) })
		return nil
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errStopped
	}
	mod, ok := m.Module(id)
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown module %q", id)
	}
	for _, s := range mod.Settings() {
		if strings.EqualFold(s.ID(), setting) {
			if err := s.Set(value); err != nil {
				m.mu.Unlock()
				return err
			}
			path, seq, f, save := m.prepareSaveLocked()
			m.mu.Unlock()
			if save {
				m.writeSave(path, seq, f)
			}
			return nil
		}
	}
	m.mu.Unlock()
	return fmt.Errorf("%s has no setting %q", mod.Name(), setting)
}

// ---- persistence ----

type savedModule struct {
	Enabled  bool              `json:"enabled"`
	Settings map[string]string `json:"settings,omitempty"`
}

type savedFile struct {
	Modules map[string]savedModule `json:"modules"`
	World   map[string]bool        `json:"world,omitempty"`
}

// load applies saved settings and returns the IDs that were enabled. Caller holds mu.
func (m *Manager) load() []string {
	if m.path == "" {
		return nil
	}
	hacksFileMu.Lock()
	f, err := readSavedFileLocked(m.path)
	hacksFileMu.Unlock()
	if err != nil {
		m.keepFile = true
		slog.Warn("hack settings unreadable; using defaults and not saving this session", "path", m.path, "err", err)
		return nil
	}
	return applySaved(m.modules, f)
}

func (m *Manager) prepareSaveLocked() (string, uint64, savedFile, bool) {
	if m.path == "" || m.stopped || m.keepFile {
		return "", 0, savedFile{}, false
	}
	m.saveSeq++
	return m.path, m.saveSeq, snapshotModules(m.modules), true
}

func (m *Manager) writeSave(path string, seq uint64, f savedFile) {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	if seq <= m.writtenSeq {
		return
	}
	hacksFileMu.Lock()
	err := fsutil.WriteJSONAtomic(path, f, 0o600)
	hacksFileMu.Unlock()
	if err != nil {
		slog.Warn("module settings save failed", "path", path, "err", err)
		return
	}
	m.writtenSeq = seq
}

// saveLocked snapshots under m.mu, releases m.mu for disk I/O, then re-acquires m.mu.
func (m *Manager) saveLocked() {
	path, seq, f, ok := m.prepareSaveLocked()
	if !ok {
		return
	}
	m.mu.Unlock()
	m.writeSave(path, seq, f)
	m.mu.Lock()
}

// ---- chat commands ----

// Command handles a dot-command. handled=false means it is not a hack command.
func (m *Manager) Command(line string) (handled bool, err error) {
	if m.inTickGoroutine() {
		m.enqueuePostTick(func() { _, _ = m.Command(line) })
		return true, nil
	}
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) == 0 {
		return false, nil
	}
	cmd, args := strings.ToLower(f[0]), f[1:]
	switch cmd {
	case ".gui", ".clickgui", ".hackmenu":
		return true, m.OpenGUI(8)
	case ".t", ".toggle":
		if len(args) == 0 {
			return true, m.ctx.Say("Usage: .t <module> [on|off]   (see .hacks)")
		}
		want := ""
		if last := strings.ToLower(args[len(args)-1]); len(args) > 1 && (last == "on" || last == "off") {
			want, args = last, args[:len(args)-1]
		}
		return true, m.chatSwitch(strings.Join(args, ""), want)
	case ".set":
		if len(args) < 3 {
			return true, m.ctx.Say("Usage: .set <module> <setting> <value>   (see .info <module>)")
		}
		return true, m.chatSet(args[0], args[1], strings.Join(args[2:], " "))
	case ".hacks", ".modules", ".list":
		return true, m.ctx.Say(m.listLine())
	case ".preset":
		return true, m.handlePresetCommand(args)
	case ".info":
		if len(args) == 0 {
			return true, m.ctx.Say("Usage: .info <module>")
		}
		m.mu.Lock()
		mod, ok := m.Module(strings.Join(args, ""))
		m.mu.Unlock()
		if !ok {
			return true, m.ctx.Say("unknown module " + args[0])
		}
		return true, m.ctx.Say(m.infoLine(mod))
	}
	m.mu.Lock()
	mod, ok := m.Module(strings.TrimPrefix(cmd, "."))
	m.mu.Unlock()
	if ok && len(args) == 1 { // the same for every module, also one with commands of its own (".blockesp on")
		if want := strings.ToLower(args[0]); want == "on" || want == "off" {
			return true, m.chatSwitch(mod.ID(), want)
		}
	}
	if c := m.commander(cmd); c != nil {
		m.mu.Lock()
		err := safeCall(func() error { return c.HandleCommand(m.ctx, m.world, cmd, args) })
		path, seq, f, save := m.prepareSaveLocked() // a command may have changed a setting or a switch
		m.mu.Unlock()
		if save {
			m.writeSave(path, seq, f)
		}
		if err != nil {
			return true, m.ctx.Say(err.Error())
		}
		return true, nil
	}
	// ".<module>" toggles directly, e.g. ".killaura".
	if ok && len(args) == 0 {
		return true, m.chatSwitch(mod.ID(), "")
	}
	if ok && len(args) == 1 {
		return true, m.ctx.Say(fmt.Sprintf("Usage: %s [on|off], or %s <setting> <value>   (see .info %s)", cmd, cmd, mod.ID()))
	}
	if ok && len(args) >= 2 {
		return true, m.chatSet(mod.ID(), args[0], strings.Join(args[1:], " "))
	}
	return false, nil
}

// chatSwitch turns a module "on" or "off" for a typed command, or flips it when want is empty. A module
// that will not start is a chat reply, not an error that ends the session.
func (m *Manager) chatSwitch(id, want string) error {
	if want != "" {
		m.mu.Lock()
		mod, ok := m.Module(id)
		done := ok && mod.Enabled() == (want == "on")
		m.mu.Unlock()
		if done {
			return m.ctx.Say(mod.Name() + " is already " + strings.ToUpper(want) + ".")
		}
	}
	err := m.Toggle(id)
	var shown ShownError
	if err == nil || errors.As(err, &shown) {
		return nil
	}
	return m.ctx.Say(err.Error())
}

// chatSet changes a setting for a typed command and replies with the value that was stored, which
// differs from the typed one when a number is out of range.
func (m *Manager) chatSet(id, setting, value string) error {
	if err := m.Set(id, setting, value); err != nil {
		return m.ctx.Say(err.Error())
	}
	m.mu.Lock()
	var reply string
	if mod, ok := m.Module(id); ok {
		for _, s := range mod.Settings() {
			if !strings.EqualFold(s.ID(), setting) {
				continue
			}
			reply = fmt.Sprintf("%s.%s = %s", mod.ID(), s.ID(), s.String())
			switch v := s.(type) {
			case *IntSetting:
				reply += fmt.Sprintf(" (%d to %d)", v.Min, v.Max)
			case *FloatSetting:
				reply += fmt.Sprintf(" (%g to %g)", v.Min, v.Max)
			}
		}
	}
	m.mu.Unlock()
	return m.ctx.Say(reply)
}

// commander returns the module that owns chat command cmd, if any.
func (m *Manager) commander(cmd string) Commander {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mod := range m.modules {
		if c, ok := mod.(Commander); ok {
			for _, name := range c.Commands() {
				if name == cmd {
					return c
				}
			}
		}
	}
	return nil
}

func (m *Manager) listLine() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	b.WriteString("Hacks: ")
	cat := ""
	for _, mod := range m.modules {
		if mod.Category() != cat {
			cat = mod.Category()
			b.WriteString("\n§e" + cat + ":§r ")
		}
		col := "§7"
		if mod.Enabled() {
			col = "§a"
		}
		b.WriteString(col + mod.ID() + "§r ")
	}
	return b.String()
}

func (m *Manager) infoLine(mod Module) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "§e%s§r (%s) %s\n%s", mod.Name(), mod.ID(), onOff(mod.Enabled()), mod.Description())
	for _, s := range mod.Settings() {
		fmt.Fprintf(&b, "\n  %s = %s", s.ID(), s.String())
		if e, ok := s.(*EnumSetting); ok {
			fmt.Fprintf(&b, " [%s]", strings.Join(e.Options, "/"))
		}
	}
	return b.String()
}

func onOff(v bool) string {
	if v {
		return "§aON§r"
	}
	return "§cOFF§r"
}

// ---- web/launcher catalog ----

// Info is a module snapshot for the web dashboard.
type Info struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Category    string            `json:"category"`
	Description string            `json:"description"`
	Enabled     bool              `json:"enabled"`
	Transient   bool              `json:"transient,omitempty"`
	Service     bool              `json:"service,omitempty"`
	Settings    map[string]string `json:"settings,omitempty"`
	Controls    []Control         `json:"controls,omitempty"`
}

// Control describes one setting for a UI: Type is bool, int, float or enum.
type Control struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Value   string   `json:"value"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
	Step    float64  `json:"step,omitempty"`
	Options []string `json:"options,omitempty"`
	Group   string   `json:"group,omitempty"` // Section heading it is listed under
}

// Infos snapshots every module.
func (m *Manager) Infos() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.modules))
	for _, mod := range m.modules {
		out = append(out, infoOf(mod))
	}
	return out
}

// DefaultInfos describes every registered module with default settings, for showing the
// module list while no game session is running.
func DefaultInfos() []Info {
	mods := All()
	out := make([]Info, 0, len(mods))
	for _, mod := range mods {
		out = append(out, infoOf(mod))
	}
	return out
}

func infoOf(mod Module) Info {
	_, transient := mod.(Transient)
	_, service := mod.(Service)
	in := Info{ID: mod.ID(), Name: mod.Name(), Category: mod.Category(), Description: mod.Description(),
		Enabled: mod.Enabled(), Transient: transient, Service: service, Settings: map[string]string{}}
	for _, s := range mod.Settings() {
		in.Settings[s.ID()] = s.String()
		c := Control{ID: s.ID(), Name: s.Name(), Value: s.String()}
		switch v := s.(type) {
		case *BoolSetting:
			c.Type = "bool"
		case *IntSetting:
			c.Type, c.Min, c.Max, c.Step = "int", float64(v.Min), float64(v.Max), 1
		case *FloatSetting:
			c.Type, c.Min, c.Max, c.Step = "float", v.Min, v.Max, v.Step
		case *EnumSetting:
			c.Type, c.Options = "enum", v.Options
		case *StringSetting:
			c.Type = "text"
		}
		if g, ok := mod.(interface{ settingGroup(string) string }); ok {
			c.Group = g.settingGroup(s.ID())
		}
		in.Controls = append(in.Controls, c)
	}
	return in
}

// ---- ClickGUI (Bedrock forms) ----

// OwnsForm reports whether a form response belongs to the ClickGUI.
func (m *Manager) OwnsForm(id uint32) bool { return id >= FormIDBase }

// HandleForm processes a ClickGUI form response.
func (m *Manager) HandleForm(p *packet.ModalFormResponse) error {
	m.mu.Lock()
	if p.FormID != m.formID || m.formHandler == nil {
		m.mu.Unlock()
		return nil
	}
	handler, reopen, retries, id := m.formHandler, m.formReopen, m.formRetries, m.formID
	m.formHandler = nil
	m.mu.Unlock()
	if reason, cancelled := p.CancelReason.Value(); cancelled {
		if reason == packet.ModalFormCancelReasonUserBusy && retries > 0 && reopen != nil {
			// Bedrock reports busy while chat is still closing; try again shortly.
			time.AfterFunc(500*time.Millisecond, func() {
				_ = supervise.Run(slog.Default(), "hack.formReopen", func() error {
					m.mu.Lock()
					same := m.formID == id && !m.stopped
					m.mu.Unlock()
					if same {
						_ = reopen(retries - 1)
					}
					return nil
				})
			})
		}
		return nil
	}
	raw, ok := p.ResponseData.Value()
	if !ok {
		return nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	return safeCall(func() error { return handler(raw) })
}

func (m *Manager) sendForm(form any, handler func(raw []byte) error, reopen func(int) error, retries int) error {
	data, err := json.Marshal(form)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.formSeq++
	m.formID = FormIDBase + m.formSeq
	m.formHandler, m.formReopen, m.formRetries = handler, reopen, retries
	id := m.formID
	m.mu.Unlock()
	return m.ctx.SendToClient(&packet.ModalFormRequest{FormID: id, FormData: data})
}

type button struct {
	Text string `json:"text"`
}

type menuForm struct {
	Type    string   `json:"type"`
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Buttons []button `json:"buttons"`
}

type customForm struct {
	Type    string           `json:"type"`
	Title   string           `json:"title"`
	Content []map[string]any `json:"content"`
}

func menuIndex(raw []byte) (int, bool) {
	var idx *int
	if json.Unmarshal(raw, &idx) != nil || idx == nil {
		return 0, false
	}
	return *idx, true
}

// OpenGUI shows the category list. retries covers "player busy" while chat closes.
func (m *Manager) OpenGUI(retries int) error {
	m.mu.Lock()
	counts := map[string][2]int{}
	for _, mod := range m.modules {
		if _, svc := mod.(Service); svc {
			continue
		}
		c := counts[mod.Category()]
		c[1]++
		if mod.Enabled() {
			c[0]++
		}
		counts[mod.Category()] = c
	}
	m.mu.Unlock()
	var cats []string
	var buttons []button
	for _, c := range Categories {
		if n, ok := counts[c]; ok {
			cats = append(cats, c)
			buttons = append(buttons, button{Text: fmt.Sprintf("%s\n%d of %d on", c, n[0], n[1])})
		}
	}
	buttons = append(buttons, button{Text: "Turn all modules off"})
	return m.sendForm(menuForm{Type: "form", Title: "Modules",
		Content: "Pick a group. Typing .<module> in chat switches a module on or off.", Buttons: buttons},
		func(raw []byte) error {
			i, ok := menuIndex(raw)
			if !ok {
				return nil
			}
			if i == len(cats) {
				m.Panic()
				return m.ctx.Say("All modules are off.")
			}
			if i >= 0 && i < len(cats) {
				return m.openCategory(cats[i], 0)
			}
			return nil
		}, m.OpenGUI, retries)
}

func (m *Manager) openCategory(cat string, retries int) error {
	m.mu.Lock()
	var mods []Module
	var buttons []button
	for _, mod := range m.modules {
		if _, svc := mod.(Service); svc {
			continue
		}
		if mod.Category() == cat {
			mods = append(mods, mod)
			state := "Off"
			if mod.Enabled() {
				state = "On"
			}
			buttons = append(buttons, button{Text: mod.Name() + "\n" + state})
		}
	}
	m.mu.Unlock()
	buttons = append(buttons, button{Text: "Back"})
	return m.sendForm(menuForm{Type: "form", Title: cat, Content: "Tap a module to switch it and change its settings.", Buttons: buttons},
		func(raw []byte) error {
			i, ok := menuIndex(raw)
			if !ok {
				return nil
			}
			if i == len(mods) {
				return m.OpenGUI(0)
			}
			if i >= 0 && i < len(mods) {
				return m.openModule(mods[i], 0)
			}
			return nil
		}, func(r int) error { return m.openCategory(cat, r) }, retries)
}

// openModule shows a custom form: enabled toggle + every setting.
func (m *Manager) openModule(mod Module, retries int) error {
	m.mu.Lock()
	content := []map[string]any{
		{"type": "label", "text": GameText(mod.Description())},
		{"type": "toggle", "text": "Enabled", "default": mod.Enabled()},
	}
	settings := mod.Settings()
	for _, s := range settings {
		switch v := s.(type) {
		case *BoolSetting:
			content = append(content, map[string]any{"type": "toggle", "text": v.Name(), "default": v.Value})
		case *FloatSetting:
			step := v.Step
			if step <= 0 {
				step = (v.Max - v.Min) / 20
			}
			content = append(content, map[string]any{"type": "slider", "text": v.Name(), "min": v.Min, "max": v.Max, "step": step, "default": v.Value})
		case *IntSetting:
			content = append(content, map[string]any{"type": "slider", "text": v.Name(), "min": v.Min, "max": v.Max, "step": 1, "default": v.Value})
		case *EnumSetting:
			content = append(content, map[string]any{"type": "dropdown", "text": v.Name(), "options": v.Options, "default": v.Index()})
		default:
			content = append(content, map[string]any{"type": "input", "text": s.Name(), "default": s.String()})
		}
	}
	m.mu.Unlock()
	return m.sendForm(customForm{Type: "custom_form", Title: mod.Name(), Content: content},
		func(raw []byte) error {
			if err := m.applyModuleForm(mod, raw); err != nil {
				_ = m.ctx.Say(err.Error())
			}
			return m.openCategory(mod.Category(), 0)
		}, func(r int) error { return m.openModule(mod, r) }, retries)
}

func (m *Manager) applyModuleForm(mod Module, raw []byte) error {
	var vals []any
	if err := json.Unmarshal(raw, &vals); err != nil {
		return fmt.Errorf("bad form response: %w", err)
	}
	settings := mod.Settings()
	if len(vals) < 2+len(settings) {
		return errors.New("form response too short")
	}
	m.mu.Lock()
	var errs []error
	for i, s := range settings {
		v := vals[2+i]
		switch st := s.(type) {
		case *EnumSetting:
			if f, ok := v.(float64); ok && int(f) >= 0 && int(f) < len(st.Options) {
				st.Value = st.Options[int(f)]
			}
		default:
			if err := s.Set(fmt.Sprint(v)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	on, _ := vals[1].(bool)
	m.setEnabledLocked(mod, on, true)
	path, seq, f, save := m.prepareSaveLocked()
	m.mu.Unlock()
	if save {
		m.writeSave(path, seq, f)
	}
	return errors.Join(errs...)
}
