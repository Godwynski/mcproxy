package proxy

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var (
	stone   = xray.Hash("minecraft:stone", nil)
	diamond = xray.Hash("minecraft:diamond_ore", nil)
	glass   = xray.Hash("minecraft:glass", nil)
)

// fakeServer is a real gophertunnel server that hands over the first player after StartGame.
func fakeServer(t *testing.T, gd minecraft.GameData) (string, <-chan *minecraft.Conn) {
	t.Helper()
	l, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan *minecraft.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		if conn := c.(*minecraft.Conn); conn.StartGame(gd) == nil {
			ch <- conn
		}
	}()
	return l.Addr().String(), ch
}

// join connects a client through a proxy to a fake server and returns both ends.
func join(t *testing.T, gd minecraft.GameData) (client, server *minecraft.Conn) {
	t.Helper()
	addr, conns := fakeServer(t, gd)
	client = dial(t, startProxy(t, addr).Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	return client, within(t, conns, "upstream join")
}

// next reads from c until a packet of type T arrives.
func next[T packet.Packet](t *testing.T, c *minecraft.Conn) T {
	t.Helper()
	got, fail := make(chan T, 1), make(chan error, 1)
	go func() {
		for {
			pk, err := c.ReadPacket()
			if err != nil {
				fail <- err
				return
			}
			if v, ok := pk.(T); ok {
				got <- v
				return
			}
		}
	}()
	select {
	case v := <-got:
		return v
	case err := <-fail:
		t.Fatalf("connection ended waiting for %T: %v", *new(T), err)
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %T", *new(T))
	}
	panic("unreachable")
}

func chat(t *testing.T, c *minecraft.Conn, msg string) {
	t.Helper()
	if err := c.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Tester", Message: msg}); err != nil {
		t.Fatal(err)
	}
}

// proxies holds the proxy each test started, for act.
var proxies sync.Map

// act presses a button: it runs one action line in the client's session, as the launcher and keys do.
func act(t *testing.T, c *minecraft.Conn, line string) {
	t.Helper()
	p, ok := proxies.Load(t.Name())
	if !ok {
		t.Fatal("this test started no proxy")
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(timeout); p.(*Proxy).ActiveSessions() == 0 && time.Now().Before(end); { // spawning finishes a moment after the client's own
		time.Sleep(time.Millisecond)
	}
	if err := p.(*Proxy).RunCommand(line); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
}

// settle waits until the commands sent before it have finished, saving included.
func settle(t *testing.T, c *minecraft.Conn) {
	t.Helper()
	act(t, c, ".ping")
	for !strings.Contains(next[*packet.Text](t, c).Message, "Ping to") {
	}
}

// column is a one-sub-chunk LevelChunk filled with a single block.
func column(x int32, id uint32) *packet.LevelChunk {
	var b bytes.Buffer
	b.Write([]byte{8, 1, 1}) // v8, 1 layer, 0-bit storage with network IDs
	protocol.WriteVarint32(&b, int32(id))
	b.WriteByte(0xAA) // trailer (biomes etc.)
	return &packet.LevelChunk{Position: protocol.ChunkPos{x, 0}, SubChunkCount: 1, RawPayload: b.Bytes()}
}

func blockOf(t *testing.T, pk *packet.LevelChunk) uint32 {
	t.Helper()
	var id int32
	if err := protocol.Varint32(bytes.NewBuffer(pk.RawPayload[3:]), &id); err != nil {
		t.Fatal(err)
	}
	return uint32(id)
}

func TestXrayToggle(t *testing.T) {
	client, srv := join(t, minecraft.GameData{UseBlockNetworkIDHashes: true})

	srv.WritePacket(column(1, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatal("x-ray off must pass chunks through unchanged")
	}

	act(t, client, ".xray")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("got %q", msg)
	}

	// Outline-only: terrain is never rewritten.
	srv.WritePacket(column(2, stone))
	srv.WritePacket(column(3, diamond))
	srv.WritePacket(&packet.UpdateBlock{NewBlockRuntimeID: stone})
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatal("outline x-ray must not rewrite stone")
	}
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != diamond {
		t.Fatal("diamond ore must stay visible")
	}
	if got := next[*packet.UpdateBlock](t, client).NewBlockRuntimeID; got != stone {
		t.Fatal("block update must pass through")
	}

	// Switching preset is instant and prints its confirmation directly.
	act(t, client, ".xray nether")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Nether") {
		t.Fatalf("preset confirmation = %q", msg)
	}
	srv.WritePacket(column(4, diamond))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != diamond {
		t.Fatalf("terrain changed: %#x", got)
	}

	chat(t, client, "hi")
	if msg := next[*packet.Text](t, srv).Message; msg != "hi" {
		t.Fatalf("server's first chat = %q; .xray must not reach the server", msg)
	}

	act(t, client, ".xray")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §cOFF") {
		t.Fatalf("got %q", msg)
	}
	srv.WritePacket(column(5, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("x-ray off did not restore passthrough for new stone column: %#x", got)
	}
}

