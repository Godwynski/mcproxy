// Package auth persists the Microsoft Live token so the user signs in once.
package auth

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	gtauth "github.com/sandertv/gophertunnel/minecraft/auth"
	"golang.org/x/oauth2"
)

// TokenSource returns a source that starts the device-code sign-in (printed to w)
// when path holds no token, refreshes when needed, and writes every new token back to path.
func TokenSource(path string, w io.Writer) (oauth2.TokenSource, error) {
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("token cache %s must be a regular file", path)
		}
		if err := protectTokenFile(path); err != nil {
			return nil, fmt.Errorf("protect token cache: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("stat token cache: %w", err)
	}
	tok, err := Load(path)
	if err != nil {
		return nil, err
	}
	var last string
	if tok != nil {
		last = tok.AccessToken
	}
	return &cachingSource{src: gtauth.RefreshTokenSourceWriter(tok, w), path: path, last: last}, nil
}

// Load returns the cached token, or nil if path does not exist yet.
func Load(path string) (*oauth2.Token, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read token cache: %w", err)
	}
	var tok oauth2.Token
	if err := json.Unmarshal(data, &tok); err != nil {
		return nil, fmt.Errorf("token cache %s is corrupt (delete it to sign in again): %w", path, err)
	}
	return &tok, nil
}

// Save writes tok to path, readable by the current user only. It writes a temp
// file and renames it so a crash mid-write can't leave a half-written cache.
func Save(path string, tok *oauth2.Token) error {
	data, err := json.Marshal(tok)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create token cache dir: %w", err)
		}
	}
	tmp := path + ".tmp-" + rand.Text()
	f, err := createTokenFile(tmp)
	if err != nil {
		return fmt.Errorf("create token cache: %w", err)
	}
	defer os.Remove(tmp)
	_, writeErr := f.Write(data)
	syncErr := f.Sync() // without it a power cut can leave a renamed but empty cache, which blocks startup
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write token cache: %w", err)
	}
	if err := renameRetry(tmp, path); err != nil {
		return fmt.Errorf("write token cache: %w", err)
	}
	return nil
}

// renameRetry retries for up to about a quarter second: on Windows, antivirus or the search indexer
// can hold either file open for a moment, which makes a rename fail that would otherwise succeed.
func renameRetry(from, to string) error {
	var err error
	for i := range 10 {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
	}
	return err
}

type cachingSource struct {
	src  oauth2.TokenSource
	path string
	mu   sync.Mutex
	last string // access token last written to path
}

func (c *cachingSource) Token() (*oauth2.Token, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tok, err := c.src.Token()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken != c.last {
		if err := Save(c.path, tok); err != nil {
			return nil, err
		}
		c.last = tok.AccessToken
	}
	return tok, nil
}
