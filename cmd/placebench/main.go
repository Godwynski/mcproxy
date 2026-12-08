// Command placebench measures which survival block placements a Bedrock server accepts: reach,
// mid-air cells, supports behind walls, faces pointing away, aim, several placements per tick and
// placements while gliding. It joins the local BDS (bds/) as a headless client and checks every
// cell with /testforblock through scripts/bds_console.py.
//
//	python scripts/bds_console.py &
//	go run ./cmd/placebench
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/auth"
	"mcproxy/internal/mcstructure"
	"mcproxy/internal/proxy"
)

type bench struct {
	conn    *minecraft.Conn
	name    string
	logPath string
	tick    uint64
	eye     mgl32.Vec3

	mu       sync.Mutex
	held     protocol.ItemInstance
	lockHeld bool // -predict: ignore server echoes while a case runs
	teleport *mgl32.Vec3
	corr     *packet.CorrectPlayerMovePrediction
}

var predict, txOnly, mangle = new(bool), new(bool), new(string)

// click is one ClickBlock interaction.
type click struct {
	pos     protocol.BlockPos
	face    int32
	clicked mgl32.Vec3
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19132", "BDS address (NetherNet)")
	logPath := flag.String("console-log", "bds/console.log", "BDS console log (for /testforblock)")
	only := flag.String("only", "", "run only cases whose name contains this")
	predict = flag.Bool("predict", false, "decrement the held stack locally after each click")
	txOnly = flag.Bool("txonly", false, "send every click as a standalone InventoryTransaction")
	mangle = flag.String("mangle", "", "send a wrong HeldItem: count, stackid or empty")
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
	b := &bench{conn: conn, name: conn.IdentityData().DisplayName, logPath: *logPath, tick: 1000}
	gd := conn.GameData()
	go func() {
		for {
			pk, err := conn.ReadPacket()
			if err != nil {
				return
			}
			b.mu.Lock()
			if os.Getenv("TRACEINV") != "" {
				switch p := pk.(type) {
				case *packet.InventorySlot:
					fmt.Printf("  t%d InventorySlot win %d slot %d count %d\n", b.tick, p.WindowID, p.Slot, p.NewItem.Stack.Count)
				case *packet.InventoryContent:
					if len(p.Content) > 0 {
						fmt.Printf("  t%d InventoryContent win %d slot0 count %d\n", b.tick, p.WindowID, p.Content[0].Stack.Count)
					}
				case *packet.InventoryTransaction:
					fmt.Printf("  t%d InventoryTransaction %d actions\n", b.tick, len(p.Actions))
				case *packet.ItemStackResponse:
					fmt.Printf("  t%d ItemStackResponse\n", b.tick)
				case *packet.UpdateBlock:
					fmt.Printf("  t%d UpdateBlock %v rid %d layer %d\n", b.tick, p.Position, p.NewBlockRuntimeID, p.Layer)
				}
			}
			switch p := pk.(type) {
			case *packet.InventoryContent:
				if p.WindowID == protocol.WindowIDInventory && len(p.Content) > 0 && !b.lockHeld {
					b.held = p.Content[0]
				}
			case *packet.InventorySlot:
				if p.WindowID == protocol.WindowIDInventory && p.Slot == 0 && !b.lockHeld {
					b.held = p.NewItem
				}
			case *packet.MovePlayer:
				if p.EntityRuntimeID == gd.EntityRuntimeID {
					pos := p.Position
					b.teleport = &pos
				}
			case *packet.CorrectPlayerMovePrediction:
				b.corr = p
			}
			b.mu.Unlock()
		}
	}()
	console(fmt.Sprintf("gamemode survival %q", b.name), fmt.Sprintf("effect %q resistance 9999 255 true", b.name))

	air := func(x, y, z int32) click { // click the empty cell itself
		return click{protocol.BlockPos{x, y, z}, 1, mgl32.Vec3{0.5, 0.5, 0.5}}
	}
	top := func(x, y, z int32) click { return click{protocol.BlockPos{x, y, z}, 1, mgl32.Vec3{0.5, 1, 0.5}} }
	// Player stands on glass at (0,149,0): feet y 150, eye (0.5, 151.62, 0.5), facing +X.
	type tcase struct {
		name   string
		setup  []string
		yaw    float32
		clicks [][]click // per tick; the first click of a tick rides PlayerAuthInput, the rest go as InventoryTransaction
		want   []protocol.BlockPos
		glide  bool
	}
	var cases []tcase
	for _, k := range []int32{3, 5, 7, 8, 9, 10, 12, 15} {
		cases = append(cases, tcase{name: fmt.Sprintf("support top, target %d blocks away", k),
			setup: []string{fmt.Sprintf("setblock %d 150 0 stone", k)}, yaw: -90,
			clicks: [][]click{{top(k, 150, 0)}}, want: []protocol.BlockPos{{k, 151, 0}}})
	}
	for _, k := range []int32{2, 3, 4, 5, 6} {
		cases = append(cases, tcase{name: fmt.Sprintf("air place %d blocks away", k), yaw: -90,
			clicks: [][]click{{air(k, 151, 0)}}, want: []protocol.BlockPos{{k, 151, 0}}})
	}
	for _, xz := range [][2]int32{{7, 0}, {7, 2}, {7, 3}, {6, 4}, {7, 4}} {
		cases = append(cases, tcase{name: fmt.Sprintf("reach: air place at dx %d dz %d", xz[0], xz[1]), yaw: -90,
			clicks: [][]click{{air(xz[0], 151, xz[1])}}, want: []protocol.BlockPos{{xz[0], 151, xz[1]}}})
	}
	for r := 0; r < 3; r++ {
		cases = append(cases, tcase{name: fmt.Sprintf("rate: 1 per tick, 10 ticks, run %d", r), yaw: -90,
			clicks: [][]click{{air(3, 151, -2)}, {air(3, 151, -1)}, {air(3, 151, 0)}, {air(3, 151, 1)}, {air(3, 151, 2)},
				{air(4, 151, -2)}, {air(4, 151, -1)}, {air(4, 151, 0)}, {air(4, 151, 1)}, {air(4, 151, 2)}},
			want: []protocol.BlockPos{{3, 151, -2}, {3, 151, -1}, {3, 151, 0}, {3, 151, 1}, {3, 151, 2},
				{4, 151, -2}, {4, 151, -1}, {4, 151, 0}, {4, 151, 1}, {4, 151, 2}}})
	}
	for _, n := range []int{8, 16, 32} {
		var tick []click
		var want []protocol.BlockPos
		for i := 0; i < n; i++ {
			p := protocol.BlockPos{3 + int32(i%4), 151 + int32(i/16), int32(i/4%4) - 2}
			tick, want = append(tick, air(p[0], p[1], p[2])), append(want, p)
		}
		cases = append(cases, tcase{name: fmt.Sprintf("burst: %d air places in one tick", n), yaw: -90, clicks: [][]click{tick}, want: want})
	}
	{
		var ticks [][]click
		var want []protocol.BlockPos
		for t := 0; t < 8; t++ {
			var tick []click
			for i := 0; i < 4; i++ {
				p := protocol.BlockPos{3 + int32(i), 151 + int32(t/4), int32(t%4) - 2}
				tick, want = append(tick, air(p[0], p[1], p[2])), append(want, p)
			}
			ticks = append(ticks, tick)
		}
		cases = append(cases, tcase{name: "sustained: 4 per tick for 8 ticks", yaw: -90, clicks: ticks, want: want})
	}
	cases = append(cases,
		tcase{name: "support behind a wall", yaw: -90,
			setup:  []string{"fill 2 148 -2 2 154 2 stone", "setblock 4 151 0 stone"},
			clicks: [][]click{{{protocol.BlockPos{4, 151, 0}, 4, mgl32.Vec3{0, 0.5, 0.5}}}}, want: []protocol.BlockPos{{3, 151, 0}}},
		tcase{name: "air place behind a wall", yaw: -90,
			setup:  []string{"fill 2 148 -2 2 154 2 stone"},
			clicks: [][]click{{air(3, 151, 0)}}, want: []protocol.BlockPos{{3, 151, 0}}},
		tcase{name: "far-side face of support", yaw: -90,
			setup:  []string{"setblock 3 151 0 stone"},
			clicks: [][]click{{{protocol.BlockPos{3, 151, 0}, 5, mgl32.Vec3{1, 0.5, 0.5}}}}, want: []protocol.BlockPos{{4, 151, 0}}},
		tcase{name: "air place, looking away", yaw: 90,
			clicks: [][]click{{air(3, 151, 0)}}, want: []protocol.BlockPos{{3, 151, 0}}},
		tcase{name: "air place behind the player (looking away)", yaw: -90,
			clicks: [][]click{{air(-3, 151, 0)}}, want: []protocol.BlockPos{{-3, 151, 0}}},
		tcase{name: "4 air places in one tick", yaw: -90,
			clicks: [][]click{{air(3, 151, 0), air(3, 151, 1), air(3, 151, -1), air(3, 152, 0)}},
			want:   []protocol.BlockPos{{3, 151, 0}, {3, 151, 1}, {3, 151, -1}, {3, 152, 0}}},
		tcase{name: "1 air place per tick, 6 ticks", yaw: -90,
			clicks: [][]click{{air(3, 151, -2)}, {air(3, 151, -1)}, {air(3, 151, 0)}, {air(3, 151, 1)}, {air(3, 151, 2)}, {air(3, 152, 0)}},
			want:   []protocol.BlockPos{{3, 151, -2}, {3, 151, -1}, {3, 151, 0}, {3, 151, 1}, {3, 151, 2}, {3, 152, 0}}},
		tcase{name: "1 air place per tick, 6 ticks, nonadjacent", yaw: -90,
			clicks: [][]click{{air(3, 151, -4)}, {air(3, 151, -2)}, {air(3, 151, 0)}, {air(3, 151, 2)}, {air(3, 151, 4)}, {air(3, 153, 0)}},
			want:   []protocol.BlockPos{{3, 151, -4}, {3, 151, -2}, {3, 151, 0}, {3, 151, 2}, {3, 151, 4}, {3, 153, 0}}},
		tcase{name: "1 air place every 2 ticks, 6 blocks", yaw: -90,
			clicks: [][]click{{air(3, 151, -2)}, nil, {air(3, 151, -1)}, nil, {air(3, 151, 0)}, nil, {air(3, 151, 1)}, nil, {air(3, 151, 2)}, nil, {air(3, 152, 0)}},
			want:   []protocol.BlockPos{{3, 151, -2}, {3, 151, -1}, {3, 151, 0}, {3, 151, 1}, {3, 151, 2}, {3, 152, 0}}},
		tcase{name: "chain: air place then build off it same tick", yaw: -90,
			clicks: [][]click{{air(3, 151, 0), {protocol.BlockPos{3, 151, 0}, 3, mgl32.Vec3{0.5, 0.5, 1}}}},
			want:   []protocol.BlockPos{{3, 151, 0}, {3, 151, 1}}},
		tcase{name: "gliding: air place 3 ahead", glide: true, yaw: -90},
	)

	for _, c := range cases {
		if *only != "" && !strings.Contains(c.name, *only) {
			continue
		}
		if c.glide {
			b.glideCase(c.name)
			continue
		}
		b.reset(c.setup)
		for _, tickClicks := range c.clicks {
			b.sendTick(c.yaw, false, tickClicks)
		}
		for i := 0; i < 6; i++ {
			b.sendTick(c.yaw, false, nil)
		}
		ok, mask := 0, ""
		for _, p := range c.want {
			if b.testStone(p) {
				ok++
				mask += "#"
			} else {
				mask += "."
			}
		}
		fmt.Printf("%-46s placed %d/%d %s\n", c.name, ok, len(c.want), mask)
	}
}

