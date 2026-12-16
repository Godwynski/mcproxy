package proxy

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/nav"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type decodedForm struct {
	Title   string
	Type    string
	Content string
	Buttons []struct{ Text string }
}

func readModForm(t *testing.T, client *minecraft.Conn, wantTitle string) (*packet.ModalFormRequest, decodedForm) {
	t.Helper()
	form := next[*packet.ModalFormRequest](t, client)
	var data decodedForm
	if err := json.Unmarshal(form.FormData, &data); err != nil {
		t.Fatal(err)
	}
	if data.Type != "form" || data.Title != wantTitle {
		t.Fatalf("unexpected form title/type: got %q/%q, want %q/form (%s)", data.Title, data.Type, wantTitle, form.FormData)
	}
	return form, data
}

func buttonIndex(t *testing.T, data decodedForm, substr string) int {
	t.Helper()
	for i, b := range data.Buttons {
		if strings.Contains(b.Text, substr) {
			return i
		}
	}
	t.Fatalf("button containing %q not found in %+v", substr, data.Buttons)
	return -1
}

func replyToForm(t *testing.T, client *minecraft.Conn, formID uint32, data string) {
	t.Helper()
	if err := client.WritePacket(&packet.ModalFormResponse{
		FormID: formID, ResponseData: protocol.Option([]byte(data)),
	}); err != nil {
		t.Fatal(err)
	}
}

func replyButton(t *testing.T, client *minecraft.Conn, formID uint32, idx int) {
	t.Helper()
	raw, _ := json.Marshal(idx)
	replyToForm(t, client, formID, string(raw))
}

func joinWithStores(t *testing.T, gd minecraft.GameData, targetID string, isRealm bool, clientID login.IdentityData, profiles *config.ProfileStore, waypoints *nav.WaypointStore) (*minecraft.Conn, *minecraft.Conn, *Proxy) {
	t.Helper()
	addr, conns := fakeServer(t, gd)
	tgt := Target{
		ID:      targetID,
		Name:    "Target " + targetID,
		IsRealm: isRealm,
		Resolve: func(context.Context) (minecraft.Network, string, error) {
			return minecraft.RakNet{Logger: slog.New(slog.DiscardHandler)}, addr, nil
		},
	}
	p := startProxyTarget(t, tgt)
	p.SetStores(profiles, waypoints)
	c, err := minecraft.Dialer{IdentityData: clientID}.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	return c, within(t, conns, "upstream join"), p
}

func TestModsMenuCategoryNavigationXrayAndUpstreamForms(t *testing.T) {
	client, srv := join(t, minecraft.GameData{UseBlockNetworkIDHashes: true})
	srv.WritePacket(column(1, stone))
	next[*packet.LevelChunk](t, client)

	// Open root categorized menu -> navigate into Visibility -> toggle X-ray ON.
	chat(t, client, ".mods")
	rootForm, rootData := readModForm(t, client, "World Mods")
	replyButton(t, client, rootForm.FormID, buttonIndex(t, rootData, "Visibility"))

	visForm, visData := readModForm(t, client, "World Mods · Visibility")
	replyButton(t, client, visForm.FormID, buttonIndex(t, visData, "X-ray · Off"))
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "ON") {
		t.Fatalf("X-ray confirmation = %q", msg)
	}
	srv.WritePacket(column(2, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("outline X-ray must not rewrite terrain: %#x", got)
	}

	// Stale form response from rootForm must not act or go upstream.
	chat(t, client, ".mods")
	secondRoot, secondRootData := readModForm(t, client, "World Mods")
	if !strings.Contains(secondRootData.Content, "X-ray") {
		t.Fatalf("root summary should list active X-ray, got %q", secondRootData.Content)
	}
	replyButton(t, client, rootForm.FormID, 0) // stale!
	replyButton(t, client, secondRoot.FormID, buttonIndex(t, secondRootData, "Visibility"))
	visForm2, visData2 := readModForm(t, client, "World Mods · Visibility")
	replyButton(t, client, visForm2.FormID, buttonIndex(t, visData2, "X-ray · On"))
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "OFF") {
		t.Fatalf("X-ray confirmation = %q", msg)
	}
	srv.WritePacket(column(3, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("terrain changed after X-ray off: %#x", got)
	}

	// Even if the server reuses an ID issued by the proxy, its form's response must get back intact.
	srv.WritePacket(&packet.ModalFormRequest{FormID: rootForm.FormID, FormData: []byte(`{"type":"modal"}`)})
	upstream := next[*packet.ModalFormRequest](t, client)
	replyToForm(t, client, upstream.FormID, "true")
	answer := next[*packet.ModalFormResponse](t, srv)
	data, _ := answer.ResponseData.Value()
	if answer.FormID != rootForm.FormID || string(data) != "true" {
		t.Fatalf("upstream form received a local response or changed ID/data: %+v", answer)
	}

	// Ordinary slash commands and chat still reach the upstream server untouched.
	chat(t, client, "/example:reset")
	if msg := next[*packet.Text](t, srv).Message; msg != "/example:reset" {
		t.Fatalf("slash command blocked or altered: %q", msg)
	}
	chat(t, client, "hello")
	if msg := next[*packet.Text](t, srv).Message; msg != "hello" {
		t.Fatalf("normal chat did not reach server: %q", msg)
	}
}