func TestXrayStyleCommandTurnsXrayOn(t *testing.T) {
	client, srv := join(t, minecraft.GameData{UseBlockNetworkIDHashes: true})

	// Outline while off: switches X-ray on without a reconnect, with one reply.
	act(t, client, ".xray outline")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("outline style did not switch X-ray on: %q", msg)
	}

	// Outline keeps terrain textures: stone passes through unchanged.
	srv.WritePacket(column(1, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("outline style changed terrain: %#x", got)
	}

	// Choosing a style while already on must not toggle X-ray off.
	act(t, client, ".xray outline")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("outline confirmation = %q", msg)
	}
	act(t, client, ".xray on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "already") {
		t.Fatalf("X-ray should still be on after re-selecting a style, got %q", msg)
	}

	// Glass was removed: replies, no Transfer, X-ray stays off.
	act(t, client, ".xray off")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §cOFF") {
		t.Fatalf("got %q", msg)
	}
	act(t, client, ".xray glass")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Glass X-ray was removed") {
		t.Fatalf("glass reply = %q", msg)
	}
	act(t, client, ".xray on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("x-ray was toggled or a Transfer/other packet intervened: %q", msg)
	}
}

func TestXrayUnsupportedAndUnknownAction(t *testing.T) {
	client, srv := join(t, minecraft.GameData{}) // server uses sequential block IDs

	act(t, client, ".xray")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "block network ID hashes") {
		t.Fatalf("got %q", msg)
	}
	act(t, client, ".nope")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "That action does not exist") {
		t.Fatalf("got %q", msg)
	}
	srv.WritePacket(column(1, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatal("chunks must be untouched when x-ray is unavailable")
	}
	// Actions stay local; anything typed in chat is chat, also when it starts with a dot.
	for _, said := range []string{"hello", ".panic", "...", " .xray on"} {
		chat(t, client, said)
		if msg := next[*packet.Text](t, srv).Message; msg != said {
			t.Fatalf("the server got %q, want %q", msg, said)
		}
	}
}

func newSession() *session {
	return &session{
		hashed:         true,
		privateAllowed: true,
		log:            slog.New(slog.DiscardHandler),
		chunks:         xray.NewChunkCache(xray.DefaultMaxColumns),
		xrayFilter:     xray.DefaultFilter(),
		visuals:        xray.NewVisuals(),
	}
}

func TestTrackEvictsFarColumns(t *testing.T) {
	s := newSession()
	s.track(column(0, stone))
	s.track(column(50, stone))
	s.track(&packet.NetworkChunkPublisherUpdate{Position: protocol.BlockPos{8, 64, 8}, Radius: 128})
	if s.chunks.Len() != 1 {
		t.Fatalf("expected 1 nearby column kept after eviction, got %d", s.chunks.Len())
	}
	s.track(&packet.ChangeDimension{Dimension: 1})
	if s.chunks.Len() != 0 {
		t.Fatal("dimension change must clear the cache")
	}
	s.hashed = false
	s.track(column(0, stone))
	if s.chunks.Len() != 0 {
		t.Fatal("nothing should be cached when x-ray is unavailable")
	}
}

