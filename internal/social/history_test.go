package social

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDay(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(chatDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chatDir(dir), name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func messages(p HistoryPage) string {
	var out []string
	for _, l := range p.Lines {
		out = append(out, l.Message)
	}
	return strings.Join(out, "|")
}

func search(t *testing.T, dir string, q HistoryQuery) HistoryPage {
	t.Helper()
	p, err := SearchChat(dir, q)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSearchChatReadsWhatTheLoggerWrote(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	log := NewDailyLogger(dir, 0, func() time.Time { return at })
	for _, e := range []ChatEntry{
		{Time: at, Type: "chat", Sender: "Ana", Message: "Meet at the Nether portal"},
		{Time: at, Type: "system", Message: "Ana joined the game"},
		{Time: at, Type: "chat", Muted: true, Sender: "Bo", Message: "portal [muted] talk"},
	} {
		if err := log.Write(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	p := search(t, dir, HistoryQuery{})
	if len(p.Lines) != 3 || p.Older != "" {
		t.Fatalf("page=%+v", p)
	}
	got := p.Lines[0]
	if !got.Muted || got.Sender != "Bo" || got.Type != "chat" || got.Message != "portal [muted] talk" || !got.Time.Equal(at) || got.Date != "2026-01-02" {
		t.Fatalf("newest=%+v", got)
	}
	if sys := p.Lines[1]; sys.Sender != "" || sys.Type != "system" || sys.Muted {
		t.Fatalf("system=%+v", sys)
	}
	// Words match in any order and case, across the sender and the message.
	if m := messages(search(t, dir, HistoryQuery{Text: "PORTAL ana"})); m != "Meet at the Nether portal" {
		t.Fatalf("got %q", m)
	}
	if m := messages(search(t, dir, HistoryQuery{Text: "portal zebra"})); m != "" {
		t.Fatalf("got %q", m)
	}
	// The stamp and type are not searched.
	if m := messages(search(t, dir, HistoryQuery{Text: "2026"})); m != "" {
		t.Fatalf("got %q", m)
	}
}

func TestSearchChatPagesNewestFirstAcrossDays(t *testing.T) {
	dir := t.TempDir()
	for day := 1; day <= 2; day++ {
		var b strings.Builder
		for i := 1; i <= 3; i++ {
			fmt.Fprintf(&b, "2026-02-0%dT10:00:0%dZ [chat] <A> d%dm%d\n", day, i, day, i)
		}
		writeDay(t, dir, fmt.Sprintf("2026-02-0%d.log", day), b.String())
	}
	var all []string
	q := HistoryQuery{Limit: 2}
	for range 5 {
		p := search(t, dir, q)
		all = append(all, messages(p))
		if p.Older == "" {
			break
		}
		q.Before = p.Older
	}
	if got := strings.Join(all, " / "); got != "d2m3|d2m2 / d2m1|d1m3 / d1m2|d1m1" {
		t.Fatalf("pages: %s", got)
	}
	if m := messages(search(t, dir, HistoryQuery{Day: "2026-02-01"})); m != "d1m3|d1m2|d1m1" {
		t.Fatalf("one day: %q", m)
	}
	// Lines added after a page was read do not shift the next one.
	first := search(t, dir, HistoryQuery{Limit: 2})
	f, _ := os.OpenFile(filepath.Join(chatDir(dir), "2026-02-02.log"), os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprint(f, "2026-02-02T11:00:00Z [chat] <A> late\n")
	f.Close()
	if m := messages(search(t, dir, HistoryQuery{Limit: 2, Before: first.Older})); m != "d2m1|d1m3" {
		t.Fatalf("after append: %q", m)
	}
}

func TestSearchChatLimits(t *testing.T) {
	dir := t.TempDir()
	writeDay(t, dir, "2026-03-01.log", strings.Repeat("2026-03-01T10:00:00Z [chat] x\n", MaxHistoryLimit+5))
	for limit, want := range map[int]int{0: DefaultHistoryLimit, -1: DefaultHistoryLimit, 1: 1, 100000: MaxHistoryLimit} {
		if p := search(t, dir, HistoryQuery{Limit: limit}); len(p.Lines) != want || p.Older == "" {
			t.Errorf("limit %d: %d lines, older %q", limit, len(p.Lines), p.Older)
		}
	}
}

func TestSearchChatStopsAfterEnoughReadingAndCarriesOn(t *testing.T) {
	dir := t.TempDir()
	filler := strings.Repeat("2026-04-01T10:00:00Z [chat] "+strings.Repeat("x", 4000)+"\n", int(DefaultMaxLogBytes)/4030)
	for _, day := range []string{"05", "04", "03"} {
		writeDay(t, dir, "2026-04-"+day+".log", filler)
	}
	writeDay(t, dir, "2026-04-02.log", filler)
	writeDay(t, dir, "2026-04-01.log", "2026-04-01T10:00:00Z [chat] needle\n")
	q := HistoryQuery{Text: "needle"}
	first := search(t, dir, q)
	if len(first.Lines) != 0 || first.Older == "" {
		t.Fatalf("first: %d lines, older %q", len(first.Lines), first.Older)
	}
	q.Before = first.Older
	if m := messages(search(t, dir, q)); m != "needle" {
		t.Fatalf("second: %q", m)
	}
}

func TestSearchChatSurvivesOddFiles(t *testing.T) {
	dir := t.TempDir()
	writeDay(t, dir, "2026-05-01.log", "hand written\r\n\n2026-05-01T10:00:00Z [chat] <A> \n\xff\xfebad bytes\n"+strings.Repeat("é", 5000)+"\nno newline")
	writeDay(t, dir, "notes.log", "secret\n")
	writeDay(t, dir, "2026-13-40.log", "secret\n")
	if err := os.Mkdir(filepath.Join(chatDir(dir), "2026-05-02.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	days, err := ChatDays(dir)
	if err != nil || len(days) != 1 || days[0].Date != "2026-05-01" || days[0].Size == 0 {
		t.Fatalf("days=%+v err=%v", days, err)
	}
	p := search(t, dir, HistoryQuery{})
	if len(p.Lines) != 5 {
		t.Fatalf("lines: %q", messages(p))
	}
	if p.Lines[0].Message != "no newline" || !p.Lines[0].Time.IsZero() {
		t.Fatalf("last line: %+v", p.Lines[0])
	}
	if long := []rune(p.Lines[1].Message); len(long) != historyLineRunes+1 {
		t.Fatalf("long line kept %d runes", len(long))
	}
	if p.Lines[2].Message != "bad bytes" || p.Lines[3].Sender != "A" || p.Lines[4].Message != "hand written" {
		t.Fatalf("lines: %+v", p.Lines)
	}
}

func TestSearchChatReadsOnlyTheEndOfAnOversizedDay(t *testing.T) {
	dir := t.TempDir()
	writeDay(t, dir, "2026-06-01.log", "needle at the start\n"+strings.Repeat(strings.Repeat("y", 1023)+"\n", int(historyFileBytes/1024)+1)+"needle at the end\n")
	if m := messages(search(t, dir, HistoryQuery{Text: "needle"})); m != "needle at the end" {
		t.Fatalf("got %q", m)
	}
}

func TestSearchChatRefusesPathTricksAndBadCursors(t *testing.T) {
	dir := t.TempDir()
	writeDay(t, dir, "2026-07-01.log", "x\n")
	for _, q := range []HistoryQuery{
		{Day: "../2026-07-01"}, {Day: "..\\..\\config"}, {Day: "2026-07-01/.."},
		{Before: "2026-07-01"}, {Before: "../x:1"}, {Before: "2026-07-01:-1"}, {Before: "2026-07-01:abc"},
	} {
		if _, err := SearchChat(dir, q); !errors.Is(err, ErrBadHistoryQuery) {
			t.Errorf("%+v: err=%v", q, err)
		}
	}
	if p := search(t, t.TempDir(), HistoryQuery{}); len(p.Lines) != 0 || p.Older != "" {
		t.Fatalf("no logs yet: %+v", p)
	}
}
