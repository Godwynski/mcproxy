// Package hack is the client-side cheat module framework (Wurst-style) for the Bedrock proxy.
//
// Every module sees each packet in both directions, can rewrite or drop it, can inject packets
// with Ctx, and gets a 20 Hz tick. The Manager owns module state, settings, persistence, chat
// commands and the in-game ClickGUI form.
package hack

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Categories shown in the ClickGUI, in display order.
const (
	CatCombat   = "Combat"
	CatMovement = "Movement"
	CatRender   = "Render"
	CatPlayer   = "Player"
	CatWorld    = "World"
	CatOther    = "Other"
)

// Categories lists every category in ClickGUI order.
var Categories = []string{CatCombat, CatMovement, CatRender, CatPlayer, CatWorld, CatOther}

// Ctx is what a module may do to the connection. Writes are goroutine-safe and never block on
// the Manager lock, so modules can call them from inside packet hooks and ticks.
type Ctx interface {
	// SendToServer injects a packet upstream as if the client sent it.
	SendToServer(pk packet.Packet) error
	// SendToClient injects a packet downstream as if the server sent it.
	SendToClient(pk packet.Packet) error
	// Say prints a local chat line only this player sees.
	Say(msg string) error
}

// Module is one toggleable cheat. Embed *Base to get everything except the hooks you need.
type Module interface {
	ID() string // stable lowercase id used in commands and the config file, e.g. "killaura"
	Name() string
	Category() string
	Description() string
	Settings() []Setting
	Enabled() bool
	setEnabled(bool)

	// OnEnable / OnDisable run when the module is toggled (also on join if saved as enabled,
	// and OnDisable on disconnect). Use them to send/undo client-side effects.
	OnEnable(ctx Ctx, w *World) error
	OnDisable(ctx Ctx, w *World) error
	// OnClientPacket sees client->server packets. Return the (possibly replaced) packet, or
	// drop=true to swallow it. Only called while enabled.
	OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (out packet.Packet, drop bool)
	// OnServerPacket sees server->client packets. Same contract. Only called while enabled.
	OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (out packet.Packet, drop bool)
	// OnTick runs every 50ms while enabled.
	OnTick(ctx Ctx, w *World) error
}

// Commander is an optional Module extension for chat commands of its own, e.g. ".wp add home".
// Commands works whether or not the module is enabled. Names are lowercase with the leading dot.
type Commander interface {
	Commands() []string
	HandleCommand(ctx Ctx, w *World, cmd string, args []string) error
}

// Service is an optional Module extension for always-on background infrastructure (e.g. Friends,
// ChatLog, Social, ChestIndex). Service modules auto-enable on join, stay on across Panic, and
// are managed from their dedicated UI views rather than the Modules toggle grid.
type Service interface {
	BackgroundService()
}

// Base implements the boring parts of Module. Construct with NewBase.
type Base struct {
	id, name, category, desc string
	enabled                  atomic.Bool // read by web handlers without the manager lock
	settings                 []Setting
	section                  string            // heading for settings added from now on (Section)
	groups                   map[string]string // setting id -> its Section heading
}

// NewBase returns a Base. Add settings with the Bool/Float/Int/Enum helpers.
func NewBase(id, name, category, desc string) *Base {
	return &Base{id: id, name: name, category: category, desc: desc}
}

func (b *Base) ID() string          { return b.id }
func (b *Base) Name() string        { return b.name }
func (b *Base) Category() string    { return b.category }
func (b *Base) Description() string { return b.desc }
func (b *Base) Settings() []Setting { return b.settings }
func (b *Base) Enabled() bool       { return b.enabled.Load() }
func (b *Base) setEnabled(v bool)   { b.enabled.Store(v) }

func (b *Base) OnEnable(Ctx, *World) error  { return nil }
func (b *Base) OnDisable(Ctx, *World) error { return nil }
func (b *Base) OnClientPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	return pk, false
}
func (b *Base) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	return pk, false
}
func (b *Base) OnTick(Ctx, *World) error { return nil }

// Section starts a titled group: settings added after it are listed under that heading in the
// web UI, so a module with many settings reads as a few short lists.
func (b *Base) Section(title string) { b.section = title }

