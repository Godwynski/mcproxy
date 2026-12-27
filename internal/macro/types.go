// Package macro implements a deterministic, rate-limited automation macro engine.
package macro

import (
	"errors"
	"regexp"
	"time"
)

// Safety and validation limits.
const (
	MaxSteps             = 200
	MaxNestingDepth      = 10
	MaxNameLen           = 64
	MaxChatLen           = 256
	MaxRegexLen          = 128
	MaxChatMatchInputLen = 512
	MaxWaitMS            = 3600000 // 1 hour
	TickInterval         = 50 * time.Millisecond
	MinChatInterval      = 2 * time.Second
)

// Step types.
const (
	StepCmd     = "cmd"
	StepChat    = "chat"
	StepWait    = "wait"
	StepToggle  = "toggle"
	StepEnable  = "enable"
	StepDisable = "disable"
	StepRepeat  = "repeat"
	StepIf      = "if"
)

// Condition types.
const (
	CondHealthBelow  = "health_below"
	CondHungerBelow  = "hunger_below"
	CondHasItem      = "has_item"
	CondModuleOn     = "module_on"
	CondModuleOff    = "module_off"
	CondWithinRadius = "within_radius"
	CondJobRunning   = "job_running"
)

// Trigger types.
const (
	TriggerManual        = "manual"
	TriggerOnJoin        = "on_join"
	TriggerOnHealthBelow = "on_health_below"
	TriggerInterval      = "interval"
	TriggerOnChatMatch   = "on_chat_match"
	TriggerOnJobDone     = "on_job_done"
)

// Sentinel errors returned by Engine.
var (
	ErrNotFound       = errors.New("macro not found")
	ErrAlreadyRunning = errors.New("macro is already running")
	ErrNotRunning     = errors.New("macro is not running")
)

// File is the root JSON structure of macros.json.
type File struct {
	Macros []Macro `json:"macros"`
}

// Macro is one named automation sequence with an optional trigger.
type Macro struct {
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Trigger     Trigger `json:"trigger,omitempty"`
	Steps       []Step  `json:"steps"`
}

// Trigger defines when a macro starts automatically.
type Trigger struct {
	Type    string  `json:"type,omitempty"`
	Value   float64 `json:"value,omitempty"`   // on_health_below threshold
	Seconds float64 `json:"seconds,omitempty"` // interval period in seconds
	Pattern string  `json:"pattern,omitempty"` // on_chat_match regex
	Job     string  `json:"job,omitempty"`     // on_job_done: one of JobIDs, "" = any

	re *regexp.Regexp // compiled once during Parse
}

// Step is one action or control-flow node inside a macro.
type Step struct {
	Type         string     `json:"type"`
	Cmd          string     `json:"cmd,omitempty"`           // step type "cmd"
	Message      string     `json:"message,omitempty"`       // step type "chat"
	MS           int        `json:"ms,omitempty"`            // step type "wait"
	Module       string     `json:"module,omitempty"`        // step type "toggle"|"enable"|"disable"
	Count        int        `json:"count,omitempty"`         // step type "repeat" (0 = until stopped)
	UntilStopped bool       `json:"until_stopped,omitempty"` // step type "repeat"
	Condition    *Condition `json:"condition,omitempty"`     // step type "if"
	Steps        []Step     `json:"steps,omitempty"`         // step type "repeat"|"if"
}

// Condition is evaluated by an "if" step.
type Condition struct {
	Type     string   `json:"type"`
	Value    float64  `json:"value,omitempty"`    // health_below / hunger_below
	Item     string   `json:"item,omitempty"`     // has_item substring
	Module   string   `json:"module,omitempty"`   // module_on / module_off
	Job      string   `json:"job,omitempty"`      // job_running: one of JobIDs, "" = any
	Radius   float64  `json:"radius,omitempty"`   // within_radius
	Waypoint string   `json:"waypoint,omitempty"` // within_radius by waypoint name
	X        *float64 `json:"x,omitempty"`        // within_radius by coords
	Y        *float64 `json:"y,omitempty"`
	Z        *float64 `json:"z,omitempty"`
}

// Status is a snapshot of one macro definition and its runtime state.
type Status struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Trigger     string `json:"trigger"`
	Steps       int    `json:"steps"`
	Running     bool   `json:"running"`
	Runs        int    `json:"runs"`
	LastError   string `json:"last_error,omitempty"`
}

// Env bridges the macro engine to the host game session (or a test double).
type Env interface {
	Health() float64
	Hunger() float64
	Dead() bool
	HasItem(substr string) bool
	ModuleEnabled(id string) bool
	Position() (x, y, z float64)
	Waypoint(name string) (x, y, z float64, ok bool)
	// Jobs returns the ids of the running jobs. It must not call the engine, which is locked.
	Jobs() []string

	RunCommand(cmd string) error
	SendChat(msg string) error
	ToggleModule(id string) error
	SetModule(id string, on bool) error
}
