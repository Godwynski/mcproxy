//go:build bedrockintegration

package proxy

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"testing"
	"time"

	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Set MC_AUTOBUILD_BDS to the loopback address of a disposable offline NetherNet
// server with a flat Survival world named AutoBuildFixture, cheats disabled,
// and member permissions. The test mines and places blocks near spawn.
func TestAutoBuildBedrockSurvival(t *testing.T) {
	addr, err := netip.ParseAddrPort(os.Getenv("MC_AUTOBUILD_BDS"))
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("set MC_AUTOBUILD_BDS to the loopback address of the disposable Bedrock server")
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

	id := uuid.NewString()
	dialer := minecraft.Dialer{IdentityData: login.IdentityData{Identity: id, DisplayName: "BuildTest" + id[:7]}}
	player := connectBDSBuilder(t, p, dialer)
	t.Cleanup(func() {
		if t.Failed() {
			view := p.AutoBuildStatus()
			t.Logf("final AutoBuild view: %s %+v", view.Reason, view.Build)
		}
	})
	game := player.conn.GameData()
	t.Logf("Bedrock protocol %d, world %q, mode %d/%d, permission %d, spawn %v, player %v, hashed blocks %v, authoritative inventory %v", player.conn.Proto().ID(), game.WorldName, game.PlayerGameMode, game.WorldGameMode, game.PlayerPermissions, game.WorldSpawn, game.PlayerPosition, game.UseBlockNetworkIDHashes, game.ServerAuthoritativeInventory)
	if game.WorldName != "AutoBuildFixture" || game.WorldGameMode != packet.GameTypeSurvival ||
		(game.PlayerGameMode != packet.GameTypeSurvival && game.PlayerGameMode != packet.GameTypeDefault) ||
		game.PlayerPermissions != 1 || !game.UseBlockNetworkIDHashes || !game.ServerAuthoritativeInventory {
		t.Fatal("fixture must be AutoBuildFixture in Survival with member permissions, hashed block IDs, and authoritative inventory")
	}

	player.wait("server spawn and initial inventory", func() bool { return player.eye.Y() < 320 && player.inventory != nil })
	t.Logf("server settled player at %v with %d inventory slots", player.eye, len(player.inventory))
	if got := player.count("minecraft:dirt"); got != 0 {
		t.Fatalf("fresh fixture player started with %d dirt", got)
	}
	x, z := int32(math.Floor(float64(player.eye.X()))), int32(math.Floor(float64(player.eye.Z())))
	y := int32(math.Round(float64(player.eye.Y()-hack.EyeHeight))) - 1
	nearby := []protocol.BlockPos{
		{x + 1, y, z}, {x - 1, y, z}, {x, y, z + 1}, {x, y, z - 1},
		{x + 1, y, z + 1}, {x - 1, y, z + 1}, {x + 1, y, z - 1}, {x - 1, y, z - 1},
	}
	for cx := (x - 2) >> 4; cx <= (x+2)>>4; cx++ {
		for cz := (z - 2) >> 4; cz <= (z+2)>>4; cz++ {
			player.write(&packet.SubChunkRequest{
				Dimension: game.Dimension,
				Position:  protocol.SubChunkPos{cx, (y - 1) >> 4, cz},
				Offsets:   []protocol.SubChunkOffset{{0, 0, 0}, {0, 1, 0}},
			})
		}
	}
	var mine protocol.BlockPos
	var block string
	player.wait("exposed grass or dirt near the flat world spawn", func() bool {
		if s := p.activeSession(); s != nil {
			// Search the whole surface before accounting for a raised spawn column.
			for depth := range int32(2) {
				for _, adjacent := range nearby {
					pos := protocol.BlockPos{adjacent.X(), adjacent.Y() - depth, adjacent.Z()}
					name := bdsFixtureBlock(s, pos)
					above := protocol.BlockPos{pos.X(), pos.Y() + 1, pos.Z()}
					if bdsFixtureSoil(name) && bdsFixtureBlock(s, above) == "minecraft:air" {
						mine, block = pos, name
						return true
					}
				}
			}
		}
		return false
	})
	t.Logf("mining %s at %v", block, mine)
	player.dig(mine)
	player.wait("server mining confirmation", func() bool { return player.changed[mine] == "minecraft:air" })
	player.walking = &mine
	player.wait("server pickup of the mined dirt", func() bool {
		return player.pickedUp && player.count("minecraft:dirt") > 0
	})
	player.walking = nil
	settleAt := player.tick + 8
	player.wait("grounded position after pickup", func() bool {
		s := p.activeSession()
		// A late correction would move the player onto the cell picked next.
		return s != nil && player.tick >= max(settleAt, player.corrected+8) && bdsFixtureGrounded(s, player.eye)
	})
	before := player.count("minecraft:dirt")
	t.Logf("picked up dirt from %v, authoritative dirt inventory %d", mine, before)
	view := p.AutoBuildStatus()
	if view.Build == nil || view.Session == "" {
		t.Fatalf("no authorized AutoBuild session: %+v", view)
	}
	if items := view.Build.Player.Items; len(items) != 1 || items[0].Name != "minecraft:dirt" || items[0].Count != before {
		t.Fatalf("AutoBuild inventory does not match the server pickup: %v", items)
	}

	var place protocol.BlockPos
	player.wait("reachable air above neighboring flat ground", func() bool {
		s := p.activeSession()
		if s == nil {
			return false
		}
		var ok bool
		place, ok = bdsFixturePlacement(s, player.eye, mine.Y(), x, z)
		return ok
	})
	player.lookAt(protocol.BlockPos{place.X(), place.Y() - 1, place.Z()})
	entry := importBDSDirt(t, p)
	config := hack.DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: place.X(), Y: place.Y(), Z: place.Z()}
	config.StructureID, config.Dimension, config.AllowNight, config.Hologram = entry.ID, game.Dimension, true, false
	configure := hack.BuilderCommand{Action: "configure", Config: &config}
	if err := p.AutoBuildControl(AutoBuildRequest{TargetID: view.TargetID, Session: "stale", BuilderCommand: configure}); !errors.Is(err, ErrAutoBuildSessionChanged) {
		t.Fatalf("stale session was not rejected: %v", err)
	}
	control := func(c hack.BuilderCommand) {
		t.Helper()
		if err := p.AutoBuildControl(AutoBuildRequest{TargetID: view.TargetID, Session: view.Session, BuilderCommand: c}); err != nil {
			t.Fatalf("%s build: %v", c.Action, err)
		}
	}
	control(configure)
	control(hack.BuilderCommand{Action: "preview"})
	previewUntil := player.tick + 8
	player.wait("preview input", func() bool { return player.tick >= previewUntil })
	if got := p.AutoBuildStatus().Build; got == nil || got.State != "preview" || got.Done != 0 || got.Placed != 0 || player.count("minecraft:dirt") != before || player.changed[place] == "minecraft:dirt" {
		t.Fatalf("preview wrote to the world or consumed inventory: %+v", got)
	}
	control(hack.BuilderCommand{Action: "start"})
	t.Logf("started managed build at %v from %v", place, player.eye)
	player.wait("authoritative dirt placement and inventory consumption", func() bool {
		return player.changed[place] == "minecraft:dirt" && player.count("minecraft:dirt") == before-1
	})
	player.wait("verified managed job completion", func() bool {
		got := p.AutoBuildStatus().Build
		return got != nil && got.State == "complete"
	})
	assertBDSBuilderComplete(t, p.AutoBuildStatus().Build)
	t.Logf("server sent primary UpdateBlock for dirt at %v and inventory changed from %d to %d; AutoBuild verified 1/1", place, before, player.count("minecraft:dirt"))

	if err := player.conn.Close(); err != nil {
		t.Fatalf("disconnect fixture player: %v", err)
	}
	waitBDSBuilderReleased(t, p)
	verify := AutoBuildRequest{TargetID: view.TargetID, Session: view.Session, BuilderCommand: hack.BuilderCommand{Action: "verify"}}
	if err := p.AutoBuildControl(verify); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("disconnected AutoBuild session accepted control: %v", err)
	}
	reconnected := connectBDSBuilder(t, p, dialer)
	var recovered AutoBuildView
	reconnected.wait("new AutoBuild session after reconnect", func() bool {
		recovered = p.AutoBuildStatus()
		return recovered.Build != nil && recovered.Session != "" && recovered.Session != view.Session
	})
	if got := recovered.Build; recovered.TargetID != view.TargetID || got.State != "complete" || got.Config.StructureID != entry.ID || got.Origin != config.Anchor {
		t.Fatalf("saved job did not recover in a new session: %+v", recovered)
	}
	if err := p.AutoBuildControl(verify); !errors.Is(err, ErrAutoBuildSessionChanged) {
		t.Fatalf("prior session could control the recovered job: %v", err)
	}
	// As on the first join: a chunk request sent before spawn goes unanswered.
	reconnected.wait("spawn and inventory after reconnect", func() bool {
		return reconnected.eye.Y() < 320 && reconnected.inventory != nil
	})
	reconnected.write(&packet.SubChunkRequest{
		Dimension: game.Dimension,
		Position:  protocol.SubChunkPos{place.X() >> 4, place.Y() >> 4, place.Z() >> 4},
		Offsets:   []protocol.SubChunkOffset{{0, 0, 0}},
	})
	reconnected.wait("persisted dirt in the server chunk", func() bool {
		s := p.activeSession()
		return s != nil && bdsFixtureBlock(s, place) == "minecraft:dirt"
	})
	verify.Session = recovered.Session
	if err := p.AutoBuildControl(verify); err != nil {
		t.Fatalf("verify recovered job: %v", err)
	}
	assertBDSBuilderComplete(t, p.AutoBuildStatus().Build)
	if got := reconnected.count("minecraft:dirt"); got != before-1 {
		t.Fatalf("reconnect dirt inventory is %d, want %d", got, before-1)
	}
	t.Logf("reconnected the same member, rejected the old session, and verified the persisted dirt at %v from the newly loaded server chunk", place)
}

