package hack

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// BuildTool plans shapes, copies and changes from one or two points and hands them to AutoBuild, which
// does all the building. See docs/plans/2026-12-25-all-in-one-builder.md.
type BuildTool struct {
	*Base
	taps     *BoolSetting
	distance *IntSetting
	walk     *BoolSetting
	show     *BoolSetting

	mgr  *Manager
	tool string
	opts BuildToolOptions
	rev  int // goes up with every change to opts, block or clip
	a, b *toolPoint
	dim  int32 // of the points

	block toolBlock         // what the player held last
	held  protocol.ItemType // looked at last
	clip  []mcstructure.Cell
	ghost bool // the plan follows the aim: a point is still missing

	plan     toolPlan
	planKey  toolKey
	planned  bool
	tick     uint64
	replan   uint64 // when the plan may be worked out again
	lastPlan uint64 // when it was; one that took long is not looked at again by itself
	stale    bool   // look at the world and the inventory again

	message string
	asked   string // what a second press confirms, until askedTill
	why     string
	till    time.Time

	tap       tapState
	views     toolView
	drawKey   viewKey
	replanned uint64 // counts the plans worked out
}

const (
	toolExtend  = "extend"
	toolCopy    = "copy"
	toolPaste   = "paste"
	toolReplace = "replace"
	toolLevel   = "level"

	toolLookRange   = 32
	toolConfirmTime = 10 * time.Second
	toolMaxNudge    = 64
)

// BuildTools are the tools in the order "next" goes through them.
var BuildTools = append(slices.Clone(mcstructure.ShapeKinds), toolExtend, toolCopy, toolPaste, toolReplace, toolLevel)

// BuildToolOptions change the plan. The web page sends all of them at once.
type BuildToolOptions struct {
	Hollow    bool `json:"hollow"`
	Thickness int  `json:"thickness"` // of a hollow shape, 1 to 16
	Height    int  `json:"height"`    // of a wall, box or cylinder, and how far level clears; 0 = as tapped
	Inside    bool `json:"inside"`    // start in the tapped block, not beside it
	Clear     bool `json:"clear"`     // break what is in the way

	Rotation    int              `json:"rotation"`         // 0, 90, 180, 270
	Mirror      string           `json:"mirror"`           // none, x, z
	Symmetry    string           `json:"symmetry"`         // none, x, z, both, radial: copies around the middle
	Middle      *mcstructure.Pos `json:"middle,omitempty"` // of the symmetry; the first point when missing
	RepeatStep  mcstructure.Pos  `json:"repeat_step"`
	RepeatTimes int              `json:"repeat_times"` // how often it stands there in all; 0 and 1 are once

	Mix      []mcstructure.MixPart `json:"mix,omitempty"` // instead of the held block
	Gradient bool                  `json:"gradient"`      // the mix from the bottom to the top
	Seed     uint32                `json:"seed"`

	From  string `json:"from"`            // replace: this block; the one at the first point when empty
	To    string `json:"to"`              // replace and level: with this one; the held one when empty
	Level *int32 `json:"level,omitempty"` // level: height of the floor; the first point's when missing
	Limit int    `json:"limit"`           // extend: at most this many blocks
}

func defaultToolOptions() BuildToolOptions {
	return BuildToolOptions{Thickness: 1, Mirror: "none", Symmetry: "none", Limit: 128}
}

