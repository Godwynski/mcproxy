package social

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// translations holds the game texts that show up in everyday chat. The game sends only the key;
// anything not listed here falls back to the words of the key.
var translations = map[string]string{
	"multiplayer.player.joined":            "%s joined the game",
	"multiplayer.player.left":              "%s left the game",
	"multiplayer.player.joined.realms":     "%s joined the Realm",
	"multiplayer.player.left.realms":       "%s left the Realm",
	"multiplayer.serverPerformanceWarning": "The server is running slowly",
	"chat.type.sleeping":                   "%s is in bed, %s more needed to skip the night",
	"tile.bed.noSleep":                     "You can sleep only at night or in a thunderstorm",
	"tile.bed.notSafe":                     "You can't sleep: monsters are nearby",
	"tile.bed.notValid":                    "Your bed is missing or blocked",
	"tile.bed.occupied":                    "Someone is in this bed",
	"tile.bed.respawnSet":                  "You will respawn at this bed",
	"tile.bed.tooFar":                      "The bed is too far away",
	"gameMode.changed":                     "Your game mode is now %s",
	"createWorldScreen.gameMode.adventure": "adventure",
	"createWorldScreen.gameMode.creative":  "creative",
	"createWorldScreen.gameMode.spectator": "spectator",
	"createWorldScreen.gameMode.survival":  "survival",
	"commands.tp.successVictim":            "You were teleported to %s",
	"commands.give.successRecipient":       "You got %1$s × %2$s",
	"commands.time.set":                    "The time is now %s",
	"commands.weather.clear":               "The weather is clearing",
	"commands.weather.rain":                "It starts to rain",
	"commands.weather.thunder":             "A thunderstorm starts",
	"chat.type.achievement":                "%1$s earned %2$s",
	"death.attack.anvil":                   "%1$s was squashed by a falling anvil",
	"death.attack.arrow":                   "%1$s was shot by %2$s",
	"death.attack.cactus":                  "%1$s was pricked to death",
	"death.attack.drown":                   "%1$s drowned",
	"death.attack.explosion":               "%1$s blew up",
	"death.attack.explosion.player":        "%1$s was blown up by %2$s",
	"death.attack.fall":                    "%1$s hit the ground too hard",
	"death.attack.flyIntoWall":             "%1$s experienced kinetic energy",
	"death.attack.freeze":                  "%1$s froze to death",
	"death.attack.generic":                 "%1$s died",
	"death.attack.inFire":                  "%1$s went up in flames",
	"death.attack.inWall":                  "%1$s suffocated in a wall",
	"death.attack.lava":                    "%1$s tried to swim in lava",
	"death.attack.magic":                   "%1$s was killed by magic",
	"death.attack.mob":                     "%1$s was slain by %2$s",
	"death.attack.onFire":                  "%1$s burned to death",
	"death.attack.outOfWorld":              "%1$s fell out of the world",
	"death.attack.player":                  "%1$s was slain by %2$s",
	"death.attack.starve":                  "%1$s starved to death",
	"death.attack.trident":                 "%1$s was impaled to death by %2$s",
	"death.attack.wither":                  "%1$s withered away",
	"death.fell.accident.generic":          "%1$s fell from a high place",
}

var (
	translationKey = regexp.MustCompile(`^%?[A-Za-z]\w*(\.\w+)+$`)
	placeholder    = regexp.MustCompile(`%%?(?:(\d)\$)?[sd]|%%(\d)`) // %s, %1$s and rawtext's %%s, %%1
)

type rawComponent struct {
	Text      string          `json:"text"`
	Translate string          `json:"translate"`
	With      json.RawMessage `json:"with"`
	Rawtext   []rawComponent  `json:"rawtext"`
}

