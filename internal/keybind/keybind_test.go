package keybind

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeCanonicalForms(t *testing.T) {
	for in, want := range map[string]string{
		"f6":                "F6",
		" ctrl + shift + k": "Ctrl+Shift+K",
		"Shift+Ctrl+K":      "Ctrl+Shift+K",
		"alt+x":             "Alt+X",
		"numpad5":           "Numpad5",
		"k":                 "K",
		"control+arrowup":   "Ctrl+Up",
		"`":                 "Backquote",
		"win+F12":           "Win+F12",
	} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestNormalizeRejectsBadCombos(t *testing.T) {
	for _, in := range []string{"", "ctrl", "ctrl+shift", "k+j", "escape", "Esc", "f99", "hyper+k", "ctrl++"} {
		if got, err := Normalize(in); err == nil {
			t.Errorf("Normalize(%q) = %q, want error", in, got)
		}
	}
}

func TestParseVirtualKeyCodes(t *testing.T) {
	cases := []struct {
		in   string
		vk   uint32
		mods Mod
	}{
		{"F6", 0x75, 0}, {"A", 0x41, 0}, {"Ctrl+Alt+1", 0x31, ModCtrl | ModAlt}, {"Numpad0", 0x60, 0}, {"F24", 0x87, 0},
	}
	for _, c := range cases {
		vk, mods, err := Parse(c.in)
		if err != nil || vk != c.vk || mods != c.mods {
			t.Errorf("Parse(%q) = %#x %v %v; want %#x %v", c.in, vk, mods, err, c.vk, c.mods)
		}
	}
}

func TestActionLine(t *testing.T) {
	for in, want := range map[string]string{"killaura": ".t killaura", ".xray outline": ".xray outline", " autowalk ": ".t autowalk", "": ""} {
		if got := ActionLine(in); got != want {
			t.Errorf("ActionLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoreDefaultsWhenFileMissing(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "binds.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := s.Snapshot()
	if b.Keys["F12"] != ".panic" || b.Keys["F9"] != "autowalk" || b.SneakDoubleTap != "autowalk" {
		t.Fatalf("defaults = %+v", b)
	}
	if a, ok := s.Lookup(0x7B, 0); !ok || a != ".panic" {
		t.Fatalf("Lookup(F12) = %q %v", a, ok)
	}
	if _, ok := s.Lookup(0x7B, ModCtrl); ok {
		t.Fatal("Ctrl+F12 must not match a plain F12 bind")
	}
}

func TestStoreBindMovesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "binds.json")
	s, _ := Open(path)
	key, err := s.Bind("killaura", "ctrl+k")
	if err != nil || key != "Ctrl+K" {
		t.Fatalf("Bind = %q %v", key, err)
	}
	if s.KeyFor("killaura") != "Ctrl+K" {
		t.Fatalf("killaura still on old key: %+v", s.Snapshot().Keys)
	}
	if _, ok := s.Snapshot().Keys["F6"]; ok {
		t.Fatal("old F6 bind for killaura was not removed")
	}
	// Taking over a key used by another action.
	if _, err := s.Bind("fly", "F12"); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Keys["F12"] != "fly" || s.KeyFor(".panic") != "" {
		t.Fatalf("F12 not taken over: %+v", s.Snapshot().Keys)
	}
	if err := s.SetSneakDoubleTap("killaura"); err != nil {
		t.Fatal(err)
	}
	re, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b := re.Snapshot()
	if b.Keys["Ctrl+K"] != "killaura" || b.Keys["F12"] != "fly" || b.SneakDoubleTap != "killaura" {
		t.Fatalf("reloaded = %+v", b)
	}
	if a, ok := re.Lookup(0x4B, ModCtrl); !ok || a != "killaura" {
		t.Fatalf("reloaded Lookup(Ctrl+K) = %q %v", a, ok)
	}
}

func TestStoreUnbindAndErrors(t *testing.T) {
	s, _ := Open("")
	if _, err := s.Bind("", "F1"); err == nil {
		t.Fatal("empty action accepted")
	}
	if _, err := s.Bind("fly", "ctrl"); err == nil {
		t.Fatal("modifier-only key accepted")
	}
	if _, err := s.Bind("killaura", ""); err != nil { // clearing
		t.Fatal(err)
	}
	if s.KeyFor("killaura") != "" || s.Bound(0x75) {
		t.Fatal("killaura not unbound")
	}
	if err := s.Unbind("F12"); err != nil || s.Bound(0x7B) {
		t.Fatalf("Unbind F12: %v", err)
	}
	if err := s.Unbind("nonsense"); err == nil {
		t.Fatal("bad key accepted by Unbind")
	}
}

func TestStoreIgnoresInvalidSavedKeysAndMovesCorruptFileAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binds.json")
	_ = os.WriteFile(path, []byte(`{"keys":{"f6":"killaura","bogus key":"fly","F7":""},"sneak_double_tap":""}`), 0o600)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Snapshot()
	if len(b.Keys) != 1 || b.Keys["F6"] != "killaura" || b.SneakDoubleTap != "" {
		t.Fatalf("cleaned binds = %+v", b)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{not json"), 0o600)
	s, err = Open(bad)
	if err != nil {
		t.Fatalf("corrupt file should be moved aside, got %v", err)
	}
	if s.Snapshot().Keys["F12"] != ".panic" {
		t.Fatal("corrupt file should fall back to defaults")
	}
	if _, err := s.Bind("fly", "F9"); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(bad + ".bad"); err != nil || string(kept) != "{not json" {
		t.Fatalf("corrupt file not kept intact: %q %v", kept, err)
	}
}

// A damaged file that cannot be moved aside must never be replaced by a save.
func TestStoreNeverWritesDamagedFileItCannotMove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "binds.json")
	damaged := []byte(`{"keys":{"F6":"killaura",}}`)
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".bad", 0o700); err != nil { // blocks the move aside
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".bad", "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err == nil || !strings.Contains(err.Error(), "binds.json") {
		t.Fatalf("damaged file error = %v", err)
	}
	if _, err := s.Bind("fly", "F9"); err != nil {
		t.Fatalf("bind after damaged load: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(damaged) {
		t.Fatalf("damaged binds file was overwritten: %q %v", got, err)
	}
}

func TestMatcherFiresOnceAndSwallowsWholePress(t *testing.T) {
	s, _ := Open("")
	inFront := true
	mods := Mod(0)
	m := &Matcher{Lookup: s.Lookup, Bound: s.Bound, IsTarget: func() bool { return inFront }, Mods: func() Mod { return mods }}

	a, sw := m.KeyDown(0x75) // F6
	if a != "killaura" || !sw {
		t.Fatalf("F6 down = %q %v", a, sw)
	}
	if a, sw = m.KeyDown(0x75); a != "" || !sw { // auto-repeat
		t.Fatalf("repeat = %q %v; want swallowed, no fire", a, sw)
	}
	if !m.KeyUp(0x75) {
		t.Fatal("release of a swallowed press must be swallowed too")
	}
	if a, sw = m.KeyDown(0x41); a != "" || sw { // unbound A passes through
		t.Fatalf("unbound A = %q %v", a, sw)
	}
	if m.KeyUp(0x41) {
		t.Fatal("unbound release swallowed")
	}

	inFront = false // MuMu not focused: bound keys pass through untouched
	if a, sw = m.KeyDown(0x75); a != "" || sw {
		t.Fatalf("F6 while unfocused = %q %v", a, sw)
	}
	m.KeyUp(0x75)

	inFront, mods = true, ModShift // Shift+F6 is not the F6 bind
	if a, sw = m.KeyDown(0x75); a != "" || sw {
		t.Fatalf("Shift+F6 = %q %v", a, sw)
	}
	m.KeyUp(0x75)
	if a, sw = m.KeyDown(0x10); a != "" || sw { // modifiers never fire or get swallowed
		t.Fatalf("Shift = %q %v", a, sw)
	}
}

func TestSneakDoubleTap(t *testing.T) {
	var d SneakDoubleTap
	seq := []struct {
		tick uint64
		held bool
		want bool
	}{
		{1, true, false}, {2, true, false}, {3, false, false}, // first press
		{6, true, true},                     // second press within 8 ticks: fire
		{7, false, false}, {9, true, false}, // a third press starts a new pair
		{10, false, false}, {30, true, false}, // too slow: re-arms instead
		{31, false, false}, {33, true, true},
	}
	for _, s := range seq {
		if got := d.Observe(s.tick, s.held); got != s.want {
			t.Fatalf("tick %d held=%v: got %v want %v", s.tick, s.held, got, s.want)
		}
	}
}

func TestSneakDoubleTapObservePress(t *testing.T) {
	var d SneakDoubleTap
	if d.ObservePress(1) {
		t.Fatal("first press fired")
	}
	// Back-to-back ticks (e.g. 1-tick touch taps) must fire on the second press.
	if !d.ObservePress(2) {
		t.Fatal("second press on next tick did not fire")
	}
	// Third press starts a fresh pair; 10 ticks later is still within default window.
	if d.ObservePress(10) {
		t.Fatal("third press fired")
	}
	if !d.ObservePress(20) {
		t.Fatal("press at +10 ticks did not fire")
	}
	// +11 ticks is outside default window (10) and re-arms instead.
	if d.ObservePress(30) || d.ObservePress(41) {
		t.Fatal("press outside 10-tick window fired")
	}
	if !d.ObservePress(45) {
		t.Fatal("re-armed second press did not fire")
	}
}
