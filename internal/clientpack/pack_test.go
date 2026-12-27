package clientpack

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/resource"
)

var everything = Options{HUDPanel: true, PanelSpot: "left", PanelSize: "normal", LowFire: true, ClearWater: true,
	ClearGlass: true, NoPumpkinBlur: true, NoVignette: true, QuietSounds: true, Ghosts: true}

func served(o Options) ([]byte, error) { return archive(o, UUID, moduleUUID) }

// unpack returns the files in the pack for o, by name.
func unpack(t *testing.T, o Options) map[string][]byte {
	t.Helper()
	raw, err := served(o)
	if err != nil {
		t.Fatal(err)
	}
	return unzip(t, raw)
}

func unzip(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		entries[f.Name] = data
	}
	return entries
}

func build(t *testing.T, o Options) *resource.Pack {
	t.Helper()
	pack, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	return pack
}

func TestFogsAloneArePackOneZeroZero(t *testing.T) {
	pack := build(t, Options{})
	if pack.UUID().String() != UUID || pack.Version() != "1.0.0" || pack.Size() == 0 {
		t.Fatalf("pack = %s %s, %d bytes", pack.UUID(), pack.Version(), pack.Size())
	}
	entries := unpack(t, Options{})
	if len(entries) != 3 {
		t.Fatalf("files = %v, want the manifest and two fogs", slices.Sorted(maps.Keys(entries)))
	}
	for _, name := range []string{"manifest.json", "fogs/clear_lava.json", "fogs/clear_nether.json"} {
		body, ok := entries[name]
		if !ok {
			t.Fatalf("missing %s in zip", name)
		}
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err != nil {
			t.Fatalf("%s invalid JSON: %v", name, err)
		}
	}

	var lavaFog struct {
		FogSettings struct {
			Description struct {
				Identifier string `json:"identifier"`
			} `json:"description"`
			Distance map[string]struct {
				FogStart float64 `json:"fog_start"`
				FogEnd   float64 `json:"fog_end"`
			} `json:"distance"`
		} `json:"minecraft:fog_settings"`
	}
	if err := json.Unmarshal(entries["fogs/clear_lava.json"], &lavaFog); err != nil {
		t.Fatalf("unmarshal clear_lava.json: %v", err)
	}
	if lavaFog.FogSettings.Description.Identifier != "mcproxy:clear_lava" {
		t.Fatalf("clear_lava identifier = %q, want mcproxy:clear_lava", lavaFog.FogSettings.Description.Identifier)
	}
	if lavaFog.FogSettings.Distance["lava"].FogStart < 500 || lavaFog.FogSettings.Distance["lava_resistance"].FogEnd < 500 {
		t.Fatalf("clear_lava distances too small: %+v", lavaFog.FogSettings.Distance)
	}

	var netherFog struct {
		FogSettings struct {
			Description struct {
				Identifier string `json:"identifier"`
			} `json:"description"`
			Distance map[string]struct {
				FogStart float64 `json:"fog_start"`
				FogEnd   float64 `json:"fog_end"`
			} `json:"distance"`
		} `json:"minecraft:fog_settings"`
	}
	if err := json.Unmarshal(entries["fogs/clear_nether.json"], &netherFog); err != nil {
		t.Fatalf("unmarshal clear_nether.json: %v", err)
	}
	if netherFog.FogSettings.Description.Identifier != "mcproxy:clear_nether" {
		t.Fatalf("clear_nether identifier = %q, want mcproxy:clear_nether", netherFog.FogSettings.Description.Identifier)
	}
	for _, medium := range []string{"air", "lava", "lava_resistance", "water", "weather"} {
		if netherFog.FogSettings.Distance[medium].FogEnd < 500 {
			t.Fatalf("clear_nether medium %q fog_end = %v, want >= 500", medium, netherFog.FogSettings.Distance[medium].FogEnd)
		}
	}
}

