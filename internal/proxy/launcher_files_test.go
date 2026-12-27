package proxy

import (
	"os"
	"path/filepath"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/social"
)

func TestFileTargetsAndChatHistoryUseTheProxysFiles(t *testing.T) {
	p := &Proxy{}
	if _, _, err := p.FileTargets(); err == nil {
		t.Error("no config file: FileTargets succeeded")
	}
	if err := p.SaveFileTargets([]config.TargetConfig{{Name: "a", Realm: "R"}}); err == nil {
		t.Error("no config file: SaveFileTargets succeeded")
	}
	if _, err := p.ChatDays(); err == nil {
		t.Error("no data dir: ChatDays succeeded")
	}
	if _, err := p.SearchChat(social.HistoryQuery{}); err == nil {
		t.Error("no data dir: SearchChat succeeded")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"realm":"Made Up Realm"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p.SetConfigPath(path)
	p.SetDataDir(dir)
	running := []config.TargetConfig{{Name: "default", Realm: "Made Up Realm", Default: true}}
	p.SetConfiguredTargets(running, "default")
	if err := p.SaveFileTargets([]config.TargetConfig{{Name: "other", Realm: "Other", Default: true}}); err != nil {
		t.Fatal(err)
	}
	saved, got, err := p.FileTargets()
	if err != nil || len(saved) != 1 || saved[0].Name != "other" || len(got) != 1 || got[0].Name != "default" {
		t.Fatalf("saved=%+v running=%+v err=%v", saved, got, err)
	}
	if days, err := p.ChatDays(); err != nil || len(days) != 0 {
		t.Fatalf("days=%v err=%v", days, err)
	}
}
