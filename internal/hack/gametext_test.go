package hack

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestGameText(t *testing.T) {
	for in, want := range map[string]string{
		"Usage: .hud [on|off]":              "Usage: .hud [on/off]",
		".wp add <name> | .wp list":         ".wp add <name> | .wp list",
		"[auto|single|all] | [x|z]":         "[auto/single/all] | [x/z]",
		"§c⚠ LAVA ahead!":                   "§cLAVA ahead!",
		"§b★ [Friend] Ana§r joined":         "§b[Friend] Ana§r joined",
		"LOW HP: 6❤":                        "LOW HP: 6\ue10c",
		"Nether · X-ray on":                 "Nether - X-ray on",
		"(1 2 3 → 4 5 6)":                   "(1 2 3 -> 4 5 6)",
		"3×3, 90°, ±2 — waiting… “ok” it’s": "3×3, 90°, ±2 — waiting… “ok” it’s", // the font has these
		"": "",
	} {
		if got := GameText(in); got != want {
			t.Errorf("GameText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWarningsUseTheGameFont(t *testing.T) {
	ctx, w := &fakeCtx{}, testWorld()
	if err := w.ShowActionbar(ctx, ActionbarDanger, "§c⚠ LAVA ahead!", 20, 5); err != nil {
		t.Fatal(err)
	}
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || titles[0].Text != "§cLAVA ahead!" {
		t.Fatalf("action bar got %+v", titles)
	}
}

// The highlighted button is dark green, so colored or grey text on it can't be read.
func TestModuleMenusHaveReadableButtons(t *testing.T) {
	ctx := &fakeCtx{}
	m := NewManager(ctx, testWorld(), "", []Module{NewAutoSprint(), newMgrTestMod("slidermod", "SliderMod", CatMovement)})
	if err := m.SetEnabled("autosprint", true); err != nil {
		t.Fatal(err)
	}
	if err := m.OpenGUI(0); err != nil {
		t.Fatal(err)
	}
	form := func() (id uint32, title string, buttons []string) {
		reqs := sentTo[*packet.ModalFormRequest](ctx.toClient)
		last := reqs[len(reqs)-1]
		var f struct {
			Title   string
			Buttons []struct{ Text string }
		}
		if err := json.Unmarshal(last.FormData, &f); err != nil {
			t.Fatal(err)
		}
		for _, b := range f.Buttons {
			if strings.Contains(b.Text, "§") || GameText(b.Text) != b.Text {
				t.Errorf("button %q is hard to read in the game", b.Text)
			}
			buttons = append(buttons, b.Text)
		}
		return last.FormID, f.Title, buttons
	}
	press := func(id uint32, answer string) {
		t.Helper()
		if err := m.HandleForm(&packet.ModalFormResponse{FormID: id, ResponseData: protocol.Option([]byte(answer))}); err != nil {
			t.Fatal(err)
		}
	}

	id, title, buttons := form()
	if title != "Modules" || strings.Join(buttons, ",") != "Movement\n1 of 2 on,Turn all modules off" {
		t.Fatalf("group menu = %q %q", title, buttons)
	}
	press(id, "0")
	id, title, buttons = form()
	if title != "Movement" || strings.Join(buttons, ",") != "AutoSprint\nOn,SliderMod\nOff,Back" {
		t.Fatalf("module menu = %q %q", title, buttons)
	}
	press(id, "2")
	id, title, _ = form()
	if title != "Modules" {
		t.Fatalf("Back opened %q", title)
	}
	press(id, "1")
	if m.modules[0].Enabled() {
		t.Fatal("Turn all modules off left one on")
	}
}
