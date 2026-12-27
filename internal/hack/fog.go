package hack

import (
	"maps"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// fogState is the one owner of the game's fog list. The game has a single list and every PlayerFog replaces
// it, so modules only add their own fogs here, on top of what the server set.
type fogState struct {
	server []string            // the server's own list
	added  map[string][]string // module ID -> the fogs it adds
	shown  []string            // the list the game has now
}

// list is the server's fogs with the modules' on top, always in the same order.
func (f *fogState) list() []string {
	out := slices.Clone(f.server)
	for _, id := range slices.Sorted(maps.Keys(f.added)) {
		out = append(out, f.added[id]...)
	}
	return out
}

// SetFog makes fogs the ones module id adds (none takes its fogs away) and tells the game if that changes
// anything, so it can be called every tick.
func (w *World) SetFog(ctx Ctx, id string, fogs ...string) error {
	f := &w.fog
	if _, has := f.added[id]; !has && len(fogs) == 0 {
		return nil
	}
	if f.added == nil {
		f.added = map[string][]string{}
	}
	if len(fogs) == 0 {
		delete(f.added, id)
	} else {
		f.added[id] = fogs
	}
	want := f.list()
	if slices.Equal(want, f.shown) {
		return nil
	}
	if err := ctx.SendToClient(&packet.PlayerFog{Stack: want}); err != nil {
		return err
	}
	f.shown = want
	return nil
}

// passFog follows the server's fog and returns the packet the game should get instead of pk.
func (w *World) passFog(pk packet.Packet) packet.Packet {
	f := &w.fog
	switch p := pk.(type) {
	case *packet.ChangeDimension:
		// The game drops its fogs here. Modules add theirs again on their next tick.
		f.added, f.shown = nil, nil
	case *packet.PlayerFog:
		f.server = slices.Clone(p.Stack)
		f.shown = f.list()
		if len(f.added) > 0 {
			return &packet.PlayerFog{Stack: slices.Clone(f.shown)}
		}
	}
	return pk
}
