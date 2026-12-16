package hack

import (
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoTotemInventoryAndHotbarMoves(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	totem := item(10, 1)
	w.Inventory[15] = totem

	m := NewAutoTotem()
	m.setEnabled(true)
	ctx := &fakeCtx{}

	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}

	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || len(reqs[0].Requests) != 1 {
		t.Fatalf("expected 1 ItemStackRequest with 1 request, got %+v", reqs)
	}
	req := reqs[0].Requests[0]
	if req.RequestID != -1001 {
		t.Fatalf("first RequestID = %d, want -1001", req.RequestID)
	}
	if len(req.Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(req.Actions))
	}
	act, ok := req.Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok {
		t.Fatalf("expected PlaceStackRequestAction, got %T", req.Actions[0])
	}
	if act.Count != 1 ||
		act.Source.Container.ContainerID != protocol.ContainerInventory ||
		act.Source.Slot != 15 ||
		act.Source.StackNetworkID != totem.StackNetworkID ||
		act.Destination.Container.ContainerID != protocol.ContainerOffhand ||
		act.Destination.Slot != 1 {
		t.Fatalf("unexpected action: %+v", act)
	}

	// Client InventorySlot updates & World sync.
	slots := sentTo[*packet.InventorySlot](ctx.toClient)
	if len(slots) != 2 {
		t.Fatalf("expected 2 client InventorySlot packets, got %d", len(slots))
	}
	if slots[0].WindowID != protocol.WindowIDInventory || slots[0].Slot != 15 || slots[0].NewItem.Stack.Count != 0 {
		t.Fatalf("unexpected source clear slot packet: %+v", slots[0])
	}
	if slots[1].WindowID != protocol.WindowIDOffHand || slots[1].Slot != 0 || !reflect.DeepEqual(slots[1].NewItem, totem) {
		t.Fatalf("unexpected offhand slot packet: %+v", slots[1])
	}
	if w.Inventory[15].Stack.Count != 0 || !reflect.DeepEqual(w.Offhand, totem) {
		t.Fatalf("world state not updated: inv=%+v offhand=%+v", w.Inventory[15], w.Offhand)
	}

	// Cooldown: next 9 ticks do nothing even if offhand pops; 10th tick after first swaps from hotbar.
	w.Offhand = protocol.ItemInstance{}
	hotbarTotem := item(10, 1)
	w.Inventory[3] = hotbarTotem
	ctx = &fakeCtx{}
	for range 9 {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected cooldown to block attempts for 9 ticks, got %d packets", len(ctx.toServer))
	}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	reqs = sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || reqs[0].Requests[0].RequestID != -1003 {
		t.Fatalf("expected 2nd request with ID -1003, got %+v", reqs)
	}
	act2 := reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if act2.Source.Container.ContainerID != protocol.ContainerHotBar || act2.Source.Slot != 3 {
		t.Fatalf("expected ContainerHotBar slot 3, got %+v", act2.Source)
	}
}

func TestAutoTotemGuards(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	w.Inventory[0] = item(10, 1)
	m := NewAutoTotem()
	m.setEnabled(true)
	ctx := &fakeCtx{}

	// Dead player does nothing.
	w.Self.Dead = true
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no swap while dead")
	}

	// Non-empty offhand does nothing.
	w.Self.Dead = false
	w.Offhand = item(13, 1)
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no swap when offhand occupied")
	}

	// Empty offhand but no totem in inventory does nothing.
	w.Offhand = protocol.ItemInstance{}
	w.Inventory[0] = item(11, 1)
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no swap when no totem available")
	}
}

func TestAutoTotemFiltersItemStackResponse(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	w.Inventory[1] = item(10, 1)
	w.Inventory[2] = item(10, 1)

	m := NewAutoTotem()
	m.setEnabled(true)
	ctx := &fakeCtx{}

	// Trigger first request (-1001).
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}

	// Packet containing only our response -> dropped completely.
	out, drop := serverInv(ctx, w, &packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{{RequestID: -1001}},
	})
	if !drop || out != nil {
		t.Fatalf("expected packet dropped when only our response present")
	}

	// Trigger second request (-1003) after cooldown.
	w.Offhand = protocol.ItemInstance{}
	for range 10 {
		_ = m.OnTick(ctx, w)
	}

	// Mixed response: ours (-1003) and client's (-3) -> ours stripped, client's kept.
	out, drop = serverInv(ctx, w, &packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{
			{RequestID: -3},
			{RequestID: -1003},
		},
	})
	if drop {
		t.Fatalf("expected mixed packet not dropped")
	}
	resp := out.(*packet.ItemStackResponse)
	if len(resp.Responses) != 1 || resp.Responses[0].RequestID != -3 {
		t.Fatalf("expected only client response -3 kept, got %+v", resp.Responses)
	}

	// Unrelated response -> untouched.
	orig := &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -5}}}
	out, drop = serverInv(ctx, w, orig)
	if drop || out != orig {
		t.Fatalf("expected unrelated response untouched")
	}
}

