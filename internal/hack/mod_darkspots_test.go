package hack

import (
	"math"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// darkWorld is blocks by position; a sub-chunk is loaded when its key is in loaded.
type darkWorld struct {
	subs map[[3]int32]*[4096]uint32
	rev  uint64
}

func (d *darkWorld) sub(_, sx, sy, sz int32) (*[4096]uint32, bool) {
	ids, ok := d.subs[[3]int32{sx, sy, sz}]
	return ids, ok
}

func (d *darkWorld) set(x, y, z int32, id uint32) {
	key := [3]int32{x >> 4, y >> 4, z >> 4}
	next := *d.subs[key] // snapshots are immutable: a search may still be reading the old one
	next[(x&15)<<8|(z&15)<<4|y&15] = id
	d.subs[key] = &next
	d.rev++
}

func (d *darkWorld) box(x0, y0, z0, x1, y1, z1 int32, id uint32) {
	for x := x0; x <= x1; x++ {
		for y := y0; y <= y1; y++ {
			for z := z0; z <= z1; z++ {
				d.set(x, y, z, id)
			}
		}
	}
}

var (
	darkStone = xray.Hash("minecraft:stone", nil)
	darkEmpty = xray.Hash("minecraft:air", nil)
)

func darkState(t testing.TB, name string, want map[string]any) uint32 {
	t.Helper()
next:
	for id, s := range xray.VanillaBlockStates() {
		if s.Name != "minecraft:"+name {
			continue
		}
		for k, v := range want {
			if s.Properties[k] != v {
				continue next
			}
		}
		return id
	}
	t.Fatalf("no state of %s with %v", name, want)
	return 0
}

// solidWorld is stone from sub-chunk y0 up to y1 and air above it, four chunks each way.
func solidWorld(y0, y1, top int32) *darkWorld {
	stone, air := new([4096]uint32), new([4096]uint32)
	for i := range stone {
		stone[i], air[i] = darkStone, darkEmpty
	}
	d := &darkWorld{subs: map[[3]int32]*[4096]uint32{}}
	for x := int32(-4); x < 4; x++ {
		for z := int32(-4); z < 4; z++ {
			for y := y0; y <= top; y++ {
				if y <= y1 {
					d.subs[[3]int32{x, y, z}] = stone
				} else {
					d.subs[[3]int32{x, y, z}] = air
				}
			}
		}
	}
	return d
}

// darkRoomWorld is a closed 9 by 9 room, 3 high, deep in stone: floor at Y 9, air from Y 10 to 12.
func darkRoomWorld() *darkWorld {
	d := solidWorld(-2, 19, 19)
	d.box(-4, 10, -4, 4, 12, 4, darkEmpty)
	return d
}

func darkFind(d *darkWorld, dim int32) map[[3]int32]bool {
	out := map[[3]int32]bool{}
	for _, s := range findDarkSpots(d.sub, darkQuery{eye: mgl32.Vec3{0.5, 11.6, 0.5}, dim: dim, radius: 16, limit: 10000, some: true}) {
		out[[3]int32{s.x, s.y, s.z}] = s.some
	}
	return out
}

func TestDarkSpotsBlockLightFollowsTheTorch(t *testing.T) {
	d := darkRoomWorld()
	if got := darkFind(d, 0); len(got) != 81 || got[[3]int32{0, 9, 0}] {
		t.Fatalf("an unlit room has %d spots (want all 81, any time)", len(got))
	}
	d.set(-4, 10, -4, darkState(t, "torch", nil)) // 14 here, and 1 less for each step: 0 at the far corner is 16 steps off
	got := darkFind(d, 0)
	for x := int32(-4); x <= 4; x++ {
		for z := int32(-4); z <= 4; z++ {
			_, dark := got[[3]int32{x, 9, z}]
			if want := (x+4)+(z+4) >= 14; dark != want {
				t.Errorf("floor at %d, %d: dark = %v, want %v", x, z, dark, want)
			}
		}
	}
	// A wall across the room keeps the light on its own side; one of glass does not.
	d.box(0, 10, -4, 0, 12, 4, darkStone)
	if got := darkFind(d, 0); len(got) != 4*9 {
		t.Errorf("behind a stone wall %d spots, want 36", len(got))
	}
	d.box(0, 10, -4, 0, 12, 4, darkState(t, "glass", nil))
	if got := darkFind(d, 0); len(got) != 6 {
		t.Errorf("behind glass %d spots, want 6", len(got))
	}
}

func TestDarkSpotsKnowsEveryLightFromTheBlockData(t *testing.T) {
	for _, tc := range []struct {
		block string
		state map[string]any
		light uint8
	}{
		{"glowstone", nil, 15}, {"soul_torch", nil, 10}, {"lava", nil, 15}, {"magma", nil, 3}, {"verdant_froglight", nil, 15},
		{"glow_lichen", nil, 7}, {"lit_redstone_lamp", nil, 15}, {"redstone_lamp", nil, 0}, {"stone", nil, 0},
		{"campfire", map[string]any{"extinguished": uint8(0)}, 15}, {"campfire", map[string]any{"extinguished": uint8(1)}, 0},
		{"respawn_anchor", map[string]any{"respawn_anchor_charge": int32(0)}, 0}, {"respawn_anchor", map[string]any{"respawn_anchor_charge": int32(4)}, 15},
		{"white_candle", map[string]any{"candles": int32(3), "lit": uint8(1)}, 12},
	} {
		if got := darkCells()[darkState(t, tc.block, tc.state)].emit(); got != tc.light {
			t.Errorf("%s %v gives light %d, want %d", tc.block, tc.state, got, tc.light)
		}
	}
	if n := len(darkCells()); n < 20000 {
		t.Fatalf("only %d block states known", n)
	}
}

func TestDarkSpotsNeedsAFloorAndTwoFreeBlocks(t *testing.T) {
	middle := [3]int32{0, 9, 0}
	for _, tc := range []struct {
		name  string
		y     int32
		block string
		state map[string]any
		dark  bool
	}{
		{"leaves below", 9, "oak_leaves", nil, false},
		{"glass below", 9, "glass", nil, false},
		{"tinted glass below", 9, "tinted_glass", nil, false},
		{"bottom slab below", 9, "smooth_stone_slab", map[string]any{"minecraft:vertical_half": "bottom"}, false},
		{"top slab below", 9, "smooth_stone_slab", map[string]any{"minecraft:vertical_half": "top"}, true},
		{"stairs below", 9, "stone_stairs", map[string]any{"upside_down_bit": uint8(0)}, false},
		{"upside-down stairs below", 9, "stone_stairs", map[string]any{"upside_down_bit": uint8(1)}, false},
		{"wool below", 9, "white_wool", nil, true},
		{"water below", 9, "water", nil, false},
		{"a carpet on it", 10, "white_carpet", nil, false},
		{"a button on it", 10, "stone_button", nil, false},
		{"a rail on it", 10, "rail", nil, false},
		{"water on it", 10, "water", nil, false},
		{"a block at the head", 11, "stone", nil, false},
		{"a vine at the head", 11, "vine", nil, true},
	} {
		d := darkRoomWorld()
		d.set(0, tc.y, 0, darkState(t, tc.block, tc.state))
		if _, dark := darkFind(d, 0)[middle]; dark != tc.dark {
			t.Errorf("%s: marked = %v, want %v", tc.name, dark, tc.dark)
		}
	}
	// A block the game data does not know is never a floor, and never lights anything.
	d := darkRoomWorld()
	d.set(0, 9, 0, 0xDEADBEEF)
	if got := darkFind(d, 0); len(got) != 80 {
		t.Errorf("unknown block: %d spots, want the other 80", len(got))
	}
}

func TestDarkSpotsUnderTheSkyAreForTheNight(t *testing.T) {
	d := solidWorld(-1, 0, 19) // ground at Y 15, open sky
	eye := mgl32.Vec3{0.5, 17.6, 0.5}
	q := darkQuery{eye: eye, radius: 8, limit: 10000, some: true}
	got := findDarkSpots(d.sub, q)
	if len(got) == 0 {
		t.Fatal("open ground at night is dark")
	}
	for _, s := range got {
		if !s.some {
			t.Fatalf("%+v sees the sky, so it is dark only at night", s)
		}
	}
	q.some = false
	if got := findDarkSpots(d.sub, q); len(got) != 0 {
		t.Fatalf("yellow spots off, still %d", len(got))
	}

	// A roof far above the box, wide enough that no side light comes in: dark all day.
	for x := int32(-4); x < 4; x++ {
		for z := int32(-4); z < 4; z++ {
			d.subs[[3]int32{x, 12, z}] = d.subs[[3]int32{0, 0, 0}]
		}
	}
	if got := findDarkSpots(d.sub, q); len(got) == 0 {
		t.Fatal("under a roof 180 blocks up the ground is dark all day")
	}
	// One hole in it: sky light 15 below, 8 at seven steps, 7 at eight.
	hole := *d.subs[[3]int32{0, 0, 0}]
	for y := range 16 {
		hole[y] = darkEmpty
	}
	d.subs[[3]int32{0, 12, 0}] = &hole
	q.some, q.radius = true, 12
	some := map[[3]int32]bool{}
	for _, s := range findDarkSpots(d.sub, q) {
		some[[3]int32{s.x, s.y, s.z}] = s.some
	}
	if !some[[3]int32{0, 15, 0}] || !some[[3]int32{7, 15, 0}] || some[[3]int32{8, 15, 0}] {
		t.Fatalf("below the hole %v, 7 off %v, 8 off %v; want night, night, any time", some[[3]int32{0, 15, 0}], some[[3]int32{7, 15, 0}], some[[3]int32{8, 15, 0}])
	}
}

func TestDarkSpotsNetherAndEndRules(t *testing.T) {
	d := darkRoomWorld()
	d.set(-4, 10, -4, darkState(t, "torch", nil))
	d.set(4, 9, 4, darkState(t, "nether_wart_block", nil))
	got := darkFind(d, 1)
	for _, tc := range []struct {
		x, z         int32
		marked, some bool
	}{
		{-4, -2, false, false}, // light 12
		{-4, -1, true, true},   // 11: zombified piglins only
		{-4, 2, true, true},    // 8
		{-4, 3, true, false},   // 7: skeletons too
		{4, 4, false, false},   // nether wart block
	} {
		some, marked := got[[3]int32{tc.x, 9, tc.z}]
		if marked != tc.marked || some != tc.some {
			t.Errorf("Nether floor at %d, %d: marked %v, some %v; want %v, %v", tc.x, tc.z, marked, some, tc.marked, tc.some)
		}
	}
	if got := darkFind(d, 2); len(got) != 0 {
		t.Errorf("light does not matter in the End, yet %d spots", len(got))
	}
}

func TestDarkSpotsNearestFirstCappedAndOnlyLoadedCells(t *testing.T) {
	d := darkRoomWorld()
	q := darkQuery{eye: mgl32.Vec3{0.5, 11.6, 0.5}, radius: 16, limit: 9, some: true}
	got := findDarkSpots(d.sub, q)
	if len(got) != 9 || got[0] != (darkSpot{x: 0, y: 9, z: 0}) {
		t.Fatalf("got %+v, want the 9 nearest, the one below first", got)
	}
	for _, s := range got {
		if s.x < -1 || s.x > 1 || s.z < -1 || s.z > 1 {
			t.Errorf("%+v is not one of the nearest", s)
		}
	}
	delete(d.subs, [3]int32{-1, 0, 0}) // the quarter with x < 0, z >= 0 is no longer loaded
	for p := range darkFind(d, 0) {
		if p[0] < 0 && p[2] >= 0 {
			t.Errorf("%v is not loaded", p)
		}
	}
	d.subs = nil
	if got := findDarkSpots(d.sub, q); len(got) != 0 {
		t.Errorf("nothing loaded, yet %d spots", len(got))
	}
}

// darkTicks runs a second and a half of ticks, waiting for the search between them.
func darkTicks(t *testing.T, m *DarkSpots, ctx Ctx, w *World) {
	t.Helper()
	for i := 0; i < 30; i++ {
		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		for wait := 0; m.results != nil && len(m.results) == 0 && wait < 5000; wait++ {
			time.Sleep(time.Millisecond)
		}
	}
}

func TestDarkSpotsModuleDrawsUpdatesAndCleansUp(t *testing.T) {
	d := darkRoomWorld()
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0.5, 11.6, 0.5}
	w.BlockIDsSub = func(dim, x, y, z int32) (*[4096]uint32, bool) { return d.sub(dim, x, y, z) }
	w.ChunkRevision = func() uint64 { return d.rev }
	m, ctx := NewDarkSpots(), &fakeCtx{}
	if m.Enabled() || m.ID() != "darkspots" || m.Category() != CatRender {
		t.Fatalf("want a Render module that starts off, got %q %q on=%v", m.ID(), m.Category(), m.Enabled())
	}
	drawn := map[uint64]protocol.PrimitiveShape{}
	step := func() (added, removed int) {
		t.Helper()
		ctx.toClient = nil
		darkTicks(t, m, ctx, w)
		for _, s := range blockespCollectShapes(t, ctx.toClient) {
			if _, gone := s.ExtraShapeData.(*protocol.LastShape); gone {
				removed++
				delete(drawn, s.NetworkID)
			} else {
				added++
				drawn[s.NetworkID] = s
			}
		}
		return
	}
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if added, _ := step(); added != 80 || len(drawn) != 80 {
		t.Fatalf("drew %d marks, %d ids; want the default cap of 80", added, len(drawn))
	}
	if added, removed := step(); added+removed != 0 {
		t.Fatalf("nothing changed, yet %d added and %d removed", added, removed)
	}
	d.set(-4, 10, -4, darkState(t, "torch", nil))
	if _, removed := step(); removed == 0 || len(drawn) != 6 {
		t.Fatalf("after a torch %d marks are left, want 6", len(drawn))
	}
	if err := m.walls.Set("true"); err != nil {
		t.Fatal(err)
	}
	if added, _ := step(); added != 6 || len(drawn) != 6 {
		t.Fatalf("switching to see-through redrew %d of %d, want the same 6", added, len(drawn))
	}
	for _, s := range drawn {
		if txt, ok := s.ExtraShapeData.(*protocol.TextShape); !ok || txt.DepthTest {
			t.Fatalf("%+v does not show through walls", s.ExtraShapeData)
		}
	}
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if off := blockespCollectShapes(t, ctx.toClient); len(off) != 6 || len(m.drawn) != 0 {
		t.Fatalf("switching off removed %d shapes, want 6", len(off))
	}
}

