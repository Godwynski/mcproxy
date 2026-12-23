package hack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// mgrTestMod is a minimal test-only module used by manager_test.go.
type mgrTestMod struct {
	*Base
	speed *FloatSetting
	count *IntSetting
	mode  *EnumSetting
	flag  *BoolSetting

	clientCalls int
	serverCalls int
	disableCnt  int
	enableErr   error
	onClient    func(pk packet.Packet) (packet.Packet, bool)
	onServer    func(pk packet.Packet) (packet.Packet, bool)
}

func newMgrTestMod(id, name, cat string) *mgrTestMod {
	b := NewBase(id, name, cat, "Test module "+name)
	return &mgrTestMod{
		Base:  b,
		speed: b.Float("speed", "Speed", 10, 1, 50, 0.5),
		count: b.Int("count", "Count", 5, 0, 20),
		mode:  b.Enum("mode", "Mode", "Fast", "Fast", "Safe"),
		flag:  b.Bool("flag", "Flag", false),
	}
}

func (m *mgrTestMod) OnEnable(Ctx, *World) error { return m.enableErr }

func (m *mgrTestMod) OnDisable(Ctx, *World) error {
	m.disableCnt++
	return nil
}

func (m *mgrTestMod) OnClientPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	m.clientCalls++
	if m.onClient != nil {
		return m.onClient(pk)
	}
	return pk, false
}

func (m *mgrTestMod) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	m.serverCalls++
	if m.onServer != nil {
		return m.onServer(pk)
	}
	return pk, false
}

func TestManagerAllSorted(t *testing.T) {
	mods := All()
	if len(mods) == 0 {
		t.Fatalf("All() returned empty slice")
	}
	catOrder := map[string]int{}
	for i, c := range Categories {
		catOrder[c] = i
	}
	foundAutoSprint := false
	for i, mod := range mods {
		if mod.ID() == "autosprint" {
			foundAutoSprint = true
		}
		if i == 0 {
			continue
		}
		prev := mods[i-1]
		ci, cj := catOrder[prev.Category()], catOrder[mod.Category()]
		if ci > cj || (ci == cj && prev.Name() > mod.Name()) {
			t.Fatalf("All() out of order at %d: %s/%s before %s/%s", i, prev.Category(), prev.Name(), mod.Category(), mod.Name())
		}
	}
	if !foundAutoSprint {
		t.Fatalf("All() did not include autosprint")
	}
}

func TestManagerHandleClientServerDropAndReplace(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	first := newMgrTestMod("first", "Alpha", CatCombat)
	second := newMgrTestMod("second", "Beta", CatCombat)
	m := NewManager(ctx, w, "", []Module{first, second})

	// Disabled modules must not be called.
	in := &packet.Text{Message: "hello"}
	out, drop := m.HandleClient(in)
	if drop || out != in || first.clientCalls != 0 || second.clientCalls != 0 {
		t.Fatalf("disabled modules called on HandleClient: drop=%v c1=%d c2=%d", drop, first.clientCalls, second.clientCalls)
	}
	out, drop = m.HandleServer(in)
	if drop || out != in || first.serverCalls != 0 || second.serverCalls != 0 {
		t.Fatalf("disabled modules called on HandleServer: drop=%v s1=%d s2=%d", drop, first.serverCalls, second.serverCalls)
	}

	// Enable both; first replaces packet, second observes replacement.
	_ = m.SetEnabled("first", true)
	_ = m.SetEnabled("second", true)

	replaced := &packet.Text{Message: "rewritten"}
	first.onClient = func(pk packet.Packet) (packet.Packet, bool) { return replaced, false }
	var secondSaw packet.Packet
	second.onClient = func(pk packet.Packet) (packet.Packet, bool) { secondSaw = pk; return pk, false }

	out, drop = m.HandleClient(in)
	if drop || out != replaced || secondSaw != replaced {
		t.Fatalf("replace failed: drop=%v out=%v secondSaw=%v", drop, out, secondSaw)
	}

	// Server drop stops downstream modules and returns (nil, true).
	first.onServer = func(pk packet.Packet) (packet.Packet, bool) { return nil, true }
	second.serverCalls = 0
	out, drop = m.HandleServer(in)
	if !drop || out != nil || second.serverCalls != 0 {
		t.Fatalf("drop failed: drop=%v out=%v second.serverCalls=%d", drop, out, second.serverCalls)
	}
}

