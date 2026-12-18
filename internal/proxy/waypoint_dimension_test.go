package proxy

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/nav"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// joinInTheEnd joins a world with two End waypoints, one Nether and one Overworld waypoint.
func joinInTheEnd(t *testing.T) (*minecraft.Conn, *Proxy, map[string]nav.Waypoint) {
	t.Helper()
	store, err := nav.NewWaypointStore("")
	if err != nil {
		t.Fatal(err)
	}
	saved := map[string]nav.Waypoint{}
	for _, wp := range []nav.Waypoint{
		{Name: "Far City", X: 900, Y: 60, Z: 0, Dimension: nav.DimensionEnd},
		{Name: "Gateway", X: 90, Y: 70, Z: 0, Dimension: nav.DimensionEnd},
		{Name: "Hub", X: 5, Y: 64, Z: 5, Dimension: nav.DimensionNether},
		{Name: "Home", X: 1, Y: 64, Z: 1, Dimension: nav.DimensionOverworld},
	} {
		if saved[wp.Name], err = store.Add("realm:9", wp.Name, wp.X, wp.Y, wp.Z, wp.Dimension); err != nil {
			t.Fatal(err)
		}
	}
	client, _, p := joinWithStores(t, minecraft.GameData{
		EntityRuntimeID: 10, Dimension: nav.DimensionEnd, PlayerPosition: mgl32.Vec3{0, 64, 0},
	}, "realm:9", false, login.IdentityData{DisplayName: "Tester"}, nil, store)
	return client, p, saved
}

func TestWaypointListShowsOnlyThisDimensionUnlessAsked(t *testing.T) {
	client, _, _ := joinInTheEnd(t)

	chat(t, client, ".wp list")
	msg := next[*packet.Text](t, client).Message
	gateway, city := strings.Index(msg, "Gateway"), strings.Index(msg, "Far City")
	if gateway < 0 || city < gateway {
		t.Fatalf(".wp list should name the End waypoints, nearest first: %q", msg)
	}
	if strings.Contains(msg, "Hub") || strings.Contains(msg, "Home") || !strings.Contains(msg, "2 in other dimensions: .wp list all") {
		t.Fatalf(".wp list should only count the other dimensions: %q", msg)
	}

	chat(t, client, ".wp list all")
	msg = next[*packet.Text](t, client).Message
	for _, name := range []string{"Gateway", "Far City", "Hub", "Home"} {
		if !strings.Contains(msg, name) {
			t.Fatalf(".wp list all is missing %s: %q", name, msg)
		}
	}

	for _, name := range []string{"Gateway", "Far City"} {
		chat(t, client, ".wp del "+name)
		next[*packet.Text](t, client)
	}
	chat(t, client, ".wp list")
	if msg = next[*packet.Text](t, client).Message; !strings.Contains(msg, "No waypoints in this dimension") || !strings.Contains(msg, "2 in other") {
		t.Fatalf("empty dimension reply = %q", msg)
	}
}

func TestWaypointMenuKeepsOtherDimensionsBehindOneButton(t *testing.T) {
	client, p, saved := joinInTheEnd(t)
	labels := func(form decodedForm) string {
		var out []string
		for _, b := range form.Buttons {
			out = append(out, b.Text)
		}
		return strings.Join(out, "\n")
	}

	chat(t, client, ".mods")
	root, rootData := readModForm(t, client, "World Mods")
	replyButton(t, client, root.FormID, buttonIndex(t, rootData, "Navigation"))
	navForm, navData := readModForm(t, client, "World Mods · Navigation")
	replyButton(t, client, navForm.FormID, buttonIndex(t, navData, "Waypoints"))

	here, hereData := readModForm(t, client, "World Mods · Waypoints")
	if got := labels(hereData); strings.Contains(got, "Hub") || strings.Contains(got, "Home") || !strings.Contains(got, "Gateway") {
		t.Fatalf("menu should hold this dimension only:\n%s", got)
	}
	replyButton(t, client, here.FormID, buttonIndex(t, hereData, "Other dimensions (2)"))

	others, othersData := readModForm(t, client, "World Mods · Waypoints")
	if got := labels(othersData); strings.Contains(got, "Gateway") || !strings.Contains(got, "Hub") || !strings.Contains(got, "Home") {
		t.Fatalf("other dimensions menu:\n%s", got)
	}
	replyButton(t, client, others.FormID, buttonIndex(t, othersData, "Hub"))
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Selected waypoint") {
		t.Fatalf("select reply = %q", msg)
	}
	if got := p.WorldTracking(); got != saved["Hub"].ID {
		t.Fatalf("tracking = %q, want %q", got, saved["Hub"].ID)
	}
}

func TestLauncherWaypointEditsReachTheGameAtOnce(t *testing.T) {
	client, p, saved := joinInTheEnd(t)
	chat(t, client, ".wp beacons on")
	next[*packet.Text](t, client)

	if got := p.WorldTracking(); got != "" {
		t.Fatalf("nothing is tracked yet, got %q", got)
	}
	gateway := saved["Gateway"]
	if err := p.WorldSelectWaypoint("realm:9", gateway.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := p.WorldTracking(); got != gateway.ID {
		t.Fatalf("tracking = %q, want %q", got, gateway.ID)
	}
	if removed, err := p.WorldRemoveWaypoint(saved["Home"].ID); err != nil || !removed || p.WorldTracking() != gateway.ID {
		t.Fatalf("removing another waypoint: removed=%v err=%v tracking=%q", removed, err, p.WorldTracking())
	}
	if removed, err := p.WorldRemoveWaypoint(gateway.ID); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if got := p.WorldTracking(); got != "" {
		t.Fatalf("the HUD still points at a deleted waypoint: %q", got)
	}

	var active []string
	for s := range p.sessions {
		s.mu.Lock()
		for key := range s.beacons.active {
			active = append(active, key)
		}
		s.mu.Unlock()
	}
	if !slices.Equal(active, []string{"wp:" + saved["Far City"].ID}) {
		t.Fatalf("labels in game after the delete: %v", active)
	}
	if removed, err := p.WorldRemoveWaypoint("nothing"); err != nil || removed {
		t.Fatalf("removing an unknown waypoint: %v %v", removed, err)
	}
}