func makeSubChunkPayloadWithBlocks(blocks []uint32, placements map[[3]int]int) []byte {
	var b bytes.Buffer
	b.Write([]byte{9, 1, 0x04}) // v9, 1 layer, y=4 (world y=64..79)
	b.WriteByte(byte(2<<1 | 1)) // 2 bits per block, network IDs
	const perWord = 16
	words := make([]uint32, (4096+perWord-1)/perWord)
	for pos, pIdx := range placements {
		idx := (pos[0] << 8) | (pos[2] << 4) | pos[1]
		wIdx := idx / perWord
		shift := uint((idx % perWord) * 2)
		words[wIdx] |= uint32(pIdx) << shift
	}
	for _, w := range words {
		b.Write([]byte{byte(w), byte(w >> 8), byte(w >> 16), byte(w >> 24)})
	}
	protocol.WriteVarint32(&b, int32(len(blocks)))
	for _, id := range blocks {
		protocol.WriteVarint32(&b, int32(id))
	}
	return b.Bytes()
}

func readSubChunkPalette(t *testing.T, payload []byte) []uint32 {
	t.Helper()
	// Skip 3-byte v9 header + 1-byte storage header + 1024-byte 2-bit word array.
	r := bytes.NewBuffer(payload[3+1+1024:])
	var n int32
	if err := protocol.Varint32(r, &n); err != nil {
		t.Fatalf("read palette size: %v", err)
	}
	out := make([]uint32, n)
	for i := range out {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			t.Fatalf("read palette entry %d: %v", i, err)
		}
		out[i] = uint32(id)
	}
	return out
}

