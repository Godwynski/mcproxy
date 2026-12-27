package hack

import (
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/macro"
)

// jobSampleEvery is how often the status of a running job is read; reading it copies the inventory.
const jobSampleEvery = 500 * time.Millisecond

// jobLog follows the running jobs, so that one which stops for good is written to the history.
type jobLog struct {
	runs    map[string]*jobSeen // guarded by Manager.mu
	sampled time.Time           // guarded by Manager.mu

	saidMu sync.Mutex // Say is called with and without Manager.mu
	said   string
	saidN  uint64
}

type jobSeen struct {
	at, stopped time.Time // stopped is zero while it runs
	saidN       uint64    // messages up to here came while it was still running
	status, why string
}

// sayTap remembers the last chat line a module printed: it is usually why its job stopped.
type sayTap struct {
	Ctx
	log *jobLog
}

var colourCodes = regexp.MustCompile("§.")

func (t sayTap) Say(msg string) error {
	line := strings.TrimSpace(colourCodes.ReplaceAllString(msg, ""))
	// "Elytra OFF" says nothing about why.
	if !strings.HasSuffix(line, " ON") && !strings.HasSuffix(line, " OFF") {
		t.log.saidMu.Lock()
		t.log.said, t.log.saidN = line, t.log.saidN+1
		t.log.saidMu.Unlock()
	}
	return t.Ctx.Say(msg)
}

func (l *jobLog) lastSaid() (string, uint64) {
	l.saidMu.Lock()
	defer l.saidMu.Unlock()
	return l.said, l.saidN
}

// followJobsLocked returns the jobs that have now been stopped long enough to count as finished,
// the same settling time the macro "job done" trigger waits.
func (m *Manager) followJobsLocked(now time.Time) []JobRun {
	running := m.runningJobsLocked()
	l := &m.jobs
	if len(running) == 0 && len(l.runs) == 0 {
		return nil
	}
	if l.runs == nil {
		l.runs = map[string]*jobSeen{}
	}
	started := slices.ContainsFunc(running, func(id string) bool { return l.runs[id] == nil })
	var state LiveState
	read := started || now.Sub(l.sampled) >= jobSampleEvery
	if read {
		l.sampled, state = now, m.liveStateLocked()
	}
	said, saidN := l.lastSaid()
	for _, id := range running {
		j := l.runs[id]
		if j == nil {
			j = &jobSeen{at: now}
			l.runs[id] = j
		}
		j.stopped, j.why, j.saidN = time.Time{}, "", saidN
		if s := m.jobStatusLocked(id, state); read && s != "" {
			j.status = s
		}
	}
	var done []JobRun
	for id, j := range l.runs {
		switch {
		case slices.Contains(running, id):
		case j.stopped.IsZero():
			j.stopped = now // its status stays the last one from while it ran: a stopped job only says what is selected
			if saidN > j.saidN {
				j.why = said
			}
		case now.Sub(j.stopped) >= macro.JobSettle:
			done = append(done, j.run(id))
			delete(l.runs, id)
		}
	}
	return done
}

func (j *jobSeen) run(id string) JobRun {
	return JobRun{ID: id, At: j.at.UnixMilli(), Ms: j.stopped.Sub(j.at).Milliseconds(), Status: j.status, Why: j.why}
}

// closeJobsLocked is called as the session ends. A job still running is only cut off by the
// disconnect and is not finished; one that had already stopped is.
func (m *Manager) closeJobsLocked(now time.Time) []JobRun {
	done := m.followJobsLocked(now)
	running := m.runningJobsLocked()
	for id, j := range m.jobs.runs {
		if !slices.Contains(running, id) {
			done = append(done, j.run(id))
		}
	}
	m.jobs.runs = nil
	return done
}

func (m *Manager) jobStatusLocked(id string, s LiveState) string {
	switch id {
	case "miner":
		return s.Miner
	case "area":
		return s.Area
	case "automine":
		return s.AutoMine
	case "organize":
		return s.Organizer
	case "place":
		return s.Placer
	case "tunnel":
		return s.Tunnel
	case "tunnel3x3":
		return s.Tunnel3x3
	case "move":
		return s.Moving
	case "elytra":
		return s.Elytra
	}
	return ""
}

func (m *Manager) saveRuns(runs []JobRun) {
	if len(runs) == 0 || m.path == "" {
		return
	}
	if _, err := AddHistory(m.path, runs...); err != nil {
		slog.Warn("job history save failed", "err", err)
	}
}