func TestModsMenuCoordinatesAndUnsupportedXray(t *testing.T) {
	client, srv := join(t, minecraft.GameData{GameRules: []protocol.GameRule{{Name: "showcoordinates", Value: true}}})

	// Visibility menu must mark X-ray unavailable on non-hashed server.
	chat(t, client, ".mods")
	root, rootData := readModForm(t, client, "World Mods")
	replyButton(t, client, root.FormID, buttonIndex(t, rootData, "Visibility"))
	vis, visData := readModForm(t, client, "World Mods · Visibility")
	if !strings.Contains(visData.Content, "unavailable") {
		t.Fatalf("expected X-ray unavailable note, got %q", visData.Content)
	}
	for _, b := range visData.Buttons {
		if strings.HasPrefix(b.Text, "X-ray") {
			t.Fatalf("unsupported X-ray button should not appear: %+v", visData.Buttons)
		}
	}
	// Back to root -> Navigation & HUD -> Coordinates toggle.
	replyButton(t, client, vis.FormID, buttonIndex(t, visData, "Back"))
	root2, rootData2 := readModForm(t, client, "World Mods")
	replyButton(t, client, root2.FormID, buttonIndex(t, rootData2, "Navigation"))
	navForm, navData := readModForm(t, client, "World Mods · Navigation")
	replyButton(t, client, navForm.FormID, buttonIndex(t, navData, "Coordinates · World default (On)"))

	rule := next[*packet.GameRulesChanged](t, client).GameRules[0]
	if rule.Name != "showcoordinates" || rule.Value != false {
		t.Fatalf("client-only HUD toggle sent %+v", rule)
	}

	srv.WritePacket(&packet.GameRulesChanged{GameRules: []protocol.GameRule{
		{Name: "showcoordinates", Value: true}, {Name: "showdaysplayed", Value: true},
	}})
	rules := next[*packet.GameRulesChanged](t, client).GameRules
	if len(rules) != 2 || rules[0].Value != false || rules[1].Name != "showdaysplayed" || rules[1].Value != true {
		t.Fatalf("upstream changes bypassed override or were lost: %+v", rules)
	}

	chat(t, client, ".mods")
	root3, rootData3 := readModForm(t, client, "World Mods")
	replyButton(t, client, root3.FormID, buttonIndex(t, rootData3, "Navigation"))
	navForm2, navData2 := readModForm(t, client, "World Mods · Navigation")
	replyButton(t, client, navForm2.FormID, buttonIndex(t, navData2, "Coordinates · Use world default"))
	if value := next[*packet.GameRulesChanged](t, client).GameRules[0].Value; value != true {
		t.Fatalf("world coordinate setting restored to %v", value)
	}
}

