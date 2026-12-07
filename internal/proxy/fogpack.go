package proxy

import (
	"archive/zip"
	"bytes"
	"fmt"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/resource"
)

const (
	clearFogPackHeaderUUID = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b01"
	clearFogPackModuleUUID = "8f2c1a40-6d7b-4f90-a21c-91d4f6a82b02"
)

const clearFogManifestJSON = `{
  "format_version": 2,
  "header": {
    "name": "mcproxy Clear Vision",
    "description": "Adds clear lava and clear Nether fog definitions for mcproxy LavaGuard.",
    "uuid": "` + clearFogPackHeaderUUID + `",
    "version": [1, 0, 0],
    "min_engine_version": [1, 16, 100]
  },
  "modules": [
    {
      "type": "resources",
      "uuid": "` + clearFogPackModuleUUID + `",
      "version": [1, 0, 0]
    }
  ]
}
`

const clearLavaFogJSON = `{
  "format_version": "1.16.100",
  "minecraft:fog_settings": {
    "description": {
      "identifier": "mcproxy:clear_lava"
    },
    "distance": {
      "lava": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#ff4500",
        "render_distance_type": "fixed"
      },
      "lava_resistance": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#ff4500",
        "render_distance_type": "fixed"
      }
    }
  }
}
`

const clearNetherFogJSON = `{
  "format_version": "1.16.100",
  "minecraft:fog_settings": {
    "description": {
      "identifier": "mcproxy:clear_nether"
    },
    "distance": {
      "air": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#1a0b0b",
        "render_distance_type": "fixed"
      },
      "weather": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#1a0b0b",
        "render_distance_type": "fixed"
      },
      "water": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#1a3c6b",
        "render_distance_type": "fixed"
      },
      "lava": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#ff4500",
        "render_distance_type": "fixed"
      },
      "lava_resistance": {
        "fog_start": 1000.0,
        "fog_end": 1000.0,
        "fog_color": "#ff4500",
        "render_distance_type": "fixed"
      }
    }
  }
}
`

var (
	clearFogOnce sync.Once
	clearFogPack *resource.Pack
	clearFogErr  error
)

// BuildClearFogPack builds (and caches) a tiny in-memory Bedrock resource pack containing
// the "mcproxy:clear_lava" and "mcproxy:clear_nether" fog definitions.
func BuildClearFogPack() (*resource.Pack, error) {
	clearFogOnce.Do(func() {
		data, err := buildClearFogZip()
		if err != nil {
			clearFogErr = err
			return
		}
		pack, err := resource.ReadBytes(data)
		if err != nil {
			clearFogErr = fmt.Errorf("read clear fog pack: %w", err)
			return
		}
		clearFogPack = pack
	})
	return clearFogPack, clearFogErr
}

func buildClearFogZip() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := []struct {
		name string
		body string
	}{
		{"manifest.json", clearFogManifestJSON},
		{"fogs/clear_lava.json", clearLavaFogJSON},
		{"fogs/clear_nether.json", clearNetherFogJSON},
	}
	for _, f := range files {
		hdr := &zip.FileHeader{
			Name:   f.name,
			Method: zip.Deflate,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return nil, fmt.Errorf("zip create %s: %w", f.name, err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, fmt.Errorf("zip write %s: %w", f.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("zip close: %w", err)
	}
	return buf.Bytes(), nil
}
