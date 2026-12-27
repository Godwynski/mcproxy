package mcstructure

// Cell is one wanted block of a plan made in the game: a shape, a copy, a repair. Air clears the
// cell; a cell that is not listed is left alone.
type Cell struct {
	Pos    Pos
	Name   string
	States map[string]any
}

// ShapeKinds lists the shapes ShapeCells knows, in the order the player sees them.
var ShapeKinds = []string{"line", "wall", "floor", "box", "circle", "cylinder", "sphere", "dome", "pyramid", "stairs", "roof"}

// Shape is a shape between two points the player picked.
type Shape struct {
	Kind string
	A, B Pos
	// Hollow leaves the inside out (box, cylinder, sphere, dome, pyramid) or keeps only the rim (floor, circle).
	Hollow bool
	// Thickness of a hollow shape's shell, 1 when zero.
	Thickness int
}

// MixPart is one block of a mix and how much of it there is.
type MixPart struct {
	Name   string         `json:"name"`
	States map[string]any `json:"states,omitempty"`
	Weight int            `json:"weight"`
}

// Mix picks the block for place p by weight. The same seed and place give the same block, so a preview
// matches the build. It is the zero MixPart when no part has a weight above zero.
func Mix(parts []MixPart, seed uint64, p Pos) MixPart {
	return pickPart(parts, roll(seed, p)*float64(totalWeight(parts)))
}

// Gradient spreads the parts from height low (the first part) to high (the last), each as tall as its
// weight, with a ragged border between two of them.
func Gradient(parts []MixPart, low, high int32, seed uint64, p Pos) MixPart {
	total, n := float64(totalWeight(parts)), 0
	for _, part := range parts {
		if part.Weight > 0 {
			n++
		}
	}
	low, high = min(low, high), max(low, high)
	at := (float64(p.Y) - float64(low) + 0.5) / (float64(high) - float64(low) + 1) * total
	at += (roll(seed, p) - 0.5) * 0.7 * total / float64(max(n, 1))
	return pickPart(parts, min(max(at, 0), total-0.5))
}

func totalWeight(parts []MixPart) (total int) {
	for _, part := range parts {
		total += max(part.Weight, 0)
	}
	return total
}

// pickPart is the part that holds point at of the weights laid end to end.
func pickPart(parts []MixPart, at float64) MixPart {
	for _, part := range parts {
		if part.Weight > 0 {
			if at < float64(part.Weight) {
				return part
			}
			at -= float64(part.Weight)
		}
	}
	return MixPart{}
}

// roll is a number from 0 up to 1 that depends only on the seed and the place (splitmix64).
func roll(seed uint64, p Pos) float64 {
	h := seed
	for _, v := range [...]int32{p.X, p.Y, p.Z} {
		h += uint64(uint32(v)) + 0x9e3779b97f4a7c15
		h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
		h = (h ^ h>>27) * 0x94d049bb133111eb
		h ^= h >> 31
	}
	return float64(h>>11) / (1 << 53)
}