func TestPanicRestoresOverridesWhilePreservingPendingUpstreamForm(t *testing.T) {
	client, srv := join(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         7,
		Time:                    18000,
		GameRules:               []protocol.GameRule{{Name: "showcoordinates", Value: true}},
	})
	srv.WritePacket(column(1, stone))
	next[*packet.LevelChunk](t, client)

	// Enable X-ray, Daylight, and HUD.
	chat(t, client, ".xray")
	next[*packet.Text](t, client)

	chat(t, client, ".mods")
	root, rootData := readModForm(t, client, "World Mods")
	replyButton(t, client, root.FormID, buttonIndex(t, rootData, "Visibility"))
	vis, visData := readModForm(t, client, "World Mods · Visibility")
	replyButton(t, client, vis.FormID, buttonIndex(t, visData, "Local Daylight · Off"))
	if st := next[*packet.SetTime](t, client); st.Time != 6000 {
		t.Fatalf("expected noon time 6000, got %d", st.Time)
	}
	next[*packet.Text](t, client)

	// Upstream sends a SetTime while Daylight is active (should be dropped & recorded).
	srv.WritePacket(&packet.SetTime{Time: 22000})
	// Upstream sends a modal form that stays pending during .panic.
	srv.WritePacket(&packet.ModalFormRequest{FormID: 99, FormData: []byte(`{"type":"modal","title":"Realm Prompt"}`)})
	pendingUpstream := next[*packet.ModalFormRequest](t, client)

	// Run .panic while upstream form is still pending!
	chat(t, client, ".panic")
	if st := next[*packet.SetTime](t, client); st.Time != 22000 {
		t.Fatalf("panic did not restore latest upstream time 22000, got %d", st.Time)
	}
	panicMsg := next[*packet.Text](t, client).Message
	if !strings.Contains(panicMsg, "Panic") || !strings.Contains(panicMsg, "/example:reset") {
		t.Fatalf("panic message should mention local restore and add-on reset route, got %q", panicMsg)
	}
	srv.WritePacket(column(2, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("panic did not disable X-ray for subsequent chunks: %#x", got)
	}

	// Now answer the pending upstream form — it MUST still map back to upstream FormID 99!
	replyToForm(t, client, pendingUpstream.FormID, "true")
	upstreamResp := next[*packet.ModalFormResponse](t, srv)
	if upstreamResp.FormID != 99 {
		t.Fatalf("pending upstream form lost across .panic: got ID %d, want 99", upstreamResp.FormID)
	}
}

func TestProfileSeparationAndWaypointScoping(t *testing.T) {
	dir := t.TempDir()
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Session 1 on realm:101 saves Nether preset + waypoint "Base".
	c1, _, _ := joinWithStores(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		PlayerPosition:          mgl32.Vec3{10, 64, -20},
	}, "realm:101", false, login.IdentityData{DisplayName: "Tester"}, profiles, waypoints)

	chat(t, c1, ".xray nether")
	next[*packet.Text](t, c1)
	chat(t, c1, ".wp add Base")
	if msg := next[*packet.Text](t, c1).Message; !strings.Contains(msg, "Saved waypoint") {
		t.Fatalf("wp add = %q", msg)
	}

	chat(t, c1, ".mods")
	r1, r1d := readModForm(t, c1, "World Mods")
	replyButton(t, c1, r1.FormID, buttonIndex(t, r1d, "Profiles"))
	p1, p1d := readModForm(t, c1, "World Mods · Profiles")
	replyButton(t, c1, p1.FormID, buttonIndex(t, p1d, "Save Session"))
	if msg := next[*packet.Text](t, c1).Message; !strings.Contains(msg, "realm:101") {
		t.Fatalf("save profile msg = %q", msg)
	}

	// Session 2 on realm:202 must NOT inherit realm:101's preset or waypoints!
	c2, _, _ := joinWithStores(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		PlayerPosition:          mgl32.Vec3{0, 70, 0},
	}, "realm:202", false, login.IdentityData{DisplayName: "Tester"}, profiles, waypoints)

	chat(t, c2, ".wp list")
	if msg := next[*packet.Text](t, c2).Message; !strings.Contains(msg, "No waypoints saved") {
		t.Fatalf("realm:101 waypoints leaked to realm:202: %q", msg)
	}
	if got := profiles.Get("realm:202").XrayPreset; got != "all" {
		t.Fatalf("realm:101 preset leaked to realm:202: %q", got)
	}
}

