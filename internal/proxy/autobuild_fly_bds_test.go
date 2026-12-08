//go:build bedrockintegration

package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/auth"
	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestAutoBuildElytraFlyBy glides an elytra player through the proxy past a floating structure
// with a default Semi job running, and checks every block on the server with /testforblock.
//
// It needs the repo's local BDS (online mode, cheats on) started through scripts/bds_console.py:
//
//	$env:MC_AUTOBUILD_FLY_BDS = '127.0.0.1:19132'
//	go test -tags bedrockintegration ./internal/proxy -run '^TestAutoBuildElytraFlyBy$' -count=1 -v
//
// Set MC_FLY_REALM_MS=75 to play it as a Realm 150 ms away (Realm-safe timing, delayed packets),
// and MC_FLY_BATCH to override the batch size. The glide here approximates Bedrock's physics, so
// the server corrects it by a few blocks now and then; a real client's corrections are smaller.
func TestAutoBuildElytraFlyBy(t *testing.T) {
	addr := os.Getenv("MC_AUTOBUILD_FLY_BDS")
	if addr == "" {
		t.Fatal("set MC_AUTOBUILD_FLY_BDS to the local BDS address (see the doc comment)")
	}
	src, err := auth.TokenSource("../../token.json", os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	target := NetherNetTarget(addr, log)
	// MC_FLY_REALM_MS plays the run as a Realm: Realm-safe timing and that many ms added each way.
	if v := os.Getenv("MC_FLY_REALM_MS"); v != "" {
		var ms int
		if _, err := fmt.Sscan(v, &ms); err != nil {
			t.Fatalf("MC_FLY_REALM_MS: %v", err)
		}
		target = realmLikeTarget(time.Duration(ms)*time.Millisecond, target)
	}
	p, err := Listen("127.0.0.1:0", target, src, log)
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

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := minecraft.Dialer{TokenSource: src}.DialContext(ctx, "raknet", p.Addr().String())
	if err != nil {
		t.Fatalf("connect through the proxy: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	game := conn.GameData()
	name := conn.IdentityData().DisplayName

	// The structure: a floating wall 2 thick and 8 tall along +X, beside the glide line, which
	// sinks from about y 156 to 146 over it.
	var cells []mcstructure.Pos
	const y0, z0, x0, length, height, width = 146, 2, 24, 16, 8, 2
	for x := int32(0); x < length; x++ {
		for dy := int32(0); dy < height; dy++ {
			for dz := int32(0); dz < width; dz++ {
				cells = append(cells, mcstructure.Pos{X: x0 + x, Y: y0 + dy, Z: z0 + dz})
			}
		}
	}
	// Teleport first: /fill fails silently while the area's chunks are not loaded.
	console(t, "tp "+quote(name)+" 0.5 172 0.5")
	time.Sleep(2 * time.Second)
	console(t, "gamemode survival "+quote(name), "clear "+quote(name),
		fmt.Sprintf("fill %d %d %d %d %d %d air", x0, y0, z0, x0+length-1, y0+height-1, z0+width-1),
		"replaceitem entity "+quote(name)+" slot.armor.chest 0 elytra",
		"replaceitem entity "+quote(name)+" slot.hotbar 0 stone 64",
		"replaceitem entity "+quote(name)+" slot.hotbar 1 stone 64",
		"replaceitem entity "+quote(name)+" slot.hotbar 2 stone 64",
		"replaceitem entity "+quote(name)+" slot.hotbar 3 stone 64",
		"effect "+quote(name)+" resistance 9999 255 true",
		"time set day",
		"setblock 0 171 0 glass",
		"tp "+quote(name)+" 0.5 172 0.5")

	fly := &flyClient{t: t, conn: conn, rt: game.EntityRuntimeID, eye: mgl32.Vec3{0.5, 173.62, 0.5}, corr: make(chan correction, 64)}
	go fly.read()
	fly.run(40, nil) // settle after the teleport, load inventory
	for cx := int32(-1); cx <= 3; cx++ {
		for cz := int32(-1); cz <= 1; cz++ {
			conn.WritePacket(&packet.SubChunkRequest{Dimension: game.Dimension, Position: protocol.SubChunkPos{cx, 10, cz},
				Offsets: []protocol.SubChunkOffset{{0, -1, 0}, {0, 0, 0}, {0, 1, 0}}})
		}
	}
	fly.run(20, nil)
	console(t, fmt.Sprintf("fill %d %d %d %d %d %d air", x0, y0, z0, x0+length-1, y0+height-1, z0+width-1)) // chunks are loaded now
	for c, stone := range testForStone(t, cells) {
		if stone {
			t.Fatalf("area not cleared: stone already at %v", c)
		}
	}

	view := p.AutoBuildStatus()
	if view.Session == "" {
		t.Fatalf("no AutoBuild session: %+v", view)
	}
	entry := importFlyStructure(t, p, length, height, width)
	config := hack.DefaultBuilderConfig()
	config.StructureID, config.Dimension, config.Hologram = entry.ID, game.Dimension, false
	config.Anchor = cells[0]
	if v := os.Getenv("MC_FLY_BATCH"); v != "" {
		_, _ = fmt.Sscan(v, &config.BlocksPerTick)
	}
	for _, c := range []hack.BuilderCommand{{Action: "configure", Config: &config}, {Action: "start"}} {
		if err := p.AutoBuildControl(AutoBuildRequest{TargetID: view.TargetID, Session: view.Session, BuilderCommand: c}); err != nil {
			t.Fatalf("%s: %v", c.Action, err)
		}
	}

	// A rejoin can leave the player where the last run ended: put them back on the glass first.
	console(t, "setblock 0 171 0 glass", "tp "+quote(name)+" 0.5 172 0.5")
	fly.run(20, nil)
	if d := fly.eye.Sub(mgl32.Vec3{0.5, 173.62, 0.5}).Len(); d > 1 {
		t.Fatalf("not on the launch platform: eye %v", fly.eye)
	}
	fly.vel = mgl32.Vec3{}

	// Glide +X like a player: drop off the glass, deploy mid-air, nose slightly down, the server
	// simulating the flight.
	console(t, "setblock 0 171 0 air")
	defer func() { t.Logf("the server corrected the glide %d times, by up to %.2f blocks", fly.corrections, fly.maxJump) }()
	path := fly.run(110, func(i int, in *packet.PlayerAuthInput) {
		if i%10 == 0 {
			if b := p.AutoBuildStatus().Build; b != nil {
				t.Logf("t%-3d eye %v  %s  placed %d done %d unloaded %d exhausted %d", i, in.Position, b.Activity, b.Placed, b.Done, b.Unloaded, b.AttemptsExhausted)
			}
		}
		// Dive first to pick up elytra speed, then level out past the structure.
		in.Yaw, in.HeadYaw, in.Pitch = -90, -90, 10
		if i < 12 {
			in.Pitch = 35
		}
		in.MoveVector = mgl32.Vec2{0, 1}
		in.InputData.Set(packet.InputFlagUp)
		if i%10 == 2 {
			in.InputData.Set(packet.InputFlagStartJumping)
			in.InputData.Set(packet.InputFlagJumping)
			in.InputData.Set(packet.InputFlagStartGliding)
		}
	})
	t.Logf("flew from %v to %v (%.2f blocks/tick)", path[0], path[len(path)-1], path[len(path)-1].Sub(path[0]).Len()/float32(len(path)))
	time.Sleep(time.Second)

	// The cells the flight passed within 5 blocks of must now be stone on the server. A dense wall
	// can need more placements than one pass at glide speed allows, so 90% is the bar; what the
	// builder counted as placed must all be real, and no cell may have used up its retries.
	placed, near, missing := 0, 0, []mcstructure.Pos(nil)
	stone := testForStone(t, cells)
	for _, c := range cells {
		closest := math.Inf(1)
		for _, eye := range path {
			d := mgl32.Vec3{float32(c.X) + .5, float32(c.Y) + .5, float32(c.Z) + .5}.Sub(eye).Len()
			closest = math.Min(closest, float64(d))
		}
		ok := stone[c]
		if ok {
			placed++
		}
		if closest <= 5 {
			near++
			if !ok {
				missing = append(missing, c)
			}
		}
	}
	b := p.AutoBuildStatus().Build
	t.Logf("server has %d/%d cells; %d of %d within 5 blocks of the flight; builder counted %d, exhausted %d",
		placed, len(cells), near-len(missing), near, b.Placed, b.AttemptsExhausted)
	if near < len(cells)/2 || float64(len(missing)) > 0.1*float64(near) {
		t.Fatalf("too few cells in reach of the flight were built; missing %v", missing)
	}
	if b.Placed != placed || b.AttemptsExhausted != 0 {
		t.Fatalf("builder counted %d placements (server has %d) and exhausted %d cells", b.Placed, placed, b.AttemptsExhausted)
	}
}

type flyClient struct {
	t    *testing.T
	conn *minecraft.Conn
	rt   uint64
	tick uint64
	eye  mgl32.Vec3
	vel  mgl32.Vec3
	corr chan correction

	look        map[uint64][2]float32 // pitch and yaw sent each glide tick, replayed after a correction
	corrections int                   // server corrections while gliding
	maxJump     float32               // largest of them after replay, in blocks
}

type correction struct {
	pos, vel mgl32.Vec3
	hasVel   bool
	tick     uint64
}

func (f *flyClient) read() {
	for {
		pk, err := f.conn.ReadPacket()
		if err != nil {
			return
		}
		switch pk := pk.(type) {
		case *packet.CorrectPlayerMovePrediction:
			if pk.PredictionType == packet.PredictionTypePlayer {
				f.push(correction{pk.Position, pk.Delta, true, pk.Tick})
			}
		case *packet.MovePlayer:
			if pk.EntityRuntimeID == f.rt {
				f.push(correction{pos: pk.Position})
			}
		}
	}
}

func (f *flyClient) push(c correction) {
	select {
	case f.corr <- c:
	default:
	}
}

// glide advances one tick of vanilla elytra flight (Java's fall-flying travel, which Bedrock
// follows closely); the server corrects any drift.
func glide(vel mgl32.Vec3, pitchDeg, yawDeg float32) mgl32.Vec3 {
	p, y := float64(pitchDeg)*math.Pi/180, float64(yawDeg)*math.Pi/180
	look := [3]float64{-math.Sin(y) * math.Cos(p), -math.Sin(p), math.Cos(y) * math.Cos(p)}
	v := [3]float64{float64(vel[0]), float64(vel[1]), float64(vel[2])}
	horizLook := math.Hypot(look[0], look[2])
	speed := math.Hypot(v[0], v[2])
	lift := math.Cos(p) * math.Cos(p)
	v[1] += -0.08 + lift*0.06
	if v[1] < 0 && horizLook > 0 {
		k := v[1] * -0.1 * lift
		v[0], v[1], v[2] = v[0]+look[0]*k/horizLook, v[1]+k, v[2]+look[2]*k/horizLook
	}
	if p < 0 && horizLook > 0 {
		k := speed * -math.Sin(p) * 0.04
		v[0], v[1], v[2] = v[0]-look[0]*k/horizLook, v[1]+k*3.2, v[2]-look[2]*k/horizLook
	}
	if horizLook > 0 {
		v[0] += (look[0]/horizLook*speed - v[0]) * 0.1
		v[2] += (look[2]/horizLook*speed - v[2]) * 0.1
	}
	return mgl32.Vec3{float32(v[0] * 0.99), float32(v[1] * 0.98), float32(v[2] * 0.99)}
}

// run sends n inputs a tick apart, gliding when shape is set, following the server's corrections,
// and returns the eye path.
func (f *flyClient) run(n int, shape func(int, *packet.PlayerAuthInput)) []mgl32.Vec3 {
	var path []mgl32.Vec3
	for i := 0; i < n; i++ {
	drain:
		for {
			select {
			case c := <-f.corr:
				pos, vel := c.pos, f.vel
				if c.hasVel {
					vel = c.vel
				}
				// Like the real client: rewind to the corrected tick and replay the inputs sent since,
				// so a late correction does not leave the player behind where the server has them.
				if c.hasVel && shape != nil && c.tick > 0 {
					for t := c.tick + 1; t <= f.tick; t++ {
						if l, ok := f.look[t]; ok {
							vel = glide(vel, l[0], l[1])
							pos = pos.Add(vel)
						}
					}
					f.corrections++
					f.maxJump = max(f.maxJump, pos.Sub(f.eye).Len())
				}
				f.eye, f.vel = pos, vel
			default:
				break drain
			}
		}
		f.tick++
		in := &packet.PlayerAuthInput{Position: f.eye, Tick: f.tick, InputMode: packet.InputModeMouse,
			PlayMode: packet.PlayModeNormal, InteractionModel: packet.InteractionModelCrosshair, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		if shape != nil {
			shape(i, in)
			if f.look == nil {
				f.look = make(map[uint64][2]float32)
			}
			f.look[f.tick] = [2]float32{in.Pitch, in.Yaw}
			f.vel = glide(f.vel, in.Pitch, in.Yaw)
			in.Delta = f.vel
			in.Position = f.eye.Add(f.vel)
		}
		f.eye = in.Position
		path = append(path, f.eye)
		if err := f.conn.WritePacket(in); err != nil {
			f.t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return path
}

func importFlyStructure(t *testing.T, p *Proxy, length, height, width int32) mcstructure.LibraryEntry {
	t.Helper()
	n := length * height * width
	indices := make([]int32, n)
	none := make([]int32, n)
	for i := range none {
		none[i] = -1
	}
	raw, err := nbt.MarshalEncoding(map[string]any{
		"format_version": int32(1), "size": []int32{length, height, width},
		"structure": map[string]any{
			"block_indices": [][]int32{indices, none},
			"palette": map[string]any{"default": map[string]any{
				"block_palette": []map[string]any{{"name": "minecraft:stone"}},
			}},
		},
	}, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := p.AutoBuildLibrary().Import("fly-wall.mcstructure", raw)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}
func quote(s string) string { return fmt.Sprintf("%q", s) }

// console sends lines to scripts/bds_console.py's command port.
func console(t *testing.T, lines ...string) {
	t.Helper()
	c, err := net.Dial("tcp", "127.0.0.1:19999")
	if err != nil {
		t.Fatal("BDS console port (start scripts/bds_console.py): ", err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(strings.Join(lines, "\n") + "\n"))
	time.Sleep(300 * time.Millisecond)
}

var answerRE = regexp.MustCompile(`(Successfully found the block at|The block at) (-?\d+),(-?\d+),(-?\d+)`)

// testForStone asks BDS which cells hold stone, reading the answers from bds/console.log.
func testForStone(t *testing.T, cells []mcstructure.Pos) map[mcstructure.Pos]bool {
	t.Helper()
	const logPath = "../../bds/console.log"
	before, _ := os.ReadFile(logPath)
	lines := make([]string, len(cells))
	for i, c := range cells {
		lines[i] = fmt.Sprintf("testforblock %d %d %d stone", c.X, c.Y, c.Z)
	}
	for i := 0; i < len(lines); i += 16 { // bds_console.py reads one recv per connection
		console(t, lines[i:min(i+16, len(lines))]...)
	}
	out := map[mcstructure.Pos]bool{}
	for try := range 100 {
		if try == 50 { // re-ask for answers the console dropped
			for i, c := range cells {
				if _, ok := out[c]; !ok {
					console(t, lines[i])
				}
			}
		}
		now, _ := os.ReadFile(logPath)
		for _, m := range answerRE.FindAllStringSubmatch(string(now[min(len(before), len(now)):]), -1) {
			var c mcstructure.Pos
			fmt.Sscan(m[2]+" "+m[3]+" "+m[4], &c.X, &c.Y, &c.Z)
			out[c] = strings.HasPrefix(m[1], "Successfully")
		}
		if len(out) >= len(cells) {
			return out
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("BDS answered %d of %d block checks", len(out), len(cells))
	return nil
}