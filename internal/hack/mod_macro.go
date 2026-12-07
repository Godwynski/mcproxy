package hack

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/macro"
	"mcproxy/internal/nav"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const macroWaypointStatInterval = 2 * time.Second

type cachedWaypoint struct {
	Name      string
	X, Y, Z   float64
	Dimension int32
}

// MacroMod hosts the macro.Engine inside a hack session and runs steps from OnTick.
type MacroMod struct {
	*Base
	engine         *macro.Engine
	clock          func() time.Time
	mgr            *Manager
	macrosPath     string
	waypointsPath  string
	loaded         bool
	commandRunner  func(line string) error
	waypointLookup func(name string) (float64, float64, float64, bool)

	wpMu        sync.Mutex
	wpStore     *nav.WaypointStore
	wpTargetID  string
	wpLastStat  time.Time
	wpModTime   time.Time
	wpSize      int64
	wpHasFile   bool
	wpCache     []cachedWaypoint
	wpReadCount int // test observability for cache hits
	wpStatCount int // test observability for stat throttling

	chatMu       sync.Mutex
	lastChatSent time.Time
}

func init() { Register(func() Module { return NewMacro() }) }

// NewMacro returns a disabled MacroMod using the real system clock.
func NewMacro() *MacroMod {
	return NewMacroWithClock(time.Now)
}

// NewMacroWithClock returns a disabled MacroMod using an injected clock (for deterministic tests).
func NewMacroWithClock(clock func() time.Time) *MacroMod {
	if clock == nil {
		clock = time.Now
	}
	return &MacroMod{
		Base:   NewBase("macro", "Macro", CatOther, "Runs automated step macros from macros.json (.macro run|stop|list|reload)."),
		engine: macro.NewEngine(clock),
		clock:  clock,
	}
}

// SetWaypointStore injects an in-memory nav.WaypointStore for waypoint condition lookups.
func (m *MacroMod) SetWaypointStore(store *nav.WaypointStore, targetID string) {
	m.wpMu.Lock()
	m.wpStore = store
	m.wpTargetID = targetID
	m.wpMu.Unlock()
}

func (m *MacroMod) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.macrosPath = filepath.Join(dir, "macros.json")
	m.waypointsPath = filepath.Join(dir, "waypoints.json")
	_ = m.Reload()
}

func (m *MacroMod) setManager(mgr *Manager) {
	m.mgr = mgr
}

// Engine exposes the underlying macro engine.
func (m *MacroMod) Engine() *macro.Engine { return m.engine }

// Reload reads and validates macros.json from disk, replacing loaded definitions on success.
func (m *MacroMod) Reload() error {
	if m.macrosPath == "" {
		return errors.New("macros path is not configured")
	}
	f, err := macro.LoadFile(m.macrosPath)
	if err != nil {
		if os.IsNotExist(err) {
			m.engine.Load(nil)
			m.loaded = true
			return nil
		}
		return err
	}
	m.engine.Load(f)
	m.loaded = true
	return nil
}

func (m *MacroMod) Commands() []string { return []string{".macro"} }

func (m *MacroMod) OnEnable(_ Ctx, _ *World) error {
	if !m.loaded && m.macrosPath != "" {
		_ = m.Reload()
	}
	m.engine.OnJoin()
	return nil
}

func (m *MacroMod) OnDisable(_ Ctx, _ *World) error {
	m.engine.StopAll()
	return nil
}

func (m *MacroMod) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if !m.Enabled() {
		return pk, false
	}
	if t, ok := pk.(*packet.Text); ok {
		m.engine.OnChat(t.Message)
		if t.SourceName != "" {
			m.engine.OnChat(t.SourceName + ": " + t.Message)
		}
	}
	return pk, false
}

func (m *MacroMod) OnTick(ctx Ctx, w *World) error {
	if !m.Enabled() {
		return nil
	}
	m.engine.Tick(macroEnv{mod: m, ctx: ctx, w: w})
	return nil
}

func (m *MacroMod) HandleCommand(ctx Ctx, _ *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say("Usage: .macro <run <name>|stop [name]|list|reload>")
	}
	switch strings.ToLower(args[0]) {
	case "list":
		st := m.engine.Status()
		if len(st) == 0 {
			return ctx.Say("No macros loaded. Place macros.json in the data dir and run .macro reload.")
		}
		var b strings.Builder
		b.WriteString("Macros:")
		for _, s := range st {
			state := "§7idle§r"
			if s.Running {
				state = "§aRUNNING§r"
			}
			fmt.Fprintf(&b, "\n  %s [%s] (%s, %d steps)", s.Name, state, s.Trigger, s.Steps)
		}
		return ctx.Say(b.String())
	case "run":
		if len(args) < 2 {
			return ctx.Say("Usage: .macro run <name>")
		}
		if !m.Enabled() {
			return ctx.Say("Macro module is OFF. Enable it first with .t macro.")
		}
		if err := m.engine.Start(args[1]); err != nil {
			return err
		}
		return ctx.Say("Started macro " + args[1] + ".")
	case "stop":
		name := ""
		if len(args) >= 2 {
			name = args[1]
		}
		if err := m.engine.Stop(name); err != nil {
			return err
		}
		if name == "" {
			return ctx.Say("Stopped all running macros.")
		}
		return ctx.Say("Stopped macro " + name + ".")
	case "reload":
		if err := m.Reload(); err != nil {
			return fmt.Errorf("reload macros.json: %w", err)
		}
		return ctx.Say(fmt.Sprintf("Reloaded %d macro(s).", len(m.engine.Status())))
	default:
		return ctx.Say("Usage: .macro <run <name>|stop [name]|list|reload>")
	}
}

