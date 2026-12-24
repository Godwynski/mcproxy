package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// throwRig is a player at eye height above y 64 looking along +X with one item in hand, in a world made of blocks.
type throwRig struct {
	t      *testing.T
	w      *World
	ctx    *fakeCtx
	m      *Trajectory
	mgr    *Manager
	tick   uint64
	client map[uint64]protocol.PrimitiveShape // what the game shows
}

func newThrowRig(t *testing.T, held string, blocks map[protocol.BlockPos]string) *throwRig {
	t.Helper()
	w := NewWorld(minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1, PlayerPosition: mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{{Name: "minecraft:" + held, RuntimeID: 1}, {Name: "minecraft:stone", RuntimeID: 2}}})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if name, ok := blocks[protocol.BlockPos{x, y, z}]; ok {
			return name, name != ""
		}
		if y < 64 {
			return "minecraft:stone", true
		}
		return "minecraft:air", true
	}
	w.Inventory[0], w.Inventory[1] = item(1, 1), item(2, 1)
	r := &throwRig{t: t, w: w, ctx: &fakeCtx{}, m: NewTrajectory(), client: map[uint64]protocol.PrimitiveShape{}}
	r.mgr = NewManager(r.ctx, w, "", []Module{r.m})
	if _, err := r.mgr.Command(".t trajectory on"); err != nil {
		t.Fatal(err)
	}
	return r
}

// look sends one input and applies what the client is told to draw. It returns how many shapes were sent.
func (r *throwRig) look(pitch float32, flags ...int) int {
	r.t.Helper()
	r.tick++
	in := authInput(r.w.Self.Pos, r.tick, flags...)
	in.Yaw, in.Pitch = -90, pitch
	r.mgr.HandleClient(in)
	r.ctx.mu.Lock()
	sent := r.ctx.toClient
	r.ctx.toClient = nil
	r.ctx.mu.Unlock()
	shapes := tracersCollectShapes(r.t, sent)
	for _, s := range shapes {
		if _, gone := s.ExtraShapeData.(*protocol.LastShape); gone {
			delete(r.client, s.NetworkID)
		} else {
			r.client[s.NetworkID] = s
		}
	}
	return len(shapes)
}

func (r *throwRig) mark() (at mgl32.Vec3, text string, ok bool) {
	s, ok := r.client[trajectoryMarkID]
	if !ok {
		return at, "", false
	}
	at, _ = s.Location.Value()
	if l, has := r.client[trajectoryLabelID]; has {
		text = l.ExtraShapeData.(*protocol.TextShape).Text
	}
	return at, text, true
}

// The numbers are where BDS 1.26.70 really had each projectile, relative to the eyes (cmd/probebench -only throws).
func TestTrajectoryFliesLikeTheServersProjectiles(t *testing.T) {
	for _, c := range []struct {
		item   string
		pitch  float32
		ticks  int
		x, y   float32
		within float32 // tridents and arrows leave with a random spread
	}{
		{"ender_pearl", 0, 11, 16.50, -1.37, 0.02},
		{"ender_pearl", -30, 21, 27.28, 10.50, 0.02},
		{"snowball", -30, 22, 25.77, 8.29, 0.02},
		{"egg", -30, 22, 25.77, 8.39, 0.02},
		{"splash_potion", 0, 12, 5.34, -1.25, 0.02},
		{"splash_potion", -30, 18, 5.61, -1.17, 0.02},
		{"splash_potion", -60, 22, 3.39, -1.49, 0.02},
		{"splash_potion", 30, 6, 2.85, -1.38, 0.02},
		{"lingering_potion", -30, 18, 5.61, -1.17, 0.02},
		{"experience_bottle", -30, 18, 5.61, -1.17, 0.02},
		{"trident", -30, 8, 26.9, 12.8, 0.4},
		{"bow", -30, 11, 27.1, 13.1, 0.4},
	} {
		w := testWorld()
		w.BlockAt = func(int32, int32, int32) (string, bool) { return "minecraft:air", true }
		eye := mgl32.Vec3{100, 100, 100}
		f := projectiles[c.item].fly(w, eye, -90, c.pitch, nil)
		if len(f.points) <= c.ticks {
			t.Errorf("%s at %v: only %d points", c.item, c.pitch, len(f.points))
			continue
		}
		if d := f.points[c.ticks].Sub(eye).Sub(mgl32.Vec3{c.x, c.y, 0}); d.Len() > c.within {
			t.Errorf("%s at %v after %d ticks: %v off the server's %.2f, %.2f", c.item, c.pitch, c.ticks, d, c.x, c.y)
		}
	}
}

