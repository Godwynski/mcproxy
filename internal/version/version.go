// Package version holds build metadata injected at link time via -ldflags -X.
package version

import "fmt"

var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

// String formats the build identity for -version output and startup logs.
func String() string {
	v := Version
	if v == "" {
		v = "dev"
	}
	c := Commit
	if c == "" {
		c = "none"
	}
	d := BuildDate
	if d == "" {
		d = "unknown"
	}
	return fmt.Sprintf("mcproxy %s (commit %s, built %s)", v, c, d)
}
