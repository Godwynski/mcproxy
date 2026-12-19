// Command probebench measures what a Bedrock server really checks when a client bends the rules:
// mining speed and parallel mining, break/click/attack reach, containers and crafting away from
// their block, vehicles, fall damage, knockback, eating and bow timing. It joins the local BDS
// (bds/) as a headless client and reads the answers from server packets and the BDS console.
// Never point it at a Realm.
//
//	python scripts/bds_console.py &
//	go run ./cmd/probebench                 # every case
//	go run ./cmd/probebench -only mine      # cases whose name contains "mine"
//
// Environment knobs: TRACE=<packet type substring> (or "all") prints server packets;
// SYNCTICK=1 numbers inputs by wall-clock ticks like the vanilla client; DIMTEST=1 adds the
// Nether trip and death to chest-limits. Results of the 2026-12-18 runs, on default and on the
// strictest anti-cheat settings: docs/rd/packet-experiments-2026-12-18.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"sort"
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

// actor is an entity the server told us about.
type actor struct {
	uid  int64
	typ  string
	pos  mgl32.Vec3
	vel  mgl32.Vec3
	seen time.Time
}

type bench struct {
	conn    *minecraft.Conn
	name    string
	rid     uint64
	uid     int64
	logPath string
	tick    uint64
	eye     mgl32.Vec3 // the eye position we claim
	burst   int        // breakTicks: inputs per real tick (0 = one)

	mu          sync.Mutex
	corrections int
	corr        *packet.CorrectPlayerMovePrediction
	teleport    *mgl32.Vec3
	windows     map[byte][]protocol.ItemInstance // container contents by window id
	attrs       map[string]float32
	hurt        map[uint64]int
	actors      map[uint64]*actor
	opened      []packet.ContainerOpen
	closed      []byte
	responses   map[int32]protocol.ItemStackResponse
	motion      []mgl32.Vec3 // SetActorMotion for us
	links       []protocol.EntityLink
	craftData   *packet.CraftingData
	itemNames   map[int32]string
	nextReq     int32
	blocks      map[protocol.BlockPos]uint32 // runtime ids from UpdateBlock
	joined      time.Time
}

type probeCase struct {
	name string
	run  func(b *bench)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19132", "BDS address (NetherNet)")
	logPath := flag.String("console-log", "bds/console.log", "BDS console log")
	only := flag.String("only", "", "run only cases whose name contains this")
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
	b := &bench{conn: conn, name: conn.IdentityData().DisplayName, rid: gd.EntityRuntimeID, uid: gd.EntityUniqueID,
		logPath: *logPath, tick: 1000, windows: map[byte][]protocol.ItemInstance{}, attrs: map[string]float32{},
		hurt: map[uint64]int{}, actors: map[uint64]*actor{}, responses: map[int32]protocol.ItemStackResponse{},
		itemNames: map[int32]string{}, nextReq: -1, blocks: map[protocol.BlockPos]uint32{}}
	for _, it := range gd.Items {
		b.itemNames[int32(it.RuntimeID)] = it.Name
	}
	b.joined, b.tick = time.Now(), 0
	go b.read()
	fmt.Printf("joined as %s | seed %d | rewind %d | server block breaking %v | movement %v\n", b.name, gd.WorldSeed,
		gd.PlayerMovementSettings.RewindHistorySize, gd.PlayerMovementSettings.ServerAuthoritativeBlockBreaking, gd.PlayerMovementSettings)

	b.console(fmt.Sprintf("gamemode survival %q", b.name), "gamerule naturalregeneration false", "gamerule domobspawning false",
		"gamerule dodaylightcycle false", "time set noon", "difficulty easy")
	for _, c := range cases() {
		if *only != "" && !strings.Contains(c.name, *only) {
			continue
		}
		fmt.Printf("\n== %s\n", c.name)
		c.run(b)
	}
	b.console("gamerule naturalregeneration true", "difficulty peaceful", "kill @e[type=!player]")
}

// trace prints server packets whose type contains it ("all" for every one; "-Name" excludes).
var trace = os.Getenv("TRACE")

