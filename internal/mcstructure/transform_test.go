package mcstructure

import (
	"math"
	"math/bits"
	"strings"
	"testing"
)

// Turning a build by a quarter must turn every block with it: the side it hangs on, and the way the
// player has to look to place it.
func TestTurnedBlocksArePlacedTurned(t *testing.T) {
	faceTurned := map[int32]int32{-1: -1, 0: 0, 1: 1, 2: 5, 5: 3, 3: 4, 4: 2} // north, east, south, west
	faceMirrored := map[int32]int32{-1: -1, 0: 0, 1: 1, 2: 2, 3: 3, 4: 5, 5: 4}
	wrong := map[string]bool{}
	for full, all := range vanillaByName() {
		base := full[len("minecraft:"):]
		for _, states := range all {
			_, rail := states["rail_direction"]
			vine, _ := stateInt(states["vine_direction_bits"])
			lichen, _ := stateInt(states["multi_face_direction_bits"])
			if rail || bits.OnesCount32(uint32(vine)) > 1 || bits.OnesCount32(uint32(lichen)) > 1 ||
				stateBool(states, "upper_block_bit") || stateBool(states, "head_piece_bit") {
				continue // they have no single side, or are not placed themselves
			}
			circle := 360.0
			if lever, ok := states["lever_direction"].(string); ok && strings.Contains(lever, "_") {
				circle = 180 // on a floor or ceiling only the axis counts
			}
			face := requiredSupportFace(base, states)
			aims, yaw, pitch := desiredAim(base, states)
			check := func(kind string, rot int, mir string, faces map[int32]int32, wantYaw float32) {
				turned := transformStates(full, states, rot, mir)
				if _, _, known := VanillaState(HashBlockState(full, turned)); !known {
					t.Errorf("%s: %s %v becomes %v, which does not exist", kind, base, states, turned)
				}
				gotFace := requiredSupportFace(base, turned)
				gotAims, gotYaw, gotPitch := desiredAim(base, turned)
				off := math.Abs(math.Remainder(float64(gotYaw-wantYaw), circle))
				if (gotFace != faces[face] || gotAims != aims || aims && pitch == 0 && off > 0.1 || gotPitch != pitch) && !wrong[kind+base] {
					wrong[kind+base] = true
					t.Errorf("%s: %s %v becomes %v: face %d -> %d, yaw %v -> %v", kind, base, states, turned, face, gotFace, yaw, gotYaw)
				}
			}
			check("turned", 90, "none", faceTurned, yaw+90)
			check("mirrored", 0, "x", faceMirrored, -yaw)
		}
	}
}