func TestEachOptionAddsOnlyItsFiles(t *testing.T) {
	base := []string{"fogs/clear_lava.json", "fogs/clear_nether.json", "manifest.json"}
	for _, c := range []struct {
		name string
		o    Options
		want []string
	}{
		{"panel", Options{HUDPanel: true, PanelSpot: "top", PanelSize: "large"}, []string{"ui/hud_screen.json"}},
		{"fire", Options{LowFire: true}, []string{"textures/blocks/fire_0.png", "textures/blocks/fire_1.png", "textures/blocks/soul_fire_0.png", "textures/blocks/soul_fire_1.png"}},
		{"water", Options{ClearWater: true}, []string{"fogs/clear_water.json", "textures/blocks/water_flow_grey.png", "textures/blocks/water_still_grey.png"}},
		{"glass", Options{ClearGlass: true}, []string{"textures/blocks/glass.png"}},
		{"pumpkin", Options{NoPumpkinBlur: true}, []string{"textures/misc/pumpkinblur.png"}},
		{"vignette", Options{NoVignette: true}, []string{"ui/hud_screen.json"}},
		{"sounds", Options{QuietSounds: true}, []string{"sounds/sound_definitions.json"}},
		{"ghosts", Options{Ghosts: true}, []string{"textures/blocks/mcproxy_ghost.png", "textures/blocks/mcproxy_ghost_clear.png",
			"textures/blocks/mcproxy_ghost_wrong.png", "textures/terrain_texture.json"}},
	} {
		want := append(slices.Clone(base), c.want...)
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(unpack(t, c.o))); !slices.Equal(got, want) {
			t.Errorf("%s: files = %v, want %v", c.name, got, want)
		}
		if got := OptionsOf([]*resource.Pack{build(t, c.o)}); got != c.o {
			t.Errorf("%s: read back as %+v", c.name, got)
		}
	}
	if got := OptionsOf(nil); got != (Options{}) {
		t.Errorf("no packs read as %+v", got)
	}
}

func TestVersionFollowsTheContents(t *testing.T) {
	versions := map[string]Options{}
	var all []Options
	for i := range 128 {
		o := Options{LowFire: i&1 != 0, ClearWater: i&2 != 0, ClearGlass: i&4 != 0, NoPumpkinBlur: i&8 != 0, NoVignette: i&16 != 0, QuietSounds: i&32 != 0, Ghosts: i&64 != 0}
		all = append(all, o)
	}
	for _, spot := range PanelSpots {
		for _, size := range PanelSizes {
			all = append(all, Options{HUDPanel: true, PanelSpot: spot, PanelSize: size})
		}
	}
	for _, o := range all {
		first, err := served(o)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := served(o); !bytes.Equal(first, again) {
			t.Fatalf("%+v: built twice, different bytes", o)
		}
		v := build(t, o).Version()
		if other, taken := versions[v]; taken {
			t.Fatalf("%+v and %+v share version %s", o, other, v)
		}
		versions[v] = o
	}
	a := contentVersion([]entry{{"a", []byte("1")}})
	if b := contentVersion([]entry{{"a", []byte("2")}}); a == b {
		t.Fatalf("changed contents kept version %s", a)
	}
}

func TestPicturesHaveTheGamesSizes(t *testing.T) {
	entries := unpack(t, everything)
	pictures := map[string]*image.NRGBA{}
	for name, size := range map[string]image.Point{
		"textures/blocks/fire_0.png":           {X: 16, Y: 512},
		"textures/blocks/fire_1.png":           {X: 16, Y: 512},
		"textures/blocks/soul_fire_0.png":      {X: 16, Y: 512},
		"textures/blocks/soul_fire_1.png":      {X: 16, Y: 512},
		"textures/blocks/water_still_grey.png": {X: 16, Y: 512},
		"textures/blocks/water_flow_grey.png":  {X: 32, Y: 1024},
		"textures/blocks/glass.png":            {X: 16, Y: 16},
		"textures/misc/pumpkinblur.png":        {X: 256, Y: 256},
	} {
		img, err := png.Decode(bytes.NewReader(entries[name]))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if img.Bounds().Size() != size {
			t.Fatalf("%s is %v, want %v", name, img.Bounds().Size(), size)
		}
		pic, ok := img.(*image.NRGBA)
		if !ok {
			t.Fatalf("%s decodes as %T, so it has no transparency", name, img)
		}
		pictures[name] = pic
	}

	for name, pic := range pictures {
		if !strings.Contains(name, "fire") {
			continue
		}
		for f := range frames {
			lit := 0
			for y := range fireSize {
				for x := range fireSize {
					if pic.NRGBAAt(x, f*fireSize+y).A == 0 {
						continue
					}
					lit++
					if y < fireSize-fireTop {
						t.Fatalf("%s frame %d burns at row %d, above the bottom %d", name, f, y, fireTop)
					}
				}
			}
			if lit == 0 {
				t.Fatalf("%s frame %d has no flame", name, f)
			}
		}
		if bytes.Equal(pic.Pix[:fireSize*fireSize*4], pic.Pix[fireSize*fireSize*4:2*fireSize*fireSize*4]) {
			t.Errorf("%s does not move", name)
		}
	}
	for _, name := range []string{"textures/blocks/water_still_grey.png", "textures/blocks/water_flow_grey.png"} {
		for i := 3; i < len(pictures[name].Pix); i += 4 {
			if a := pictures[name].Pix[i]; a == 0 || a > 128 {
				t.Fatalf("%s has alpha %d: water should be see-through but there", name, a)
			}
		}
	}
	// Glass is drawn or not, never half: the middle must be free and the corners must be there.
	glass, drawn := pictures["textures/blocks/glass.png"], 0
	for y := range 16 {
		for x := range 16 {
			switch a := glass.NRGBAAt(x, y).A; {
			case a == 255:
				drawn++
				if x > 0 && x < 15 && y > 0 && y < 15 {
					t.Fatalf("glass is drawn inside the pane at %d,%d", x, y)
				}
			case a != 0:
				t.Fatalf("glass has alpha %d at %d,%d", a, x, y)
			}
		}
	}
	for _, p := range []image.Point{{0, 0}, {15, 0}, {0, 15}, {15, 15}} {
		if glass.NRGBAAt(p.X, p.Y).A == 0 {
			t.Errorf("no corner at %v: the glass cannot be seen at all", p)
		}
	}
	if drawn > 24 {
		t.Errorf("%d pixels of glass are drawn, want only the corners", drawn)
	}
	for i, v := range pictures["textures/misc/pumpkinblur.png"].Pix {
		if v != 0 {
			t.Fatalf("pumpkin blur is not empty at byte %d", i)
		}
	}
}

