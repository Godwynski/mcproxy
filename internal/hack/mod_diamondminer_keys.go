package hack

import "mcproxy/internal/miner"

// Key movement: Bedrock keyboard WASD moves relative to the camera (W forward, A left, S back,
// D right; live 2026-11-26 at yaw 0: W=+Z, A=+X, S=-Z, D=-X). With the camera parked on a cardinal,
// every world direction is one key, so the miner never has to turn to walk.

// keyCombos are the camera-relative directions (degrees added to the camera yaw) of each key set.
var keyCombos = []struct {
	keys   string
	offset float32
}{
	{"W", 0}, {"DW", 45}, {"D", 90}, {"DS", 135}, {"S", 180}, {"AS", -135}, {"A", -90}, {"AW", -45},
}

const (
	keyCentreEnter = 0.15 // start sliding toward the corridor centre line at this lateral offset
	keyCentreExit  = 0.06 // ...and stop once this close
)

func (m *DiamondMiner) keyMode() bool {
	return m.moveMode != nil && (m.moveMode.Value == "keys" || m.moveMode.Value == "packet" && m.sv.keysFallback)
}

// holdCamera parks the camera on the nearest cardinal for the whole run.
func (m *DiamondMiner) holdCamera() {
	if !m.camSet {
		m.camYaw, m.camSet = snapCardinalYaw(m.inputYaw), true
	}
	m.yaw.aim(m.camYaw, 0)
}

// moveKeys picks the key set that walks toward the current step. On a turn the player is usually
// off the new corridor's centre line, so it walks 45° toward the centre until close enough (Bedrock
// slides along the wall into the opening). Step-ups add J (jump).
func (m *DiamondMiner) moveKeys() string {
	if !m.hasMoveStep {
		return "W"
	}
	step := m.moveStep
	want := cardinalYaw(step.Dir.X, step.Dir.Z)
	if off := keyLateralOffset(m.inputFeet.X(), m.inputFeet.Z(), step); step.Dir != m.lastDir || m.centring || yawAngleDiff(m.inputYaw, snapCardinalYaw(m.inputYaw)) > 10 {
		a := off
		if a < 0 {
			a = -a
		}
		switch {
		case a >= keyCentreEnter:
			m.centring = true
		case a <= keyCentreExit:
			m.centring = false
		}
		if m.centring {
			// Positive offset = right of the centre line (looking along Dir): steer left, i.e. -45°.
			if off > 0 {
				want -= 45
			} else {
				want += 45
			}
		}
	}
	keys := keysForWorldYaw(m.inputYaw, want)
	if step.Kind == miner.Up {
		keys += "J"
	}
	return keys
}

// keysForWorldYaw returns the key set whose movement direction is closest to the world yaw `want`
// given the camera yaw.
func keysForWorldYaw(camYaw, want float32) string {
	best, bestErr := "W", float32(999)
	for _, c := range keyCombos {
		if e := yawAngleDiff(camYaw+c.offset, want); e < bestErr {
			best, bestErr = c.keys, e
		}
	}
	return best
}

// keyLateralOffset is how far the feet are from the centre line of the step's corridor, positive to
// the right when looking along step.Dir. Bedrock right of +Z (yaw 0) is -X.
func keyLateralOffset(x, z float32, step miner.Step) float32 {
	cx, cz := float32(step.Feet.X)+0.5, float32(step.Feet.Z)+0.5
	switch {
	case step.Dir.Z > 0: // facing +Z, right = -X
		return cx - x
	case step.Dir.Z < 0: // facing -Z, right = +X
		return x - cx
	case step.Dir.X > 0: // facing +X, right = +Z
		return z - cz
	default: // facing -X, right = -Z
		return cz - z
	}
}
