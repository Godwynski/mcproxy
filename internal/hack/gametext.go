package hack

import "strings"

// gameSymbols swaps symbols that Minecraft's pixel font lacks: a single one makes the game draw the whole
// line in a small plain font. "|" between letters looks like an "l" there, and "·" like a stray dash.
var gameSymbols = strings.NewReplacer(
	" | ", " | ", "|", "/",
	"·", "-",
	"⚠ ", "", "★ ", "", "★", "", "✦ ", "", "● ", "",
	"❤", "\ue10c", // the game's own heart picture
	"→", "->", "←", "<-",
)

// GameText returns text the way it reads best inside the game: in chat, menus and the line above the hotbar.
// The launcher's log keeps the original.
func GameText(text string) string { return gameSymbols.Replace(text) }
