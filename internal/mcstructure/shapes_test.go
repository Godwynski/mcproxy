package mcstructure

import (
	"reflect"
	"testing"
	"time"
)

func shape(t *testing.T, s Shape) map[Pos]bool {
	t.Helper()
	cells, err := ShapeCells(s)
	if err != nil {
		t.Fatalf("%+v: %v", s, err)
	}
	set := map[Pos]bool{}
	for i, p := range cells {
		if set[p] {
			t.Fatalf("%+v: %v twice", s, p)
		}
		set[p] = true
		if q := cells[max(i-1, 0)]; i > 0 && !(q.Y < p.Y || q.Y == p.Y && (q.Z < p.Z || q.Z == p.Z && q.X < p.X)) {
			t.Fatalf("%+v: not sorted at %v, %v", s, q, p)
		}
	}
	return set
}

func TestShapeSizes(t *testing.T) {
	a := Pos{10, 64, -5}
	at := func(x, y, z int32) Pos { return Pos{a.X + x, a.Y + y, a.Z + z} }
	for _, tc := range []struct {
		kind   string
		b      Pos
		hollow bool
		want   int
	}{
		{"line", at(4, 2, 0), false, 5},
		{"line", a, false, 1},
		{"wall", at(4, 2, 1), false, 15},
		{"wall", at(1, 2, -4), false, 15},
		{"floor", at(4, 9, 4), false, 25},
		{"floor", at(4, 0, 4), true, 16},
		{"box", at(2, 2, 2), false, 27},
		{"box", at(2, 2, 2), true, 26},
		{"box", at(-2, -2, -2), true, 26},
		{"circle", at(2, 7, 0), false, 21},
		{"circle", at(2, 0, 0), true, 12},
		{"cylinder", at(2, 2, 0), true, 36},
		{"sphere", a, false, 1},
		{"pyramid", at(4, 0, 2), false, 25 + 9 + 1},
		{"pyramid", at(-4, 0, -4), true, 16 + 8 + 1},
		{"stairs", at(3, 0, 1), false, 8},
		{"roof", at(3, 0, 2), false, 12},
	} {
		if got := shape(t, Shape{Kind: tc.kind, A: a, B: tc.b, Hollow: tc.hollow}); len(got) != tc.want {
			t.Errorf("%s to %v hollow %v: %d cells, want %d", tc.kind, tc.b, tc.hollow, len(got), tc.want)
		}
	}
	for _, kind := range ShapeKinds {
		shape(t, Shape{Kind: kind, A: a, B: at(5, 3, 4), Hollow: true, Thickness: 2})
	}
}

// Round shapes are the same in every direction, and nothing gets from their inside to their outside
// through a face of a block.
func TestRoundShapesAreSymmetricAndClosed(t *testing.T) {
	for r := int32(2); r <= 9; r++ {
		for _, kind := range []string{"circle", "cylinder", "sphere", "dome"} {
			for thick := 1; thick <= 2; thick++ {
				s := Shape{Kind: kind, B: Pos{X: r}, Hollow: true, Thickness: thick}
				if kind == "cylinder" {
					s.B.Y = 3
				}
				shell := shape(t, s)
				for p := range shell {
					if !shell[Pos{-p.X, p.Y, p.Z}] || !shell[Pos{p.X, p.Y, -p.Z}] || !shell[Pos{p.Z, p.Y, p.X}] ||
						kind == "sphere" && !shell[Pos{p.X, -p.Y, p.Z}] {
						t.Fatalf("%s r %d: %v is not mirrored", kind, r, p)
					}
				}
				s.Hollow = false
				solid := shape(t, s)
				flat := kind == "circle" || kind == "cylinder"
				for p := range solid {
					for face, d := range faceSteps {
						if flat && face < 2 || kind == "dome" && face == 0 {
							continue
						}
						if !solid[Pos{p.X + d.X, p.Y + d.Y, p.Z + d.Z}] && !shell[p] {
							t.Fatalf("%s r %d: hole at %v", kind, r, p)
						}
					}
				}
				if thick == 1 && len(shell) >= len(solid) && r > 2 {
					t.Fatalf("%s r %d: nothing left out", kind, r)
				}
			}
		}
	}
}

func TestShapeLimits(t *testing.T) {
	for name, s := range map[string]Shape{
		"long line":     {Kind: "line", B: Pos{X: 256}},
		"long stairs":   {Kind: "stairs", B: Pos{X: 300}},
		"wide circle":   {Kind: "circle", B: Pos{X: 128}},
		"tall cylinder": {Kind: "cylinder", B: Pos{X: 2, Y: 256}},
		"huge sphere":   {Kind: "sphere", B: Pos{X: 127}},
		"huge box":      {Kind: "box", B: Pos{255, 255, 255}},
		"far apart":     {Kind: "box", A: Pos{X: -2_000_000_000}, B: Pos{X: 2_000_000_000}},
		"no kind":       {Kind: "blob"},
	} {
		if cells, err := ShapeCells(s); err == nil || cells != nil {
			t.Errorf("%s: %d cells, %v", name, len(cells), err)
		}
	}
	if got := shape(t, Shape{Kind: "floor", B: Pos{X: 255, Z: 255}, Hollow: true}); len(got) != 4*255 {
		t.Errorf("256 a side: %d", len(got))
	}
	if got := shape(t, Shape{Kind: "box", B: Pos{X: 99, Y: 99, Z: 9}}); len(got) != maxCells {
		t.Errorf("exactly the limit: %d", len(got))
	}
	if _, err := ShapeCells(Shape{Kind: "box", B: Pos{X: 99, Y: 99, Z: 10}}); err != errTooMany {
		t.Errorf("over the limit: %v", err)
	}
}

