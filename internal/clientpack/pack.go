// Package clientpack builds the resource pack the proxy hands to the game on join: clear fogs, and for the
// Game Look module an info panel, a few redrawn pictures and quieter sounds. Everything is made in memory
// from our own files and drawings; no picture, sound or screen file of the game itself is included.
package clientpack

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/resource"
)

// UUID identifies the pack, whatever is in it. The game keeps downloaded packs by UUID and version.
const (
	UUID       = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b01"
	moduleUUID = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b02"

	// The copy to install by hand is a pack of its own, so the game never takes it for the served one.
	fileUUID       = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b03"
	fileModuleUUID = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b04"
)

// Fog definitions in the pack, for packet.PlayerFog. FogWater is only there with Options.ClearWater.
const (
	FogLava   = "mcproxy:clear_lava"
	FogNether = "mcproxy:clear_nether"
	FogWater  = "mcproxy:clear_water"
)

// PanelKey starts every title text meant for the info panel. The panel keeps the last text that has it, and
// the game's own title stays hidden for it.
const PanelKey = "mcpx_"

// Options is what goes in the pack besides the lava and Nether fogs. The zero value is the fogs alone.
type Options struct {
	HUDPanel      bool
	PanelSpot     string // one of PanelSpots, "" without the panel
	PanelSize     string // one of PanelSizes, "" without the panel
	LowFire       bool
	ClearWater    bool
	ClearGlass    bool
	NoPumpkinBlur bool
	NoVignette    bool
	QuietSounds   bool
	Ghosts        bool // pictures for the see-through blocks of AddGhosts
}

// ErrNothingChosen means the options ask for nothing that works without the proxy.
var ErrNothingChosen = errors.New("nothing chosen for the pack")

//go:embed files
var files embed.FS

type entry struct {
	name string
	body []byte
}

var (
	cacheMu sync.Mutex
	cache   = map[Options]*resource.Pack{}
)

// Build returns the pack for o. The same options always give the same pack.
func Build(o Options) (*resource.Pack, error) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if pack, ok := cache[o]; ok {
		return pack, nil
	}
	data, err := archive(o, UUID, moduleUUID)
	if err != nil {
		return nil, err
	}
	pack, err := resource.ReadBytes(data)
	if err != nil {
		return nil, fmt.Errorf("read client pack: %w", err)
	}
	cache[o] = pack
	return pack, nil
}

// File returns the pack for o as an .mcpack to install by hand. The info panel and the see-through blocks are
// left out: only the proxy can show them.
func File(o Options) ([]byte, error) {
	o.HUDPanel, o.PanelSpot, o.PanelSize, o.Ghosts = false, "", "", false
	if o == (Options{}) {
		return nil, ErrNothingChosen
	}
	return archive(o, fileUUID, fileModuleUUID)
}

// OptionsOf tells what a pack made by Build holds, so a session knows what its game was given. The version
// says it: it follows the contents.
func OptionsOf(packs []*resource.Pack) Options {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	for _, pack := range packs {
		if pack.UUID().String() != UUID {
			continue
		}
		for o, built := range cache {
			if built.Version() == pack.Version() {
				return o
			}
		}
	}
	return Options{}
}

func archive(o Options, id, moduleID string) ([]byte, error) {
	entries, err := contents(o)
	if err != nil {
		return nil, err
	}
	entries = append([]entry{{"manifest.json", manifest(o, entries, id, moduleID)}}, entries...)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		// No time stamp: the same contents must give the same bytes.
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Deflate})
		if err != nil {
			return nil, fmt.Errorf("zip create %s: %w", e.name, err)
		}
		if _, err := w.Write(e.body); err != nil {
			return nil, fmt.Errorf("zip write %s: %w", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("zip close: %w", err)
	}
	return buf.Bytes(), nil
}

// contents lists the files for o, without the manifest, always in the same order.
func contents(o Options) ([]entry, error) {
	names := []string{"fogs/clear_lava.json", "fogs/clear_nether.json"}
	if o.ClearWater {
		names = append(names, "fogs/clear_water.json")
	}
	if o.QuietSounds {
		names = append(names, "sounds/sound_definitions.json")
	}
	var out []entry
	for _, name := range names {
		body, err := readFile(name)
		if err != nil {
			return nil, err
		}
		out = append(out, entry{name, body})
	}
	if o.HUDPanel || o.NoVignette {
		body, err := hudScreen(o)
		if err != nil {
			return nil, err
		}
		out = append(out, entry{"ui/hud_screen.json", body})
	}
	pictures, err := drawings(o)
	if err != nil {
		return nil, err
	}
	ghosts, err := ghostFiles(o)
	if err != nil {
		return nil, err
	}
	return slices.Concat(out, pictures, ghosts), nil
}

func readFile(name string) ([]byte, error) {
	body, err := files.ReadFile("files/" + name)
	if err != nil {
		return nil, fmt.Errorf("client pack file %s: %w", name, err)
	}
	// Git may check the files out with CRLF, which must not change the pack.
	return bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n")), nil
}

func manifest(o Options, entries []entry, id, moduleID string) []byte {
	name, about := "mcproxy Game Look", "What you chose under Game Look in the World Launcher. Only you see it."
	version, engine := contentVersion(entries), "[1, 21, 0]"
	if o == (Options{}) {
		// This pack has always been 1.0.0. Keep it, so the game does not download it again.
		name, about = "mcproxy Clear Vision", "Adds clear lava and clear Nether fog definitions for mcproxy LavaGuard."
		version, engine = "[1, 0, 0]", "[1, 16, 100]"
	}
	return fmt.Appendf(nil, `{
  "format_version": 2,
  "header": {
    "name": %q,
    "description": %q,
    "uuid": %q,
    "version": %s,
    "min_engine_version": %s
  },
  "modules": [
    {
      "type": "resources",
      "uuid": %q,
      "version": %s
    }
  ]
}
`, name, about, id, version, engine, moduleID, version)
}

// contentVersion turns the contents into a version number. The game never looks inside a pack whose version
// it already has, so a changed file must change the version.
func contentVersion(entries []entry) string {
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%s\x00%d\x00", e.name, len(e.body))
		h.Write(e.body)
	}
	sum := h.Sum(nil)
	// The +1 keeps it apart from 1.0.0, the pack with only the fogs.
	return fmt.Sprintf("[1, %d, %d]", int(binary.BigEndian.Uint16(sum))+1, binary.BigEndian.Uint16(sum[2:]))
}
