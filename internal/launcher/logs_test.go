package launcher

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestLogBufferRingAndSince(t *testing.T) {
	if got := NewLogBuffer(0).Capacity(); got != DefaultLogCapacity {
		t.Fatalf("default capacity = %d, want %d", got, DefaultLogCapacity)
	}
	if got := NewLogBuffer(-5).Capacity(); got != DefaultLogCapacity {
		t.Fatalf("negative capacity = %d, want %d", got, DefaultLogCapacity)
	}

	buf := NewLogBuffer(3)
	if entries, last := buf.Since(0); len(entries) != 0 || last != 0 {
		t.Fatalf("empty buffer Since(0) = %v, %d", entries, last)
	}

	for i := 1; i <= 5; i++ {
		seq := buf.Append(LogEntry{Level: "INFO", Message: fmt.Sprintf("msg-%d", i)})
		if seq != uint64(i) {
			t.Fatalf("append %d returned seq %d", i, seq)
		}
	}

	// Only last 3 entries (3, 4, 5) should remain in chronological order.
	entries, last := buf.Since(0)
	if last != 5 || len(entries) != 3 {
		t.Fatalf("after wraparound: len=%d last=%d", len(entries), last)
	}
	for i, wantSeq := range []uint64{3, 4, 5} {
		if entries[i].Seq != wantSeq || entries[i].Message != fmt.Sprintf("msg-%d", wantSeq) {
			t.Fatalf("entry[%d] = %+v, want seq %d", i, entries[i], wantSeq)
		}
	}

	// Incremental polling with since.
	entries, last = buf.Since(3)
	if last != 5 || len(entries) != 2 || entries[0].Seq != 4 || entries[1].Seq != 5 {
		t.Fatalf("Since(3) = %+v, last=%d", entries, last)
	}
	entries, last = buf.Since(5)
	if last != 5 || len(entries) != 0 {
		t.Fatalf("Since(5) = %+v, last=%d", entries, last)
	}
}

func TestLogBufferDefaultCapacityWraparound(t *testing.T) {
	buf := NewLogBuffer(DefaultLogCapacity)
	for i := 1; i <= DefaultLogCapacity+25; i++ {
		buf.Append(LogEntry{Level: "INFO", Message: fmt.Sprintf("line-%d", i)})
	}
	entries, last := buf.Since(0)
	if len(entries) != DefaultLogCapacity || last != DefaultLogCapacity+25 {
		t.Fatalf("len=%d last=%d", len(entries), last)
	}
	if entries[0].Seq != 26 || entries[len(entries)-1].Seq != DefaultLogCapacity+25 {
		t.Fatalf("first=%d last=%d", entries[0].Seq, entries[len(entries)-1].Seq)
	}
}

func TestLogBufferConcurrentAppendAndRead(t *testing.T) {
	buf := NewLogBuffer(64)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				buf.Append(LogEntry{Level: "INFO", Message: fmt.Sprintf("g%d-%d", id, i)})
				buf.Since(0)
			}
		}(g)
	}
	wg.Wait()
	entries, last := buf.Since(0)
	if last != 200 || len(entries) != 64 {
		t.Fatalf("concurrent len=%d last=%d", len(entries), last)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].Seq != entries[i-1].Seq+1 {
			t.Fatalf("non-contiguous seq at %d: %d -> %d", i, entries[i-1].Seq, entries[i].Seq)
		}
	}
}

func TestLogTeeHandlerForwardsAndCaptures(t *testing.T) {
	buf := NewLogBuffer(16)
	var out bytes.Buffer
	next := slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo})
	logger := slog.New(buf.TeeHandler(next))

	// Debug is filtered by next's level.
	logger.Debug("ignored debug", "k", "v")
	logger.Info("proxy ready", "port", 19132)
	logger.With("component", "bridge").WithGroup("adb").Warn("retrying", "attempt", 2)

	if strings.Contains(out.String(), "ignored debug") {
		t.Fatalf("debug message leaked to text output: %s", out.String())
	}
	if !strings.Contains(out.String(), "proxy ready") || !strings.Contains(out.String(), "retrying") {
		t.Fatalf("expected messages missing from downstream handler: %s", out.String())
	}

	entries, last := buf.Since(0)
	if last != 2 || len(entries) != 2 {
		t.Fatalf("captured len=%d last=%d (%+v)", len(entries), last, entries)
	}
	if entries[0].Level != "INFO" || entries[0].Message != "proxy ready" || entries[0].Attrs["port"] != "19132" {
		t.Fatalf("entry 0 = %+v", entries[0])
	}
	if entries[1].Level != "WARN" || entries[1].Message != "retrying" || entries[1].Attrs["component"] != "bridge" || entries[1].Attrs["adb.attempt"] != "2" {
		t.Fatalf("entry 1 = %+v", entries[1])
	}

	// Nil downstream handler still captures all levels including DEBUG.
	nilBuf := NewLogBuffer(8)
	nilLogger := slog.New(nilBuf.TeeHandler(nil))
	nilLogger.Debug("captured debug")
	got, _ := nilBuf.Since(0)
	if len(got) != 1 || got[0].Level != "DEBUG" || got[0].Message != "captured debug" {
		t.Fatalf("nil downstream capture failed: %+v", got)
	}
}