func TestTrajectorySlowsInWaterLikeTheServer(t *testing.T) {
	w := testWorld()
	w.BlockAt = func(x, _, _ int32) (string, bool) {
		if x >= 4 {
			return "minecraft:water", true
		}
		return "minecraft:air", true
	}
	eye := mgl32.Vec3{0.5, 101.62, 0.5}
	f := projectiles["snowball"].fly(w, eye, -90, 5, nil)
	if got := f.points[8].Sub(eye); got.Sub(mgl32.Vec3{6.40, -1.11, 0}).Len() > 0.1 { // the current in the test pool pushed it back 0.06
		t.Fatalf("after 8 ticks at %v, the server had it at 6.40, -1.11", got)
	}
}

func TestTrajectoryBowPowerFollowsTheDraw(t *testing.T) {
	for ticks, speed := range map[uint64]float32{5: 0.55, 10: 1.25, 20: 3, 40: 3} {
		if got := 3 * bowPower(ticks); mgl32.Abs(got-speed) > 0.02 {
			t.Errorf("%d ticks: speed %.2f, the server gave %.2f", ticks, got, speed)
		}
	}
	r := newThrowRig(t, "bow", nil)
	r.look(-10)
	full, _, _ := r.mark()
	r.mgr.HandleClient(&packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir}})
	for range 8 {
		r.look(-10)
	}
	half, _, _ := r.mark()
	for range 20 {
		r.look(-10)
	}
	drawn, _, _ := r.mark()
	if half[0] > full[0]/2 || drawn != full {
		t.Fatalf("not drawn lands at %v, half drawn at %v, drawn at %v", full, half, drawn)
	}
	r.mgr.HandleClient(&packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir}})
	r.look(-10)
	r.mgr.HandleClient(&packet.InventoryTransaction{TransactionData: &protocol.ReleaseItemTransactionData{}})
	r.look(-11)
	r.look(-10)
	if again, _, _ := r.mark(); again != full {
		t.Fatalf("after the shot it lands at %v, want the full shot %v again", again, full)
	}
}

func TestTrajectoryMarksTheFaceItHits(t *testing.T) {
	r := newThrowRig(t, "ender_pearl", nil)
	r.look(0)
	at, text, ok := r.mark()
	if !ok || mgl32.Abs(at[1]-64.02) > 0.001 || at[0] < 16 || at[0] > 19 {
		t.Fatalf("mark at %v (%v), want on the floor about 17 ahead", at, ok)
	}
	if text != "17 m" && text != "18 m" {
		t.Errorf("label %q", text)
	}
	if n := len(r.client); n < 5 {
		t.Errorf("%d shapes, want a line per tick", n)
	}

	wall := map[protocol.BlockPos]string{{6, 65, 0}: "minecraft:stone"}
	r = newThrowRig(t, "ender_pearl", wall)
	r.look(0)
	at, _, _ = r.mark()
	bound := r.client[trajectoryMarkID].ExtraShapeData.(*protocol.BoxShape).BoxBound
	if mgl32.Abs(at[0]-5.98) > 0.001 || bound[0] > 0.1 || bound[1] < 0.5 {
		t.Fatalf("mark at %v sized %v, want flat on the wall at x 6", at, bound)
	}

	slab := map[protocol.BlockPos]string{}
	for x := range int32(40) {
		slab[protocol.BlockPos{x, 64, 0}] = "minecraft:oak_slab"
		slab[protocol.BlockPos{x, 65, 0}] = "minecraft:short_grass"
	}
	r = newThrowRig(t, "ender_pearl", slab)
	r.look(0)
	if at, _, _ = r.mark(); mgl32.Abs(at[1]-64.52) > 0.001 {
		t.Fatalf("mark at %v, want through the grass onto the half slab", at)
	}
}

