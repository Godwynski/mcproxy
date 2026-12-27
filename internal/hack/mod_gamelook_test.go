package hack

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
)

// wholeLook is what the default settings ask for.
var wholeLook = clientpack.Options{HUDPanel: true, PanelSpot: "left", PanelSize: "normal", LowFire: true, ClearWater: true,
	ClearGlass: true, NoPumpkinBlur: true, NoVignette: true}

func TestSavedGameLookFollowsTheSwitchAndSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	check := func(when string, want clientpack.Options) {
		t.Helper()
		if got := SavedGameLook(path); got != want {
			t.Fatalf("%s: %+v, want %+v", when, got, want)
		}
	}
	check("no file yet", clientpack.Options{})
	if err := SetSettingFile(path, GameLookID, "low_fire", "false"); err != nil {
		t.Fatal(err)
	}
	check("set but off", clientpack.Options{})
	if err := SetEnabledFile(path, GameLookID, true); err != nil {
		t.Fatal(err)
	}
	want := wholeLook
	want.LowFire = false
	check("on", want)
	for setting, value := range map[string]string{"panel_spot": "top", "panel_size": "large", "quiet_sounds": "true", "clear_glass": "false"} {
		if err := SetSettingFile(path, GameLookID, setting, value); err != nil {
			t.Fatal(err)
		}
	}
	want.PanelSpot, want.PanelSize, want.QuietSounds, want.ClearGlass = "top", "large", true, false
	check("more settings", want)
	// Without the panel its place and size are no reason for another download.
	if err := SetSettingFile(path, GameLookID, "hud_panel", "false"); err != nil {
		t.Fatal(err)
	}
	want.HUDPanel, want.PanelSpot, want.PanelSize = false, "", ""
	check("no panel", want)
	if err := SetSettingFile(path, GameLookID, "panel_spot", "bottom"); err == nil {
		t.Fatal("an unknown place was saved")
	}
	if err := SetEnabledFile(path, GameLookID, false); err != nil {
		t.Fatal(err)
	}
	check("off again", clientpack.Options{})
	if got := ChosenGameLook(path); got != want {
		t.Fatalf("chosen while off: %+v, want %+v", got, want)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("unreadable file", clientpack.Options{})
	if got := SavedGameLook(""); got != (clientpack.Options{}) {
		t.Fatalf("no path: %+v", got)
	}
	if got := ChosenGameLook(""); got != wholeLook {
		t.Fatalf("chosen without a path: %+v, want the defaults", got)
	}
}

func panelOn(m *GameLook) bool {
	_, ok := m.Panel()
	return ok
}

func TestGameLookWithItsPackIsQuiet(t *testing.T) {
	ctx, w, m := &fakeCtx{}, testWorld(), NewGameLook()
	m.SetPack(wholeLook, "", nil)
	if panelOn(m) {
		t.Fatal("panel on before the module is")
	}
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if !panelOn(m) || len(ctx.said) != 0 {
		t.Fatalf("panel %v, said %q", panelOn(m), ctx.said)
	}
	if got := lastFog(t, ctx); !slices.Equal(got, []string{clientpack.FogWater}) {
		t.Fatalf("fogs = %v", got)
	}

	// These two follow the setting at once; the player hears once that the rest needs a rejoin.
	_ = m.hudPanel.Set("off")
	_ = m.clearWater.Set("off")
	for range 3 {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if panelOn(m) || len(lastFog(t, ctx)) != 0 {
		t.Fatalf("panel %v, fogs %v after turning both off", panelOn(m), lastFog(t, ctx))
	}
	if !slices.Equal(ctx.said, []string{"Game Look: leave and rejoin to apply."}) {
		t.Fatalf("said %q", ctx.said)
	}
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if panelOn(m) {
		t.Fatal("panel on after the module went off")
	}
	if panelOn(nil) {
		t.Fatal("no module means no panel")
	}
}

// Without the pack nothing may rely on it: the game does not know the water fog or the panel.
func TestGameLookWithoutItsPackOnlyAsksForARejoin(t *testing.T) {
	ctx, w, m := &fakeCtx{}, testWorld(), NewGameLook()
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if panelOn(m) || len(sentTo[*packet.PlayerFog](ctx.toClient)) != 0 {
		t.Fatal("used a pack the game does not have")
	}
	if !slices.Equal(ctx.said, []string{"Game Look: leave and rejoin to apply."}) {
		t.Fatalf("said %q", ctx.said)
	}
}

func TestGameLookOffAndOnAllowsThePackAgain(t *testing.T) {
	ctx, w, m := &fakeCtx{}, testWorld(), NewGameLook()
	retries := 0
	m.SetPack(clientpack.Options{}, "It was left out.", func() { retries++ })
	_ = m.OnEnable(ctx, w) // the join itself
	if retries != 0 || !slices.Equal(ctx.said, []string{"It was left out."}) {
		t.Fatalf("on join: %d retries, said %q", retries, ctx.said)
	}
	_ = m.OnDisable(ctx, w)
	if retries != 0 {
		t.Fatal("turning it off is not a retry yet")
	}
	_ = m.OnEnable(ctx, w)
	if retries != 1 || ctx.said[len(ctx.said)-1] != "Game Look: leave and rejoin to apply." {
		t.Fatalf("off and on: %d retries, said %q", retries, ctx.said)
	}
}
