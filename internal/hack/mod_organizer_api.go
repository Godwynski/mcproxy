package hack

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/organize"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// OrganizerArea is the storage room: a box of blocks, both corners included.
type OrganizerArea struct {
	Dimension int32    `json:"dimension"`
	Min       [3]int32 `json:"min"`
	Max       [3]int32 `json:"max"`
}

func (a OrganizerArea) contains(p protocol.BlockPos) bool {
	for i := range 3 {
		if p[i] < a.Min[i] || p[i] > a.Max[i] {
			return false
		}
	}
	return true
}

func (a OrganizerArea) check() error {
	for i := range 3 {
		if d := int64(a.Max[i]) - int64(a.Min[i]); d < 0 || d >= orgMaxSide {
			return fmt.Errorf("the area may be at most %d blocks long on each side", orgMaxSide)
		}
	}
	return nil
}

// OrganizerCommand is one action from the page, a key or a macro. Only the fields its action needs count.
type OrganizerCommand struct {
	Action    string         `json:"action"`
	Area      *OrganizerArea `json:"area,omitempty"`      // set_area; null forgets the area
	Container string         `json:"container,omitempty"` // set_rule: a container id, "dimension:x:y:z"
	Rule      *organize.Rule `json:"rule,omitempty"`      // set_rule
	Kit       map[string]int `json:"kit,omitempty"`       // set_kit: item name to number
	Items     []string       `json:"items,omitempty"`     // set_junk: item names
	Slots     []int          `json:"slots,omitempty"`     // lock_slots: inventory slots 0 to 35
}

// OrganizerCount is a number of one item.
type OrganizerCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// OrganizerContainer is one container of the storage room.
type OrganizerContainer struct {
	ID       string           `json:"id"`
	Kind     string           `json:"kind"` // chest, barrel, shulker or ender
	Pos      [3]int32         `json:"pos"`
	Pair     *[3]int32        `json:"pair,omitempty"` // the other half of a double chest
	Distance float64          `json:"distance"`
	Rule     organize.Rule    `json:"rule"`
	Planned  *organize.Rule   `json:"planned,omitempty"` // what the plan wants in it
	Slots    int              `json:"slots"`
	Used     int              `json:"used"`
	Items    []OrganizerCount `json:"items"`
	Looked   bool             `json:"looked"`
	Seen     int64            `json:"seen,omitempty"` // Unix seconds
	Problem  string           `json:"problem,omitempty"`
}

// OrganizerPlan sums up what a run would do.
type OrganizerPlan struct {
	Misplaced int      `json:"misplaced"`
	Moves     int      `json:"moves"`
	Notes     []string `json:"notes"`
}

// OrganizerStatus is everything the page shows.
type OrganizerStatus struct {
	State      string                  `json:"state"` // idle, working, scanning, planned, running, paused or done
	Job        string                  `json:"job,omitempty"`
	Activity   string                  `json:"activity,omitempty"`
	Done       int                     `json:"done"`
	Total      int                     `json:"total"`
	Moved      int                     `json:"moved"`
	Area       *OrganizerArea          `json:"area"`
	Chest      bool                    `json:"chest"` // a chest is open that can be sorted
	Containers []OrganizerContainer    `json:"containers"`
	Plan       *OrganizerPlan          `json:"plan"`
	Notes      []string                `json:"notes"` // newest last
	Kit        map[string]int          `json:"kit"`
	Junk       []string                `json:"junk"`
	Locked     []int                   `json:"locked"`
	Hotbar     []string                `json:"hotbar"`
	Options    map[string]any          `json:"options"` // the module's settings by id
	Categories []organize.CategoryInfo `json:"categories"`
	Unsaved    bool                    `json:"unsaved,omitempty"` // the saved file is damaged and is not overwritten
}

// OrganizerStatus reports the Organizer's state, or false without a player.
func (m *Manager) OrganizerStatus() (OrganizerStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.byID["organizer"].(*Organizer)
	if !ok || m.stopped {
		return OrganizerStatus{}, false
	}
	return o.status(m.world), true
}

// OrganizerControl carries out one action.
func (m *Manager) OrganizerControl(cmd OrganizerCommand) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.byID["organizer"].(*Organizer)
	if !ok || m.stopped {
		return errors.New("the Organizer needs a connected player")
	}
	return o.control(m.ctx, m.world, cmd)
}

