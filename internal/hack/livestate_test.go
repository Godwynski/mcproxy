package hack

import (
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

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
}
