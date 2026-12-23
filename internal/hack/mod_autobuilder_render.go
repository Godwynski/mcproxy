package hack

import (
	"fmt"
	"image/color"
	"sort"
	"strings"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	builderBoxNS           uint64  = uint64(0x4255) << 48
	builderFrameNS         uint64  = uint64(0x4256) << 48
	builderBoundsNS        uint64  = uint64(0x4257) << 48
	builderLabelNS         uint64  = uint64(0x4258) << 48
	builderIDMask          uint64  = 0x0000FFFFFFFFFFFF
	builderMaxPerPk                = 128
	builderCadence                 = 4
	builderHUDTicks                = 2
	builderHoloDist        float32 = 32
	builderLabelDist2      float32 = 10 * 10
	builderMaxLabels               = 12
	builderLookRange               = 24.0
	builderMaxPeek                 = 49152 // a whole villa plus the terrain it clears; one small UpdateBlock each
	builderPeekAirKeepout2         = 4 * 4 // authored air this close to the eye stays solid underfoot
	builderBoundsDist      float32 = 128
)

var (
	builderAirHash     = mcstructure.HashBlockState("minecraft:air", nil)
	builderColorWrong  = color.RGBA{R: 255, G: 65, B: 65, A: 255}
	builderColorOrigin = color.RGBA{R: 80, G: 255, B: 130, A: 255}
	builderColorBounds = color.RGBA{R: 110, G: 245, B: 195, A: 255}
	builderColorFocus  = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

// builderMaterialColor maps a block name to a recognizable category color matching the web 3D preview.
// Blocks available in inventory render bright; missing blocks render slightly dimmed.
func builderMaterialColor(name string, haveItem bool) color.RGBA {
	n := strings.ToLower(strings.TrimPrefix(name, "minecraft:"))
	var rgb [3]uint8
	switch {
	case strings.Contains(n, "cherry") || strings.Contains(n, "pink") || strings.Contains(n, "magenta") || strings.Contains(n, "azalea"):
		rgb = [3]uint8{245, 145, 195}
	case strings.Contains(n, "glass") || strings.Contains(n, "quartz") || strings.Contains(n, "snow") || strings.Contains(n, "white_") || strings.Contains(n, "calcite"):
		rgb = [3]uint8{185, 232, 248}
	case strings.Contains(n, "leaf") || strings.Contains(n, "leaves") || strings.Contains(n, "grass") || strings.Contains(n, "moss") || strings.Contains(n, "vine") || strings.Contains(n, "green_"):
		rgb = [3]uint8{105, 215, 125}
	case strings.Contains(n, "wood") || strings.Contains(n, "plank") || strings.Contains(n, "log") || strings.Contains(n, "fence") || strings.Contains(n, "door") || strings.Contains(n, "trapdoor") || strings.Contains(n, "oak") || strings.Contains(n, "spruce") || strings.Contains(n, "jungle") || strings.Contains(n, "acacia"):
		rgb = [3]uint8{225, 170, 95}
	case strings.Contains(n, "sand") || strings.Contains(n, "birch") || strings.Contains(n, "bamboo") || strings.Contains(n, "yellow_") || strings.Contains(n, "gold"):
		rgb = [3]uint8{242, 218, 128}
	case strings.Contains(n, "brick") || strings.Contains(n, "copper") || strings.Contains(n, "terracotta") || strings.Contains(n, "granite") || strings.Contains(n, "orange_"):
		rgb = [3]uint8{225, 125, 95}
	case strings.Contains(n, "redstone") || strings.Contains(n, "crimson") || strings.Contains(n, "nether_wart") || strings.Contains(n, "red_"):
		rgb = [3]uint8{235, 85, 95}
	case strings.Contains(n, "water") || strings.Contains(n, "blue_") || strings.Contains(n, "prismarine") || strings.Contains(n, "warped") || strings.Contains(n, "cyan_"):
		rgb = [3]uint8{85, 190, 235}
	case strings.Contains(n, "obsidian") || strings.Contains(n, "blackstone") || strings.Contains(n, "deepslate") || strings.Contains(n, "basalt") || strings.Contains(n, "purple_"):
		rgb = [3]uint8{155, 145, 210}
	default:
		rgb = [3]uint8{165, 205, 215}
	}
	if !haveItem {
		return color.RGBA{
			R: uint8(int(rgb[0]) * 78 / 100),
			G: uint8(int(rgb[1]) * 78 / 100),
			B: uint8(int(rgb[2]) * 78 / 100),
			A: 255,
		}
	}
	return color.RGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}
}