func TestLauncherLogsEndpoint(t *testing.T) {
	buf := NewLogBuffer(10)
	logger := slog.New(buf.TeeHandler(nil))
	logger.Info("boot")
	logger.Warn("bridge slow", "ms", 420)

	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, buf, nil)
	if err != nil {
		t.Fatal(err)
	}

	var resp struct {
		Entries []LogEntry `json:"entries"`
		LastSeq uint64     `json:"last_seq"`
	}

	// Full fetch.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/logs", nil))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.LastSeq != 2 || len(resp.Entries) != 2 {
		t.Fatalf("GET /api/logs: %d %s", w.Code, w.Body.String())
	}

	// Incremental fetch.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/logs?since=1", nil))
	resp.Entries = nil
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.LastSeq != 2 || len(resp.Entries) != 1 || resp.Entries[0].Message != "bridge slow" {
		t.Fatalf("GET /api/logs?since=1: %d %s", w.Code, w.Body.String())
	}

	// Invalid since values return 400.
	for _, bad := range []string{"abc", "-1"} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/logs?since="+bad, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("since=%q returned %d, want 400", bad, w.Code)
		}
	}

	// Disabled / nil LogBuffer path returns empty array cleanly.
	noLogs, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	noLogs.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/logs", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"entries":[]`) {
		t.Fatalf("nil log buffer: %d %s", w.Code, w.Body.String())
	}
}

func TestLauncherHostAndContentTypeMiddleware(t *testing.T) {
	rt := &controlRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Host header checks (DNS-rebinding defence).
	for _, tc := range []struct {
		name string
		host string
		want int
	}{
		{"loopback ip", "127.0.0.1:8787", http.StatusOK},
		{"localhost", "localhost:8787", http.StatusOK},
		{"localhost uppercase", "LOCALHOST:8787", http.StatusOK},
		{"wrong port", "127.0.0.1:9999", http.StatusForbidden},
		{"missing port", "localhost", http.StatusForbidden},
		{"rebind domain", "attacker.example:8787", http.StatusForbidden},
		{"rebind suffix", "127.0.0.1.attacker.example:8787", http.StatusForbidden},
		{"lan ip", "192.168.1.50:8787", http.StatusForbidden},
	} {
		t.Run("host_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/status", nil)
			req.Host = tc.host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("Host %q -> %d, want %d (%s)", tc.host, w.Code, tc.want, w.Body.String())
			}
		})
	}

	// POST over localhost with matching Origin succeeds; mismatched Origin is rejected.
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8787/api/command", strings.NewReader(`{"line":".pos"}`))
	req.Host = "localhost:8787"
	req.Header.Set("Origin", "http://localhost:8787")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("localhost POST with charset: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost:8787/api/command", strings.NewReader(`{"line":".pos"}`))
	req.Host = "localhost:8787"
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("mismatched Origin should be 403, got %d", w.Code)
	}

	// Content-Type middleware on POSTs.
	for _, tc := range []struct {
		name        string
		contentType string
		want        int
	}{
		{"missing content-type", "", http.StatusUnsupportedMediaType},
		{"text plain", "text/plain", http.StatusUnsupportedMediaType},
		{"form urlencoded", "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
		{"application json", "application/json", http.StatusOK},
		{"application json with charset", "application/json; charset=utf-8", http.StatusOK},
	} {
		t.Run("ct_"+tc.name, func(t *testing.T) {
			before := len(rt.calls)
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/command", strings.NewReader(`{"line":".hud"}`))
			req.Header.Set("Origin", "http://127.0.0.1:8787")
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("Content-Type %q -> %d, want %d (%s)", tc.contentType, w.Code, tc.want, w.Body.String())
			}
			if tc.want != http.StatusOK && len(rt.calls) != before {
				t.Fatalf("rejected POST reached handler")
			}
		})
	}
}
