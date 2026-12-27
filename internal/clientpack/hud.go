package clientpack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"text/template"
)

// Where the info panel can sit and how large its text can be, the default first.
var (
	PanelSpots = []string{"left", "right", "top"}
	PanelSizes = []string{"normal", "small", "large"}
)

type panelSpot struct {
	Anchor, Align string
	X, Y          int
}

var panelSpots = map[string]panelSpot{
	"left":  {"left_middle", "left", 8, 0},
	"right": {"right_middle", "right", -8, 0},
	// Under the game's touch buttons and one boss bar.
	"top": {"top_middle", "center", 0, 28},
}

var panelScales = map[string]string{"small": "0.75", "normal": "1.0", "large": "1.5"}

// hudScreen fills in the changes to the game's HUD screen. The game merges them into its own file.
func hudScreen(o Options) ([]byte, error) {
	spot, okSpot := panelSpots[o.PanelSpot]
	scale, okSize := panelScales[o.PanelSize]
	if o.HUDPanel && (!okSpot || !okSize) {
		return nil, fmt.Errorf("info panel: no place %q or size %q", o.PanelSpot, o.PanelSize)
	}
	text, err := readFile("ui/hud_screen.json.tmpl")
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New("hud").Option("missingkey=error").Parse(string(text))
	if err != nil {
		return nil, fmt.Errorf("hud screen: %w", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, struct {
		Options
		panelSpot
		Scale, Key string
	}{o, spot, scale, PanelKey}); err != nil {
		return nil, fmt.Errorf("hud screen: %w", err)
	}
	if !json.Valid(out.Bytes()) { // a broken screen file could keep the game from joining
		return nil, fmt.Errorf("hud screen: not valid JSON")
	}
	return out.Bytes(), nil
}
