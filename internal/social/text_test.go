package social

import "testing"

func TestReadableText(t *testing.T) {
	for _, tc := range []struct {
		name, msg string
		params    []string
		want      string
	}{
		{"plain chat", "hello there", nil, "hello there"},
		{"chat that looks like JSON", `{"a":1}`, nil, `{"a":1}`},
		{"broken JSON", `{"rawtext":[`, nil, `{"rawtext":[`},
		{"file name in chat", "world.zip", nil, "world.zip"},
		{"percent in chat", "50% done", nil, "50% done"},
		{"join with colour and key mark", "§e%multiplayer.player.joined", []string{"Alex"}, "Alex joined the game"},
		{"known key without parameters", "multiplayer.serverPerformanceWarning", nil, "The server is running slowly"},
		{"death by a mob", "death.attack.mob", []string{"Alex", "%entity.zombie.name"}, "Alex was slain by zombie"},
		{"death with a weapon", "death.attack.mob.item", []string{"Alex", "%entity.zombie.name", "Axe"}, "Alex was slain by zombie: Axe"},
		{"unlisted death", "death.attack.sweetBerry", []string{"Alex"}, "Alex died: sweet berry"},
		{"unlisted death with a killer", "death.attack.maceSmash.player", []string{"Alex", "Steve"}, "Alex died: mace smash by Steve"},
		{"death key without a name", "%death.attack.sweetBerry", nil, "Death attack sweet berry"},
		{"sleeping", "%chat.type.sleeping", []string{"Alex", "2"}, "Alex is in bed, 2 more needed to skip the night"},
		{"teleport", "commands.tp.successVictim", []string{"1, 2, 3"}, "You were teleported to 1, 2, 3"},
		{"given item", "commands.give.successRecipient", []string{"Cobblestone", "64"}, "You got Cobblestone × 64"},
		{"game mode", "gameMode.changed", []string{"%createWorldScreen.gameMode.survival"}, "Your game mode is now survival"},
		{"bed", "tile.bed.notSafe", nil, "You can't sleep: monsters are nearby"},
		{"too few parameters", "death.attack.mob", []string{"Alex"}, "Alex was slain by"},
		{"unknown key", "commands.kill.successAll", []string{"Alex", "1 2 3"}, "Commands kill success all: Alex, 1 2 3"},
		{"rawtext", `{"rawtext":[{"text":"Day "},{"text":"12"}]}`, nil, "Day 12"},
		{"rawtext translate with list", `{"rawtext":[{"translate":"multiplayer.player.left","with":["Alex"]}]}`, nil, "Alex left the game"},
		{"rawtext translate with rawtext", `{"rawtext":[{"translate":"%%s has %%s","with":{"rawtext":[{"text":"Alex"},{"text":"3"}]}}]}`, nil, "Alex has 3"},
		{"rawtext numbered places", `{"rawtext":[{"translate":"%%2 beat %%1","with":["Alex","Steve"]}]}`, nil, "Steve beat Alex"},
		{"rawtext plain text in translate", `{"rawtext":[{"translate":"Welcome, %s!","with":["Alex"]}]}`, nil, "Welcome, Alex!"},
		{"empty rawtext", `{"rawtext":[]}`, nil, ""},
	} {
		if got := ReadableText(tc.msg, tc.params); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
