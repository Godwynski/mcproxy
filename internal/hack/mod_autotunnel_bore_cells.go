package hack

import (
	"math"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
)

// The cells of each slice of the bore: inside, floor, walls, ceiling and corners.

var boreDirs8 = [8]struct {
	dir   miner.Pos
	label string
	yaw   float64
}{
	{miner.Pos{X: 0, Z: 1}, "south", 0},
	{miner.Pos{X: -1, Z: 1}, "sw", 45},
	{miner.Pos{X: -1, Z: 0}, "west", 90},
	{miner.Pos{X: -1, Z: -1}, "nw", 135},
	{miner.Pos{X: 0, Z: -1}, "north", 180},
	{miner.Pos{X: 1, Z: -1}, "ne", 225},
	{miner.Pos{X: 1, Z: 0}, "east", 270},
	{miner.Pos{X: 1, Z: 1}, "se", 315},
}

func boreDirLabel(dir miner.Pos) string {
	for _, d := range boreDirs8 {
		if d.dir == dir {
			return d.label
		}
	}
	return dirLabel(dir.X, dir.Z)
}

// boreResolveDir resolves a bore direction name ("facing", "facing8", "follow", cardinals, diagonals)
// using yaw (degrees, Bedrock convention) when dynamic.
func boreResolveDir(direction string, yaw float32) miner.Pos {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "north":
		return miner.Pos{X: 0, Z: -1}
	case "south":
		return miner.Pos{X: 0, Z: 1}
	case "east":
		return miner.Pos{X: 1, Z: 0}
	case "west":
		return miner.Pos{X: -1, Z: 0}
	case "ne":
		return miner.Pos{X: 1, Z: -1}
	case "nw":
		return miner.Pos{X: -1, Z: -1}
	case "se":
		return miner.Pos{X: 1, Z: 1}
	case "sw":
		return miner.Pos{X: -1, Z: 1}
	case "facing8", "follow":
		return boreYawDir8(float64(yaw))
	default: // "facing"
		dx, dz := cardinalForward(yaw)
		return miner.Pos{X: dx, Z: dz}
	}
}

func boreYawDir8(yawDeg float64) miner.Pos {
	y := math.Mod(yawDeg, 360)
	if y < 0 {
		y += 360
	}
	idx := int(math.Floor((y+22.5)/45.0)) % 8
	return boreDirs8[idx].dir
}

// boreFollowDir8 returns the 8-way direction from horizontal velocity (if speed > 0.04) else yaw,
// applying +/-10 deg angular hysteresis around the 22.5 deg sector boundaries so prev does not flicker.
func boreFollowDir8(prev miner.Pos, vel mgl32.Vec2, yaw float32) miner.Pos {
	angle := float64(yaw)
	if vel.Len() > boreFollowMinVel {
		angle = math.Atan2(float64(-vel.X()), float64(vel.Y())) * 180 / math.Pi
	}
	for _, d := range boreDirs8 {
		if d.dir == prev {
			diff := math.Abs(float64(signedYawDiff(float32(angle), float32(d.yaw))))
			if diff <= 22.5+boreFollowHystDeg {
				return prev
			}
			break
		}
	}
	return boreYawDir8(angle)
}

// --- Cardinal & Diagonal (u, v) Geometry Helpers ---

func boreIsDiag(dir miner.Pos) bool {
	return abs32(dir.X) == 1 && abs32(dir.Z) == 1
}

func boreSlopeStep(slope string) int32 {
	switch strings.ToLower(strings.TrimSpace(slope)) {
	case "up":
		return 1
	case "down":
		return -1
	default:
		return 0
	}
}

func boreEffectiveHeight(cfg boreConfig) int {
	if boreSlopeStep(cfg.Slope) != 0 {
		return max(4, cfg.Height)
	}
	return cfg.Height
}

func boreSliceOrigin(origin miner.Pos, df int, slope int32) miner.Pos {
	origin.Y += int32(df) * slope
	return origin
}

func boreSliceCenter(origin, dir miner.Pos, df int) miner.Pos {
	return miner.Pos{
		X: origin.X + int32(df)*dir.X,
		Y: origin.Y,
		Z: origin.Z + int32(df)*dir.Z,
	}
}

func boreProjectSlice(origin, dir, pos miner.Pos) int {
	if boreIsDiag(dir) {
		u := int((pos.X-origin.X)*dir.X + (pos.Z-origin.Z)*dir.Z)
		return u >> 1
	}
	return int((pos.X-origin.X)*dir.X + (pos.Z-origin.Z)*dir.Z)
}

func boreDiagXZ(origin, dir miner.Pos, u, v int) (int32, int32) {
	// Inverse of u = (x-ox)*dx + (z-oz)*dz, v = (x-ox)*(-dz) + (z-oz)*dx (u+v always even).
	dx, dz := int(dir.X), int(dir.Z)
	x := int(origin.X) + (u*dx-v*dz)/2
	z := int(origin.Z) + (u*dz+v*dx)/2
	return int32(x), int32(z)
}

func boreLatOffsets(width int) []int {
	latMin := -(width - 1) / 2
	latMax := width / 2
	out := make([]int, 0, width)
	for abs := 0; abs <= width; abs++ {
		if abs == 0 {
			if 0 >= latMin && 0 <= latMax {
				out = append(out, 0)
			}
			continue
		}
		if -abs >= latMin && -abs <= latMax {
			out = append(out, -abs)
		}
		if abs >= latMin && abs <= latMax {
			out = append(out, abs)
		}
	}
	return out
}

