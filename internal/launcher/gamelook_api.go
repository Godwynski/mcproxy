package launcher

import (
	"errors"
	"net/http"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/proxy"
)

type gameLookProvider interface {
	GameLookFile() ([]byte, error)
}

var _ gameLookProvider = (*proxy.Proxy)(nil)

// gameLookPack sends the chosen Game Look as an .mcpack file, to install in a game that does not join
// through the proxy.
func (h *handler) gameLookPack(w http.ResponseWriter, _ *http.Request) {
	p, ok := h.runtime.(gameLookProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "The pack needs the running proxy.")
		return
	}
	data, err := p.GameLookFile()
	switch {
	case errors.Is(err, clientpack.ErrNothingChosen):
		fail(w, http.StatusConflict, "Turn on something under View or Sounds first. The info panel only works through the proxy.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The pack could not be made: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="mcproxy-game-look.mcpack"`)
	_, _ = w.Write(data)
}