// settingGroup is the Section heading a setting was added under, or "".
func (b *Base) settingGroup(id string) string { return b.groups[id] }

func (b *Base) add(s Setting) {
	b.settings = append(b.settings, s)
	if b.section != "" {
		if b.groups == nil {
			b.groups = map[string]string{}
		}
		b.groups[s.ID()] = b.section
	}
}

// Bool adds a boolean setting and returns it.
func (b *Base) Bool(id, name string, def bool) *BoolSetting {
	s := &BoolSetting{id: id, name: name, Value: def}
	b.add(s)
	return s
}

// Float adds a float slider setting and returns it.
func (b *Base) Float(id, name string, def, min, max, step float64) *FloatSetting {
	s := &FloatSetting{id: id, name: name, Value: def, Min: min, Max: max, Step: step}
	b.add(s)
	return s
}

// Int adds an integer slider setting and returns it.
func (b *Base) Int(id, name string, def, min, max int) *IntSetting {
	s := &IntSetting{id: id, name: name, Value: def, Min: min, Max: max}
	b.add(s)
	return s
}

// Enum adds a choice setting and returns it. def must be one of options.
func (b *Base) Enum(id, name, def string, options ...string) *EnumSetting {
	s := &EnumSetting{id: id, name: name, Value: def, Options: options}
	b.add(s)
	return s
}

// Setting is one configurable value of a module.
type Setting interface {
	ID() string
	Name() string
	String() string
	// Set parses and applies a value; out-of-range numbers are clamped.
	Set(v string) error
}

type BoolSetting struct {
	id, name string
	Value    bool
}

func (s *BoolSetting) ID() string     { return s.id }
func (s *BoolSetting) Name() string   { return s.name }
func (s *BoolSetting) String() string { return strconv.FormatBool(s.Value) }
func (s *BoolSetting) Set(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "on", "1", "yes":
		s.Value = true
	case "false", "off", "0", "no":
		s.Value = false
	case "toggle", "!":
		s.Value = !s.Value
	default:
		return fmt.Errorf("%s: want on/off, got %q", s.id, v)
	}
	return nil
}

type FloatSetting struct {
	id, name              string
	Value, Min, Max, Step float64
}

func (s *FloatSetting) ID() string     { return s.id }
func (s *FloatSetting) Name() string   { return s.name }
func (s *FloatSetting) String() string { return strconv.FormatFloat(s.Value, 'f', -1, 64) }
func (s *FloatSetting) Set(v string) error {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("%s: want a number, got %q", s.id, v)
	}
	s.Value = math.Max(s.Min, math.Min(s.Max, f))
	return nil
}

type IntSetting struct {
	id, name        string
	Value, Min, Max int
}

func (s *IntSetting) ID() string     { return s.id }
func (s *IntSetting) Name() string   { return s.name }
func (s *IntSetting) String() string { return strconv.Itoa(s.Value) }
func (s *IntSetting) Set(v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		f, ferr := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if ferr != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%s: want a whole number, got %q", s.id, v)
		}
		n = int(math.Round(f))
	}
	s.Value = max(s.Min, min(s.Max, n))
	return nil
}

type EnumSetting struct {
	id, name string
	Value    string
	Options  []string
	onSet    func() // runs after a value was chosen; nil = nothing to do
}

func (s *EnumSetting) ID() string     { return s.id }
func (s *EnumSetting) Name() string   { return s.name }
func (s *EnumSetting) String() string { return s.Value }
func (s *EnumSetting) Set(v string) error {
	for _, o := range s.Options {
		if strings.EqualFold(o, strings.TrimSpace(v)) {
			s.Value = o
			if s.onSet != nil {
				s.onSet()
			}
			return nil
		}
	}
	return fmt.Errorf("%s: want one of %s, got %q", s.id, strings.Join(s.Options, "/"), v)
}

// Index returns the position of Value in Options (0 if missing).
func (s *EnumSetting) Index() int {
	for i, o := range s.Options {
		if o == s.Value {
			return i
		}
	}
	return 0
}