// read records every server packet the cases look at.
func (b *bench) read() {
	for {
		pk, err := b.conn.ReadPacket()
		if err != nil {
			fmt.Println("  !! connection closed:", err)
			return
		}
		if trace != "" {
			if n := fmt.Sprintf("%T", pk); !strings.Contains(trace, "-"+n[8:]) && (trace == "all" || strings.Contains(n, trace)) {
				fmt.Printf("    <- %s %.200v\n", n[8:], fmt.Sprintf("%+v", pk))
			}
		}
		b.mu.Lock()
		switch p := pk.(type) {
		case *packet.CorrectPlayerMovePrediction:
			if p.PredictionType == packet.PredictionTypePlayer {
				b.corrections++
				b.corr = p
			}
		case *packet.MovePlayer:
			if p.EntityRuntimeID == b.rid {
				pos := p.Position
				b.teleport = &pos
			}
		case *packet.InventoryContent:
			b.windows[byte(p.WindowID)] = append([]protocol.ItemInstance(nil), p.Content...)
		case *packet.InventorySlot:
			w := b.windows[byte(p.WindowID)]
			for len(w) <= int(p.Slot) {
				w = append(w, protocol.ItemInstance{})
			}
			w[p.Slot] = p.NewItem
			b.windows[byte(p.WindowID)] = w
		case *packet.UpdateAttributes:
			if p.EntityRuntimeID == b.rid {
				for _, a := range p.Attributes {
					b.attrs[a.Name] = a.Value
				}
			}
		case *packet.ActorEvent:
			if p.EventType == packet.ActorEventHurt {
				b.hurt[p.EntityRuntimeID]++
			}
		case *packet.AddActor:
			b.actors[p.EntityRuntimeID] = &actor{uid: p.EntityUniqueID, typ: p.EntityType, pos: p.Position, vel: p.Velocity, seen: time.Now()}
		case *packet.MoveActorAbsolute:
			if a := b.actors[p.EntityRuntimeID]; a != nil {
				a.pos = p.Position
			}
		case *packet.RemoveActor:
			for rid, a := range b.actors {
				if a.uid == p.EntityUniqueID {
					delete(b.actors, rid)
				}
			}
		case *packet.UpdateBlock:
			if p.Layer == 0 {
				b.blocks[p.Position] = p.NewBlockRuntimeID
			}
		case *packet.ContainerOpen:
			b.opened = append(b.opened, *p)
		case *packet.ContainerClose:
			b.closed = append(b.closed, p.WindowID)
		case *packet.ItemStackResponse:
			for _, r := range p.Responses {
				b.responses[r.RequestID] = r
				if r.Status != protocol.ItemStackResponseStatusOK {
					continue
				}
				inv := b.windows[byte(protocol.WindowIDInventory)]
				for _, c := range r.ContainerInfo {
					switch c.Container.ContainerID {
					case protocol.ContainerCombinedHotBarAndInventory, protocol.ContainerHotBar, protocol.ContainerInventory:
						for _, si := range c.SlotInfo {
							if int(si.Slot) < len(inv) {
								inv[si.Slot].StackNetworkID = si.StackNetworkID
								inv[si.Slot].Stack.Count = uint16(si.Count)
							}
						}
					}
				}
			}
		case *packet.SetActorMotion:
			if p.EntityRuntimeID == b.rid {
				b.motion = append(b.motion, p.Velocity)
			}
		case *packet.SetActorLink:
			b.links = append(b.links, p.EntityLink)
		case *packet.CraftingData:
			b.craftData = p
		case *packet.ItemRegistry:
			for _, it := range p.Items {
				b.itemNames[int32(it.RuntimeID)] = it.Name
			}
		}
		b.mu.Unlock()
	}
}