func (m *Organizer) state() string {
	switch {
	case m.job != nil && m.job.kind == "scan":
		return "scanning"
	case m.job != nil && m.job.kind == "run":
		return "running"
	case m.job != nil:
		return "working"
	case m.paused != nil:
		return "paused"
	case m.plan != nil:
		return "planned"
	case m.last != nil && !m.last.gaveUp:
		return "done"
	}
	return "idle"
}

func (m *Organizer) status(w *World) OrganizerStatus {
	s := OrganizerStatus{State: m.state(), Activity: m.activity, Area: m.saved.Area, Containers: []OrganizerContainer{},
		Notes: append([]string{}, m.notes...), Kit: map[string]int{}, Junk: append([]string{}, m.saved.Junk...), Locked: append([]int{}, m.saved.Locked...),
		Hotbar: []string{}, Options: map[string]any{}, Categories: organize.Categories(), Unsaved: m.keepFile}
	s.Chest = w != nil && w.Container != nil && w.Container.IsLootable() && w.Container.ContentLoaded
	maps.Copy(s.Kit, m.saved.Kit)
	for _, h := range m.saved.Hotbar {
		s.Hotbar = append(s.Hotbar, h.Name)
	}
	for _, o := range []*BoolSetting{m.openSort, m.hotbar, m.junk, m.keep, m.pack, m.unpack, m.ender} {
		s.Options[o.ID()] = o.Value
	}
	s.Options[m.order.ID()], s.Options[m.distance.ID()], s.Options[m.delay.ID()] = m.order.Value, m.distance.Value, m.delay.Value
	if m.plan != nil {
		s.Plan = &OrganizerPlan{Misplaced: m.plan.Misplaced, Moves: m.plan.Moves, Notes: append([]string{}, m.plan.Notes...)}
	}
	if j := cmp.Or(m.job, m.paused, m.last); j != nil {
		s.Job, s.Moved = j.kind, j.moved
		switch j.kind {
		case "scan":
			s.Done, s.Total = len(j.looked), len(m.saved.Containers)
		case "run":
			s.Done, s.Total = j.moved, max(j.total, j.moved)
		}
	}
	for _, c := range m.saved.Containers {
		s.Containers = append(s.Containers, m.describe(w, c))
	}
	return s
}

func (m *Organizer) describe(w *World, c *orgContainer) OrganizerContainer {
	out := OrganizerContainer{ID: c.ID, Kind: c.Kind, Pos: [3]int32(c.Pos), Pair: (*[3]int32)(c.Pair), Rule: m.ruleOf(m.saved.Area.Dimension, c),
		Slots: len(c.Slots), Items: []OrganizerCount{}, Looked: c.Slots != nil, Seen: c.Seen, Problem: c.Skip}
	if w != nil {
		out.Distance = c.distance(w.Self.Pos)
	}
	if m.plan != nil {
		if r, ok := m.plan.Rules[c.ID]; ok {
			out.Planned = &r
		}
	}
	count := map[string]int{}
	for _, it := range c.Slots {
		if it.Count > 0 {
			out.Used++
			count[it.Name] += it.Count
		}
	}
	for name, n := range count {
		out.Items = append(out.Items, OrganizerCount{name, n})
	}
	slices.SortFunc(out.Items, func(a, b OrganizerCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name))
	})
	return out
}

// ---- control ----

func (m *Organizer) control(ctx Ctx, w *World, cmd OrganizerCommand) error {
	if w == nil || ctx == nil {
		return errors.New("join a world first")
	}
	switch cmd.Action {
	case "sort_inventory", "sort_open", "put_matching", "put_all", "take_all", "drop_junk", "restore_hotbar", "unload", "restock", "scan", "start", "resume":
		return m.launch(ctx, w, cmd.Action)
	case "pause":
		if m.job == nil || m.job.kind != "run" {
			return errors.New("nothing is running that can be paused")
		}
		m.halt(ctx, w, "you paused it")
	case "stop":
		if m.job == nil && m.paused == nil {
			return errors.New("nothing is running")
		}
		if m.job != nil {
			m.job.ending = true
		}
		m.halt(ctx, w, "you stopped it")
		m.paused = nil
	case "plan":
		if m.job != nil {
			return errors.New("wait until the Organizer is done")
		}
		if !m.saved.Scanned {
			return errors.New("let the Organizer look into the chests first")
		}
		m.paused = nil
		m.replan(w)
	case "undo_plan":
		if m.job != nil {
			return errors.New("stop the Organizer first")
		}
		m.plan, m.paused, m.last = nil, nil, nil
	default:
		if err := m.choose(w, cmd); err != nil {
			return err
		}
		m.save()
	}
	return nil
}

