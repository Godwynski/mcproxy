package clientpack

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What our screen file relies on in the game's own ui/hud_screen.json, read in Mojang's samples for 1.26.70.3:
// which elements exist, and what may be changed in them. hud_title_text has no bindings of its own there, so
// ours take nothing away.
var gameHUD = map[string][]string{
	"root_panel":        {"modifications"},
	"hud_title_text":    {"$mcproxy_key", "bindings"},
	"vignette_renderer": {"visible"},
}

var (
	anchors   = []string{"top_left", "top_middle", "top_right", "left_middle", "center", "right_middle", "bottom_left", "bottom_middle", "bottom_right"}
	variable  = regexp.MustCompile(`\$\w+`)
	hudGlobal = "#hud_title_text_string"
)

// checkHUD reports everything in a screen file that the game could trip over.
func checkHUD(raw []byte) []string {
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	var ui map[string]any
	if err := json.Unmarshal(raw, &ui); err != nil {
		return []string{err.Error()}
	}
	if ui["namespace"] != "hud" {
		bad("namespace is %v", ui["namespace"])
	}
	var control func(path string, c map[string]any, vars []string, siblings []string)
	control = func(path string, c map[string]any, vars, siblings []string) {
		vars = slices.Clone(vars)
		for k := range c {
			if strings.HasPrefix(k, "$") {
				vars = append(vars, k)
			}
		}
		for _, k := range []string{"anchor_from", "anchor_to"} {
			if v, ok := c[k]; ok && !slices.Contains(anchors, fmt.Sprint(v)) {
				bad("%s: %s is %v", path, k, v)
			}
		}
		var children []string
		kids, _ := c["controls"].([]any)
		for _, kid := range kids {
			for name := range kid.(map[string]any) {
				children = append(children, name)
			}
		}
		bindings, _ := c["bindings"].([]any)
		for i, b := range bindings {
			b, at := b.(map[string]any), fmt.Sprintf("%s: binding %d", path, i)
			if b["binding_type"] != "view" {
				if b["binding_name"] != hudGlobal {
					bad("%s reads %v, which the game's HUD does not offer", at, b["binding_name"])
				}
				continue
			}
			source, _ := b["source_property_name"].(string)
			target, _ := b["target_property_name"].(string)
			if source == "" || !strings.HasPrefix(target, "#") {
				bad("%s needs a source and a target", at)
			}
			if strings.Count(source, "(") != strings.Count(source, ")") || strings.Count(source, "'")%2 != 0 {
				bad("%s has open brackets or quotes: %s", at, source)
			}
			for _, v := range variable.FindAllString(source, -1) {
				if !slices.Contains(vars, v) {
					bad("%s uses %s, which nothing sets", at, v)
				}
			}
			if from, ok := b["source_control_name"].(string); ok {
				near := children
				if b["resolve_sibling_scope"] == true {
					near = siblings
				}
				if !slices.Contains(near, from) {
					bad("%s looks for %s, which is not there", at, from)
				}
			}
		}
		for _, kid := range kids {
			for name, body := range kid.(map[string]any) {
				control(path+"/"+name, body.(map[string]any), vars, children)
			}
		}
	}
	for name, body := range ui {
		if name == "namespace" {
			continue
		}
		c, ok := body.(map[string]any)
		if !ok {
			bad("%s is not an element", name)
			continue
		}
		allowed, theirs := gameHUD[name]
		if !theirs && !strings.HasPrefix(name, "mcproxy_") {
			bad("%s is neither ours nor in the game's HUD", name)
		}
		for k := range c {
			if theirs && !slices.Contains(allowed, k) {
				bad("%s: changes %s of the game's own element", name, k)
			}
		}
		control(name, c, nil, nil)
		mods, _ := c["modifications"].([]any)
		for _, m := range mods {
			m := m.(map[string]any)
			if m["array_name"] != "controls" || m["operation"] != "insert_back" {
				bad("%s: %v on %v could take something of the game away", name, m["operation"], m["array_name"])
			}
			added, _ := m["value"].([]any)
			for _, v := range added {
				for full := range v.(map[string]any) {
					_, base, _ := strings.Cut(full, "@hud.")
					if _, ok := ui[base]; !ok {
						bad("%s: inserts %s, which the file does not define", name, full)
					}
				}
			}
		}
	}
	return problems
}

