package macro

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

const maxControlStepsPerTick = 32

type frame struct {
	steps       []Step
	idx         int
	repeatTotal int // 0 = not a repeat, -1 = repeat until stopped, >0 = fixed repeat count
	repeatDone  int
}

type instance struct {
	stack     []frame
	waitUntil time.Time
}

// Engine schedules and steps macros deterministically from Tick calls.
type Engine struct {
	mu            sync.Mutex
	clock         func() time.Time
	order         []string
	rr            int
	macros        map[string]Macro
	running       map[string]*instance
	runs          map[string]int
	lastErr       map[string]string
	healthLatched map[string]bool
	intervalLast  map[string]time.Time
	followJobs    bool                 // some macro waits for a job to end
	jobs          map[string]time.Time // jobs seen running -> when they stopped (zero = still running)
	lastRan       map[string]time.Time // when each macro last ended
	lastActionAt  time.Time
	lastChatAt    time.Time
}

// NewEngine creates an Engine using clock (defaults to time.Now if nil).
func NewEngine(clock func() time.Time) *Engine {
	if clock == nil {
		clock = time.Now
	}
	return &Engine{
		clock:         clock,
		macros:        map[string]Macro{},
		running:       map[string]*instance{},
		runs:          map[string]int{},
		lastErr:       map[string]string{},
		healthLatched: map[string]bool{},
		intervalLast:  map[string]time.Time{},
		jobs:          map[string]time.Time{},
		lastRan:       map[string]time.Time{},
	}
}

// Load replaces the loaded macro definitions and stops any running macros.
func (e *Engine) Load(f *File) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.order = nil
	e.rr = 0
	e.macros = map[string]Macro{}
	e.endAllLocked()
	e.healthLatched = map[string]bool{}
	e.intervalLast = map[string]time.Time{}
	e.followJobs = false
	e.jobs = map[string]time.Time{}
	if f == nil {
		return
	}
	now := e.clock()
	for _, m := range f.Macros {
		key := strings.ToLower(m.Name)
		e.order = append(e.order, key)
		e.macros[key] = m
		if m.Trigger.Type == TriggerInterval {
			e.intervalLast[key] = now
		}
		e.followJobs = e.followJobs || m.Trigger.Type == TriggerOnJobDone
	}
}

// Status returns a snapshot of all defined macros in definition order.
func (e *Engine) Status() []Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Status, 0, len(e.order))
	for _, key := range e.order {
		m := e.macros[key]
		_, isRunning := e.running[key]
		out = append(out, Status{
			Name:        m.Name,
			Description: m.Description,
			Trigger:     m.Trigger.Type,
			Steps:       CountSteps(m.Steps),
			Running:     isRunning,
			Runs:        e.runs[key],
			LastError:   e.lastErr[key],
		})
	}
	return out
}

// RunningCount returns the number of currently active macro instances.
func (e *Engine) RunningCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.running)
}

// Start begins executing the named macro if it is not already running.
func (e *Engine) Start(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startLocked(name)
}

func (e *Engine) startLocked(name string) error {
	key := strings.ToLower(strings.TrimSpace(name))
	m, ok := e.macros[key]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if _, active := e.running[key]; active {
		return fmt.Errorf("%w: %s", ErrAlreadyRunning, m.Name)
	}
	e.running[key] = &instance{
		stack: []frame{{steps: m.Steps}},
	}
	e.runs[key]++
	delete(e.lastErr, key)
	return nil
}

// Stop halts a running macro, or all running macros when name is empty.
func (e *Engine) Stop(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		e.endAllLocked()
		return nil
	}
	if _, ok := e.macros[key]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if _, active := e.running[key]; !active {
		return fmt.Errorf("%w: %s", ErrNotRunning, name)
	}
	e.endLocked(key)
	return nil
}

// StopAll halts every running macro and resets trigger latches (used on disconnect or .panic).
func (e *Engine) StopAll() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endAllLocked()
	e.healthLatched = map[string]bool{}
	e.jobs = map[string]time.Time{}
}

// OnJoin fires all macros with trigger type "on_join".
func (e *Engine) OnJoin() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, key := range e.order {
		if e.macros[key].Trigger.Type == TriggerOnJoin {
			_ = e.startLocked(key)
		}
	}
}

