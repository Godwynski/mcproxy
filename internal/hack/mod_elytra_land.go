package hack

import (
	"math"
	"slices"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
)

// The land below a flight, and choosing and reaching a place to land on.

// flightColumn is the top of a column of the world, as far as it is known.
type flightColumn struct {
	top    int32
	known  bool
	tower  bool // the pilot's own
	bad    bool // water and other ground not to land on
	deadly bool // the void, lava, fire
	until  int  // when to look again
}

// column looks up the top of a column. Land that is not loaded yet is looked up again after a second.
func (pl *elytraPilot) column(w *World, x, z int32) flightColumn {
	key := [2]int32{x, z}
	if c, ok := pl.columns[key]; ok && (c.known || pl.total < c.until) {
		return c
	}
	c := flightColumn{until: pl.total + 20, tower: pl.tower != nil && key == *pl.tower}
	sky := pl.skyBase(w, x>>4, z>>4)
	empty := !sky.unloaded // all of it is known to be air: the void
	for y := sky.y; y >= -64 && !sky.unloaded; y-- {
		name, ok := w.Block(x, y, z)
		if !ok {
			empty = false
			continue
		}
		class := miner.Classify(name)
		if class == miner.Air || class == miner.Passable && !burns(name) {
			y = sameBelow(w, x, y, z)
			continue
		}
		c.top, c.known, empty = y+1, true, false
		c.deadly = class == miner.Lava || burns(name)
		c.bad = c.deadly || class == miner.Water || badLanding(name)
		break
	}
	if empty {
		c.top, c.known, c.bad, c.deadly = pilotOverVoid, true, true, true
	}
	if pl.columns == nil || len(pl.columns) > 20000 {
		pl.columns, pl.sky = map[[2]int32]flightColumn{}, nil
	}
	pl.columns[key] = c
	return c
}

// flightSky is what is known of a chunk before looking at its columns.
type flightSky struct {
	y        int32 // only air above
	unloaded bool  // nothing of it is known
	until    int   // when to look again, 0 for never
}

// skyBase is the height from which to look for land in a chunk. Choosing where to land takes thousands of
// columns at once, which would hold up the player's input block by block.
func (pl *elytraPilot) skyBase(w *World, cx, cz int32) flightSky {
	key, s := [2]int32{cx, cz}, flightSky{y: 319}
	if w.BlockIDsSub == nil {
		return s
	}
	if s, ok := pl.sky[key]; ok && (s.until == 0 || pl.total < s.until) {
		return s
	}
	for ; s.y > -49; s.y -= 16 {
		ids, ok := w.BlockIDsSub(w.Self.Dimension, cx, s.y>>4, cz)
		if !ok {
			s.until, s.unloaded = pl.total+20, s.y == 319
			for y := s.y; y >= -64 && s.unloaded; y -= 16 {
				_, known := w.Block(cx<<4, y, cz<<4)
				s.unloaded = !known
			}
			break
		}
		if name, _ := w.Block(cx<<4, s.y, cz<<4); miner.Classify(name) != miner.Air || slices.ContainsFunc(ids[:], func(id uint32) bool { return id != ids[0] }) {
			break
		}
	}
	if pl.sky == nil {
		pl.sky = map[[2]int32]flightSky{}
	}
	pl.sky[key] = s
	return s
}

// sameBelow is the lowest cell of the run of one block down from y, as far as its sub-chunk shows.
func sameBelow(w *World, x, y, z int32) int32 {
	if w.BlockIDsSub == nil {
		return y
	}
	ids, ok := w.BlockIDsSub(w.Self.Dimension, x>>4, y>>4, z>>4)
	if !ok {
		return y
	}
	col := (x&15)<<8 | (z&15)<<4
	for y&15 > 0 && ids[col|(y-1)&15] == ids[col|y&15] {
		y--
	}
	return y
}

func burns(name string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "fire", "soul_fire", "campfire", "soul_campfire", "magma":
		return true
	}
	return false
}

func badLanding(name string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "cactus", "sweet_berry_bush", "powder_snow", "pointed_dripstone":
		return true
	}
	return false
}

// landTop is the highest known land within r blocks of a place.
func (pl *elytraPilot) landTop(w *World, x, z float32, r int32) (top float32, known bool) {
	return pl.landWith(w, x, z, r, true)
}

func (pl *elytraPilot) landWith(w *World, x, z float32, r int32, tower bool) (top float32, known bool) {
	cx, cz := int32(floorF(x)), int32(floorF(z))
	for dx := -r; dx <= r; dx++ {
		for dz := -r; dz <= r; dz++ {
			c := pl.column(w, cx+dx, cz+dz)
			if c.known && (!known || float32(c.top) > top) && (tower || !c.tower) {
				top, known = float32(c.top), true
			}
		}
	}
	return top, known
}

// highest is the highest known land on the straight way from here. Where none is known it takes the sea.
func (pl *elytraPilot) highest(w *World, yaw, reach float32) float32 {
	at := pl.pup.body.feet
	top, known := float32(0), false
	for d := float32(0); d <= reach; d += 8 {
		if h, ok := pl.landWith(w, at[0], at[2], 1, false); ok && (!known || h > top) { // one goes round a tower
			top, known = h, true
		}
		at = at.Add(lookVector(yaw, 0).Mul(8))
	}
	if !known {
		return pilotOverVoid
	}
	return top
}

