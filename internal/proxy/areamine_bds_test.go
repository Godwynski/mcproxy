//go:build bedrockintegration

package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/auth"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestAreaMineCaveFloorFluidsAndDownBedrock verifies Area Mine live on local BDS:
// plugging lava & water, building a solid floor over a hollow cave without walling dry cave
// openings, free-look camera stability, and the `.miner area down 1` quick-deeper command.
//
//	$env:MC_AUTOTUNNEL_3X3_BDS = '127.0.0.1:19132'
//	go test -tags bedrockintegration ./internal/proxy -run '^TestAreaMineCaveFloorFluidsAndDownBedrock$' -count=1 -v -timeout 240s
func TestAreaMineCaveFloorFluidsAndDownBedrock(t *testing.T) {
	addrStr := os.Getenv("MC_AUTOTUNNEL_3X3_BDS")
	addr, err := netip.ParseAddrPort(addrStr)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("set MC_AUTOTUNNEL_3X3_BDS to the loopback address of the local Bedrock server (e.g. 127.0.0.1:19132)")
	}
	src, err := auth.TokenSource("../../token.json", os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	p, err := Listen("127.0.0.1:0", NetherNetTarget(addr.String(), log), src, log)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p.SetDataDir(dir)
	p.SetHacksPath(dir + "/hacks.json")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	go p.Serve()

	player := connectBDSBuilder(t, p, minecraft.Dialer{TokenSource: src})
	player.wait("spawn and inventory", func() bool { return player.eye.Y() < 320 && player.inventory != nil })

	name := player.conn.IdentityData().DisplayName
	var said []string
	var moveTurns int

	drainPackets := func(ticks int, perTick func(i int)) {
		for i := 0; i < ticks; i++ {
			if perTick != nil {
				perTick(i)
			}
			player.sendInput()
			deadline := time.Now().Add(50 * time.Millisecond)
			for time.Now().Before(deadline) {
				select {
				case pk := <-player.packets:
					player.observe(pk)
					switch pk := pk.(type) {
					case *packet.MovePlayer:
						if pk.Mode == packet.MoveModeReset {
							moveTurns++
						}
					case *packet.Text:
						said = append(said, pk.Message)
						t.Logf("chat: %s", pk.Message)
					}
				case err := <-player.readErr:
					t.Fatalf("player read error: %v", err)
				default:
					time.Sleep(5 * time.Millisecond)
				}
			}
		}
	}

	const ox, oy, oz = int32(200), int32(70), int32(200)
	console(t,
		"difficulty peaceful",
		"gamerule domobspawning false",
		"gamemode survival "+quote(name),
		"effect "+quote(name)+" resistance 9999 255 true",
		"effect "+quote(name)+" fire_resistance 9999 255 true",
		fmt.Sprintf("execute in overworld run tp %s %.1f %.1f %.1f", quote(name), float32(ox)+0.5, float32(oy), float32(oz)+0.5),
	)
	drainPackets(25, nil)
	console(t,
		"execute in overworld run tickingarea remove_all",
		fmt.Sprintf("execute in overworld run tickingarea add %d 0 %d %d 0 %d areatest", ox-10, oz-10, ox+16, oz+16),
	)
	time.Sleep(2 * time.Second)
	for cx := (ox - 16) >> 4; cx <= (ox + 16) >> 4; cx++ {
		for cz := (oz - 16) >> 4; cz <= (oz + 16) >> 4; cz++ {
			player.write(&packet.SubChunkRequest{
				Dimension: packet.DimensionOverworld,
				Position:  protocol.SubChunkPos{cx, oy >> 4, cz},
				Offsets:   []protocol.SubChunkOffset{{0, -1, 0}, {0, 0, 0}, {0, 1, 0}},
			})
		}
	}
	drainPackets(25, nil)
	console(t,
		// Solid stone base surrounding the pit, hollow cave beneath (ox+1..ox+2, oy-3..oy-1, oz..oz+2).
		fmt.Sprintf("execute in overworld run fill %d %d %d %d %d %d stone", ox-3, oy-4, oz-3, ox+5, oy+3, oz+5),
		fmt.Sprintf("execute in overworld run fill %d %d %d %d %d %d air", ox-2, oy, oz-2, ox+4, oy+4, oz+4),
		// Target 3x2x3 box at (ox..ox+2, oy..oy+1, oz..oz+2) with stone, interior lava, bordering water, hollow cave under floor, and dry cave opening on side.
		fmt.Sprintf("execute in overworld run fill %d %d %d %d %d %d stone", ox+1, oy, oz, ox+2, oy+1, oz+2),
		fmt.Sprintf("execute in overworld run fill %d %d %d %d %d %d air", ox+1, oy-3, oz, ox+2, oy-1, oz+2),
		fmt.Sprintf("execute in overworld run setblock %d %d %d lava", ox+1, oy, oz+1),
		fmt.Sprintf("execute in overworld run setblock %d %d %d water", ox+1, oy, oz+3),
		fmt.Sprintf("execute in overworld run setblock %d %d %d stone", ox+1, oy-1, oz+3),
		fmt.Sprintf("execute in overworld run setblock %d %d %d air", ox-1, oy, oz+1), // dry cave opening outside box
		"clear "+quote(name),
		"replaceitem entity "+quote(name)+" slot.hotbar 0 netherite_pickaxe",
		"replaceitem entity "+quote(name)+" slot.hotbar 1 cobblestone 64",
		"replaceitem entity "+quote(name)+" slot.hotbar 2 cobblestone 64",
		"replaceitem entity "+quote(name)+" slot.hotbar 3 cooked_chicken 32",
		fmt.Sprintf("execute in overworld run tp %s %.1f %.1f %.1f", quote(name), float32(ox)+0.5, float32(oy), float32(oz)+0.5),
	)
	drainPackets(25, nil)

	s := p.activeSession()
	if s == nil {
		t.Fatal("no active proxy session")
	}

	waitBlock := func(pos protocol.BlockPos, want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if got := bdsFixtureBlock(s, pos); got == want {
				return
			}
			drainPackets(2, nil)
		}
		t.Fatalf("timed out waiting for %v == %q (got %q)", pos, want, bdsFixtureBlock(s, pos))
	}
	waitBlock(protocol.BlockPos{ox + 1, oy, oz + 1}, "minecraft:lava")
	waitBlock(protocol.BlockPos{ox + 1, oy, oz + 3}, "minecraft:water")

	assertOverworldBlocks := func(checks []struct {
		pos  protocol.BlockPos
		want string
	}) {
		t.Helper()
		const logPath = "../../bds/console.log"
		before, _ := os.ReadFile(logPath)
		lines := make([]string, len(checks))
		for i, c := range checks {
			lines[i] = fmt.Sprintf("execute in overworld run testforblock %d %d %d %s", c.pos[0], c.pos[1], c.pos[2], c.want)
		}
		for i := 0; i < len(lines); i += 16 {
			console(t, lines[i:min(i+16, len(lines))]...)
		}
		got := map[protocol.BlockPos]bool{}
		for try := 0; try < 100; try++ {
			now, _ := os.ReadFile(logPath)
			for _, m := range answerRE.FindAllStringSubmatch(string(now[min(len(before), len(now)):]), -1) {
				var pos protocol.BlockPos
				_, _ = fmt.Sscan(m[2]+" "+m[3]+" "+m[4], &pos[0], &pos[1], &pos[2])
				got[pos] = strings.HasPrefix(m[1], "Successfully")
			}
			if len(got) >= len(checks) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		var bad []string
		for _, c := range checks {
			if !got[c.pos] {
				bad = append(bad, fmt.Sprintf("%v!=%s", c.pos, c.want))
			}
		}
		if len(bad) > 0 {
			t.Fatalf("BDS overworld block mismatches: %s", strings.Join(bad, ", "))
		}
	}

	runAreaUntilDone := func(label string, maxTicks int) {
		t.Helper()
		moveTurns = 0
		for tick := 0; tick < maxTicks; tick++ {
			drainPackets(1, func(int) {
				// Simulate the user freely looking around while digging.
				if tick%6 == 0 {
					player.yaw += 15
				}
			})
			if !s.hacks.LiveState().AreaActive {
				drainPackets(4, nil)
				t.Logf("[%s] stopped at tick=%d eye=%v said=%v", label, tick, player.eye, said)
				return
			}
			if tick%40 == 39 {
				t.Logf("[%s] tick=%d eye=%v area=%s", label, tick, player.eye, s.hacks.LiveState().Area)
			}
		}
		t.Fatalf("[%s] timed out after %d ticks (eye=%v area=%s said=%v)", label, maxTicks, player.eye, s.hacks.LiveState().Area, said)
	}

	_, _ = s.hacks.Command(fmt.Sprintf(".miner area pos1 %d %d %d", ox, oy, oz))
	_, _ = s.hacks.Command(fmt.Sprintf(".miner area pos2 %d %d %d", ox+2, oy+1, oz+2))
	if _, err := s.hacks.Command(".miner area start top"); err != nil {
		t.Fatal(err)
	}
	runAreaUntilDone("area-floor-fluids", 360)

	if moveTurns > 2 {
		t.Fatalf("expected free look without camera-turning MovePlayer spam, got %d reset turns", moveTurns)
	}
	assertOverworldBlocks([]struct {
		pos  protocol.BlockPos
		want string
	}{
		{protocol.BlockPos{ox + 1, oy, oz + 1}, "air"},          // former lava inside box cleared dry
		{protocol.BlockPos{ox + 2, oy, oz + 2}, "air"},          // dug interior
		{protocol.BlockPos{ox + 1, oy - 1, oz + 1}, "cobblestone"}, // cave floor filled
		{protocol.BlockPos{ox + 2, oy - 1, oz + 2}, "cobblestone"}, // cave floor filled
		{protocol.BlockPos{ox + 1, oy, oz + 3}, "cobblestone"},  // bordering water plugged
		{protocol.BlockPos{ox - 1, oy, oz + 1}, "air"},          // dry cave opening NOT walled off
	})

	// Now test the 1-click "1 level down" button/command on the finished box.
	said = nil
	if _, err := s.hacks.Command(".miner area down 1"); err != nil {
		t.Fatal(err)
	}
	runAreaUntilDone("area-down-1", 320)
	assertOverworldBlocks([]struct {
		pos  protocol.BlockPos
		want string
	}{
		{protocol.BlockPos{ox + 1, oy - 1, oz + 1}, "air"},          // previous floor layer dug out
		{protocol.BlockPos{ox + 1, oy - 2, oz + 1}, "cobblestone"},  // new solid floor built 1 level deeper
		{protocol.BlockPos{ox + 2, oy - 2, oz + 2}, "cobblestone"},  // new solid floor built 1 level deeper
	})
}
