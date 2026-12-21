package proxy

import (
	"mcproxy/internal/social"
	"sync"
	"time"
)

// FeedLine is one message the proxy showed the player in chat (command replies, module notices).
type FeedLine struct {
	Seq  uint64    `json:"seq"`
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

const feedCap = 300

// feed keeps the last feedCap proxy chat messages so the web UI can show command replies.
type feed struct {
	mu    sync.Mutex
	seq   uint64
	lines []FeedLine
}

func (f *feed) add(text string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.lines = append(f.lines, FeedLine{Seq: f.seq, Time: time.Now(), Text: social.StripFormatting(text)})
	if len(f.lines) > feedCap {
		f.lines = f.lines[len(f.lines)-feedCap:] // reslice; append copies only when capacity runs out
	}
}

// latest returns the newest feed sequence number.
func (f *feed) latest() uint64 {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seq
}

// since returns the lines with Seq > after, oldest first.
func (f *feed) since(after uint64) []FeedLine {
	if f == nil {
		return []FeedLine{}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []FeedLine{}
	for _, l := range f.lines {
		if l.Seq > after {
			out = append(out, l)
		}
	}
	return out
}