// launch starts a job.
func (m *Organizer) launch(ctx Ctx, w *World, kind string) error {
	if m.job != nil {
		return errors.New("the Organizer is still working; stop it first")
	}
	if m.pending != nil {
		return errors.New("the server has not answered the last move yet; try again in a moment")
	}
	if why := m.conflict(w); why != "" {
		return errors.New(why)
	}
	j := &orgJob{kind: kind, local: true}
	switch kind {
	case "sort_inventory":
	case "restore_hotbar":
		if len(m.saved.Hotbar) == 0 {
			return errors.New("remember a hotbar first")
		}
	case "drop_junk":
		if !m.junk.Value {
			return errors.New("throwing away junk is switched off")
		}
		if len(m.saved.Junk) == 0 {
			return errors.New("the junk list is empty")
		}
	case "sort_open", "put_matching", "put_all", "take_all":
		if c := w.Container; c == nil || !c.IsLootable() || !c.ContentLoaded {
			return errors.New("open a chest first")
		}
	default:
		if w.Container != nil {
			return errors.New("close the chest first")
		}
		var err error
		if j, err = m.storageJob(w, kind); err != nil {
			return err
		}
	}
	if m.mgr != nil {
		if err := m.mgr.setEnabledLocked(m, true, false); err != nil {
			return err
		}
	} else {
		m.setEnabled(true)
	}
	if kind == "scan" {
		before := m.saved.Containers
		m.saved.Containers = nil
		if m.findArea(w) == 0 {
			m.saved.Containers = before
			return errors.New("no chests are in sight in the area; go there first")
		}
		m.saved.Scanned, m.plan, m.paused = false, nil, nil
	}
	if j.kind == "run" {
		m.paused = nil
	}
	m.begin(w, j)
	return nil
}

// storageJob prepares a job that walks and opens containers.
func (m *Organizer) storageJob(w *World, kind string) (*orgJob, error) {
	switch kind {
	case "unload":
		return &orgJob{kind: kind}, nil
	case "restock":
		if len(m.saved.Kit) == 0 {
			return nil, errors.New("choose what belongs in your kit first")
		}
		return &orgJob{kind: kind}, nil
	}
	a := m.saved.Area
	if a == nil {
		return nil, errors.New("mark the storage area first")
	}
	if a.Dimension != w.Self.Dimension {
		return nil, errors.New("the storage area is in another dimension")
	}
	if kind == "scan" {
		return &orgJob{kind: kind}, nil
	}
	if m.paused != nil {
		return m.paused, nil // start goes on with it too: the job knows what it carries
	}
	if kind == "resume" {
		return nil, errors.New("nothing is paused")
	}
	if !m.saved.Scanned || m.plan == nil {
		return nil, errors.New("make a plan first")
	}
	j := &orgJob{kind: "run", total: m.plan.Moves}
	for i, it := range m.inventory(w) {
		if i >= 9 && it.Count == 0 && !slices.Contains(m.saved.Locked, i) {
			j.free = append(j.free, i)
		}
	}
	if len(j.free) == 0 {
		return nil, errors.New("your inventory is full; free at least one slot")
	}
	return j, nil
}

// choose changes what the player has set.
func (m *Organizer) choose(w *World, cmd OrganizerCommand) error {
	switch cmd.Action {
	case "set_area":
		return m.setArea(cmd.Area)
	case "set_rule":
		return m.setRule(w, cmd.Container, cmd.Rule)
	case "set_kit":
		kit := map[string]int{}
		for name, n := range cmd.Kit {
			full, err := orgItemName(name)
			if err != nil {
				return err
			}
			if n < 1 || n > 36*64 {
				return fmt.Errorf("choose between 1 and %d of %s", 36*64, plainName(full))
			}
			kit[full] = n
		}
		if len(kit) > orgMaxNames {
			return errors.New("the kit is too long")
		}
		m.saved.Kit = kit
	case "set_junk":
		junk, err := orgItemNames(cmd.Items)
		if err != nil {
			return err
		}
		m.saved.Junk = junk
	case "lock_slots":
		locked := slices.Compact(slices.Sorted(slices.Values(cmd.Slots)))
		if len(locked) > 0 && (locked[0] < 0 || locked[len(locked)-1] > 35) {
			return errors.New("there are only the slots 0 to 35")
		}
		m.saved.Locked = locked
	case "save_hotbar":
		hotbar := make([]orgWish, 9)
		for i, it := range m.inventory(w)[:min(9, len(w.Inventory))] {
			if it.Count > 0 && it.Name != "unknown" {
				hotbar[i] = orgWish{Name: it.Name, Key: it.Key}
			}
		}
		m.saved.Hotbar = hotbar
	default:
		return errors.New("unknown action")
	}
	return nil
}

