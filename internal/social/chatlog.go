package social

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/fsutil"
)

const (
	// DefaultChatBufferSize is the number of recent chat entries kept in memory.
	DefaultChatBufferSize = 300
	// DefaultMaxLogBytes is the per-day file size cap for chat logs (10 MiB).
	DefaultMaxLogBytes int64 = 10 * 1024 * 1024
)

// ErrLogCapReached is returned when today's chat log file has reached its byte cap.
var ErrLogCapReached = errors.New("chat log daily size cap reached")

// ChatEntry is one recorded chat or system message.
type ChatEntry struct {
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time"`
	Type    string    `json:"type"`
	Sender  string    `json:"sender,omitempty"`
	Friend  bool      `json:"friend,omitempty"`
	Message string    `json:"message"`
	Muted   bool      `json:"muted,omitempty"`
}

// RingBuffer is a thread-safe bounded chat history buffer with monotonic sequence numbers.
type RingBuffer struct {
	mu      sync.RWMutex
	cap     int
	buf     []ChatEntry
	nextSeq uint64
}

// NewRingBuffer creates a RingBuffer with the given capacity (defaults to DefaultChatBufferSize).
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultChatBufferSize
	}
	return &RingBuffer{
		cap:     capacity,
		buf:     make([]ChatEntry, 0, capacity),
		nextSeq: 1,
	}
}

// Add appends e, assigns its monotonic Seq, evicts the oldest entry if full, and returns the stored entry.
func (r *RingBuffer) Add(e ChatEntry) ChatEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = r.nextSeq
	r.nextSeq++
	if len(r.buf) >= r.cap {
		copy(r.buf, r.buf[1:])
		r.buf[len(r.buf)-1] = e
	} else {
		r.buf = append(r.buf, e)
	}
	return e
}

// Since returns all buffered entries with Seq > since and the latest sequence number.
func (r *RingBuffer) Since(since uint64) ([]ChatEntry, uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	latest := uint64(0)
	if r.nextSeq > 1 {
		latest = r.nextSeq - 1
	}
	out := make([]ChatEntry, 0, len(r.buf))
	for _, e := range r.buf {
		if e.Seq > since {
			out = append(out, e)
		}
	}
	if since > latest {
		latest = since
	}
	return out, latest
}

// Latest returns the newest assigned sequence number (0 when empty).
func (r *RingBuffer) Latest() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.nextSeq - 1
}

// Len returns the number of entries currently stored.
func (r *RingBuffer) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.buf)
}

// DailyLogger writes chat lines to <dataDir>/logs/chat/YYYY-MM-DD.log, rotating at midnight
// with a per-day byte cap.
type DailyLogger struct {
	mu       sync.Mutex
	dataDir  string
	maxBytes int64
	now      func() time.Time

	curDate string
	file    *os.File
	written int64

	pendingMu sync.Mutex
	pending   []ChatEntry
	flusher   *fsutil.Debouncer
}

// NewDailyLogger creates a DailyLogger rooted at dataDir. maxBytes <= 0 uses DefaultMaxLogBytes.
func NewDailyLogger(dataDir string, maxBytes int64, now func() time.Time) *DailyLogger {
	return newDailyLoggerWithDelay(dataDir, maxBytes, now, fsutil.DefaultFlushDelay)
}

func newDailyLoggerWithDelay(dataDir string, maxBytes int64, now func() time.Time, flushDelay time.Duration) *DailyLogger {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}
	if now == nil {
		now = time.Now
	}
	l := &DailyLogger{
		dataDir:  dataDir,
		maxBytes: maxBytes,
		now:      now,
	}
	l.flusher = fsutil.NewDebouncer(flushDelay, l.flushPending)
	return l
}

// SetDataDir changes the base data directory and closes any currently open log file.
func (l *DailyLogger) SetDataDir(dir string) {
	_ = l.Flush()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
		l.curDate = ""
		l.written = 0
	}
	l.dataDir = dir
}

// Enqueue buffers one ChatEntry in memory and schedules a debounced background write so packet
// handlers never block on disk I/O.
func (l *DailyLogger) Enqueue(e ChatEntry) {
	l.pendingMu.Lock()
	l.pending = append(l.pending, e)
	l.pendingMu.Unlock()
	if l.flusher != nil {
		l.flusher.Trigger()
	}
}

// Flush synchronously writes all queued chat entries to disk.
func (l *DailyLogger) Flush() error {
	if l.flusher == nil {
		return nil
	}
	return l.flusher.Flush()
}

func (l *DailyLogger) flushPending() error {
	l.pendingMu.Lock()
	if len(l.pending) == 0 {
		l.pendingMu.Unlock()
		return nil
	}
	batch := l.pending
	l.pending = nil
	l.pendingMu.Unlock()

	for i, e := range batch {
		err := l.Write(e)
		if err == nil || errors.Is(err, ErrLogCapReached) {
			continue // past the daily cap, lines are dropped on purpose
		}
		// Disk error: put the unwritten lines back so the next flush retries them.
		l.pendingMu.Lock()
		if rest := batch[i:]; len(rest)+len(l.pending) <= maxPendingChat {
			l.pending = append(rest, l.pending...)
		}
		l.pendingMu.Unlock()
		return err
	}
	return nil
}

// maxPendingChat bounds the lines kept in memory while the disk keeps failing.
const maxPendingChat = 1000

// Write appends one ChatEntry to today's log file.
func (l *DailyLogger) Write(e ChatEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dataDir == "" {
		return nil
	}
	ts := e.Time
	if ts.IsZero() {
		ts = l.now()
	}
	date := ts.Format("2006-01-02")
	if l.file == nil || l.curDate != date {
		if err := l.rotateLocked(date); err != nil {
			return err
		}
	}
	line := FormatLogLine(e, ts)
	if l.written+int64(len(line)) > l.maxBytes {
		return ErrLogCapReached
	}
	n, err := l.file.WriteString(line)
	l.written += int64(n)
	return err
}

// Close flushes queued entries and closes the active log file, if any.
func (l *DailyLogger) Close() error {
	if l.flusher != nil {
		_ = l.flusher.Stop()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	l.curDate = ""
	l.written = 0
	return err
}

func (l *DailyLogger) rotateLocked(date string) error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	dir := filepath.Join(l.dataDir, "logs", "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, date+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var size int64
	if info, err := f.Stat(); err == nil {
		size = info.Size()
	}
	l.file = f
	l.curDate = date
	l.written = size
	return nil
}

// FormatLogLine formats one chat log line with a trailing newline.
func FormatLogLine(e ChatEntry, ts time.Time) string {
	var b strings.Builder
	b.WriteString(ts.Format(time.RFC3339))
	if e.Type != "" {
		fmt.Fprintf(&b, " [%s]", sanitizeLine(e.Type))
	}
	if e.Muted {
		b.WriteString(" [muted]")
	}
	if e.Sender != "" {
		fmt.Fprintf(&b, " <%s>", sanitizeLine(StripFormatting(e.Sender)))
	}
	b.WriteByte(' ')
	b.WriteString(sanitizeLine(StripFormatting(e.Message)))
	b.WriteByte('\n')
	return b.String()
}

func sanitizeLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
