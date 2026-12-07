package miner

import (
	"reflect"
	"testing"
)

func TestOreIndex(t *testing.T) {
	var idx OreIndex
	a, b, c, d := Pos{1, 0, 0}, Pos{2, 1, 1}, Pos{3, 2, 2}, Pos{0, 0, 4}
	for _, p := range []Pos{d, c, a, b, b} {
		idx.Add(p)
	}
	if got := idx.Nearest(Pos{}, 2, 4, nil); !reflect.DeepEqual(got, []Pos{a, b}) {
		t.Fatalf("nearest = %v", got)
	}
	if got := idx.Nearest(Pos{}, 8, 4, func(p Pos) bool { return p == b }); !reflect.DeepEqual(got, []Pos{a, d}) {
		t.Fatalf("filtered nearest = %v", got)
	}
	if got := idx.Nearest(Pos{}, 0, 4, nil); len(got) != 0 {
		t.Fatalf("zero limit returned %v", got)
	}
	if got := idx.Veins(); !reflect.DeepEqual(got, [][]Pos{{d}, {a, b, c}}) {
		t.Fatalf("veins = %v", got)
	}
	idx.Remove(b)
	idx.Remove(b)
	if got := idx.Veins(); !reflect.DeepEqual(got, [][]Pos{{d}, {a}, {c}}) {
		t.Fatalf("veins after removing bridge = %v", got)
	}
	if got := idx.Nearest(b, 10, 0, nil); len(got) != 0 {
		t.Fatalf("removed ore still indexed: %v", got)
	}
}

func TestBreadcrumbs(t *testing.T) {
	var crumbs Breadcrumbs
	if got := crumbs.ReversePath(); len(got) != 0 {
		t.Fatalf("empty breadcrumb path = %v", got)
	}
	for i := int32(0); i < 4098; i++ {
		p := Pos{X: i}
		crumbs.Push(p)
		crumbs.Push(p)
	}
	got := crumbs.ReversePath()
	if len(got) != 4096 {
		t.Fatalf("retained %d breadcrumbs, want 4096", len(got))
	}
	for i, p := range got {
		if p != (Pos{X: 4097 - int32(i)}) {
			t.Fatalf("reverse path[%d] = %v", i, p)
		}
	}
	got[0] = Pos{}
	if crumbs.ReversePath()[0].X != 4097 {
		t.Fatal("reverse path exposes mutable breadcrumb storage")
	}
}

func TestOreIndexLenAndMaxY(t *testing.T) {
	var idx OreIndex
	if _, ok := idx.MaxY(nil); ok || idx.Len() != 0 {
		t.Fatalf("empty index: MaxY ok=%v len=%d", ok, idx.Len())
	}
	low, high := Pos{X: 1, Y: -5}, Pos{X: 2, Y: 7}
	idx.Add(low)
	idx.Add(high)
	idx.Add(high) // duplicate add keeps one cell
	if idx.Len() != 2 {
		t.Fatalf("Len = %d, want 2", idx.Len())
	}
	if y, ok := idx.MaxY(nil); !ok || y != 7 {
		t.Fatalf("MaxY = %d,%v, want 7", y, ok)
	}
	if y, ok := idx.MaxY(func(p Pos) bool { return p == high }); !ok || y != -5 {
		t.Fatalf("MaxY skipping the top = %d,%v, want -5", y, ok)
	}
	if _, ok := idx.MaxY(func(Pos) bool { return true }); ok {
		t.Fatal("MaxY with everything skipped reported a cell")
	}
}
