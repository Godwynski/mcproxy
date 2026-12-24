package main

import (
	"fmt"
	"log"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/config"
	"mcproxy/internal/launcher"
	"mcproxy/internal/nav"
	"mcproxy/internal/proxy"
)

// startProxy runs the real proxy in this process in front of the BDS at addr, with its data in dir so
// the user's own settings are never touched, and the World Launcher on launcherAddr when that is set.
func startProxy(addr, dir, launcherAddr string) (*proxy.Proxy, error) {
	quiet := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	p, err := proxy.Listen("127.0.0.1:0", proxy.NetherNetTarget(addr, quiet), nil, quiet)
	if err != nil {
		return nil, err
	}
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return nil, err
	}
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		return nil, err
	}
	p.SetStores(profiles, waypoints)
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))
	p.SetDataDir(dir)
	go func() { _ = p.Serve() }()
	if launcherAddr != "" {
		h, err := launcher.New(launcherAddr, int(p.Addr().(*net.UDPAddr).Port), launcher.NoRealms{}, &launcher.MuMu{}, p, launcher.NewLogBuffer(0), nil)
		if err != nil {
			return nil, err
		}
		go func() { log.Print(http.ListenAndServe(launcherAddr, h)) }()
	}
	return p, nil
}

// scatter picks n different cells beside and above the walking lane (z = 0) of the arena.
func scatter(seed uint64, n int) []protocol.BlockPos {
	r := rand.New(rand.NewPCG(seed, 1))
	seen := map[protocol.BlockPos]bool{}
	out := make([]protocol.BlockPos, 0, n)
	for len(out) < n {
		p := protocol.BlockPos{2 + r.Int32N(31), 150 + r.Int32N(4), r.Int32N(9) - 4}
		if seen[p] || p[2] >= -1 && p[2] <= 1 && p[1] < 152 {
			continue
		}
		if p[1] == 153 && (p[2] == -4 || p[2] == 4) {
			continue // 4.4 from the lane: out of reach for someone who never leaves it
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

var foundAt = regexp.MustCompile(`Successfully found the block at (-?\d+),\s*(-?\d+),\s*(-?\d+)`)

// foundBlocks reads the positions testforblock confirmed from console output.
func foundBlocks(out string) map[protocol.BlockPos]bool {
	found := map[protocol.BlockPos]bool{}
	for _, m := range foundAt.FindAllStringSubmatch(out, -1) {
		var p protocol.BlockPos
		for i := range p {
			n, _ := strconv.Atoi(m[i+1])
			p[i] = int32(n)
		}
		found[p] = true
	}
	return found
}

// airAt asks the server itself which of ps are air.
func (b *bench) airAt(ps []protocol.BlockPos) map[protocol.BlockPos]bool {
	before, _ := os.ReadFile(b.logPath)
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = fmt.Sprintf("testforblock %d %d %d air", p[0], p[1], p[2])
	}
	b.console(lines...)
	b.idle(len(ps) + 40) // one console command per tick
	now, _ := os.ReadFile(b.logPath)
	return foundBlocks(string(now[len(before):]))
}

// stroll walks along X to x the way a player does, on the ground and following corrections.
func (b *bench) stroll(x float32) {
	var speed float32
	push, dir, yaw := float32(1), float32(1), float32(-90)
	if x < b.eye[0] {
		dir, yaw = -1, 90
	}
	for i := 0; i < 4000 && (push > 0 || speed > 0.003); i++ {
		if (x-b.eye[0])*dir < 0.5 {
			push = 0 // let go and slide to a stop
		}
		speed = speed*0.546 + 0.098*push // vanilla walking on ordinary ground
		b.mu.Lock()
		if b.corr != nil {
			b.eye, b.corr, speed = b.corr.Position, nil, mgl32.Abs(b.corr.Delta[0])
		}
		prev := b.eye
		b.eye = b.eye.Add(mgl32.Vec3{speed * dir, 0, 0})
		b.mu.Unlock()
		in := b.input()
		in.Yaw, in.HeadYaw, in.Delta, in.MoveVector = yaw, yaw, b.eye.Sub(prev), mgl32.Vec2{0, push}
		if push > 0 {
			in.InputData.Set(packet.InputFlagUp)
		}
		in.InputData.Set(packet.InputFlagVerticalCollision)
		b.send(in)
	}
}

// autoMine marks 200 scattered blocks and walks past them the way a player would, three times over. The
// server's own answer decides what was mined; 20 blocks nobody marked must still stand.
func (b *bench) autoMine() {
	if b.proxy == nil {
		fmt.Println("  needs -proxy; skipped")
		return
	}
	act := func(line string) {
		if err := b.proxy.RunCommand(line); err != nil {
			fmt.Printf("  %s: %v\n", line, err)
		}
	}
	rounds := uint64(3)
	if n, err := strconv.ParseUint(os.Getenv("ROUNDS"), 10, 8); err == nil {
		rounds = n
	}
	kinds := []string{"stone", "dirt", "oak_log", "iron_ore", "cobblestone", "coal_ore"}
	for run := uint64(1); run <= rounds; run++ {
		cells := scatter(run, 220)
		marked, spare := cells[:200], cells[200:]
		setup := []string{fmt.Sprintf("replaceitem entity %q slot.hotbar 0 iron_pickaxe", b.name),
			fmt.Sprintf("replaceitem entity %q slot.hotbar 1 iron_shovel", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 2 iron_axe", b.name)}
		for i, p := range cells {
			setup = append(setup, fmt.Sprintf("setblock %d %d %d %s", p[0], p[1], p[2], kinds[i%len(kinds)]))
		}
		b.arena(setup...)
		b.idle(len(setup) + 40) // the server runs one console command per tick
		act(".mark clear")
		for _, p := range marked {
			act(fmt.Sprintf(".mark at %d %d %d", p[0], p[1], p[2]))
		}
		left := func() int {
			v, err := b.proxy.AutoMine(0)
			if err != nil {
				return -1
			}
			return len(v.Marks)
		}
		first, start, corrections := left(), time.Now(), b.corrections
		act(".mark start")
		passes := 0
		for ; passes < 6 && left() > 0; passes++ {
			// Twice without stopping, then pausing every few blocks for as long as something gets mined there.
			for to := []float32{34.5, 0.5}[passes%2]; mgl32.Abs(to-b.eye[0]) > 1; {
				if passes < 2 {
					b.stroll(to)
					break
				}
				b.stroll(b.eye[0] + mgl32.Clamp(to-b.eye[0], -3, 3))
				for was := -1; was != left(); {
					was = left()
					b.idle(25)
				}
			}
			fmt.Printf("    pass %d, %.0fs: %d left, %d corrections\n", passes+1, time.Since(start).Seconds(), left(), b.corrections-corrections)
		}
		b.idle(40)
		if v, err := b.proxy.AutoMine(0); err == nil {
			fmt.Println("    status:", v.Status)
		}
		took := time.Since(start)
		act(".mark stop")
		air := b.airAt(cells)
		stand, lost := 0, 0
		for _, p := range marked {
			if !air[p] {
				stand++
			}
		}
		for _, p := range spare {
			if air[p] {
				lost++
			}
		}
		fmt.Printf("  run %d: %d marked, %d left on the list, %d still standing on the server, %d unmarked blocks lost, %d passes, %.0fs, %d corrections, connected %v\n",
			run, first, left(), stand, lost, passes, took.Seconds(), b.corrections-corrections, b.proxy.ActiveSessions() == 1)
		if v, err := b.proxy.AutoMine(0); err == nil {
			why := map[string]int{}
			for _, m := range v.Marks {
				why[strings.TrimSpace(m.State+" "+m.Why)]++
			}
			fmt.Printf("    not mined: %v | %s\n", why, v.Status)
		}
	}
	for _, f := range b.proxy.Feed(0) {
		if !strings.Contains(f.Text, "marked") {
			fmt.Println("   ", f.Text)
		}
	}
}
