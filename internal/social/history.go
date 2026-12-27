package social

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	dayLayout = "2006-01-02"
	// DefaultHistoryLimit and MaxHistoryLimit bound one page of past chat.
	DefaultHistoryLimit = 50
	MaxHistoryLimit     = 200
	// historyFileBytes is the most read from one day: past it (a file grown by hand) only the end is read.
	historyFileBytes = DefaultMaxLogBytes + 1<<20
	// historyScanBytes is the most one search reads before handing back a cursor to carry on from.
	historyScanBytes = 3 * DefaultMaxLogBytes
	historyLineRunes = 1000
)

// ErrBadHistoryQuery is returned for a day or cursor that is not one this package made.
var ErrBadHistoryQuery = errors.New("invalid day or position")

// ChatDay is one day that has a chat log.
type ChatDay struct {
	Date string `json:"date"`
	Size int64  `json:"size"`
}

// PastLine is one line read back from a chat log.
type PastLine struct {
	Date    string    `json:"date"`
	Time    time.Time `json:"time"` // zero when the line carries none
	Type    string    `json:"type,omitempty"`
	Muted   bool      `json:"muted,omitempty"`
	Sender  string    `json:"sender,omitempty"`
	Message string    `json:"message"`

	cursor string
}

// HistoryQuery asks for past lines, newest first.
type HistoryQuery struct {
	Text   string // every word must appear, in any order and case
	Day    string // YYYY-MM-DD; empty for all days
	Limit  int
	Before string // the Older value of the previous page
}

// HistoryPage is one page of results. Older is empty when there is nothing further back.
type HistoryPage struct {
	Lines []PastLine `json:"lines"`
	Older string     `json:"older,omitempty"`
}

// ChatDays lists the days with a chat log under dataDir, newest first.
func ChatDays(dataDir string) ([]ChatDay, error) {
	days := []ChatDay{}
	entries, err := os.ReadDir(chatDir(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return days, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		date, isLog := strings.CutSuffix(e.Name(), ".log")
		if !isLog || !validDay(date) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed since the listing
		}
		days = append(days, ChatDay{Date: date, Size: info.Size()})
	}
	slices.SortFunc(days, func(a, b ChatDay) int { return strings.Compare(b.Date, a.Date) })
	return days, nil
}

// SearchChat returns the newest lines that match q.
func SearchChat(dataDir string, q HistoryQuery) (HistoryPage, error) {
	page := HistoryPage{Lines: []PastLine{}}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	limit = min(limit, MaxHistoryLimit)
	if q.Day != "" && !validDay(q.Day) {
		return page, ErrBadHistoryQuery
	}
	var curDay string
	var curAt int64
	if q.Before != "" {
		day, at, ok := strings.Cut(q.Before, ":")
		n, err := strconv.ParseInt(at, 10, 64)
		if !ok || !validDay(day) || err != nil || n < 0 {
			return page, ErrBadHistoryQuery
		}
		curDay, curAt = day, n
	}
	days, err := ChatDays(dataDir)
	if err != nil {
		return page, err
	}
	words := strings.Fields(strings.ToLower(q.Text))
	var scanned int64
	for _, d := range days {
		if (q.Day != "" && d.Date != q.Day) || (curDay != "" && d.Date > curDay) || (d.Date == curDay && curAt == 0) {
			continue
		}
		if scanned >= historyScanBytes {
			// Stopped between days: carry on from the end of this one.
			page.Older = fmt.Sprintf("%s:%d", d.Date, int64(1)<<62)
			return page, nil
		}
		data, start, err := readDay(filepath.Join(chatDir(dataDir), d.Date+".log"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return page, err
		}
		scanned += int64(len(data))
		if d.Date == curDay {
			data = data[:max(0, min(int64(len(data)), curAt-start))]
		}
		for len(data) > 0 {
			data = bytes.TrimSuffix(data, []byte("\n"))
			at := bytes.LastIndexByte(data, '\n') + 1
			line, ok := parseLogLine(d.Date, data[at:])
			data = data[:at]
			if !ok || !matches(line, words) {
				continue
			}
			if len(page.Lines) == limit {
				// One more match exists, so the next page starts just after it.
				last := page.Lines[limit-1]
				page.Older = last.cursor
				return page, nil
			}
			line.cursor = fmt.Sprintf("%s:%d", d.Date, start+int64(at))
			page.Lines = append(page.Lines, line)
		}
	}
	return page, nil
}

func chatDir(dataDir string) string { return filepath.Join(dataDir, "logs", "chat") }

// validDay also keeps a day from naming any other file: only digits and dashes parse.
func validDay(s string) bool {
	_, err := time.Parse(dayLayout, s)
	return err == nil
}

// readDay returns the whole lines of a log, or of its last historyFileBytes, and where they start.
func readDay(path string) (data []byte, start int64, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	start = max(0, info.Size()-historyFileBytes)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, 0, err
	}
	data, err = io.ReadAll(io.LimitReader(f, historyFileBytes))
	if err != nil {
		return nil, 0, err
	}
	if start > 0 {
		cut := bytes.IndexByte(data, '\n') + 1
		if cut == 0 {
			cut = len(data)
		}
		data, start = data[cut:], start+int64(cut)
	}
	return data, start, nil
}

// parseLogLine reads a line written by FormatLogLine. Anything else is kept as a bare message.
func parseLogLine(date string, raw []byte) (PastLine, bool) {
	// A line far longer than any chat message is cut before it is worked on.
	s := strings.TrimSpace(strings.ToValidUTF8(string(raw[:min(len(raw), 8*historyLineRunes)]), ""))
	line := PastLine{Date: date}
	stamp, rest, _ := strings.Cut(s, " ")
	if t, err := time.Parse(time.RFC3339, stamp); err == nil {
		line.Time, s = t, rest
		if tag, after, ok := strings.Cut(s, "] "); ok && strings.HasPrefix(tag, "[") && tag != "[muted" {
			line.Type, s = tag[1:], after
		}
		if after, ok := strings.CutPrefix(s, "[muted] "); ok {
			line.Muted, s = true, after
		}
		if after, ok := strings.CutPrefix(s, "<"); ok {
			if name, msg, found := strings.Cut(after+" ", "> "); found {
				line.Sender, s = name, strings.TrimSpace(msg)
			}
		}
	}
	if n := 0; len(s) > historyLineRunes {
		for i := range s {
			if n == historyLineRunes {
				s = s[:i] + "…"
				break
			}
			n++
		}
	}
	line.Message = s
	return line, s != "" || line.Sender != ""
}

func matches(line PastLine, words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(line.Sender + " " + line.Message)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}