func TestTrajectoryNamesTheCreatureInTheWay(t *testing.T) {
	r := newThrowRig(t, "snowball", nil)
	spawnMob(r.w, 9, "minecraft:zombie", mgl32.Vec3{8.5, 64, 0.5})
	r.look(0)
	_, text, ok := r.mark()
	if col, _ := r.client[trajectoryMarkID].Colour.Value(); !ok || col != trajectoryColorEntity || !strings.HasPrefix(strings.ToLower(text), "zombie, ") {
		t.Fatalf("mark %v colour %v text %q, want the zombie in red", ok, col, text)
	}
	spawnMob(r.w, 9, "minecraft:zombie", mgl32.Vec3{8.5, 64, 6.5}) // it walks off while the player holds still
	for range trajectoryRefresh {
		r.look(0)
	}
	if col, _ := r.client[trajectoryMarkID].Colour.Value(); col != trajectoryColorBlock {
		t.Fatalf("colour %v after the zombie left, want the floor", col)
	}
}

func TestTrajectoryWarnsOfLavaAndStopsAtTheUnknown(t *testing.T) {
	lava := map[protocol.BlockPos]string{}
	unknown := map[protocol.BlockPos]string{}
	for x := range int32(40) {
		lava[protocol.BlockPos{x, 64, 0}] = "minecraft:lava"
		for y := range int32(10) {
			if x >= 8 {
				unknown[protocol.BlockPos{x, 60 + y, 0}] = ""
			}
		}
	}
	r := newThrowRig(t, "ender_pearl", lava)
	r.look(0)
	if _, text, _ := r.mark(); !strings.HasPrefix(text, "lava, ") {
		t.Errorf("label %q, want a lava warning", text)
	}
	r = newThrowRig(t, "ender_pearl", unknown)
	r.look(0)
	if _, _, ok := r.mark(); ok || len(r.client) == 0 {
		t.Errorf("mark %v with %d shapes, want lines up to the unloaded chunk and no landing", ok, len(r.client))
	}
}

func TestTrajectoryShowsOnlyForThrowablesAndCleansUp(t *testing.T) {
	r := newThrowRig(t, "ender_pearl", nil)
	if r.look(0) == 0 || len(r.client) == 0 {
		t.Fatal("nothing drawn for a pearl")
	}
	if n := r.look(0); n != 0 {
		t.Errorf("%d shapes sent again although nothing moved", n)
	}
	level, _, _ := r.mark()
	r.look(0, packet.InputFlagSneaking)
	if sneak, _, _ := r.mark(); sneak[0] >= level[0] {
		t.Errorf("sneaking lands at %v, want short of %v", sneak, level)
	}
	r.w.Self.HeldSlot = 1
	if r.look(0); len(r.client) != 0 {
		t.Fatalf("%d shapes left with a stone in hand", len(r.client))
	}
	r.w.Self.HeldSlot = 0
	r.look(0)
	if _, err := r.mgr.Command(".t trajectory off"); err != nil {
		t.Fatal(err)
	}
	if r.look(0); len(r.client) != 0 {
		t.Fatalf("%d shapes left after switching it off", len(r.client))
	}

	bow := newThrowRig(t, "bow", nil)
	if bow.look(0); len(bow.client) == 0 {
		t.Fatal("nothing drawn for a bow")
	}
	bow.m.weapons.Value = false
	if bow.look(1); len(bow.client) != 0 {
		t.Error("a bow still draws with weapons switched off")
	}
	riptide := newThrowRig(t, "trident", nil)
	riptide.w.Inventory[0].Stack.NBTData = map[string]any{"ench": []any{map[string]any{"id": enchantRiptide, "lvl": int16(3)}}}
	if riptide.look(0); len(riptide.client) != 0 {
		t.Error("a riptide trident is not thrown")
	}
}

func TestTrajectoryKeepsLongPathsShort(t *testing.T) {
	r := newThrowRig(t, "wind_charge", nil) // no gravity: flies until its time is up
	r.look(-45)
	if n := len(r.client); n == 0 || n > trajectoryMaxLines {
		t.Fatalf("%d shapes, want at most %d", n, trajectoryMaxLines)
	}
}
