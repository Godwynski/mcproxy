package proxy

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"testing"
)

func TestBuildClearFogPackValidManifestAndFogs(t *testing.T) {
	pack, err := BuildClearFogPack()
	if err != nil {
		t.Fatalf("BuildClearFogPack: %v", err)
	}
	if pack == nil {
		t.Fatal("BuildClearFogPack returned nil pack")
	}
	if pack.UUID().String() != clearFogPackHeaderUUID {
		t.Fatalf("pack UUID = %s, want %s", pack.UUID().String(), clearFogPackHeaderUUID)
	}
	if pack.Size() == 0 {
		t.Fatal("pack length is 0")
	}

	raw, err := buildClearFogZip()
	if err != nil {
		t.Fatalf("buildClearFogZip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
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
