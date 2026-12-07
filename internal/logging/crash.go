package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

// CrashFileName is the crash log kept next to the main log file.
const CrashFileName = "crash.log"

// CaptureCrashes routes fatal runtime output (unrecovered panics in any goroutine,
// "concurrent map writes", out of memory) to path, appending. Without this a
// hidden background proxy loses that output with its discarded stderr and dies
// without a trace. A start marker is written so each crash can be matched to a run.
func CaptureCrashes(path string) (*os.File, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(f, "=== pid %d started %s ===\n", os.Getpid(), time.Now().Format(time.RFC3339))
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
