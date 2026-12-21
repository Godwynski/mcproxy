package auth

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func validToken(access string) *oauth2.Token {
	return &oauth2.Token{AccessToken: access, RefreshToken: "refresh-" + access, TokenType: "bearer", Expiry: time.Now().Add(time.Hour).Round(time.Second)}
}

func TestLoadMissingIsNil(t *testing.T) {
	tok, err := Load(filepath.Join(t.TempDir(), "token.json"))
	if err != nil || tok != nil {
		t.Fatalf("got %v, %v; want nil, nil", tok, err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nested", "token.json")
	want := validToken("a")
	if err := Save(p, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken || !got.Expiry.Equal(want.Expiry) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if _, err := os.Stat(p + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp file left behind: %v", err)
	}
}

func TestLoadCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	os.WriteFile(p, []byte("{not json"), 0o600)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "delete it to sign in again") {
		t.Fatalf("want corrupt-cache error, got %v", err)
	}
	if _, err := TokenSource(p, &bytes.Buffer{}); err == nil {
		t.Fatal("TokenSource accepted a corrupt cache")
	}
}

func TestTokenSourceRejectsDirectories(t *testing.T) {
	path := t.TempDir()
	if _, err := TokenSource(path, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "must be a regular file") {
		t.Fatalf("want a regular-file error, got %v", err)
	}
}

// A cached, unexpired token must be used as-is: no device-code prompt, no network.
func TestTokenSourceUsesCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	if err := Save(p, validToken("cached")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	src, err := TokenSource(p, &out)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "cached" {
		t.Fatalf("got access token %q, want cached", tok.AccessToken)
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected sign-in prompt: %q", out.String())
	}
}

type seqSource struct {
	toks []*oauth2.Token
	err  error
}

func (s *seqSource) Token() (*oauth2.Token, error) {
	if s.err != nil {
		return nil, s.err
	}
	t := s.toks[0]
	if len(s.toks) > 1 {
		s.toks = s.toks[1:]
	}
	return t, nil
}

func TestCachingSourceWritesOnlyNewTokens(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	inner := &seqSource{toks: []*oauth2.Token{validToken("a"), validToken("a"), validToken("b")}}
	c := &cachingSource{src: inner, path: p}

	if _, err := c.Token(); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(p); got == nil || got.AccessToken != "a" {
		t.Fatalf("first token not saved: %+v", got)
	}

	os.Remove(p)
	if _, err := c.Token(); err != nil { // same token again: no write
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unchanged token was rewritten")
	}

	if _, err := c.Token(); err != nil { // refreshed token: written
		t.Fatal(err)
	}
	if got, _ := Load(p); got == nil || got.AccessToken != "b" {
		t.Fatalf("refreshed token not saved: %+v", got)
	}
}

func TestCachingSourcePropagatesErrors(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	boom := errors.New("sign-in cancelled")
	c := &cachingSource{src: &seqSource{err: boom}, path: p}
	if _, err := c.Token(); !errors.Is(err, boom) {
		t.Fatalf("got %v, want %v", err, boom)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cache written despite error")
	}
}

func TestCachingSourceSaveFailure(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "token.json")
	os.Mkdir(p, 0o700) // a directory where the file should go makes the rename fail
	c := &cachingSource{src: &seqSource{toks: []*oauth2.Token{validToken("a")}}, path: p}
	if _, err := c.Token(); err == nil {
		t.Fatal("want save error, got nil")
	}
}

func TestRenameRetryMovesFile(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "from.tmp")
	to := filepath.Join(dir, "to.json")
	if err := os.WriteFile(from, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renameRetry(from, to); err != nil {
		t.Fatalf("renameRetry failed: %v", err)
	}
	got, err := os.ReadFile(to)
	if err != nil || string(got) != "ok" {
		t.Fatalf("got %q, %v; want ok, nil", string(got), err)
	}
	if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after rename: %v", err)
	}
}

func TestTokenSourceInitializesLastFromCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	if err := Save(p, validToken("cached")); err != nil {
		t.Fatal(err)
	}
	src, err := TokenSource(p, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	tok, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "cached" {
		t.Fatalf("got access token %q, want cached", tok.AccessToken)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unchanged cached token was rewritten to %s (last not initialized)", p)
	}
}

type racingRefreshSource struct {
	seq      atomic.Int64
	inFlight atomic.Int64
	maxSeen  atomic.Int64
}

func (s *racingRefreshSource) Token() (*oauth2.Token, error) {
	cur := s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	for {
		prev := s.maxSeen.Load()
		if cur <= prev || s.maxSeen.CompareAndSwap(prev, cur) {
			break
		}
	}
	n := s.seq.Add(1)
	if n == 1 {
		time.Sleep(25 * time.Millisecond)
	} else {
		time.Sleep(2 * time.Millisecond)
	}
	return validToken(fmt.Sprintf("tok-%d", n)), nil
}

func TestCachingSourceSerializesConcurrentRefreshes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	inner := &racingRefreshSource{}
	c := &cachingSource{src: inner, path: p}

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := c.Token(); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Token() failed: %v", err)
	}
	if got := inner.maxSeen.Load(); got != 1 {
		t.Fatalf("max concurrent src.Token() calls = %d, want 1", got)
	}
	saved, err := Load(p)
	if err != nil || saved == nil {
		t.Fatalf("Load(%s) = %v, %v", p, saved, err)
	}
	want := fmt.Sprintf("tok-%d", callers)
	if saved.AccessToken != want {
		t.Fatalf("saved token = %q, want latest %q", saved.AccessToken, want)
	}
}