func TestHUDScreenFitsTheGame(t *testing.T) {
	check := func(o Options) map[string]map[string]any {
		t.Helper()
		raw := unpack(t, o)["ui/hud_screen.json"]
		if problems := checkHUD(raw); len(problems) > 0 {
			t.Fatalf("%+v:\n%s", o, strings.Join(problems, "\n"))
		}
		var all map[string]any
		_ = json.Unmarshal(raw, &all)
		ui := map[string]map[string]any{}
		for name, body := range all {
			if m, ok := body.(map[string]any); ok {
				ui[name] = m
			}
		}
		return ui
	}

	for spot, want := range map[string][2]string{"left": {"left_middle", "left"}, "right": {"right_middle", "right"}, "top": {"top_middle", "center"}} {
		for size, scale := range map[string]float64{"small": 0.75, "normal": 1, "large": 1.5} {
			for _, dark := range []bool{false, true} {
				ui := check(Options{HUDPanel: true, PanelSpot: spot, PanelSize: size, NoVignette: dark})
				p := ui["mcproxy_panel"]
				if p["anchor_from"] != want[0] || p["anchor_to"] != want[0] || p["text_alignment"] != want[1] || p["font_scale_factor"] != scale {
					t.Errorf("%s %s: %v %v %v %v", spot, size, p["anchor_from"], p["anchor_to"], p["text_alignment"], p["font_scale_factor"])
				}
				if p["$mcproxy_key"] != PanelKey || ui["hud_title_text"]["$mcproxy_key"] != PanelKey {
					t.Errorf("%s %s: the file and the proxy use different keys", spot, size)
				}
				if ui["root_panel"] == nil || (ui["vignette_renderer"] != nil) != dark {
					t.Errorf("%s %s, vignette off %v: elements %v", spot, size, dark, ui)
				}
			}
		}
	}

	ui := check(Options{NoVignette: true})
	if len(ui) != 1 || ui["vignette_renderer"]["visible"] != false {
		t.Errorf("without the panel the file holds %v", ui)
	}
}

func TestHUDScreenCheckFindsMistakes(t *testing.T) {
	good := string(unpack(t, everything)["ui/hud_screen.json"])
	for name, change := range map[string][2]string{
		"misspelled game element":  {`"root_panel"`, `"root_pannel"`},
		"unknown anchor":           {`"left_middle"`, `"middle_left"`},
		"unknown game value":       {`"binding_name": "#hud_title_text_string"`, `"binding_name": "#title"`},
		"variable nothing sets":    {`"$mcproxy_key": "mcpx_"`, `"$other": "mcpx_"`},
		"missing data control":     {`"mcproxy_data": {`, `"mcproxy_dat": {`},
		"open bracket":             {`(#kept_text - $mcproxy_key)",`, `(#kept_text - $mcproxy_key",`},
		"insert of nothing":        {`@hud.mcproxy_panel`, `@hud.mcproxy_pane`},
		"taking the game's things": {`"insert_back"`, `"remove"`},
		"replacing a game element": {`"visible": false`, `"type": "panel"`},
		"broken file":              {`"namespace"`, `namespace`},
	} {
		broken := strings.ReplaceAll(good, change[0], change[1])
		if broken == good {
			t.Fatalf("%s: nothing to break", name)
		}
		if len(checkHUD([]byte(broken))) == 0 {
			t.Errorf("%s was not noticed", name)
		}
	}
}

func TestPanelNeedsAKnownPlaceAndSize(t *testing.T) {
	for _, o := range []Options{
		{HUDPanel: true},
		{HUDPanel: true, PanelSpot: "bottom", PanelSize: "normal"},
		{HUDPanel: true, PanelSpot: "left", PanelSize: "huge"},
	} {
		if _, err := Build(o); err == nil {
			t.Errorf("%+v was built", o)
		}
	}
	for _, spot := range PanelSpots {
		for _, size := range PanelSizes {
			if o := (Options{HUDPanel: true, PanelSpot: spot, PanelSize: size}); build(t, o) == nil {
				t.Errorf("%+v was not built", o)
			}
		}
	}
}