func TestManagerCommands(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	as := NewAutoSprint()
	m := NewManager(ctx, w, "", []Module{as})

	handled, err := m.Command(".t autosprint")
	if !handled || err != nil || !as.Enabled() {
		t.Fatalf(".t autosprint: handled=%v err=%v enabled=%v", handled, err, as.Enabled())
	}

	handled, err = m.Command(".autosprint")
	if !handled || err != nil || as.Enabled() {
		t.Fatalf(".autosprint toggle off: handled=%v err=%v enabled=%v", handled, err, as.Enabled())
	}

	ctx.said = nil
	handled, err = m.Command(".set autosprint nope 1")
	if !handled || err != nil {
		t.Fatalf(".set unknown setting: handled=%v err=%v", handled, err)
	}
	if len(ctx.said) == 0 || !strings.Contains(strings.ToLower(ctx.said[0]), "no setting") {
		t.Fatalf("expected unknown-setting error in Say, got %v", ctx.said)
	}

	ctx.said = nil
	handled, err = m.Command(".info autosprint")
	if !handled || err != nil {
		t.Fatalf(".info autosprint: handled=%v err=%v", handled, err)
	}
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "AutoSprint") || !strings.Contains(ctx.said[0], "autosprint") {
		t.Fatalf("unexpected .info output: %v", ctx.said)
	}

	handled, err = m.Command(".definitelynotacommand")
	if handled || err != nil {
		t.Fatalf("unknown command: handled=%v err=%v, want false, nil", handled, err)
	}
}

func TestModuleCommandTakesOnAndOff(t *testing.T) {
	ctx := &fakeCtx{}
	as := NewAutoSprint()
	m := NewManager(ctx, testWorld(), "", []Module{as})
	for _, step := range []struct {
		line string
		on   bool
		said string
	}{
		{".autosprint on", true, "AutoSprint §aON"},
		{".autosprint ON", true, "AutoSprint is already ON."},
		{".t autosprint off", false, "AutoSprint §cOFF"},
		{".t auto sprint off", false, "AutoSprint is already OFF."},
		{".t auto sprint", true, "AutoSprint §aON"},
		{".autosprint maybe", true, "Usage: .autosprint [on|off], or .autosprint <setting> <value>   (see .info autosprint)"},
		{".t nothere on", true, `unknown module "nothere"`},
	} {
		ctx.said = nil
		if handled, err := m.Command(step.line); !handled || err != nil {
			t.Fatalf("%s: handled=%v err=%v", step.line, handled, err)
		}
		if as.Enabled() != step.on || len(ctx.said) != 1 || ctx.said[0] != step.said {
			t.Errorf("%s: on=%v said=%q, want on=%v said=%q", step.line, as.Enabled(), ctx.said, step.on, step.said)
		}
	}
}

// Modules with commands of their own answered ".blockesp on" with their usage text.
func TestOnAndOffWorkForModulesWithTheirOwnCommands(t *testing.T) {
	ctx := &fakeCtx{}
	m := NewManager(ctx, testWorld(), "", []Module{NewBlockESP(), NewAutoTunnel(), NewSurface()})
	say := func(line string) string {
		t.Helper()
		ctx.said = nil
		if handled, err := m.Command(line); !handled || err != nil {
			t.Fatalf("%s: handled=%v err=%v", line, handled, err)
		}
		return strings.Join(ctx.said, "\n")
	}
	if got := say(".blockesp on"); got != "BlockESP §aON" {
		t.Errorf(".blockesp on: %q", got)
	}
	if got := say(".blockesp off"); got != "BlockESP §cOFF" {
		t.Errorf(".blockesp off: %q", got)
	}
	for _, line := range []string{".blockesp off", ".autotunnel off", ".surface off"} {
		if got := say(line); !strings.HasSuffix(got, "is already OFF.") {
			t.Errorf("%s: %q", line, got)
		}
	}
	// Their own commands still reach them.
	say(".blockesp furnaces")
	if got := say(".blockesp list"); !strings.Contains(got, "furnaces") {
		t.Errorf("furnaces are shown but not listed: %q", got)
	}
	if got := say(".blockesp what"); !strings.Contains(got, "add <block>") {
		t.Errorf("unknown word: %q", got)
	}
}

func TestSwitchingOnSaysWhenThereIsNothingToTarget(t *testing.T) {
	ctx := &fakeCtx{}
	tr, esp := NewTracers(), NewESP()
	m := NewManager(ctx, testWorld(), "", []Module{tr, esp, NewAutoSprint()})
	reply := func(id string) string {
		t.Helper()
		ctx.said = nil
		if err := m.SetEnabled(id, true); err != nil {
			t.Fatal(err)
		}
		_ = m.SetEnabled(id, false)
		return ctx.said[0]
	}
	if got := reply("tracers"); got != "Tracers §aON" {
		t.Errorf("default Tracers said %q", got)
	}
	tr.who.players.Value = false
	if got := reply("tracers"); !strings.Contains(got, "nothing to do") {
		t.Errorf("Tracers without targets said %q", got)
	}
	esp.who.players.Value, esp.who.hostile.Value, esp.who.passive.Value, esp.items.Value = false, false, false, true
	if got := reply("esp"); got != "ESP §aON" {
		t.Errorf("ESP for items only said %q", got)
	}
	if got := reply("autosprint"); got != "AutoSprint §aON" {
		t.Errorf("a module without targets said %q", got)
	}
}

