package hack

import (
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

	// Lower-priority clear is also suppressed.
	if err := w.ClearActionbar(ctx, ActionbarHUD); err != nil {
		t.Fatalf("ClearActionbar HUD suppressed: %v", err)
	}
	if len(ctx.toClient) != 2 {
		t.Fatalf("lower-priority clear should be suppressed, got %d packets", len(ctx.toClient))
	}

	// Equal-priority clear succeeds and frees the slot.
	if err := w.ClearActionbar(ctx, ActionbarWarn); err != nil {
		t.Fatalf("ClearActionbar Warn: %v", err)
	}
	if len(ctx.toClient) != 3 {
		t.Fatalf("expected clear packet, got %d packets", len(ctx.toClient))
	}
	if pk, ok := ctx.toClient[2].(*packet.SetTitle); !ok || pk.ActionType != packet.TitleActionClear {
		t.Fatalf("expected TitleActionClear, got %#v", ctx.toClient[2])
	}
	if w.ActionbarBusy(ActionbarHUD) {
		t.Fatal("expected ActionbarBusy(ActionbarHUD) = false after clear")
	}
}