func makeBuilderBoundsBoxShape(id uint64, dim int32, center, bound mgl32.Vec3, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeBox),
		Location:          protocol.Option(center),
		Scale:             protocol.Option(float32(1.0)),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.BoxShape{
			BoxBound: bound,
		},
	}
}

type holoCand struct {
	pos   mcstructure.Pos
	col   color.RGBA
	dist2 float32
	block mcstructure.PlacedBlock
	state builderCellState
}

func normalizeBuilderFilter(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "", "all", "off", "none":
		return ""
	case "held", "hand":
		return "held"
	default:
		if !strings.Contains(clean, ":") {
			return "minecraft:" + clean
		}
		return clean
	}
}

func (m *AutoBuilder) matchesFilter(w *World, b mcstructure.PlacedBlock) bool {
	filter := normalizeBuilderFilter(m.filterBlock.Value)
	if filter == "" {
		return true
	}
	if filter == "held" {
		if w == nil || w.Self.HeldSlot < 0 || w.Self.HeldSlot >= len(w.Inventory) {
			return false
		}
		held := w.Inventory[w.Self.HeldSlot]
		if held.Stack.NetworkID == 0 || held.Stack.Count == 0 {
			return false
		}
		return builderStackMatches(w, held, b)
	}
	return strings.EqualFold(b.ItemName, filter) ||
		strings.EqualFold(b.Name, filter) ||
		mcstructure.CanonicalBlockName(b.ItemName) == mcstructure.CanonicalBlockName(filter)
}

func formatBuilderBlockHint(b mcstructure.PlacedBlock) string {
	name := strings.TrimPrefix(b.Name, "minecraft:")
	if name == "" {
		name = strings.TrimPrefix(b.ItemName, "minecraft:")
	}
	var cues []string
	if dir := stateHintDir(b.States); dir != "" {
		cues = append(cues, dir)
	}
	if half := stateHintHalf(b.States); half != "" {
		cues = append(cues, half)
	}
	if axis, ok := b.States["pillar_axis"].(string); ok && axis != "" {
		cues = append(cues, strings.ToUpper(axis))
	}
	if open, ok := stateHintBool(b.States["open_bit"]); ok && open {
		cues = append(cues, "open")
	}
	if n := b.Items(); n > 1 {
		cues = append(cues, fmt.Sprintf("%dx", n))
	}
	if tool := mcstructure.Tool(b.Name); tool != "" {
		cues = append(cues, plainName(b.ItemName)+", then a "+plainName(tool))
	}
	if len(cues) == 0 {
		return name
	}
	return fmt.Sprintf("%s (%s)", name, strings.Join(cues, ", "))
}

func stateHintBool(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case uint8:
		return x != 0, true
	case int32:
		return x != 0, true
	case int:
		return x != 0, true
	default:
		return false, false
	}
}

func stateHintHalf(states map[string]any) string {
	if vh, ok := states["minecraft:vertical_half"].(string); ok {
		if vh == "top" {
			return "top"
		}
		if vh == "bottom" {
			return "bot"
		}
	}
	if top, ok := stateHintBool(states["top_slot_bit"]); ok {
		if top {
			return "top"
		}
		return "bot"
	}
	if ud, ok := stateHintBool(states["upside_down_bit"]); ok && ud {
		return "top"
	}
	return ""
}

func stateHintDir(states map[string]any) string {
	if cd, ok := states["minecraft:cardinal_direction"].(string); ok && cd != "" {
		return strings.ToUpper(cd[:1])
	}
	if td, ok := states["torch_facing_direction"].(string); ok && td != "" && td != "top" {
		return strings.ToUpper(td[:1])
	}
	if fd, ok := stateHintInt(states["facing_direction"]); ok {
		switch fd {
		case 2:
			return "N"
		case 3:
			return "S"
		case 4:
			return "W"
		case 5:
			return "E"
		}
	}
	if wd, ok := stateHintInt(states["weirdo_direction"]); ok {
		switch wd {
		case 0:
			return "E"
		case 1:
			return "W"
		case 2:
			return "S"
		case 3:
			return "N"
		}
	}
	return ""
}