func assertBDSBuilderComplete(t *testing.T, got *hack.BuilderStatus) {
	t.Helper()
	if got == nil || got.State != "complete" || got.Total != 1 || got.Done != 1 || got.Placed != 1 || got.Remaining != 0 || got.Accuracy != 1 {
		t.Fatalf("expected complete AutoBuild progress for one server-confirmed block: %+v", got)
	}
}

func connectBDSBuilder(t *testing.T, p *Proxy, dialer minecraft.Dialer) *bdsBuilderClient {
	t.Helper()
	client, err := dialer.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatalf("connect through the proxy: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	if err := client.DoSpawnContext(ctx); err != nil {
		t.Fatalf("spawn through the proxy: %v", err)
	}
	return newBDSBuilderClient(t, client)
}

func waitBDSBuilderReleased(t *testing.T, p *Proxy) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.RLock()
		released := len(p.autoBuildOwners) == 0
		p.mu.RUnlock()
		if released {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the disconnected player to release the AutoBuild job")
}

func bdsFixtureBlock(s *session, pos protocol.BlockPos) string {
	id, loaded := s.chunks.BlockAt(pos.X(), pos.Y(), pos.Z())
	if !loaded {
		return ""
	}
	name, _ := xray.BlockName(id)
	return name
}

func bdsFixtureSoil(name string) bool {
	return name == "minecraft:grass_block" || name == "minecraft:dirt"
}

