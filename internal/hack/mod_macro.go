package hack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/macro"
	"mcproxy/internal/nav"
	"mcproxy/internal/social"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// MacroMod hosts the macro.Engine inside a hack session and runs steps from OnTick.
type MacroMod struct {
	*Base
	engine         *macro.Engine
	clock          func() time.Time
	mgr            *Manager
	loadMu         sync.Mutex
	macrosPath     string
	loaded         bool
	skipJoin       bool // a manual run is switching the module on: no on_join macros
	commandRunner  func(line string) error
	waypointLookup func(name string) (float64, float64, float64, bool)

	wpMu       sync.Mutex
	wpStore    *nav.WaypointStore
	wpTargetID string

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
		Base:   NewBase("macro", "Macro", CatOther, "Runs the macros you made in Jobs > Macros."),
		engine: macro.NewEngine(clock),
		clock:  clock,
	}
}

// SetWaypointStore sets the waypoint store and the world (target) that waypoint conditions read.
func (m *MacroMod) SetWaypointStore(store *nav.WaypointStore, targetID string) {
	m.wpMu.Lock()
	m.wpStore = store
	m.wpTargetID = targetID
	m.wpMu.Unlock()
}

// SetCommandRunner sets what runs a macro's action lines, so they reach the session's own actions
// (.xray, .hud, .panic, ...) too. It is called without the manager's lock. Set it before Manager.Start.
func (m *MacroMod) SetCommandRunner(run func(line string) error) { m.commandRunner = run }

func (m *MacroMod) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.loadMu.Lock()
	m.macrosPath = filepath.Join(dir, "macros.json")
	m.loadMu.Unlock()
	_ = m.Reload()
}

func (m *MacroMod) setManager(mgr *Manager) {
	m.mgr = mgr
}

// Engine exposes the underlying macro engine.
func (m *MacroMod) Engine() *macro.Engine { return m.engine }

// Reload reads and validates macros.json from disk, replacing loaded definitions on success.
func (m *MacroMod) Reload() error {
	m.loadMu.Lock()
	path := m.macrosPath
	m.loadMu.Unlock()
	if path == "" {
		return errors.New("macros path is not configured")
	}
	f, err := macro.LoadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			m.engine.Load(nil)
			m.loadMu.Lock()
			m.loaded = true
			m.loadMu.Unlock()
			return nil
		}
		return err
	}
	m.engine.Load(f)
	m.loadMu.Lock()
	m.loaded = true
	m.loadMu.Unlock()
	return nil
}

func (m *MacroMod) Commands() []string { return []string{".macro"} }

func (m *MacroMod) OnEnable(_ Ctx, _ *World) error {
	m.loadMu.Lock()
	needLoad := !m.loaded && m.macrosPath != ""
	m.loadMu.Unlock()
	if needLoad {
		if err := m.Reload(); err != nil {
			return fmt.Errorf("macros.json: %w", err)
		}
	}
	if !m.skipJoin {
		m.engine.OnJoin()
	}
	return nil
}

// Run starts one macro now, switching the module on for it if needed.
func (m *MacroMod) Run(name string) error {
	m.mgr.mu.Lock()
	if m.mgr.stopped {
		m.mgr.mu.Unlock()
		return errStopped
	}
	err := m.runLocked(name)
	path, seq, f, save := m.mgr.prepareSaveLocked()
	m.mgr.mu.Unlock()
	if save {
		m.mgr.writeSave(path, seq, f)
	}
	return err
}

func (m *MacroMod) runLocked(name string) error {
	if !m.Enabled() && m.mgr != nil {
		m.skipJoin = true
		err := m.mgr.setEnabledLocked(m, true, false)
		m.skipJoin = false
		if err != nil {
			return err
		}
	}
	return m.engine.Start(name)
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
		msg := social.StripFormatting(t.Message) // patterns are written for the text you see
		m.engine.OnChat(msg)
		if name := social.StripFormatting(t.SourceName); name != "" {
			m.engine.OnChat(name + ": " + msg)
		}
	}
	return pk, false
}

func (m *MacroMod) OnTick(ctx Ctx, w *World) error {
	if !m.Enabled() {
		return nil
	}
	env := newMacroEnv(m, ctx, w)
	if m.mgr == nil || !m.mgr.inTickGoroutine() {
		m.engine.Tick(env)
		return nil
	}
	// The steps run once the tick has let go of the manager, so each one's error comes back to the
	// engine and a session action can take the session's lock first.
	m.mgr.enqueuePostTick(func() {
		if m.Enabled() {
			m.engine.Tick(env)
		}
	})
	return nil
}

func (m *MacroMod) HandleCommand(ctx Ctx, _ *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say("Macro: unknown action.")
	}
	switch strings.ToLower(args[0]) {
	case "list":
		st := m.engine.Status()
		if len(st) == 0 {
			return ctx.Say("No macros yet. Add one in the launcher: Jobs, then Macros.")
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
			return ctx.Say("Macro: which one?")
		}
		var shown ShownError
		if err := m.runLocked(args[1]); errors.As(err, &shown) {
			return nil // already said why
		} else if err != nil {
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
		return ctx.Say("Reloaded " + Count(len(m.engine.Status()), "macro") + ".")
	default:
		return ctx.Say("Macro: unknown action.")
	}
}

// macroEnv is what the engine sees of the game. Its world is a copy made during the tick, because the
// steps run after it.
type macroEnv struct {
	mod  *MacroMod
	ctx  Ctx
	w    *World
	jobs []string
}

// newMacroEnv is called with the manager locked.
func newMacroEnv(m *MacroMod, ctx Ctx, w *World) macroEnv {
	env := macroEnv{mod: m, ctx: ctx}
	if w != nil {
		// ItemNames is only written while the world is made.
		env.w = &World{Self: w.Self, Inventory: slices.Clone(w.Inventory), ItemNames: w.ItemNames}
	}
	if m.mgr != nil {
		env.jobs = m.mgr.taskJobsLocked()
	}
	return env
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

func (e macroEnv) Jobs() []string { return e.jobs }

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
	if store == nil {
		return 0, 0, 0, false
	}
	if wp, ok := store.Find(targetID, name); ok && wp.Dimension == dim {
		return float64(wp.X), float64(wp.Y), float64(wp.Z), true
	}
	return 0, 0, 0, false
}

func (m *MacroMod) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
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
	return e.mod.mgr.Toggle(id)
}

func (e macroEnv) SetModule(id string, on bool) error {
	if e.mod.mgr == nil {
		return fmt.Errorf("unknown module %q", id)
	}
	return e.mod.mgr.SetEnabled(id, on)
}

func (e macroEnv) RunCommand(line string) error {
	if e.mod.commandRunner != nil {
		return e.mod.commandRunner(line)
	}
	if e.mod.mgr == nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(line), ".panic") {
		e.mod.mgr.Panic()
		return nil
	}
	handled, err := e.mod.mgr.Command(line)
	if err == nil && !handled {
		return fmt.Errorf("unknown action %q", line)
	}
	return err
}