// OnChat checks incoming chat text against all "on_chat_match" triggers.
func (e *Engine) OnChat(msg string) {
	if msg == "" {
		return
	}
	if len(msg) > MaxChatMatchInputLen {
		msg = msg[:MaxChatMatchInputLen]
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, key := range e.order {
		tr := e.macros[key].Trigger
		if tr.Type == TriggerOnChatMatch && tr.re != nil && tr.re.MatchString(msg) {
			_ = e.startLocked(key)
		}
	}
}

type pendingStep struct {
	key  string
	step Step
}

// Tick evaluates time/state triggers and executes at most one action per 50ms tick.
// Env side effects run with e.mu released so self-affecting steps (e.g. disabling macro,
// .panic, .macro stop|reload) can re-enter the engine without deadlocking.
func (e *Engine) Tick(env Env) {
	e.mu.Lock()
	now := e.clock()
	e.checkTriggersLocked(now, env)
	e.checkJobsLocked(now, env)

	canAct := e.lastActionAt.IsZero() || now.Sub(e.lastActionAt) >= TickInterval
	var pending *pendingStep

	n := len(e.order)
	start := 0
	if n > 0 {
		start = e.rr % n
	}
	actedIdx := -1
	for i := range n {
		idx := (start + i) % n
		key := e.order[idx]
		inst, ok := e.running[key]
		if !ok {
			continue
		}
		if !inst.waitUntil.IsZero() {
			if now.Before(inst.waitUntil) {
				continue
			}
			inst.waitUntil = time.Time{}
		}
		if p := e.stepInstanceLocked(key, inst, now, env, canAct); p != nil {
			pending = p
			canAct = false
			actedIdx = idx
		}
	}
	if actedIdx >= 0 && n > 0 {
		e.rr = (actedIdx + 1) % n
	}
	e.mu.Unlock()

	if pending == nil || env == nil {
		return
	}

	var err error
	switch pending.step.Type {
	case StepChat:
		err = env.SendChat(pending.step.Message)
	case StepCmd:
		err = env.RunCommand(pending.step.Cmd)
	case StepToggle:
		err = env.ToggleModule(pending.step.Module)
	case StepEnable:
		err = env.SetModule(pending.step.Module, true)
	case StepDisable:
		err = env.SetModule(pending.step.Module, false)
	}
	if err != nil {
		e.mu.Lock()
		e.lastErr[pending.key] = err.Error()
		e.mu.Unlock()
	}
}

func (e *Engine) checkTriggersLocked(now time.Time, env Env) {
	for _, key := range e.order {
		m := e.macros[key]
		switch m.Trigger.Type {
		case TriggerOnHealthBelow:
			if env == nil {
				continue
			}
			h := env.Health()
			below := !env.Dead() && h > 0 && h < m.Trigger.Value
			if below && !e.healthLatched[key] {
				e.healthLatched[key] = true
				_ = e.startLocked(key)
			} else if !below {
				e.healthLatched[key] = false
			}
		case TriggerInterval:
			period := time.Duration(m.Trigger.Seconds * float64(time.Second))
			last, ok := e.intervalLast[key]
			if !ok {
				e.intervalLast[key] = now
				continue
			}
			if now.Sub(last) >= period {
				e.intervalLast[key] = now
				_ = e.startLocked(key)
			}
		}
	}
}

func (e *Engine) stepInstanceLocked(key string, inst *instance, now time.Time, env Env, canAct bool) *pendingStep {
	for range maxControlStepsPerTick {
		e.pruneFinishedLocked(key, inst)
		if len(inst.stack) == 0 {
			return nil
		}
		top := &inst.stack[len(inst.stack)-1]
		st := top.steps[top.idx]

		switch st.Type {
		case StepWait:
			top.idx++
			inst.waitUntil = now.Add(time.Duration(st.MS) * time.Millisecond)
			return nil
		case StepIf:
			top.idx++
			if evalCondition(st.Condition, env) {
				inst.stack = append(inst.stack, frame{steps: st.Steps})
			}
			continue
		case StepRepeat:
			top.idx++
			total := st.Count
			if st.UntilStopped || total == 0 {
				total = -1
			}
			inst.stack = append(inst.stack, frame{steps: st.Steps, repeatTotal: total})
			continue
		case StepChat:
			if !canAct {
				return nil
			}
			if !e.lastChatAt.IsZero() && now.Sub(e.lastChatAt) < MinChatInterval {
				return nil
			}
			top.idx++
			e.lastChatAt = now
			e.lastActionAt = now
			e.pruneFinishedLocked(key, inst)
			return &pendingStep{key: key, step: st}
		case StepCmd, StepToggle, StepEnable, StepDisable:
			if !canAct {
				return nil
			}
			top.idx++
			e.lastActionAt = now
			e.pruneFinishedLocked(key, inst)
			return &pendingStep{key: key, step: st}
		default:
			top.idx++
		}
	}
	return nil
}

func (e *Engine) pruneFinishedLocked(key string, inst *instance) {
	for len(inst.stack) > 0 {
		top := &inst.stack[len(inst.stack)-1]
		if top.idx < len(top.steps) {
			return
		}
		if top.repeatTotal != 0 {
			top.repeatDone++
			if top.repeatTotal < 0 || top.repeatDone < top.repeatTotal {
				top.idx = 0
				return
			}
		}
		inst.stack = inst.stack[:len(inst.stack)-1]
	}
	e.endLocked(key)
}

func evalCondition(c *Condition, env Env) bool {
	if c == nil || env == nil {
		return false
	}
	switch c.Type {
	case CondHealthBelow:
		return env.Health() < c.Value
	case CondHungerBelow:
		return env.Hunger() < c.Value
	case CondHasItem:
		return env.HasItem(c.Item)
	case CondModuleOn:
		return env.ModuleEnabled(c.Module)
	case CondModuleOff:
		return !env.ModuleEnabled(c.Module)
	case CondJobRunning:
		return jobRunning(c.Job, env.Jobs())
	case CondWithinRadius:
		var tx, ty, tz float64
		if c.Waypoint != "" {
			var ok bool
			tx, ty, tz, ok = env.Waypoint(c.Waypoint)
			if !ok {
				return false
			}
		} else if c.X != nil && c.Y != nil && c.Z != nil {
			tx, ty, tz = *c.X, *c.Y, *c.Z
		} else {
			return false
		}
		px, py, pz := env.Position()
		dx, dy, dz := px-tx, py-ty, pz-tz
		return math.Sqrt(dx*dx+dy*dy+dz*dz) <= c.Radius
	default:
		return false
	}
}