// The game waits while a shape is worked out: a tick is 50 ms.
func TestThinShapesAreQuick(t *testing.T) {
	for _, s := range []Shape{{Kind: "line", B: Pos{255, 255, 255}}, {Kind: "stairs", B: Pos{X: 255, Z: 255}}, {Kind: "roof", B: Pos{X: 250, Z: 255}}} {
		start := time.Now()
		got := shape(t, s)
		if took := time.Since(start); took > 150*time.Millisecond { // shape itself takes some
			t.Errorf("%s of %d cells took %v", s.Kind, len(got), took)
		}
	}
	if got := shape(t, Shape{Kind: "line", A: Pos{3, 9, 0}, B: Pos{0, 0, 1}}); len(got) != 10 || !got[Pos{3, 9, 0}] || !got[Pos{0, 0, 1}] {
		t.Errorf("a steep line: %v", got)
	}
}

func TestShapeStairsClimbWithTheShape(t *testing.T) {
	stairs := "minecraft:oak_stairs"
	dir := func(s Shape, p Pos) any { return ShapeStates(s, p, stairs)["weirdo_direction"] }
	for b, want := range map[Pos]int32{{X: 3}: 0, {X: -3}: 1, {Z: 3}: 2, {Z: -3}: 3} {
		s := Shape{Kind: "stairs", B: b}
		if got := dir(s, Pos{}); got != want {
			t.Errorf("stairs to %v: %v, want %d", b, got, want)
		}
		states := ShapeStates(s, Pos{}, stairs)
		if _, _, ok := VanillaState(HashBlockState(stairs, states)); !ok {
			t.Errorf("%v is not a state of the game", states)
		}
	}
	roof := Shape{Kind: "roof", B: Pos{X: 6, Z: 3}}
	if a, b := dir(roof, Pos{}), dir(roof, Pos{Z: 3}); a != int32(2) || b != int32(3) {
		t.Errorf("roof along x: %v %v", a, b)
	}
	roof = Shape{Kind: "roof", A: Pos{X: 3}, B: Pos{Z: 6}} // picked from the far side
	if a, b := dir(roof, Pos{}), dir(roof, Pos{X: 3}); a != int32(0) || b != int32(1) {
		t.Errorf("roof along z: %v %v", a, b)
	}
	if ShapeStates(roof, Pos{}, "minecraft:stone") != nil || ShapeStates(Shape{Kind: "box"}, Pos{}, stairs) != nil {
		t.Error("only stairs in stairs and roofs get a direction")
	}
}

func TestMixAndGradient(t *testing.T) {
	parts := []MixPart{{Name: "a", Weight: 3}, {Name: "none", Weight: 0}, {Name: "b", Weight: 1}}
	count := map[string]int{}
	for x := int32(0); x < 4000; x++ {
		p := Pos{X: x, Y: 5}
		got := Mix(parts, 7, p)
		if !reflect.DeepEqual(got, Mix(parts, 7, p)) {
			t.Fatal("the same place gave another block")
		}
		count[got.Name]++
	}
	if count["none"] != 0 || count["a"] < 2800 || count["a"] > 3200 || count["a"]+count["b"] != 4000 {
		t.Errorf("mix %v", count)
	}
	other := false
	for x := int32(0); !other && x < 100; x++ {
		other = Mix(parts, 8, Pos{X: x}).Name != Mix(parts, 7, Pos{X: x}).Name
	}
	if !other {
		t.Error("the seed changes nothing")
	}
	if Mix(nil, 1, Pos{}).Name != "" || Gradient(parts[1:2], 0, 9, 1, Pos{}).Name != "" {
		t.Error("nothing to pick from")
	}
	two := []MixPart{{Name: "low", Weight: 1}, {Name: "high", Weight: 1}}
	mixed := map[string]bool{}
	for x := int32(0); x < 500; x++ {
		for y, want := range map[int32]string{-50: "low", 0: "low", 19: "high", 90: "high"} {
			if got := Gradient(two, 0, 19, 3, Pos{X: x, Y: y}).Name; got != want {
				t.Fatalf("height %d: %s", y, got)
			}
		}
		mixed[Gradient(two, 19, 0, 3, Pos{X: x, Y: 10}).Name] = true
	}
	if len(mixed) != 2 {
		t.Errorf("no soft border: %v", mixed)
	}
}
