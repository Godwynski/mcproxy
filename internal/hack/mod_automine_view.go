package hack

import (
	"errors"
	"image/color"
	"sort"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// What Auto Mine shows: outlines in the game, and its lists in the launcher.

const (
	autoMineShapeNS   uint64  = 0x4250 // 0x4250..0x4255 faces, then box, frame and label
	autoMineDrawDist  float32 = 48
	autoMineNearDist  float32 = 20
	autoMineLabelDist float32 = 8
	autoMineMaxDrawn          = 100

	autoMineViewRadius = 8  // the launcher's layer view: 17 by 17 blocks
	autoMineNearRadius = 10 // how far "around you" counts
	autoMineMaxNearby  = 40
)

var (
	autoMineWaiting = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	autoMineDigging = color.RGBA{R: 255, G: 215, B: 40, A: 255}
	autoMineHeld    = color.RGBA{R: 255, G: 60, B: 50, A: 255}
)

// autoMineShape is what was last drawn under one shape id.
type autoMineShape struct {
	col  color.RGBA
	text string
}

func (m *AutoMine) clearShapes(ctx Ctx) error {
	if len(m.shapes) == 0 || ctx == nil {
		return nil
	}
	gone := make([]protocol.PrimitiveShape, 0, len(m.shapes))
	for id := range m.shapes {
		gone = append(gone, removeShape(id))
	}
	clear(m.shapes)
	return sendShapesBatched(ctx, gone)
}

// drawn lists the blocks to outline, nearest first: marks close enough to see, and types in reach.
func (m *AutoMine) drawn(w *World) []miner.Pos {
	eye := w.Self.Pos
	dist := map[miner.Pos]float64{}
	for k := range m.marks {
		if d := blockCenterDist(eye, protocol.BlockPos{k.Pos.X, k.Pos.Y, k.Pos.Z}); k.Dim == w.Self.Dimension && d <= float64(autoMineDrawDist) {
			dist[k.Pos] = d
		}
	}
	for p := range m.cells {
		dist[p] = blockCenterDist(eye, protocol.BlockPos{p.X, p.Y, p.Z})
	}
	out := make([]miner.Pos, 0, len(dist))
	for p := range dist {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return dist[out[i]] < dist[out[j]] })
	return out[:min(len(out), autoMineMaxDrawn)]
}

func (m *AutoMine) draw(ctx Ctx, w *World) error {
	dim := w.Self.Dimension
	if dim != m.shapesHere {
		clear(m.shapes)
		m.shapesHere = dim
	}
	if !m.outlines.Value {
		return m.clearShapes(ctx)
	}
	eye := w.Self.Pos
	want := map[uint64]autoMineShape{}
	var send []protocol.PrimitiveShape
	put := func(slot uint64, p miner.Pos, look autoMineShape, make func(id uint64) protocol.PrimitiveShape) {
		id := blockespPackID((autoMineShapeNS+slot)<<48, dim, p.X, p.Y, p.Z)
		want[id] = look
		if prev, ok := m.shapes[id]; !ok || prev != look {
			send = append(send, make(id))
		}
	}
	const maxDist = autoMineDrawDist + 12
	for _, p := range m.drawn(w) {
		center := mgl32.Vec3{float32(p.X) + 0.5, float32(p.Y) + 0.5, float32(p.Z) + 0.5}
		state, why := m.cellState(p)
		look := autoMineShape{col: autoMineWaiting}
		switch state {
		case "digging":
			look.col = autoMineDigging
		case "held":
			look.col = autoMineHeld
		}
		dist := center.Sub(eye).Len()
		if dist > autoMineNearDist {
			put(7, p, look, func(id uint64) protocol.PrimitiveShape {
				return xray.MakeBlockHollowFrameShape(id, dim, center, look.col, maxDist)
			})
			continue
		}
		put(6, p, look, func(id uint64) protocol.PrimitiveShape {
			return xray.MakeBlockBoxShape(id, dim, center, look.col, maxDist)
		})
		for _, f := range xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), p.X, p.Y, p.Z, 0, false) {
			put(uint64(f.Index), p, look, func(id uint64) protocol.PrimitiveShape {
				return xray.MakeBlockFaceShape(id, dim, center.Add(f.Offset), f.Rotation, look.col, maxDist)
			})
		}
		if state == "held" && dist <= autoMineLabelDist {
			label := autoMineShape{col: look.col, text: why}
			put(8, p, label, func(id uint64) protocol.PrimitiveShape {
				return makeBuilderLabelShape(id, dim, center.Add(mgl32.Vec3{0, 0.8, 0}), GameText(why), look.col, autoMineLabelDist+4)
			})
		}
	}
	for id := range m.shapes {
		if _, keep := want[id]; !keep {
			send = append(send, removeShape(id))
		}
	}
	m.shapes = want
	if len(send) == 0 {
		return nil
	}
	return sendShapesBatched(ctx, send)
}

// cellState is "digging", "held" (with the reason) or "waiting".
func (m *AutoMine) cellState(p miner.Pos) (state, why string) {
	c := m.cells[p]
	switch {
	case m.breaker.active && m.breaker.pos == (protocol.BlockPos{p.X, p.Y, p.Z}), c != nil && c.sent != 0:
		return "digging", ""
	case c != nil && c.why != "":
		return "held", c.why
	}
	return "waiting", ""
}

