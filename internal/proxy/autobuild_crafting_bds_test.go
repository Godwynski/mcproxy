//go:build bedrockintegration

package proxy

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// MC_AUTOBUILD_CRAFT_BDS must point to a disposable NetherNet server on
// loopback. Start a fresh flat world named CraftProbe with offline Survival,
// cheats disabled, and member permissions. Run with -v and use the dedicated
// server console to provision the displayed logs, cobblestone, coal, and furnace.
func TestAutoBuildBedrockMaterials(t *testing.T) {
	addr, err := netip.ParseAddrPort(os.Getenv("MC_AUTOBUILD_CRAFT_BDS"))
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("set MC_AUTOBUILD_CRAFT_BDS to the disposable Bedrock server's loopback address")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	p, err := Listen("127.0.0.1:0", NetherNetTarget(addr.String(), log), nil, log)
	if err != nil {
		t.Fatal(err)
	}
	p.SetDataDir(t.TempDir())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	go p.Serve()
	t.Cleanup(func() {
		if t.Failed() {
			view := p.AutoBuildStatus()
			t.Logf("final AutoBuild state: %s %+v", view.Reason, view.Build)
		}
	})

	id := uuid.NewString()
	name := "CraftProbe" + id[:5]
	dialer := minecraft.Dialer{
		IdentityData: login.IdentityData{Identity: id, DisplayName: name},
		ClientData: login.ClientData{
			DeviceID:          login.DeviceID(strings.ReplaceAll(id, "-", "")),
			PlatformOfflineID: id,
			ClientRandomID:    496288430,
		},
	}
	join := func() *bdsBuilderClient {
		t.Helper()
		player := connectBDSBuilder(t, p, dialer)
		game := player.conn.GameData()
		if player.conn.Proto().ID() != protocol.CurrentProtocol || game.WorldName != "CraftProbe" ||
			game.WorldGameMode != packet.GameTypeSurvival ||
			(game.PlayerGameMode != packet.GameTypeSurvival && game.PlayerGameMode != packet.GameTypeDefault) ||
			game.PlayerPermissions != 1 || !game.ServerAuthoritativeInventory || !game.UseBlockNetworkIDHashes {
			t.Fatalf("expected protocol %d, world CraftProbe, Survival, member, authoritative inventory and hashed blocks. Got protocol %d, world %q, modes %d/%d, permission %d, authoritative inventory %v, hashed blocks %v", protocol.CurrentProtocol,
				player.conn.Proto().ID(), game.WorldName, game.WorldGameMode, game.PlayerGameMode, game.PlayerPermissions,
				game.ServerAuthoritativeInventory, game.UseBlockNetworkIDHashes)
		}
		return player
	}

	player := join()
	player.wait("spawn and initial inventory", func() bool { return player.eye.Y() < 320 && len(player.inventory) >= 36 })
	t.Logf("Fixture console command give %s minecraft:oak_log 3", name)
	player.wait("the fixture's starter logs", func() bool { return player.count("minecraft:oak_log") == 3 })
	if player.count("minecraft:oak_planks") != 0 || player.count("minecraft:crafting_table") != 0 {
		t.Fatal("the player must begin without oak planks and crafting tables")
	}

	game := player.conn.GameData()
	x, z := int32(math.Floor(float64(player.eye.X()))), int32(math.Floor(float64(player.eye.Z())))
	ground := int32(math.Round(float64(player.eye.Y()-hack.EyeHeight))) - 1
	for cx := (x - 2) >> 4; cx <= (x+2)>>4; cx++ {
		for cz := (z - 2) >> 4; cz <= (z+2)>>4; cz++ {
			player.write(&packet.SubChunkRequest{
				Dimension: game.Dimension, Position: protocol.SubChunkPos{cx, ground >> 4, cz},
				Offsets: []protocol.SubChunkOffset{{0, 0, 0}, {0, 1, 0}},
			})
		}
	}

	build := func(block string, furnace *mcstructure.Pos) {
		t.Helper()
		var position protocol.BlockPos
		player.wait("reachable placement for "+block, func() bool {
			s := p.activeSession()
			if s == nil || !bdsFixtureGrounded(s, player.eye) {
				return false
			}
			var ok bool
			position, ok = bdsFixturePlacement(s, player.eye, ground, x, z)
			return ok
		})
		player.lookAt(protocol.BlockPos{position.X(), position.Y() - 1, position.Z()})
		blueprint, err := nbt.MarshalEncoding(map[string]any{
			"format_version": int32(1), "size": []int32{1, 1, 1},
			"structure": map[string]any{
				"block_indices": [][]int32{{0}, {-1}},
				"palette": map[string]any{"default": map[string]any{
					"block_palette": []map[string]any{{"name": block}},
				}},
			},
		}, nbt.LittleEndian)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := p.AutoBuildLibrary().Import(strings.TrimPrefix(block, "minecraft:")+".mcstructure", blueprint)
		if err != nil {
			t.Fatal(err)
		}
		view := p.AutoBuildStatus()
		if view.Build == nil || view.Session == "" {
			t.Fatalf("no authorized AutoBuild session: %+v", view)
		}
		cfg := hack.DefaultBuilderConfig()
		cfg.StructureID, cfg.Dimension, cfg.AllowNight, cfg.Hologram = entry.ID, game.Dimension, true, false
		cfg.Mode, cfg.Material = "full", "full"
		cfg.Furnace = furnace
		cfg.Anchor = mcstructure.Pos{X: position.X(), Y: position.Y(), Z: position.Z()}
		configure := hack.BuilderCommand{Action: "configure", Config: &cfg}
		if err := p.AutoBuildControl(AutoBuildRequest{TargetID: view.TargetID, Session: "stale", BuilderCommand: configure}); !errors.Is(err, ErrAutoBuildSessionChanged) {
			t.Fatalf("stale session was not rejected: %v", err)
		}
		control := func(command hack.BuilderCommand) {
			t.Helper()
			if err := p.AutoBuildControl(AutoBuildRequest{TargetID: view.TargetID, Session: view.Session, BuilderCommand: command}); err != nil {
				t.Fatalf("%s: %v", command.Action, err)
			}
		}
		control(configure)
		control(hack.BuilderCommand{Action: "start"})
		complete := func() bool {
			status := p.AutoBuildStatus().Build
			return status != nil && status.State == "complete" && player.changed[position] == block
		}
		if furnace != nil {
			// Allow time for smelting and for AutoBuild to revisit the furnace.
			deadline := player.tick + 600
			for player.tick < deadline && !complete() {
				nextCheck := min(deadline, player.tick+80)
				player.wait("furnace progress", func() bool { return complete() || player.tick >= nextCheck })
			}
		}
		player.wait("server-confirmed material and placement of "+block, complete)
		status := p.AutoBuildStatus().Build
		assertBDSBuilderComplete(t, status)
		if furnace == nil && !slices.Contains(status.Events, "Crafted "+block) {
			t.Fatalf("placement completed without the expected craft: %+v", status)
		}
		t.Logf("AutoBuild supplied %s and Bedrock confirmed placement at %v", block, position)
	}

	station := protocol.BlockPos{x + 2, ground + 1, z}
	t.Logf("Fixture console command setblock %d %d %d minecraft:furnace", station.X(), station.Y(), station.Z())
	t.Logf("Fixture console command give %s minecraft:cobblestone 1", name)
	t.Logf("Fixture console command give %s minecraft:coal 1", name)
	player.wait("fixture furnace and starter smelting materials", func() bool {
		s := p.activeSession()
		return s != nil && bdsFixtureBlock(s, station) == "minecraft:furnace" &&
			player.count("minecraft:cobblestone") == 1 && player.count("minecraft:coal") == 1
	})
	if player.count("minecraft:stone") != 0 {
		t.Fatal("the player must begin without stone")
	}
	build("minecraft:stone", &mcstructure.Pos{X: station.X(), Y: station.Y(), Z: station.Z()})
	if player.changed[station] != "minecraft:lit_furnace" {
		t.Fatalf("Bedrock did not confirm ignition of the fixture furnace at %v", station)
	}
	build("minecraft:oak_planks", nil)
	build("minecraft:crafting_table", nil)

	if err := player.conn.Close(); err != nil {
		t.Fatal(err)
	}
	waitBDSBuilderReleased(t, p)
	rejoined := join()
	rejoined.wait("persisted inventory", func() bool { return len(rejoined.inventory) >= 36 })
	if logs, planks, tables := rejoined.count("minecraft:oak_log"), rejoined.count("minecraft:oak_planks"),
		rejoined.count("minecraft:crafting_table"); logs != 1 || planks != 3 || tables != 0 {
		t.Fatalf("persisted inventory has logs=%d, oak planks=%d, crafting tables=%d. Expected 1, 3, 0", logs, planks, tables)
	}
	if cobble, coal, stone := rejoined.count("minecraft:cobblestone"), rejoined.count("minecraft:coal"),
		rejoined.count("minecraft:stone"); cobble != 0 || coal != 0 || stone != 0 {
		t.Fatalf("persisted inventory has cobblestone=%d, coal=%d, stone=%d. Expected all zero", cobble, coal, stone)
	}
	t.Log("Bedrock saved one log and three planks after all three placements and consumed the cobblestone and coal")
}
