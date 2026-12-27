package macro

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeEnv struct {
	health    float64
	hunger    float64
	dead      bool
	items     []string
	modules   map[string]bool
	pos       [3]float64
	waypoints map[string][3]float64
	jobs      []string
	actions   []string
	chats     []string
}

func newFakeEnv() *fakeEnv {
	return &fakeEnv{
		health:    20,
		hunger:    20,
		modules:   map[string]bool{},
		waypoints: map[string][3]float64{},
	}
}

func (f *fakeEnv) Health() float64 { return f.health }
func (f *fakeEnv) Hunger() float64 { return f.hunger }
func (f *fakeEnv) Dead() bool      { return f.dead }
func (f *fakeEnv) HasItem(substr string) bool {
	for _, it := range f.items {
		if strings.Contains(it, substr) {
			return true
		}
	}
	return false
}
func (f *fakeEnv) ModuleEnabled(id string) bool { return f.modules[id] }
func (f *fakeEnv) Jobs() []string               { return f.jobs }
func (f *fakeEnv) Position() (float64, float64, float64) {
	return f.pos[0], f.pos[1], f.pos[2]
}
func (f *fakeEnv) Waypoint(name string) (float64, float64, float64, bool) {
	p, ok := f.waypoints[strings.ToLower(name)]
	return p[0], p[1], p[2], ok
}
func (f *fakeEnv) RunCommand(cmd string) error {
	f.actions = append(f.actions, "cmd:"+cmd)
	return nil
}
func (f *fakeEnv) SendChat(msg string) error {
	f.actions = append(f.actions, "chat:"+msg)
	f.chats = append(f.chats, msg)
	return nil
}
func (f *fakeEnv) ToggleModule(id string) error {
	f.modules[id] = !f.modules[id]
	f.actions = append(f.actions, "toggle:"+id)
	return nil
}
func (f *fakeEnv) SetModule(id string, on bool) error {
	f.modules[id] = on
	if on {
		f.actions = append(f.actions, "enable:"+id)
	} else {
		f.actions = append(f.actions, "disable:"+id)
	}
	return nil
}

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func TestParseValidationErrors(t *testing.T) {
	tooManySteps := func() string {
		var b strings.Builder
		b.WriteString(`{"macros":[{"name":"big","steps":[`)
		for i := range MaxSteps + 1 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"type":"enable","module":"fly"}`)
		}
		b.WriteString(`]}]}`)
		return b.String()
	}()

	longPattern := strings.Repeat("a", MaxRegexLen+1)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty body", "  ", "empty"},
		{"invalid json", "{bad", "invalid macros JSON"},
		{"unknown field", `{"macros":[],"extra":1}`, "unknown field"},
		{"empty macro name", `{"macros":[{"name":"","steps":[{"type":"wait","ms":50}]}]}`, "name is required"},
		{"space in name", `{"macros":[{"name":"bad name","steps":[{"type":"wait","ms":50}]}]}`, "whitespace"},
		{"duplicate name", `{"macros":[{"name":"a","steps":[{"type":"wait","ms":50}]},{"name":"A","steps":[{"type":"wait","ms":50}]}]}`, "duplicate"},
		{"no steps", `{"macros":[{"name":"a","steps":[]}]}`, "at least one step"},
		{"over 200 steps", tooManySteps, "exceeds limit of 200"},
		{"bad cmd prefix", `{"macros":[{"name":"a","steps":[{"type":"cmd","cmd":"xray"}]}]}`, "must start with '.'"},
		{"empty chat", `{"macros":[{"name":"a","steps":[{"type":"chat","message":"   "}]}]}`, "must not be empty"},
		{"chat control char", `{"macros":[{"name":"a","steps":[{"type":"chat","message":"hi\nthere"}]}]}`, "control"},
		{"zero wait", `{"macros":[{"name":"a","steps":[{"type":"wait","ms":0}]}]}`, "between 1"},
		{"missing module", `{"macros":[{"name":"a","steps":[{"type":"toggle"}]}]}`, "requires module"},
		{"repeat negative count", `{"macros":[{"name":"a","steps":[{"type":"repeat","count":-1,"steps":[{"type":"wait","ms":50}]}]}]}`, "count must be >= 0"},
		{"repeat conflict", `{"macros":[{"name":"a","steps":[{"type":"repeat","count":2,"until_stopped":true,"steps":[{"type":"wait","ms":50}]}]}]}`, "both count and until_stopped"},
		{"repeat empty children", `{"macros":[{"name":"a","steps":[{"type":"repeat","count":2,"steps":[]}]}]}`, "at least one child"},
		{"if missing condition", `{"macros":[{"name":"a","steps":[{"type":"if","steps":[{"type":"wait","ms":50}]}]}]}`, "requires a condition"},
		{"bad condition type", `{"macros":[{"name":"a","steps":[{"type":"if","condition":{"type":"nope"},"steps":[{"type":"wait","ms":50}]}]}]}`, "unknown condition"},
		{"within_radius missing target", `{"macros":[{"name":"a","steps":[{"type":"if","condition":{"type":"within_radius","radius":5},"steps":[{"type":"wait","ms":50}]}]}]}`, "requires waypoint or x/y/z"},
		{"within_radius partial coords", `{"macros":[{"name":"a","steps":[{"type":"if","condition":{"type":"within_radius","radius":5,"x":1},"steps":[{"type":"wait","ms":50}]}]}]}`, "all of x, y, z"},
		{"bad trigger", `{"macros":[{"name":"a","trigger":{"type":"bogus"},"steps":[{"type":"wait","ms":50}]}]}`, "unknown trigger"},
		{"bad health trigger", `{"macros":[{"name":"a","trigger":{"type":"on_health_below","value":0},"steps":[{"type":"wait","ms":50}]}]}`, "value > 0"},
		{"bad interval trigger", `{"macros":[{"name":"a","trigger":{"type":"interval","seconds":0.5},"steps":[{"type":"wait","ms":50}]}]}`, "seconds >= 1"},
		{"bad regex trigger", `{"macros":[{"name":"a","trigger":{"type":"on_chat_match","pattern":"[unclosed"},"steps":[{"type":"wait","ms":50}]}]}`, "invalid regex"},
		{"too long regex", `{"macros":[{"name":"a","trigger":{"type":"on_chat_match","pattern":"` + longPattern + `"},"steps":[{"type":"wait","ms":50}]}]}`, "exceeds 128"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestExampleMacrosFileValid(t *testing.T) {
	path := filepath.Join("..", "..", "macros.example.json")
	f, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile(%s): %v", path, err)
	}
	if len(f.Macros) != 3 {
		t.Fatalf("got %d example macros, want 3", len(f.Macros))
	}
}

func TestEngineStepTypesAndTickRateLimit(t *testing.T) {
	raw := `{
		"macros": [{
			"name": "all_steps",
			"steps": [
				{"type": "cmd", "cmd": ".xray outline"},
				{"type": "enable", "module": "autofish"},
				{"type": "toggle", "module": "autofish"},
				{"type": "disable", "module": "antiafk"},
				{"type": "wait", "ms": 150},
				{"type": "chat", "message": "hello"}
			]
		}]
	}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := NewEngine(clk.Now)
	eng.Load(f)
	env := newFakeEnv()
	env.modules["antiafk"] = true

	if err := eng.Start("all_steps"); err != nil {
		t.Fatal(err)
	}
	// Single-instance guard: starting again fails.
	if err := eng.Start("all_steps"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("duplicate start err = %v, want ErrAlreadyRunning", err)
	}

	// Tick 1 at t=0: cmd
	eng.Tick(env)
	if len(env.actions) != 1 || env.actions[0] != "cmd:.xray outline" {
		t.Fatalf("tick 1 actions = %v", env.actions)
	}
	// Calling Tick again within <50ms must not execute a second action.
	clk.Advance(25 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 1 {
		t.Fatalf("rate limit violated within 50ms: %v", env.actions)
	}

	// Tick 2 (+25ms = 50ms total): enable
	clk.Advance(25 * time.Millisecond)
	eng.Tick(env)
	// Tick 3 (+50ms): toggle
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	// Tick 4 (+50ms): disable
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	// Tick 5 (+50ms): hits wait 150ms
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 4 {
		t.Fatalf("after 4 actions + wait, got %v", env.actions)
	}
	// +100ms: still waiting
	clk.Advance(100 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 4 {
		t.Fatalf("chat fired before wait elapsed: %v", env.actions)
	}
	// +50ms (150ms total): chat executes and macro finishes
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)

	want := []string{"cmd:.xray outline", "enable:autofish", "toggle:autofish", "disable:antiafk", "chat:hello"}
	if strings.Join(env.actions, "|") != strings.Join(want, "|") {
		t.Fatalf("actions = %v, want %v", env.actions, want)
	}
	if eng.RunningCount() != 0 {
		t.Fatalf("expected macro to finish, still running: %d", eng.RunningCount())
	}
}