func TestDarkSpotsThrowsAwayASearchFromAnotherDimension(t *testing.T) {
	d := darkRoomWorld()
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0.5, 11.6, 0.5}
	started, release := make(chan struct{}, 100000), make(chan struct{})
	w.BlockIDsSub = func(dim, x, y, z int32) (*[4096]uint32, bool) {
		started <- struct{}{}
		<-release
		return d.sub(dim, x, y, z)
	}
	m, ctx := NewDarkSpots(), &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	<-started
	old := m.results
	m.OnServerPacket(ctx, w, &packet.ChangeDimension{Dimension: packet.DimensionEnd})
	w.Self.Dimension = packet.DimensionEnd
	close(release)
	if len(<-old) == 0 {
		t.Fatal("the old search should have found something, or this test proves nothing")
	}
	darkTicks(t, m, ctx, w)
	if shapes := blockespCollectShapes(t, ctx.toClient); len(shapes) != 0 {
		t.Fatalf("%d marks of the Overworld drawn in the End", len(shapes))
	}
	darkTicks(t, m, ctx, w)
	if said := ctx.saidCopy(); len(said) != 1 || !strings.Contains(said[0], "endermen") {
		t.Fatalf("said %q, want one line on why nothing is marked", said)
	}
}

func TestDarkSpotsWithoutBlocksDoesNothing(t *testing.T) {
	m, ctx := NewDarkSpots(), &fakeCtx{}
	for range 50 {
		if err := m.OnTick(ctx, testWorld()); err != nil {
			t.Fatal(err)
		}
	}
	if len(ctx.toClient)+len(ctx.said) != 0 {
		t.Fatalf("sent %d packets, said %q", len(ctx.toClient), ctx.said)
	}
}