func stateHintInt(v any) (int32, bool) {
	switch x := v.(type) {
	case int32:
		return x, true
	case int64:
		return int32(x), true
	case int:
		return int32(x), true
	case uint8:
		return int32(x), true
	default:
		return 0, false
	}
}

// lookAtBlueprintCell returns the first active-layer remaining/wrong blueprint cell intersected
// by the player's crosshair ray before hitting an occluding world block.
func (m *AutoBuilder) lookAtBlueprintCell(w *World) (mcstructure.PlacedBlock, builderCellState, bool) {
	if w == nil || m.blueprint == nil || w.Self.Dimension != m.originDim {
		return mcstructure.PlacedBlock{}, cellUnloaded, false
	}
	eye := w.Self.Pos
	dir := LookVector(w.Self.Yaw, w.Self.Pitch)
	cell := builderFloor(eye)
	start := cell
	minY, maxY := m.activeLayerRange()

	coords := [3]*int32{&cell.X, &cell.Y, &cell.Z}
	var velocity [3]int32
	var next, stride [3]float64
	for i := range coords {
		d := float64(dir[i])
		switch {
		case d > 1e-6:
			velocity[i], next[i], stride[i] = 1, (float64(*coords[i]+1)-float64(eye[i]))/d, 1/d
		case d < -1e-6:
			velocity[i], next[i], stride[i] = -1, (float64(*coords[i])-float64(eye[i]))/d, -1/d
		default:
			next[i] = 1e9
		}
	}

	for step := 0; step < 32; step++ {
		if idx, ok := m.blueprint.ByPos[cell]; ok {
			b := m.blueprint.Blocks[idx]
			if b.Layer >= minY && b.Layer <= maxY && m.scoped(b) && !m.skipCells[b.Pos] && m.matchesFilter(w, b) {
				cs, _, _ := m.classifyWorldCell(w, b)
				if cs != cellDone && cs != cellUnloaded {
					return b, cs, true
				}
			}
		}
		if cell != start {
			loaded, rid, name := m.blockInfoAt(w, cell)
			if loaded && !replaceableBlockHashes[rid] && !mcstructure.IsReplaceableBlock(name) && !mcstructure.IsNonSolidBlock(name) {
				return mcstructure.PlacedBlock{}, cellUnloaded, false
			}
		}
		t := min(next[0], next[1], next[2])
		if t > builderLookRange {
			return mcstructure.PlacedBlock{}, cellUnloaded, false
		}
		for axis := range coords {
			if next[axis] == t {
				*coords[axis] += velocity[axis]
				next[axis] += stride[axis]
			}
		}
	}
	return mcstructure.PlacedBlock{}, cellUnloaded, false
}

func makeBuilderLabelShape(id uint64, dim int32, pos mgl32.Vec3, text string, col color.RGBA, maxDist float32) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeText),
		Location:          protocol.Option(pos),
		Scale:             protocol.Option(float32(0.55)),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.TextShape{
			Text:             text,
			UseRotation:      false,
			BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 145}),
			DepthTest:        false,
			ShowBackface:     true,
			ShowBackfaceText: true,
		},
	}
}

