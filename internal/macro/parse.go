package macro

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"unicode"

	"mcproxy/internal/fsutil"
)

// Parse decodes and validates macros.json bytes. Unknown JSON fields are rejected.
func Parse(data []byte) (*File, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("macros JSON is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("invalid macros JSON: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid macros JSON: trailing data after root object")
	}
	if err := Validate(&f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Validate checks all macros, triggers, steps, conditions and limits, compiling regexes once.
func Validate(f *File) error {
	if f == nil {
		return errors.New("macro file is nil")
	}
	seen := make(map[string]struct{}, len(f.Macros))
	for i := range f.Macros {
		m := &f.Macros[i]
		name := strings.TrimSpace(m.Name)
		if name == "" {
			return fmt.Errorf("macro[%d]: name is required", i)
		}
		if len(name) > MaxNameLen {
			return fmt.Errorf("macro %q: name exceeds %d characters", name, MaxNameLen)
		}
		for _, r := range name {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return fmt.Errorf("macro %q: name must not contain whitespace or control characters", name)
			}
		}
		m.Name = name
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			return fmt.Errorf("macro %q: duplicate macro name", name)
		}
		seen[key] = struct{}{}

		if err := validateTrigger(name, &m.Trigger); err != nil {
			return err
		}
		if len(m.Steps) == 0 {
			return fmt.Errorf("macro %q: must contain at least one step", name)
		}
		total := 0
		if err := validateSteps(name, m.Steps, 1, &total); err != nil {
			return err
		}
		if total > MaxSteps {
			return fmt.Errorf("macro %q: has %d steps, exceeding limit of %d", name, total, MaxSteps)
		}
	}
	return nil
}

func validateTrigger(macroName string, tr *Trigger) error {
	tr.Type = strings.ToLower(strings.TrimSpace(tr.Type))
	if tr.Type == "" {
		tr.Type = TriggerManual
	}
	switch tr.Type {
	case TriggerManual, TriggerOnJoin:
		return nil
	case TriggerOnHealthBelow:
		if math.IsNaN(tr.Value) || math.IsInf(tr.Value, 0) || tr.Value <= 0 {
			return fmt.Errorf("macro %q: trigger %s requires value > 0", macroName, tr.Type)
		}
		return nil
	case TriggerInterval:
		if math.IsNaN(tr.Seconds) || math.IsInf(tr.Seconds, 0) || tr.Seconds < 1 {
			return fmt.Errorf("macro %q: trigger %s requires seconds >= 1", macroName, tr.Type)
		}
		return nil
	case TriggerOnChatMatch:
		if tr.Pattern == "" {
			return fmt.Errorf("macro %q: trigger %s requires a non-empty pattern", macroName, tr.Type)
		}
		if len(tr.Pattern) > MaxRegexLen {
			return fmt.Errorf("macro %q: trigger %s pattern exceeds %d bytes", macroName, tr.Type, MaxRegexLen)
		}
		re, err := regexp.Compile(tr.Pattern)
		if err != nil {
			return fmt.Errorf("macro %q: trigger %s invalid regex: %w", macroName, tr.Type, err)
		}
		tr.re = re
		return nil
	case TriggerOnJobDone:
		if err := validateJob(&tr.Job); err != nil {
			return fmt.Errorf("macro %q: trigger %s %w", macroName, tr.Type, err)
		}
		return nil
	default:
		return fmt.Errorf("macro %q: unknown trigger type %q", macroName, tr.Type)
	}
}