func TestAutoTotemOnlyOnPopAndPopQuit(t *testing.T) {
	t.Run("only_on_pop_ignores_empty_offhand_on_tick", func(t *testing.T) {
		w := testWorld()
		ctx := &fakeCtx{}
		w.Inventory[15] = item(10, 1)
		m := NewAutoTotem()
		m.onlyOnPop.Value = true
		_ = m.OnEnable(ctx, w)

		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		if len(ctx.toServer) != 0 || w.Offhand.Stack.Count != 0 {
			t.Fatalf("only_on_pop moved totem on tick without a pop")
		}
	})

	t.Run("pop_replaces_then_quits_and_shuts_down", func(t *testing.T) {
		w := testWorld()
		openTestUserInventory(w)
		ctx := &fakeCtx{}
		spare := item(10, 1)
		w.Inventory[15] = spare
		w.Offhand = item(10, 1)

		m := NewAutoTotem()
		m.onlyOnPop.Value = true
		m.onPopQuit.Value = true
		shutCalled := 0
		m.SetShutdown(func() { shutCalled++ })
		_ = m.OnEnable(ctx, w)

		// Another entity's totem pop does nothing.
		m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID + 1, EventType: packet.ActorEventTalismanActivate})
		if len(ctx.toServer) != 0 || len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 || shutCalled != 0 {
			t.Fatal("reacted to another entity's totem pop")
		}

		// Self totem pop: replaces offhand first, does NOT disconnect until server confirms.
		m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID, EventType: packet.ActorEventTalismanActivate})
		reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
		if len(reqs) != 1 {
			t.Fatalf("expected 1 ItemStackRequest to equip spare totem, got %d", len(reqs))
		}
		if len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 || shutCalled != 0 {
			t.Fatal("disconnected before server confirmed replacement totem")
		}
		if w.Offhand.StackNetworkID != spare.StackNetworkID {
			t.Fatalf("expected spare totem in offhand, got %+v", w.Offhand)
		}

		// Server confirms replacement -> fast quit + shutdown!
		reqID := reqs[0].Requests[0].RequestID
		serverInv(ctx, w, &packet.ItemStackResponse{
			Responses: []protocol.ItemStackResponse{{RequestID: reqID, Status: protocol.ItemStackResponseStatusOK}},
		})
		if len(sentTo[*packet.Disconnect](ctx.toClient)) != 1 || shutCalled != 1 {
			t.Fatalf("expected disconnect + shutdown after confirm, disconnects=%d shut=%d", len(sentTo[*packet.Disconnect](ctx.toClient)), shutCalled)
		}
	})

	t.Run("pop_without_spare_quits_and_shuts_down_immediately", func(t *testing.T) {
		w := testWorld()
		ctx := &fakeCtx{}
		m := NewAutoTotem()
		m.onlyOnPop.Value = true
		m.onPopQuit.Value = true
		shutCalled := 0
		m.SetShutdown(func() { shutCalled++ })
		_ = m.OnEnable(ctx, w)

		m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID, EventType: packet.ActorEventTalismanActivate})
		if len(sentTo[*packet.Disconnect](ctx.toClient)) != 1 || shutCalled != 1 {
			t.Fatalf("expected immediate disconnect + shutdown with no spare, disconnects=%d shut=%d", len(sentTo[*packet.Disconnect](ctx.toClient)), shutCalled)
		}
	})

	t.Run("pop_replace_timeout_still_quits_and_shuts_down", func(t *testing.T) {
		w := testWorld()
		ctx := &fakeCtx{}
		w.Inventory[15] = item(10, 1)
		m := NewAutoTotem()
		m.onlyOnPop.Value = true
		m.onPopQuit.Value = true
		shutCalled := 0
		m.SetShutdown(func() { shutCalled++ })
		_ = m.OnEnable(ctx, w)

		m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID, EventType: packet.ActorEventTalismanActivate})
		for range autototemPopQuitTimeout {
			_ = m.OnTick(ctx, w)
		}
		if len(sentTo[*packet.Disconnect](ctx.toClient)) != 1 || shutCalled != 1 {
			t.Fatalf("expected timeout disconnect + shutdown, disconnects=%d shut=%d", len(sentTo[*packet.Disconnect](ctx.toClient)), shutCalled)
		}
	})
}