func (m *AutoBuilder) syncHologram(ctx Ctx, w *World) error {
	if ctx == nil || w == nil || m.blueprint == nil || w.Self.Dimension != m.originDim {
		return m.clearHologram(ctx)
	}
	eye := w.Self.Pos
	moved := !m.hasEval || eye.Sub(m.lastEvalEye).Len() > 0.75 ||
		m.lastEvalYaw != w.Self.Yaw || m.lastEvalPitch != w.Self.Pitch || m.lastEvalSlot != w.Self.HeldSlot
	if !m.dirty && !moved && m.tick%builderCadence != 0 {
		return nil
	}

	m.syncAutoLayer(w)
	minY, maxY := m.activeLayerRange()
	maxD2 := builderHoloDist * builderHoloDist
	var cands []holoCand
	focusBlock, _, hasFocus := m.lookAtBlueprintCell(w)

	for y := minY; y <= maxY; y++ {
		if y < 0 || int(y) >= len(m.blueprint.Layers) {
			continue
		}
		for _, idx := range m.blueprint.Layers[y] {
			b := m.blueprint.Blocks[idx]
			if !m.scoped(b) || m.skipCells[b.Pos] || !m.matchesFilter(w, b) {
				continue
			}
			cs, _, _ := m.classifyWorldCell(w, b)
			if cs == cellDone || cs == cellUnloaded {
				continue
			}
			dx := float32(b.Pos.X) + 0.5 - eye.X()
			dy := float32(b.Pos.Y) + 0.5 - eye.Y()
			dz := float32(b.Pos.Z) + 0.5 - eye.Z()
			d2 := dx*dx + dy*dy + dz*dz
			if d2 > maxD2 {
				continue
			}
			var col color.RGBA
			switch cs {
			case cellWrong:
				col = builderColorWrong
			default:
				have := findHotbarItemForBlock(w, b) >= 0 || findMainInvItemForBlock(w, b) >= 0
				col = builderMaterialColor(b.Name, have)
			}
			cands = append(cands, holoCand{pos: b.Pos, col: col, dist2: d2, block: b, state: cs})
		}
	}

	sort.Slice(cands, func(i, j int) bool { return cands[i].dist2 < cands[j].dist2 })
	limit := max(1, m.maxHologram.Value)
	if len(cands) > limit {
		cands = cands[:limit]
	}

	desired := make(map[uint64]builderShapeSig, len(cands)*3+1)
	var updates []protocol.PrimitiveShape
	dim := m.originDim

	// Origin anchor box in lime green.
	anchor := m.blueprint.Origin
	if m.job != nil {
		anchor = m.job.Config.Anchor
	}
	origCenter := builderCenter(anchor)
	origID := builderPackID(builderBoundsNS, dim, anchor.X, anchor.Y, anchor.Z)
	origSig := builderShapeSig{dim: dim, col: builderColorOrigin, pos: origCenter, box: true}
	desired[origID] = origSig
	if prev, ok := m.activeShapes[origID]; !ok || prev != origSig {
		updates = append(updates, xray.MakeBlockBoxShape(origID, dim, origCenter, builderColorOrigin, builderBoundsDist))
	}

	// Full outer footprint bounding box so the whole structure silhouette is visible from afar.
	if m.blueprint.Size[0] > 0 && m.blueprint.Size[1] > 0 && m.blueprint.Size[2] > 0 {
		bBound := mgl32.Vec3{float32(m.blueprint.Size[0]), float32(m.blueprint.Size[1]), float32(m.blueprint.Size[2])}
		bCenter := mgl32.Vec3{
			float32(m.blueprint.Origin.X) + bBound[0]/2,
			float32(m.blueprint.Origin.Y) + bBound[1]/2,
			float32(m.blueprint.Origin.Z) + bBound[2]/2,
		}
		bID := builderBoundsNS | 1
		bSig := builderShapeSig{dim: dim, col: builderColorBounds, pos: bCenter, bound: bBound, box: true}
		desired[bID] = bSig
		if prev, ok := m.activeShapes[bID]; !ok || prev != bSig {
			updates = append(updates, makeBuilderBoundsBoxShape(bID, dim, bCenter, bBound, builderColorBounds, builderBoundsDist))
		}
	}

	const frameDist2 = 14 * 14
	labelsShown := 0
	for _, c := range cands {
		center := mgl32.Vec3{float32(c.pos.X) + 0.5, float32(c.pos.Y) + 0.5, float32(c.pos.Z) + 0.5}
		focused := hasFocus && c.pos == focusBlock.Pos
		col := c.col
		if focused && c.state != cellWrong {
			col = builderColorFocus
		}
		boxID := builderPackID(builderBoxNS, dim, c.pos.X, c.pos.Y, c.pos.Z)
		boxSig := builderShapeSig{dim: dim, col: col, pos: center, box: true}
		desired[boxID] = boxSig
		if prev, ok := m.activeShapes[boxID]; !ok || prev != boxSig {
			updates = append(updates, xray.MakeBlockBoxShape(boxID, dim, center, col, builderHoloDist))
		}
		if c.dist2 <= frameDist2 {
			fID := builderPackID(builderFrameNS, dim, c.pos.X, c.pos.Y, c.pos.Z)
			fSig := builderShapeSig{dim: dim, col: col, pos: center, box: false}
			desired[fID] = fSig
			if prev, ok := m.activeShapes[fID]; !ok || prev != fSig {
				updates = append(updates, xray.MakeBlockHollowFrameShape(fID, dim, center, col, builderHoloDist))
			}
		}
		if (focused || (m.showLabels.Value && c.dist2 <= builderLabelDist2 && labelsShown < builderMaxLabels)) &&
			(m.showLabels.Value || focused) {
			labelPos := mgl32.Vec3{center.X(), center.Y() + 0.62, center.Z()}
			labelText := formatBuilderBlockHint(c.block)
			if c.state == cellWrong {
				labelText = "Fix: " + labelText
			}
			lID := builderPackID(builderLabelNS, dim, c.pos.X, c.pos.Y, c.pos.Z)
			lSig := builderShapeSig{dim: dim, col: col, pos: labelPos, text: labelText}
			desired[lID] = lSig
			if prev, ok := m.activeShapes[lID]; !ok || prev != lSig {
				updates = append(updates, makeBuilderLabelShape(lID, dim, labelPos, labelText, col, builderHoloDist))
			}
			labelsShown++
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.activeShapes {
		if _, keep := desired[id]; !keep {
			delta = append(delta, protocol.PrimitiveShape{NetworkID: id, ExtraShapeData: &protocol.LastShape{}})
			delete(m.activeShapes, id)
		}
	}
	for _, sh := range updates {
		delta = append(delta, sh)
		m.activeShapes[sh.NetworkID] = desired[sh.NetworkID]
	}
	m.dirty = false
	m.hasEval = true
	m.lastEvalEye = eye
	m.lastEvalYaw = w.Self.Yaw
	m.lastEvalPitch = w.Self.Pitch
	m.lastEvalSlot = w.Self.HeldSlot
	return builderSendShapesBatched(ctx, delta)
}

func (m *AutoBuilder) clearHologram(ctx Ctx) error {
	if len(m.activeShapes) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.activeShapes))
	for id := range m.activeShapes {
		removals = append(removals, protocol.PrimitiveShape{
			NetworkID:      id,
			ExtraShapeData: &protocol.LastShape{},
		})
	}
	clear(m.activeShapes)
	return builderSendShapesBatched(ctx, removals)
}

