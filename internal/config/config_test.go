package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(write(t, `{"remote_addr":"play.example.net:19132"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{ListenAddr: "127.0.0.1:19132", ListenTransport: "raknet", RemoteAddr: "play.example.net:19132", TokenCache: "token.json"}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("got %+v, want %+v", c, want)
	}
}

func TestLoadOverrides(t *testing.T) {
	c, err := Load(write(t, `{"listen_addr":"127.0.0.1:19133","remote_addr":"1.2.3.4:19132","token_cache":"x/tok.json"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr != "127.0.0.1:19133" || c.RemoteAddr != "1.2.3.4:19132" || c.TokenCache != "x/tok.json" {
		t.Fatalf("overrides not applied: %+v", c)
	}
}

func TestLoadRealm(t *testing.T) {
	c, err := Load(write(t, `{"realm":"Example Realm"}`))
	if err != nil || c.Realm != "Example Realm" || c.RemoteAddr != "" || c.ListenTransport != "nethernet" {
		t.Fatalf("got %+v, %v", c, err)
	}
	if _, err := Load(write(t, `{"realm":"x","remote_addr":"a:1"}`)); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both targets accepted: %v", err)
	}
}

func TestLoadListenTransport(t *testing.T) {
	for _, tc := range []struct{ config, want, wantErr string }{
		{`{"realm":"x","listen_transport":"raknet","listen_addr":"127.0.0.1:19132"}`, "raknet", ""},
		{`{"remote_addr":"a:1","listen_transport":"raknet","listen_addr":"[::1]:19132"}`, "raknet", ""},
		{`{"remote_addr":"a:1","listen_transport":"raknet","listen_addr":":19132"}`, "", "loopback"},
		{`{"remote_addr":"a:1","listen_transport":"raknet","listen_addr":"0.0.0.0:19132"}`, "", "loopback"},
		{`{"remote_addr":"a:1","listen_transport":"raknet","listen_addr":"192.168.1.5:19132"}`, "", "loopback"},
		{`{"remote_addr":"a:1","listen_transport":"nethernet","listen_addr":"127.0.0.1:19135"}`, "nethernet", ""},
		{`{"realm":"x","listen_addr":"0.0.0.0:19135"}`, "", "127.0.0.1"},
		{`{"realm":"x","listen_transport":"udp"}`, "", "listen_transport"},
	} {
		got, err := Load(write(t, tc.config))
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v; want error %q", err, tc.wantErr)
			}
		} else if err != nil || got.ListenTransport != tc.want {
			t.Fatalf("got %+v, %v; want transport %q", got, err, tc.want)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]struct{ body, wantErr string }{
		"missing remote":      {`{}`, "remote_addr is required"},
		"remote no port":      {`{"remote_addr":"play.example.net"}`, "remote_addr"},
		"remote no host":      {`{"remote_addr":":19132"}`, "missing host"},
		"remote port zero":    {`{"remote_addr":"a:0"}`, "port must be 1-65535"},
		"remote port too big": {`{"remote_addr":"a:65536"}`, "port must be 1-65535"},
		"remote port text":    {`{"remote_addr":"a:abc"}`, "port must be 1-65535"},
		"listen emptied":      {`{"listen_addr":"","remote_addr":"a:1"}`, "listen_addr is required"},
		"token emptied":       {`{"remote_addr":"a:1","token_cache":""}`, "token_cache"},
		"bad json":            {`{"remote_addr":`, "parse"},
		"wrong type":          {`{"remote_addr":19132}`, "parse"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want not-exist error, got %v", err)
	}
}

func TestLoadMultipleTargetsAndSelect(t *testing.T) {
	raw := `{
		"listen_addr": "127.0.0.1:19132",
		"token_cache": "token.json",
		"targets": [
			{"name": "survival", "remote_addr": "play.example.net:19132"},
			{"name": "chix", "realm": "Example Realm", "default": true}
		]
	}`
	c, err := Load(write(t, raw))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.ListenTransport != "nethernet" {
		t.Fatalf("default transport = %q, want nethernet", c.ListenTransport)
	}

	// Empty name selects default target.
	sel, active, err := c.SelectTarget("")
	if err != nil || active != "chix" || sel.Realm != "Example Realm" || sel.ListenTransport != "nethernet" {
		t.Fatalf("default select: %+v active=%q err=%v", sel, active, err)
	}
	// Named server target switches transport to raknet when not explicitly pinned.
	sel, active, err = c.SelectTarget("SURVIVAL")
	if err != nil || active != "survival" || sel.RemoteAddr != "play.example.net:19132" || sel.ListenTransport != "raknet" {
		t.Fatalf("named select: %+v active=%q err=%v", sel, active, err)
	}
	// Unknown target fails with available list.
	if _, _, err := c.SelectTarget("missing"); err == nil || !strings.Contains(err.Error(), "survival") {
		t.Fatalf("expected unknown target error, got %v", err)
	}
	// TargetList returns defensive copy.
	list := c.TargetList()
	if len(list) != 2 || list[0].Name != "survival" || !list[1].Default {
		t.Fatalf("TargetList = %+v", list)
	}
}

func TestLegacyTargetBackwardCompat(t *testing.T) {
	c, err := Load(write(t, `{"remote_addr":"play.example.net:19132"}`))
	if err != nil {
		t.Fatal(err)
	}
	sel, active, err := c.SelectTarget("")
	if err != nil || active != "default" || sel.RemoteAddr != "play.example.net:19132" {
		t.Fatalf("legacy select: %+v active=%q err=%v", sel, active, err)
	}
	if _, _, err := c.SelectTarget("other"); err == nil {
		t.Fatalf("expected error selecting unknown target on legacy config")
	}
	list := c.TargetList()
	if len(list) != 1 || list[0].Name != "default" || !list[0].Default || list[0].RemoteAddr != "play.example.net:19132" {
		t.Fatalf("legacy TargetList = %+v", list)
	}
}

func TestLoadValidationFieldErrors(t *testing.T) {
	cases := map[string]struct{ body, wantErr string }{
		"targets plus realm": {
			`{"realm":"x","targets":[{"name":"a","realm":"y"}]}`,
			"cannot combine",
		},
		"empty target name": {
			`{"targets":[{"name":"","realm":"y"}]}`,
			"targets[0].name",
		},
		"duplicate target name": {
			`{"targets":[{"name":"a","realm":"x"},{"name":"A","realm":"y"}]}`,
			"duplicate target",
		},
		"target both realm and addr": {
			`{"targets":[{"name":"a","realm":"x","remote_addr":"1.2.3.4:19132"}]}`,
			"targets[0]: set remote_addr or realm, not both",
		},
		"target bad addr": {
			`{"targets":[{"name":"a","remote_addr":"bad"}]}`,
			"targets[0].remote_addr",
		},
		"multiple defaults": {
			`{"targets":[{"name":"a","realm":"x","default":true},{"name":"b","realm":"y","default":true}]}`,
			"multiple default targets",
		},
		"alias empty key": {
			`{"remote_addr":"a:1","aliases":{"":".xray"}}`,
			"aliases",
		},
		"alias key with space": {
			`{"remote_addr":"a:1","aliases":{"x y":".xray"}}`,
			"aliases",
		},
		"alias duplicate with dot": {
			`{"remote_addr":"a:1","aliases":{"x":".xray",".x":".hud"}}`,
			"duplicates alias",
		},
		"alias missing dot": {
			`{"remote_addr":"a:1","aliases":{"x":"xray"}}`,
			"must start with '.'",
		},
		"auto_preset bad target": {
			`{"remote_addr":"a:1","auto_presets":{"../bad":"night"}}`,
			"auto_presets",
		},
		"auto_preset name with loose spaces": {
			`{"remote_addr":"a:1","auto_presets":{"realm:1":"my  base"}}`,
			"single spaces",
		},
		"auto_preset bad preset name": {
			`{"remote_addr":"a:1","auto_presets":{"realm:1":"bad name!"}}`,
			"auto_presets",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestAutoPresetNameMayHoldSpaces(t *testing.T) {
	c, err := Load(write(t, `{"remote_addr":"a:1","auto_presets":{"realm:1":"my base"}}`))
	if err != nil || c.AutoPresets["realm:1"] != "my base" {
		t.Fatalf("auto preset %q, err %v", c.AutoPresets["realm:1"], err)
	}
}

func TestLoadExampleConfig(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatalf("config.example.json invalid: %v", err)
	}
	if !c.HotReload || len(c.Targets) < 2 || len(c.Aliases) == 0 || len(c.AutoPresets) == 0 {
		t.Fatalf("unexpected example config: %+v", c)
	}
	if _, name, err := c.SelectTarget(""); err != nil || name != "main" {
		t.Fatalf("default example target: name=%q err=%v", name, err)
	}
	if _, name, err := c.SelectTarget("realm"); err != nil || name != "realm" {
		t.Fatalf("realm example target: name=%q err=%v", name, err)
	}
}

func TestExpandAlias(t *testing.T) {
	aliases := map[string]string{
		"x":     ".xray",
		".n":    ".preset load night",
		"loop":  ".loop extra",
		"ping1": ".ping2",
		"ping2": ".ping1",
	}
	cases := []struct {
		in, want string
	}{
		{".x", ".xray"},
		{".X outline", ".xray outline"},
		{".n", ".preset load night"},
		{".loop", ".loop extra"},
		{".ping1", ".ping2"},
		{".unknown arg", ".unknown arg"},
		{"hello", "hello"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExpandAlias(tc.in, aliases); got != tc.want {
			t.Fatalf("ExpandAlias(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := ExpandAlias(".x", nil); got != ".x" {
		t.Fatalf("nil aliases: got %q", got)
	}
}

func TestHotReloadWatch(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	writeCfg := func(body string, mod time.Time) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeCfg(`{"remote_addr":"a:1","hot_reload":true,"aliases":{"x":".xray"}}`, t0)
	initial, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan ReloadEvent, 8)
	go Watch(ctx, p, 15*time.Millisecond, initial, func(ev ReloadEvent) {
		events <- ev
	})

	// 1. Safe field update (aliases + auto_presets).
	writeCfg(`{"remote_addr":"a:1","hot_reload":true,"aliases":{"x":".hud"},"auto_presets":{"realm:1":"night"}}`, t0.Add(2*time.Second))
	select {
	case ev := <-events:
		if ev.Err != nil || len(ev.NeedsRestart) != 0 || len(ev.Applied) != 2 {
			t.Fatalf("safe reload event = %+v", ev)
		}
		if ev.Config.Aliases["x"] != ".hud" || ev.Config.AutoPresets["realm:1"] != "night" {
			t.Fatalf("unexpected reloaded config: %+v", ev.Config)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for safe reload")
	}

	// 2. Restart-required field update (listen_addr).
	writeCfg(`{"listen_addr":"127.0.0.1:19999","remote_addr":"a:1","hot_reload":true,"aliases":{"x":".hud"},"auto_presets":{"realm:1":"night"}}`, t0.Add(4*time.Second))
	select {
	case ev := <-events:
		if ev.Err != nil || len(ev.Applied) != 0 || !reflect.DeepEqual(ev.NeedsRestart, []string{"listen_addr"}) {
			t.Fatalf("restart reload event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for restart-needed reload")
	}

	// 3. Invalid JSON reports Err without crashing watcher.
	writeCfg(`{bad json`, t0.Add(6*time.Second))
	select {
	case ev := <-events:
		if ev.Err == nil {
			t.Fatalf("expected error event for bad json, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for error reload")
	}
}

func TestHotReloadCatchesEditBeforeWatchStarts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"remote_addr":"a:1","aliases":{"x":".xray"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	initial, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	// Edited after Load but before Watch runs.
	if err := os.WriteFile(p, []byte(`{"remote_addr":"a:1","aliases":{"x":".hud"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan ReloadEvent, 1)
	go Watch(ctx, p, 10*time.Millisecond, initial, func(ev ReloadEvent) { events <- ev })
	select {
	case ev := <-events:
		if ev.Err != nil || ev.Config.Aliases["x"] != ".hud" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("edit made before Watch started was missed")
	}
}

func TestHotReloadUnchangedFileFiresNothing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"remote_addr":"a:1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	initial, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	fired := false
	Watch(ctx, p, 10*time.Millisecond, initial, func(ReloadEvent) { fired = true })
	if fired {
		t.Fatal("unchanged config produced a reload event")
	}
}

func TestLoadRemoteTransport(t *testing.T) {
	c, err := Load(write(t, `{"remote_addr":"127.0.0.1:19132","remote_transport":"  NetherNet  ","listen_transport":"nethernet","listen_addr":"127.0.0.1:19135"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.RemoteTransport != "nethernet" || c.ListenTransport != "nethernet" {
		t.Fatalf("remote/listen transport = %q/%q", c.RemoteTransport, c.ListenTransport)
	}
	cRak, err := Load(write(t, `{"remote_addr":"127.0.0.1:19132","remote_transport":"RakNet"}`))
	if err != nil {
		t.Fatal(err)
	}
	if cRak.RemoteTransport != "raknet" {
		t.Fatalf("normalized remote_transport = %q, want raknet", cRak.RemoteTransport)
	}
	if list := c.TargetList(); len(list) != 1 || list[0].RemoteTransport != "nethernet" {
		t.Fatalf("legacy TargetList RemoteTransport = %+v, want nethernet", list)
	}
	if _, err := Load(write(t, `{"remote_addr":"a:1","remote_transport":"quic"}`)); err == nil || !strings.Contains(err.Error(), "remote_transport") {
		t.Fatalf("bad remote_transport accepted: %v", err)
	}
}

func TestPerTargetRemoteTransport(t *testing.T) {
	raw := `{
		"listen_addr": "127.0.0.1:19135",
		"listen_transport": "nethernet",
		"remote_transport": "RakNet",
		"targets": [
			{"name": "nn", "remote_addr": "127.0.0.1:19132", "remote_transport": "  NetherNet "},
			{"name": "fallback", "remote_addr": "play.example.net:19132"}
		]
	}`
	c, err := Load(write(t, raw))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Targets[0].RemoteTransport != "nethernet" {
		t.Fatalf("targets[0].RemoteTransport = %q, want nethernet", c.Targets[0].RemoteTransport)
	}
	selNN, _, err := c.SelectTarget("nn")
	if err != nil || selNN.RemoteTransport != "nethernet" {
		t.Fatalf("SelectTarget(nn) = %q, err=%v; want nethernet", selNN.RemoteTransport, err)
	}
	selFB, _, err := c.SelectTarget("fallback")
	if err != nil || selFB.RemoteTransport != "raknet" {
		t.Fatalf("SelectTarget(fallback) = %q, err=%v; want raknet", selFB.RemoteTransport, err)
	}
	// Invalid per-target remote_transport rejected.
	bad := `{"targets":[{"name":"bad","remote_addr":"a:1","remote_transport":"udp"}]}`
	if _, err := Load(write(t, bad)); err == nil || !strings.Contains(err.Error(), "targets[0].remote_transport") {
		t.Fatalf("expected targets[0].remote_transport error, got %v", err)
	}
}

func TestDiffRemoteTransportNeedsRestart(t *testing.T) {
	prev := Config{ListenAddr: "127.0.0.1:19132", ListenTransport: "raknet", RemoteAddr: "a:1", RemoteTransport: "raknet"}
	next := prev
	next.RemoteTransport = "nethernet"
	applied, needsRestart := Diff(prev, next)
	if len(applied) != 0 {
		t.Fatalf("applied = %v, want empty", applied)
	}
	if !reflect.DeepEqual(needsRestart, []string{"remote_transport"}) {
		t.Fatalf("needsRestart = %v, want [remote_transport]", needsRestart)
	}
}