func TestManagerReportsModulesThatWillNotStart(t *testing.T) {
	ctx := &fakeCtx{}
	bad := newMgrTestMod("alpha", "Alpha", CatCombat)
	bad.enableErr = errors.New("no structure file")
	path := filepath.Join(t.TempDir(), "hacks.json")
	m := NewManager(ctx, testWorld(), path, []Module{bad})

	for name, start := range map[string]func() error{
		"SetEnabled": func() error { return m.SetEnabled("alpha", true) },
		"Toggle":     func() error { return m.Toggle("alpha") },
	} {
		ctx.said = nil
		if err := start(); err == nil || !strings.Contains(err.Error(), "Alpha: no structure file") {
			t.Fatalf("%s error = %v", name, err)
		}
		if bad.Enabled() || len(ctx.said) != 1 {
			t.Fatalf("%s: enabled=%v said=%v, want off and told once", name, bad.Enabled(), ctx.said)
		}
	}
	// A typed command replies once and must not return an error: that would end the game session.
	for _, line := range []string{".alpha", ".t alpha"} {
		ctx.said = nil
		if handled, err := m.Command(line); !handled || err != nil || len(ctx.said) != 1 {
			t.Fatalf("%s: handled=%v err=%v said=%v", line, handled, err, ctx.said)
		}
	}

	// Loading a preset reports it as a warning.
	bad.enableErr = nil
	if err := m.SetEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}
	if err := m.SavePreset("p"); err != nil {
		t.Fatal(err)
	}
	_ = m.SetEnabled("alpha", false)
	bad.enableErr = errors.New("no structure file")
	if warnings, err := m.LoadPreset("p"); err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "Alpha") {
		t.Fatalf("LoadPreset warnings=%v err=%v", warnings, err)
	}
}

func TestSetCommandRepliesWithTheStoredValue(t *testing.T) {
	ctx := &fakeCtx{}
	m := NewManager(ctx, testWorld(), "", []Module{newMgrTestMod("alpha", "Alpha", CatCombat)})
	for line, want := range map[string]string{
		".set alpha count 999":  "alpha.count = 20 (0 to 20)",
		".alpha SPEED 0":        "alpha.speed = 1 (1 to 50)",
		".set alpha mode safe":  "alpha.mode = Safe",
		".set alpha count many": "",
	} {
		ctx.said = nil
		if handled, err := m.Command(line); !handled || err != nil || len(ctx.said) != 1 {
			t.Fatalf("%s: handled=%v err=%v said=%v", line, handled, err, ctx.said)
		}
		if want != "" && ctx.said[0] != want {
			t.Errorf("%s replied %q, want %q", line, ctx.said[0], want)
		}
	}
}

func TestManagerSettingsValidationAndClamping(t *testing.T) {
	mod := newMgrTestMod("cfg", "Cfg", CatOther)

	// Float clamps low and high, rejects garbage.
	if err := mod.speed.Set("-5"); err != nil || mod.speed.Value != 1 {
		t.Fatalf("float low clamp: err=%v val=%v, want 1", err, mod.speed.Value)
	}
	if err := mod.speed.Set("999"); err != nil || mod.speed.Value != 50 {
		t.Fatalf("float high clamp: err=%v val=%v, want 50", err, mod.speed.Value)
	}
	if err := mod.speed.Set("NaN"); err == nil {
		t.Fatalf("float accepted NaN")
	}

	// Int clamps low and high, rejects garbage.
	if err := mod.count.Set("-10"); err != nil || mod.count.Value != 0 {
		t.Fatalf("int low clamp: err=%v val=%v, want 0", err, mod.count.Value)
	}
	if err := mod.count.Set("100"); err != nil || mod.count.Value != 20 {
		t.Fatalf("int high clamp: err=%v val=%v, want 20", err, mod.count.Value)
	}
	if err := mod.count.Set("abc"); err == nil {
		t.Fatalf("int accepted garbage")
	}

	// Enum is case-insensitive and rejects unknown options.
	if err := mod.mode.Set("sAfE"); err != nil || mod.mode.Value != "Safe" {
		t.Fatalf("enum case-insensitive: err=%v val=%q, want Safe", err, mod.mode.Value)
	}
	if err := mod.mode.Set("turbo"); err == nil {
		t.Fatalf("enum accepted invalid option")
	}

	// Bool rejects garbage and accepts valid values.
	if err := mod.flag.Set("maybe"); err == nil {
		t.Fatalf("bool accepted garbage")
	}
	if err := mod.flag.Set("on"); err != nil || !mod.flag.Value {
		t.Fatalf("bool on: err=%v val=%v", err, mod.flag.Value)
	}
}

func TestManagerPersistenceRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")

	mod1 := newMgrTestMod("persist", "Persist", CatOther)
	m1 := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoSprint(), mod1})
	m1.Start()
	if err := m1.SetEnabled("persist", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if err := m1.Set("persist", "speed", "37.5"); err != nil {
		t.Fatalf("Set speed: %v", err)
	}
	if err := m1.Set("persist", "mode", "safe"); err != nil {
		t.Fatalf("Set mode: %v", err)
	}
	m1.Stop()

	// Late calls (e.g. from the website) after the session ended are refused and must not
	// overwrite the saved file with the forced-off state.
	if err := m1.SetEnabled("persist", false); err == nil {
		t.Fatal("SetEnabled after Stop succeeded")
	}
	if err := m1.Toggle("persist"); err == nil {
		t.Fatal("Toggle after Stop succeeded")
	}
	if err := m1.Set("persist", "speed", "1"); err == nil {
		t.Fatal("Set after Stop succeeded")
	}
	m1.Panic()

	mod2 := newMgrTestMod("persist", "Persist", CatOther)
	m2 := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoSprint(), mod2})
	m2.Start()
	defer m2.Stop()

	if !mod2.Enabled() {
		t.Fatalf("reloaded module not enabled")
	}
	if mod2.speed.Value != 37.5 {
		t.Fatalf("reloaded speed = %v, want 37.5", mod2.speed.Value)
	}
	if mod2.mode.Value != "Safe" {
		t.Fatalf("reloaded mode = %q, want Safe", mod2.mode.Value)
	}
}

func TestManagerPanicAndHookRecovery(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	as := NewAutoSprint()
	buggy := newMgrTestMod("buggy", "Buggy", CatOther)
	buggy.onClient = func(packet.Packet) (packet.Packet, bool) { panic("boom") }

	m := NewManager(ctx, w, "", []Module{as, buggy})
	_ = m.SetEnabled("autosprint", true)
	_ = m.SetEnabled("buggy", true)

	// Hook panic must not crash and must report via Say.
	ctx.said = nil
	in := &packet.Text{Message: "test"}
	out, drop := m.HandleClient(in)
	if drop || out != in {
		t.Fatalf("panicking hook altered packet: out=%v drop=%v", out, drop)
	}
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "panic: boom") {
		t.Fatalf("expected panic reported via Say, got %v", ctx.said)
	}

	// Manager.Panic disables all enabled modules and calls OnDisable.
	m.Panic()
	if as.Enabled() || buggy.Enabled() {
		t.Fatalf("Panic left modules enabled: as=%v buggy=%v", as.Enabled(), buggy.Enabled())
	}
	if buggy.disableCnt != 1 {
		t.Fatalf("buggy OnDisable count = %d, want 1", buggy.disableCnt)
	}
}

func TestManagerClickGUIForms(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := newMgrTestMod("slidermod", "SliderMod", CatCombat)
	as := NewAutoSprint()
	m := NewManager(ctx, w, "", []Module{as, mod})

	if err := m.OpenGUI(0); err != nil {
		t.Fatalf("OpenGUI: %v", err)
	}
	reqs := sentTo[*packet.ModalFormRequest](ctx.toClient)
	if len(reqs) != 1 {
		t.Fatalf("OpenGUI sent %d forms, want 1", len(reqs))
	}
	if reqs[0].FormID < FormIDBase || !m.OwnsForm(reqs[0].FormID) {
		t.Fatalf("FormID = %#x, want >= %#x", reqs[0].FormID, FormIDBase)
	}

	// Click "0" -> opens first category (Combat, since Combat precedes Movement).
	if err := m.HandleForm(&packet.ModalFormResponse{
		FormID:       reqs[0].FormID,
		ResponseData: protocol.Option([]byte("0")),
	}); err != nil {
		t.Fatalf("HandleForm category: %v", err)
	}
	reqs = sentTo[*packet.ModalFormRequest](ctx.toClient)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 forms after picking category, got %d", len(reqs))
	}
	var catForm map[string]any
	if err := json.Unmarshal(reqs[1].FormData, &catForm); err != nil {
		t.Fatalf("unmarshal category form: %v", err)
	}
	if catForm["title"] != CatCombat {
		t.Fatalf("first category title = %v, want %q", catForm["title"], CatCombat)
	}

	// Click "0" -> opens SliderMod custom form.
	if err := m.HandleForm(&packet.ModalFormResponse{
		FormID:       reqs[1].FormID,
		ResponseData: protocol.Option([]byte("0")),
	}); err != nil {
		t.Fatalf("HandleForm module: %v", err)
	}
	reqs = sentTo[*packet.ModalFormRequest](ctx.toClient)
	if len(reqs) != 3 {
		t.Fatalf("expected 3 forms after picking module, got %d", len(reqs))
	}
	var modForm map[string]any
	if err := json.Unmarshal(reqs[2].FormData, &modForm); err != nil {
		t.Fatalf("unmarshal module form: %v", err)
	}
	if modForm["type"] != "custom_form" || modForm["title"] != "SliderMod" {
		t.Fatalf("unexpected module form: type=%v title=%v", modForm["type"], modForm["title"])
	}

	// Submit custom form: [label=null, enabled=true, speed=33.5, count=12, modeIdx=1 ("Safe"), flag=true].
	resp := []byte(`[null, true, 33.5, 12, 1, true]`)
	if err := m.HandleForm(&packet.ModalFormResponse{
		FormID:       reqs[2].FormID,
		ResponseData: protocol.Option(resp),
	}); err != nil {
		t.Fatalf("HandleForm submit: %v", err)
	}
	if !mod.Enabled() {
		t.Fatalf("custom form did not enable module")
	}
	if mod.speed.Value != 33.5 {
		t.Fatalf("slider speed = %v, want 33.5", mod.speed.Value)
	}
	if mod.count.Value != 12 {
		t.Fatalf("slider count = %v, want 12", mod.count.Value)
	}
	if mod.mode.Value != "Safe" {
		t.Fatalf("dropdown mode = %q, want Safe", mod.mode.Value)
	}
	if !mod.flag.Value {
		t.Fatalf("toggle flag = false, want true")
	}
}