func TestQuietSoundsOnlyTurnTheVolumeDown(t *testing.T) {
	entries := unpack(t, Options{QuietSounds: true})
	var defs struct {
		Sounds map[string]struct {
			Category string `json:"category"`
			Sounds   []struct {
				Name   string  `json:"name"`
				Volume float64 `json:"volume"`
			} `json:"sounds"`
		} `json:"sound_definitions"`
	}
	if err := json.Unmarshal(entries["sounds/sound_definitions.json"], &defs); err != nil {
		t.Fatal(err)
	}
	if len(defs.Sounds) == 0 {
		t.Fatal("no sounds")
	}
	for id, def := range defs.Sounds {
		if def.Category == "" || len(def.Sounds) == 0 {
			t.Errorf("%s has no category or no sounds", id)
		}
		loudest := 0.25
		if id == "ambient.weather.rain" {
			loudest = 0.005 // the game plays rain at 0.02
		}
		for _, s := range def.Sounds {
			if !strings.HasPrefix(s.Name, "sounds/") || s.Volume <= 0 || s.Volume > loudest {
				t.Errorf("%s plays %q at %v, want one of the game's sounds above 0 and at most %v", id, s.Name, s.Volume, loudest)
			}
		}
	}
	// Warnings must stay as loud as they are.
	for _, id := range []string{"ambient.weather.thunder", "liquid.lava", "fire.fire", "mob.creeper.say"} {
		if _, ok := defs.Sounds[id]; ok {
			t.Errorf("%s was made quieter", id)
		}
	}
	for name := range entries {
		if strings.HasPrefix(name, "sounds/") && !strings.HasSuffix(name, ".json") {
			t.Errorf("the pack ships the sound file %s", name)
		}
	}
}

func TestFileIsAPackOfItsOwnWithoutThePanel(t *testing.T) {
	raw, err := File(everything)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := resource.ReadBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if pack.UUID().String() == UUID || pack.Version() == "1.0.0" {
		t.Fatalf("the file is %s %s: the game would take it for the served pack", pack.UUID(), pack.Version())
	}
	same := everything
	same.Ghosts = false // only the proxy can bring the blocks these pictures are for
	got, want := unzip(t, raw), unpack(t, same)
	for name, body := range want {
		if name != "manifest.json" && name != "ui/hud_screen.json" && !bytes.Equal(got[name], body) {
			t.Errorf("%s differs from the served pack", name)
		}
	}
	if len(got) != len(want) || bytes.Contains(got["ui/hud_screen.json"], []byte(PanelKey)) {
		t.Errorf("files = %v, with a panel nothing can fill", slices.Sorted(maps.Keys(got)))
	}
	for _, o := range []Options{{}, {HUDPanel: true, PanelSpot: "left", PanelSize: "normal"}} {
		if _, err := File(o); !errors.Is(err, ErrNothingChosen) {
			t.Errorf("%+v: err = %v, want ErrNothingChosen", o, err)
		}
	}
}