func boreDiagMaxV(width int) int {
	return max(1, width-1)
}

func boreDiagVOffsetsCenterFirst(u, maxV int) []int {
	var out []int
	for abs := 0; abs <= maxV; abs++ {
		if abs == 0 {
			if (u+0)&1 == 0 {
				out = append(out, 0)
			}
			continue
		}
		if (u+(-abs))&1 == 0 {
			out = append(out, -abs)
		}
		if (u+abs)&1 == 0 {
			out = append(out, abs)
		}
	}
	return out
}

func boreInteriorCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	return boreInteriorOrder(origin, dir, df, width, height, true)
}

func boreInteriorCellsBottomUp(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	return boreInteriorOrder(origin, dir, df, width, height, false)
}

func boreInteriorOrder(origin, dir miner.Pos, df, width, height int, topDown bool) []miner.Pos {
	yStart, yEnd, yStep := 0, height, 1
	if topDown {
		yStart, yEnd, yStep = height-1, -1, -1
	}
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		lats := boreLatOffsets(width)
		for dy := yStart; dy != yEnd; dy += yStep {
			for _, l := range lats {
				out = append(out, miner.Pos{
					X: c.X + int32(l)*lat.X,
					Y: origin.Y + int32(dy),
					Z: c.Z + int32(l)*lat.Z,
				})
			}
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for dy := yStart; dy != yEnd; dy += yStep {
		for du := 0; du < 2; du++ {
			u := 2*df + du
			for _, v := range boreDiagVOffsetsCenterFirst(u, maxV) {
				x, z := boreDiagXZ(origin, dir, u, v)
				out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
			}
		}
	}
	return out
}

func boreFloorCells(origin, dir miner.Pos, df, width int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		for _, l := range boreLatOffsets(width) {
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y - 1,
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for du := 0; du < 2; du++ {
		u := 2*df + du
		for _, v := range boreDiagVOffsetsCenterFirst(u, maxV) {
			x, z := boreDiagXZ(origin, dir, u, v)
			out = append(out, miner.Pos{X: x, Y: origin.Y - 1, Z: z})
		}
	}
	return out
}

func boreWallCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		latMin := -(width - 1) / 2
		latMax := width / 2
		for dy := 0; dy < height; dy++ {
			for _, l := range [2]int{latMin - 1, latMax + 1} {
				out = append(out, miner.Pos{
					X: c.X + int32(l)*lat.X,
					Y: origin.Y + int32(dy),
					Z: c.Z + int32(l)*lat.Z,
				})
			}
		}
		return out
	}
	wallV := boreDiagMaxV(width) + 1
	for dy := 0; dy < height; dy++ {
		for du := 0; du < 2; du++ {
			u := 2*df + du
			for _, v := range [2]int{-wallV, wallV} {
				if (u+v)&1 != 0 {
					continue
				}
				x, z := boreDiagXZ(origin, dir, u, v)
				out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
			}
		}
	}
	return out
}

func boreCeilingCells(origin, dir miner.Pos, df, width, height int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		// Outer-to-inner so open-air ceilings build inward from top corners/walls.
		lats := boreLatOffsets(width)
		for i := len(lats) - 1; i >= 0; i-- {
			l := lats[i]
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y + int32(height),
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	maxV := boreDiagMaxV(width)
	for du := 0; du < 2; du++ {
		u := 2*df + du
		vs := boreDiagVOffsetsCenterFirst(u, maxV)
		for i := len(vs) - 1; i >= 0; i-- {
			x, z := boreDiagXZ(origin, dir, u, vs[i])
			out = append(out, miner.Pos{X: x, Y: origin.Y + int32(height), Z: z})
		}
	}
	return out
}

func boreCornerCells(origin, dir miner.Pos, df, width, dy int) []miner.Pos {
	var out []miner.Pos
	if !boreIsDiag(dir) {
		c := boreSliceCenter(origin, dir, df)
		lat := miner.Pos{X: -dir.Z, Z: dir.X}
		latMin := -(width - 1) / 2
		latMax := width / 2
		for _, l := range [2]int{latMin - 1, latMax + 1} {
			out = append(out, miner.Pos{
				X: c.X + int32(l)*lat.X,
				Y: origin.Y + int32(dy),
				Z: c.Z + int32(l)*lat.Z,
			})
		}
		return out
	}
	wallV := boreDiagMaxV(width) + 1
	for du := 0; du < 2; du++ {
		u := 2*df + du
		for _, v := range [2]int{-wallV, wallV} {
			if (u+v)&1 != 0 {
				continue
			}
			x, z := boreDiagXZ(origin, dir, u, v)
			out = append(out, miner.Pos{X: x, Y: origin.Y + int32(dy), Z: z})
		}
	}
	return out
}

func boreShellCells(origin, dir miner.Pos, df, width, height int, floor, walls, ceiling, corners bool) []miner.Pos {
	var out []miner.Pos
	if floor {
		out = append(out, boreFloorCells(origin, dir, df, width)...)
	}
	if corners {
		out = append(out, boreCornerCells(origin, dir, df, width, -1)...)
	}
	if walls {
		out = append(out, boreWallCells(origin, dir, df, width, height)...)
	}
	if corners {
		out = append(out, boreCornerCells(origin, dir, df, width, height)...)
	}
	if ceiling {
		out = append(out, boreCeilingCells(origin, dir, df, width, height)...)
	}
	return out
}

// --- Placement, Replaceability & Filler Selection ---
