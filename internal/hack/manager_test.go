package hack

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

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

// AutoBuild must not guess 1.5 hardness for storage and ore blocks the shared table leaves out.
func TestAutoBuilderKnowsHardnessOfCommonPlayerBlocks(t *testing.T) {
	for name, want := range map[string]float64{
		"minecraft:furnace": 3.5, "minecraft:ender_chest": 22.5, "minecraft:diamond_block": 5,
		"minecraft:iron_block": 5, "minecraft:netherite_block": 50, "minecraft:chest": 2.5,
	} {
		if got, ok := inferBuilderBlockHardness(name); !ok || got != want {
			t.Errorf("%s: hardness %v (ok %v), want %v", name, got, ok, want)
		}
	}
	// A diamond pickaxe needs ~2.5x longer on a furnace than the old 1.5 guess allowed.
	furnace, _ := autobuilderBreakTicks(nil, "minecraft:furnace", protocol.ItemInstance{})
	stone, _ := autobuilderBreakTicks(nil, "minecraft:stone", protocol.ItemInstance{})
	if furnace <= stone*2 {
		t.Fatalf("furnace %d ticks vs stone %d: furnace still treated as soft", furnace, stone)
	}
	// AutoTunnel's safety stop on unknown blocks stays: chests remain outside blockHardness.
	if _, known := blockHardness["chest"]; known {
		t.Fatal("chest leaked into the shared hardness table")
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
