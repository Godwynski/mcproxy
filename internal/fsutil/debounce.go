package fsutil

import (
	"log/slog"
	"sync"
	"time"
)

// DefaultFlushDelay is the standard debounce delay for background persistence flushers.
const DefaultFlushDelay = 2 * time.Second

// Debouncer coalesces rapid Trigger calls into a single background callback execution after delay
// has elapsed since the last trigger, guaranteeing at most one execution in flight at a time.
type Debouncer struct {
	delay time.Duration
	fn    func() error

	mu       sync.Mutex
	dirty    bool
	inFlight bool
	stopped  bool
	timer    *time.Timer
	doneCh   chan struct{} // closed when the current in-flight run finishes
}

// NewDebouncer creates a Debouncer that invokes fn after delay of inactivity.
func NewDebouncer(delay time.Duration, fn func() error) *Debouncer {
	if delay <= 0 {
		delay = DefaultFlushDelay
	}
	return &Debouncer{
		delay: delay,
		fn:    fn,
	}
}

// Trigger marks state dirty and schedules (or resets) the debounced flush timer.
func (d *Debouncer) Trigger() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	d.dirty = true
	if d.inFlight {
		// Current write will notice dirty == true on completion and schedule another pass.
		return
	}
	d.resetTimerLocked()
}

func (d *Debouncer) resetTimerLocked() {
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(d.delay, d.onTimer)
}

func (d *Debouncer) onTimer() {
	d.mu.Lock()
	if d.stopped || d.inFlight || !d.dirty {
		d.mu.Unlock()
		return
	}
	d.dirty = false
	d.inFlight = true
	ch := make(chan struct{})
	d.doneCh = ch
	d.mu.Unlock()

	var err error
	if d.fn != nil {
		err = d.fn()
	}
	if err != nil {
		slog.Warn("background save failed", "err", err)
	}

	d.mu.Lock()
	d.inFlight = false
	if err != nil {
		d.dirty = true // the next Trigger, Flush or Stop retries
	}
	close(ch)
	d.doneCh = nil
	if d.dirty && !d.stopped {
		d.resetTimerLocked()
	}
	d.mu.Unlock()
}

// Flush cancels any pending timer, waits for any in-flight flush, and synchronously runs fn if dirty.
func (d *Debouncer) Flush() error {
	for {
		d.mu.Lock()
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		if d.inFlight {
			ch := d.doneCh
			d.mu.Unlock()
			<-ch
			continue
		}
		if !d.dirty {
			d.mu.Unlock()
			return nil
		}
		d.dirty = false
		d.inFlight = true
		ch := make(chan struct{})
		d.doneCh = ch
		d.mu.Unlock()

		var err error
		if d.fn != nil {
			err = d.fn()
		}

		d.mu.Lock()
		d.inFlight = false
		if err != nil {
			d.dirty = true
		}
		close(ch)
		d.doneCh = nil
		more := d.dirty && !d.stopped
		d.mu.Unlock()

		if err != nil || !more {
			return err
		}
	}
}

// Stop flushes any pending dirty state and prevents future timer triggers.
func (d *Debouncer) Stop() error {
	d.mu.Lock()
	d.stopped = true
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.mu.Unlock()
	return d.Flush()
}