func (m *AutoBuilder) syncHUD(ctx Ctx, w *World) error {
	if ctx == nil || w == nil || m.blueprint == nil {
		m.clearHUD(w)
		return nil
	}
	// Defer actionbar to VitalsHUD when player HP is critically low.
	if w.Self.Health > 0 && w.Self.Health <= 8 {
		m.clearHUD(w)
		return nil
	}

	st := m.computeStats(w, w.Self.Pos)
	pct := 0
	if st.total > 0 {
		pct = st.done * 100 / st.total
	}
	worldY := m.origin.Y + m.activeLayer

	var status string
	if focus, focusState, hasFocus := m.lookAtBlueprintCell(w); hasFocus {
		hint := formatBuilderBlockHint(focus)
		if focusState == cellWrong {
			status = fmt.Sprintf("§cFix: %s§r", hint)
		} else if hb := findHotbarItemForBlock(w, focus); hb >= 0 {
			status = fmt.Sprintf("§bPlace: %s [Slot %d]§r", hint, hb+1)
		} else if findMainInvItemForBlock(w, focus) >= 0 {
			status = fmt.Sprintf("§ePlace: %s (in inv)§r", hint)
		} else {
			status = fmt.Sprintf("§6Place: %s (missing)§r", hint)
		}
	} else {
		switch {
		case m.peeking:
			status = "§dSolid Peek ON§r"
		case m.mode.Value == "preview":
			status = "§ePreview§r"
		case !builderSurvival(w):
			status = "§cSurvival Only§r"
		case st.total > 0 && st.remaining == 0:
			status = "§aDone§r"
		default:
			status = "§aReady§r"
			for _, mat := range m.computeMaterialSummaries(w) {
				if mat.Missing > 0 {
					status = fmt.Sprintf("§cNeed: %s x%d§r", strings.TrimPrefix(mat.ItemName, "minecraft:"), mat.Missing)
					break
				}
			}
		}
	}
	if filter := normalizeBuilderFilter(m.filterBlock.Value); filter != "" {
		label := filter
		if filter == "held" {
			label = "held"
			if w.Self.HeldSlot >= 0 && w.Self.HeldSlot < len(w.Inventory) {
				if heldName := w.ItemName(w.Inventory[w.Self.HeldSlot]); heldName != "" {
					label = strings.TrimPrefix(heldName, "minecraft:")
				}
			}
		} else {
			label = strings.TrimPrefix(filter, "minecraft:")
		}
		status += " §7[" + label + "]§r"
	}

	text := fmt.Sprintf("§b%s§r %d/%d (%d%%) Y:%d | %s",
		m.displayName(), st.done, st.total, pct, worldY, status)

	entering := !m.hudActive
	changed := text != m.hudLastText
	m.hudTicks++
	if !entering && !changed && (m.hudTicks < builderHUDTicks || st.total > 0 && st.remaining == 0) {
		return nil // a finished build says "Done" once, then leaves the line to the coordinates
	}

	m.hudActive = true
	m.hudLastText = text
	m.hudTicks = 0
	return w.ShowActionbar(ctx, ActionbarTask, text, 30, 5)
}

