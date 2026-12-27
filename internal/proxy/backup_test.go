package proxy

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/keybind"
	"mcproxy/internal/nav"

	"github.com/sandertv/gophertunnel/minecraft"
)

// backupProxy sets p up with real stores in a temp folder, as main.go does.
func backupProxy(t *testing.T, p *Proxy) string {
	t.Helper()
	friends := hack.ListFriends()
	t.Cleanup(func() { _ = hack.ReplaceFriends("", friends) }) // the friend list is global
	dir := t.TempDir()
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	binds, err := keybind.Open(filepath.Join(dir, "binds.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.SetStores(profiles, waypoints)
	p.SetBinds(binds)
	p.SetDataDir(dir)
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))
	return dir
}

func restoreText(t *testing.T, p *Proxy, text string) BackupResult {
	t.Helper()
	b, err := ParseBackup([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.RestoreBackup(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

const fullBackup = `{"version":1,
	"modules":{"fastmine":{"enabled":true,"settings":{"level":"7","colour":"red"}},"freecam":{"enabled":true,"settings":{"speed":"0.25"}},"teapot":{"enabled":true}},
	"presets":{"night":{"modules":{"fastmine":{"enabled":true}},"world":{"hud":true}}},
	"binds":{"keys":{"ctrl+k":"killaura"},"sneak_double_tap":""},
	"macros":[{"name":"hi","steps":[{"type":"wait","ms":50}]}],
	"waypoints":{"realm:5":[{"id":"wp-1","name":"Base","x":1,"y":2,"z":3,"dimension":0,"created_at":"2026-01-01T00:00:00Z"}]},
	"friends":["Alex"],"mutes":["Loud"],
	"profiles":{"realm:5":{"xray":true,"xray_preset":"nether","daylight":true,"clear_weather":false,"night_vision":false,"hud":true}},
	"auto_presets":{"realm:5":"night"}}`

func TestRestoreReachesTheRunningGameAndStaysSaved(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{UseBlockNetworkIDHashes: true, EntityRuntimeID: 11})
	p := startProxyTarget(t, Target{ID: "realm:5", Name: "Target", Resolve: func(context.Context) (minecraft.Network, string, error) {
		return minecraft.RakNet{Logger: slog.New(slog.DiscardHandler)}, addr, nil
	}})
	dir := backupProxy(t, p)
	t.Cleanup(func() { p.Close() }) // before the temp folder goes
	c := dial(t, p.Addr().String())
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	within(t, conns, "upstream join")
	settle(t, c)
	before := p.ExportBackup()

	res := restoreText(t, p, fullBackup)
	for part, n := range map[string]int{"modules": 2, "presets": 1, "binds": 1, "macros": 1, "waypoints": 1, "friends": 1, "mutes": 1, "profiles": 1, "auto_presets": 1} {
		if res.Restored[part] != n {
			t.Errorf("restored %s = %d, want %d", part, res.Restored[part], n)
		}
	}
	if text := strings.Join(res.Warnings, "\n"); len(res.Warnings) != 2 || !strings.Contains(text, `"teapot"`) || !strings.Contains(text, `"colour"`) {
		t.Errorf("warnings = %q", res.Warnings)
	}
	check := func(when string) {
		t.Helper()
		m, err := p.activeHacks()
		if err != nil {
			t.Fatal(err)
		}
		mods := m.SavedModules()
		if fm := mods["fastmine"]; !fm.Enabled || fm.Settings["level"] != "7" {
			t.Errorf("%s: fastmine = %+v", when, fm)
		}
		if fc := mods["freecam"]; fc.Enabled || fc.Settings["speed"] != "0.25" {
			t.Errorf("%s: freecam must get its settings and stay off: %+v", when, fc)
		}
		if got := toolState(t, p, "xray"); got != "On (Nether)" {
			t.Errorf("%s: X-ray = %q", when, got)
		}
		for _, tool := range []string{"daylight", "hud"} {
			if got := toolState(t, p, tool); !strings.HasPrefix(got, "On") {
				t.Errorf("%s: %s = %q", when, tool, got)
			}
		}
		if st := p.MacroStatus(); len(st) != 1 || st[0].Name != "hi" {
			t.Errorf("%s: macros = %+v", when, st)
		}
		friends, mutes := p.SocialFriendsAndMutes()
		if !slices.Equal(friends, []string{"alex"}) || !slices.Equal(mutes, []string{"Loud"}) {
			t.Errorf("%s: friends %v, mutes %v", when, friends, mutes)
		}
	}
	check("after the restore")

	// A later change of the running game saves on top of the restored state, not over it.
	if err := p.HackSetEnabled("clear_weather", true); err != nil {
		t.Fatal(err)
	}
	if err := p.HackSetEnabled("lavaguard", true); err != nil {
		t.Fatal(err)
	}
	check("after a later change")
	saved, err := hack.SavedModulesFile(filepath.Join(dir, "hacks.json"))
	if err != nil || saved["fastmine"].Settings["level"] != "7" || !saved["lavaguard"].Enabled {
		t.Errorf("hacks.json: fastmine %+v, lavaguard %+v, err %v", saved["fastmine"], saved["lavaguard"], err)
	}
	reopened, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if prof := reopened.Get("realm:5"); prof.XrayPreset != "nether" || !prof.ClearWeather || !prof.HUD {
		t.Errorf("profiles.json: %+v", prof)
	}

	if _, err := p.UndoBackup(); err != nil {
		t.Fatal(err)
	}
	after := p.ExportBackup()
	if after.Modules["fastmine"].Settings["level"] != before.Modules["fastmine"].Settings["level"] || after.Modules["fastmine"].Enabled ||
		len(after.Presets)+len(after.Macros)+len(after.Waypoints)+len(after.Friends)+len(after.Mutes)+len(after.AutoPresets) != 0 || after.Binds.Keys["F12"] != ".panic" {
		t.Errorf("undo left: %+v", after)
	}
	if got := toolState(t, p, "daylight"); !strings.HasPrefix(got, "Off") {
		t.Errorf("daylight after undo = %q", got)
	}
}

type silentCtx struct{ hack.Ctx }

func (silentCtx) Say(string) error { return nil }

func TestRestoreIsRefusedWhileAJobRuns(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	dir := backupProxy(t, p)
	raw := `{"macros":[{"name":"loop","steps":[{"type":"repeat","until_stopped":true,"steps":[{"type":"wait","ms":100}]}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m := hack.NewManager(silentCtx{}, hack.NewWorld(minecraft.GameData{}), filepath.Join(dir, "hacks.json"), hack.All())
	m.Start()
	t.Cleanup(m.Stop)
	p.sessions[&session{hacks: m}] = struct{}{}
	if err := p.MacroRun("loop"); err != nil {
		t.Fatal(err)
	}
	b, err := ParseBackup([]byte(`{"version":1,"friends":["Alex"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RestoreBackup(b, nil); !errors.Is(err, ErrBackupBlocked) || !strings.Contains(err.Error(), "Macros") {
		t.Fatalf("restore during a job: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, backupUndoFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore wrote an undo copy: %v", err)
	}
	if err := p.MacroStop(""); err != nil {
		t.Fatal(err)
	}
	if res, err := p.RestoreBackup(b, nil); err != nil || res.Restored["friends"] != 1 {
		t.Fatalf("after the job: %+v %v", res, err)
	}
}

func TestAFailedRestoreLeavesEverythingAsItWas(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	dir := backupProxy(t, p)
	restoreText(t, p, `{"version":1,"friends":["Steve"]}`)
	undo, err := os.ReadFile(filepath.Join(dir, backupUndoFile))
	if err != nil {
		t.Fatal(err)
	}
	// A profiles.json that cannot be written: a folder with something in it has its name.
	if err := os.MkdirAll(filepath.Join(dir, "profiles.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := ParseBackup([]byte(fullBackup))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RestoreBackup(b, nil); err == nil || !strings.Contains(err.Error(), "world tools could not be restored") {
		t.Fatalf("restore = %v", err)
	}
	got := p.ExportBackup()
	if !slices.Equal(got.Friends, []string{"steve"}) || len(got.Presets)+len(got.Waypoints)+len(got.Macros)+len(got.Mutes)+len(got.AutoPresets)+len(got.Profiles) != 0 ||
		got.Binds.Keys["F6"] != "killaura" || got.Modules["fastmine"].Enabled {
		t.Fatalf("after a failed restore: %+v", got)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, backupUndoFile)); string(now) != string(undo) {
		t.Fatal("a failed restore replaced the undo copy")
	}
}

func TestBackupWithADamagedPart(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	dir := backupProxy(t, p)
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := p.ExportBackup()
	if b.Macros != nil || len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "macros") || b.Binds == nil {
		t.Fatalf("export = macros %v, warnings %q, binds %v", b.Macros, b.Warnings, b.Binds)
	}
	full, err := ParseBackup([]byte(fullBackup))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RestoreBackup(full, []string{"macros"}); !errors.Is(err, ErrBackupBlocked) {
		t.Fatalf("restore over macros that cannot be kept: %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "macros.json")); string(raw) != "{oops" {
		t.Fatalf("the damaged file was replaced: %q", raw)
	}
	if _, err := p.RestoreBackup(full, []string{"binds"}); err != nil {
		t.Fatalf("other parts: %v", err)
	}
}

func TestRestoreChecksEveryPart(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	backupProxy(t, p)
	long := strings.Repeat(`{"name":"a","x":0,"y":0,"z":0},`, nav.MaxWaypointsPerTarget+1)
	for name, part := range map[string]string{
		"preset name":    `"presets":{"../x":{"modules":{}}}`,
		"key":            `"binds":{"keys":{"Hyper+Q":"killaura"}}`,
		"same key twice": `"binds":{"keys":{"ctrl+k":"killaura","Ctrl+K":"fly"}}`,
		"macro":          `"macros":[{"name":"x","steps":[]}]`,
		"waypoint name":  `"waypoints":{"realm:1":[{"name":""}]}`,
		"waypoint world": `"waypoints":{"":[]}`,
		"waypoint count": `"waypoints":{"realm:1":[` + strings.TrimSuffix(long, ",") + `]}`,
		"friend":         `"friends":["§a "]`,
		"mute":           `"mutes":["` + strings.Repeat("a", 65) + `"]`,
		"profile world":  `"profiles":{"../x":{"xray_preset":"all"}}`,
		"world's preset": `"auto_presets":{"realm:1":"../x"}`,
	} {
		b, err := ParseBackup([]byte(`{"version":1,` + part + `}`))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := p.RestoreBackup(b, nil); !errors.Is(err, ErrBadBackup) {
			t.Errorf("%s: err = %v, want ErrBadBackup", name, err)
		}
	}
}

func TestBackupsWhileThingsChange(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	backupProxy(t, p)
	b, err := ParseBackup([]byte(fullBackup))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 3)
	stop := time.Now().Add(300 * time.Millisecond)
	for _, work := range []func() error{
		func() error { _, err := p.RestoreBackup(b, nil); return err },
		func() error { _, err := p.BindKey("fly", "F3"); return err },
		func() error { p.ExportBackup(); return p.HackSet("fastmine", "level", "3") },
	} {
		go func() {
			var err error
			for err == nil && time.Now().Before(stop) {
				err = work()
			}
			done <- err
		}()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
