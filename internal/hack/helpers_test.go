package hack

import (
	"sync"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// fakeCtx records everything modules send. Shared by all module tests.
type fakeCtx struct {
	mu       sync.Mutex
	toServer []packet.Packet
	toClient []packet.Packet
	said     []string
}

// saidCopy reads what was said, for tests where a module's goroutine may still be talking.
func (c *fakeCtx) saidCopy() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.said...)
}

func (c *fakeCtx) SendToServer(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.toServer = append(c.toServer, pk)
	return nil
}
func (c *fakeCtx) SendToClient(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.toClient = append(c.toClient, pk)
	return nil
}
func (c *fakeCtx) Say(msg string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.said = append(c.said, msg)
	return nil
}

// sent returns server-bound packets of type T.
func sentTo[T packet.Packet](pks []packet.Packet) []T {
	var out []T
	for _, pk := range pks {
		if p, ok := pk.(T); ok {
			out = append(out, p)
		}
	}
	return out
}

// testWorld is a world with the player (runtime 1, unique 1) at eye position (0, 65.62, 0)
// and a few items registered.
func testWorld() *World {
	return NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0, 64 + EyeHeight, 0},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:totem_of_undying", RuntimeID: 10},
			{Name: "minecraft:diamond_sword", RuntimeID: 11},
			{Name: "minecraft:cooked_beef", RuntimeID: 12},
			{Name: "minecraft:cobblestone", RuntimeID: 13},
			{Name: "minecraft:fishing_rod", RuntimeID: 14},
		},
	})
}

// item builds an item instance with a network ID and count.
func item(id int32, count uint16) protocol.ItemInstance {
	return protocol.ItemInstance{StackNetworkID: id + 1000, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: id}, Count: count}}
}

// authInput builds a PlayerAuthInput at eye position pos with the given flags set.
func authInput(pos mgl32.Vec3, tick uint64, flags ...int) *packet.PlayerAuthInput {
	in := protocol.NewInputFlags(packet.InputFlagCount)
	for _, f := range flags {
		in.Set(f)
	}
	return &packet.PlayerAuthInput{Position: pos, Tick: tick, InputData: in}
}

// spawnMob adds a mob to the world via the server packet path.
func spawnMob(w *World, rt uint64, typ string, pos mgl32.Vec3) {
	w.ObserveServer(&packet.AddActor{EntityRuntimeID: rt, EntityUniqueID: int64(rt), EntityType: typ, Position: pos})
}

// spawnPlayer adds a player (pos is eye position) via the server packet path.
func spawnPlayer(w *World, rt uint64, name string, pos mgl32.Vec3) {
	w.ObserveServer(&packet.AddPlayer{EntityRuntimeID: rt, Username: name, Position: pos,
		AbilityData: protocol.AbilityData{EntityUniqueID: int64(rt)}})
}

// setSyncForTest toggles synchronous planning and walker calls for deterministic tests.
func (m *DiamondMiner) setSyncForTest(on bool) { m.syncTest = on }

// serverInv feeds a server packet through the shared InvScreen, as Manager.HandleServer does
// first: answers to the modules' own stack requests are handled there and never reach the client.
func serverInv(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w.Inv.ObserveServer(ctx, pk) {
		return nil, true
	}
	return pk, false
}
