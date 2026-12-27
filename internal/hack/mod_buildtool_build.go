package hack

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
)

// Handing plans to AutoBuild, undo and redo, saving, and the state for the web page.

const toolDraftAge = time.Hour // unused drafts older than this go

var toolJobNames = map[string]string{"area": "area mining", "miner": "the miner", "automine": "Auto Mine", "place": "Auto Place",
	"tunnel": "Auto Tunnel", "tunnel3x3": "Auto Tunnel", "surface": "the way to the surface", "move": "a walk", "elytra": "the elytra flight",
	"build": "AutoBuild", "organize": "the Organizer"}

func jobTitle(b *AutoBuilder) string { return strings.TrimSuffix(b.displayName(), ".mcstructure") }

// ready says why no job can start now.
func (m *BuildTool) ready(w *World) (*AutoBuilder, error) {
	b := m.builder()
	switch {
	case b == nil:
		return nil, errors.New("AutoBuild is unavailable")
	case b.jobLibrary.Dir == "":
		return nil, errors.New("there is no folder for plans yet, join a world first")
	case !builderSurvival(w) || w.Self.Dead:
		return nil, errors.New("you must be alive and in Survival mode to build")
	case m.building():
		return nil, fmt.Errorf("AutoBuild still works on %s. Stop it first", jobTitle(b))
	}
	for _, id := range m.mgr.taskJobsLocked() {
		name := toolJobNames[id]
		if name == "" {
			name = id
		}
		return nil, fmt.Errorf("%s is still running. Stop it first", name)
	}
	return b, nil
}

// confirmed is true for the second press of the same action within ten seconds; the first one says why.
func (m *BuildTool) confirmed(cmd BuildToolCommand, why string) bool {
	if cmd.Confirm || m.asked == cmd.Action && m.why == why && time.Now().Before(m.till) {
		m.asked = ""
		return true
	}
	m.asked, m.why, m.till = cmd.Action, why, time.Now().Add(toolConfirmTime)
	m.message = why + " Press again to go on."
	return false
}

func (m *BuildTool) build(ctx Ctx, w *World, cmd BuildToolCommand) error {
	b, err := m.ready(w)
	switch {
	case err != nil:
		return err
	case m.tool == toolCopy:
		return errors.New("Copy builds nothing. Choose Paste")
	case m.a == nil:
		return errors.New("set a point first")
	case m.b == nil && !toolNeedsOnePoint(m.tool):
		return errors.New("set the second point first")
	}
	plan := m.makePlan(w, *m.a, m.b)
	if plan.err != nil {
		return plan.err
	}
	if len(plan.job) == 0 {
		if len(plan.warnings) > 0 {
			return errors.New("nothing of it can be built: " + strings.TrimSuffix(plan.warnings[0], "."))
		}
		return errors.New("all of it stands already")
	}
	if why := replacesJob(b); why != "" && !m.confirmed(cmd, why) {
		return nil
	}
	if err := m.start(ctx, w, b, plan, toolTitle(m.tool)+" "+sizeText(plan.lo, plan.hi)); err != nil {
		return err
	}
	m.message = "Building " + jobTitle(b) + ". " + plan.says()
	if m.walk.Value {
		m.message += " AutoBuild walks by itself."
	} else {
		m.message += " Walk along and it places the blocks near you."
	}
	m.a, m.b = nil, nil
	return nil
}

// replacesJob warns about an unfinished build that a new job would push out.
func replacesJob(b *AutoBuilder) string {
	if b.job != nil && (b.job.State == "paused" || b.job.State == "stopped") {
		return "This ends the unfinished build " + jobTitle(b) + "."
	}
	return ""
}

// says tells what a plan does, and what it does not.
func (p *toolPlan) says() string {
	parts := []string{Count(p.blocks, "block") + " to place."}
	if p.breaks > 0 {
		parts = append(parts, "It breaks "+Count(p.breaks, "block")+".")
	}
	var missing []string
	for _, row := range p.materials {
		if row.Missing > 0 {
			missing = append(missing, fmt.Sprintf("%d %s", row.Missing, plainName(row.ItemName)))
		}
	}
	if len(missing) > 0 {
		parts = append(parts, "You still need "+strings.Join(missing, ", ")+".")
	}
	return strings.Join(append(parts, p.warnings...), " ")
}