func bdsFixtureGrounded(s *session, eye mgl32.Vec3) bool {
	feet := float64(eye.Y() - hack.EyeHeight)
	floor := math.Round(feet)
	if math.Abs(feet-floor) > 0.03 {
		return false
	}
	for _, dx := range []float32{-0.29, 0.29} {
		for _, dz := range []float32{-0.29, 0.29} {
			below := protocol.BlockPos{int32(math.Floor(float64(eye.X() + dx))), int32(floor) - 1, int32(math.Floor(float64(eye.Z() + dz)))}
			if bdsFixtureSoil(bdsFixtureBlock(s, below)) {
				return true
			}
		}
	}
	return false
}

func bdsFixturePlacement(s *session, eye mgl32.Vec3, surface, spawnX, spawnZ int32) (protocol.BlockPos, bool) {
	x, z := int32(math.Floor(float64(eye.X()))), int32(math.Floor(float64(eye.Z())))
	// Refill an existing pit when the player can reach it. This leaves ground available for the next run.
	for y := surface; y <= surface+1; y++ {
		for _, offset := range [][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {-1, 1}, {1, -1}, {-1, -1}} {
			pos := protocol.BlockPos{x + offset[0], y, z + offset[1]}
			if pos.X() == spawnX && pos.Z() == spawnZ {
				continue
			}
			below := protocol.BlockPos{pos.X(), pos.Y() - 1, pos.Z()}
			if bdsFixtureBlock(s, pos) != "minecraft:air" || !bdsFixtureSoil(bdsFixtureBlock(s, below)) {
				continue
			}
			hit := mgl32.Vec3{float32(pos.X()) + .5, float32(pos.Y()), float32(pos.Z()) + .5}
			delta := hit.Sub(eye)
			// Keep the target outside the player's footprint, and check the top face is visible.
			if max(math.Abs(float64(delta.X())), math.Abs(float64(delta.Z()))) < .82 || delta.Y() >= 0 || delta.Len() > 4 {
				continue
			}
			clear := true
			for step := range 40 {
				point := eye.Add(delta.Mul(float32(step) / 40))
				cell := protocol.BlockPos{
					int32(math.Floor(float64(point.X()))), int32(math.Floor(float64(point.Y()))), int32(math.Floor(float64(point.Z()))),
				}
				if bdsFixtureBlock(s, cell) != "minecraft:air" {
					clear = false
					break
				}
			}
			if clear {
				return pos, true
			}
		}
	}
	return protocol.BlockPos{}, false
}

