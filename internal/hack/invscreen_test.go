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
	for _, id := range []int32{-1, -3} {
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: id}, nil); err != nil {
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
	if _, drop := m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -1}}}); drop {
		t.Fatal("response dropped")
	}
	if len(ctx.toServer) != 3 {
		t.Fatal("closed before all responses")
	}
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -3}}})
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
	if err := w.Inv.Send(ctx, 1, protocol.ItemStackRequest{RequestID: -1}, nil); err != nil {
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
	if err := w.Inv.Send(ctx, 1, protocol.ItemStackRequest{RequestID: -3}, func() { failed++ }); err != nil {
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