func TestUnauthenticatedAndUnidentifiedTargetsDisablePrivateModules(t *testing.T) {
	// Unit-level boundary matrix for evaluatePrivateAccess.
	cases := []struct {
		name          string
		authenticated bool
		clientID      login.IdentityData
		serverID      login.IdentityData
		target        Target
		wantAllowed   bool
	}{
		{
			name:          "authenticated matching realm XUID",
			authenticated: true,
			clientID:      login.IdentityData{DisplayName: "Player1", XUID: "253500001"},
			serverID:      login.IdentityData{DisplayName: "Player1", XUID: "253500001"},
			target:        Target{ID: "realm:12345678", IsRealm: true, RealmID: 12345678},
			wantAllowed:   true,
		},
		{
			name:          "authenticated mismatched XUID disables private modules",
			authenticated: true,
			clientID:      login.IdentityData{DisplayName: "Other", XUID: "999999"},
			serverID:      login.IdentityData{DisplayName: "Player1", XUID: "253500001"},
			target:        Target{ID: "realm:12345678", IsRealm: true, RealmID: 12345678},
			wantAllowed:   false,
		},
		{
			name:          "missing client identity disables private modules",
			authenticated: false,
			clientID:      login.IdentityData{},
			serverID:      login.IdentityData{DisplayName: "Player1"},
			target:        Target{ID: "server:127.0.0.1:19132"},
			wantAllowed:   false,
		},
		{
			name:          "missing target ID disables private modules",
			authenticated: true,
			clientID:      login.IdentityData{DisplayName: "Player1", XUID: "253500001"},
			serverID:      login.IdentityData{DisplayName: "Player1", XUID: "253500001"},
			target:        Target{Name: "Unknown"},
			wantAllowed:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allowed, reason := evaluatePrivateAccess(tc.authenticated, tc.clientID, tc.serverID, tc.target)
			if allowed != tc.wantAllowed {
				t.Fatalf("allowed=%v (reason=%q), want %v", allowed, reason, tc.wantAllowed)
			}
			if !allowed && reason == "" {
				t.Fatal("denied access must include a user-facing reason")
			}
		})
	}

	// Integration test: missing target ID disables .xray while preserving plain join & chat.
	c, srv, _ := joinWithStores(t, minecraft.GameData{UseBlockNetworkIDHashes: true}, "", false, login.IdentityData{DisplayName: "Tester"}, nil, nil)
	chat(t, c, ".xray")
	if msg := next[*packet.Text](t, c).Message; !strings.Contains(msg, "Private modules disabled") {
		t.Fatalf("expected private modules disabled message, got %q", msg)
	}
	chat(t, c, "plain join works")
	if msg := next[*packet.Text](t, srv).Message; msg != "plain join works" {
		t.Fatalf("plain chat broken when private modules disabled: %q", msg)
	}
}

func TestModsMenuRejectsInvalidAndRetriesBusy(t *testing.T) {
	client, _ := join(t, minecraft.GameData{UseBlockNetworkIDHashes: true})
	chat(t, client, ".mods")
	form, _ := readModForm(t, client, "World Mods")
	if err := client.WritePacket(&packet.ModalFormResponse{
		FormID: form.FormID, CancelReason: protocol.Option(uint8(packet.ModalFormCancelReasonUserBusy)),
	}); err != nil {
		t.Fatal(err)
	}
	retry, _ := readModForm(t, client, "World Mods")
	if retry.FormID == form.FormID {
		t.Fatal("retry reused a consumed form ID")
	}
	for _, invalid := range []string{"null", "-1", "99", "[0]", "garbage"} {
		replyToForm(t, client, retry.FormID, invalid)
		chat(t, client, ".mods")
		retry, _ = readModForm(t, client, "World Mods")
	}
}