func TestXraySubChunkRequestKeepsTerrainAndOutlines(t *testing.T) {
	client, srv := join(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         42,
		PlayerPosition:          [3]float32{20, 68, 20},
	})

	planks := xray.Hash("minecraft:cherry_planks", nil)
	chest := xray.Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	// Sub-chunk (1, 4, 1) covers x=16..31, y=64..79, z=16..31.
	// Place diamond at (18, 66, 18) and chest at (20, 66, 20) — both within 36 blocks of player (20, 68, 20).
	rawSub := makeSubChunkPayloadWithBlocks(
		[]uint32{planks, stone, diamond, chest},
		map[[3]int]int{
			{2, 2, 2}: 2, // diamond
			{4, 2, 4}: 3, // chest
		},
	)

	// Server sends request-mode empty LevelChunk + actual SubChunk block data (+ an all-air entry).
	srv.WritePacket(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{1, 1},
		SubChunkCount: 0,
		SubChunkLimit: protocol.Option[int32](24),
		RawPayload:    []byte{0x01, 0x02},
	})
	next[*packet.LevelChunk](t, client)

	srv.WritePacket(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{1, 4, 1},
		SubChunkEntries: []protocol.SubChunkEntry{
			{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(rawSub),
			},
			{
				Offset: protocol.SubChunkOffset{0, 1, 0},
				Result: protocol.SubChunkResultSuccessAllAir,
			},
		},
	})
	initSub := next[*packet.SubChunk](t, client)
	initRaw, _ := initSub.SubChunkEntries[0].RawPayload.Value()
	if got := readSubChunkPalette(t, initRaw); got[0] != planks || got[1] != stone {
		t.Fatalf("initial sub-chunk altered while X-ray OFF: %v", got)
	}

	reqSub := func() *packet.SubChunk {
		t.Helper()
		if err := client.WritePacket(&packet.SubChunkRequest{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{1, 4, 1},
			Offsets:   []protocol.SubChunkOffset{{0, 0, 0}, {0, 1, 0}},
		}); err != nil {
			t.Fatal(err)
		}
		return next[*packet.SubChunk](t, client)
	}

	// Turn X-ray ON: instant, enables auto Night Vision and emits 3D wireframe outlines + through-wall labels.
	act(t, client, ".xray on")
	shapes := next[*packet.PrimitiveShapes](t, client)
	var boxCount, throughWallTextCount, frameCount int
	for _, sh := range shapes.Shapes {
		typ, ok := sh.Type.Value()
		if !ok {
			continue
		}
		if typ == protocol.PrimitiveShapeBox {
			boxCount++
		} else if typ == protocol.PrimitiveShapeText {
			if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && !ts.DepthTest {
				if strings.HasPrefix(ts.Text, "┏") {
					frameCount++
				} else {
					throughWallTextCount++
				}
			}
		}
	}
	if boxCount != 2 || throughWallTextCount != 2 || frameCount != 4 {
		t.Fatalf("X-ray ON PrimitiveShapes = %d boxes / %d through-wall labels / %d faces, want 2/2/4", boxCount, throughWallTextCount, frameCount)
	}
	if msg := next[*packet.Text](t, client).Message; !strings.HasSuffix(msg, "X-ray §aON§r: All ores.") {
		t.Fatalf("unexpected X-ray ON chat: %q", msg)
	}

	// Terrain is never rewritten: a SubChunkRequest still returns the solid palette.
	onSub := reqSub()
	onRaw, _ := onSub.SubChunkEntries[0].RawPayload.Value()
	if onPal := readSubChunkPalette(t, onRaw); onPal[0] != planks || onPal[1] != stone || onPal[2] != diamond || onPal[3] != chest {
		t.Fatalf("X-ray ON must not rewrite terrain, got palette %#x", onPal)
	}
	if onSub.SubChunkEntries[1].Result != protocol.SubChunkResultSuccessAllAir {
		t.Fatalf("cached all-air sub-chunk entry lost: %+v", onSub.SubChunkEntries[1])
	}

	// Mining the diamond block emits a live PrimitiveShapes removal packet.
	srv.WritePacket(&packet.UpdateBlock{
		Position:          protocol.BlockPos{18, 66, 18},
		NewBlockRuntimeID: stone,
		Layer:             0,
	})
	next[*packet.UpdateBlock](t, client)
	mineShapes := next[*packet.PrimitiveShapes](t, client)
	removedAny := false
	for _, sh := range mineShapes.Shapes {
		if _, hasType := sh.Type.Value(); !hasType {
			removedAny = true
		}
	}
	if !removedAny {
		t.Fatalf("expected PrimitiveShapes removal when diamond mined, got %+v", mineShapes.Shapes)
	}

	// Turn X-ray OFF: clears remaining 3D outlines cleanly (chest box + chest label + 1 top +Y face) and sends X-ray OFF message.
	act(t, client, ".xray off")
	offShapes := next[*packet.PrimitiveShapes](t, client)
	if len(offShapes.Shapes) != 3 {
		t.Fatalf("expected 3 remaining shapes (chest box + chest label + 1 top +Y face) cleared on .xray off, got %d", len(offShapes.Shapes))
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "X-ray §cOFF") {
		t.Fatalf("unexpected X-ray OFF chat: %q", msg)
	}

	// Verify none of the locally-answered SubChunkRequests leaked to the upstream server.
	chat(t, client, "sync-check")
	for {
		pk, err := srv.ReadPacket()
		if err != nil {
			t.Fatalf("upstream read failed: %v", err)
		}
		if req, leaked := pk.(*packet.SubChunkRequest); leaked {
			t.Fatalf("cached SubChunkRequest leaked to upstream server: %+v", req)
		}
		if txt, ok := pk.(*packet.Text); ok {
			if txt.Message != "sync-check" {
				t.Fatalf("unexpected upstream chat %q", txt.Message)
			}
			break
		}
	}
}

