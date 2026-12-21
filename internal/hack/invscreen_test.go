package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestInvScreenOpensBeforeAutoTotemRequest(t *testing.T) {
	w := testWorld()
	w.Inventory[14] = item(10, 1)
	ctx := &fakeCtx{}
	mod := NewAutoTotem()
	mod.setEnabled(true)
	if err := mod.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("got %d packets", len(ctx.toServer))
	}
	if _, ok := ctx.toServer[0].(*packet.Interact); !ok {
		t.Fatalf("first packet = %T, want inventory open", ctx.toServer[0])
	}
}

func TestInvScreenSharedLifecycle(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", nil)
	answered := map[int32]uint8{}
	for _, id := range []int32{-1, -3} {
		done := func(r protocol.ItemStackResponse) { answered[r.RequestID] = r.Status }
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: id}, nil, done); err != nil {
			t.Fatal(err)
		}
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("opening packets: %d", len(ctx.toServer))
	}
	if _, drop := m.HandleServer(&packet.ContainerOpen{WindowID: 7, ContainerType: 0xff}); !drop {
		t.Fatal("own open leaked")
	}
	if len(ctx.toServer) != 3 {
		t.Fatalf("requests not sent: %v", ctx.toServer)
	}
	// The client never sent -1, so its answer goes to the module and never to the client.
	if _, drop := m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -1, Status: 7}}}); !drop {
		t.Fatal("answer to our own request leaked to the client")
	}
	if st, ok := answered[-1]; !ok || st != 7 {
		t.Fatalf("done not called with the answer: %v", answered)
	}
	if len(ctx.toServer) != 3 {
		t.Fatal("closed before all responses")
	}
	// A packet mixing the client's answer with ours keeps only the client's.
	out, drop := m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: 5}, {RequestID: -3}}})
	if rs := out.(*packet.ItemStackResponse).Responses; drop || len(rs) != 1 || rs[0].RequestID != 5 {
		t.Fatalf("mixed answers = %v drop=%v, want only the client's 5", out, drop)
	}
	if _, ok := answered[-3]; !ok {
		t.Fatal("done not called for -3")
	}
	close, ok := ctx.toServer[3].(*packet.ContainerClose)
	if !ok || close.WindowID != 7 || close.ContainerType != 0xf7 {
		t.Fatalf("close = %#v", ctx.toServer[3])
	}
	if _, drop := m.HandleServer(&packet.ContainerClose{WindowID: 7, ContainerType: 0xf7}); !drop {
		t.Fatal("own close leaked")
	}
}

func TestInvScreenUserAndTimeout(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", nil)
	m.HandleClient(&packet.Interact{ActionType: packet.InteractActionOpenInventory})
	if _, drop := m.HandleServer(&packet.ContainerOpen{WindowID: 9, ContainerType: 0xff}); drop {
		t.Fatal("user open dropped")
	}
	if err := w.Inv.Send(ctx, 1, protocol.ItemStackRequest{RequestID: -1}, nil, nil); err != nil {
		t.Fatal(err)
	}
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -1}}})
	if len(ctx.toServer) != 1 {
		t.Fatalf("user screen generated extra packets: %v", ctx.toServer)
	}
	m.HandleClient(&packet.ContainerClose{WindowID: 9})
	if _, drop := m.HandleServer(&packet.ContainerClose{WindowID: 9}); drop {
		t.Fatal("user close dropped")
	}
	failed := 0
	if err := w.Inv.Send(ctx, 1, protocol.ItemStackRequest{RequestID: -3}, func() { failed++ }, nil); err != nil {
		t.Fatal(err)
	}
	for range 39 {
		m.tickOnce()
	}
	if failed != 0 {
		t.Fatal("timed out early")
	}
	m.tickOnce()
	if failed != 1 {
		t.Fatalf("failures = %d", failed)
	}
}

func TestInvScreenAutoTotemServerFlow(t *testing.T) {
	w := testWorld()
	totem := item(10, 1)
	w.Inventory[14] = totem
	ctx := &fakeCtx{}
	mod := NewAutoTotem()
	m := NewManager(ctx, w, "", []Module{mod})
	mod.setEnabled(true)
	m.tickOnce()
	if _, ok := ctx.toServer[0].(*packet.Interact); !ok {
		t.Fatalf("first packet: %T", ctx.toServer[0])
	}
	if _, drop := m.HandleServer(&packet.ContainerOpen{WindowID: 2, ContainerType: 0xff}); !drop {
		t.Fatal("open leaked")
	}
	req, ok := ctx.toServer[1].(*packet.ItemStackRequest)
	if !ok {
		t.Fatalf("second packet: %T", ctx.toServer[1])
	}
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: req.Requests[0].RequestID, Status: protocol.ItemStackResponseStatusOK}}})
	if _, ok := ctx.toServer[2].(*packet.ContainerClose); !ok {
		t.Fatalf("third packet: %T", ctx.toServer[2])
	}
	if w.Offhand.StackNetworkID != totem.StackNetworkID {
		t.Fatal("totem not equipped")
	}
}

