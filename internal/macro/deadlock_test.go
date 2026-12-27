package macro

import (
	"errors"
	"testing"
	"time"
)

type reentrantEnv struct {
	engine *Engine
	onCmd  func(cmd string) error
	onSet  func(id string, on bool) error
	onTog  func(id string) error
}

func (e *reentrantEnv) Health() float64                       { return 20 }
func (e *reentrantEnv) Hunger() float64                       { return 20 }
func (e *reentrantEnv) Dead() bool                            { return false }
func (e *reentrantEnv) HasItem(string) bool                   { return false }
func (e *reentrantEnv) ModuleEnabled(string) bool             { return true }
func (e *reentrantEnv) Jobs() []string                        { return nil }
func (e *reentrantEnv) Position() (float64, float64, float64) { return 0, 64, 0 }
func (e *reentrantEnv) Waypoint(string) (float64, float64, float64, bool) {
	return 0, 0, 0, false
}
func (e *reentrantEnv) SendChat(string) error { return nil }
func (e *reentrantEnv) RunCommand(cmd string) error {
	if e.onCmd != nil {
		return e.onCmd(cmd)
	}
	return nil
}
func (e *reentrantEnv) ToggleModule(id string) error {
	if e.onTog != nil {
		return e.onTog(id)
	}
	return nil
}
func (e *reentrantEnv) SetModule(id string, on bool) error {
	if e.onSet != nil {
		return e.onSet(id, on)
	}
	return nil
}

func runWithTimeout(t *testing.T, label string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s deadlocked (timed out after 2s)", label)
	}
}

func TestEngineTickSelfAffectingStepsNoDeadlock(t *testing.T) {
	cases := []struct {
		name string
		json string
		env  func(eng *Engine) *reentrantEnv
		want func(t *testing.T, eng *Engine)
	}{
		{
			name: "disable_macro",
			json: `{"macros":[{"name":"self_off","steps":[{"type":"disable","module":"macro"}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onSet: func(id string, on bool) error {
						if id == "macro" && !on {
							eng.StopAll()
						}
						return nil
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				if eng.RunningCount() != 0 {
					t.Fatalf("RunningCount = %d, want 0", eng.RunningCount())
				}
			},
		},
		{
			name: "toggle_macro",
			json: `{"macros":[{"name":"self_tog","steps":[{"type":"toggle","module":"macro"}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onTog: func(id string) error {
						if id == "macro" {
							eng.StopAll()
						}
						return nil
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				if eng.RunningCount() != 0 {
					t.Fatalf("RunningCount = %d, want 0", eng.RunningCount())
				}
			},
		},
		{
			name: "cmd_panic",
			json: `{"macros":[{"name":"self_panic","steps":[{"type":"cmd","cmd":".panic"}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onCmd: func(cmd string) error {
						if cmd == ".panic" {
							eng.StopAll()
						}
						return nil
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				if eng.RunningCount() != 0 {
					t.Fatalf("RunningCount = %d, want 0", eng.RunningCount())
				}
			},
		},
		{
			name: "cmd_macro_stop",
			json: `{"macros":[{"name":"self_stop","steps":[{"type":"cmd","cmd":".macro stop"},{"type":"wait","ms":100}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onCmd: func(cmd string) error {
						return eng.Stop("")
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				if eng.RunningCount() != 0 {
					t.Fatalf("RunningCount = %d, want 0", eng.RunningCount())
				}
			},
		},
		{
			name: "cmd_macro_run_other",
			json: `{"macros":[{"name":"launcher","steps":[{"type":"cmd","cmd":".macro run worker"}]},{"name":"worker","steps":[{"type":"wait","ms":500}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onCmd: func(cmd string) error {
						return eng.Start("worker")
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				if eng.RunningCount() != 1 {
					t.Fatalf("RunningCount = %d, want 1 (worker)", eng.RunningCount())
				}
			},
		},
		{
			name: "cmd_macro_reload",
			json: `{"macros":[{"name":"reloader","steps":[{"type":"cmd","cmd":".macro reload"}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onCmd: func(cmd string) error {
						f, err := Parse([]byte(`{"macros":[{"name":"fresh","steps":[{"type":"wait","ms":50}]}]}`))
						if err != nil {
							return err
						}
						eng.Load(f)
						return nil
					},
				}
			},
			want: func(t *testing.T, eng *Engine) {
				st := eng.Status()
				if len(st) != 1 || st[0].Name != "fresh" {
					t.Fatalf("Status after reload = %+v, want [fresh]", st)
				}
			},
		},
		{
			name: "error_recorded_after_relock",
			json: `{"macros":[{"name":"failing","steps":[{"type":"cmd","cmd":".bad"}]}]}`,
			env: func(eng *Engine) *reentrantEnv {
				return &reentrantEnv{
					engine: eng,
					onCmd:  func(string) error { return errors.New("boom") },
				}
			},
			want: func(t *testing.T, eng *Engine) {
				st := eng.Status()
				if len(st) != 1 || st[0].LastError != "boom" {
					t.Fatalf("LastError = %+v, want boom", st)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte(tc.json))
			if err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
			eng := NewEngine(func() time.Time { return now })
			eng.Load(f)
			if err := eng.Start(f.Macros[0].Name); err != nil {
				t.Fatal(err)
			}
			env := tc.env(eng)
			runWithTimeout(t, tc.name, func() {
				eng.Tick(env)
			})
			tc.want(t, eng)
		})
	}
}
