package macro

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// jobRig ticks an engine every 50 ms the way the game does.
type jobRig struct {
	*Engine
	clk *fakeClock
	env *fakeEnv
}

func newJobRig(t *testing.T, raw string) *jobRig {
	t.Helper()
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e := NewEngine(clk.Now)
	e.Load(f)
	return &jobRig{Engine: e, clk: clk, env: newFakeEnv()}
}

func (r *jobRig) run(d time.Duration, jobs ...string) {
	r.env.jobs = jobs
	for end := r.clk.now.Add(d); r.clk.now.Before(end); {
		r.clk.Advance(TickInterval)
		r.Tick(r.env)
	}
}

func (r *jobRig) runs(name string) int {
	for _, s := range r.Status() {
		if s.Name == name {
			return s.Runs
		}
	}
	return -1
}

const jobMacros = `{"macros":[
	{"name":"after_tunnel","trigger":{"type":"on_job_done","job":" Tunnel "},"steps":[{"type":"enable","module":"t"}]},
	{"name":"after_any","trigger":{"type":"on_job_done"},"steps":[{"type":"enable","module":"any"}]},
	{"name":"after_build","trigger":{"type":"on_job_done","job":"build"},"steps":[{"type":"enable","module":"b"}]}
]}`

func TestJobDoneFiresOnceForTheJobItNames(t *testing.T) {
	r := newJobRig(t, jobMacros)
	r.run(5*time.Second, "tunnel3x3")
	if r.runs("after_tunnel") != 0 || r.runs("after_any") != 0 {
		t.Fatal("fired while the job was still running")
	}
	r.run(30 * time.Second)
	if a, b, c := r.runs("after_tunnel"), r.runs("after_any"), r.runs("after_build"); a != 1 || b != 1 || c != 0 {
		t.Fatalf("runs tunnel=%d any=%d build=%d, want 1 1 0", a, b, c)
	}
	if !slices.Contains(r.env.actions, "enable:t") {
		t.Fatalf("steps did not run: %v", r.env.actions)
	}

	// The next one, well after the cooldown, counts again.
	r.run(time.Second, "tunnel")
	r.run(2 * time.Second)
	if got := r.runs("after_tunnel"); got != 2 {
		t.Fatalf("second tunnel: runs=%d, want 2", got)
	}
}

func TestJobDoneIgnoresGapsAndJobsItDoesNotFollow(t *testing.T) {
	r := newJobRig(t, jobMacros)
	for range 5 {
		r.run(time.Second, "tunnel")
		r.run(jobSettle / 2) // a gap between two legs
	}
	r.run(time.Second, "tunnel3x3") // switching the tunnel size is still a tunnel
	r.run(time.Second, "tunnel", "macros", "vein", "chop", "cut")
	r.run(3*time.Second, "tunnel")
	if a, b := r.runs("after_tunnel"), r.runs("after_any"); a != 0 || b != 0 {
		t.Fatalf("runs tunnel=%d any=%d, want none", a, b)
	}
}

func TestJobDoneDoesNotFireAcrossSessionsOrReloads(t *testing.T) {
	r := newJobRig(t, jobMacros)
	r.run(time.Second, "tunnel")
	r.StopAll() // disconnect, .panic or switching the module off
	r.run(5 * time.Second)
	if got := r.runs("after_tunnel"); got != 0 {
		t.Fatalf("fired for a job from before StopAll: %d", got)
	}
	r.run(time.Second, "tunnel")
	f, _ := Parse([]byte(jobMacros))
	r.Load(f)
	r.run(time.Second, "tunnel")
	r.run(2 * time.Second)
	if got := r.runs("after_tunnel"); got != 1 {
		t.Fatalf("a job still running after a reload: runs=%d, want 1", got)
	}
}

func TestJobDoneCannotRunInCircles(t *testing.T) {
	r := newJobRig(t, `{"macros":[{"name":"loop","trigger":{"type":"on_job_done"},"steps":[{"type":"wait","ms":3000}]}]}`)
	// A job that restarts and stops all the time: 0.5 s on, 1.5 s off, for two minutes.
	last, starts := time.Time{}, 0
	for range 60 {
		r.run(500*time.Millisecond, "move")
		r.run(1500 * time.Millisecond)
		if n := r.runs("loop"); n != starts {
			if starts > 0 && r.clk.now.Sub(last) < JobDoneCooldown {
				t.Fatalf("started again after %v", r.clk.now.Sub(last))
			}
			last, starts = r.clk.now, n
		}
	}
	if starts < 2 || starts > 12 {
		t.Fatalf("starts=%d over two minutes, want some but no more than one every %v", starts, JobDoneCooldown)
	}
}

func TestJobDoneIgnoresAJobTheMacroStoppedItself(t *testing.T) {
	r := newJobRig(t, `{"macros":[{"name":"mine","trigger":{"type":"on_job_done","job":"miner"},"steps":[{"type":"wait","ms":60000},{"type":"cmd","cmd":".miner stop"}]}]}`)
	if err := r.Start("mine"); err != nil {
		t.Fatal(err)
	}
	r.run(59*time.Second, "miner")
	for !slices.Contains(r.env.actions, "cmd:.miner stop") {
		r.run(TickInterval, "miner")
	}
	r.run(time.Minute)
	if got := r.runs("mine"); got != 1 {
		t.Fatalf("runs=%d, want only the start by hand", got)
	}
}

func TestJobRunningCondition(t *testing.T) {
	for _, tc := range []struct {
		job  string
		live []string
		want bool
	}{
		{"tunnel", []string{"tunnel3x3"}, true},
		{"miner", []string{"area"}, false},
		{"", []string{"elytra"}, true},
		{"", []string{"macros", "cut"}, false},
		{"", nil, false},
	} {
		r := newJobRig(t, `{"macros":[{"name":"m","steps":[{"type":"if","condition":{"type":"job_running","job":"`+tc.job+`"},"steps":[{"type":"enable","module":"x"}]}]}]}`)
		if err := r.Start("m"); err != nil {
			t.Fatal(err)
		}
		r.run(time.Second, tc.live...)
		if r.env.modules["x"] != tc.want {
			t.Errorf("job %q while %v runs: got %v, want %v", tc.job, tc.live, r.env.modules["x"], tc.want)
		}
	}
}

func TestJobIDsAreChecked(t *testing.T) {
	for name, raw := range map[string]string{
		"trigger":   `{"macros":[{"name":"a","trigger":{"type":"on_job_done","job":"cooking"},"steps":[{"type":"wait","ms":50}]}]}`,
		"condition": `{"macros":[{"name":"a","steps":[{"type":"if","condition":{"type":"job_running","job":"cooking"},"steps":[{"type":"wait","ms":50}]}]}]}`,
	} {
		_, err := Parse([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), `does not know the job "cooking": use miner, area`) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, id := range append([]string{""}, JobIDs...) {
		if _, err := Parse([]byte(`{"macros":[{"name":"a","trigger":{"type":"on_job_done","job":"` + id + `"},"steps":[{"type":"wait","ms":50}]}]}`)); err != nil {
			t.Errorf("job %q refused: %v", id, err)
		}
	}
}
