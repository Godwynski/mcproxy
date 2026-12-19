package proxy

import (
	"archive/zip"
	"bytes"
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/resource"
)

// testPack builds a real pack archive with just a manifest.
func testPack(t *testing.T, name string) *resource.Pack {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`{"format_version":2,"header":{"name":"` + name + `","description":"","uuid":"6f1d6d2e-2a51-4b8a-9a3c-1b2c3d4e5f60","version":[1,2,3],"min_engine_version":[1,20,0]},` +
		`"modules":[{"type":"resources","uuid":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","version":[1,2,3]}]}`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := resource.ReadBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func attrMap(t *testing.T, attrs []any) map[string]any {
	t.Helper()
	if len(attrs)%2 != 0 {
		t.Fatalf("odd attribute list %v", attrs)
	}
	m := map[string]any{}
	for i := 0; i < len(attrs); i += 2 {
		m[attrs[i].(string)] = attrs[i+1]
	}
	return m
}

func TestServerSettingsAttrsReportsSeedMovementAndPacks(t *testing.T) {
	gd := minecraft.GameData{WorldSeed: 424242, PlayerMovementSettings: protocol.PlayerMovementSettings{RewindHistorySize: 40, ServerAuthoritativeBlockBreaking: true}}
	got := attrMap(t, serverSettingsAttrs(gd, []*resource.Pack{testPack(t, "Realm Look")}))
	want := map[string]any{"seed": int64(424242), "rewind_ticks": int32(40), "server_block_breaking": true, "resource_packs": []string{"Realm Look 1.2.3"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("attrs = %#v, want %#v", got, want)
	}
}

func TestServerSettingsAttrsWithoutPacks(t *testing.T) {
	got := attrMap(t, serverSettingsAttrs(minecraft.GameData{}, nil))
	if packs := got["resource_packs"].([]string); len(packs) != 0 {
		t.Fatalf("resource_packs = %v, want empty", packs)
	}
	if got["server_block_breaking"] != false || got["seed"] != int64(0) {
		t.Fatalf("zero game data reported as %v", got)
	}
}