// ReadableText turns what the server sends into what the player reads: {"rawtext":[...]} messages
// become plain text, and translation keys become their sentence. Other text comes back as it is.
func ReadableText(msg string, params []string) string {
	if strings.HasPrefix(strings.TrimSpace(msg), "{") {
		var c rawComponent
		if json.Unmarshal([]byte(msg), &c) == nil && c.Rawtext != nil {
			return joinRaw(c.Rawtext)
		}
	}
	if key := strings.TrimSpace(StripFormatting(msg)); translationKey.MatchString(key) && (len(params) > 0 || key[0] == '%' || translations[key] != "") {
		return translate(key, params)
	}
	if len(params) > 0 {
		return fillIn(msg, params)
	}
	return msg
}

func joinRaw(parts []rawComponent) string {
	var b strings.Builder
	for _, c := range parts {
		switch {
		case c.Translate != "":
			b.WriteString(translate(c.Translate, rawParams(c.With)))
		case c.Rawtext != nil:
			b.WriteString(joinRaw(c.Rawtext))
		default:
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// rawParams reads "with", which is a list of strings or another {"rawtext":[...]}.
func rawParams(with json.RawMessage) []string {
	var list []string
	if json.Unmarshal(with, &list) == nil {
		return list
	}
	var nested rawComponent
	if json.Unmarshal(with, &nested) != nil {
		return nil
	}
	for _, c := range nested.Rawtext {
		list = append(list, joinRaw([]rawComponent{c}))
	}
	return list
}

func translate(key string, params []string) string {
	bare := strings.TrimPrefix(key, "%")
	if text := translations[bare]; text != "" {
		return fillIn(text, params)
	}
	if !translationKey.MatchString(key) {
		return fillIn(key, params) // plain text sent through "translate"
	}
	if text := deathText(bare, len(params)); text != "" {
		return fillIn(text, params)
	}
	return fillIn(keyWords(bare), params)
}

// deathText words the deaths that translations leaves out: "death.attack.mob.item" reads as
// "death.attack.mob", and an unlisted cause is named after its key. Empty when key is no death.
func deathText(key string, params int) string {
	if !strings.HasPrefix(key, "death.") || params == 0 {
		return ""
	}
	base := strings.TrimSuffix(strings.TrimSuffix(key, ".item"), ".player")
	if text := translations[base]; text != "" {
		return text
	}
	text := "%1$s died: " + strings.ToLower(keyWords(base[strings.LastIndexByte(base, '.')+1:]))
	if params > 1 {
		text += " by %2$s"
	}
	return text
}

// fillIn puts params into %s and %1$s, and lists the ones that have no place in the text.
func fillIn(text string, params []string) string {
	used := make([]bool, len(params))
	next := 0
	out := placeholder.ReplaceAllStringFunc(text, func(m string) string {
		i := next
		if g := placeholder.FindStringSubmatch(m); g[1]+g[2] != "" {
			i, _ = strconv.Atoi(g[1] + g[2])
			i--
		} else {
			next++
		}
		if i < 0 || i >= len(params) {
			return ""
		}
		used[i] = true
		return readableParam(params[i])
	})
	var rest []string
	for i, p := range params {
		if !used[i] && p != "" {
			rest = append(rest, readableParam(p))
		}
	}
	if len(rest) > 0 {
		out += ": " + strings.Join(rest, ", ")
	}
	return strings.TrimSpace(out)
}

// readableParam reads a parameter that is a key itself: "%entity.zombie.name" is "zombie".
func readableParam(p string) string {
	if !strings.HasPrefix(p, "%") || !translationKey.MatchString(p) {
		return p
	}
	if text := translations[p[1:]]; text != "" {
		return text
	}
	key := strings.TrimSuffix(p[1:], ".name")
	if _, name, ok := strings.Cut(key, "."); ok {
		key = name
	}
	return strings.ToLower(keyWords(key))
}

// keyWords spells a key as words: "commands.kill.successful" is "Commands kill successful".
func keyWords(key string) string {
	var b strings.Builder
	for i, r := range key {
		switch {
		case i == 0:
			b.WriteRune(unicode.ToUpper(r))
		case r == '.' || r == '_':
			b.WriteByte(' ')
		case unicode.IsUpper(r):
			b.WriteByte(' ')
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
