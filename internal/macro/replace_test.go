package macro

import (
	"slices"
	"testing"
	"time"
)

type lineEnv struct {
	Env
	ran []string
}

func (e *lineEnv) RunCommand(line string) error { e.ran = append(e.ran, line); return nil }
func (e *lineEnv) Jobs() []string               { return nil }

func TestReplaceCmdReachesNestedStepsAndARunningMacro(t *testing.T) {
	f, err := Parse([]byte(`{"macros":[{"name":"a","steps":[
		{"type":"cmd","cmd":".x old"},
		{"type":"repeat","count":1,"steps":[{"type":"cmd","cmd":".x old"},{"type":"cmd","cmd":".x older"}]},
		{"type":"chat","message":".x old"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	e, env := NewEngine(func() time.Time { return now }), &lineEnv{}
	e.Load(f)
	if err := e.Start("a"); err != nil {
		t.Fatal(err)
	}
	e.Tick(env)
	e.ReplaceCmd(".x old", ".x new")
	if e.RunningCount() != 1 {
		t.Fatal("the running macro was stopped")
	}
	for range 2 {
		now = now.Add(time.Second)
		e.Tick(env)
	}
	if want := []string{".x old", ".x new", ".x older"}; !slices.Equal(env.ran, want) {
		t.Fatalf("ran %q, want %q", env.ran, want)
	}
	if n := f.ReplaceCmd(".x nothing", ".x new"); n != 0 {
		t.Fatalf("%d lines changed without a match", n)
	}
	if n := f.ReplaceCmd(".x new", ".x old"); n != 2 || f.Macros[0].Steps[2].Message != ".x old" {
		t.Fatalf("changed %d lines, want 2: %+v", n, f.Macros[0].Steps)
	}
}
