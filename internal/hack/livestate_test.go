package hack

import (
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestLiveStateCountsTheServersMovementCorrections(t *testing.T) {
	w := testWorld()
	mgr := NewManager(&fakeCtx{}, w, "", nil)
	if got := mgr.LiveState().Corrections; got != 0 {
		t.Fatalf("corrections at join = %d, want 0", got)
	}
	mgr.HandleServer(&packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer, Tick: 5})
	mgr.HandleServer(&packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer, Tick: 6})
	mgr.HandleServer(&packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypeVehicle, Tick: 7})
	mgr.HandleServer(&packet.SetTime{Time: 100})
	if got := mgr.LiveState().Corrections; got != 2 {
		t.Fatalf("corrections = %d, want 2 (the player's only, not a vehicle's)", got)
	}
}

func TestLiveStateListsRunningJobs(t *testing.T) {
	b := blockSet{}.floor(-1, -10, 10, -10, 10)
	e := newPacketMoveEnv(t, b, mgl32.Vec3{0.5, 0, 0.5})
	vein, chop, surf, build := NewVeinMiner(), NewTreeChop(), NewSurface(), NewAutoBuilder()
	e.mgr = NewManager(e.ctx, e.w, "", []Module{e.mod, NewDiamondMiner(), vein, chop, surf, build})
	e.step()
	if jobs := e.mgr.LiveState().Jobs; len(jobs) != 0 {
		t.Fatalf("idle jobs = %v, want none", jobs)
	}

	e.cmd(".nudge east 3")
	e.step()
	if jobs := e.mgr.LiveState().Jobs; !slices.Equal(jobs, []string{"move"}) {
		t.Fatalf("nudging jobs = %v, want [move]", jobs)
	}

	vein.job, chop.active = mineJobVein, true
	surf.setEnabled(true)
	surf.active = true
	build.job = &builderJob{State: "running"}
	got := e.mgr.LiveState().Jobs
	want := []string{"surface", "build", "move", "vein", "chop"}
	if !slices.Equal(got, want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}

	build.job.State = "paused"
	surf.setEnabled(false)
	if got := e.mgr.LiveState().Jobs; slices.Contains(got, "build") || slices.Contains(got, "surface") {
		t.Fatalf("paused build / disabled surface still listed: %v", got)
	}

	// AutoTunnel splits between "tunnel" (1x2/debris) and "tunnel3x3" (3x3 boreMode).
	at := NewAutoTunnel()
	e.mgr = NewManager(e.ctx, e.w, "", []Module{at})
	at.setEnabled(true)
	at.state = tunnelStateActive
	at.boreMode = false
	st1 := e.mgr.LiveState()
	if !slices.Equal(st1.Jobs, []string{"tunnel"}) || st1.Tunnel == "" || st1.Tunnel3x3 != "" {
		t.Fatalf("1x2 LiveState mismatch: jobs=%v tunnel=%q tunnel3x3=%q", st1.Jobs, st1.Tunnel, st1.Tunnel3x3)
	}
	at.boreMode = true
	st3 := e.mgr.LiveState()
	if !slices.Equal(st3.Jobs, []string{"tunnel3x3"}) || st3.Tunnel3x3 == "" || st3.Tunnel != "" {
		t.Fatalf("3x3 LiveState mismatch: jobs=%v tunnel=%q tunnel3x3=%q", st3.Jobs, st3.Tunnel, st3.Tunnel3x3)
	}
}
