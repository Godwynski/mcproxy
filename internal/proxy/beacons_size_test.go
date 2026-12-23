package proxy

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// A label of a fixed size was 5 pixels high at 64 blocks: too small to read.
func TestBeaconLabelsStayReadableFarAway(t *testing.T) {
	size := func(dist float32, selected bool) float32 {
		t.Helper()
		target := beaconTarget{key: "wp:1", name: "home", x: dist, col: beaconColorDefault}
		if selected {
			target.col = beaconColorSelected
		}
		pks := newBeaconTracker().Sync(0, 0, 0, 0, []beaconTarget{target})
		if len(pks) != 1 || len(pks[0].(*packet.PrimitiveShapes).Shapes) != 1 {
			t.Fatalf("%v blocks away: got %d packets", dist, len(pks))
		}
		s, ok := pks[0].(*packet.PrimitiveShapes).Shapes[0].Scale.Value()
		if !ok {
			t.Fatal("label without a size")
		}
		return s
	}
	// What you see is size divided by distance; labels further than 64 blocks are drawn 64 blocks away.
	near, mid, far, world := size(20, false)/20, size(40, false)/40, size(64, false)/64, size(5000, false)/64
	if near != mid || mid != far || far != world || far < 0.09 {
		t.Fatalf("apparent sizes %v %v %v %v, want one readable size", near, mid, far, world)
	}
	if got := size(1, false); got != beaconMinScale {
		t.Errorf("next to the waypoint the label has size %v", got)
	}
	if size(64, true) <= size(64, false) {
		t.Error("the tracked waypoint does not stand out")
	}
}
