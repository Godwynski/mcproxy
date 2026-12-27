package proxy

import (
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/nav"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestRespawnSaysOnceHowLongDroppedItemsLast(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "items dropped"
		if keep {
			name = "keepInventory"
		}
		t.Run(name, func(t *testing.T) {
			waypoints, err := nav.NewWaypointStore(filepath.Join(t.TempDir(), "waypoints.json"))
			if err != nil {
				t.Fatal(err)
			}
			client, srv, _ := joinWithStores(t, minecraft.GameData{
				EntityRuntimeID: 10,
				PlayerPosition:  mgl32.Vec3{5, 64, -7},
				GameRules:       []protocol.GameRule{{Name: "keepinventory", Value: keep}},
			}, "realm:500", false, login.IdentityData{DisplayName: "Tester"}, nil, waypoints)
			for _, health := range []float32{0, 20, 0.5} {
				if err := srv.WritePacket(&packet.UpdateAttributes{EntityRuntimeID: 10, Attributes: []protocol.Attribute{
					{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: health, Max: 20}},
				}}); err != nil {
					t.Fatal(err)
				}
			}
			// Every line up to one the server sends after it.
			if err := srv.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: "that was all"}); err != nil {
				t.Fatal(err)
			}
			if err := srv.Flush(); err != nil {
				t.Fatal(err)
			}
			var said []string
			for len(said) == 0 || !strings.Contains(said[len(said)-1], "that was all") {
				said = append(said, next[*packet.Text](t, client).Message)
			}
			said = said[:len(said)-1]
			if keep && len(said) != 0 {
				t.Fatalf("nothing was dropped, but it said %q", said)
			}
			if d := waypoints.Deaths("realm:500"); len(d) != 1 || d[0].KeptItems != keep {
				t.Fatalf("saved deaths = %+v, want one with KeptItems = %v", d, keep)
			}
			if !keep && (len(said) != 1 || !strings.Contains(said[0], "at least ")) {
				t.Fatalf("said %q, want one line about the items", said)
			}
		})
	}
}