func importBDSDirt(t *testing.T, p *Proxy) mcstructure.LibraryEntry {
	t.Helper()
	raw, err := nbt.MarshalEncoding(map[string]any{
		"format_version": int32(1), "size": []int32{1, 1, 1},
		"structure": map[string]any{
			"block_indices": [][]int32{{0}, {-1}},
			"palette": map[string]any{"default": map[string]any{
				"block_palette": []map[string]any{{"name": "minecraft:dirt"}},
			}},
		},
	}, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := p.AutoBuildLibrary().Import("one-dirt.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

type bdsBuilderClient struct {
	t         *testing.T
	conn      *minecraft.Conn
	packets   chan packet.Packet
	readErr   chan error
	eye       mgl32.Vec3
	yaw       float32
	pitch     float32
	tick      uint64
	changed   map[protocol.BlockPos]string
	inventory []protocol.ItemInstance
	items     map[int32]string
	minedDrop uint64
	pickedUp  bool
	breaking  *protocol.BlockPos
	digTarget protocol.BlockPos
	breakTick uint64
	walking   *protocol.BlockPos // keeps walking after a server correction until the caller clears it
	fallSpeed float32
	corrected uint64      // tick of the server's last position correction
	writeErr  func(error) // nil: a failed write fails the test (set when the server is expected to disconnect)
}

func newBDSBuilderClient(t *testing.T, c *minecraft.Conn) *bdsBuilderClient {
	game := c.GameData()
	p := &bdsBuilderClient{
		t: t, conn: c, packets: make(chan packet.Packet, 128), readErr: make(chan error, 1),
		eye: game.PlayerPosition, changed: make(map[protocol.BlockPos]string), items: make(map[int32]string),
	}
	for _, item := range game.Items {
		p.items[int32(item.RuntimeID)] = item.Name
	}
	go func() {
		for {
			pk, err := c.ReadPacket()
			if err != nil {
				p.readErr <- err
				return
			}
			select {
			case p.packets <- pk:
			case <-c.Context().Done():
				return
			}
		}
	}()
	return p
}

func (p *bdsBuilderClient) write(pk packet.Packet) {
	p.t.Helper()
	if err := p.conn.WritePacket(pk); err != nil {
		if p.writeErr != nil {
			p.writeErr(err)
			return
		}
		p.t.Fatalf("send %T: %v", pk, err)
	}
}

func (p *bdsBuilderClient) observe(pk packet.Packet) {
	switch pk := pk.(type) {
	case *packet.Respawn:
		if pk.State == packet.RespawnStateReadyToSpawn {
			p.eye = pk.Position
		}
	case *packet.MovePlayer:
		if pk.EntityRuntimeID == p.conn.GameData().EntityRuntimeID {
			p.eye, p.fallSpeed, p.corrected = pk.Position, 0, p.tick
		}
	case *packet.CorrectPlayerMovePrediction:
		if pk.PredictionType == packet.PredictionTypePlayer {
			p.eye, p.fallSpeed, p.corrected = pk.Position, 0, p.tick
		}
	case *packet.UpdateBlock:
		if pk.Layer == 0 {
			p.changed[pk.Position], _ = xray.BlockName(pk.NewBlockRuntimeID)
		}
	case *packet.InventoryContent:
		if pk.WindowID == protocol.WindowIDInventory {
			p.inventory = pk.Content
		}
	case *packet.InventorySlot:
		if pk.WindowID == protocol.WindowIDInventory && int(pk.Slot) < len(p.inventory) {
			p.inventory[pk.Slot] = pk.NewItem
		}
	case *packet.InventoryTransaction:
		for _, action := range pk.Actions {
			if window, ok := action.WindowID.Value(); ok && action.SourceType == protocol.InventoryActionSourceContainer && window == protocol.WindowIDInventory && int(action.InventorySlot) < len(p.inventory) {
				p.inventory[action.InventorySlot] = action.NewItem
			}
		}
	case *packet.TakeItemActor:
		if p.minedDrop != 0 && pk.ItemEntityRuntimeID == p.minedDrop && pk.TakerEntityRuntimeID == p.conn.GameData().EntityRuntimeID {
			p.pickedUp = true
		}
	case *packet.AddItemActor:
		b := p.digTarget
		if p.breakTick != 0 && p.items[pk.Item.Stack.NetworkID] == "minecraft:dirt" &&
			int32(math.Floor(float64(pk.Position.X()))) == b.X() && int32(math.Floor(float64(pk.Position.Z()))) == b.Z() {
			p.minedDrop = pk.EntityRuntimeID
		}
	}
}

func (p *bdsBuilderClient) count(name string) int {
	count := 0
	for _, item := range p.inventory {
		if p.items[item.Stack.NetworkID] == name {
			count += int(item.Stack.Count)
		}
	}
	return count
}

func (p *bdsBuilderClient) lookAt(b protocol.BlockPos) {
	view := mgl32.Vec3{float32(b.X()) + .5, float32(b.Y() + 1), float32(b.Z()) + .5}.Sub(p.eye)
	p.yaw = float32(math.Atan2(-float64(view.X()), float64(view.Z())) * 180 / math.Pi)
	p.pitch = float32(math.Atan2(-float64(view.Y()), math.Hypot(float64(view.X()), float64(view.Z()))) * 180 / math.Pi)
}

func (p *bdsBuilderClient) dig(b protocol.BlockPos) {
	p.lookAt(b)
	p.breaking, p.digTarget, p.breakTick = &b, b, p.tick+1
}

func (p *bdsBuilderClient) sendInput() {
	if p.eye.Y() >= 320 {
		return
	}
	p.tick++
	flags := protocol.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagVerticalCollision)
	pai := &packet.PlayerAuthInput{Position: p.eye, InputData: flags, Tick: p.tick, Yaw: p.yaw, HeadYaw: p.yaw, Pitch: p.pitch,
		InteractYaw: p.yaw, InteractPitch: p.pitch, InputMode: packet.InputModeMouse, InteractionModel: packet.InteractionModelCrosshair}
	if p.breaking != nil {
		action := protocol.PlayerActionCrackBreak
		switch p.tick - p.breakTick {
		case 0:
			action = protocol.PlayerActionStartBreak
		case 23:
			action = protocol.PlayerActionPredictDestroyBlock
		case 24:
			action = protocol.PlayerActionStopBreak
		}
		pai.InputData.Set(packet.InputFlagPerformBlockActions)
		pai.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: int32(action), BlockPos: *p.breaking, Face: 1}})
		if action == protocol.PlayerActionStopBreak {
			p.breaking = nil
		}
	}
	if p.walking != nil && p.breaking == nil {
		b := p.walking
		toward := mgl32.Vec2{float32(b.X()) + .5 - p.eye.X(), float32(b.Z()) + .5 - p.eye.Z()}
		// No MoveVector or Up flag: Bedrock 1.26.70 simulates walking input itself and would run ahead of these short steps.
		if toward.Len() > .05 {
			delta := toward.Normalize().Mul(min(.095, toward.Len()))
			pai.Delta[0], pai.Delta[2] = delta[0], delta[1]
			yaw := float32(math.Atan2(-float64(toward.X()), float64(toward.Y())) * 180 / math.Pi)
			pai.Yaw, pai.HeadYaw, pai.InteractYaw = yaw, yaw, yaw
		}
		if toward.Len() < .19 && p.eye.Y() > float32(b.Y())+hack.EyeHeight {
			p.fallSpeed = (p.fallSpeed + .08) * .98
			pai.Delta[1] = -min(p.fallSpeed, p.eye.Y()-(float32(b.Y())+hack.EyeHeight))
			pai.InputData.Unset(packet.InputFlagVerticalCollision)
		}
		p.eye = p.eye.Add(pai.Delta)
		pai.Position = p.eye
	}
	p.write(pai)
}

func (p *bdsBuilderClient) wait(reason string, ready func() bool) {
	p.t.Helper()
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	expiry := time.NewTimer(8 * time.Second)
	defer expiry.Stop()
	for !ready() {
		select {
		case <-ticks.C:
			p.sendInput()
		case pk := <-p.packets:
			p.observe(pk)
		case err := <-p.readErr:
			p.t.Fatalf("%s: %v", reason, err)
		case <-expiry.C:
			p.t.Fatalf("timed out waiting for %s at %v (tick %d, changes %v)", reason, p.eye, p.tick, p.changed)
		}
	}
}
