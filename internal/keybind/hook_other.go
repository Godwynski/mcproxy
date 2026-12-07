//go:build !windows

package keybind

import "context"

// Supported reports whether global keybinds work on this OS.
func Supported() bool { return false }

// CurrentMods is unavailable off Windows.
func CurrentMods() Mod { return 0 }

// MuMuInFront is unavailable off Windows.
func MuMuInFront() bool { return false }

// Run is a no-op off Windows; it waits for ctx.
func Run(ctx context.Context, _ *Matcher, _ func(string)) error {
	<-ctx.Done()
	return nil
}