func (m *Organizer) setArea(area *OrganizerArea) error {
	if m.job != nil && !m.job.local {
		return errors.New("stop the Organizer first")
	}
	var next *OrganizerArea
	if area != nil {
		a := *area
		for i := range 3 {
			a.Min[i], a.Max[i] = min(a.Min[i], a.Max[i]), max(a.Min[i], a.Max[i])
		}
		if err := a.check(); err != nil {
			return err
		}
		next = &a
	}
	m.saved.Area, m.saved.Containers, m.saved.Scanned, m.plan, m.paused, m.last = next, nil, false, nil, nil, nil
	return nil
}

// setRule sets what a container is for. Mode auto without a list is the same as no rule.
func (m *Organizer) setRule(w *World, id string, rule *organize.Rule) error {
	var dim int32
	var pos protocol.BlockPos
	if n, err := fmt.Sscanf(id, "%d:%d:%d:%d", &dim, &pos[0], &pos[1], &pos[2]); n != 4 || err != nil || chestindexKey(dim, pos[0], pos[1], pos[2]) != id {
		return errors.New("choose a container")
	}
	if rule == nil {
		rule = &organize.Rule{Mode: "auto"}
	}
	r := organize.Rule{Mode: rule.Mode}
	for _, want := range rule.Want {
		if !strings.HasPrefix(want, "@") {
			full, err := orgItemName(want)
			if err != nil {
				return err
			}
			want = full
		}
		r.Want = append(r.Want, want)
	}
	if err := orgCheckRule(r); err != nil {
		return err
	}
	ids := []string{id}
	if c := m.known(pos); c != nil && m.saved.Area.Dimension == dim {
		for _, half := range c.halves() {
			ids = append(ids, chestindexKey(dim, half[0], half[1], half[2]))
		}
	}
	rules := maps.Clone(m.saved.Rules)
	if rules == nil {
		rules = map[string]organize.Rule{}
	}
	for _, old := range ids {
		delete(rules, old)
	}
	if r.Mode != "auto" || len(r.Want) > 0 {
		if len(rules) >= orgMaxRules {
			return errors.New("there are too many rules")
		}
		rules[id] = r
	}
	m.saved.Rules = rules
	if m.plan != nil || m.last != nil {
		m.plan = nil
		if m.job == nil && m.paused == nil {
			m.replan(w)
		}
	}
	return nil
}

func orgCheckRule(r organize.Rule) error {
	if !slices.Contains([]string{"auto", "only", "overflow", "take", "ignore"}, r.Mode) {
		return errors.New("unknown rule")
	}
	if r.Mode == "only" && len(r.Want) == 0 {
		return errors.New("choose which items belong in there")
	}
	if len(r.Want) > orgMaxNames {
		return errors.New("the rule names too many items")
	}
	for _, want := range r.Want {
		if id, ok := strings.CutPrefix(want, "@"); ok && !slices.ContainsFunc(organize.Categories(), func(c organize.CategoryInfo) bool { return c.ID == id }) {
			return errors.New("unknown group of items: " + id)
		}
	}
	return nil
}

func orgItemName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || len(name) > 100 || strings.ContainsAny(name, " \t\n") {
		return "", errors.New("that is not an item name")
	}
	if !strings.Contains(name, ":") {
		name = "minecraft:" + name
	}
	return name, nil
}

func orgItemNames(names []string) ([]string, error) {
	var out []string
	for _, n := range names {
		full, err := orgItemName(n)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, full) {
			out = append(out, full)
		}
	}
	if len(out) > orgMaxNames {
		return nil, errors.New("the list is too long")
	}
	return out, nil
}

// working reports a job that walks and opens containers.
func (m *Organizer) working() bool { return m.job != nil && !m.job.local }

// liveStatus is one line about what goes on, for the panels.
func (m *Organizer) liveStatus() string {
	if !m.working() {
		return ""
	}
	return m.activity
}