func (m *AutoBuilder) clearHUD(w *World) {
	if !m.hudActive {
		return
	}
	m.hudActive = false
	m.hudLastText = ""
	m.hudTicks = 0
	w.ReleaseActionbar(ActionbarTask)
}

// enablePeek sends client-only UpdateBlock packets for up to builderMaxPeek closest empty
// blueprint cells so the player can visually inspect the solid structure on the terrain.
func (m *AutoBuilder) enablePeek(ctx Ctx, w *World) (int, error) {
	if err := m.clearPeek(ctx); err != nil {
		return 0, err
	}
	if ctx == nil || w == nil || m.blueprint == nil || w.Self.Dimension != m.originDim {
		return 0, nil
	}
	type peekCand struct {
		pos         mcstructure.Pos
		ghost, real uint32
		dist2       float32
	}
	eye := w.Self.Pos
	m.peekPending = make(map[mcstructure.Pos]int)
	var cands []peekCand
	consider := func(pos mcstructure.Pos, idx int) {
		ghost, real, show, loaded := m.peekCell(w, pos, idx)
		if !loaded {
			m.peekPending[pos] = idx
			return
		}
		if !show {
			return
		}
		dx := float32(pos.X) + 0.5 - eye.X()
		dy := float32(pos.Y) + 0.5 - eye.Y()
		dz := float32(pos.Z) + 0.5 - eye.Z()
		d2 := dx*dx + dy*dy + dz*dz
		if idx < 0 && d2 < builderPeekAirKeepout2 {
			return // never hollow out the ground the player stands on
		}
		cands = append(cands, peekCand{pos: pos, ghost: ghost, real: real, dist2: d2})
	}
	for i, b := range m.blueprint.Blocks {
		if !m.scoped(b) || m.skipCells[b.Pos] || !m.matchesFilter(w, b) || b.ExactHash == 0 {
			continue
		}
		consider(b.Pos, i)
	}
	// Authored air: show it as air, so terrain and trees inside the footprint stop hiding the build.
	if m.structure != nil && m.job != nil && normalizeBuilderFilter(m.filterBlock.Value) == "" {
		m.structure.ForEachAir(func(src mcstructure.Pos) bool {
			local := m.structure.TransformLocal(src, m.rotation, m.mirror)
			pos := mcstructure.Pos{X: m.origin.X + local.X, Y: m.origin.Y + local.Y, Z: m.origin.Z + local.Z}
			if m.selectedLocal(local) && !m.skipCells[pos] {
				consider(pos, -1)
			}
			return true
		})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].dist2 < cands[j].dist2 })
	if len(cands) > builderMaxPeek {
		cands = cands[:builderMaxPeek]
	}
	if m.peeked == nil {
		m.peeked = make(map[mcstructure.Pos]uint32, len(cands))
	}
	if m.peekGhost == nil {
		m.peekGhost = make(map[mcstructure.Pos]uint32, len(cands))
	}
	for _, c := range cands {
		if err := m.sendPeekGhost(ctx, c.pos, c.ghost, c.real); err != nil {
			return len(m.peeked), err
		}
	}
	m.peeking = true
	return len(m.peeked), nil
}

// peekCell decides what solid peek shows at one planned cell: blueprint block idx, or
// authored air when idx < 0. loaded is false while the proxy has no chunk data there.
// Cells already matching the plan are not shown; cells blocked by terrain are, so the
// whole structure is visible instead of only the parts that float in open air.
func (m *AutoBuilder) peekCell(w *World, pos mcstructure.Pos, idx int) (ghost, real uint32, show, loaded bool) {
	if idx >= 0 {
		b := m.blueprint.Blocks[idx]
		cs, rid, _ := m.classifyWorldCell(w, b)
		return b.ExactHash, rid, cs != cellDone && cs != cellUnloaded, cs != cellUnloaded
	}
	ok, rid, name := m.blockInfoAt(w, pos)
	if !ok {
		return 0, 0, false, false
	}
	isAir := rid == builderAirHash || name == "minecraft:air" || name == "minecraft:cave_air" || name == "minecraft:void_air"
	return builderAirHash, rid, !isAir, true
}

