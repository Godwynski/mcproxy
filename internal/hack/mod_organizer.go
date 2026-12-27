package hack

import (
	"cmp"
	"fmt"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/organize"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Organizer sorts the inventory, the chest that is open, the chests around the player and whole storage
// rooms. Package organize decides what goes where; this module carries it out: it walks, opens containers
// and moves one stack at a time, and counts a move only when the server has confirmed it. Whatever stops
// it, the items are in a container or in the inventory.
type Organizer struct {
	*Base
	openSort *BoolSetting
	hotbar   *BoolSetting
	order    *EnumSetting
	distance *IntSetting
	delay    *IntSetting
	keep     *BoolSetting
	pack     *BoolSetting
	unpack   *BoolSetting
	ender    *BoolSetting
	junk     *BoolSetting

	mgr       *Manager
	configDir string
	targetID  string
	keepFile  bool // the saved file could not be read: do not overwrite it
	saved     savedOrganizer

	hands  *AutoBuilder // AutoBuild's clicking, box placing and breaking, without a build
	walker *PacketMove  // packet walking of its own; the Move module stays free for the player
	win    orgWindow

	tick     uint64
	wait     uint64 // nothing is sent before this tick
	job      *orgJob
	paused   *orgJob // a storage job the player can go on with
	last     *orgJob // the storage run that came to its end, until the next plan or job
	asked    string  // the junk that the last press of the key would have thrown away
	askTill  time.Time
	pending  *orgPending
	plan     *organize.Plan
	notes    []string
	activity string
	health   float32
	steering int            // ticks the player has been walking by themselves
	sorted   *OpenContainer // the chest that was sorted on opening
	seen     *OpenContainer
	seenAt   uint64
}

func init() { Register(func() Module { return NewOrganizer() }) }

// NewOrganizer returns a disabled Organizer module. Its actions switch it on as needed.
func NewOrganizer() *Organizer {
	b := NewBase("organizer", "Organizer", CatPlayer,
		"Sorts your inventory, chests and whole storage rooms, puts items away and fetches your kit.")
	m := &Organizer{Base: b, hands: NewAutoBuilder(), walker: NewPacketMove()}
	m.hands.job, m.hands.blueprint = &builderJob{Config: DefaultBuilderConfig()}, &mcstructure.Blueprint{}
	b.Section("Sorting")
	m.openSort = b.Bool("sort_opened", "Sort chests when you open them", false)
	m.hotbar = b.Bool("hotbar", "Move hotbar items too", false)
	m.order = b.Enum("order", "Order", "category", "category", "name", "count")
	m.delay = b.Int("delay", "Delay between moves (ticks)", 2, 1, 20)
	b.Section("Putting away")
	m.distance = b.Int("distance", "How far to walk (blocks)", 16, 0, 64)
	m.junk = b.Bool("junk", "Throw away items on the junk list", false)
	b.Section("Storage room")
	m.keep = b.Bool("keep_layout", "Leave items where most of them are", true)
	m.pack = b.Bool("pack", "Pack bulk items into shulker boxes", false)
	m.unpack = b.Bool("unpack", "Empty mixed shulker boxes", false)
	m.ender = b.Bool("ender", "Include the ender chest", false)
	return m
}

func (m *Organizer) setManager(mgr *Manager) { m.mgr = mgr }

func (m *Organizer) digging() *blockBreaker { return &m.hands.excavation.breaker }

// Commands are the private action lines behind buttons, keys and macros.
func (m *Organizer) Commands() []string { return []string{".organize"} }

// HandleCommand runs ".organize <action>", with the action names of OrganizerControl.
func (m *Organizer) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("Organizer: unknown action.")
	}
	action := args[0]
	if long, ok := map[string]string{"inventory": "sort_inventory", "open": "sort_open", "matching": "put_matching", "junk": "drop_junk", "hotbar": "restore_hotbar"}[action]; ok {
		action = long
	}
	if action == "drop_junk" && !m.junkConfirmed(ctx, w) {
		return nil
	}
	if err := m.control(ctx, w, OrganizerCommand{Action: action}); err != nil {
		return fmt.Errorf("Organizer: %w", err)
	}
	return nil
}

func (m *Organizer) OnDisable(ctx Ctx, w *World) error {
	m.halt(ctx, w, "it was switched off")
	m.save()
	return nil
}

func (m *Organizer) note(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if n := len(m.notes); n > 0 && m.notes[n-1] == line {
		return
	}
	if len(m.notes) >= 40 {
		m.notes = m.notes[1:]
	}
	m.notes = append(m.notes, line)
}

// conflict says why the Organizer cannot work right now, or "".
func (m *Organizer) conflict(w *World) string {
	if w.Self.Dead {
		return "you are dead"
	}
	if m.mgr != nil {
		for _, id := range m.mgr.taskJobsLocked() {
			if id != "organize" {
				return "another job is running (" + cmp.Or(toolJobNames[id], id) + "); stop it first"
			}
		}
		if b, ok := m.mgr.byID["autobuilder"].(*AutoBuilder); ok && b.job != nil && b.job.State == "cleanup" {
			return "AutoBuild is taking its supports away; let it finish first"
		}
		if vm, ok := m.mgr.byID["veinminer"].(*VeinMiner); ok && vm.job != mineJobNone {
			return "Vein Miner is digging; let it finish first"
		}
		if tc, ok := m.mgr.byID["treechop"].(*TreeChop); ok && tc.active {
			return "a tree is being chopped; let it finish first"
		}
		for _, id := range []string{"cheststealer", "freecam"} {
			if mod := m.mgr.byID[id]; mod != nil && mod.Enabled() {
				return mod.Name() + " is on; switch it off first"
			}
		}
	}
	if name := w.Self.MoveConflictName(moveOwnerPacketMove); name != "" {
		return name + " is moving you; stop it first"
	}
	return ""
}