// start stores the plan as a draft and starts it as an AutoBuild job.
func (m *BuildTool) start(ctx Ctx, w *World, b *AutoBuilder, plan toolPlan, name string) error {
	raw, corner, err := mcstructure.EncodeCells(plan.job)
	if err != nil {
		return err
	}
	entry, err := b.jobLibrary.ImportDraft(name+".mcstructure", raw)
	if err != nil {
		return err
	}
	cfg := DefaultBuilderConfig()
	if b.job != nil && b.job.Config.Dimension == w.Self.Dimension { // the player's supplies and care settings
		cfg = b.job.Config
	}
	cfg.StructureID, cfg.Anchor, cfg.LocalAnchor, cfg.Dimension = entry.ID, corner, mcstructure.Pos{}, w.Self.Dimension
	cfg.Rotation, cfg.Mirror, cfg.Layer, cfg.Region = 0, "none", nil, nil
	cfg.Substitutions, cfg.FilterBlock, cfg.Gather, cfg.AllowWater = nil, "", nil, false
	cfg.Replace, cfg.Terrain = plan.replace, plan.terrain
	cfg.Mode = "semi"
	if m.walk.Value {
		cfg.Mode = "automatic"
	}
	if err := b.controlJob(ctx, w, BuilderCommand{Action: "configure", Config: &cfg}); err != nil {
		return err
	}
	if err := b.controlJob(ctx, w, BuilderCommand{Action: "start"}); err != nil {
		return err
	}
	m.removeOldDrafts(b)
	return nil
}

// removeOldDrafts deletes drafts that no saved job of any world or player needs. When a job file cannot be
// read it deletes nothing.
func (m *BuildTool) removeOldDrafts(b *AutoBuilder) {
	keep := []string{b.job.Config.StructureID}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(b.jobPath), "*.json"))
	for _, path := range files {
		if b.jobPath == "" || strings.HasSuffix(path, ".undo.json") {
			continue
		}
		var job struct {
			Config struct {
				StructureID string `json:"structure_id"`
			} `json:"config"`
		}
		raw, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(raw, &job)
		}
		if err != nil {
			slog.Warn("old drafts stay: a build job cannot be read", "err", err)
			return
		}
		keep = append(keep, job.Config.StructureID)
	}
	if _, err := b.jobLibrary.RemoveDrafts(keep, time.Now().Add(-toolDraftAge)); err != nil {
		slog.Warn("old drafts could not be removed", "err", err)
	}
}

func (m *BuildTool) stopJob(ctx Ctx, w *World) error {
	if !m.building() {
		return errors.New("nothing is being built")
	}
	b := m.builder()
	m.message = "Stopped " + jobTitle(b) + "."
	return b.controlJob(ctx, w, BuilderCommand{Action: "stop"})
}

func (m *BuildTool) save(w *World, name string) error {
	b := m.builder()
	if b == nil {
		return errors.New("AutoBuild is unavailable")
	}
	if name = strings.TrimSpace(name); name == "" {
		return errors.New("give the plan a name")
	}
	cells := m.clip
	if m.tool != toolCopy && m.tool != toolPaste {
		if m.a == nil || m.b == nil && !toolNeedsOnePoint(m.tool) {
			return errors.New("set the points of the plan first")
		}
		plan := m.makePlan(w, *m.a, m.b)
		if plan.err != nil {
			return plan.err
		}
		cells = plan.cells
	}
	if len(cells) == 0 {
		return errors.New("copy something first")
	}
	raw, _, err := mcstructure.EncodeCells(cells)
	if err != nil {
		return err
	}
	entry, err := b.jobLibrary.Import(strings.TrimSuffix(name, ".mcstructure")+".mcstructure", raw)
	if err != nil {
		return err
	}
	m.message = "It is in the library as " + strings.TrimSuffix(entry.Name, ".mcstructure") + "."
	return nil
}

// ---- undo and redo ----

func (m *BuildTool) undo(ctx Ctx, w *World, cmd BuildToolCommand) error {
	redo := cmd.Action == "redo"
	b, err := m.ready(w)
	if err != nil {
		return err
	}
	r := b.journal.next(redo, cmd.ID)
	switch {
	case r == nil:
		return errors.New("there is nothing to " + cmd.Action)
	case r.Dimension != w.Self.Dimension:
		return errors.New("that was built in another dimension, go there first")
	}
	plan, lost, err := undoPlan(w, r, redo)
	if err != nil {
		return err
	}
	if len(plan.job) == 0 {
		if len(lost) > 0 {
			return errors.New("nothing of it can be changed: " + strings.TrimSuffix(lost[0], "."))
		}
		r.Undone, b.journal.dirty = !redo, true
		m.message = "There is nothing left to do for " + r.Name + "."
		return b.journal.save(true)
	}
	verb := map[bool]string{false: "Undo", true: "Redo"}[redo]
	if why := replacesJob(b); why != "" {
		if b.job != nil && buildJobKey(b.job.Config) == r.Key {
			why = "" // it is that very build
		} else {
			lost = append([]string{why}, lost...)
		}
	}
	says := verb + " " + r.Name + ". " + plan.says()
	if len(lost) > 0 {
		says += " " + strings.Join(lost, " ")
		if !m.confirmed(cmd, says) {
			return nil
		}
	}
	if err := m.start(ctx, w, b, plan, verb+" "+r.Name); err != nil {
		return err
	}
	r.Undone, r.Replay, b.journal.dirty = !redo, buildJobKey(b.job.Config), true
	m.message = says
	return b.journal.save(true)
}