func (m *AutoBuilder) sendPeekGhost(ctx Ctx, pos mcstructure.Pos, ghost, real uint32) error {
	if err := ctx.SendToClient(&packet.UpdateBlock{
		Position:          protocol.BlockPos{pos.X, pos.Y, pos.Z},
		NewBlockRuntimeID: ghost,
		Flags:             packet.BlockUpdateNetwork,
	}); err != nil {
		return err
	}
	m.peeked[pos] = real
	m.peekGhost[pos] = ghost
	return nil
}

// clearPeek restores every client-side ghost block sent by enablePeek back to the real world block.
func (m *AutoBuilder) clearPeek(ctx Ctx) error {
	wasPeeking := m.peeking || len(m.peeked) > 0
	m.peeking = false
	if !wasPeeking {
		return nil
	}
	if ctx != nil {
		for pos, realRID := range m.peeked {
			if err := ctx.SendToClient(&packet.UpdateBlock{
				Position:          protocol.BlockPos{pos.X, pos.Y, pos.Z},
				NewBlockRuntimeID: realRID,
				Flags:             packet.BlockUpdateNetwork,
				Layer:             0,
			}); err != nil {
				delete(m.peeked, pos)
				return err
			}
			delete(m.peeked, pos)
		}
	}
	clear(m.peeked)
	clear(m.peekGhost)
	clear(m.peekStale)
	clear(m.peekPending)
	return nil
}

// markPeekStale notes that the server re-sent chunk column (cx, cz): the client replaced
// any ghost blocks in it with the real terrain.
func (m *AutoBuilder) markPeekStale(cx, cz int32) {
	if m.peekStale == nil {
		m.peekStale = map[[2]int32]bool{}
	}
	m.peekStale[[2]int32{cx, cz}] = true
}

// redrawStalePeek re-sends the ghost blocks of columns the server re-sent. It runs on the
// tick after the chunk data, so the ghosts reach the client after the terrain they cover.
func (m *AutoBuilder) redrawStalePeek(ctx Ctx, w *World) {
	if len(m.peekStale) == 0 {
		return
	}
	if !m.peeking || ctx == nil {
		clear(m.peekStale)
		return
	}
	for pos, ghost := range m.peekGhost {
		if !m.peekStale[[2]int32{pos.X >> 4, pos.Z >> 4}] {
			continue
		}
		if err := ctx.SendToClient(&packet.UpdateBlock{
			Position:          protocol.BlockPos{pos.X, pos.Y, pos.Z},
			NewBlockRuntimeID: ghost,
			Flags:             packet.BlockUpdateNetwork,
		}); err != nil {
			return // keep the columns stale and retry next tick
		}
	}
	// Cells whose chunk was not loaded when peek was enabled get drawn as their column arrives.
	for pos, idx := range m.peekPending {
		if !m.peekStale[[2]int32{pos.X >> 4, pos.Z >> 4}] {
			continue
		}
		ghost, real, show, loaded := m.peekCell(w, pos, idx)
		if !loaded {
			continue
		}
		delete(m.peekPending, pos)
		if !show || len(m.peeked) >= builderMaxPeek {
			continue
		}
		if err := m.sendPeekGhost(ctx, pos, ghost, real); err != nil {
			return
		}
	}
	clear(m.peekStale)
}

func builderPackID(ns uint64, dim, x, y, z int32) uint64 {
	ux := uint64(uint32(x)) & 0x7FFFF
	uy := uint64(uint32(y+256)) & 0x7FF
	uz := uint64(uint32(z)) & 0xFFFF
	ud := uint64(uint32(dim+1)) & 0x3
	return ns | ((ud << 46) | (ux << 27) | (uy << 16) | uz)
}

func builderSendShapesBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	if ctx == nil || len(shapes) == 0 {
		return nil
	}
	for i := 0; i < len(shapes); i += builderMaxPerPk {
		end := min(i+builderMaxPerPk, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