func TestAutoSprintBehavior(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	as := NewAutoSprint()
	m := NewManager(ctx, w, "", []Module{as})
	_ = m.SetEnabled("autosprint", true)

	// Forward input gets StartSprinting + Sprinting.
	fwd := authInput(mgl32.Vec3{0, 64 + EyeHeight, 0}, 1, packet.InputFlagUp)
	out, drop := m.HandleClient(fwd)
	if drop {
		t.Fatalf("AutoSprint dropped forward input")
	}
	p := out.(*packet.PlayerAuthInput)
	if !p.InputData.Load(packet.InputFlagStartSprinting) || !p.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("forward input missing StartSprinting/Sprinting")
	}

	// Sneaking forward input does NOT sprint (and stops sprinting).
	sneak := authInput(mgl32.Vec3{0, 64 + EyeHeight, 0}, 2, packet.InputFlagUp, packet.InputFlagSneaking)
	out, drop = m.HandleClient(sneak)
	if drop {
		t.Fatalf("AutoSprint dropped sneak input")
	}
	p = out.(*packet.PlayerAuthInput)
	if p.InputData.Load(packet.InputFlagStartSprinting) || p.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("sneaking input should not sprint")
	}
	if !p.InputData.Load(packet.InputFlagStopSprinting) {
		t.Fatalf("sneaking input should set StopSprinting after sprinting")
	}

	// Fresh sneaking input from non-sprinting state also does not sprint.
	sneak2 := authInput(mgl32.Vec3{0, 64 + EyeHeight, 0}, 3, packet.InputFlagUp, packet.InputFlagSneaking)
	out, _ = m.HandleClient(sneak2)
	p = out.(*packet.PlayerAuthInput)
	if p.InputData.Load(packet.InputFlagStartSprinting) || p.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("fresh sneaking input should not sprint")
	}
}

func TestDefaultInfosDescribeEveryModuleWithDefaults(t *testing.T) {
	infos := DefaultInfos()
	if len(infos) != len(All()) {
		t.Fatalf("got %d infos for %d modules", len(infos), len(All()))
	}
	byID := map[string]Info{}
	for _, in := range infos {
		if in.Enabled {
			t.Fatalf("%s enabled by default", in.ID)
		}
		byID[in.ID] = in
	}
	ka, ok := byID["killaura"]
	if !ok || ka.Category != CatCombat || ka.Settings["hostile"] != "true" || ka.Settings["players"] != "false" || ka.Settings["passive"] != "false" || ka.Settings["range"] == "" {
		t.Fatalf("killaura defaults wrong: %+v", ka)
	}
	if byID["esp"].Settings["walls"] == "" {
		t.Fatalf("esp walls setting missing: %+v", byID["esp"].Settings)
	}
}

func TestTransientModulesStartOffButKeepSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	fc1 := NewFreecam()
	m1 := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoSprint(), fc1})
	m1.Start()
	if err := m1.SetEnabled("autosprint", true); err != nil {
		t.Fatal(err)
	}
	if err := m1.SetEnabled("freecam", true); err != nil {
		t.Fatal(err)
	}
	if err := m1.Set("freecam", "speed", "0.25"); err != nil {
		t.Fatal(err)
	}
	m1.Stop()

	fc2, as2 := NewFreecam(), NewAutoSprint()
	ctx := &fakeCtx{}
	m2 := NewManager(ctx, testWorld(), path, []Module{as2, fc2})
	m2.Start()
	defer m2.Stop()
	if fc2.Enabled() {
		t.Fatal("freecam must start off on a new join")
	}
	if len(sentTo[*packet.SetPlayerGameType](ctx.toClient)) != 0 {
		t.Fatal("freecam sent spectator mode on join")
	}
	if fc2.speed.Value != 0.25 {
		t.Fatalf("freecam speed = %v, want saved 0.25", fc2.speed.Value)
	}
	if !as2.Enabled() {
		t.Fatal("normal modules must still come back on")
	}
}

type cmdTestMod struct {
	*mgrTestMod
	got []string
}

func (c *cmdTestMod) Commands() []string { return []string{".wp", ".waypoint"} }
func (c *cmdTestMod) HandleCommand(ctx Ctx, _ *World, cmd string, args []string) error {
	if len(args) > 0 && args[0] == "bad" {
		return errors.New("bad waypoint")
	}
	c.got = append(c.got, cmd+" "+strings.Join(args, " "))
	return nil
}