// beginLanding picks the ground to land on: the nearest dry, level place around the destination, else
// water. It reports false, and flies on, when there is only the void or lava, or nothing is loaded yet.
func (pl *elytraPilot) beginLanding(ctx Ctx, w *World) bool {
	f := pl.pup.body.feet
	want := mgl32.Vec2{pl.x, pl.z}
	if pl.free || pl.down || pl.phase == pilotLand {
		want = mgl32.Vec2{f[0] + pl.pup.body.vel[0]*pilotBrake, f[2] + pl.pup.body.vel[2]*pilotBrake}
	}
	cx, cz := int32(floorF(want[0])), int32(floorF(want[1]))
	for _, try := range [...]struct {
		reach int32
		ok    func(x, z int32) bool
	}{ // it touches down up to 4 blocks off
		{pilotSpotRange / 2, func(x, z int32) bool { return pl.goodGround(w, x, z, 4) && pl.openAround(w, x, z, 2) }},
		{pilotSpotRange, func(x, z int32) bool { return pl.goodGround(w, x, z, 4) && pl.openAround(w, x, z, 1) }},
		{2 * pilotSpotRange, func(x, z int32) bool { return pl.goodGround(w, x, z, 1) && pl.openAround(w, x, z, 1) }},
		{pilotSpotRange, func(x, z int32) bool { return pl.goodGround(w, x, z, 1) }},
		{pilotSpotRange, func(x, z int32) bool { c := pl.column(w, x, z); return c.known && !c.deadly }},
	} {
		best := float32(math.MaxFloat32)
		for dx := -try.reach; dx <= try.reach; dx++ {
			for dz := -try.reach; dz <= try.reach; dz++ {
				if d := float32(dx*dx + dz*dz); d < best && float32(pl.column(w, cx+dx, cz+dz).top) < f[1] && try.ok(cx+dx, cz+dz) {
					best, pl.spot = d, mgl32.Vec2{float32(cx+dx) + 0.5, float32(cz+dz) + 0.5}
				}
			}
		}
		if best < math.MaxFloat32 {
			pl.setPhase(pilotLand)
			return true
		}
	}
	if pl.phase == pilotLand { // goes on down where it is
		return false
	}
	if pl.arrived == 0 {
		pl.arrived = pl.total
	}
	if !pl.column(w, cx, cz).known && pl.total-pl.arrived < pilotLoadTicks {
		return false
	}
	pl.arrived = 0
	if !pl.free || pl.down {
		_ = ctx.Say("Elytra: there is no ground to land on here. Flying where you look; press Land again over land.")
	}
	pl.free, pl.down = true, false
	pl.hold = max(f[1], pl.hold)
	return false
}

// goodGround reports land that is known and dry for room blocks around, level next to it and without
// walls further out.
func (pl *elytraPilot) goodGround(w *World, x, z, room int32) bool {
	mid := pl.column(w, x, z)
	if !mid.known || mid.bad {
		return false
	}
	for dx := -room; dx <= room; dx++ {
		for dz := -room; dz <= room; dz++ {
			step := max(abs32(dx), abs32(dz))
			if c := pl.column(w, x+dx, z+dz); !c.known || c.bad || abs32(c.top-mid.top) > step {
				return false
			}
		}
	}
	return true
}

// openAround reports that there is neither a wall nor a cliff around the circle down to a place.
func (pl *elytraPilot) openAround(w *World, x, z, per int32) bool {
	mid := pl.column(w, x, z)
	for r := int32(6); r <= pilotCircle; r += 3 {
		for i := -r; i <= r; i++ {
			for _, at := range [4][2]int32{{i, -r}, {i, r}, {-r, i}, {r, i}} {
				if c := pl.column(w, x+at[0], z+at[1]); c.known && abs32(c.top-mid.top)*per > r {
					return false
				}
			}
		}
	}
	return true
}

// spiral flies a tight circle down onto the spot, and levels out above the ground so that touching down
// does no harm. It turns less while it heads for where the circle should be, which moves the circle there.
func (pl *elytraPilot) spiral(w *World, b puppetBody) (look, yaw float32) {
	const turn = 8 // degrees per input
	way := bearingYaw(b.vel[0], b.vel[2])
	centre := b.feet.Add(lookVector(way+90, 0).Mul(pl.speed() / (turn * math.Pi / 180)))
	to := pl.spot.Sub(mgl32.Vec2{centre[0], centre[2]})
	slower := min(12, 2*to.Len()) * float32(math.Cos(float64(signedYawDiff(bearingYaw(to[0], to[1]), way))*math.Pi/180))
	land, known := pl.landTop(w, b.feet[0], b.feet[2], 3)
	if up := float32(pl.column(w, int32(floorF(pl.spot[0])), int32(floorF(pl.spot[1]))).top); up < b.feet[1] {
		land = max(land, up)
	}
	switch {
	case pl.speed() > 0.9 && b.vel[1] > -0.9:
		look = -10 // too fast yet: brake in the circle first
	case known && b.feet[1]-land <= pilotLevelOut:
		look = 0
	case known && b.feet[1]-land > 60:
		look = 60 // 28 blocks/s down
	case known && b.feet[1]-land < 40 && to.Len() > 5:
		look = 15 // not over the spot yet: go down slower
	default:
		look = pilotSpiral
	}
	return look, pl.yaw + turn - slower
}
