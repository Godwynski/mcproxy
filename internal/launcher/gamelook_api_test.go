package launcher

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcproxy/internal/clientpack"
)

type lookRuntime struct {
	fixtureRuntime
	data []byte
	err  error
}

func (r *lookRuntime) GameLookFile() ([]byte, error) { return r.data, r.err }

func TestGameLookPackDownload(t *testing.T) {
	get := func(rt RuntimeProvider) *httptest.ResponseRecorder {
		t.Helper()
		h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/gamelook/pack", nil))
		return w
	}

	real, err := clientpack.File(clientpack.Options{ClearGlass: true})
	if err != nil {
		t.Fatal(err)
	}
	w := get(&lookRuntime{data: real})
	if w.Code != http.StatusOK || w.Body.String() != string(real) {
		t.Fatalf("status %d, %d bytes, want the pack's %d", w.Code, w.Body.Len(), len(real))
	}
	if h := w.Header().Get("Content-Disposition"); !strings.Contains(h, "mcproxy-game-look.mcpack") {
		t.Fatalf("Content-Disposition = %q", h)
	}

	for _, c := range []struct {
		rt   RuntimeProvider
		code int
		says string
	}{
		{&lookRuntime{err: clientpack.ErrNothingChosen}, http.StatusConflict, "Turn on something"},
		{&lookRuntime{err: errors.New("no ink")}, http.StatusInternalServerError, "no ink"},
		{&fixtureRuntime{}, http.StatusServiceUnavailable, "running proxy"},
	} {
		if w := get(c.rt); w.Code != c.code || !strings.Contains(w.Body.String(), c.says) || w.Header().Get("Content-Disposition") != "" {
			t.Errorf("status %d %s, want %d with %q and no file", w.Code, w.Body, c.code, c.says)
		}
	}
}
