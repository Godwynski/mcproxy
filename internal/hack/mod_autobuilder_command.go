package hack

import (
	"fmt"
	"strconv"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
)

// The .build command and the status line.

func (m *AutoBuilder) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return ctx.Say(m.statusLine(w))
	}
	sub := strings.ToLower(args[0])
	if m.job != nil {
		switch sub {
		case "start", "resume", "stop", "pause", "preview", "restart", "verify":
			if err := m.controlJob(ctx, w, BuilderCommand{Action: sub}); err != nil {
				return ctx.Say("AutoBuild: " + err.Error())
			}
			return ctx.Say(m.statusLine(w))
		case "load", "here", "origin", "move", "rotate", "mirror", "layer", "clear":
			return ctx.Say("The launcher holds an AutoBuild job. Change its structure or position there (Jobs > AutoBuild).")
		}
	}
	switch sub {
	case "help":
		return ctx.Say("AutoBuild commands, each after .build:\n" +
			"Choose: list, load <name> [here], clear\n" +
			"Place: here, origin <x> <y> <z>, move <dx> <dy> <dz>, rotate [cw|ccw|deg], mirror [none|x|z]\n" +
			"Run: preview, start, stop, status, mode [manual|semi] (walking and chests need a launcher job)\n" +
			"Check: look, mats, missing, layer [auto|single|all|+|-|n], filter [held|all|<block>]\n" +
			"On or off: labels, autoselect, airplace, realmsafe, night, replace, terrain")

	case "look":
		if m.blueprint == nil || w == nil {
			return ctx.Say("AutoBuild: load a structure first (.build load <file>)")
		}
		focus, cs, ok := m.lookAtBlueprintCell(w)
		if !ok {
			return ctx.Say("AutoBuild: look directly at a highlighted blueprint block within 8 blocks.")
		}
		hint := formatBuilderBlockHint(focus)
		invNote := "missing" + m.chestHintFor(w, focus.ItemName)
		if hb := findHotbarItemForBlock(w, focus); hb >= 0 {
			invNote = fmt.Sprintf("hotbar slot %d", hb+1)
		} else if main := findMainInvItemForBlock(w, focus); main >= 0 {
			invNote = fmt.Sprintf("inventory slot %d", main+1)
		}
		stateNote := "place"
		if cs == cellWrong {
			_, _, found := m.blockInfoAt(w, focus.Pos)
			stateNote = fmt.Sprintf("replace %s", strings.TrimPrefix(found, "minecraft:"))
		} else if cs == cellNeedsMore {
			stateNote = "2nd slab"
		}
		return ctx.Say(fmt.Sprintf("AutoBuild at %d %d %d: %s [%s | %s]", focus.Pos.X, focus.Pos.Y, focus.Pos.Z, hint, stateNote, invNote))

	case "mode":
		if len(args) < 2 {
			cur := m.mode.Value
			if m.job != nil {
				cur = m.job.Config.Mode
			}
			return ctx.Say("AutoBuild mode = " + cur)
		}
		arg := strings.ToLower(args[1])
		if m.job != nil {
			if err := m.controlJob(ctx, w, BuilderCommand{Action: "set_mode", Mode: arg}); err != nil {
				return ctx.Say("AutoBuild: " + err.Error())
			}
			return ctx.Say("AutoBuild mode = " + m.job.Config.Mode)
		}
		switch arg {
		case "manual", "preview":
			_ = m.mode.Set("preview")
		case "semi", "build":
			_ = m.mode.Set("build")
		default:
			return ctx.Say("Usage: .build mode <manual|semi>. Automatic and full (it walks and uses chests) need a job in the launcher (Jobs > AutoBuild).")
		}
		m.dirty = true
		return ctx.Say("AutoBuild mode = " + m.mode.Value)

	case "night":
		if len(args) >= 2 {
			_ = m.allowNight.Set(args[1])
		} else {
			m.allowNight.Value = !m.allowNight.Value
		}
		if m.job != nil {
			m.job.Config.AllowNight = m.allowNight.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuild build at night " + onOff(m.allowNight.Value))

	case "replace":
		if m.job == nil {
			return ctx.Say("AutoBuild: configure a job in Jobs, AutoBuild to enable block replacement.")
		}
		if len(args) >= 2 {
			m.job.Config.Replace = strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true")
		} else {
			m.job.Config.Replace = !m.job.Config.Replace
		}
		m.repairing = m.job.Config.Replace && m.job.Config.Mode != "manual"
		_ = m.checkpoint()
		return ctx.Say("AutoBuild replace conflicts " + onOff(m.job.Config.Replace))

	case "terrain":
		if m.job == nil {
			return ctx.Say("AutoBuild: configure a job in Jobs, AutoBuild to enable terrain clearing.")
		}
		if len(args) >= 2 {
			m.job.Config.Terrain = strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true")
		} else {
			m.job.Config.Terrain = !m.job.Config.Terrain
		}
		_ = m.checkpoint()
		return ctx.Say("AutoBuild terrain clearing " + onOff(m.job.Config.Terrain))

	case "filter":
		if len(args) < 2 {
			cur := normalizeBuilderFilter(m.filterBlock.Value)
			if cur == "" {
				cur = "all"
			}
			return ctx.Say("AutoBuild block filter = " + cur + " (.build filter <held|all|<block>>)")
		}
		norm := normalizeBuilderFilter(strings.Join(args[1:], " "))
		m.filterBlock.Value = norm
		m.dirty = true
		m.hasEval = false
		m.layerEval = 0
		if m.job != nil {
			m.job.Config.FilterBlock = norm
			_ = m.checkpoint()
		}
		if norm == "" {
			norm = "all"
		}
		return ctx.Say("AutoBuild block filter = " + norm)

	case "labels":
		if len(args) >= 2 {
			_ = m.showLabels.Set(args[1])
		} else {
			m.showLabels.Value = !m.showLabels.Value
		}
		m.dirty = true
		m.hasEval = false
		if m.job != nil {
			m.job.Config.Labels = m.showLabels.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuild block labels " + onOff(m.showLabels.Value))

	case "autoselect":
		if len(args) >= 2 {
			_ = m.autoSelect.Set(args[1])
		} else {
			m.autoSelect.Value = !m.autoSelect.Value
		}
		if m.job != nil {
			m.job.Config.AutoSelect = m.autoSelect.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuild manual auto-select " + onOff(m.autoSelect.Value))

	case "airplace":
		if len(args) >= 2 {
			_ = m.airPlace.Set(args[1])
		} else {
			m.airPlace.Value = !m.airPlace.Value
		}
		if m.job != nil {
			m.job.Config.AirPlace = m.airPlace.Value
			_ = m.checkpoint()
		}
		m.dirty, m.hasEval = true, false
		return ctx.Say("AutoBuild air place " + onOff(m.airPlace.Value))

	case "realmsafe":
		if len(args) >= 2 {
			_ = m.realmSafe.Set(args[1])
		} else {
			m.realmSafe.Value = !m.realmSafe.Value
		}
		if m.job != nil {
			m.job.Config.RealmSafe = m.realmSafe.Value
			_ = m.checkpoint()
		}
		return ctx.Say("AutoBuild Realm-safe timing " + onOff(m.realmSafe.Value))

	case "list":
		files := m.listStructureFiles()
		if len(files) == 0 {
			return ctx.Say("No structures yet. Import a .mcstructure file in the launcher (Jobs > AutoBuild).")
		}
		return ctx.Say("Structures: " + strings.Join(files, ", ") + ". Say .build load <name>.")

	case "load":
		if len(args) < 2 {
			return ctx.Say("Usage: .build load <file> [here]")
		}
		anchorHere := false
		nameParts := args[1:]
		if len(nameParts) > 1 && strings.EqualFold(nameParts[len(nameParts)-1], "here") {
			anchorHere = true
			nameParts = nameParts[:len(nameParts)-1]
		}
		fileArg := strings.Join(nameParts, " ")
		if err := m.loadStructureFile(fileArg, w, anchorHere || !m.hasOrigin); err != nil {
			return ctx.Say("§cAutoBuild:§r " + err.Error())
		}
		var top []string
		for i, mat := range m.computeMaterialSummaries(w) {
			if i >= 5 {
				break
			}
			top = append(top, fmt.Sprintf("%s %s", strings.TrimPrefix(mat.ItemName, "minecraft:"), mcstructure.FormatStackCount(mat.Needed)))
		}
		skipMsg := ""
		if m.structure.Skipped > 0 {
			skipMsg = fmt.Sprintf(", skipped %d non-survival", m.structure.Skipped)
		}
		return ctx.Say(fmt.Sprintf("AutoBuild loaded %s (%dx%dx%d, %d blocks%s) at %d %d %d. Top mats: %s",
			m.displayName(), m.blueprint.Size[0], m.blueprint.Size[1], m.blueprint.Size[2],
			len(m.blueprint.Blocks), skipMsg, m.origin.X, m.origin.Y, m.origin.Z, strings.Join(top, ", ")))

	case "here":
		if m.structure == nil {
			return ctx.Say("AutoBuild: load a structure first (.build load <file>)")
		}
		m.anchorAtPlayer(w)
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuild origin set to %d %d %d", m.origin.X, m.origin.Y, m.origin.Z))

	case "origin":
		if len(args) < 4 {
			return ctx.Say("Usage: .build origin <x> <y> <z>")
		}
		x, err1 := strconv.Atoi(args[1])
		y, err2 := strconv.Atoi(args[2])
		z, err3 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil || err3 != nil {
			return ctx.Say("Usage: .build origin <x> <y> <z>")
		}
		m.origin = mcstructure.Pos{X: int32(x), Y: int32(y), Z: int32(z)}
		if w != nil {
			m.originDim = w.Self.Dimension
		}
		m.hasOrigin = true
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuild origin set to %d %d %d", m.origin.X, m.origin.Y, m.origin.Z))

	case "move":
		if len(args) < 4 {
			return ctx.Say("Usage: .build move <dx> <dy> <dz>")
		}
		dx, err1 := strconv.Atoi(args[1])
		dy, err2 := strconv.Atoi(args[2])
		dz, err3 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil || err3 != nil {
			return ctx.Say("Usage: .build move <dx> <dy> <dz>")
		}
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
		}
		m.origin.X += int32(dx)
		m.origin.Y += int32(dy)
		m.origin.Z += int32(dz)
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuild moved origin to %d %d %d", m.origin.X, m.origin.Y, m.origin.Z))

	case "rotate":
		if len(args) < 2 || strings.EqualFold(args[1], "cw") {
			m.rotation = mcstructure.NormalizeRotation(m.rotation + 90)
		} else if strings.EqualFold(args[1], "ccw") {
			m.rotation = mcstructure.NormalizeRotation(m.rotation - 90)
		} else {
			deg, err := strconv.Atoi(args[1])
			if err != nil {
				return ctx.Say("Usage: .build rotate [0|90|180|270|cw|ccw]")
			}
			m.rotation = mcstructure.NormalizeRotation(deg)
		}
		m.rebuildBlueprint()
		return ctx.Say(fmt.Sprintf("AutoBuild rotation = %d°", m.rotation))

	case "mirror":
		if len(args) < 2 {
			switch m.mirror {
			case "none":
				m.mirror = "x"
			case "x":
				m.mirror = "z"
			default:
				m.mirror = "none"
			}
		} else {
			m.mirror = mcstructure.NormalizeMirror(args[1])
		}
		m.rebuildBlueprint()
		return ctx.Say("AutoBuild mirror = " + m.mirror)

	case "layer":
		if len(args) < 2 {
			return ctx.Say(fmt.Sprintf("AutoBuild layer mode=%s layer=%d", m.layerMode.Value, m.activeLayer))
		}
		arg := strings.ToLower(args[1])
		switch arg {
		case "auto", "single", "all":
			_ = m.layerMode.Set(arg)
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuild layer mode = %s (layer %d)", m.layerMode.Value, m.activeLayer))
		case "+", "up":
			m.activeLayer++
			if m.blueprint != nil && int(m.activeLayer) >= len(m.blueprint.Layers) {
				m.activeLayer = max(0, int32(len(m.blueprint.Layers)-1))
			}
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuild layer = %d (single mode)", m.activeLayer))
		case "-", "down":
			m.activeLayer = max(0, m.activeLayer-1)
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuild layer = %d (single mode)", m.activeLayer))
		default:
			n, err := strconv.Atoi(arg)
			if err != nil || n < 0 {
				return ctx.Say("Usage: .build layer [auto|single|all|+|-|<n>]")
			}
			m.activeLayer = int32(n)
			if m.blueprint != nil && int(m.activeLayer) >= len(m.blueprint.Layers) {
				m.activeLayer = max(0, int32(len(m.blueprint.Layers)-1))
			}
			_ = m.layerMode.Set("single")
			m.dirty = true
			return ctx.Say(fmt.Sprintf("AutoBuild layer = %d (single mode)", m.activeLayer))
		}

	case "mats", "materials", "missing":
		if m.blueprint == nil {
			return ctx.Say("AutoBuild: load a structure first (.build load <file>)")
		}
		mats := m.computeMaterialSummaries(w)
		if len(mats) == 0 {
			return ctx.Say("AutoBuild: all blueprint blocks are already placed!")
		}
		onlyMissing := sub == "missing"
		var lines []string
		for _, mat := range mats {
			if onlyMissing && mat.Missing == 0 {
				continue
			}
			short := strings.TrimPrefix(mat.ItemName, "minecraft:")
			if mat.Missing > 0 {
				hint := m.chestHintFor(w, mat.ItemName)
				lines = append(lines, fmt.Sprintf("%s need %s (have %d, missing %s)%s",
					short, mcstructure.FormatStackCount(mat.Needed), mat.Have, mcstructure.FormatStackCount(mat.Missing), hint))
			} else {
				lines = append(lines, fmt.Sprintf("%s need %s (OK)", short, mcstructure.FormatStackCount(mat.Needed)))
			}
			if len(lines) >= 8 {
				break
			}
		}
		if len(lines) == 0 {
			return ctx.Say("AutoBuild: you have all required materials in inventory!")
		}
		return ctx.Say("AutoBuild materials:\n" + strings.Join(lines, "\n"))

	case "preview":
		if m.structure == nil {
			return ctx.Say("AutoBuild: load a structure first (.build load <file>)")
		}
		_ = m.mode.Set("preview")
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
			m.rebuildBlueprint()
		}
		m.setEnabled(true)
		m.dirty = true
		return ctx.Say(fmt.Sprintf("AutoBuild preview §aON§r (%s at %d,%d,%d)", m.displayName(), m.origin.X, m.origin.Y, m.origin.Z))

	case "start":
		if m.structure == nil {
			return ctx.Say("AutoBuild: load a structure first (.build load <file>)")
		}
		if w != nil && !builderSurvival(w) {
			return ctx.Say(fmt.Sprintf("§cAutoBuild:§r survival mode only (current gamemode %d); use .build preview to inspect", w.Self.GameMode))
		}
		_ = m.mode.Set("build")
		if !m.hasOrigin {
			m.anchorAtPlayer(w)
			m.rebuildBlueprint()
		}
		m.resetTransient(w)
		m.completedAnnounced = false
		m.setEnabled(true)
		return ctx.Say(fmt.Sprintf("AutoBuild §aON§r — building %s (%d blocks) at %d %d %d rot=%d° mirror=%s",
			m.displayName(), len(m.blueprint.Blocks), m.origin.X, m.origin.Y, m.origin.Z, m.rotation, m.mirror))

	case "stop", "pause":
		m.setEnabled(false)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		_ = m.clearHologram(ctx)
		m.clearHUD(w)
		return ctx.Say("AutoBuild §cOFF§r (blueprint kept loaded).")

	case "clear":
		m.setEnabled(false)
		m.releaseBorrowedSlot(ctx, w)
		m.resetTransient(w)
		m.unloadBlueprint()
		_ = m.clearHologram(ctx)
		m.clearHUD(w)
		return ctx.Say("AutoBuild cleared.")

	default:
		return ctx.Say("Usage: .build <list|load|here|origin|move|rotate|mirror|layer|filter|labels|autoselect|airplace|realmsafe|mats|missing|preview|start|stop|clear|status>")
	}
}

func (m *AutoBuilder) statusLine(w *World) string {
	if m.blueprint == nil {
		return fmt.Sprintf("AutoBuild %s: no structure loaded. Use .build load <file>.", onOff(m.Enabled()))
	}
	var eye mgl32.Vec3
	if w != nil {
		eye = w.Self.Pos
	}
	st := m.computeStats(w, eye)
	line := fmt.Sprintf("AutoBuild %s: %s at %d, %d, %d · %d of %d placed", onOff(m.Enabled()), m.displayName(), m.origin.X, m.origin.Y, m.origin.Z, st.done, st.total)
	if st.wrong > 0 {
		line += fmt.Sprintf(" · %d wrong", st.wrong)
	}
	if m.rotation != 0 {
		line += fmt.Sprintf(" · turned %d°", m.rotation)
	}
	if m.mirror != "none" {
		line += " · mirrored " + m.mirror
	}
	if m.layerMode.Value != "all" {
		line += fmt.Sprintf(" · layer %d", m.activeLayer)
	}
	if m.mode.Value == "preview" {
		line += " · preview only"
	}
	if w != nil && !builderSurvival(w) {
		line += " · not in survival"
	}
	return line
}
