package hack

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	panelEvery      = 20  // ticks between two looks at the jobs and the gear
	panelBuildEvery = 100 // counting a blueprint is slower
	panelLowFood    = 6   // from here down you cannot sprint
	panelWornPart   = 10  // gear with a tenth of its uses left is about to break
	panelBarCells   = 10
	panelTextMax    = 32
)

// PanelView is what the info panel shows under the HUD line, and whether it sits at the top of the screen.
type PanelView struct {
	Top   bool
	Lines []string
}

// panelBuild is the last count of the running build.
type panelBuild struct {
	ticks, done, total int
}

// panelJobs are the names the Jobs page uses.
var panelJobs = map[string]string{
	"miner": "Diamond Miner", "area": "Area Mine", "automine": "Auto Mine", "place": "Auto Place",
	"tunnel": "Tunnel", "tunnel3x3": "Tunnel", "surface": "Surface", "build": "AutoBuild", "organize": "Organizer", "move": "Move",
	"elytra": "Elytra flight", "macros": "Macros", "vein": "VeinMiner", "chop": "TreeChop",
}

// Panel returns what the info panel shows besides the HUD line. ok is false while there is no panel; a nil
// module has none.
func (m *GameLook) Panel() (view PanelView, ok bool) {
	if m == nil {
		return PanelView{}, false
	}
	p := m.panel.Load()
	if p == nil {
		return PanelView{}, false
	}
	return *p, true
}

// updatePanel runs every tick under the manager lock.
func (m *GameLook) updatePanel(w *World) {
	if !m.hudPanel.Value || !m.pack.HUDPanel {
		m.panel.Store(nil)
		return
	}
	old := m.panel.Load()
	m.build.ticks++
	if old != nil && m.build.ticks%panelEvery != 0 {
		return
	}
	next := &PanelView{Top: m.pack.PanelSpot == "top"}
	if m.panelExtras.Value {
		next.Lines = append(panelWarnings(w), m.jobLines(w)...)
	}
	m.panel.Store(next)
}

// panelWarnings names low food and every worn or held item that is about to break.
func panelWarnings(w *World) []string {
	if w.Self.Dead {
		return nil
	}
	var out []string
	if food := w.Self.Hunger; w.Self.Health > 0 && food <= panelLowFood { // no health yet = no numbers from the server yet
		out = append(out, fmt.Sprintf("§cLow food: %.0f of 20§r", food))
	}
	gear := append(slices.Clone(w.Armour), w.Offhand)
	if s := w.Self.HeldSlot; s >= 0 && s < len(w.Inventory) {
		gear = append(gear, w.Inventory[s])
	}
	for _, it := range gear {
		if left, most, ok := itemDurabilityLeft(w, it); ok && left*100 <= most*panelWornPart {
			out = append(out, fmt.Sprintf("§e%s: %s left§r", sentenceCase(itemLabelOf(w, it)), Count(left, "use")))
		}
	}
	return out
}

func sentenceCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// jobLines says what is running and how far it is.
func (m *GameLook) jobLines(w *World) []string {
	if m.mgr == nil {
		return nil
	}
	var out []string
	for _, id := range m.mgr.runningJobsLocked() {
		name := panelJobs[id]
		if name == "" {
			name = id
		}
		status := ""
		if run := m.mgr.jobs.runs[id]; run != nil { // read every half second for the job history
			status = run.status
		}
		done, total := jobProgress(status)
		if id == "build" {
			done, total = m.buildProgress(w)
		}
		out = append(out, panelJobLine(name, status, done, total))
	}
	return out
}

func (m *GameLook) buildProgress(w *World) (done, total int) {
	b, ok := m.mgr.byID["autobuilder"].(*AutoBuilder)
	if !ok {
		return 0, 0
	}
	if m.build.total == 0 || m.build.ticks%panelBuildEvery == 0 {
		st := b.computeStats(w, w.Self.Pos)
		m.build.done, m.build.total = st.done, st.total
	}
	return m.build.done, m.build.total
}

var (
	progressOf   = regexp.MustCompile(`(\d+) of (\d+) (?:blocks?|placed)`)
	progressLeft = regexp.MustCompile(`(\d+) left \((\d+) mined\)`)
)

// jobProgress reads how far a job is from what it says it is doing, the same two ways as jobProgress on the
// page. total is 0 when the text gives none.
func jobProgress(status string) (done, total int) {
	if f := progressOf.FindStringSubmatch(status); f != nil {
		done, _ = strconv.Atoi(f[1])
		total, _ = strconv.Atoi(f[2])
	} else if f := progressLeft.FindStringSubmatch(status); f != nil {
		left, _ := strconv.Atoi(f[1])
		done, _ = strconv.Atoi(f[2])
		total = left + done
	}
	return done, total
}

// panelJobLine is "Area Mine 62%" with a bar, or the start of the status when the job gives no total.
func panelJobLine(name, status string, done, total int) string {
	if total > 0 {
		done = max(0, min(done, total))
		full := done * panelBarCells / total
		return fmt.Sprintf("%s %d%% §a%s§8%s§r", name, done*100/total,
			strings.Repeat("|", full), strings.Repeat("|", panelBarCells-full))
	}
	status, _, _ = strings.Cut(colourCodes.ReplaceAllString(status, ""), " · ")
	status = strings.TrimPrefix(status, name+": ")
	if r := []rune(status); len(r) > panelTextMax {
		status = strings.TrimSpace(string(r[:panelTextMax-1])) + "…"
	}
	if status == "" {
		return name
	}
	return name + ": " + status
}
