package mcstructure

import "math/bits"

// ExplicitAir reports whether the import recorded a specific air block at this transformed cell.
// A structure void leaves the corresponding world cell outside the plan.
func (s *Structure) ExplicitAir(local Pos, rotation int, mirror string) bool {
	if len(s.air) == 0 {
		return false
	}
	x, z := local.X, local.Z
	switch rotation {
	case 90:
		x, z = z, s.Size[2]-1-x
	case 180:
		x, z = s.Size[0]-1-x, s.Size[2]-1-z
	case 270:
		x, z = s.Size[0]-1-z, x
	}
	if mirror == "x" {
		x = s.Size[0] - 1 - x
	} else if mirror == "z" {
		z = s.Size[2] - 1 - z
	}
	if x < 0 || x >= s.Size[0] || local.Y < 0 || local.Y >= s.Size[1] || z < 0 || z >= s.Size[2] {
		return false
	}
	index := (x*s.Size[1]+local.Y)*s.Size[2] + z
	return s.air[index/64]&(uint64(1)<<(index%64)) != 0
}

// HasAir reports whether the plan clears any cell.
func (s *Structure) HasAir() bool {
	for _, word := range s.air {
		if word != 0 {
			return true
		}
	}
	return false
}

// ForEachAir visits authored air coordinates in source order until visit returns false.
func (s *Structure) ForEachAir(visit func(Pos) bool) {
	ySize, zSize := s.Size[1], s.Size[2]
	for i, word := range s.air {
		for word != 0 {
			k := bits.TrailingZeros64(word)
			word &^= uint64(1) << k
			idx := int32(i*64 + k)
			if !visit(Pos{X: idx / (ySize * zSize), Y: idx / zSize % ySize, Z: idx % zSize}) {
				return
			}
		}
	}
}