func TestModsXrayModeToggleAndManualNightVisionPrecedence(t *testing.T) {
	dir := t.TempDir()
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	client, srv, _ := joinWithStores(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         11,
	}, "realm:777", false, login.IdentityData{DisplayName: "Tester"}, profiles, nil)

	planks := xray.Hash("minecraft:cherry_planks", nil)
	srv.WritePacket(column(1, planks))
	next[*packet.LevelChunk](t, client)

	// Toggle X-ray ON (auto Night Vision activates), then open Visibility -> flip X-ray Mode to Terrain Only.
	chat(t, client, ".xray on")
	next[*packet.Text](t, client)

	// Save profile while X-ray is active: outline X-ray never turns Night Vision on, so it must not save as on.
	chat(t, client, ".mods")
	r2, r2d := readModForm(t, client, "World Mods")
	replyButton(t, client, r2.FormID, buttonIndex(t, r2d, "Profiles"))
	p2, p2d := readModForm(t, client, "World Mods · Profiles")
	replyButton(t, client, p2.FormID, buttonIndex(t, p2d, "Save Session"))
	next[*packet.Text](t, client)

	saved := profiles.Get("realm:777")
	if saved.NightVision {
		t.Fatal("X-ray must not persist as manual NightVision=true")
	}

	// Turn X-ray OFF, then manually enable Night Vision via .mods.
	chat(t, client, ".xray off")
	next[*packet.Text](t, client)

	chat(t, client, ".mods")
	r3, r3d := readModForm(t, client, "World Mods")
	replyButton(t, client, r3.FormID, buttonIndex(t, r3d, "Visibility"))
	v3, v3d := readModForm(t, client, "World Mods · Visibility")
	replyButton(t, client, v3.FormID, buttonIndex(t, v3d, "Night Vision"))
	if eff := next[*packet.MobEffect](t, client); eff.Operation != packet.MobEffectAdd {
		t.Fatalf("expected manual Night Vision add, got %+v", eff)
	}
	next[*packet.Text](t, client)

	// Now toggle X-ray ON and OFF: manual Night Vision must stay ON!
	chat(t, client, ".xray on")
	next[*packet.Text](t, client)
	chat(t, client, ".xray off")
	next[*packet.Text](t, client)

	// Open Visibility menu and confirm Night Vision still reports On (no dead X-ray Style button).
	chat(t, client, ".mods")
	r4, r4d := readModForm(t, client, "World Mods")
	replyButton(t, client, r4.FormID, buttonIndex(t, r4d, "Visibility"))
	_, v4d := readModForm(t, client, "World Mods · Visibility")
	buttonIndex(t, v4d, "Night Vision (Exp) · On")
	for _, b := range v4d.Buttons {
		if strings.Contains(b.Text, "X-ray Style") {
			t.Fatalf("removed X-ray Style button should not appear, got %+v", v4d.Buttons)
		}
	}

	// Save profile and verify XrayStyle persisted as "outline".
	chat(t, client, ".mods")
	r5, r5d := readModForm(t, client, "World Mods")
	replyButton(t, client, r5.FormID, buttonIndex(t, r5d, "Profiles"))
	p5, p5d := readModForm(t, client, "World Mods · Profiles")
	replyButton(t, client, p5.FormID, buttonIndex(t, p5d, "Save Session"))
	next[*packet.Text](t, client)
	if got := profiles.Get("realm:777").XrayStyleOrDefault(); got != xray.StyleOutline {
		t.Fatalf("saved XrayStyle = %q, want %q", got, xray.StyleOutline)
	}
}

func TestWorldToolDirectCommandsAndCatalog(t *testing.T) {
	dir := t.TempDir()
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	client, _, p := joinWithStores(t, minecraft.GameData{UseBlockNetworkIDHashes: true}, "realm:778", true, login.IdentityData{DisplayName: "Steve"}, profiles, waypoints)

	chat(t, client, ".daylight on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Local Daylight On") {
		t.Fatalf("daylight reply = %q", msg)
	}
	chat(t, client, ".weather on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Clear Weather On") {
		t.Fatalf("weather reply = %q", msg)
	}
	chat(t, client, ".nightvision on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Night Vision") || !strings.Contains(msg, "On") {
		t.Fatalf("nightvision reply = %q", msg)
	}
	chat(t, client, ".coords on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Coordinates") {
		t.Fatalf("coords reply = %q", msg)
	}
	chat(t, client, ".profile save")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Saved preferences") {
		t.Fatalf("profile save reply = %q", msg)
	}
	if !profiles.Get("realm:778").Daylight || !profiles.Get("realm:778").ClearWeather {
		t.Fatalf("expected saved profile to record daylight & clear weather: %+v", profiles.Get("realm:778"))
	}

	catalog := p.ActiveModuleCatalog()
	cmds := map[string]string{}
	for _, m := range catalog {
		cmds[m.ID] = m.Command
	}
	for id, want := range map[string]string{
		"daylight":      ".daylight",
		"clear_weather": ".weather",
		"night_vision":  ".nightvision",
		"coordinates":   ".coords",
	} {
		if cmds[id] != want {
			t.Fatalf("catalog[%q].Command = %q, want %q", id, cmds[id], want)
		}
	}
}
