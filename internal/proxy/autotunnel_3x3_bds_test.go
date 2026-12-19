//go:build bedrockintegration

package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/auth"
	"mcproxy/internal/hack"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestAutoTunnel3x3Bedrock connects a real authenticated client through the proxy to the local
// Bedrock Dedicated Server (started via scripts/bds_console.py) and exercises 3x3 Nether tunneling
// across Warped Forest, open-air sprinting, lava lake, staircase up/down, and manual floor walk.
//
//	$env:MC_AUTOTUNNEL_3X3_BDS = '127.0.0.1:19132'
//	go test -tags bedrockintegration ./internal/proxy -run '^TestAutoTunnel3x3Bedrock$' -count=1 -v -timeout 240s
func TestAutoTunnel3x3Bedrock(t *testing.T) {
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
	rid := player.conn.GameData().EntityRuntimeID
	var said []string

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
					case *packet.ChangeDimension:
						player.eye = pk.Position
						player.write(&packet.PlayerAction{EntityRuntimeID: rid, ActionType: protocol.PlayerActionDimensionChangeDone})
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

	console(t,
		"difficulty peaceful",
		"gamerule domobspawning false",
		"gamemode survival "+quote(name),
		"effect "+quote(name)+" resistance 9999 255 true",
		"effect "+quote(name)+" fire_resistance 9999 255 true",
		"execute in nether run tp "+quote(name)+" 100.5 40 100.5",
	)
	drainPackets(40, nil)
	console(t,
		"execute in nether run tickingarea remove_all",
		"execute in nether run tickingarea add 90 0 90 130 0 260 tun3x3",
	)
	time.Sleep(2 * time.Second)
	for cx := int32(5); cx <= 8; cx++ {
		for cz := int32(5); cz <= 16; cz++ {
			player.write(&packet.SubChunkRequest{
				Dimension: packet.DimensionNether,
				Position:  protocol.SubChunkPos{cx, 2, cz},
				Offsets:   []protocol.SubChunkOffset{{0, -1, 0}, {0, 0, 0}, {0, 1, 0}},
			})
		}
	}
	drainPackets(30, nil)

	s := p.activeSession()
	if s == nil {
		t.Fatal("no active proxy session")
	}

	prepGear := func(tpX, tpY, tpZ float32) {
		console(t,
			"clear "+quote(name),
			"replaceitem entity "+quote(name)+" slot.hotbar 0 netherite_pickaxe",
			"replaceitem entity "+quote(name)+" slot.hotbar 1 netherrack 64",
			"replaceitem entity "+quote(name)+" slot.hotbar 2 netherrack 64",
			"replaceitem entity "+quote(name)+" slot.hotbar 3 netherrack 64",
			"replaceitem entity "+quote(name)+" slot.hotbar 4 cooked_chicken 32",
			"replaceitem entity "+quote(name)+" slot.inventory 0 netherrack 64",
			"replaceitem entity "+quote(name)+" slot.inventory 1 netherrack 64",
			fmt.Sprintf("execute in nether run tp %s %.1f %.1f %.1f", quote(name), tpX, tpY, tpZ),
		)
		player.yaw = -90 // east (+X)
		player.pitch = 0
		drainPackets(25, nil)
	}

	waitChunksAndBlock := func(t *testing.T, pos protocol.BlockPos, want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if got := bdsFixtureBlock(s, pos); got == want {
				return
			}
			drainPackets(2, nil)
		}
		t.Fatalf("timed out waiting for proxy chunk cache block %v == %q (got %q)", pos, want, bdsFixtureBlock(s, pos))
	}

	runUntilDone := func(t *testing.T, label string, maxTicks int) {
		t.Helper()
		mod, _ := s.hacks.Module("autotunnel")
		at := mod.(*hack.AutoTunnel)
		statusText := func() string {
			if st := s.hacks.LiveState().Tunnel3x3; st != "" {
				return st
			}
			return s.hacks.LiveState().Tunnel
		}
		for tick := 0; tick < maxTicks; tick++ {
			drainPackets(1, nil)
			if !at.Enabled() {
				drainPackets(4, nil)
				t.Logf("[%s] stopped at tick=%d eye=%v said=%v", label, tick, player.eye, said)
				return
			}
			if tick%40 == 39 {
				t.Logf("[%s] tick=%d eye=%v status=%s", label, tick, player.eye, statusText())
			}
		}
		fx := int32(math.Floor(float64(player.eye.X())))
		fy := int32(math.Floor(float64(player.eye.Y()) - float64(hack.EyeHeight) + 1e-3))
		fz := int32(math.Floor(float64(player.eye.Z())))
		var sample []string
		for dx := int32(1); dx <= 2; dx++ {
			for dy := int32(-1); dy <= 3; dy++ {
				for dz := int32(-2); dz <= 2; dz++ {
					bp := protocol.BlockPos{fx + dx, fy + dy, fz + dz}
					sample = append(sample, fmt.Sprintf("(%d,%d,%d)=%s", bp[0], bp[1], bp[2], strings.TrimPrefix(bdsFixtureBlock(s, bp), "minecraft:")))
				}
			}
		}
		t.Fatalf("[%s] timed out after %d ticks (eye=%v status=%s live=%+v said=%v)\nsample blocks: %s",
			label, maxTicks, player.eye, statusText(), s.hacks.LiveState(), said, strings.Join(sample, " "))
	}

	assertNetherBlocks := func(t *testing.T, checks []struct {
		pos  protocol.BlockPos
		want string
	}) {
		t.Helper()
		const logPath = "../../bds/console.log"
		before, _ := os.ReadFile(logPath)
		lines := make([]string, len(checks))
		for i, c := range checks {
			lines[i] = fmt.Sprintf("execute in nether run testforblock %d %d %d %s", c.pos[0], c.pos[1], c.pos[2], c.want)
		}
		for i := 0; i < len(lines); i += 16 {
			console(t, lines[i:min(i+16, len(lines))]...)
		}
		got := map[protocol.BlockPos]bool{}
		for try := 0; try < 100; try++ {
			if try == 50 {
				for i, c := range checks {
					if _, ok := got[c.pos]; !ok {
						console(t, lines[i])
					}
				}
			}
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
		if len(got) < len(checks) {
			t.Fatalf("BDS answered %d of %d nether testforblock checks", len(got), len(checks))
		}
		var bad []string
		for _, c := range checks {
			if !got[c.pos] {
				bad = append(bad, fmt.Sprintf("%v!=%s", c.pos, c.want))
			}
		}
		if len(bad) > 0 {
			t.Fatalf("BDS block check mismatches: %s", strings.Join(bad, ", "))
		}
	}

	_ = s.hacks.Set("autotunnel", "avoid_mobs", "off")
	_ = s.hacks.Set("autotunnel", "stop_on_debris", "off")
	_ = s.hacks.Set("autotunnel", "quit_on_stop", "off")

	t.Run("warped_forest_clears_vines_and_encloses", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(100)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox-1, oy-2, oz-3, ox+7, oy+5, oz+3),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox, oy, oz-1, ox, oy+2, oz+1),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox+1, oy, oz-2, ox+5, oy+3, oz+2),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d warped_nylium", ox+1, oy-1, oz-2, ox+5, oy-1, oz+2),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox+1, oy, oz-1, ox+5, oy+2, oz+1),
			// Put twisting_vines and warped_fungus on the wall & ceiling shell cells!
			fmt.Sprintf("execute in nether run setblock %d %d %d twisting_vines", ox+1, oy, oz-2),
			fmt.Sprintf("execute in nether run setblock %d %d %d twisting_vines", ox+1, oy+1, oz-2),
			fmt.Sprintf("execute in nether run setblock %d %d %d warped_fungus", ox+2, oy, oz+2),
			fmt.Sprintf("execute in nether run setblock %d %d %d twisting_vines", ox+2, oy+3, oz),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox + 1, oy, oz - 2}, "minecraft:twisting_vines")
		if _, err := s.hacks.Command(".autotunnel start 3x3 auto sprint flat east 5"); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "warped", 500)
		var checks []struct {
			pos  protocol.BlockPos
			want string
		}
		for x := ox + 1; x <= ox+5; x++ {
			for z := oz - 1; z <= oz+1; z++ {
				for y := oy; y <= oy+2; y++ {
					checks = append(checks, struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, z}, "air"})
				}
				checks = append(checks, struct {
					pos  protocol.BlockPos
					want string
				}{protocol.BlockPos{x, oy + 3, z}, "netherrack"})
			}
			for y := oy; y <= oy+2; y++ {
				checks = append(checks,
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, oz - 2}, "netherrack"},
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, oz + 2}, "netherrack"},
				)
			}
		}
		assertNetherBlocks(t, checks)
	})

	t.Run("open_air_cavern_fast_sprint_encloses", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(120)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox-1, oy-3, oz-4, ox+8, oy+6, oz+4),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox, oy-1, oz-1, ox, oy-1, oz+1),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox, oy - 1, oz}, "minecraft:netherrack")
		_ = s.hacks.Set("autotunnel", "bore_reach", "5")
		_ = s.hacks.Set("autotunnel", "lookahead", "4")
		_ = s.hacks.Set("autotunnel", "place_per_tick", "8")
		if _, err := s.hacks.Command(".autotunnel start 3x3 auto sprint flat east 6"); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "open-air", 320)
		var checks []struct {
			pos  protocol.BlockPos
			want string
		}
		for x := ox + 1; x <= ox+6; x++ {
			for z := oz - 1; z <= oz+1; z++ {
				checks = append(checks,
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, oy - 1, z}, "netherrack"},
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, oy + 3, z}, "netherrack"},
				)
			}
			for y := oy; y <= oy+2; y++ {
				checks = append(checks,
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, oz - 2}, "netherrack"},
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, oz + 2}, "netherrack"},
				)
			}
		}
		assertNetherBlocks(t, checks)
	})

	t.Run("lava_lake_place_then_dig_dry_3x3", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(140)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox-1, oy-2, oz-3, ox+6, oy+5, oz+3),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox, oy, oz-1, ox, oy+2, oz+1),
			// Leave a 1-block netherrack face at ox+1 so lava at ox+2..ox+5 does not flood spawn during setup.
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d lava", ox+2, oy-1, oz-2, ox+5, oy+3, oz+2),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox + 2, oy, oz}, "minecraft:lava")
		if _, err := s.hacks.Command(".autotunnel start 3x3 auto walk flat east 4"); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "lava-lake", 450)
		var checks []struct {
			pos  protocol.BlockPos
			want string
		}
		for x := ox + 1; x <= ox+4; x++ {
			for z := oz - 1; z <= oz+1; z++ {
				checks = append(checks,
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, oy - 1, z}, "netherrack"},
					struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, oy + 3, z}, "netherrack"},
				)
				for y := oy; y <= oy+2; y++ {
					checks = append(checks, struct {
						pos  protocol.BlockPos
						want string
					}{protocol.BlockPos{x, y, z}, "air"})
				}
			}
		}
		assertNetherBlocks(t, checks)
	})

	t.Run("staircase_up_and_down", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(160)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox-1, oy-2, oz-4, ox+7, oy+11, oz+4),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox, oy-1, oz-1, ox, oy-1, oz+1),
			// Make steps 3..4 solid netherrack to test digging up + open-air risers on steps 1..2.
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox+3, oy, oz-3, ox+5, oy+10, oz+3),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox + 3, oy + 2, oz}, "minecraft:netherrack")
		if _, err := s.hacks.Command(".autotunnel start 3x3 auto sprint up east 4"); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "stairs-up", 380)
		if math.Abs(float64(player.eye.Y()-(float32(oy+4)+hack.EyeHeight))) > 0.35 {
			t.Fatalf("stairs-up final eye Y = %.2f, want ≈%.2f", player.eye.Y(), float32(oy+4)+hack.EyeHeight)
		}

		// Now staircase down from (100, 44, 180) -> Y=40.
		said = nil
		const dx, dy, dz = int32(100), int32(44), int32(180)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", dx-1, dy-6, dz-4, dx+7, dy+6, dz+4),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", dx, dy-1, dz-1, dx, dy-1, dz+1),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", dx+3, dy-6, dz-3, dx+5, dy+5, dz+3),
		)
		prepGear(float32(dx)+0.5, float32(dy), float32(dz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{dx + 3, dy - 1, dz}, "minecraft:netherrack")
		if _, err := s.hacks.Command(".autotunnel start 3x3 auto sprint down east 4"); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "stairs-down", 380)
		if math.Abs(float64(player.eye.Y()-(float32(dy-4)+hack.EyeHeight))) > 0.35 {
			t.Fatalf("stairs-down final eye Y = %.2f, want ≈%.2f", player.eye.Y(), float32(dy-4)+hack.EyeHeight)
		}
	})

	t.Run("manual_walk_fast_open_air_floor_sprint", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(200)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox-1, oy-3, oz-3, ox+9, oy+4, oz+3),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox, oy-1, oz-1, ox, oy-1, oz+1),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox, oy - 1, oz}, "minecraft:netherrack")
		_ = s.hacks.Set("autotunnel", "build_walls", "false")
		_ = s.hacks.Set("autotunnel", "build_ceiling", "false")
		_ = s.hacks.Set("autotunnel", "build_corners", "false")
		_ = s.hacks.Set("autotunnel", "dig_interior", "false")
		if _, err := s.hacks.Command(".autotunnel start 3x3 manual sprint flat east 0"); err != nil {
			t.Fatal(err)
		}
		// Walk manually east at sprint speed (0.25/tick) over the newly placed floor.
		drainPackets(32, func(i int) {
			if i >= 6 {
				player.eye[0] += 0.20
			}
		})
		_, _ = s.hacks.Command(".autotunnel stop")
		var checks []struct {
			pos  protocol.BlockPos
			want string
		}
		for x := ox + 1; x <= ox+4; x++ {
			for z := oz - 1; z <= oz+1; z++ {
				checks = append(checks, struct {
					pos  protocol.BlockPos
					want string
				}{protocol.BlockPos{x, oy - 1, z}, "netherrack"})
			}
		}
		assertNetherBlocks(t, checks)
	})

	t.Run("target_coords_multi_leg_debris_and_walled_killaura", func(t *testing.T) {
		said = nil
		const ox, oy, oz = int32(100), int32(40), int32(240)
		console(t,
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d netherrack", ox-2, oy-2, oz-4, ox+7, oy+8, oz+7),
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox, oy, oz-1, ox, oy+2, oz+1),
			// Ancient debris in side wall: 1x2 stop_on_debris=on must NOT halt 3x3 (bore_stop_on_debris=off).
			fmt.Sprintf("execute in nether run setblock %d %d %d ancient_debris", ox+1, oy+1, oz-2),
			// Enclosed sealed zombie pocket behind 2-block solid netherrack wall (outside 3x3 shell).
			fmt.Sprintf("execute in nether run fill %d %d %d %d %d %d air", ox+1, oy, oz+4, ox+1, oy+1, oz+4),
			fmt.Sprintf("execute in nether run summon zombie %d.5 %d %d.5", ox+1, oy, oz+4),
		)
		prepGear(float32(ox)+0.5, float32(oy), float32(oz)+0.5)
		waitChunksAndBlock(t, protocol.BlockPos{ox + 1, oy + 1, oz - 2}, "minecraft:ancient_debris")
		waitChunksAndBlock(t, protocol.BlockPos{ox + 3, oy + 2, oz + 3}, "minecraft:netherrack")
		_ = s.hacks.Set("autotunnel", "build_walls", "true")
		_ = s.hacks.Set("autotunnel", "build_ceiling", "true")
		_ = s.hacks.Set("autotunnel", "build_corners", "true")
		_ = s.hacks.Set("autotunnel", "dig_interior", "true")
		_ = s.hacks.Set("autotunnel", "stop_on_debris", "true")
		_ = s.hacks.Set("autotunnel", "bore_stop_on_debris", "false")
		_ = s.hacks.Set("killaura", "line_of_sight", "true")
		_ = s.hacks.Set("killaura", "fov", "360")
		_ = s.hacks.Set("killaura", "range", "6")
		_ = s.hacks.Set("killaura", "multi", "true")
		if _, err := s.hacks.Command(".t killaura"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = s.hacks.Command(".t killaura") }()

		targetCmd := fmt.Sprintf(".autotunnel to %d %d %d", ox+3, oy+2, oz+3)
		if _, err := s.hacks.Command(targetCmd); err != nil {
			t.Fatal(err)
		}
		runUntilDone(t, "target-coords", 480)

		joined := strings.Join(said, "\n")
		wantMsg := fmt.Sprintf("reached target (%d, %d, %d)", ox+3, oy+2, oz+3)
		if !strings.Contains(joined, wantMsg) {
			t.Fatalf("expected %q in chat, got %v", wantMsg, said)
		}
		if strings.Contains(joined, "Ancient Debris found") || strings.Contains(joined, "no progress for 4s") {
			t.Fatalf("unexpected debris-stop or watchdog halt: %v", said)
		}
		if dx, dz := math.Abs(float64(player.eye.X()-(float32(ox+3)+0.5))), math.Abs(float64(player.eye.Z()-(float32(oz+3)+0.5))); dx > 0.65 || dz > 0.65 {
			t.Fatalf("final XZ = (%.2f, %.2f), want near (%.2f, %.2f)", player.eye.X(), player.eye.Z(), float32(ox+3)+0.5, float32(oz+3)+0.5)
		}
		if dy := math.Abs(float64(player.eye.Y() - (float32(oy+2) + hack.EyeHeight))); dy > 0.35 {
			t.Fatalf("final eye Y = %.2f, want ≈%.2f", player.eye.Y(), float32(oy+2)+hack.EyeHeight)
		}
		assertNetherBlocks(t, []struct {
			pos  protocol.BlockPos
			want string
		}{
			{protocol.BlockPos{ox + 1, oy, oz}, "netherrack"},     // sloped step 1 floor
			{protocol.BlockPos{ox + 1, oy + 1, oz}, "air"},        // sloped step 1 interior
			{protocol.BlockPos{ox + 2, oy + 1, oz}, "netherrack"}, // sloped step 2 floor
			{protocol.BlockPos{ox + 2, oy + 2, oz}, "air"},        // sloped step 2 interior
			{protocol.BlockPos{ox + 3, oy + 1, oz}, "netherrack"}, // leg 0->1 corner floor
			{protocol.BlockPos{ox + 3, oy + 2, oz}, "air"},        // leg 0->1 corner interior
			{protocol.BlockPos{ox + 3, oy + 1, oz + 3}, "netherrack"},
			{protocol.BlockPos{ox + 3, oy + 2, oz + 3}, "air"},
		})
	})
}

var _ = regexp.MustCompile
