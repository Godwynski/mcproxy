package proxy

import (
	"log/slog"

	"github.com/sandertv/gophertunnel/minecraft"

	"mcproxy/internal/clientpack"
)

// clientGameData is what the game is told about the world: the server's words, plus the see-through blocks when
// the game took their pictures. A server they do not fit gets its world passed on unchanged.
func clientGameData(log *slog.Logger, conn *minecraft.Conn, gd minecraft.GameData) minecraft.GameData {
	if !clientpack.OptionsOf(conn.ResourcePacks()).Ghosts {
		return gd
	}
	out, err := clientpack.AddGhosts(gd)
	if err != nil {
		log.Warn("see-through building preview is off", "reason", err)
	}
	return out
}