func TestXrayCarriesAcrossReconnect(t *testing.T) {
	l, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	conns := make(chan *minecraft.Conn, 8)
	gd := minecraft.GameData{UseBlockNetworkIDHashes: true}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(conn *minecraft.Conn) {
				if conn.StartGame(gd) == nil {
					conns <- conn
				}
			}(c.(*minecraft.Conn))
		}
	}()

	p := startProxy(t, l.Addr().String())
	joinAs := func(id login.IdentityData) (*minecraft.Conn, *minecraft.Conn) {
		t.Helper()
		c, err := minecraft.Dialer{
			IdentityData:        id,
			KeepXBLIdentityData: true,
		}.DialTimeout("raknet", p.Addr().String(), timeout)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.DoSpawn(); err != nil {
			t.Fatal(err)
		}
		return c, within(t, conns, "upstream join")
	}

	idA := login.IdentityData{DisplayName: "Tester", XUID: "253500001"}
	idB := login.IdentityData{DisplayName: "Other", XUID: "253500002"}

	// First session: X-ray on + Nether preset are instant (no Transfer). When the upstream link drops,
	// the proxy sends the player back through itself and carries the state.
	c1, srv1 := joinAs(idA)
	act(t, c1, ".xray")
	if msg := next[*packet.Text](t, c1).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("unexpected X-ray ON chat: %q", msg)
	}
	act(t, c1, ".xray nether")
	if msg := next[*packet.Text](t, c1).Message; !strings.Contains(msg, "Nether") {
		t.Fatalf("preset confirmation = %q", msg)
	}
	srv1.Close()
	if msg := next[*packet.Text](t, c1).Message; !strings.Contains(msg, "reconnecting") {
		t.Fatalf("expected auto-reconnect chat, got %q", msg)
	}
	tr := next[*packet.Transfer](t, c1)
	if tr.Address != "127.0.0.1" || tr.Port != uint16(p.port()) {
		t.Fatalf("unexpected Transfer packet: %+v", tr)
	}
	c1.Close()

	// Reconnect with same identity: X-ray is still ON with the Nether preset, without re-typing it.
	c2, srv2 := joinAs(idA)
	act(t, c2, ".xray nether")
	if msg := next[*packet.Text](t, c2).Message; !strings.Contains(msg, "Nether") {
		t.Fatalf("preset confirmation after reconnect = %q", msg)
	}
	act(t, c2, ".xray")
	if msg := next[*packet.Text](t, c2).Message; !strings.Contains(msg, "X-ray §cOFF") {
		t.Fatalf("X-ray state did not carry across reconnect (toggle should turn it OFF): %q", msg)
	}
	c2.Close()
	srv2.Close()

	// A different XUID must not inherit the state.
	c4, srv4 := joinAs(idB)
	act(t, c4, ".xray")
	if msg := next[*packet.Text](t, c4).Message; !strings.Contains(msg, "X-ray §aON") {
		t.Fatalf("different XUID inherited X-ray state: %q", msg)
	}
	c4.Close()
	srv4.Close()

	// Carry entry expired past the 2-minute window must not apply.
	targetID := p.target.snapshot().ID
	p.putXrayCarry("253500003", targetID, xrayCarry{on: true})
	p.mu.Lock()
	entry := p.carry[carryKey("253500003", targetID)]
	if entry.until.Before(time.Now().Add(time.Minute)) {
		p.mu.Unlock()
		t.Fatalf("carry window too short: %v", time.Until(entry.until))
	}
	entry.until = time.Now().Add(-time.Second)
	p.carry[carryKey("253500003", targetID)] = entry
	p.mu.Unlock()
	if c, ok := p.takeXrayCarry("253500003", targetID); ok || c.on {
		t.Fatalf("expired carry should not apply: on=%v ok=%v", c.on, ok)
	}
}

// faceMiddle is where the middle of a drawn X-ray face shows up: the game puts the first of its 3 lines on the
// location, half a block "above" the middle (on the top and bottom faces "up" runs along Z).
func faceMiddle(sh protocol.PrimitiveShape) mgl32.Vec3 {
	loc, _ := sh.Location.Value()
	rot, _ := sh.Rotation.Value()
	if rot.X() != 0 {
		return loc.Sub(mgl32.Vec3{0, 0, 0.5 * rot.X() / 90})
	}
	return loc.Sub(mgl32.Vec3{0, 0.5, 0})
}