type macroEnv struct {
	mod *MacroMod
	ctx Ctx
	w   *World
}

func (e macroEnv) Health() float64 {
	if e.w == nil {
		return 0
	}
	return float64(e.w.Self.Health)
}

func (e macroEnv) Hunger() float64 {
	if e.w == nil {
		return 0
	}
	return float64(e.w.Self.Hunger)
}

func (e macroEnv) Dead() bool {
	return e.w != nil && e.w.Self.Dead
}

func (e macroEnv) HasItem(substr string) bool {
	return e.w != nil && e.w.FindItem(substr) >= 0
}

func (e macroEnv) ModuleEnabled(id string) bool {
	if e.mod.mgr == nil {
		return false
	}
	mod, ok := e.mod.mgr.Module(id)
	return ok && mod.Enabled()
}

func (e macroEnv) Position() (float64, float64, float64) {
	if e.w == nil {
		return 0, 0, 0
	}
	feet := e.w.Self.Feet()
	return float64(feet.X()), float64(feet.Y()), float64(feet.Z())
}

func (e macroEnv) Waypoint(name string) (float64, float64, float64, bool) {
	if e.mod.waypointLookup != nil {
		return e.mod.waypointLookup(name)
	}
	if e.w == nil {
		return 0, 0, 0, false
	}
	dim := e.w.Self.Dimension

	e.mod.wpMu.Lock()
	store := e.mod.wpStore
	targetID := e.mod.wpTargetID
	e.mod.wpMu.Unlock()
	if store != nil {
		if wp, ok := store.Find(targetID, name); ok && wp.Dimension == dim {
			return float64(wp.X), float64(wp.Y), float64(wp.Z), true
		}
		return 0, 0, 0, false
	}

	if e.mod.waypointsPath == "" {
		return 0, 0, 0, false
	}
	return e.mod.lookupCachedWaypoint(name, dim)
}

func (m *MacroMod) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

func (m *MacroMod) lookupCachedWaypoint(name string, dim int32) (float64, float64, float64, bool) {
	now := m.now()
	m.wpMu.Lock()
	defer m.wpMu.Unlock()

	needStat := m.wpLastStat.IsZero() || now.Sub(m.wpLastStat) >= macroWaypointStatInterval
	if needStat {
		m.wpLastStat = now
		m.wpStatCount++
		info, err := os.Stat(m.waypointsPath)
		if err != nil {
			m.wpHasFile = false
			m.wpCache = nil
		} else if !m.wpHasFile || !info.ModTime().Equal(m.wpModTime) || info.Size() != m.wpSize {
			m.wpReadCount++
			data, rerr := os.ReadFile(m.waypointsPath)
			if rerr != nil {
				m.wpHasFile = false
				m.wpCache = nil
			} else {
				var wf struct {
					Targets map[string][]struct {
						Name      string  `json:"name"`
						X         float32 `json:"x"`
						Y         float32 `json:"y"`
						Z         float32 `json:"z"`
						Dimension int32   `json:"dimension"`
					} `json:"targets"`
				}
				if json.Unmarshal(data, &wf) == nil {
					var parsed []cachedWaypoint
					for _, list := range wf.Targets {
						for _, wp := range list {
							parsed = append(parsed, cachedWaypoint{
								Name:      wp.Name,
								X:         float64(wp.X),
								Y:         float64(wp.Y),
								Z:         float64(wp.Z),
								Dimension: wp.Dimension,
							})
						}
					}
					m.wpCache = parsed
					m.wpModTime = info.ModTime()
					m.wpSize = info.Size()
					m.wpHasFile = true
				}
			}
		}
	}

	for _, wp := range m.wpCache {
		if wp.Dimension == dim && strings.EqualFold(wp.Name, name) {
			return wp.X, wp.Y, wp.Z, true
		}
	}
	return 0, 0, 0, false
}

func (e macroEnv) SendChat(msg string) error {
	now := e.mod.now()
	e.mod.chatMu.Lock()
	if !e.mod.lastChatSent.IsZero() && now.Sub(e.mod.lastChatSent) < macro.MinChatInterval {
		e.mod.chatMu.Unlock()
		return fmt.Errorf("macro chat rate limited (min %s between sends)", macro.MinChatInterval)
	}
	e.mod.lastChatSent = now
	e.mod.chatMu.Unlock()

	var src, xuid string
	if e.w != nil {
		src = e.w.Self.Name
		xuid = e.w.Self.XUID
	}
	return e.ctx.SendToServer(&packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: src,
		XUID:       xuid,
		Message:    msg,
	})
}

