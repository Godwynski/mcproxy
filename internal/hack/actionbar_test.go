package hack

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestActionbarPriorityCoordination(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()

	// Low-priority HUD shows first.
	if err := w.ShowActionbar(ctx, ActionbarHUD, "HUD line", 20, 5); err != nil {
		t.Fatalf("ShowActionbar HUD: %v", err)
	}
	if len(ctx.toClient) != 1 {
		t.Fatalf("expected 1 packet, got %d", len(ctx.toClient))
	}

	// Higher-priority warning overrides HUD.
	if err := w.ShowActionbar(ctx, ActionbarWarn, "LOW HP", 30, 5); err != nil {
		t.Fatalf("ShowActionbar Warn: %v", err)
	}
	if len(ctx.toClient) != 2 {
		t.Fatalf("expected 2 packets, got %d", len(ctx.toClient))
	}
	if !w.ActionbarBusy(ActionbarHUD) {
		t.Fatal("expected ActionbarBusy(ActionbarHUD) = true while warning active")
	}

	// Lower-priority HUD is suppressed while warning is active.
	if err := w.ShowActionbar(ctx, ActionbarHUD, "HUD clobber", 20, 5); err != nil {
		t.Fatalf("ShowActionbar HUD suppressed: %v", err)
	}
	if len(ctx.toClient) != 2 {
		t.Fatalf("lower-priority HUD should be suppressed, got %d packets", len(ctx.toClient))
	}

	// A lower-priority release changes nothing.
	w.ReleaseActionbar(ActionbarHUD)
	if !w.ActionbarBusy(ActionbarHUD) {
		t.Fatal("a less important line released the warning")
	}

	// An equal-priority release frees the slot.
	w.ReleaseActionbar(ActionbarWarn)
	if len(ctx.toClient) != 2 {
		t.Fatalf("releasing the line sent something: it would wipe the server's titles, got %d packets", len(ctx.toClient))
	}
	if w.ActionbarBusy(ActionbarHUD) {
		t.Fatal("expected ActionbarBusy(ActionbarHUD) = false after clear")
	}
}

func TestLavaWarningIsNotOverwritten(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	NewLavaGuard().markLavaDanger(ctx, w, nil, "ABOVE", true)
	_ = w.ShowActionbar(ctx, ActionbarTask, "Tower 3/90", 30, 5)
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "LAVA ABOVE") {
		t.Fatalf("the lava warning was overwritten: %+v", titles)
	}
	if !w.ActionbarBusy(ActionbarTask) {
		t.Error("the coordinates line would overwrite the lava warning")
	}
}

func TestTaskLineHidesTheCoordinatesLine(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	_ = w.ShowActionbar(ctx, ActionbarTask, "Tower 3/90", 30, 5)
	if !w.ActionbarBusy(ActionbarHUD) {
		t.Fatal("the coordinates line and the task line would take turns")
	}
	w.ReleaseActionbar(ActionbarTask)
	if w.ActionbarBusy(ActionbarHUD) {
		t.Error("the coordinates line stays away after the task ended")
	}
}
