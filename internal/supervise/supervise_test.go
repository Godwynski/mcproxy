package supervise

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestBackoffBoundsAndJitter(t *testing.T) {
	b := Backoff{
		Initial: 100 * time.Millisecond,
		Max:     500 * time.Millisecond,
		Factor:  2,
		Jitter:  0,
	}
	want := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		500 * time.Millisecond,
		500 * time.Millisecond,
	}
	for i, w := range want {
		if got := b.Delay(i + 1); got != w {
			t.Fatalf("attempt %d: got %v, want %v", i+1, got, w)
		}
	}
	// Non-positive attempt clamps to 1.
	if got := b.Delay(0); got != 100*time.Millisecond {
		t.Fatalf("attempt 0: got %v, want 100ms", got)
	}

	// Deterministic jitter bounds.
	low := Backoff{Initial: 100 * time.Millisecond, Max: 500 * time.Millisecond, Factor: 2, Jitter: 0.25, Rand: func() float64 { return 0.0 }}
	high := Backoff{Initial: 100 * time.Millisecond, Max: 500 * time.Millisecond, Factor: 2, Jitter: 0.25, Rand: func() float64 { return 1.0 }}
	if got := low.Delay(1); got != 75*time.Millisecond {
		t.Fatalf("low jitter attempt 1: got %v, want 75ms", got)
	}
	if got := high.Delay(1); got != 125*time.Millisecond {
		t.Fatalf("high jitter attempt 1: got %v, want 125ms", got)
	}
	// Even with positive jitter, delay stays bounded by Max.
	if got := high.Delay(10); got > 500*time.Millisecond {
		t.Fatalf("jitter exceeded Max: got %v", got)
	}
}

func TestBackoffWaitRespectsContext(t *testing.T) {
	b := Backoff{Initial: 2 * time.Second, Max: 5 * time.Second, Factor: 2}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := b.Wait(ctx, 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("Wait did not abort promptly on cancel: %v", time.Since(start))
	}

	// Fast wait succeeds.
	fast := Backoff{Initial: 5 * time.Millisecond, Max: 10 * time.Millisecond, Factor: 2}
	if d, err := fast.Wait(context.Background(), 1); err != nil || d != 5*time.Millisecond {
		t.Fatalf("fast wait: d=%v err=%v", d, err)
	}
}

func TestRunRecoversPanicAndLogsStack(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	err := Run(log, "worker.test", func() error {
		panic("boom")
	})
	var pe *PanicError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *PanicError, got %T (%v)", err, err)
	}
	if pe.Value != "boom" || len(pe.Stack) == 0 {
		t.Fatalf("unexpected PanicError: %+v", pe)
	}
	logged := buf.String()
	for _, want := range []string{"recovered panic", "worker.test", "boom", "TestRunRecoversPanicAndLogsStack"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log missing %q:\n%s", want, logged)
		}
	}

	// Normal error and nil return pass through untouched.
	sentinel := errors.New("plain error")
	if got := Run(nil, "ok", func() error { return sentinel }); !errors.Is(got, sentinel) {
		t.Fatalf("want sentinel error, got %v", got)
	}
	if got := Run(nil, "ok", func() error { return nil }); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}