func (e macroEnv) ToggleModule(id string) error {
	if e.mod.mgr == nil {
		return fmt.Errorf("unknown module %q", id)
	}
	if e.mod.mgr.inTickGoroutine() {
		return e.mod.mgr.Toggle(id)
	}
	if e.mod.mgr.mu.TryLock() {
		e.mod.mgr.mu.Unlock()
		return e.mod.mgr.Toggle(id)
	}
	mod, ok := e.mod.mgr.Module(id)
	if !ok {
		return fmt.Errorf("unknown module %q", id)
	}
	e.mod.mgr.setEnabledLocked(mod, !mod.Enabled(), true)
	e.mod.mgr.saveLocked()
	return nil
}

func (e macroEnv) SetModule(id string, on bool) error {
	if e.mod.mgr == nil {
		return fmt.Errorf("unknown module %q", id)
	}
	if e.mod.mgr.inTickGoroutine() {
		return e.mod.mgr.SetEnabled(id, on)
	}
	if e.mod.mgr.mu.TryLock() {
		e.mod.mgr.mu.Unlock()
		return e.mod.mgr.SetEnabled(id, on)
	}
	mod, ok := e.mod.mgr.Module(id)
	if !ok {
		return fmt.Errorf("unknown module %q", id)
	}
	e.mod.mgr.setEnabledLocked(mod, on, true)
	e.mod.mgr.saveLocked()
	return nil
}

func (e macroEnv) RunCommand(line string) error {
	if e.mod.commandRunner != nil {
		return e.mod.commandRunner(line)
	}
	if e.mod.mgr == nil {
		return nil
	}
	trimmed := strings.TrimSpace(line)
	if strings.EqualFold(trimmed, ".panic") {
		if e.mod.mgr.inTickGoroutine() {
			e.mod.mgr.Panic()
			return nil
		}
		if e.mod.mgr.mu.TryLock() {
			e.mod.mgr.mu.Unlock()
			e.mod.mgr.Panic()
			return nil
		}
		return e.execManagerCommandLocked(line)
	}
	if e.mod.mgr.inTickGoroutine() {
		_, err := e.mod.mgr.Command(line)
		return err
	}
	if e.mod.mgr.mu.TryLock() {
		e.mod.mgr.mu.Unlock()
		_, err := e.mod.mgr.Command(line)
		return err
	}
	return e.execManagerCommandLocked(line)
}

// execManagerCommandLocked dispatches Manager dot-commands while tickLoop already holds mgr.mu.
func (e macroEnv) execManagerCommandLocked(line string) error {
	m := e.mod.mgr
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) == 0 {
		return nil
	}
	cmd, args := strings.ToLower(f[0]), f[1:]
	switch cmd {
	case ".panic":
		for _, mod := range m.modules {
			if mod.Enabled() {
				m.setEnabledLocked(mod, false, false)
			}
		}
		e.mod.engine.StopAll()
		m.saveLocked()
		return nil
	case ".preset":
		return m.handlePresetCommandLocked(args)
	case ".t", ".toggle":
		if len(args) == 0 {
			return nil
		}
		return e.ToggleModule(strings.Join(args, ""))
	case ".set":
		if len(args) < 3 {
			return fmt.Errorf("usage: .set <module> <setting> <value>")
		}
		mod, ok := m.Module(args[0])
		if !ok {
			return fmt.Errorf("unknown module %q", args[0])
		}
		for _, s := range mod.Settings() {
			if strings.EqualFold(s.ID(), args[1]) {
				if err := s.Set(strings.Join(args[2:], " ")); err != nil {
					return err
				}
				m.saveLocked()
				return nil
			}
		}
		return fmt.Errorf("%s has no setting %q", mod.Name(), args[1])
	}
	for _, mod := range m.modules {
		if c, ok := mod.(Commander); ok {
			for _, name := range c.Commands() {
				if name == cmd {
					return c.HandleCommand(e.ctx, e.w, cmd, args)
				}
			}
		}
	}
	if mod, ok := m.Module(strings.TrimPrefix(cmd, ".")); ok {
		if len(args) == 0 {
			return e.ToggleModule(mod.ID())
		}
		if len(args) >= 2 {
			for _, s := range mod.Settings() {
				if strings.EqualFold(s.ID(), args[0]) {
					if err := s.Set(strings.Join(args[1:], " ")); err != nil {
						return err
					}
					m.saveLocked()
					return nil
				}
			}
			return fmt.Errorf("%s has no setting %q", mod.Name(), args[0])
		}
	}
	return fmt.Errorf("unhandled command %q", cmd)
}