func TestEngineChatRateCap2s(t *testing.T) {
	raw := `{
		"macros": [{
			"name": "chatty",
			"steps": [
				{"type": "chat", "message": "first"},
				{"type": "chat", "message": "second"}
			]
		}]
	}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := NewEngine(clk.Now)
	eng.Load(f)
	env := newFakeEnv()

	_ = eng.Start("chatty")
	eng.Tick(env)
	if len(env.chats) != 1 || env.chats[0] != "first" {
		t.Fatalf("first chat = %v", env.chats)
	}
	// Advance 1.95s in 50ms steps: second chat must NOT send yet.
	for range 39 {
		clk.Advance(50 * time.Millisecond)
		eng.Tick(env)
	}
	if len(env.chats) != 1 {
		t.Fatalf("second chat fired before 2s cap: %v", env.chats)
	}
	// Final 50ms reaches 2.00s: second chat sends.
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.chats) != 2 || env.chats[1] != "second" {
		t.Fatalf("second chat after 2s = %v", env.chats)
	}
}

func TestEngineRepeatAndConditions(t *testing.T) {
	raw := `{
		"macros": [{
			"name": "conds",
			"steps": [
				{"type": "if", "condition": {"type": "health_below", "value": 10}, "steps": [{"type": "cmd", "cmd": ".hp"}]},
				{"type": "if", "condition": {"type": "hunger_below", "value": 10}, "steps": [{"type": "cmd", "cmd": ".food"}]},
				{"type": "if", "condition": {"type": "has_item", "item": "cooked_beef"}, "steps": [{"type": "cmd", "cmd": ".beef"}]},
				{"type": "if", "condition": {"type": "module_on", "module": "fly"}, "steps": [{"type": "cmd", "cmd": ".flyon"}]},
				{"type": "if", "condition": {"type": "module_off", "module": "xray"}, "steps": [{"type": "cmd", "cmd": ".xrayoff"}]},
				{"type": "if", "condition": {"type": "within_radius", "radius": 5, "waypoint": "home"}, "steps": [{"type": "cmd", "cmd": ".nearwp"}]},
				{"type": "if", "condition": {"type": "within_radius", "radius": 5, "x": 100, "y": 64, "z": 0}, "steps": [{"type": "cmd", "cmd": ".nearxyz"}]},
				{"type": "repeat", "count": 3, "steps": [{"type": "cmd", "cmd": ".loop"}]}
			]
		}]
	}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := NewEngine(clk.Now)
	eng.Load(f)
	env := newFakeEnv()
	env.health = 6
	env.hunger = 18 // false for hunger_below 10
	env.items = []string{"minecraft:cooked_beef"}
	env.modules["fly"] = true
	env.pos = [3]float64{10, 64, 10}
	env.waypoints["home"] = [3]float64{12, 64, 10} // dist 2 <= 5 (true); coords (100,64,0) dist > 5 (false)

	_ = eng.Start("conds")
	for range 15 {
		eng.Tick(env)
		clk.Advance(50 * time.Millisecond)
	}
	want := []string{"cmd:.hp", "cmd:.beef", "cmd:.flyon", "cmd:.xrayoff", "cmd:.nearwp", "cmd:.loop", "cmd:.loop", "cmd:.loop"}
	if strings.Join(env.actions, "|") != strings.Join(want, "|") {
		t.Fatalf("actions = %v, want %v", env.actions, want)
	}
	if eng.RunningCount() != 0 {
		t.Fatalf("macro still running after repeat finished")
	}
}