// undoPlan turns the cells of a build that still hold what it left there back into what they were, or for
// redo the other way round. lost tells the player what will not come back.
func undoPlan(w *World, r *buildRecord, redo bool) (plan toolPlan, lost []string, err error) {
	at := worldBlocks(w)
	var cells []mcstructure.Cell
	changed, fallen, plants, liquids, far := 0, 0, 0, 0, 0
	silk := map[string]bool{}
	for pos, c := range r.cells {
		from, to := c.after, c.before
		if redo {
			from, to = to, from
		}
		now, nowStates, loaded := at(pos)
		if !loaded {
			far++
			continue
		}
		fromName, fromStates, _ := mcstructure.VanillaState(from)
		toName, toStates, known := mcstructure.VanillaState(to)
		id := mcstructure.HashBlockState(now, nowStates)
		if w.BlockIDAt != nil {
			id, _ = w.BlockIDAt(pos.X, pos.Y, pos.Z)
		}
		gone := !known || mcstructure.IsReplaceableBlock(toName)
		switch {
		case id == to || mcstructure.SameWhenPlaced(id, toName, toStates):
			continue // it is like that already
		case id == from || mcstructure.SameWhenPlaced(id, fromName, fromStates):
		case mcstructure.IsReplaceableBlock(now) && mcstructure.IsReplaceableBlock(fromName): // grass grew, water came
		default:
			if miner.Classify(fromName) == miner.Falling && mcstructure.IsReplaceableBlock(now) {
				fallen++
			} else if !gone || !mcstructure.IsReplaceableBlock(now) {
				changed++
			}
			continue
		}
		if gone {
			switch {
			case mcstructure.Fluid(toName) != "":
				liquids++
			case !isAirBlock(toName):
				plants++
			}
			cells = append(cells, mcstructure.Cell{Pos: pos, Name: "minecraft:air"})
			continue
		}
		if needsSilkTouch(toName) {
			silk[toName] = true
		}
		cells = append(cells, mcstructure.Cell{Pos: pos, Name: toName, States: toStates})
	}
	if far > 0 {
		return plan, nil, errors.New("part of that build is not loaded yet, go closer and try again")
	}
	slices.SortFunc(cells, func(a, b mcstructure.Cell) int {
		for _, d := range [...]int32{a.Pos.Y - b.Pos.Y, a.Pos.Z - b.Pos.Z, a.Pos.X - b.Pos.X} {
			if d != 0 {
				return int(d)
			}
		}
		return 0
	})
	plan = finishPlan(w, cells, true)
	lost, plan.warnings = plan.warnings, nil
	say := func(n int, text string) {
		if n > 0 {
			lost = append(lost, Count(n, "place")+" "+text)
		}
	}
	say(changed, "changed since and stay as they are.")
	say(fallen, "held sand or gravel that fell: take it away by hand.")
	say(liquids, "had water or lava, which does not come back.")
	say(plants, "had plants or snow, which do not come back.")
	if r.Cut {
		lost = append(lost, "That build was too big to remember all of it, so part of it stays.")
	}
	var short []string
	for _, row := range plan.materials {
		if row.Missing > 0 {
			text := fmt.Sprintf("%d %s", row.Missing, plainName(row.ItemName))
			if silk[row.ItemName] {
				text += " (only a tool with Silk Touch gives it)"
			}
			short = append(short, text)
		}
	}
	if len(short) > 0 {
		lost = append(lost, "You do not carry "+strings.Join(short, ", ")+": the job waits for them.")
	}
	return plan, lost, nil
}

// needsSilkTouch reports blocks that give something else, or nothing, when they are broken.
func needsSilkTouch(name string) bool {
	base := strings.TrimPrefix(name, "minecraft:")
	switch base {
	case "stone", "deepslate", "grass_block", "mycelium", "podzol", "crimson_nylium", "warped_nylium", "ice", "packed_ice", "blue_ice", "glowstone",
		"sea_lantern", "clay", "bookshelf", "ender_chest", "melon_block", "gilded_blackstone", "snow", "turtle_egg", "sculk", "bee_nest", "campfire":
		return true
	}
	return strings.HasSuffix(base, "_ore") || strings.HasSuffix(base, "glass") || strings.HasSuffix(base, "glass_pane") ||
		strings.HasSuffix(base, "leaves") || strings.Contains(base, "coral")
}