func TestManagerRoutesModuleCommands(t *testing.T) {
	ctx := &fakeCtx{}
	mod := &cmdTestMod{mgrTestMod: newMgrTestMod("waypoints", "Waypoints", CatOther)}
	m := NewManager(ctx, testWorld(), "", []Module{mod})

	// Works while the module is disabled, and through any alias.
	for _, line := range []string{".wp add home", ".WAYPOINT list"} {
		if handled, err := m.Command(line); !handled || err != nil {
			t.Fatalf("%q: handled=%v err=%v", line, handled, err)
		}
	}
	if len(mod.got) != 2 || mod.got[0] != ".wp add home" || mod.got[1] != ".waypoint list" {
		t.Fatalf("module got %q", mod.got)
	}
	if mod.Enabled() {
		t.Fatal("a module command toggled the module")
	}
	// Errors are told to the player, not returned.
	if handled, err := m.Command(".wp bad"); !handled || err != nil {
		t.Fatalf("error path: handled=%v err=%v", handled, err)
	}
	if len(ctx.said) != 1 || ctx.said[0] != "bad waypoint" {
		t.Fatalf("error not shown to player: %q", ctx.said)
	}
	// Unknown commands still fall through.
	if handled, _ := m.Command(".nothere"); handled {
		t.Fatal("claimed an unknown command")
	}
}

func TestInfoExposesTextSettingsAsTextControls(t *testing.T) {
	in := infoOf(NewChatLog())
	for _, c := range in.Controls {
		if c.ID == "muted_words" {
			if c.Type != "text" {
				t.Fatalf("muted_words control type = %q, want text", c.Type)
			}
			return
		}
	}
	t.Fatal("muted_words control missing")
}

