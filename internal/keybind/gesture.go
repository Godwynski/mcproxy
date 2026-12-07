package keybind

// SneakDoubleTap detects two sneak presses close together from PlayerAuthInput ticks (20/s).
// Feed it every client tick with whether sneak is held (Observe), or each discrete press edge
// (ObservePress); it fires on the second press within Window ticks, then waits for a fresh pair.
type SneakDoubleTap struct {
	Window   uint64 // max ticks between the two presses; 0 means 10 (0.5 s)
	held     bool
	lastDown uint64
	armed    bool
}

// Observe returns true when this tick completes a double tap from a held-state signal.
func (d *SneakDoubleTap) Observe(tick uint64, sneakHeld bool) bool {
	pressed := sneakHeld && !d.held
	d.held = sneakHeld
	if !pressed {
		return false
	}
	return d.ObservePress(tick)
}

// ObservePress records a discrete sneak button press on tick and returns true when it
// completes a double tap within Window ticks. Works for both hold-crouch and toggle-crouch
// (touch) inputs, including 1-tick taps.
func (d *SneakDoubleTap) ObservePress(tick uint64) bool {
	window := d.Window
	if window == 0 {
		window = 10
	}
	if d.armed && tick >= d.lastDown && tick-d.lastDown <= window {
		d.armed = false
		return true
	}
	d.armed = true
	d.lastDown = tick
	return false
}
