package hack

import (
	"fmt"
	"image/color"
	"sort"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The outlines and the label of the plan in the game.

const (
	toolShapeNS  = uint64(0x4270) << 48
	toolMaxBoxes = 120    // outlines of one plan; the largest are drawn
	toolMaxHull  = 20_000 // cells: bigger plans show their outer edges only
	toolViewDist = float32(128)
)

var (
	toolColorPlan  = color.RGBA{R: 110, G: 245, B: 195, A: 255}
	toolColorShort = color.RGBA{R: 255, G: 190, B: 80, A: 255}
	toolColorClear = color.RGBA{R: 255, G: 65, B: 65, A: 255}
	toolColorPoint = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

type toolBox struct {
	lo, hi mcstructure.Pos
	col    color.RGBA
}

// toolView is what was drawn last.
type toolView struct {
	boxes []toolBox
	label string
	at    mgl32.Vec3
	dim   int32
}

func (b toolBox) volume() int64 {
	return int64(b.hi.X-b.lo.X+1) * int64(b.hi.Y-b.lo.Y+1) * int64(b.hi.Z-b.lo.Z+1)
}

// mergeCells covers the cells with few boxes: rows along x, grown along z and then up.
func mergeCells(cells []mcstructure.Pos, col color.RGBA) []toolBox {
	left := make(map[mcstructure.Pos]bool, len(cells))
	for _, p := range cells {
		left[p] = true
	}
	order := make([]mcstructure.Pos, 0, len(left))
	for p := range left {
		order = append(order, p)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		if a.Z != b.Z {
			return a.Z < b.Z
		}
		return a.X < b.X
	})
	full := func(lo, hi mcstructure.Pos) bool {
		for y := lo.Y; y <= hi.Y; y++ {
			for z := lo.Z; z <= hi.Z; z++ {
				for x := lo.X; x <= hi.X; x++ {
					if !left[mcstructure.Pos{X: x, Y: y, Z: z}] {
						return false
					}
				}
			}
		}
		return true
	}
	var out []toolBox
	for _, p := range order {
		if !left[p] {
			continue
		}
		lo, hi := p, p
		for left[mcstructure.Pos{X: hi.X + 1, Y: p.Y, Z: p.Z}] {
			hi.X++
		}
		for full(mcstructure.Pos{X: lo.X, Y: p.Y, Z: hi.Z + 1}, mcstructure.Pos{X: hi.X, Y: p.Y, Z: hi.Z + 1}) {
			hi.Z++
		}
		for full(mcstructure.Pos{X: lo.X, Y: hi.Y + 1, Z: lo.Z}, mcstructure.Pos{X: hi.X, Y: hi.Y + 1, Z: hi.Z}) {
			hi.Y++
		}
		for y := lo.Y; y <= hi.Y; y++ {
			for z := lo.Z; z <= hi.Z; z++ {
				for x := lo.X; x <= hi.X; x++ {
					delete(left, mcstructure.Pos{X: x, Y: y, Z: z})
				}
			}
		}
		out = append(out, toolBox{lo, hi, col})
	}
	return out
}

func (m *BuildTool) wantedView(w *World) toolView {
	v := toolView{dim: w.Self.Dimension}
	if !m.show.Value || m.building() {
		return v
	}
	if m.planned {
		p := &m.plan
		v.boxes = append(v.boxes, toolBox{p.lo, p.hi, toolColorPlan})
		if !p.rough && len(p.job) <= toolMaxHull {
			col := toolColorPlan
			for _, row := range p.materials {
				if row.Missing > 0 {
					col = toolColorShort
				}
			}
			var place, clear []mcstructure.Pos
			for _, c := range p.job {
				if isAirBlock(c.Name) {
					clear = append(clear, c.Pos)
				} else {
					place = append(place, c.Pos)
				}
			}
			boxes := append(mergeCells(clear, toolColorClear), mergeCells(place, col)...)
			sort.SliceStable(boxes, func(i, j int) bool { return boxes[i].volume() > boxes[j].volume() })
			v.boxes = append(v.boxes, boxes[:min(len(boxes), toolMaxBoxes)]...)
		}
		v.label = m.labelText()
		v.at = mgl32.Vec3{float32(p.lo.X+p.hi.X+1) / 2, float32(p.hi.Y) + 1.8, float32(p.lo.Z+p.hi.Z+1) / 2}
	}
	for _, p := range []*toolPoint{m.a, m.b} {
		if p != nil {
			at := p.beside
			if m.opts.Inside || !toolIsShape(m.tool) && m.tool != toolPaste {
				at = p.block
			}
			v.boxes = append(v.boxes, toolBox{at, at, toolColorPoint})
		}
	}
	return v
}

func (m *BuildTool) labelText() string {
	p := &m.plan
	text := sizeText(p.lo, p.hi)
	switch {
	case p.err != nil:
		return text + ", " + p.err.Error()
	case p.rough:
		return text
	}
	if p.blocks > 0 {
		have := 0
		for _, row := range p.materials {
			have += min(row.Have, row.Needed)
		}
		text += fmt.Sprintf(", %s, you carry %d", Count(p.blocks, "block"), have)
	}
	if p.breaks > 0 {
		text += fmt.Sprintf(", breaks %d", p.breaks)
	}
	if len(p.job) == 0 {
		text += ", nothing to do"
	}
	return text
}

// draw sends the outlines when they changed.
func (m *BuildTool) draw(ctx Ctx, w *World) error {
	if ctx == nil {
		return nil
	}
	key := viewKey{plan: m.planKey, planned: m.planned, building: m.building(), show: m.show.Value, dim: w.Self.Dimension, worked: m.replanned}
	if m.a != nil {
		key.a = *m.a
		key.points++
	}
	if m.b != nil {
		key.b = *m.b
		key.points++
	}
	if key == m.drawKey {
		return nil
	}
	m.drawKey = key
	v := m.wantedView(w)
	var shapes []protocol.PrimitiveShape
	for i, b := range v.boxes {
		if i < len(m.views.boxes) && m.views.boxes[i] == b && m.views.dim == v.dim {
			continue
		}
		size := mgl32.Vec3{float32(b.hi.X - b.lo.X + 1), float32(b.hi.Y - b.lo.Y + 1), float32(b.hi.Z - b.lo.Z + 1)}
		corner := mgl32.Vec3{float32(b.lo.X), float32(b.lo.Y), float32(b.lo.Z)}
		shapes = append(shapes, makeBuilderBoundsBoxShape(toolShapeNS|uint64(i+1), v.dim, corner.Add(size.Mul(0.5)), size.Add(mgl32.Vec3{0.02, 0.02, 0.02}), b.col, toolViewDist))
	}
	for i := len(v.boxes); i < len(m.views.boxes); i++ {
		shapes = append(shapes, removeShape(toolShapeNS|uint64(i+1)))
	}
	if v.label != m.views.label || v.at != m.views.at || v.dim != m.views.dim {
		if v.label != "" {
			shapes = append(shapes, makeBuilderLabelShape(toolShapeNS, v.dim, v.at, GameText(strings.TrimSpace(v.label)), toolColorPoint, toolViewDist))
		} else if m.views.label != "" {
			shapes = append(shapes, removeShape(toolShapeNS))
		}
	}
	m.views = v
	return sendShapesBatched(ctx, shapes)
}

func (m *BuildTool) clearView(ctx Ctx) error {
	var shapes []protocol.PrimitiveShape
	for i := range m.views.boxes {
		shapes = append(shapes, removeShape(toolShapeNS|uint64(i+1)))
	}
	if m.views.label != "" {
		shapes = append(shapes, removeShape(toolShapeNS))
	}
	m.views, m.drawKey = toolView{}, viewKey{}
	if ctx == nil {
		return nil
	}
	return sendShapesBatched(ctx, shapes)
}

// viewKey changes whenever the picture may have to.
type viewKey struct {
	plan           toolKey
	planned        bool
	building, show bool
	points         int
	a, b           toolPoint
	dim            int32
	worked         uint64
}
