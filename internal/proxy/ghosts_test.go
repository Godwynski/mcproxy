package proxy

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/hack"
)

func ghostWorld() minecraft.GameData {
	return minecraft.GameData{EntityRuntimeID: 7, UseBlockNetworkIDHashes: true, ServerBlockStateChecksum: 5,
		CustomBlocks: []protocol.BlockEntry{{Name: "shop:sign", Properties: map[string]any{"molangVersion": int32(13)}}}}
}

func blockNames(gd minecraft.GameData) string {
	var names []string
	for _, b := range gd.CustomBlocks {
		names = append(names, b.Name)
	}
	return strings.Join(names, " ")
}

const withGhosts = "shop:sign mcproxy:ghost mcproxy:ghost_wrong mcproxy:ghost_clear"

func TestGameLearnsTheGhostBlocksOnlyWhenAsked(t *testing.T) {
	p, joined := lookProxyTo(t, true, ghostWorld())
	c := enter(t, p)
	within(t, joined, "the server side")
	if got := c.GameData(); blockNames(got) != "shop:sign" || got.ServerBlockStateChecksum != 5 {
		t.Fatalf("with the setting off the game got %q, checksum %d", blockNames(got), got.ServerBlockStateChecksum)
	}
	leave(t, p, c)

	if err := p.HackSet(hack.GameLookID, "ghosts", "true"); err != nil {
		t.Fatal(err)
	}
	c = enter(t, p)
	srv := within(t, joined, "the server side")
	if got := c.GameData(); blockNames(got) != withGhosts || got.ServerBlockStateChecksum != 0 {
		t.Fatalf("the game got %q, checksum %d", blockNames(got), got.ServerBlockStateChecksum)
	}
	if pack, _ := given(t, c); !pack.Ghosts {
		t.Fatal("the game has the blocks but not their pictures")
	}

	// Whatever the game says about a ghost stops at the proxy.
	click := &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock, BlockRuntimeID: clientpack.GhostPlace.ID()}
	for _, pk := range []packet.Packet{&packet.InventoryTransaction{TransactionData: click}, &packet.RequestChunkRadius{ChunkRadius: 9}} {
		if err := c.WritePacket(pk); err != nil {
			t.Fatal(err)
		}
	}
	for {
		pk, err := srv.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := pk.(*packet.InventoryTransaction); ok {
			t.Fatal("the click on a ghost reached the server")
		}
		if r, ok := pk.(*packet.RequestChunkRadius); ok && r.ChunkRadius == 9 {
			return
		}
	}
}

func TestServerThatNumbersItsBlocksKeepsItsWorld(t *testing.T) {
	world := ghostWorld()
	world.UseBlockNetworkIDHashes = false
	p, _ := lookProxyTo(t, true, world)
	if err := p.HackSet(hack.GameLookID, "ghosts", "true"); err != nil {
		t.Fatal(err)
	}
	c := enter(t, p)
	if got := c.GameData(); blockNames(got) != "shop:sign" || got.ServerBlockStateChecksum != 5 {
		t.Fatalf("the game got %q, checksum %d", blockNames(got), got.ServerBlockStateChecksum)
	}
	for !strings.Contains(next[*packet.Text](t, c).Message, "see-through building preview is not available here") {
	}
}
