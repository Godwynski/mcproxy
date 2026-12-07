package logging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const crashChildEnv = "MCPROXY_CRASH_CHILD"

// TestCrashChild is the subprocess body: it installs crash capture then panics in
// a background goroutine, the case that killed the proxy without a log line.
func TestCrashChild(t *testing.T) {
	path := os.Getenv(crashChildEnv)
	if path == "" {
		return // only does work as the child process of the tests below
	}
	if _, err := CaptureCrashes(path); err != nil {
		t.Fatalf("CaptureCrashes: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		panic("boom from background goroutine")
	}()
	<-done
}

func runCrashChild(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$")
	cmd.Env = append(os.Environ(), crashChildEnv+"="+path)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("child should have crashed; output:\n%s", out)
	}
}

func TestCaptureCrashesRecordsGoroutinePanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", CrashFileName)
	runCrashChild(t, path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("crash log not written: %v", err)
	}
	got := string(data)
	for _, want := range []string{"=== pid ", "panic: boom from background goroutine", "goroutine "} {
		if !strings.Contains(got, want) {
			t.Errorf("crash log missing %q:\n%s", want, got)
		}
	}
}

func TestCaptureCrashesAppendsAcrossRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), CrashFileName)
	runCrashChild(t, path)
	runCrashChild(t, path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "panic: boom from background goroutine"); n != 2 {
		t.Fatalf("want 2 crashes kept, got %d:\n%s", n, data)
	}
}

func TestCaptureCrashesFailsOnUnwritablePath(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A regular file used as a directory cannot hold the crash log.
	if _, err := CaptureCrashes(filepath.Join(blocker, CrashFileName)); err == nil {
		t.Fatal("expected error for path under a regular file")
	}
}
