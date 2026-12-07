package launcher

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// DefaultLogCapacity is the default number of log lines kept in memory for /api/logs.
const DefaultLogCapacity = 500

// LogEntry is a single structured log record stored in the launcher ring buffer.
type LogEntry struct {
	Seq     uint64            `json:"seq"`
	Time    string            `json:"time"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

// LogBuffer is a thread-safe fixed-size ring buffer of recent slog records.
type LogBuffer struct {
	mu      sync.RWMutex
	entries []LogEntry
	head    int
	count   int
	nextSeq uint64
}

// NewLogBuffer returns a ring buffer holding up to capacity log entries.
// Non-positive capacities default to DefaultLogCapacity.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = DefaultLogCapacity
	}
	return &LogBuffer{
		entries: make([]LogEntry, capacity),
		nextSeq: 1,
	}
}

// Capacity returns the maximum number of entries retained by the buffer.
func (b *LogBuffer) Capacity() int {
	return len(b.entries)
}

// Append adds entry to the ring buffer, assigns its monotonic sequence number, and returns it.
func (b *LogBuffer) Append(entry LogEntry) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry.Seq = b.nextSeq
	b.nextSeq++
	if b.count < len(b.entries) {
		idx := (b.head + b.count) % len(b.entries)
		b.entries[idx] = entry
		b.count++
	} else {
		b.entries[b.head] = entry
		b.head = (b.head + 1) % len(b.entries)
	}
	return entry.Seq
}

// Since returns all buffered entries with Seq > since in chronological order,
// along with the highest sequence number appended so far (0 if empty).
func (b *LogBuffer) Since(since uint64) ([]LogEntry, uint64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	lastSeq := b.nextSeq - 1
	out := make([]LogEntry, 0, b.count)
	for i := 0; i < b.count; i++ {
		e := b.entries[(b.head+i)%len(b.entries)]
		if e.Seq > since {
			out = append(out, e)
		}
	}
	return out, lastSeq
}

// TeeHandler returns an slog.Handler that forwards records to next (if non-nil)
// and also records them into b.
func (b *LogBuffer) TeeHandler(next slog.Handler) slog.Handler {
	return &teeHandler{
		buf:  b,
		next: next,
	}
}

type teeHandler struct {
	buf    *LogBuffer
	next   slog.Handler
	attrs  []slog.Attr
	groups []string
}

func (h *teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.next == nil {
		return true
	}
	return h.next.Enabled(ctx, level)
}

func (h *teeHandler) Handle(ctx context.Context, r slog.Record) error {
	var err error
	if h.next != nil {
		err = h.next.Handle(ctx, r)
	}
	if h.buf == nil {
		return err
	}
	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	attrs := make(map[string]string)
	for _, a := range h.attrs {
		collectAttr(attrs, "", a)
	}
	prefix := joinGroups(h.groups)
	r.Attrs(func(a slog.Attr) bool {
		collectAttr(attrs, prefix, a)
		return true
	})
	if len(attrs) == 0 {
		attrs = nil
	}
	h.buf.Append(LogEntry{
		Time:    t.UTC().Format(time.RFC3339),
		Level:   r.Level.String(),
		Message: r.Message,
		Attrs:   attrs,
	})
	return err
}

func (h *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	cp := *h
	if h.next != nil {
		cp.next = h.next.WithAttrs(attrs)
	}
	combined := make([]slog.Attr, len(h.attrs), len(h.attrs)+len(attrs))
	copy(combined, h.attrs)
	prefix := joinGroups(h.groups)
	for _, a := range attrs {
		if prefix != "" && a.Key != "" {
			a.Key = prefix + "." + a.Key
		}
		combined = append(combined, a)
	}
	cp.attrs = combined
	return &cp
}

func (h *teeHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cp := *h
	if h.next != nil {
		cp.next = h.next.WithGroup(name)
	}
	groups := make([]string, len(h.groups)+1)
	copy(groups, h.groups)
	groups[len(h.groups)] = name
	cp.groups = groups
	return &cp
}

func joinGroups(groups []string) string {
	if len(groups) == 0 {
		return ""
	}
	out := groups[0]
	for i := 1; i < len(groups); i++ {
		out += "." + groups[i]
	}
	return out
}

func collectAttr(dst map[string]string, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	key := a.Key
	if prefix != "" {
		if key != "" {
			key = prefix + "." + key
		} else {
			key = prefix
		}
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, sub := range a.Value.Group() {
			collectAttr(dst, key, sub)
		}
		return
	}
	if key != "" {
		dst[key] = a.Value.String()
	}
}