// console sends lines to scripts/bds_console.py's command port.
func (b *bench) console(lines ...string) {
	c, err := net.Dial("tcp", "127.0.0.1:19999")
	if err != nil {
		log.Fatal("BDS console port: ", err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(strings.Join(lines, "\n") + "\n"))
}

// ask runs one console command and returns the console output it produced.
func (b *bench) ask(cmd string) string {
	before, _ := os.ReadFile(b.logPath)
	b.console(cmd)
	for i := 0; i < 25; i++ {
		time.Sleep(80 * time.Millisecond)
		now, _ := os.ReadFile(b.logPath)
		if len(now) <= len(before) {
			continue
		}
		tail := string(now[len(before):])
		// skip the echo of our own command
		if lines := strings.Split(strings.TrimSpace(tail), "\n"); len(lines) > 1 || !strings.HasPrefix(lines[0], ">") {
			time.Sleep(80 * time.Millisecond)
			now, _ = os.ReadFile(b.logPath)
			return string(now[len(before):])
		}
	}
	return ""
}

// isBlock reports whether the block at p is name (testforblock).
func (b *bench) isBlock(p protocol.BlockPos, name string) bool {
	return strings.Contains(b.ask(fmt.Sprintf("testforblock %d %d %d %s", p[0], p[1], p[2], name)), "Successfully found")
}

// arena clears the test area, stands the player on a glass block at (0.5,150,0.5) and runs setup.
func (b *bench) arena(setup ...string) {
	lines := []string{"kill @e[type=!player]", "fill -10 145 -14 36 160 14 air", "fill -10 149 -14 36 149 14 glass",
		fmt.Sprintf("clear %q", b.name), fmt.Sprintf("effect %q clear", b.name),
		fmt.Sprintf("tp %q 0.5 150 0.5 facing 10 151.62 0.5", b.name)}
	b.console(append(lines, setup...)...)
	time.Sleep(1300 * time.Millisecond)
	b.settle(mgl32.Vec3{0.5, 151.62, 0.5})
}

// settle adopts the server's teleport near want as our claimed eye position.
func (b *bench) settle(want mgl32.Vec3) {
	b.mu.Lock()
	b.eye = want
	if b.teleport != nil && b.teleport.Sub(want).Len() < 1.5 {
		b.eye = *b.teleport
	}
	b.corr = nil
	b.corrections = 0
	b.mu.Unlock()
	b.idle(4)
}

// input builds a standing-still PlayerAuthInput at the claimed eye, facing +X.
func (b *bench) input() *packet.PlayerAuthInput {
	b.tick++
	if wall := uint64(time.Since(b.joined) / (50 * time.Millisecond)); os.Getenv("SYNCTICK") != "" && wall > b.tick {
		b.tick = wall // like the vanilla client: the input tick follows real time, also across pauses
	}
	return &packet.PlayerAuthInput{Yaw: -90, HeadYaw: -90, Position: b.eye, InputMode: packet.InputModeMouse,
		PlayMode: packet.PlayModeNormal, InteractionModel: packet.InteractionModelCrosshair, Tick: b.tick,
		InputData: protocol.NewInputFlags(packet.InputFlagCount)}
}

// send writes one tick and waits for the next one.
func (b *bench) send(in *packet.PlayerAuthInput, extra ...packet.Packet) {
	_ = b.conn.WritePacket(in)
	for _, pk := range extra {
		_ = b.conn.WritePacket(pk)
	}
	time.Sleep(50 * time.Millisecond)
}

func (b *bench) idle(n int) {
	for i := 0; i < n; i++ {
		b.send(b.input())
	}
}

// slot returns inventory slot i (window 0).
func (b *bench) slot(i int) protocol.ItemInstance {
	b.mu.Lock()
	defer b.mu.Unlock()
	if w := b.windows[byte(protocol.WindowIDInventory)]; i < len(w) {
		return w[i]
	}
	return protocol.ItemInstance{}
}

func (b *bench) attr(name string) float32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.attrs[name]
}

// findActors returns the runtime ids of typ sorted by distance from p.
func (b *bench) findActors(typ string, p mgl32.Vec3) []uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []uint64
	for rid, a := range b.actors {
		if a.typ == typ {
			ids = append(ids, rid)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return b.actors[ids[i]].pos.Sub(p).Len() < b.actors[ids[j]].pos.Sub(p).Len()
	})
	return ids
}

func (b *bench) actorPos(rid uint64) mgl32.Vec3 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.actors[rid]; a != nil {
		return a.pos
	}
	return mgl32.Vec3{}
}

func (b *bench) hurtCount(rid uint64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hurt[rid]
}

// request sends an ItemStackRequest and waits for its response (ok, status).
func (b *bench) request(actions ...protocol.StackRequestAction) (bool, string) {
	b.mu.Lock()
	id := b.nextReq
	b.nextReq -= 2
	b.mu.Unlock()
	if err := b.conn.WritePacket(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{RequestID: id, FilterCause: -1, Actions: actions}}}); err != nil {
		return false, "write: " + err.Error()
	}
	for i := 0; i < 30; i++ {
		b.idle(1)
		b.mu.Lock()
		r, ok := b.responses[id]
		b.mu.Unlock()
		if ok {
			return r.Status == protocol.ItemStackResponseStatusOK, fmt.Sprintf("status %d", r.Status)
		}
	}
	return false, "no response"
}

func fmtv(v mgl32.Vec3) string { return fmt.Sprintf("(%.1f, %.1f, %.1f)", v[0], v[1], v[2]) }