// interrupted says why a job that walks and opens chests must stop now, or "".
func (m *Organizer) interrupted(w *World, p *packet.PlayerAuthInput) string {
	hurt := w.Self.Health < m.health
	m.health = w.Self.Health
	if why := m.conflict(w); why != "" {
		return why
	}
	if m.job.local {
		return ""
	}
	if hurt {
		return "you were hurt"
	}
	m.steering = max(0, m.steering-1)
	for _, f := range []int{packet.InputFlagUp, packet.InputFlagDown, packet.InputFlagLeft, packet.InputFlagRight, packet.InputFlagJumping} {
		if p.InputData.Present() && f < p.InputData.Len() && p.InputData.Load(f) {
			m.steering += 2
			break
		}
	}
	if m.steering > orgSteerTicks {
		return "you walked away by yourself"
	}
	if use, ok := p.ItemInteractionData.Value(); ok && m.opensSomething(w, use) {
		return "you opened something"
	}
	return ""
}

// opensSomething reports a click of the player on a block with a screen while a chest is held open for the
// job: the server has one open container per player, so the job lets go of its own first.
func (m *Organizer) opensSomething(w *World, use protocol.UseItemTransactionData) bool {
	name, _ := w.Block(use.BlockPosition[0], use.BlockPosition[1], use.BlockPosition[2])
	return m.win.phase != orgClosed && use.ActionType == protocol.UseItemActionClickBlock && mcstructure.IsInteractiveBlock(name)
}

// OnClientPacket drives the job on the player's input, which comes every tick.
func (m *Organizer) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		if use, ok := p.ItemInteractionData.Value(); ok {
			m.playerClicks(use)
		}
		return m.input(ctx, w, p), false
	case *packet.ItemStackRequest:
		if m.job != nil {
			m.halt(ctx, w, "you moved items yourself")
		}
	case *packet.Interact:
		if m.job != nil && !m.job.local && p.ActionType == packet.InteractActionOpenInventory {
			m.halt(ctx, w, "you opened your inventory")
		}
	case *packet.InventoryTransaction:
		if use, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok {
			if m.job != nil && !m.job.local && m.opensSomething(w, *use) {
				m.halt(ctx, w, "you opened something")
			}
			m.playerClicks(*use)
		}
	}
	return pk, false
}

func (m *Organizer) input(ctx Ctx, w *World, p *packet.PlayerAuthInput) packet.Packet {
	m.tick++
	m.hands.originDim = w.Self.Dimension
	if !m.hands.excavation.active {
		m.hands.excavation.breaker.flushAbort(p)
	}
	m.expire()
	if m.job == nil {
		m.sortOnOpen(ctx, w)
		return p
	}
	if why := m.interrupted(w, p); why != "" {
		m.halt(ctx, w, why)
		return p
	}
	if m.walker.busy() {
		out, _ := m.walker.OnClientPacket(orgSilent{ctx}, w, p)
		if !m.walker.busy() {
			m.wait = m.tick + 3 // the game takes a moment to stand still
		}
		return out
	}
	if m.pending != nil || m.tick < m.wait || w.Self.Eating && !m.hands.excavation.active {
		return p
	}
	m.step(ctx, w, p)
	return p
}

// sortOnOpen sorts a chest once after the player opened it.
func (m *Organizer) sortOnOpen(ctx Ctx, w *World) {
	c := w.Container
	if c != m.seen {
		m.seen, m.seenAt = c, m.tick
	}
	if !m.openSort.Value || c == nil || c == m.sorted || !c.IsLootable() || !c.ContentLoaded || m.tick < m.seenAt+4 || m.conflict(w) != "" {
		return
	}
	m.sorted = c
	m.begin(w, &orgJob{kind: "sort_open", local: true, quiet: true})
}

// OnServerPacket keeps the windows the job opened away from the player's screen and notices what the
// player opens.
func (m *Organizer) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if _, drop := m.walker.OnServerPacket(orgSilent{ctx}, w, pk); drop {
		return nil, true
	}
	if m.observeWindow(ctx, w, pk) {
		if m.mgr != nil { // Find an item learns from these chests too
			if ci, ok := m.mgr.byID["chestindex"].(*ChestIndex); ok && ci.Enabled() {
				ci.OnServerPacket(ctx, w, pk)
			}
		}
		return nil, true
	}
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		if m.job != nil && !m.job.local && p.ContainerType != 0xff {
			m.halt(ctx, w, "you opened something")
		}
	case *packet.ChangeDimension:
		m.win.clicks = nil
		m.halt(ctx, w, "you changed dimension")
	case *packet.Respawn:
		m.win.clicks = nil
		m.halt(ctx, w, "you died")
	}
	return pk, false
}

// orgSilent keeps the chat lines of the parts the Organizer borrows out of the chat.
type orgSilent struct{ Ctx }

func (orgSilent) Say(string) error { return nil }