// ---- state ----

// BuildToolStatus is what the web page shows.
type BuildToolStatus struct {
	Enabled bool             `json:"enabled"`
	Tool    string           `json:"tool"`
	Tools   []string         `json:"tools"`
	A       *mcstructure.Pos `json:"a,omitempty"` // the two points
	B       *mcstructure.Pos `json:"b,omitempty"`
	Hint    string           `json:"hint"` // what to do next
	Options BuildToolOptions `json:"options"`
	Held    string           `json:"held,omitempty"` // the block shapes are planned with

	Plan      *BuildToolPlan `json:"plan,omitempty"`
	Clipboard *BuildToolSize `json:"clipboard,omitempty"`
	Job       *BuildToolJob  `json:"job,omitempty"`
	Undo      []BuildToolRun `json:"undo"` // newest first

	Message string `json:"message,omitempty"` // the answer to the last action
	Confirm string `json:"confirm,omitempty"` // the action that waits for a second press
}

type BuildToolPlan struct {
	Min       mcstructure.Pos               `json:"min"`
	Size      [3]int32                      `json:"size"`
	Blocks    int                           `json:"blocks"` // to place
	Done      int                           `json:"done"`   // right already
	Breaks    int                           `json:"breaks"`
	Materials []mcstructure.MaterialSummary `json:"materials"`
	Warnings  []string                      `json:"warnings"`
	Error     string                        `json:"error,omitempty"`
	Rough     bool                          `json:"rough,omitempty"` // only the size is known until the last point is set
	Following bool                          `json:"following,omitempty"`
}

type BuildToolSize struct {
	Size   [3]int32 `json:"size"`
	Blocks int      `json:"blocks"`
}

type BuildToolJob struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Placed int    `json:"placed"`
}

type BuildToolRun struct {
	ID     int64  `json:"id"` // also when it began, Unix milliseconds
	Name   string `json:"name"`
	Blocks int    `json:"blocks"` // places changed
	Undone bool   `json:"undone,omitempty"`
	Cut    bool   `json:"cut,omitempty"` // too big to remember all of it
}

func boundsSize(lo, hi mcstructure.Pos) [3]int32 {
	return [3]int32{hi.X - lo.X + 1, hi.Y - lo.Y + 1, hi.Z - lo.Z + 1}
}

func (m *Manager) BuildToolStatus() BuildToolStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := BuildToolStatus{Tools: BuildTools, Undo: []BuildToolRun{}, Options: defaultToolOptions()}
	t, ok := m.byID["buildtool"].(*BuildTool)
	if !ok {
		return out
	}
	out.Enabled, out.Tool, out.Options, out.Message, out.Held = t.Enabled(), t.tool, t.opts, t.message, t.block.name
	if time.Now().Before(t.till) {
		out.Confirm = t.asked
	}
	for _, p := range []struct {
		from *toolPoint
		to   **mcstructure.Pos
	}{{t.a, &out.A}, {t.b, &out.B}} {
		if p.from != nil {
			at := p.from.block
			if toolIsShape(t.tool) && !t.opts.Inside || t.tool == toolPaste {
				at = p.from.beside
			}
			*p.to = &at
		}
	}
	switch {
	case t.a == nil:
		out.Hint = toolHint(t.tool)
	case t.b == nil && !toolNeedsOnePoint(t.tool):
		out.Hint = "Now the second point."
	default:
		out.Hint = "Press Build, or change the plan first."
	}
	if t.planned {
		p := &t.plan
		out.Plan = &BuildToolPlan{Min: p.lo, Size: boundsSize(p.lo, p.hi), Blocks: p.blocks, Done: p.done, Breaks: p.breaks,
			Materials: append([]mcstructure.MaterialSummary{}, p.materials...), Warnings: append([]string{}, p.warnings...), Rough: p.rough, Following: t.ghost}
		if p.err != nil {
			out.Plan.Error = p.err.Error()
		}
	}
	if len(t.clip) > 0 {
		lo, hi := cellBounds(t.clip)
		out.Clipboard = &BuildToolSize{Size: boundsSize(lo, hi)}
		for _, c := range t.clip {
			if !isAirBlock(c.Name) {
				out.Clipboard.Blocks++
			}
		}
	}
	if b := t.builder(); b != nil {
		if b.job != nil {
			out.Job = &BuildToolJob{Name: jobTitle(b), State: b.job.State, Placed: b.placedCount}
		}
		for _, r := range slices.Backward(b.journal.records) {
			out.Undo = append(out.Undo, BuildToolRun{ID: r.ID, Name: r.Name, Blocks: len(r.cells), Undone: r.Undone, Cut: r.Cut})
		}
	}
	return out
}
