package macro

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// JobDoneCooldown is how long after a macro last ran a finished job can start it again, so a
	// macro that stops a job itself does not run in circles.
	JobDoneCooldown = 10 * time.Second
	// jobSettle is how long a job must stay stopped to count as done: it skips short gaps, and a
	// job that dies with the connection never gets this far.
	jobSettle = time.Second
	// JobSettle is the same wait, for the job history.
	JobSettle = jobSettle
)

// JobIDs are the jobs an on_job_done trigger and a job_running condition can name.
var JobIDs = []string{"miner", "area", "automine", "place", "tunnel", "surface", "build", "move", "elytra", "organize"}

// jobID turns a running job's id into one of JobIDs, or "" for one macros do not follow.
func jobID(live string) string {
	if live == "tunnel3x3" {
		return "tunnel"
	}
	if slices.Contains(JobIDs, live) {
		return live
	}
	return ""
}

func validateJob(job *string) error {
	*job = strings.ToLower(strings.TrimSpace(*job))
	if *job == "" || slices.Contains(JobIDs, *job) {
		return nil
	}
	return fmt.Errorf("does not know the job %q: use %s, or leave it empty for any job", *job, strings.Join(JobIDs, ", "))
}

func jobRunning(job string, live []string) bool {
	return slices.ContainsFunc(live, func(l string) bool {
		id := jobID(l)
		return id != "" && (job == "" || id == job)
	})
}

// checkJobsLocked starts the on_job_done macros of every job that stopped for good since the last tick.
func (e *Engine) checkJobsLocked(now time.Time, env Env) {
	if !e.followJobs || env == nil {
		return
	}
	running := map[string]bool{}
	for _, l := range env.Jobs() {
		if id := jobID(l); id != "" {
			running[id] = true
			e.jobs[id] = time.Time{}
		}
	}
	for _, id := range JobIDs {
		stopped, seen := e.jobs[id]
		switch {
		case !seen || running[id]:
		case stopped.IsZero():
			e.jobs[id] = now
		case now.Sub(stopped) >= jobSettle:
			delete(e.jobs, id)
			e.jobDoneLocked(id, now)
		}
	}
}

func (e *Engine) jobDoneLocked(id string, now time.Time) {
	for _, key := range e.order {
		tr := e.macros[key].Trigger
		if tr.Type != TriggerOnJobDone || (tr.Job != "" && tr.Job != id) {
			continue
		}
		if last, ran := e.lastRan[key]; ran && now.Sub(last) < JobDoneCooldown {
			continue
		}
		_ = e.startLocked(key)
	}
}

// endLocked removes a running macro and remembers when it last ran.
func (e *Engine) endLocked(key string) {
	delete(e.running, key)
	e.lastRan[key] = e.clock()
}

func (e *Engine) endAllLocked() {
	for key := range e.running {
		e.endLocked(key)
	}
}
