package nav

import (
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestItemsLeftIsALowerBoundAndKnowsWhenNothingLies(t *testing.T) {
	died := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	at := func(y float32, dim int32) DeathLocation {
		return DeathLocation{X: 1, Y: y, Z: 3, Dimension: dim, Timestamp: died, Valid: true}
	}
	kept := at(64, DimensionOverworld)
	kept.KeptItems = true
	for _, tc := range []struct {
		name  string
		d     DeathLocation
		after time.Duration
		left  time.Duration
		ok    bool
	}{
		{"just died", at(64, DimensionOverworld), 0, 5 * time.Minute, true},
		{"later", at(-64, DimensionOverworld), 100 * time.Second, 200 * time.Second, true},
		{"time is up", at(64, DimensionNether), 5 * time.Minute, 0, true},
		{"yesterday", at(64, DimensionNether), 24 * time.Hour, 0, true},
		{"the clock was set back", at(64, DimensionEnd), -time.Hour, 5 * time.Minute, true},
		{"overworld void", at(-65, DimensionOverworld), 0, 0, false},
		{"end void", at(-1, DimensionEnd), 0, 0, false},
		{"keepInventory", kept, 0, 0, false},
		{"no death", DeathLocation{}, 0, 0, false},
	} {
		if left, ok := tc.d.ItemsLeft(died.Add(tc.after)); left != tc.left || ok != tc.ok {
			t.Errorf("%s: ItemsLeft = %v, %v; want %v, %v", tc.name, left, ok, tc.left, tc.ok)
		}
	}
}

func health(v float32) *packet.UpdateAttributes {
	return &packet.UpdateAttributes{EntityRuntimeID: 7, Attributes: []protocol.Attribute{{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: v}}}}
}

func TestItemNoticeComesOncePerDeathAfterTheRespawn(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	tr := NewTracker()
	tr.ObserveServerPacket(&packet.StartGame{EntityRuntimeID: 7, PlayerPosition: mgl32.Vec3{-110.5, 12, 30}, Dimension: DimensionNether}, t0)
	tr.ObserveServerPacket(health(20), t0)
	if got := tr.TakeItemNotice(t0); got != "" {
		t.Fatalf("nobody died, but: %q", got)
	}
	tr.ObserveServerPacket(health(0), t0)
	tr.ObserveServerPacket(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, EntityRuntimeID: 7, Position: mgl32.Vec3{0, 70, 0}}, t0)
	if got := tr.TakeItemNotice(t0); got != "" {
		t.Fatalf("still on the death screen, but: %q", got)
	}
	back := t0.Add(8 * time.Second)
	tr.ObserveServerPacket(health(20), back)
	got := tr.TakeItemNotice(back)
	if want := "What you dropped at -111, 12, 30 (Nether) lasts at least 4:52 more."; !strings.HasPrefix(got, want) {
		t.Fatalf("notice = %q, want it to start with %q", got, want)
	}
	tr.ObserveServerPacket(health(18), back)
	if again := tr.TakeItemNotice(back); again != "" {
		t.Fatalf("said twice: %q", again)
	}
}

func TestItemNoticeStaysQuietWhenItemsAreKeptOrTooOld(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	start := func(rules ...protocol.GameRule) *Tracker {
		tr := NewTracker()
		tr.ObserveServerPacket(&packet.StartGame{EntityRuntimeID: 7, PlayerPosition: mgl32.Vec3{0, 64, 0}, GameRules: rules}, t0)
		return tr
	}
	keep := protocol.GameRule{Name: "keepInventory", Value: true}

	tr := start(keep)
	tr.ObserveServerPacket(health(0), t0)
	tr.ObserveServerPacket(health(20), t0)
	if got := tr.TakeItemNotice(t0); got != "" || !tr.LastDeath().KeptItems {
		t.Fatalf("keepInventory: notice %q, death %+v", got, tr.LastDeath())
	}

	// Switched off during the session: the next death drops items again.
	tr.ObserveServerPacket(&packet.GameRulesChanged{GameRules: []protocol.GameRule{{Name: "keepinventory", Value: false}}}, t0)
	tr.ObserveServerPacket(health(0), t0)
	tr.ObserveServerPacket(health(20), t0)
	if got := tr.TakeItemNotice(t0); got == "" {
		t.Fatal("no notice after keepInventory went off")
	}

	// Six minutes on the death screen: there is no time left to promise.
	tr = start()
	tr.ObserveServerPacket(health(0), t0)
	late := t0.Add(6 * time.Minute)
	tr.ObserveServerPacket(health(20), late)
	if got := tr.TakeItemNotice(late); got != "" {
		t.Fatalf("too late, but: %q", got)
	}
}