// BuildToolCommand is one action from the page, a key or a macro:
//
//	on, off            the tool itself; every other action but undo, redo, stop and save turns it on
//	tool (tool)        choose a tool; next_tool the one after
//	point (point, from, pos)  set point 1 or 2, 0 = the one that is due; from: aim, feet or at (pos)
//	options (options)  replace all options
//	turn, mirror       a quarter turn; the next of none, x, z
//	nudge (direction, count)  move the points north, south, east, west, up or down
//	copy               copy the box between the points again
//	build              start the plan as an AutoBuild job
//	undo, redo (id)    take back or bring back a build, the last one when id is 0
//	save (name)        put the plan, or the copy, in the library
//	cancel             forget the points; with none, stop the job
//	stop               stop the job
//
// build, undo and redo can ask first: Status().Confirm then names the action, and the same action again
// within ten seconds, or with confirm, goes on.
type BuildToolCommand struct {
	Action    string            `json:"action"`
	Tool      string            `json:"tool,omitempty"`
	Point     int               `json:"point,omitempty"`
	From      string            `json:"from,omitempty"`
	Pos       *mcstructure.Pos  `json:"pos,omitempty"`
	Options   *BuildToolOptions `json:"options,omitempty"`
	Direction string            `json:"direction,omitempty"`
	Count     int               `json:"count,omitempty"`
	ID        int64             `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Confirm   bool              `json:"confirm,omitempty"`
}

type toolBlock struct {
	name   string
	states map[string]any
}

// toolPoint is a point the player set: the block, and the free place on the side they touched.
type toolPoint struct {
	block, beside mcstructure.Pos
	face          int32
}

func init() { Register(func() Module { return NewBuildTool() }) }

// NewBuildTool returns the Builder, switched off.
func NewBuildTool() *BuildTool {
	b := NewBase("buildtool", "Builder", CatWorld, "Tap two blocks to plan a wall, a floor, a dome and more, or to copy, replace and level. AutoBuild builds it.")
	return &BuildTool{Base: b, tool: BuildTools[1], opts: defaultToolOptions(),
		taps:     b.Bool("taps", "Tap blocks to set points", true),
		distance: b.Int("distance", "Distance of a point in the air", 5, 1, toolLookRange),
		walk:     b.Bool("walk", "Walk and build by itself", false),
		show:     b.Bool("preview", "Show the plan in the game", true),
	}
}

func (m *BuildTool) Transient() {}

func (m *BuildTool) setManager(mgr *Manager) { m.mgr = mgr }

func (m *BuildTool) builder() *AutoBuilder {
	if m.mgr == nil {
		return nil
	}
	b, _ := m.mgr.byID["autobuilder"].(*AutoBuilder)
	return b
}

// building reports that AutoBuild is at work, when the tool leaves the player's taps alone.
func (m *BuildTool) building() bool {
	b := m.builder()
	return b != nil && b.job != nil && (b.job.State == "running" || b.job.State == "cleanup")
}

func (m *BuildTool) OnDisable(ctx Ctx, _ *World) error {
	m.a, m.b, m.planned, m.tap = nil, nil, false, tapState{}
	return m.clearView(ctx)
}

func (m *BuildTool) OnTick(ctx Ctx, w *World) error {
	m.tick++
	if m.a != nil && m.dim != w.Self.Dimension {
		m.a, m.b = nil, nil
	}
	m.lookAtHand(w)
	if m.tick%40 == 0 {
		m.stale = true
	}
	m.follow(w)
	return m.draw(ctx, w)
}

// lookAtHand takes the block in the hand as the one to plan with. Anything else in the hand changes nothing.
func (m *BuildTool) lookAtHand(w *World) {
	if held := w.HeldItem(); !w.Self.SlotBorrowed() && held.Stack.ItemType != m.held {
		m.held = held.Stack.ItemType
		if block, ok := heldBlock(w, held); ok && block.name != m.block.name {
			m.block = block
			m.rev++
		}
	}
}

// heldBlock is the block an item places, if the tool can plan with it.
func heldBlock(w *World, item protocol.ItemInstance) (toolBlock, bool) {
	if item.Stack.Count == 0 {
		return toolBlock{}, false
	}
	name, states, known := mcstructure.VanillaState(uint32(item.Stack.BlockRuntimeID))
	if !known {
		name, states = w.ItemName(item), nil
	}
	block, err := plannedBlock(name, states)
	return block, err == nil
}

// plannedBlock checks that a block can stand in a plan on its own.
func plannedBlock(name string, states map[string]any) (toolBlock, error) {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), " ", "_")
	if name == "" {
		return toolBlock{}, errors.New("hold a block or choose one")
	}
	if !strings.Contains(name, ":") {
		name = "minecraft:" + name
	}
	plain := plainName(name)
	if len(xray.ResolveBlockHashes(plain)) == 0 {
		return toolBlock{}, fmt.Errorf("there is no block called %q", plain)
	}
	if states == nil {
		name, states = mcstructure.UpgradeBlockState(name, nil)
	}
	_, _, _, skip := mcstructure.ResolveSurvivalItem(name, states)
	_, pair := mcstructure.Companion(mcstructure.PlacedBlock{Name: name, States: states})
	if skip || pair || isShulkerBox(name) || isAirBlock(name) || mcstructure.Fluid(name) != "" {
		return toolBlock{}, fmt.Errorf("%s cannot be used to build shapes", plain)
	}
	return toolBlock{name, states}, nil
}

func toolNeedsOnePoint(tool string) bool { return tool == toolExtend || tool == toolPaste }

func toolIsShape(tool string) bool { return slices.Contains(mcstructure.ShapeKinds, tool) }

func toolTitle(tool string) string { return strings.ToUpper(tool[:1]) + tool[1:] }

// setPoint sets point 1 or 2, or with 0 the one that is due.
func (m *BuildTool) setPoint(w *World, which int, p toolPoint) error {
	if which == 0 {
		which = 1
		if m.a != nil && m.b == nil && !toolNeedsOnePoint(m.tool) {
			which = 2
		}
		if which == 1 {
			m.b = nil
		}
	}
	switch {
	case which == 1:
		m.a = &p
	case which != 2:
		return errors.New("there are only point 1 and point 2")
	case toolNeedsOnePoint(m.tool):
		return fmt.Errorf("%s needs one point only", toolTitle(m.tool))
	case m.a == nil:
		return errors.New("set the first point first")
	default:
		m.b = &p
	}
	m.dim, m.message = w.Self.Dimension, ""
	if m.a != nil && m.b != nil && m.tool == toolCopy {
		return m.copyBox(w)
	}
	return nil
}

func (m *BuildTool) copyBox(w *World) error {
	if m.tool != toolCopy || m.a == nil || m.b == nil {
		return errors.New("choose Copy and set two points first")
	}
	cells, missing, err := mcstructure.CopyCells(m.a.block, m.b.block, worldBlocks(w))
	if err != nil {
		return err
	}
	if missing > 0 {
		return errors.New("part of the area is not loaded yet, go closer and try again")
	}
	solid := 0
	for i := range cells {
		cells[i].Pos = subPos(cells[i].Pos, m.a.block)
		if !isAirBlock(cells[i].Name) {
			solid++
		}
	}
	if solid == 0 {
		return errors.New("there is only air between the points")
	}
	lo, hi := cellBounds(cells)
	m.clip, m.tool, m.a, m.b = cells, toolPaste, nil, nil
	m.rev++
	m.message = fmt.Sprintf("Copied %s, %s. Now tap where the first point should go.", sizeText(lo, hi), Count(solid, "block"))
	return nil
}

func addPos(a, b mcstructure.Pos) mcstructure.Pos {
	return mcstructure.Pos{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z}
}

func subPos(a, b mcstructure.Pos) mcstructure.Pos {
	return mcstructure.Pos{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z}
}

var toolDirections = map[string]mcstructure.Pos{"north": {Z: -1}, "south": {Z: 1}, "west": {X: -1}, "east": {X: 1}, "up": {Y: 1}, "down": {Y: -1}}

func (m *BuildTool) nudge(direction string, count int) error {
	step, ok := toolDirections[direction]
	switch count = max(count, 1); {
	case !ok:
		return errors.New("choose north, south, east, west, up or down")
	case count > toolMaxNudge:
		return fmt.Errorf("move it at most %d blocks at a time", toolMaxNudge)
	case m.a == nil:
		return errors.New("set a point first")
	case m.tool == toolExtend:
		return errors.New("Extend follows the wall you tap and cannot be moved")
	}
	step = mcstructure.Pos{X: step.X * int32(count), Y: step.Y * int32(count), Z: step.Z * int32(count)}
	for _, p := range []**toolPoint{&m.a, &m.b} {
		if *p != nil {
			moved := toolPoint{addPos((*p).block, step), addPos((*p).beside, step), (*p).face}
			*p = &moved
		}
	}
	return nil
}

func (m *BuildTool) setOptions(o BuildToolOptions) error {
	inside := func(v, lo, hi int, what string) error {
		if v < lo || v > hi {
			return fmt.Errorf("%s must be from %d to %d", what, lo, hi)
		}
		return nil
	}
	if o.Mirror == "" {
		o.Mirror = "none"
	}
	if o.Symmetry == "" {
		o.Symmetry = "none"
	}
	switch {
	case o.Rotation != 0 && o.Rotation != 90 && o.Rotation != 180 && o.Rotation != 270:
		return errors.New("turn it by 0, 90, 180 or 270")
	case !slices.Contains([]string{"none", "x", "z"}, o.Mirror):
		return errors.New("mirror it none, x or z")
	case !slices.Contains([]string{"none", "x", "z", "both", "radial"}, o.Symmetry):
		return errors.New("symmetry is none, x, z, both or radial")
	case len(o.Mix) > 16:
		return errors.New("a mix has at most 16 blocks")
	case o.RepeatTimes > 1 && o.RepeatStep == mcstructure.Pos{}:
		return errors.New("choose how far apart the copies stand")
	}
	if err := errors.Join(inside(o.Thickness, 1, 16, "the thickness"), inside(o.Height, 0, 256, "the height"), inside(o.Limit, 1, 4096, "the limit"),
		inside(o.RepeatTimes, 0, 1000, "the number of copies")); err != nil {
		return err
	}
	o.Mix = slices.Clone(o.Mix)
	for i, part := range o.Mix {
		if err := inside(part.Weight, 1, 1000, "the share of a block"); err != nil {
			return err
		}
		block, err := plannedBlock(part.Name, part.States)
		if err != nil {
			return err
		}
		o.Mix[i].Name, o.Mix[i].States = block.name, block.states
	}
	for _, name := range []*string{&o.From, &o.To} {
		if strings.TrimSpace(*name) == "" {
			*name = ""
		} else if full := strings.ReplaceAll(strings.ToLower(plainName(strings.TrimSpace(*name))), " ", "_"); len(xray.ResolveBlockHashes(full)) == 0 {
			return fmt.Errorf("there is no block called %q", plainName(full))
		} else {
			*name = "minecraft:" + full
		}
	}
	m.opts = o
	m.rev++
	return nil
}

// BuildToolControl runs one action of the Builder, see BuildToolCommand.
func (m *Manager) BuildToolControl(cmd BuildToolCommand) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.byID["buildtool"].(*BuildTool)
	if !ok || m.stopped {
		return errors.New("the Builder needs a connected player")
	}
	return t.control(m.ctx, m.world, cmd)
}

func (m *BuildTool) control(ctx Ctx, w *World, cmd BuildToolCommand) error {
	m.message = ""
	switch cmd.Action {
	case "on", "off":
		return m.mgr.setEnabledLocked(m, cmd.Action == "on", false)
	case "undo", "redo":
		return m.undo(ctx, w, cmd)
	case "stop":
		return m.stopJob(ctx, w)
	case "save":
		return m.save(w, cmd.Name)
	case "cancel":
		if m.a == nil {
			return m.stopJob(ctx, w)
		}
		m.a, m.b, m.message = nil, nil, "The points are gone."
		return nil
	}
	if !m.Enabled() {
		if err := m.mgr.setEnabledLocked(m, true, false); err != nil {
			return err
		}
	}
	m.lookAtHand(w)
	switch cmd.Action {
	case "tool", "next_tool":
		tool := cmd.Tool
		if cmd.Action == "next_tool" {
			tool = BuildTools[(slices.Index(BuildTools, m.tool)+1)%len(BuildTools)]
		}
		if !slices.Contains(BuildTools, tool) {
			return fmt.Errorf("there is no tool called %q", tool)
		}
		if toolNeedsOnePoint(tool) || toolNeedsOnePoint(m.tool) {
			m.a = nil
		}
		m.tool, m.b, m.message = tool, nil, toolTitle(tool)+". "+toolHint(tool)
		if tool == toolPaste && len(m.clip) == 0 {
			m.message = "Paste. Nothing is copied yet: choose Copy first."
		}
	case "point":
		p, err := m.pointFrom(w, cmd)
		if err != nil {
			return err
		}
		return m.setPoint(w, cmd.Point, p)
	case "options":
		if cmd.Options == nil {
			return errors.New("the options are missing")
		}
		return m.setOptions(*cmd.Options)
	case "turn":
		m.opts.Rotation = (m.opts.Rotation + 90) % 360
		m.rev++
	case "mirror":
		m.opts.Mirror = map[string]string{"none": "x", "x": "z", "z": "none"}[m.opts.Mirror]
		m.rev++
	case "nudge":
		return m.nudge(strings.ToLower(cmd.Direction), cmd.Count)
	case "copy":
		return m.copyBox(w)
	case "build":
		return m.build(ctx, w, cmd)
	default:
		return fmt.Errorf("the Builder has no action %q", cmd.Action)
	}
	return nil
}

func toolHint(tool string) string {
	switch tool {
	case toolExtend:
		return "Tap the side of a wall or floor that should grow."
	case toolPaste:
		return "Tap where the copy should go."
	case "circle", "cylinder", "sphere", "dome":
		return "Tap the middle, then the edge."
	}
	return "Tap two corners."
}

func (m *BuildTool) pointFrom(w *World, cmd BuildToolCommand) (toolPoint, error) {
	switch cmd.From {
	case "", "aim":
		p, _ := m.aimed(w)
		return p, nil
	case "feet":
		at := mcstructure.Pos(selfFeetPos(w))
		return toolPoint{at, at, 1}, nil
	case "at":
		if cmd.Pos != nil && validBuilderWorldPos(*cmd.Pos) {
			return toolPoint{*cmd.Pos, *cmd.Pos, 1}, nil
		}
		return toolPoint{}, errors.New("that place is outside the world")
	}
	return toolPoint{}, errors.New("take the point from your aim, your feet or X, Y and Z")
}

func (m *BuildTool) Commands() []string { return []string{".shape"} }

// HandleCommand runs one action from a key or a macro:
//
//	.shape on|off|next|turn|mirror|copy|build|undo|redo|cancel|stop
//	.shape tool <name>, .shape point [1|2] [aim|feet|x y z], .shape nudge <direction> [n]
func (m *BuildTool) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	cmd := BuildToolCommand{Action: "point"}
	if len(args) > 0 {
		cmd.Action, args = strings.ToLower(args[0]), args[1:]
	}
	switch cmd.Action {
	case "next":
		cmd.Action = "next_tool"
	case "tool":
		cmd.Tool = strings.ToLower(strings.Join(args, " "))
	case "nudge":
		if len(args) > 0 {
			cmd.Direction = args[0]
		}
		if len(args) > 1 {
			cmd.Count, _ = strconv.Atoi(args[1])
		}
	case "point":
		if len(args) > 0 && (args[0] == "1" || args[0] == "2") && len(args) != 3 {
			cmd.Point, _ = strconv.Atoi(args[0])
			args = args[1:]
		}
		switch len(args) {
		case 0:
		case 1:
			cmd.From = strings.ToLower(args[0])
		default:
			pos, err := parseBlockPos(args)
			if err != nil {
				return ctx.Say("Builder: " + err.Error() + ".")
			}
			at := mcstructure.Pos(pos)
			cmd.From, cmd.Pos = "at", &at
		}
	}
	if err := m.control(ctx, w, cmd); err != nil {
		return ctx.Say("Builder: " + err.Error() + ".")
	}
	if m.message != "" {
		return ctx.Say("Builder: " + m.message)
	}
	return nil
}

// aimed is the block the player looks at, or the place at the chosen distance when there is none near.
func (m *BuildTool) aimed(w *World) (p toolPoint, hit bool) {
	at := worldBlocks(w)
	var last mcstructure.Pos
	first := true
	walkRay(w.Self.Pos, LookVector(w.Self.Yaw, w.Self.Pitch), toolLookRange, func(c miner.Pos) bool {
		here := mcstructure.Pos(c)
		if first { // the head is in this cell
			first, last = false, here
			return true
		}
		if name, _, loaded := at(here); loaded && !mcstructure.IsReplaceableBlock(name) {
			p, hit = toolPoint{here, last, 1}, true
			for face, n := range toolFaces {
				if addPos(here, n) == last {
					p.face = int32(face)
				}
			}
			return false
		}
		last = here
		return true
	})
	if !hit {
		p = m.airPoint(w)
	}
	return p, hit
}

func (m *BuildTool) airPoint(w *World) toolPoint {
	c := airPlaceTarget(w.Self.Pos, w.Self.Pitch, w.Self.Yaw, float64(m.distance.Value))
	at := mcstructure.Pos{X: c[0], Y: c[1], Z: c[2]}
	return toolPoint{at, at, 1}
}

// toolFaces are the neighbours by face: down, up, north, south, west, east.
var toolFaces = [6]mcstructure.Pos{{Y: -1}, {Y: 1}, {Z: -1}, {Z: 1}, {X: -1}, {X: 1}}