// reset clears the test area, puts the player on a glass block and refills slot 0 with stone.
func (b *bench) reset(setup []string) {
	lines := []string{"fill -8 145 -8 8 158 8 air", "setblock 0 149 0 glass",
		fmt.Sprintf("tp %q 0.5 150 0.5", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 0 stone 64", b.name)}
	b.mu.Lock()
	b.lockHeld = false
	b.mu.Unlock()
	console(append(lines, setup...)...)
	time.Sleep(1200 * time.Millisecond)
	b.mu.Lock()
	b.eye = mgl32.Vec3{0.5, 151.62, 0.5}
	if b.teleport != nil && b.teleport.Sub(b.eye).Len() < 1 {
		b.eye = *b.teleport
	}
	b.mu.Unlock()
	for i := 0; i < 5; i++ {
		b.sendTick(-90, false, nil)
	}
}

func (b *bench) sendTick(yaw float32, glide bool, clicks []click) {
	b.tick++
	b.mu.Lock()
	held := b.held
	eye := b.eye
	b.mu.Unlock()
	in := &packet.PlayerAuthInput{Yaw: yaw, HeadYaw: yaw, Position: eye, InputMode: packet.InputModeMouse,
		PlayMode: packet.PlayModeNormal, InteractionModel: packet.InteractionModelCrosshair, Tick: b.tick,
		InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	if glide {
		in.Pitch = 10
	}
	use := func(c click) protocol.UseItemTransactionData {
		rid, _ := b.blockAt(c)
		return protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock, TriggerType: protocol.TriggerTypePlayerInput,
			BlockPosition: c.pos, BlockFace: c.face, HotBarSlot: 0, Hand: protocol.HandSlotMainHand, HeldItem: held,
			Position: eye, ClickedPosition: c.clicked, BlockRuntimeID: rid, ClientPrediction: protocol.ClientPredictionSuccess}
	}
	switch *mangle {
	case "count":
		held.Stack.Count = 10
	case "stackid":
		held.StackNetworkID += 1000
	case "empty":
		held = protocol.ItemInstance{}
	}
	if len(clicks) > 0 && *txOnly {
		_ = b.conn.WritePacket(in)
		for _, c := range clicks {
			b.mu.Lock()
			held = b.held
			if *predict {
				b.held.Stack.Count--
				b.lockHeld = true
			}
			b.mu.Unlock()
			_ = b.conn.WritePacket(&packet.InventoryTransaction{TransactionData: ptr(use(c))})
		}
		time.Sleep(50 * time.Millisecond)
		return
	}
	if len(clicks) > 0 {
		in.InputData.Set(packet.InputFlagPerformItemInteraction)
		in.ItemInteractionData = protocol.Option(use(clicks[0]))
		if *predict {
			b.mu.Lock()
			b.held.Stack.Count-- // predict the use like the vanilla client; the server's echo may lag a tick
			b.lockHeld = true
			b.mu.Unlock()
		}
	}
	_ = b.conn.WritePacket(in)
	for _, c := range clicks[min(1, len(clicks)):] {
		b.mu.Lock()
		held = b.held
		b.held.Stack.Count--
		b.mu.Unlock()
		_ = b.conn.WritePacket(&packet.InventoryTransaction{TransactionData: ptr(use(c))})
	}
	time.Sleep(50 * time.Millisecond)
}

func ptr(u protocol.UseItemTransactionData) *protocol.UseItemTransactionData { return &u }

// blockAt guesses the clicked block's runtime hash: stone for set-up supports, air otherwise.
func (b *bench) blockAt(c click) (uint32, bool) {
	if c.clicked == (mgl32.Vec3{0.5, 0.5, 0.5}) {
		return mcstructure.HashBlockState("minecraft:air", map[string]any{}), true
	}
	return mcstructure.HashBlockState("minecraft:stone", map[string]any{}), true
}

// glideCase launches the player with elytra and air-places a block 3 cells ahead every 4 ticks,
// following the server's own position corrections.
func (b *bench) glideCase(name string) {
	console("fill -8 145 -8 60 175 8 air", fmt.Sprintf("replaceitem entity %q slot.armor.chest 0 elytra", b.name),
		fmt.Sprintf("tp %q 0.5 170 0.5", b.name), fmt.Sprintf("replaceitem entity %q slot.hotbar 0 stone 64", b.name))
	time.Sleep(1500 * time.Millisecond)
	b.mu.Lock()
	b.eye = mgl32.Vec3{0.5, 171.62, 0.5}
	if b.teleport != nil {
		b.eye = *b.teleport
	}
	b.corr = nil
	b.mu.Unlock()
	var placed []protocol.BlockPos
	step := mgl32.Vec3{0.4, -0.05, 0}
	for i := 0; i < 80; i++ {
		b.mu.Lock()
		if b.corr != nil {
			b.eye = b.corr.Position
			b.corr = nil
		}
		b.eye = b.eye.Add(step)
		eye := b.eye
		b.mu.Unlock()
		var clicks []click
		if i >= 10 && i%4 == 0 {
			t := protocol.BlockPos{int32(eye[0]) + 3, int32(eye[1]) - 1, 0}
			clicks = []click{{t, 1, mgl32.Vec3{0.5, 0.5, 0.5}}}
			placed = append(placed, t)
		}
		b.tick++
		in := &packet.PlayerAuthInput{Yaw: -90, HeadYaw: -90, Pitch: 10, Position: eye, Delta: step, MoveVector: mgl32.Vec2{0, 1},
			InputMode: packet.InputModeMouse, PlayMode: packet.PlayModeNormal, InteractionModel: packet.InteractionModelCrosshair,
			Tick: b.tick, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		in.InputData.Set(packet.InputFlagUp)
		if i >= 3 && i%10 == 3 {
			in.InputData.Set(packet.InputFlagStartJumping)
			in.InputData.Set(packet.InputFlagJumping)
			in.InputData.Set(packet.InputFlagStartGliding)
		}
		if len(clicks) > 0 {
			b.mu.Lock()
			held := b.held
			b.mu.Unlock()
			in.InputData.Set(packet.InputFlagPerformItemInteraction)
			in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
				TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: clicks[0].pos, BlockFace: 1, HeldItem: held,
				Position: eye, ClickedPosition: clicks[0].clicked, BlockRuntimeID: mcstructure.HashBlockState("minecraft:air", map[string]any{}),
				ClientPrediction: protocol.ClientPredictionSuccess})
		}
		_ = b.conn.WritePacket(in)
		time.Sleep(50 * time.Millisecond)
	}
	ok := 0
	for _, p := range placed {
		if b.testStone(p) {
			ok++
		}
	}
	fmt.Printf("%-46s placed %d/%d\n", name, ok, len(placed))
}

// testStone asks BDS whether pos holds stone.
func (b *bench) testStone(p protocol.BlockPos) bool {
	before, _ := os.ReadFile(b.logPath)
	console(fmt.Sprintf("testforblock %d %d %d stone", p[0], p[1], p[2]))
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		now, _ := os.ReadFile(b.logPath)
		if len(now) <= len(before) {
			continue
		}
		tail := string(now[len(before):])
		if strings.Contains(tail, "Successfully found") {
			return true
		}
		if strings.Contains(tail, "The block at") || strings.Contains(tail, "is ") && strings.Contains(tail, "expected") {
			return false
		}
	}
	return false
}

// console sends lines to scripts/bds_console.py's command port.
func console(lines ...string) {
	c, err := net.Dial("tcp", "127.0.0.1:19999")
	if err != nil {
		log.Fatal("BDS console port: ", err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(strings.Join(lines, "\n") + "\n"))
}
