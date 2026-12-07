// Command elytrabench measures how a Bedrock server with server-authoritative movement treats
// elytra positions that drift from its own simulation. It joins the local BDS (bds/) as a
// headless client, gives itself an elytra through the BDS console, and runs phases that claim
// positions a fixed step per tick beyond what physics allows. For each phase it reports the
// corrections received and where the server really put the player (/querytarget).
//
//	python scripts/bds_console.py &   # local BDS with a console port
//	go run ./cmd/elytrabench
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"math"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/auth"
	"mcproxy/internal/proxy"
)

type phase struct {
	name  string
	glide bool
	step  mgl32.Vec3 // claimed movement per tick
	ticks int
}

type state struct {
	mu          sync.Mutex
	corrections int
	lastCorr    *packet.CorrectPlayerMovePrediction
	teleport    *mgl32.Vec3
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19132", "BDS address (NetherNet)")
	logPath := flag.String("console-log", "bds/console.log", "BDS console log (for /querytarget)")
	flag.Parse()

	src, err := auth.TokenSource("token.json", os.Stdout)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	network, raddr, err := proxy.NetherNetTarget(*addr, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))).Resolve(ctx)
	if err != nil {
		log.Fatal("resolve: ", err)
	}
	conn, err := minecraft.Dialer{TokenSource: src}.DialContextNetwork(ctx, network, raddr)
	if err != nil {
		log.Fatal("dial: ", err)
	}
	defer conn.Close()
	if err := conn.DoSpawn(); err != nil {
		log.Fatal("spawn: ", err)
	}
	gd := conn.GameData()
	name := conn.IdentityData().DisplayName
	fmt.Printf("joined as %s, rewind history %d\n", name, gd.PlayerMovementSettings.RewindHistorySize)

	st := &state{}
	go func() {
		for {
			pk, err := conn.ReadPacket()
			if err != nil {
				return
			}
			st.mu.Lock()
			switch p := pk.(type) {
			case *packet.CorrectPlayerMovePrediction:
				st.corrections++
				st.lastCorr = p
			case *packet.MovePlayer:
				if p.EntityRuntimeID == gd.EntityRuntimeID {
					pos := p.Position
					st.teleport = &pos
				}
			}
			st.mu.Unlock()
		}
	}()

	console(fmt.Sprintf("gamemode survival %q", name),
		fmt.Sprintf("replaceitem entity %q slot.armor.chest 0 elytra", name),
		fmt.Sprintf("effect %q resistance 9999 255 true", name))

	phases := []phase{
		{"hover, not gliding", false, mgl32.Vec3{}, 60},
		{"hover, gliding", true, mgl32.Vec3{}, 60},
		{"glide sink 0.05/tick fwd 0.4", true, mgl32.Vec3{0.4, -0.05, 0}, 100},
		{"cruise 0.30/tick, gliding", true, mgl32.Vec3{0.30, 0, 0}, 80},
		{"cruise 0.45/tick, gliding", true, mgl32.Vec3{0.45, 0, 0}, 80},
		{"climb 0.30/tick, gliding", true, mgl32.Vec3{0, 0.30, 0}, 60},
		{"cruise 1.00/tick, gliding (control)", true, mgl32.Vec3{1.0, 0, 0}, 60},
	}
	tick := uint64(1000)
	for _, ph := range phases {
		start := mgl32.Vec3{0.5, 201.62, 0.5}
		console(fmt.Sprintf("tp %q 0.5 200 0.5", name))
		time.Sleep(1500 * time.Millisecond)
		st.mu.Lock()
		if st.teleport != nil {
			start = *st.teleport
		}
		st.corrections = 0
		st.mu.Unlock()

		pos := start
		seen := 0
		for i := 0; i < ph.ticks; i++ {
			tick++
			st.mu.Lock()
			if st.corrections != seen && st.lastCorr != nil {
				seen = st.corrections
				pos = st.lastCorr.Position // the server's truth (eye height)
			}
			st.mu.Unlock()
			prev := pos
			pos = pos.Add(ph.step)
			in := &packet.PlayerAuthInput{
				Pitch: 0, Yaw: -90, HeadYaw: -90, // facing +X
				Position:         pos,
				Delta:            pos.Sub(prev),
				InputMode:        packet.InputModeMouse,
				PlayMode:         packet.PlayModeNormal,
				InteractionModel: packet.InteractionModelCrosshair,
				Tick:             tick,
				InputData:        protocol.NewInputFlags(packet.InputFlagCount),
			}
			if ph.step.Len() > 0 {
				in.MoveVector = mgl32.Vec2{0, 1}
				in.InputData.Set(packet.InputFlagUp)
			}
			// Deploy like a player: fall a few ticks, then jump mid-air with the glide flag.
			if ph.glide && i >= 3 && i%10 == 3 {
				in.InputData.Set(packet.InputFlagStartJumping)
				in.InputData.Set(packet.InputFlagJumping)
				in.InputData.Set(packet.InputFlagStartGliding)
			}
			if ph.glide && i >= 3 {
				in.Pitch = 10 // nose slightly down, a normal glide
			}
			if os.Getenv("TRACE") != "" {
				st.mu.Lock()
				if c := st.lastCorr; c != nil && st.corrections != seen {
					fmt.Printf("   t%-3d corr eye y %.2f  delta %v ground %v\n", i, c.Position[1], fmtv(c.Delta), c.OnGround)
				}
				st.mu.Unlock()
			}
			_ = conn.WritePacket(in)
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		real := queryPos(name, *logPath)
		st.mu.Lock()
		corr := st.corrections
		st.mu.Unlock()
		claimed := pos.Sub(mgl32.Vec3{0, 1.62, 0})
		fmt.Printf("%-38s corrections %3d/%d  claimed feet %v  server %v  gap %.2f\n",
			ph.name, corr, ph.ticks, fmtv(claimed), fmtv(real), dist(claimed, real))
	}
}

func fmtv(v mgl32.Vec3) string { return fmt.Sprintf("(%.1f, %.1f, %.1f)", v[0], v[1], v[2]) }

func dist(a, b mgl32.Vec3) float64 { return float64(a.Sub(b).Len()) }

// console sends lines to scripts/bds_console.py's command port.
func console(lines ...string) {
	c, err := net.Dial("tcp", "127.0.0.1:19999")
	if err != nil {
		log.Fatal("BDS console port: ", err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(strings.Join(lines, "\n") + "\n"))
}

var queryRE = regexp.MustCompile(`(?s)Target data: (\[.*?
\])`)

// queryPos asks BDS where the player is and reads the JSON answer from the console log.
func queryPos(name, logPath string) mgl32.Vec3 {
	before, _ := os.ReadFile(logPath)
	console(fmt.Sprintf("querytarget %q", name))
	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		now, _ := os.ReadFile(logPath)
		if len(now) <= len(before) {
			continue
		}
		if pos, ok := parseTarget(now[len(before):]); ok {
			return pos
		}
	}
	return mgl32.Vec3{float32(math.NaN()), 0, 0}
}

// parseTarget reads the first player position out of a BDS "Target data: [...]" console reply.
func parseTarget(logTail []byte) (mgl32.Vec3, bool) {
	sub := queryRE.FindSubmatch(logTail)
	if sub == nil {
		return mgl32.Vec3{}, false
	}
	var out []struct {
		Position struct{ X, Y, Z float64 } `json:"position"`
	}
	if json.Unmarshal(sub[1], &out) != nil || len(out) == 0 {
		return mgl32.Vec3{}, false
	}
	p := out[0].Position
	return mgl32.Vec3{float32(p.X), float32(p.Y), float32(p.Z)}, true
}