// A module panic must reach the log with its stack, not only a one-line chat message.
func TestSafeCallLogsPanicStack(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	err := safeCall(func() error {
		var xs []int
		_ = xs[3]
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "index out of range") {
		t.Fatalf("err = %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "module panic") || !strings.Contains(out, "TestSafeCallLogsPanicStack") {
		t.Fatalf("log lacks the panic stack: %s", out)
	}
}

// Web handlers (e.g. Proxy.MacroRun) read Enabled without the manager lock while the tick
// goroutine toggles modules. Run with -race to check.
func TestEnabledReadableWhileToggled(t *testing.T) {
	mod := NewAutoSprint()
	m := NewManager(&fakeCtx{}, testWorld(), "", []Module{mod})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			_ = mod.Enabled()
		}
	}()
	for i := range 200 {
		if err := m.SetEnabled("autosprint", i%2 == 0); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}

type panicLifecycleMod struct {
	*Base
	onTick       func(Ctx, *World) error
	onDisable    func(Ctx, *World) error
	onSessionEnd func()
	onCommand    func(Ctx, *World, string, []string) error
	cmds         []string
}

func (p *panicLifecycleMod) OnTick(ctx Ctx, w *World) error {
	if p.onTick != nil {
		return p.onTick(ctx, w)
	}
	return nil
}

func (p *panicLifecycleMod) OnDisable(ctx Ctx, w *World) error {
	if p.onDisable != nil {
		return p.onDisable(ctx, w)
	}
	return nil
}

func (p *panicLifecycleMod) sessionClose() {
	if p.onSessionEnd != nil {
		p.onSessionEnd()
	}
}

func (p *panicLifecycleMod) Commands() []string { return p.cmds }

func (p *panicLifecycleMod) HandleCommand(ctx Ctx, w *World, cmd string, args []string) error {
	if p.onCommand != nil {
		return p.onCommand(ctx, w, cmd, args)
	}
	return nil
}

type panicFlushMod struct {
	*Base
	flushed bool
	doPanic bool
}

func (p *panicFlushMod) Flush() error {
	p.flushed = true
	if p.doPanic {
		panic("flush boom")
	}
	return nil
}

func TestManagerFaultIsolationTickStopCommandAndForms(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	var siblingTicked, siblingDisabled, siblingClosed bool

	bad := &panicLifecycleMod{
		Base: NewBase("bad", "Bad", CatCombat, "panics"),
		cmds: []string{".badcmd"},
		onTick: func(Ctx, *World) error {
			panic("tick boom")
		},
		onDisable: func(Ctx, *World) error {
			panic("disable boom")
		},
		onSessionEnd: func() {
			panic("close boom")
		},
		onCommand: func(Ctx, *World, string, []string) error {
			panic("cmd boom")
		},
	}
	badFlush := &panicFlushMod{Base: NewBase("badflush", "BadFlush", CatCombat, "panics"), doPanic: true}
	good := &panicLifecycleMod{
		Base: NewBase("good", "Good", CatOther, "healthy"),
		onTick: func(Ctx, *World) error {
			siblingTicked = true
			return nil
		},
		onDisable: func(Ctx, *World) error {
			siblingDisabled = true
			return nil
		},
		onSessionEnd: func() {
			siblingClosed = true
		},
	}
	goodFlush := &panicFlushMod{Base: NewBase("goodflush", "GoodFlush", CatOther, "healthy")}

	m := NewManager(ctx, w, "", []Module{bad, badFlush, good, goodFlush})
	if err := m.SetEnabled("bad", true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("good", true); err != nil {
		t.Fatal(err)
	}

	// OnTick panic must not kill the tick, deadlock m.mu, or skip sibling ticks.
	m.tickOnce()
	if !siblingTicked {
		t.Fatal("sibling OnTick did not run after bad module panicked")
	}
	if m.tickGID.Load() != 0 {
		t.Fatalf("tickGID leaked after tickOnce: %d", m.tickGID.Load())
	}

	// HandleCommand panic must be caught and reported via Say.
	ctx.said = nil
	handled, err := m.Command(".badcmd")
	if !handled || err != nil {
		t.Fatalf("Command(.badcmd) = handled=%v err=%v", handled, err)
	}
	if said := ctx.saidCopy(); len(said) == 0 || !strings.Contains(said[0], "cmd boom") {
		t.Fatalf("expected command panic reported in Say, got %v", said)
	}

	// ClickGUI handler panic must be returned as an error instead of crashing.
	if err := m.sendForm(map[string]string{"type": "form"}, func([]byte) error {
		panic("form boom")
	}, nil, 0); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	fid := m.formID
	m.mu.Unlock()
	if err := m.HandleForm(&packet.ModalFormResponse{
		FormID:       fid,
		ResponseData: protocol.Option([]byte("0")),
	}); err == nil || !strings.Contains(err.Error(), "form boom") {
		t.Fatalf("expected form panic error, got %v", err)
	}

	// ClickGUI UserBusy reopen AfterFunc panic must not crash the process.
	var reopened atomic.Bool
	if err := m.sendForm(map[string]string{"type": "form"}, func([]byte) error {
		return nil
	}, func(int) error {
		reopened.Store(true)
		panic("reopen boom")
	}, 1); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	fid = m.formID
	m.mu.Unlock()
	if err := m.HandleForm(&packet.ModalFormResponse{
		FormID:       fid,
		CancelReason: protocol.Option(uint8(packet.ModalFormCancelReasonUserBusy)),
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !reopened.Load() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !reopened.Load() {
		t.Fatal("reopen callback did not fire")
	}

	// Stop must isolate panicking OnDisable, sessionClose, and Flush so siblings still clean up.
	m.Stop()
	if !siblingDisabled || !siblingClosed || !goodFlush.flushed || !badFlush.flushed {
		t.Fatalf("Stop skipped sibling cleanup: disabled=%v closed=%v goodFlush=%v badFlush=%v",
			siblingDisabled, siblingClosed, goodFlush.flushed, badFlush.flushed)
	}
	if bad.Enabled() || good.Enabled() {
		t.Fatalf("Stop left modules enabled: bad=%v good=%v", bad.Enabled(), good.Enabled())
	}
}

func TestWorldEntityCapEvictsFarthestNonPlayerAndKeepsMapsSynced(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0, 64, 0}

	// Track a distant player that must be preserved when non-players can be evicted.
	w.upsert(&Entity{RuntimeID: 1, UniqueID: 1001, Type: "minecraft:player", Name: "Friend", IsPlayer: true, Pos: mgl32.Vec3{5000, 64, 0}})
	// Track a very distant mob that must be evicted first.
	w.upsert(&Entity{RuntimeID: 2, UniqueID: 1002, Type: "minecraft:zombie", Pos: mgl32.Vec3{9000, 64, 0}})

	for i := 3; i <= MaxTrackedEntities; i++ {
		w.upsert(&Entity{
			RuntimeID: uint64(i),
			UniqueID:  int64(1000 + i),
			Type:      "minecraft:zombie",
			Pos:       mgl32.Vec3{float32(i), 64, 0},
		})
	}
	if len(w.Entities) != MaxTrackedEntities || len(w.byUnique) != MaxTrackedEntities {
		t.Fatalf("pre-evict counts: entities=%d byUnique=%d, want %d", len(w.Entities), len(w.byUnique), MaxTrackedEntities)
	}

	// Adding one more entity must evict entity 2 (farthest non-player), keeping player 1.
	w.upsert(&Entity{
		RuntimeID: uint64(MaxTrackedEntities + 1),
		UniqueID:  int64(1000 + MaxTrackedEntities + 1),
		Type:      "minecraft:zombie",
		Pos:       mgl32.Vec3{1, 64, 0},
	})
	if len(w.Entities) != MaxTrackedEntities || len(w.byUnique) != MaxTrackedEntities {
		t.Fatalf("post-evict counts: entities=%d byUnique=%d, want %d", len(w.Entities), len(w.byUnique), MaxTrackedEntities)
	}
	if _, ok := w.Entities[2]; ok {
		t.Fatal("farthest non-player entity 2 was not evicted from Entities")
	}
	if _, ok := w.byUnique[1002]; ok {
		t.Fatal("farthest non-player entity 2 was not evicted from byUnique")
	}
	if _, ok := w.Entities[1]; !ok {
		t.Fatal("player entity 1 should not be evicted while non-player entities exist")
	}
	if got, ok := w.EntityByUnique(int64(1000 + MaxTrackedEntities + 1)); !ok || got.RuntimeID != uint64(MaxTrackedEntities+1) {
		t.Fatalf("newly inserted entity missing from byUnique sync: %v %v", got, ok)
	}
	for rt, e := range w.Entities {
		if w.byUnique[e.UniqueID] != rt {
			t.Fatalf("map desync for entity %s: rt=%d byUnique=%d", fmt.Sprint(e.UniqueID), rt, w.byUnique[e.UniqueID])
		}
	}
}

func TestManagerSaveDoesNotHoldMutexDuringDiskIO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	mod := newMgrTestMod("persist", "Persist", CatOther)
	m := NewManager(&fakeCtx{}, testWorld(), path, []Module{mod})

	// Block disk I/O by holding hacksFileMu.
	hacksFileMu.Lock()
	saveDone := make(chan error, 1)
	go func() {
		saveDone <- m.SetEnabled("persist", true)
	}()

	// Wait until SetEnabled has flipped the module and released m.mu to wait on hacksFileMu.
	deadline := time.Now().Add(2 * time.Second)
	for !mod.Enabled() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !mod.Enabled() {
		hacksFileMu.Unlock()
		t.Fatal("SetEnabled never applied state")
	}
	// Give the goroutine a moment to unlock m.mu and block on hacksFileMu.
	time.Sleep(20 * time.Millisecond)

	// Packet/tick/info paths must NOT block on disk I/O.
	opsDone := make(chan struct{})
	go func() {
		defer close(opsDone)
		m.tickOnce()
		m.HandleClient(&packet.Text{Message: "hi"})
		m.HandleServer(&packet.Text{Message: "hi"})
		_ = m.Infos()
	}()
	select {
	case <-opsDone:
	case <-time.After(500 * time.Millisecond):
		hacksFileMu.Unlock()
		t.Fatal("tick/packet/Infos blocked while disk save was stalled on hacksFileMu")
	}
	hacksFileMu.Unlock()
	if err := <-saveDone; err != nil {
		t.Fatalf("SetEnabled failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sf savedFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	if !sf.Modules["persist"].Enabled {
		t.Fatalf("saved file missing enabled=true: %s", raw)
	}
}

func TestManagerConcurrentSavesKeepLatestState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	mod := newMgrTestMod("persist", "Persist", CatOther)
	m := NewManager(&fakeCtx{}, testWorld(), path, []Module{mod})

	// Stale snapshot (seq=1) arriving after seq=2 must NOT overwrite seq=2 on disk.
	stale := savedFile{Modules: map[string]savedModule{"persist": {Enabled: false, Settings: map[string]string{"count": "1"}}}}
	latest := savedFile{Modules: map[string]savedModule{"persist": {Enabled: true, Settings: map[string]string{"count": "19"}}}}
	m.writeSave(path, 2, latest)
	m.writeSave(path, 1, stale)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sf savedFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	if !sf.Modules["persist"].Enabled || sf.Modules["persist"].Settings["count"] != "19" {
		t.Fatalf("stale save overwrote latest state: %s", raw)
	}

	// Concurrent Set calls must end with the final in-memory state on disk.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_ = m.Set("persist", "count", fmt.Sprint(n))
		}(i)
	}
	wg.Wait()
	want := mod.count.String()

	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sf = savedFile{}
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	if got := sf.Modules["persist"].Settings["count"]; got != want {
		t.Fatalf("disk count = %q, want final in-memory count %q", got, want)
	}
}

func TestModuleCommandsSaveSettingsAndAnswerStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	ctx := &fakeCtx{}
	m := NewManager(ctx, testWorld(), path, []Module{NewDiamondMiner(), NewAutoPlacer(), NewPacketMove()})
	say := func(line string) string {
		t.Helper()
		ctx.said = nil
		if handled, err := m.Command(line); !handled || err != nil || len(ctx.said) == 0 {
			t.Fatalf("%s: handled=%v err=%v said=%v", line, handled, err, ctx.said)
		}
		return strings.Join(ctx.said, "\n")
	}
	say(".miner y -20")
	miner, _ := findInfo(SavedInfos(path), "diamondminer")
	if miner.Settings["targetY"] != "-20" {
		t.Fatalf(".miner y was not saved: %+v", miner.Settings)
	}
	for _, line := range []string{".miner area status", ".place status"} {
		if got := say(line); strings.Contains(got, "Usage") {
			t.Errorf("%s printed usage: %q", line, got)
		}
	}
	if got := say(".goto stop"); !strings.Contains(got, "not walking") {
		t.Errorf(".goto stop while idle = %q", got)
	}
}
