package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAntiAFK_JumpsOnInterval(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewAntiAFK()
	m := NewManager(ctx, w, "", []Module{mod})
	if err := m.Set("antiafk", "interval", "5"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("antiafk", true); err != nil {
		t.Fatal(err)
	}

	// 99 ticks: no jump yet.
	for range 99 {
		_ = mod.OnTick(ctx, w)
	}
	in, _ := m.HandleClient(authInput(w.Self.Pos, 99))
	if in.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagStartJumping) {
		t.Fatal("jumped before interval elapsed")
	}

	// 100th tick (5s * 20Hz): next PlayerAuthInput gets all three jump flags.
	_ = mod.OnTick(ctx, w)
	in, _ = m.HandleClient(authInput(w.Self.Pos, 100))
	pai := in.(*packet.PlayerAuthInput)
	for _, f := range []int{packet.InputFlagStartJumping, packet.InputFlagJumping, packet.InputFlagJumpDown} {
		if !pai.InputData.Load(f) {
			t.Fatalf("expected jump flag %d to be set", f)
		}
	}

	// Subsequent PlayerAuthInput does not jump again until next interval.
	in2, _ := m.HandleClient(authInput(w.Self.Pos, 101))
	if in2.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagJumping) {
		t.Fatal("expected jump only on one PlayerAuthInput per interval")
	}
}

func TestAntiAFK_DisabledAndReset(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewAntiAFK()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.Set("antiafk", "interval", "5")
	_ = m.SetEnabled("antiafk", true)

	for range 100 {
		_ = mod.OnTick(ctx, w)
	}
	// Disable resets pending jump and counter.
	_ = m.SetEnabled("antiafk", false)
	in, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	if in.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagJumping) {
		t.Fatal("disabled AntiAFK must not set jump flags")
	}

	_ = m.SetEnabled("antiafk", true)
	in2, _ := m.HandleClient(authInput(w.Self.Pos, 2))
	if in2.(*packet.PlayerAuthInput).InputData.Load(packet.InputFlagJumping) {
		t.Fatal("re-enabled AntiAFK must not carry over stale pending jump")
	}
}