// Rolling hills over caves, with a torch here and there.
func darkTerrain() *darkWorld {
	d := solidWorld(-4, 4, 19)
	torch := xray.Hash("minecraft:torch", map[string]any{"torch_facing_direction": "top"})
	for key := range d.subs {
		if key[1] > 5 {
			continue
		}
		sub := new([4096]uint32)
		for i := range sub {
			x, z, y := key[0]<<4+int32(i>>8), key[2]<<4+int32(i>>4&15), key[1]<<4+int32(i&15)
			ground := 70 + 6*math.Sin(float64(x)/9)*math.Cos(float64(z)/11)
			cave := math.Sin(float64(x)/7)+math.Sin(float64(y)/5)+math.Sin(float64(z)/6) > 1.1
			switch {
			case float64(y) > ground:
				sub[i] = darkEmpty
			case cave && x%13 == 0 && z%11 == 0:
				sub[i] = torch
			case cave:
				sub[i] = darkEmpty
			default:
				sub[i] = darkStone
			}
		}
		d.subs[key] = sub
	}
	return d
}

func BenchmarkDarkSpots(b *testing.B) {
	d := darkTerrain()
	darkCells()
	for _, bc := range []struct {
		name   string
		y      float32
		radius int32
	}{{"surface16", 72, 16}, {"surface24", 72, 24}, {"cave24", 30, 24}} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if len(findDarkSpots(d.sub, darkQuery{eye: mgl32.Vec3{0, bc.y, 0}, radius: bc.radius, limit: 300, some: true})) == 0 {
					b.Fatal("no spots")
				}
			}
		})
	}
}