// sortedMarks lists the marks oldest first.
func (m *AutoMine) sortedMarks() []autoMineKey {
	keys := make([]autoMineKey, 0, len(m.marks))
	for k := range m.marks {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m.marks[keys[i]].seq < m.marks[keys[j]].seq })
	return keys
}

// AutoMineView is everything the launcher's Auto Mine panel shows.
type AutoMineView struct {
	Enabled bool             `json:"enabled"`
	Tapping bool             `json:"tapping"`
	Status  string           `json:"status"`
	Types   []string         `json:"types"`
	Marks   []AutoMineMark   `json:"marks"`  // this dimension, nearest first
	Other   int              `json:"other"`  // marks in other dimensions
	Nearby  []AutoMineNearby `json:"nearby"` // kinds of block around the player, most first
	Layer   AutoMineLayer    `json:"layer"`
}

type AutoMineMark struct {
	X        int32   `json:"x"`
	Y        int32   `json:"y"`
	Z        int32   `json:"z"`
	Block    string  `json:"block"`
	Distance float64 `json:"distance"`
	State    string  `json:"state"`
	Why      string  `json:"why,omitempty"`
}

type AutoMineNearby struct {
	Block string `json:"block"`
	Count int    `json:"count"`
}

// AutoMineLayer is a flat cut through the blocks around the player, rows from north to south.
// Cells hold an index into Names, or -1 where nothing is loaded.
type AutoMineLayer struct {
	X     int32    `json:"x"` // north-west corner
	Y     int32    `json:"y"`
	Z     int32    `json:"z"`
	Size  int      `json:"size"`
	Names []string `json:"names"`
	Cells []int    `json:"cells"`
}

// AutoMine describes the Auto Mine module; layerUp moves the layer view up or down from the feet.
func (m *Manager) AutoMine(layerUp int32) (AutoMineView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	am, ok := m.byID["automine"].(*AutoMine)
	if !ok || m.world == nil {
		return AutoMineView{}, errors.New("Auto Mine is not available")
	}
	return am.view(m.world, layerUp), nil
}

func (m *AutoMine) view(w *World, layerUp int32) AutoMineView {
	v := AutoMineView{Enabled: m.Enabled(), Tapping: m.tapping, Status: m.liveSummary(w), Types: []string{}, Marks: []AutoMineMark{}, Nearby: []AutoMineNearby{}}
	for k := range m.typeSet() {
		v.Types = append(v.Types, k)
	}
	sort.Strings(v.Types)
	for _, k := range m.sortedMarks() {
		if k.Dim != w.Self.Dimension {
			v.Other++
			continue
		}
		state, why := m.cellState(k.Pos)
		v.Marks = append(v.Marks, AutoMineMark{X: k.Pos.X, Y: k.Pos.Y, Z: k.Pos.Z, Block: m.marks[k].kind, State: state, Why: why,
			Distance: blockCenterDist(w.Self.Pos, protocol.BlockPos{k.Pos.X, k.Pos.Y, k.Pos.Z})})
	}
	sort.SliceStable(v.Marks, func(i, j int) bool { return v.Marks[i].Distance < v.Marks[j].Distance })

	feet := selfFeetPos(w)
	counts := map[string]int{}
	for x := feet.X - autoMineNearRadius; x <= feet.X+autoMineNearRadius; x++ {
		for y := feet.Y - autoMineNearRadius; y <= feet.Y+autoMineNearRadius; y++ {
			for z := feet.Z - autoMineNearRadius; z <= feet.Z+autoMineNearRadius; z++ {
				if name, ok := w.Block(x, y, z); ok {
					counts[name]++
				}
			}
		}
	}
	kinds := map[string]int{}
	for name, n := range counts {
		if autoMineRefusal(name) == "" {
			kinds[autoMineKind(name)] += n
		}
	}
	for k, n := range kinds {
		v.Nearby = append(v.Nearby, AutoMineNearby{Block: k, Count: n})
	}
	sort.Slice(v.Nearby, func(i, j int) bool {
		a, b := v.Nearby[i], v.Nearby[j]
		if oa, ob := autoMineIsOre(a.Block), autoMineIsOre(b.Block); oa != ob {
			return oa
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Block < b.Block
	})
	v.Nearby = v.Nearby[:min(len(v.Nearby), autoMineMaxNearby)]

	const size = 2*autoMineViewRadius + 1
	l := AutoMineLayer{X: feet.X - autoMineViewRadius, Y: feet.Y + layerUp, Z: feet.Z - autoMineViewRadius, Size: size, Names: []string{}, Cells: make([]int, 0, size*size)}
	index := map[string]int{}
	for z := l.Z; z < l.Z+size; z++ {
		for x := l.X; x < l.X+size; x++ {
			name, ok := w.Block(x, l.Y, z)
			if !ok {
				l.Cells = append(l.Cells, -1)
				continue
			}
			i, seen := index[name]
			if !seen {
				i = len(l.Names)
				index[name] = i
				l.Names = append(l.Names, name)
			}
			l.Cells = append(l.Cells, i)
		}
	}
	v.Layer = l
	return v
}
