package version

import "testing"

func TestStringDefault(t *testing.T) {
	origV, origC, origD := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = origV, origC, origD
	})

	Version, Commit, BuildDate = "dev", "none", "unknown"
	got := String()
	want := "mcproxy dev (commit none, built unknown)"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

func TestStringInjected(t *testing.T) {
	origV, origC, origD := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = origV, origC, origD
	})

	Version = "v1.2.3"
	Commit = "abc1234"
	BuildDate = "2026-11-23T00:00:00Z"

	got := String()
	want := "mcproxy v1.2.3 (commit abc1234, built 2026-11-23T00:00:00Z)"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

func TestStringEmptyFallbacks(t *testing.T) {
	origV, origC, origD := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = origV, origC, origD
	})

	Version, Commit, BuildDate = "", "", ""
	got := String()
	want := "mcproxy dev (commit none, built unknown)"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