func TestInvScreenAutoTotemTimeoutRollsBack(t *testing.T) {
	w := testWorld()
	totem := item(10, 1)
	w.Inventory[14] = totem
	ctx := &fakeCtx{}
	mod := NewAutoTotem()
	m := NewManager(ctx, w, "", []Module{mod})
	mod.setEnabled(true)
	m.tickOnce()
	mod.setEnabled(false)
	for range 40 {
		m.tickOnce()
	}
	if w.Inventory[14].StackNetworkID != totem.StackNetworkID || w.Offhand.Stack.Count != 0 || len(mod.pending) != 0 {
		t.Fatal("timeout did not roll back")
	}
}

// Existing module unit tests exercise requests with the player's inventory already open.
func openTestUserInventory(w *World) {
	w.Inv.ObserveClient(&packet.Interact{ActionType: packet.InteractActionOpenInventory})
	w.Inv.ObserveServer(&fakeCtx{}, &packet.ContainerOpen{WindowID: 1, ContainerType: 0xff})
}

func TestInvScreenTwoModulesShareOpen(t *testing.T) {
	w := testWorld()
	w.ItemNames[idIronHelmet] = "minecraft:iron_helmet"
	w.Inventory[14] = item(10, 1)
	w.Inventory[15] = item(idIronHelmet, 1)
	ctx := &fakeCtx{}
	totem := NewAutoTotem()
	armor := NewAutoArmor()
	m := NewManager(ctx, w, "", []Module{totem, armor})
	totem.setEnabled(true)
	armor.setEnabled(true)
	m.tickOnce()
	if len(ctx.toServer) != 1 {
		t.Fatalf("got %d opens", len(ctx.toServer))
	}
	m.HandleServer(&packet.ContainerOpen{WindowID: 3, ContainerType: 0xff})
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	for _, req := range reqs {
		m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: req.Requests[0].RequestID, Status: protocol.ItemStackResponseStatusOK}}})
	}
	if len(sentTo[*packet.ContainerClose](ctx.toServer)) != 1 {
		t.Fatal("expected one close")
	}
}

func TestInvScreenTimeoutRollsBackArmorAndReplenish(t *testing.T) {
	w := armorWorld()
	w.ItemNames[13] = "minecraft:cobblestone"
	armorItem := item(idIronHelmet, 1)
	reserve := item(13, 20)
	hotbar := item(13, 2)
	w.Inventory[12] = armorItem
	w.Inventory[13] = reserve
	w.Inventory[1] = hotbar
	ctx := &fakeCtx{}
	armor := NewAutoArmor()
	refill := NewAutoReplenish()
	m := NewManager(ctx, w, "", []Module{armor, refill})
	armor.setEnabled(true)
	refill.setEnabled(true)
	m.tickOnce()
	armor.setEnabled(false)
	refill.setEnabled(false)
	for range 40 {
		m.tickOnce()
	}
	if w.Inventory[12].StackNetworkID != armorItem.StackNetworkID || w.Armour[0].Stack.Count != 0 {
		t.Fatal("armor rollback failed")
	}
	if w.Inventory[13].Stack.Count != reserve.Stack.Count || w.Inventory[1].Stack.Count != hotbar.Stack.Count {
		t.Fatal("replenish rollback failed")
	}
	if len(armor.pending) != 0 || len(refill.pending) != 0 {
		t.Fatal("pending requests retained")
	}
}

// An answer that arrives after its module was turned off is still kept from the client and still
// undoes the module's local move.
func TestStackAnswerAfterModuleDisabled(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	totem := item(10, 1)
	w.Inventory[14] = totem
	ctx := &fakeCtx{}
	mod := NewAutoTotem()
	m := NewManager(ctx, w, "", []Module{mod})
	if err := m.SetEnabled("autototem", true); err != nil {
		t.Fatal(err)
	}
	m.tickOnce()
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || w.Offhand.Stack.Count != 1 {
		t.Fatalf("totem move not sent/predicted: %d requests, offhand=%+v", len(reqs), w.Offhand)
	}
	if err := m.SetEnabled("autototem", false); err != nil {
		t.Fatal(err)
	}
	_, drop := m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: reqs[0].Requests[0].RequestID, Status: protocol.ItemStackResponseStatusError},
	}})
	if !drop {
		t.Fatal("answer for a disabled module's request leaked to the client")
	}
	if w.Offhand.Stack.Count != 0 || w.Inventory[14].Stack.Count != 1 {
		t.Fatalf("rejected move not undone: offhand=%+v slot14=%+v", w.Offhand, w.Inventory[14])
	}
}

