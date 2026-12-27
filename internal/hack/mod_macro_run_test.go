package hack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/macro"
)

type macroRunEnv struct {
	*Manager
	mac *MacroMod
	now time.Time
}

func newMacroRunEnv(t *testing.T, macros string, extra ...Module) *macroRunEnv {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macros), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &macroRunEnv{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e.mac = NewMacroWithClock(func() time.Time { return e.now })
	e.Manager = NewManager(&fakeCtx{}, testWorld(), filepath.Join(dir, "hacks.json"), append([]Module{e.mac}, extra...))
	return e
}

func (e *macroRunEnv) ticks(n int) {
	for range n {
		e.now = e.now.Add(TickInterval)
		e.tickOnce()
	}
}

func (e *macroRunEnv) status(t *testing.T, name string) macro.Status {
	t.Helper()
	for _, s := range e.mac.Engine().Status() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no macro %q", name)
	return macro.Status{}
}

func TestMacroStepErrorsShowInItsStatus(t *testing.T) {
	refuses := newMgrTestMod("refuses", "Refuses", CatOther)
	refuses.enableErr = errors.New("nothing to do here")
	dummy := newTestDummyMod("dummy")
	e := newMacroRunEnv(t, `{"macros":[
		{"name":"enable","steps":[{"type":"enable","module":"nosuch"}]},
		{"name":"toggle","steps":[{"type":"toggle","module":"nosuch"}]},
		{"name":"refused","steps":[{"type":"enable","module":"refuses"}]},
		{"name":"action","steps":[{"type":"cmd","cmd":".nosuch"}]},
		{"name":"good","steps":[{"type":"enable","module":"dummy"}]}]}`, refuses, dummy)
	for name, want := range map[string]string{
		"enable": "unknown module", "toggle": "unknown module", "refused": "nothing to do here", "action": "unknown action", "good": "",
	} {
		if err := e.mac.Run(name); err != nil {
			t.Fatal(err)
		}
		runWithDeadline(t, name, func() { e.ticks(3) })
		if got := e.status(t, name).LastError; !strings.Contains(got, want) || (want == "") != (got == "") {
			t.Errorf("%s: LastError = %q, want %q", name, got, want)
		}
	}
	if !dummy.Enabled() {
		t.Error("the good macro did nothing")
	}
}

// The session takes its own lock and then the manager's, so its actions may not run inside the tick.
func TestMacroActionsRunAfterTheTick(t *testing.T) {
	e := newMacroRunEnv(t, `{"macros":[{"name":"x","steps":[{"type":"cmd","cmd":".xray on"},{"type":"cmd","cmd":".fail"}]}]}`)
	var lines []string
	e.mac.SetCommandRunner(func(line string) error {
		if !e.mu.TryLock() {
			t.Errorf("%s ran with the manager locked", line)
		} else {
			e.mu.Unlock()
		}
		lines = append(lines, line)
		if line == ".fail" {
			return errors.New("that did not work")
		}
		return nil
	})
	if err := e.mac.Run("x"); err != nil {
		t.Fatal(err)
	}
	runWithDeadline(t, "macro actions", func() { e.ticks(4) })
	if strings.Join(lines, " ") != ".xray on .fail" || e.status(t, "x").LastError != "that did not work" {
		t.Fatalf("ran %v, status %+v", lines, e.status(t, "x"))
	}
}

func TestRunningOneMacroDoesNotFireTheJoinMacros(t *testing.T) {
	const macros = `{"macros":[
		{"name":"joined","trigger":{"type":"on_join"},"steps":[{"type":"wait","ms":60000}]},
		{"name":"byhand","steps":[{"type":"wait","ms":60000}]}]}`
	for how, run := range map[string]func(*macroRunEnv, string) error{
		"button": func(e *macroRunEnv, name string) error { return e.mac.Run(name) },
		"action": func(e *macroRunEnv, name string) error { _, err := e.Command(".macro run " + name); return err },
	} {
		t.Run(how, func(t *testing.T) {
			for _, name := range []string{"byhand", "joined"} { // a join macro can be run by hand too
				e := newMacroRunEnv(t, macros)
				if err := run(e, name); err != nil {
					t.Fatalf("run %s: %v", name, err)
				}
				if !e.mac.Enabled() || !e.status(t, name).Running || e.mac.Engine().RunningCount() != 1 {
					t.Fatalf("after running %s: enabled=%v %+v", name, e.mac.Enabled(), e.mac.Engine().Status())
				}
			}
		})
	}

	e := newMacroRunEnv(t, macros)
	if err := e.SetEnabled("macro", true); err != nil || !e.status(t, "joined").Running {
		t.Fatalf("switching the module on must still fire them: err=%v", err)
	}
	if err := e.mac.Run("joined"); !errors.Is(err, macro.ErrAlreadyRunning) {
		t.Errorf("second run = %v, want already running", err)
	}
	if err := e.mac.Run("nosuch"); !errors.Is(err, macro.ErrNotFound) {
		t.Errorf("unknown macro = %v, want not found", err)
	}
	e.Stop()
	if err := e.mac.Run("byhand"); err == nil || e.mac.Enabled() {
		t.Errorf("ran after the session ended: err=%v", err)
	}
}
