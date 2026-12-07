// Package supervise provides bounded exponential backoff with jitter and panic isolation helpers.
package supervise

import (
	"context"
	"math"
	"math/rand/v2"
	"time"
)

// Backoff computes bounded exponential retry delays with symmetric jitter.
type Backoff struct {
	Initial time.Duration  // delay for attempt 1 (default 500ms)
	Max     time.Duration  // upper bound before jitter (default 15s)
	Factor  float64        // growth multiplier per attempt (default 2.0)
	Jitter  float64        // fractional jitter in [0, 1], e.g. 0.25 => +/-25%
	Rand    func() float64 // returns [0.0, 1.0); defaults to rand.Float64
}

// Delay returns the wait duration for the 1-based attempt number.
func (b Backoff) Delay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	initial := b.Initial
	if initial <= 0 {
		initial = 500 * time.Millisecond
	}
	maxDelay := b.Max
	if maxDelay <= 0 {
		maxDelay = 15 * time.Second
	}
	if maxDelay < initial {
		maxDelay = initial
	}
	factor := b.Factor
	if factor < 1 {
		factor = 2.0
	}

	raw := float64(initial) * math.Pow(factor, float64(attempt-1))
	if math.IsInf(raw, 0) || math.IsNaN(raw) || raw > float64(maxDelay) {
		raw = float64(maxDelay)
	}

	jitter := b.Jitter
	if jitter < 0 {
		jitter = 0
	}
	if jitter > 1 {
		jitter = 1
	}
	if jitter > 0 {
		rnd := b.Rand
		if rnd == nil {
			rnd = rand.Float64
		}
		// Map [0, 1) to [-jitter, +jitter].
		delta := (rnd()*2 - 1) * jitter
		raw *= (1 + delta)
		if raw < 0 {
			raw = 0
		}
		if raw > float64(maxDelay) {
			raw = float64(maxDelay)
		}
	}
	return time.Duration(raw)
}

// Wait sleeps for Delay(attempt) or returns early if ctx is cancelled.
func (b Backoff) Wait(ctx context.Context, attempt int) (time.Duration, error) {
	d := b.Delay(attempt)
	if d <= 0 {
		return 0, ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return d, ctx.Err()
	case <-timer.C:
		return d, nil
	}
}