func openOwnInvWithPending(t *testing.T, ctx *fakeCtx, m *Manager, w *World, reqID int32, fail func(), done func(protocol.ItemStackResponse)) {
	t.Helper()
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID}, fail, done); err != nil {
		t.Fatal(err)
	}
	if _, drop := m.HandleServer(&packet.ContainerOpen{WindowID: 7, ContainerType: 0xff}); !drop {
		t.Fatal("own open leaked")
	}
	if w.Inv.state != 2 || len(w.Inv.pending) != 1 {
		t.Fatalf("expected state=2 with 1 pending, got state=%d pending=%v", w.Inv.state, w.Inv.pending)
	}
}

func TestInvScreenState2ContainerClose(t *testing.T) {
	t.Run("matching window swallows close and fails pending", func(t *testing.T) {
		w := testWorld()
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", nil)
		failed := 0
		var errStatus uint8
		openOwnInvWithPending(t, ctx, m, w, -1001, func() { failed++ }, nil)
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: -1003}, nil, func(r protocol.ItemStackResponse) {
			errStatus = r.Status
		}); err != nil {
			t.Fatal(err)
		}
		if _, drop := m.HandleServer(&packet.ContainerClose{WindowID: 7, ContainerType: 0xff, ServerSide: true}); !drop {
			t.Fatal("matching close for our own screen must be swallowed")
		}
		if w.Inv.state != 0 || len(w.Inv.pending) != 0 || failed != 1 || errStatus != protocol.ItemStackResponseStatusError {
			t.Fatalf("state=%d pending=%v failed=%d errStatus=%d", w.Inv.state, w.Inv.pending, failed, errStatus)
		}
		// Screen can reopen cleanly afterwards.
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: -1005}, nil, nil); err != nil {
			t.Fatal(err)
		}
		if w.Inv.state != 1 {
			t.Fatalf("could not reopen after ContainerClose: state=%d", w.Inv.state)
		}
	})

	t.Run("server-forced close on another window resets state without swallowing", func(t *testing.T) {
		w := testWorld()
		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", nil)
		failed := 0
		openOwnInvWithPending(t, ctx, m, w, -1001, func() { failed++ }, nil)
		if _, drop := m.HandleServer(&packet.ContainerClose{WindowID: 99, ServerSide: true}); drop {
			t.Fatal("forced close for another window must not be swallowed")
		}
		if w.Inv.state != 0 || len(w.Inv.pending) != 0 || failed != 1 {
			t.Fatalf("state=%d pending=%v failed=%d", w.Inv.state, w.Inv.pending, failed)
		}
	})
}

func TestInvScreenState2RespawnAndChangeDimension(t *testing.T) {
	for _, tc := range []struct {
		name string
		pk   packet.Packet
	}{
		{"Respawn", &packet.Respawn{}},
		{"ChangeDimension", &packet.ChangeDimension{Dimension: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := testWorld()
			ctx := &fakeCtx{}
			m := NewManager(ctx, w, "", nil)
			failed := 0
			openOwnInvWithPending(t, ctx, m, w, -1001, func() { failed++ }, nil)
			w.Inv.closeAcks = map[byte]int{7: 1}
			if _, drop := m.HandleServer(tc.pk); drop {
				t.Fatalf("%s must not be swallowed", tc.name)
			}
			if w.Inv.state != 0 || len(w.Inv.pending) != 0 || failed != 1 || len(w.Inv.closeAcks) != 0 {
				t.Fatalf("state=%d pending=%v failed=%d closeAcks=%v", w.Inv.state, w.Inv.pending, failed, w.Inv.closeAcks)
			}
		})
	}
}

func TestInvScreenState2ResponseTimeout(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", nil)
	failed := 0
	openOwnInvWithPending(t, ctx, m, w, -1001, func() { failed++ }, nil)

	// Unrelated client response must not reset our timeout.
	for range 20 {
		m.tickOnce()
	}
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: 42}}})
	for range 19 {
		m.tickOnce()
	}
	if failed != 0 || w.Inv.state != 2 {
		t.Fatalf("timed out early: failed=%d state=%d", failed, w.Inv.state)
	}
	m.tickOnce()
	if failed != 1 || w.Inv.state != 0 || len(w.Inv.pending) != 0 {
		t.Fatalf("timeout did not reset state: failed=%d state=%d pending=%v", failed, w.Inv.state, w.Inv.pending)
	}
	closes := sentTo[*packet.ContainerClose](ctx.toServer)
	if len(closes) != 1 || closes[0].WindowID != 7 {
		t.Fatalf("expected one ContainerClose for window 7, got %+v", closes)
	}
	if _, drop := m.HandleServer(&packet.ContainerClose{WindowID: 7, ContainerType: 0xf7}); !drop {
		t.Fatal("ack for timeout close leaked to client")
	}
}