func TestEngineTriggersAndStopAll(t *testing.T) {
	raw := `{
		"macros": [
			{"name": "joined", "trigger": {"type": "on_join"}, "steps": [{"type": "cmd", "cmd": ".join"}]},
			{"name": "lowhp", "trigger": {"type": "on_health_below", "value": 8}, "steps": [{"type": "cmd", "cmd": ".heal"}]},
			{"name": "periodic", "trigger": {"type": "interval", "seconds": 2}, "steps": [{"type": "cmd", "cmd": ".ping"}]},
			{"name": "chatmatch", "trigger": {"type": "on_chat_match", "pattern": "(?i)night"}, "steps": [{"type": "cmd", "cmd": ".night"}]},
			{"name": "forever", "steps": [{"type": "repeat", "until_stopped": true, "steps": [{"type": "wait", "ms": 100}]}]}
		]
	}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := NewEngine(clk.Now)
	eng.Load(f)
	env := newFakeEnv()

	// on_join
	eng.OnJoin()
	eng.Tick(env)
	if len(env.actions) != 1 || env.actions[0] != "cmd:.join" {
		t.Fatalf("on_join actions = %v", env.actions)
	}

	// on_health_below (edge-triggered: fires once until recovered)
	env.health = 6
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 2 || env.actions[1] != "cmd:.heal" {
		t.Fatalf("on_health_below actions = %v", env.actions)
	}
	// Recover then drop again -> fires a second time
	env.health = 15
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	env.health = 5
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 3 || env.actions[2] != "cmd:.heal" {
		t.Fatalf("second on_health_below actions = %v", env.actions)
	}

	// on_chat_match
	eng.OnChat("Good morning")
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 3 {
		t.Fatalf("non-matching chat triggered macro: %v", env.actions)
	}
	eng.OnChat("Time set to NIGHT")
	clk.Advance(50 * time.Millisecond)
	eng.Tick(env)
	if len(env.actions) != 4 || env.actions[3] != "cmd:.night" {
		t.Fatalf("on_chat_match actions = %v", env.actions)
	}

	// interval (2s)
	clk.Advance(2 * time.Second)
	eng.Tick(env)
	if len(env.actions) != 5 || env.actions[4] != "cmd:.ping" {
		t.Fatalf("interval actions = %v", env.actions)
	}

	// repeat until_stopped + StopAll (disconnect / .panic)
	_ = eng.Start("forever")
	if eng.RunningCount() != 1 {
		t.Fatalf("expected forever running")
	}
	eng.StopAll()
	if eng.RunningCount() != 0 {
		t.Fatalf("StopAll did not clear running macros")
	}
}

func TestSaveFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "macros.json")
	valid := []byte(`{"macros":[{"name":"m1","steps":[{"type":"wait","ms":50}]}]}`)
	f, err := SaveFileAtomic(path, valid)
	if err != nil {
		t.Fatalf("SaveFileAtomic valid: %v", err)
	}
	if len(f.Macros) != 1 || f.Macros[0].Name != "m1" {
		t.Fatalf("unexpected parsed file: %+v", f)
	}
	// Invalid save must not overwrite existing valid file.
	if _, err := SaveFileAtomic(path, []byte(`{"macros":[{"name":"","steps":[]}]}`)); err == nil {
		t.Fatal("expected error for invalid macros.json")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(valid) {
		t.Fatalf("file corrupted after failed save: %s", string(got))
	}
}

func TestEngineRoundRobinPreventsStarvation(t *testing.T) {
	raw := `{
		"macros": [
			{
				"name": "tight_loop",
				"steps": [
					{"type": "repeat", "until_stopped": true, "steps": [{"type": "cmd", "cmd": ".m0"}]}
				]
			},
			{
				"name": "second",
				"steps": [
					{"type": "repeat", "until_stopped": true, "steps": [{"type": "cmd", "cmd": ".m1"}]}
				]
			}
		]
	}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := NewEngine(clk.Now)
	eng.Load(f)
	env := newFakeEnv()

	if err := eng.Start("tight_loop"); err != nil {
		t.Fatal(err)
	}
	if err := eng.Start("second"); err != nil {
		t.Fatal(err)
	}

	for range 6 {
		eng.Tick(env)
		clk.Advance(TickInterval)
	}

	want := []string{"cmd:.m0", "cmd:.m1", "cmd:.m0", "cmd:.m1", "cmd:.m0", "cmd:.m1"}
	if strings.Join(env.actions, "|") != strings.Join(want, "|") {
		t.Fatalf("actions = %v, want %v", env.actions, want)
	}
}