func validateSteps(macroName string, steps []Step, depth int, total *int) error {
	if depth > MaxNestingDepth {
		return fmt.Errorf("macro %q: nesting depth exceeds %d", macroName, MaxNestingDepth)
	}
	for i := range steps {
		st := &steps[i]
		*total++
		if *total > MaxSteps {
			return fmt.Errorf("macro %q: exceeds limit of %d steps", macroName, MaxSteps)
		}
		st.Type = strings.ToLower(strings.TrimSpace(st.Type))
		switch st.Type {
		case StepCmd:
			st.Cmd = strings.TrimSpace(st.Cmd)
			if st.Cmd == "" || !strings.HasPrefix(st.Cmd, ".") {
				return fmt.Errorf("macro %q step[%d]: cmd must start with '.'", macroName, i)
			}
		case StepChat:
			if strings.TrimSpace(st.Message) == "" {
				return fmt.Errorf("macro %q step[%d]: chat message must not be empty", macroName, i)
			}
			if len(st.Message) > MaxChatLen {
				return fmt.Errorf("macro %q step[%d]: chat message exceeds %d bytes", macroName, i, MaxChatLen)
			}
			for _, r := range st.Message {
				if unicode.IsControl(r) {
					return fmt.Errorf("macro %q step[%d]: chat message must not contain control characters", macroName, i)
				}
			}
		case StepWait:
			if st.MS <= 0 || st.MS > MaxWaitMS {
				return fmt.Errorf("macro %q step[%d]: wait ms must be between 1 and %d", macroName, i, MaxWaitMS)
			}
		case StepToggle, StepEnable, StepDisable:
			st.Module = strings.TrimSpace(st.Module)
			if st.Module == "" {
				return fmt.Errorf("macro %q step[%d]: %s requires module id", macroName, i, st.Type)
			}
		case StepRepeat:
			if st.Count < 0 {
				return fmt.Errorf("macro %q step[%d]: repeat count must be >= 0", macroName, i)
			}
			if st.UntilStopped && st.Count > 0 {
				return fmt.Errorf("macro %q step[%d]: repeat cannot set both count and until_stopped", macroName, i)
			}
			if len(st.Steps) == 0 {
				return fmt.Errorf("macro %q step[%d]: repeat requires at least one child step", macroName, i)
			}
			if err := validateSteps(macroName, st.Steps, depth+1, total); err != nil {
				return err
			}
		case StepIf:
			if st.Condition == nil {
				return fmt.Errorf("macro %q step[%d]: if requires a condition", macroName, i)
			}
			if err := validateCondition(macroName, i, st.Condition); err != nil {
				return err
			}
			if len(st.Steps) == 0 {
				return fmt.Errorf("macro %q step[%d]: if requires at least one child step", macroName, i)
			}
			if err := validateSteps(macroName, st.Steps, depth+1, total); err != nil {
				return err
			}
		default:
			return fmt.Errorf("macro %q step[%d]: unknown step type %q", macroName, i, st.Type)
		}
	}
	return nil
}

func validateCondition(macroName string, stepIdx int, c *Condition) error {
	c.Type = strings.ToLower(strings.TrimSpace(c.Type))
	switch c.Type {
	case CondHealthBelow, CondHungerBelow:
		if math.IsNaN(c.Value) || math.IsInf(c.Value, 0) || c.Value <= 0 {
			return fmt.Errorf("macro %q step[%d]: condition %s requires value > 0", macroName, stepIdx, c.Type)
		}
		return nil
	case CondHasItem:
		c.Item = strings.TrimSpace(c.Item)
		if c.Item == "" {
			return fmt.Errorf("macro %q step[%d]: condition %s requires item", macroName, stepIdx, c.Type)
		}
		return nil
	case CondModuleOn, CondModuleOff:
		c.Module = strings.TrimSpace(c.Module)
		if c.Module == "" {
			return fmt.Errorf("macro %q step[%d]: condition %s requires module", macroName, stepIdx, c.Type)
		}
		return nil
	case CondJobRunning:
		if err := validateJob(&c.Job); err != nil {
			return fmt.Errorf("macro %q step[%d]: condition %s %w", macroName, stepIdx, c.Type, err)
		}
		return nil
	case CondWithinRadius:
		if math.IsNaN(c.Radius) || math.IsInf(c.Radius, 0) || c.Radius <= 0 {
			return fmt.Errorf("macro %q step[%d]: condition %s requires radius > 0", macroName, stepIdx, c.Type)
		}
		c.Waypoint = strings.TrimSpace(c.Waypoint)
		hasCoords := c.X != nil && c.Y != nil && c.Z != nil
		partialCoords := (c.X != nil || c.Y != nil || c.Z != nil) && !hasCoords
		if partialCoords {
			return fmt.Errorf("macro %q step[%d]: condition %s requires all of x, y, z", macroName, stepIdx, c.Type)
		}
		if c.Waypoint == "" && !hasCoords {
			return fmt.Errorf("macro %q step[%d]: condition %s requires waypoint or x/y/z", macroName, stepIdx, c.Type)
		}
		if c.Waypoint != "" && hasCoords {
			return fmt.Errorf("macro %q step[%d]: condition %s cannot set both waypoint and x/y/z", macroName, stepIdx, c.Type)
		}
		if hasCoords {
			for _, v := range []float64{*c.X, *c.Y, *c.Z} {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return fmt.Errorf("macro %q step[%d]: condition %s has invalid coordinates", macroName, stepIdx, c.Type)
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("macro %q step[%d]: unknown condition type %q", macroName, stepIdx, c.Type)
	}
}

// CountSteps returns the total number of steps in a slice including nested children.
func CountSteps(steps []Step) int {
	n := 0
	for _, st := range steps {
		n++
		if len(st.Steps) > 0 {
			n += CountSteps(st.Steps)
		}
	}
	return n
}

// LoadFile reads and parses a macros.json file from disk.
func LoadFile(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// SaveFileAtomic validates raw JSON and writes it atomically to path.
func SaveFileAtomic(path string, raw []byte) (*File, error) {
	f, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(path, raw, 0o600); err != nil {
		return nil, err
	}
	return f, nil
}
