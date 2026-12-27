package hack

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/organize"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// step takes the job one tick further.
func (m *Organizer) step(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	switch m.job.kind {
	case "scan":
		m.scanStep(ctx, w, p)
	case "run":
		m.runStep(ctx, w, p)
	case "unload", "restock":
		m.nearStep(ctx, w, p)
	default:
		m.localStep(ctx, w)
	}
}

var orgNothingToDo = map[string]string{
	"sort_inventory": "Your inventory is in order.",
	"sort_open":      "This chest is in order.",
	"put_matching":   "You carry nothing that this chest already holds.",
	"put_all":        "You carry nothing to put in here, or the chest is full.",
	"take_all":       "There is nothing to take, or your inventory is full.",
	"restore_hotbar": "Your hotbar is as you saved it.",
	"drop_junk":      "You carry no junk.",
}

// localStep sorts and moves without a click: the inventory, or the chest the player has open.
func (m *Organizer) localStep(ctx Ctx, w *World) {
	j := m.job
	if orgNeedsChest(j.kind) && (w.Container == nil || w.Container != j.window) {
		m.halt(ctx, w, "the chest was closed")
		return
	}
	m.activity = "Moving items"
	switch m.work(ctx, w, func() []organize.Move { return m.localMoves(w, j.kind) }) {
	case orgBlocked:
		m.halt(ctx, w, "the server refused the moves")
	case orgDone:
		if j.moved == 0 {
			m.finish(ctx, w, orgNothingToDo[j.kind])
			return
		}
		m.finish(ctx, w, "Done, "+Count(j.moved, "move")+".")
	}
}

func orgNeedsChest(kind string) bool {
	return slices.Contains([]string{"sort_open", "put_matching", "put_all", "take_all"}, kind)
}

// orgSide names the container in the moves of organize.Sort.
func orgSide(moves []organize.Move, side string) []organize.Move {
	for i := range moves {
		moves[i].From.Container, moves[i].To.Container = side, side
	}
	return moves
}

func (m *Organizer) localMoves(w *World, kind string) []organize.Move {
	inv := m.inventory(w)
	switch kind {
	case "sort_inventory":
		for i := range min(9, len(inv)) {
			inv[i].Fixed = inv[i].Fixed || !m.hotbar.Value
		}
		return orgSide(organize.Sort(inv, organize.SortBy(m.order.Value)), "inv")
	case "sort_open":
		return orgSide(organize.Sort(m.box(w), organize.SortBy(m.order.Value)), "box")
	case "put_matching":
		return organize.Matching(orgFit(inv, isShulkerBox(w.Container.Block)), m.box(w), m.kept())
	case "put_all":
		return organize.Deposit(orgFit(inv, isShulkerBox(w.Container.Block)), m.box(w), organize.Rule{Mode: "overflow"}, m.kept())
	case "take_all":
		return organize.Restock(inv, m.box(w), orgEverything(inv, m.box(w)))
	case "restore_hotbar":
		return m.hotbarMoves(inv)
	case "drop_junk":
		return m.junkMoves(w, inv)
	}
	return nil
}

// orgFit keeps shulker boxes in the inventory when the target is a shulker box itself.
func orgFit(inv []organize.Item, intoShulker bool) []organize.Item {
	for i := range inv {
		inv[i].Fixed = inv[i].Fixed || intoShulker && isShulkerBox(inv[i].Name)
	}
	return inv
}

// orgEverything is the kit of somebody who wants all that is in box on top of what they carry.
func orgEverything(inv, box []organize.Item) map[string]int {
	want := map[string]int{}
	for _, it := range box {
		if it.Count > 0 && !it.Fixed {
			want[it.Name] += it.Count
		}
	}
	for _, it := range inv {
		if want[it.Name] > 0 {
			want[it.Name] += it.Count
		}
	}
	return want
}

// hotbarMoves puts the saved items back into their hotbar slots: the very same item when it is there,
// else the largest stack with that name.
func (m *Organizer) hotbarMoves(inv []organize.Item) []organize.Move {
	var out []organize.Move
	settled := map[int]bool{}
	for h, want := range m.saved.Hotbar {
		settled[h] = h < len(inv) && want.Name != "" && inv[h].Name == want.Name
	}
	for h, want := range m.saved.Hotbar {
		if h >= min(9, len(inv)) || want.Name == "" || settled[h] || inv[h].Fixed {
			continue
		}
		best := -1
		for i, it := range inv {
			if it.Name != want.Name || it.Fixed || settled[i] {
				continue
			}
			same, bestSame := it.Key == want.Key, best >= 0 && inv[best].Key == want.Key
			if best < 0 || same && !bestSame || same == bestSame && it.Count > inv[best].Count {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		out = append(out, organize.Move{From: organize.Ref{Container: "inv", Slot: best}, To: organize.Ref{Container: "inv", Slot: h}, Count: inv[best].Count, Swap: inv[h].Count > 0})
		inv[best], inv[h] = inv[h], inv[best]
		settled[h] = true
	}
	return out
}

// junkConfirmed lets the second press of the junk key through. The first one says what would go: a key is
// pressed by accident sooner than the button on the page, and nothing brings the items back.
func (m *Organizer) junkConfirmed(ctx Ctx, w *World) bool {
	if ctx == nil || w == nil || m.job != nil || !m.junk.Value || len(m.saved.Junk) == 0 {
		return true // there is nothing to ask: control says why
	}
	count := map[string]int{}
	for _, mv := range m.junkMoves(w, m.inventory(w)) {
		count[plainName(w.ItemName(w.Inventory[mv.From.Slot]))] += mv.Count
	}
	var parts []string
	for name, n := range count {
		parts = append(parts, fmt.Sprintf("%d %s", n, name))
	}
	slices.Sort(parts)
	junk := strings.Join(parts, ", ")
	if junk == "" {
		m.report(ctx, orgNothingToDo["drop_junk"])
		return false
	}
	if junk == m.asked && time.Now().Before(m.askTill) {
		m.asked = ""
		return true
	}
	m.asked, m.askTill = junk, time.Now().Add(toolConfirmTime)
	_ = ctx.Say("Organizer: This throws away " + junk + ". Press again within 10 seconds to do it.")
	return false
}

// junkMoves throws away listed items. Anything enchanted, named or worn carries data and stays, and so does
// what the kit asks for.
func (m *Organizer) junkMoves(w *World, inv []organize.Item) []organize.Move {
	var out []organize.Move
	kept, have := m.kept(), map[string]int{}
	for _, it := range inv {
		have[it.Name] += it.Count
	}
	for i, it := range inv {
		if it.Count > 0 && !it.Fixed && !kept.Slots[i] && slices.Contains(m.saved.Junk, it.Name) && orgPlain(w.Inventory[i]) && have[it.Name]-it.Count >= m.saved.Kit[it.Name] {
			have[it.Name] -= it.Count
			out = append(out, organize.Move{From: organize.Ref{Container: "inv", Slot: i}, To: organize.Ref{Container: orgDrop}, Count: it.Count})
		}
	}
	return out
}

// orgPlain reports an item without enchantments, name, wear, contents or any other data of its own.
func orgPlain(it protocol.ItemInstance) bool {
	for key, v := range it.Stack.NBTData {
		if key != "Damage" || v != int32(0) {
			return false
		}
	}
	return true
}
