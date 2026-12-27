package proxy

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/macro"

	"github.com/sandertv/gophertunnel/minecraft"
)

const nightMacros = `{"macros":[{"name":"n","steps":[
	{"type":"repeat","until_stopped":true,"steps":[{"type":"cmd","cmd":".preset load night"},{"type":"cmd","cmd":".preset load nightly"},{"type":"wait","ms":60000}]},
	{"type":"chat","message":".preset load night"}]}]}`

// renameProxy has a preset "night" that a key, the double sneak, a macro and a world use.
func renameProxy(t *testing.T) (*Proxy, string) {
	t.Helper()
	p := &Proxy{sessions: map[*session]struct{}{}}
	dir := backupProxy(t, p)
	if err := p.SavePreset("night"); err != nil {
		t.Fatal(err)
	}
	for line, key := range map[string]string{".preset load night": "F3", ".preset load nightly": "F4"} {
		if _, err := p.BindKey(line, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.SetSneakBind(".preset load night"); err != nil {
		t.Fatal(err)
	}
	p.SetAutoPresets(map[string]string{"realm:1": "night"})
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(nightMacros), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, dir
}

// uses says what the key, the double sneak, the macro's first step and the world load.
func uses(t *testing.T, p *Proxy, dir string) []string {
	t.Helper()
	binds, _, err := p.Keybinds()
	if err != nil {
		t.Fatal(err)
	}
	f, err := macro.LoadFile(filepath.Join(dir, "macros.json"))
	if err != nil {
		t.Fatal(err)
	}
	loop, chat := f.Macros[0].Steps[0], f.Macros[0].Steps[1]
	if binds.Keys["F4"] != ".preset load nightly" || loop.Steps[1].Cmd != ".preset load nightly" || chat.Message != ".preset load night" {
		t.Errorf("another line changed: F4 = %q, steps %+v", binds.Keys["F4"], f.Macros[0].Steps)
	}
	return []string{binds.Keys["F3"], binds.SneakDoubleTap, loop.Steps[0].Cmd, ".preset load " + p.AutoPresets()["realm:1"]}
}

func TestRenamePresetTakesItsKeysAndMacrosAlong(t *testing.T) {
	p, dir := renameProxy(t)
	if err := p.RenamePreset("night", "my dark"); err != nil {
		t.Fatal(err)
	}
	for i, line := range uses(t, p, dir) {
		if line != ".preset load my dark" {
			t.Errorf("use %d still says %q", i, line)
		}
	}
}

func TestRenamePresetDoesNotStopARunningMacro(t *testing.T) {
	p, dir := renameProxy(t)
	m := hack.NewManager(silentCtx{}, hack.NewWorld(minecraft.GameData{}), filepath.Join(dir, "hacks.json"), hack.All())
	m.Start()
	t.Cleanup(m.Stop)
	p.sessions[&session{hacks: m}] = struct{}{}
	if err := p.MacroRun("n"); err != nil {
		t.Fatal(err)
	}
	if err := p.RenamePreset("night", "dark"); err != nil {
		t.Fatal(err)
	}
	if st := p.MacroStatus(); len(st) != 1 || !st[0].Running {
		t.Errorf("macros after the rename: %+v", st)
	}
	uses(t, p, dir)
}

func TestARenameThatCannotFinishChangesNothing(t *testing.T) {
	p, dir := renameProxy(t)
	path := filepath.Join(dir, "macros.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.RenamePreset("night", "dark"); err == nil || !strings.Contains(err.Error(), "macros") {
		t.Fatalf("rename with macros that cannot be read: %v", err)
	}
	if names, err := p.ListPresets(); err != nil || len(names) != 1 || names[0] != "night" {
		t.Errorf("presets = %v %v", names, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "{oops" {
		t.Errorf("the damaged macros file was replaced: %q", raw)
	}
	if err := os.WriteFile(path, []byte(nightMacros), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, line := range uses(t, p, dir) {
		if line != ".preset load night" {
			t.Errorf("use %d says %q", i, line)
		}
	}
}

// A world may still name a preset that is long gone. A rename that fails must leave it alone.
func TestFailedRenameLeavesOtherWorldsAlone(t *testing.T) {
	p, dir := renameProxy(t)
	before := map[string]string{"realm:1": "night", "realm:2": "dark"}
	p.SetAutoPresets(before)
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.RenamePreset("night", "dark"); err == nil {
		t.Fatal("renamed although the macros could not be read")
	}
	if got := p.AutoPresets(); !maps.Equal(got, before) {
		t.Errorf("worlds load %v, want %v", got, before)
	}
}

func TestDeletingAPresetTakesItOffTheWorldsThatLoadIt(t *testing.T) {
	p, _ := renameProxy(t)
	if err := p.SavePreset("dark"); err != nil {
		t.Fatal(err)
	}
	p.SetAutoPresets(map[string]string{"realm:1": "night", "realm:2": "dark"})
	if err := p.DeletePreset("dark"); err != nil {
		t.Fatal(err)
	}
	if err := p.RenamePreset("night", "dark"); err != nil {
		t.Fatal(err)
	}
	if got, want := p.AutoPresets(), map[string]string{"realm:1": "dark"}; !maps.Equal(got, want) {
		t.Errorf("worlds load %v, want %v", got, want)
	}
	if err := p.DeletePreset("missing"); err == nil {
		t.Error("deleted a preset that does not exist")
	}
}