func TestXrayStorageFramesContainersOnly(t *testing.T) {
	client, srv := join(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         42,
		PlayerPosition:          [3]float32{20, 68, 20},
	})
	planks := xray.Hash("minecraft:cherry_planks", nil)
	barrel := xray.Hash("minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": false})
	rawSub := makeSubChunkPayloadWithBlocks(
		[]uint32{planks, stone, diamond, barrel},
		map[[3]int]int{{2, 2, 2}: 2, {4, 2, 4}: 3}, // diamond (18,66,18), barrel (20,66,20)
	)
	srv.WritePacket(&packet.LevelChunk{
		Dimension: packet.DimensionOverworld, Position: protocol.ChunkPos{1, 1},
		SubChunkLimit: protocol.Option[int32](24), RawPayload: []byte{0x01, 0x02},
	})
	next[*packet.LevelChunk](t, client)
	srv.WritePacket(&packet.SubChunk{
		Dimension: packet.DimensionOverworld, Position: protocol.SubChunkPos{1, 4, 1},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(rawSub)}},
	})
	next[*packet.SubChunk](t, client)

	act(t, client, ".xray storage")
	shapes := next[*packet.PrimitiveShapes](t, client)
	var frames []mgl32.Vec3
	for _, sh := range shapes.Shapes {
		if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && strings.HasPrefix(ts.Text, "┏") {
			frames = append(frames, faceMiddle(sh))
		}
	}
	barrelCenter := mgl32.Vec3{20.5, 66.5, 20.5}
	// Player eye at (20, 68, 20) directly above (20, 66, 20) sees only top +Y face (20.5, 67.002, 20.5),
	// verifying eye height (68) rather than feet height (66.38) is passed to OutlineTracker.Sync.
	if len(frames) != 1 || frames[0].Sub(mgl32.Vec3{20.5, 67.002, 20.5}).Len() > 0.01 {
		t.Fatalf("storage mode faces = %v, want top +Y face [20.5 67.002 20.5] on barrel at %v", frames, barrelCenter)
	}

	// Terrain keeps its textures (outline style, not glass).
	srv.WritePacket(column(3, stone))
	if got := blockOf(t, next[*packet.LevelChunk](t, client)); got != stone {
		t.Fatalf("storage mode changed terrain: %#x", got)
	}
}

func TestHackWorldBlockAtSeesServerChunk(t *testing.T) {
	gd := minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         1,
		EntityUniqueID:          1,
		Dimension:               packet.DimensionOverworld,
		PlayerPosition:          mgl32.Vec3{4, -60, 4},
	}
	addr, conns := fakeServer(t, gd)
	p := startProxy(t, addr)
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	srv := within(t, conns, "upstream join")

	// Send an Overworld column (0,0) with 1 sub-chunk (baseY=-4, so y=-64..-49) filled with diamond_ore.
	srv.WritePacket(column(0, diamond))
	next[*packet.LevelChunk](t, client)

	hm, err := p.activeHacks()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := hm.World().Block(4, -60, 4)
	if !ok || got != "minecraft:diamond_ore" {
		t.Fatalf("hack World.Block(4,-60,4) = (%q, %v), want (\"minecraft:diamond_ore\", true)", got, ok)
	}
	if _, ok := hm.World().Block(500, 64, 500); ok {
		t.Fatal("uncached coordinate must return ok=false")
	}
}

func TestXraySearchFramesOnlyRequestedBlock(t *testing.T) {
	client, srv := join(t, minecraft.GameData{
		UseBlockNetworkIDHashes: true,
		EntityRuntimeID:         42,
		PlayerPosition:          [3]float32{20, 68, 20},
	})
	spawner := xray.Hash("minecraft:mob_spawner", nil)
	barrel := xray.Hash("minecraft:barrel", map[string]any{"facing_direction": int32(1), "open_bit": false})
	rawSub := makeSubChunkPayloadWithBlocks(
		[]uint32{stone, diamond, spawner, barrel},
		map[[3]int]int{
			{2, 2, 2}: 1, // diamond_ore at (18,66,18)
			{4, 2, 4}: 2, // mob_spawner at (20,66,20)
			{6, 2, 6}: 3, // barrel at (22,66,22)
		},
	)
	srv.WritePacket(&packet.LevelChunk{
		Dimension: packet.DimensionOverworld, Position: protocol.ChunkPos{1, 1},
		SubChunkLimit: protocol.Option[int32](24), RawPayload: []byte{0x01, 0x02},
	})
	next[*packet.LevelChunk](t, client)
	srv.WritePacket(&packet.SubChunk{
		Dimension: packet.DimensionOverworld, Position: protocol.SubChunkPos{1, 4, 1},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(rawSub)}},
	})
	next[*packet.SubChunk](t, client)

	extractFrames := func(pk *packet.PrimitiveShapes) []mgl32.Vec3 {
		var out []mgl32.Vec3
		for _, sh := range pk.Shapes {
			if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && strings.HasPrefix(ts.Text, "┏") {
				out = append(out, faceMiddle(sh))
			}
		}
		return out
	}

	assertFacesOnBlock := func(label string, frames []mgl32.Vec3, center mgl32.Vec3, wantCount int) {
		t.Helper()
		if len(frames) != wantCount {
			t.Fatalf("%s faces = %v, want %d faces on %v", label, frames, wantCount, center)
		}
		for _, f := range frames {
			if d := f.Sub(center).Len(); d < 0.49 || d > 0.51 {
				t.Fatalf("%s face %v not on %v (dist=%v)", label, f, center, d)
			}
		}
	}

	// .xray search diamond_ore frames only the diamond ore (no spawner, no barrel).
	act(t, client, ".xray search diamond_ore")
	assertFacesOnBlock("search diamond_ore", extractFrames(next[*packet.PrimitiveShapes](t, client)), mgl32.Vec3{18.5, 66.5, 18.5}, 3)

	// .xray search spawner switches to framing only the spawner directly below player (1 top +Y face).
	act(t, client, ".xray search spawner")
	assertFacesOnBlock("search spawner", extractFrames(next[*packet.PrimitiveShapes](t, client)), mgl32.Vec3{20.5, 66.5, 20.5}, 1)

	// .xray search (no arg) returns to normal outlines (diamond 3 + spawner 1 + barrel 3 -> 7 faces).
	act(t, client, ".xray search")
	frames := extractFrames(next[*packet.PrimitiveShapes](t, client))
	if len(frames) != 7 {
		t.Fatalf(".xray search reset added %d faces (%v), want 7 (3 diamond + 1 spawner + 3 barrel)", len(frames), frames)
	}

	// .xray search diamond_ore followed by .xray outline also returns to normal.
	act(t, client, ".xray search diamond_ore")
	_ = next[*packet.PrimitiveShapes](t, client)
	act(t, client, ".xray outline")
	frames = extractFrames(next[*packet.PrimitiveShapes](t, client))
	if len(frames) != 7 {
		t.Fatalf(".xray outline reset added %d faces (%v), want 7", len(frames), frames)
	}
}

