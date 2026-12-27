package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func TestRestoreTakesTheWaypointLabelChoiceInTheRunningGame(t *testing.T) {
	profiles := profileStore(t)
	wps, err := nav.NewWaypointStore(filepath.Join(t.TempDir(), "w.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wps.Add("realm:5", "Home", 20, 64, 0, nav.DimensionOverworld); err != nil {
		t.Fatal(err)
	}
	gd := minecraft.GameData{EntityRuntimeID: 10, PlayerPosition: mgl32.Vec3{0, 64, 0}, UseBlockNetworkIDHashes: true}
	_, _, p := joinWithStores(t, gd, "realm:5", false, login.IdentityData{DisplayName: "T"}, profiles, wps)
	s := liveSession(t, p)
	p.SetDataDir(t.TempDir())
	drawn := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.syncBeaconsLocked(); err != nil {
			t.Error(err)
		}
		return len(s.beacons.active)
	}
	if drawn() != 1 {
		t.Fatal("setup: no label drawn")
	}

	restoreText(t, p, `{"version":1,"profiles":{"realm:5":{"xray_preset":"all","hide_waypoint_labels":true}}}`)
	if p.WorldBeaconsEnabled() || drawn() != 0 {
		t.Errorf("after the restore: labels on = %v, %d drawn", p.WorldBeaconsEnabled(), drawn())
	}
	if err := p.HackSetEnabled("daylight", true); err != nil {
		t.Fatal(err)
	}
	if got := profiles.Get("realm:5"); !got.HideWaypointLabels || !got.Daylight {
		t.Errorf("after the next change of a tool: %+v", got)
	}
	if _, err := p.UndoBackup(); err != nil {
		t.Fatal(err)
	}
	if !p.WorldBeaconsEnabled() || drawn() != 1 {
		t.Error("undo did not bring the labels back")
	}
}

// twoSessions is a proxy with two games running, such as an old one that has not gone yet after a reconnect.
func twoSessions(t *testing.T) (p *Proxy, dir string, sessions []*session) {
	t.Helper()
	p = &Proxy{sessions: map[*session]struct{}{}}
	dir = backupProxy(t, p)
	for range 2 {
		s := newSession()
		s.profiles, s.target, s.outlines, s.nav = p.profiles, Target{ID: "realm:5"}, xray.NewOutlineTracker(), nav.NewTracker()
		s.beaconsEnabled = true
		s.savedTools = s.toolProfileLocked()
		s.hacks = hack.NewManager(silentCtx{}, hack.NewWorld(minecraft.GameData{}), filepath.Join(dir, "hacks.json"), hack.All())
		s.hacks.Start()
		t.Cleanup(s.hacks.Stop)
		p.sessions[s] = struct{}{}
		sessions = append(sessions, s)
	}
	return p, dir, sessions
}

func TestRestoreReachesEverySession(t *testing.T) {
	p, dir, sessions := twoSessions(t)
	res := restoreText(t, p, `{"version":1,"mutes":["Loud"],
		"modules":{"fastmine":{"settings":{"level":"7"}},"teapot":{}},
		"macros":[{"name":"hi","steps":[{"type":"wait","ms":50}]}],
		"profiles":{"realm:5":{"xray_preset":"nether","hide_waypoint_labels":true}}}`)
	if res.Restored["modules"] != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "teapot") {
		t.Errorf("result = %+v, want one module and one warning", res)
	}
	for i, s := range sessions {
		if fm := s.hacks.SavedModules()["fastmine"]; fm.Settings["level"] != "7" {
			t.Errorf("session %d: fastmine = %+v", i, fm)
		}
		macros, _ := s.hacks.Module("macro")
		if st := macros.(*hack.MacroMod).Engine().Status(); len(st) != 1 || st[0].Name != "hi" {
			t.Errorf("session %d: macros = %+v", i, st)
		}
		log, _ := s.hacks.Module("chatlog")
		if got := log.(*hack.ChatLog).MutedPlayers(); !slices.Equal(got, []string{"Loud"}) {
			t.Errorf("session %d: mutes = %v", i, got)
		}
		s.mu.Lock()
		s.hudEnabled = true
		s.saveToolsLocked()
		s.mu.Unlock()
		if prof := p.profiles.Get("realm:5"); prof.XrayPreset != "nether" || !prof.HideWaypointLabels {
			t.Errorf("session %d saved over the restored world tools: %+v", i, prof)
		}
	}
	for i, s := range sessions {
		s.hacks.Stop()
		saved, err := hack.SavedModulesFile(filepath.Join(dir, "hacks.json"))
		if err != nil || saved["fastmine"].Settings["level"] != "7" {
			t.Errorf("session %d wrote over the restore on leaving: %+v %v", i, saved["fastmine"], err)
		}
	}
}

func TestRestoreWithOneSessionAlreadyGone(t *testing.T) {
	p, dir, sessions := twoSessions(t)
	const text = `{"version":1,"modules":{"fastmine":{"settings":{"level":"%"}}}}`
	sessions[0].hacks.Stop()
	restoreText(t, p, strings.Replace(text, "%", "7", 1))
	if got := sessions[1].hacks.SavedModules()["fastmine"].Settings["level"]; got != "7" {
		t.Errorf("the session that is left has level %q", got)
	}
	sessions[1].hacks.Stop()
	restoreText(t, p, strings.Replace(text, "%", "4", 1))
	if saved, err := hack.SavedModulesFile(filepath.Join(dir, "hacks.json")); err != nil || saved["fastmine"].Settings["level"] != "4" {
		t.Errorf("offline: %+v %v", saved["fastmine"], err)
	}
}

func TestRestoreWaitsForTheJobsOfEverySession(t *testing.T) {
	p, dir, sessions := twoSessions(t)
	raw := `{"macros":[{"name":"loop","steps":[{"type":"repeat","until_stopped":true,"steps":[{"type":"wait","ms":100}]}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := ParseBackup([]byte(`{"version":1,"friends":["Alex"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range sessions {
		mod, _ := s.hacks.Module("macro")
		mm := mod.(*hack.MacroMod)
		if err := errors.Join(mm.Reload(), mm.Run("loop")); err != nil {
			t.Fatal(err)
		}
		if _, err := p.RestoreBackup(b, nil); !errors.Is(err, ErrBackupBlocked) {
			t.Errorf("a job in session %d: %v", i, err)
		}
		mm.Engine().StopAll()
	}
}

func TestRestoreRefusesAWaypointOutsideTheWorld(t *testing.T) {
	p := &Proxy{sessions: map[*session]struct{}{}}
	backupProxy(t, p)
	for _, place := range []string{`"dimension":99`, `"x":3e8`} {
		b, err := ParseBackup([]byte(`{"version":1,"waypoints":{"realm:1":[{"name":"Base",` + place + `}]}}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.RestoreBackup(b, nil); !errors.Is(err, ErrBadBackup) || !strings.Contains(err.Error(), "Base") {
			t.Errorf("%s: %v", place, err)
		}
	}
}
