//go:build bedrockintegration

package proxy

import (
	"context"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/hack"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Set MC_AUTOTUNNEL_BDS to the loopback address of a disposable offline NetherNet server whose console
// takes the "Fixture console command" lines this test logs (scripts like bdsrun.py forward them).
// It builds a sealed netherrack block in the Nether with two Ancient Debris, one with lava beside it,
// fills the inventory with netherrack, and runs AutoTunnel's Debris mode unattended to the end.
func TestAutoTunnelDebrisBedrock(t *testing.T) {
	addr, err := netip.ParseAddrPort(os.Getenv("MC_AUTOTUNNEL_BDS"))
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("set MC_AUTOTUNNEL_BDS to the loopback address of the disposable Bedrock server")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	p, err := Listen("127.0.0.1:0", NetherNetTarget(addr.String(), log), nil, log)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p.SetDataDir(dir)
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	go p.Serve()

	id := uuid.NewString()
	name := "Tun" + id[:8]
	player := connectBDSBuilder(t, p, minecraft.Dialer{IdentityData: login.IdentityData{Identity: id, DisplayName: name}})
	player.wait("spawn and inventory", func() bool { return player.eye.Y() < 320 && player.inventory != nil })

	console := func(cmd string) { t.Logf("Fixture console command %s", cmd) }
	debrisFar := protocol.BlockPos{6, 15, 4}
	debrisLava := protocol.BlockPos{10, 15, 0}
	lava := protocol.BlockPos{10, 15, 1}
	console("difficulty peaceful")
	console("gamerule domobspawning false")
	console("execute in nether run tickingarea add -16 0 -16 31 0 15 tunnelfixture")
	time.Sleep(3 * time.Second)
	console("execute in nether run fill -2 10 -6 20 22 6 netherrack")
	console("execute in nether run fill 0 15 0 0 16 0 air")
	console("execute in nether run setblock 6 15 4 ancient_debris")
	console("execute in nether run setblock 10 15 0 ancient_debris")
	console("execute in nether run setblock 10 15 1 lava")
	console("clear " + name)
	console("give " + name + " netherite_pickaxe")
	console("give " + name + " netherrack 2240") // every other slot: the drop has to make room for debris
	console("execute in nether run tp " + name + " 0.5 15 0.5")

	var rid uint64 = player.conn.GameData().EntityRuntimeID
	var said []string
	nether := false
	requested := false
	deadline := time.Now().Add(240 * time.Second)
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	started := false
	plugged := false
	quitMsg := ""
	player.writeErr = func(err error) { quitMsg = "write: " + err.Error() } // the unattended quit closes the connection
	tries, lastTry := 0, time.Time{}
	for quitMsg == "" && time.Now().Before(deadline) {
		select {
		case <-ticks.C:
			player.sendInput()
		case err := <-player.readErr:
			quitMsg = "read: " + err.Error()
		case pk := <-player.packets:
			player.observe(pk)
			if player.changed[lava] == "minecraft:netherrack" {
				plugged = true // the cell may be dug through later; the plug is what must have happened first
			}
			if player.changed[debrisLava] == "minecraft:air" && !plugged {
				t.Fatal("the lava-guarded debris was broken before its lava was plugged")
			}
			switch pk := pk.(type) {
			case *packet.ChangeDimension:
				player.eye = pk.Position
				t.Logf("dimension change to %d at %v", pk.Dimension, pk.Position)
				nether = pk.Dimension == packet.DimensionNether
				player.write(&packet.PlayerAction{EntityRuntimeID: rid, ActionType: protocol.PlayerActionDimensionChangeDone})
			case *packet.Text:
				said = append(said, pk.Message)
				t.Logf("chat: %s", pk.Message)
			case *packet.Disconnect:
				quitMsg = pk.Message
			}
		}
		if !nether || started {
			continue
		}
		if !requested && player.eye.Y() < 40 {
			requested = true
			console("kill @e[type=!player]")
			for cx := int32(-2); cx <= 2; cx++ {
				for cz := int32(-2); cz <= 1; cz++ {
					player.write(&packet.SubChunkRequest{Dimension: packet.DimensionNether,
						Position: protocol.SubChunkPos{cx, 0, cz}, Offsets: []protocol.SubChunkOffset{{0, 0, 0}, {0, 1, 0}}})
				}
			}
		}
		s := p.activeSession()
		if !requested || s == nil || bdsFixtureBlock(s, debrisLava) != "minecraft:ancient_debris" || bdsFixtureBlock(s, protocol.BlockPos{0, 14, 0}) != "minecraft:netherrack" {
			continue
		}
		if time.Since(lastTry) < time.Second {
			continue
		}
		lastTry = time.Now()
		if tries++; tries > 10 {
			t.Fatalf("AutoTunnel did not start in the fixture at %v: %v", player.eye, said)
		}
		_ = s.hacks.Set("autotunnel", "quit_on_stop", "on")
		_ = s.hacks.Set("autotunnel", "avoid_mobs", "off")
		if _, err := s.hacks.Command(".autotunnel start debris east 14"); err != nil {
			t.Fatal(err)
		}
		mod, _ := s.hacks.Module("autotunnel")
		started = mod.(*hack.AutoTunnel).Enabled()
		t.Logf("start attempt %d at eye %v: started=%v", tries, player.eye, started)
	}
	all := strings.Join(said, "\n")
	t.Logf("ended with %q, debris in inventory %d, lava cell now %q", quitMsg, player.count("minecraft:ancient_debris"), player.changed[lava])
	if !started {
		t.Fatalf("fixture never became ready (nether=%v requested=%v at %v)", nether, requested, player.eye)
	}
	// Natural terrain around the fixture decides where the run ends; any stop must quit the game.
	if !strings.Contains(quitMsg, "AutoTunnel stopped") {
		t.Fatalf("expected the unattended quit when the run stopped, got %q; chat: %s", quitMsg, all)
	}
	// Natural Nether terrain around the fixture may hold more debris; the two placed ones must be among them.
	if got := player.count("minecraft:ancient_debris"); got < 2 || player.changed[debrisFar] != "minecraft:air" || player.changed[debrisLava] != "minecraft:air" {
		t.Fatalf("picked up %d Ancient Debris; far %v now %q, lava-guarded %v now %q; chat: %s",
			got, debrisFar, player.changed[debrisFar], debrisLava, player.changed[debrisLava], all)
	}
	if !plugged {
		t.Fatalf("lava beside the debris was never plugged (now %q)", player.changed[lava])
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "autotunnel_trail*.json"))
	if len(matches) != 1 {
		t.Fatalf("way out not saved: %v", matches)
	}
}