// Sand and gravel land with a packet of their own. The world copy must take it as a block change (here: X-ray
// frames the ore that lands), while the game still gets the original packet.
func TestFallingBlocksUpdateTheWorldCopy(t *testing.T) {
	client, srv := join(t, minecraft.GameData{UseBlockNetworkIDHashes: true, PlayerPosition: mgl32.Vec3{18, 66, 18}})
	sub := func() *packet.SubChunk {
		return &packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{1, 4, 1},
			SubChunkEntries: []protocol.SubChunkEntry{{
				Result: protocol.SubChunkResultSuccessAllAir,
			}},
		}
	}
	srv.WritePacket(sub())
	next[*packet.SubChunk](t, client)
	act(t, client, ".xray on")
	next[*packet.Text](t, client)

	at := protocol.BlockPos{18, 66, 18}
	fall := func(id uint32, transition uint64) *packet.UpdateBlockSynced {
		srv.WritePacket(&packet.UpdateBlockSynced{Position: at, NewBlockRuntimeID: id, EntityUniqueID: 7, TransitionType: transition})
		return next[*packet.UpdateBlockSynced](t, client)
	}
	if got := fall(diamond, packet.EntityToBlockTransition); got.Position != at || got.NewBlockRuntimeID != diamond || got.EntityUniqueID != 7 || got.TransitionType != packet.EntityToBlockTransition {
		t.Fatalf("the game got %+v, want the packet unchanged", got)
	}
	framed := func() (added, removed int) {
		for _, sh := range next[*packet.PrimitiveShapes](t, client).Shapes {
			if _, ok := sh.Type.Value(); ok {
				added++
			} else {
				removed++
			}
		}
		return added, removed
	}
	if added, _ := framed(); added == 0 {
		t.Fatal("the block that landed is not in the world copy")
	}
	fall(xray.Hash("minecraft:air", nil), packet.BlockToEntityTransition)
	if _, removed := framed(); removed == 0 {
		t.Fatal("the block that fell away is still in the world copy")
	}

	fall(diamond, packet.EntityToBlockTransition)
	framed()
	srv.WritePacket(&packet.UpdateBlockSynced{Position: at, NewBlockRuntimeID: stone, Layer: 1}) // the water layer is not the block
	next[*packet.UpdateBlockSynced](t, client)
	act(t, client, ".xray off")
	if _, removed := framed(); removed == 0 {
		t.Fatal("a change in the water layer replaced the block")
	}
}
