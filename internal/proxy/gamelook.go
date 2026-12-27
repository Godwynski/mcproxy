package proxy

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/resource"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/hack"
)

const lookLeftOut = "The last join failed with Game Look on, so it was left out. Turn it off and on to try again."

// gameLook picks the pack each join gets. When a game that was offered Game Look never gets into the world,
// it hands out only the fogs until the player turns the module off and on, so a bad pack cannot lock them out.
type gameLook struct {
	failed atomic.Bool
	offers sync.Map // *minecraft.Conn -> struct{}: offered Game Look, pack exchange not finished
}

// choosePack is minecraft.ListenConfig.FetchResourcePacks. current is the pack with only the fogs.
func (p *Proxy) choosePack(_ login.IdentityData, _ login.ClientData, current []*resource.Pack) []*resource.Pack {
	want := hack.SavedGameLook(p.hacksConfigPath())
	if want == (clientpack.Options{}) {
		p.look.retry()
		return current
	}
	if p.look.failed.Load() {
		return current
	}
	pack, err := clientpack.Build(want)
	if err != nil {
		p.log.Warn("Game Look pack unavailable", "err", err)
		return current
	}
	return []*resource.Pack{pack}
}

// watchOffer is minecraft.ListenConfig.PrepareResourcePackOffer: a game that leaves before it has taken Game Look
// counts as a failed join.
func (p *Proxy) watchOffer(ctx context.Context, conn *minecraft.Conn) error {
	if !offeredGameLook(conn) {
		return nil
	}
	p.look.offers.Store(conn, struct{}{})
	context.AfterFunc(ctx, func() {
		if _, waiting := p.look.offers.LoadAndDelete(conn); waiting {
			p.lostGame(conn)
		}
	})
	return nil
}

// accepted ends watchOffer: the game has the pack. What happens next is up to handle.
func (g *gameLook) accepted(conn *minecraft.Conn) { g.offers.Delete(conn) }

// lostGame records that the game on conn never got into the world. It does nothing if it had only the fogs.
func (p *Proxy) lostGame(conn *minecraft.Conn) {
	if p.shuttingDown.Load() || !offeredGameLook(conn) {
		return
	}
	p.look.failed.Store(true)
	p.log.Warn("join failed with Game Look on; the next join gets only the fogs")
}

func (g *gameLook) retry() { g.failed.Store(false) }

// describe tells the module page about a failed join.
func (g *gameLook) describe(items []ModuleInfo) []ModuleInfo {
	if !g.failed.Load() {
		return items
	}
	for i := range items {
		if items[i].HackID == hack.GameLookID {
			items[i].Reason = lookLeftOut
		}
	}
	return items
}

// GameLookFile returns the chosen look as an .mcpack to install by hand, whether the module is on or off.
func (p *Proxy) GameLookFile() ([]byte, error) {
	return clientpack.File(hack.ChosenGameLook(p.hacksConfigPath()))
}

func offeredGameLook(conn *minecraft.Conn) bool {
	return clientpack.OptionsOf(conn.ResourcePacks()) != (clientpack.Options{})
}

// bindGameLook tells the session's module what this game was given.
func (p *Proxy) bindGameLook(s *session) {
	mod, _ := s.hacks.Module(hack.GameLookID)
	look, ok := mod.(*hack.GameLook)
	if !ok {
		return
	}
	pack, leftOut := clientpack.OptionsOf(s.client.ResourcePacks()), ""
	if pack == (clientpack.Options{}) && p.look.failed.Load() {
		leftOut = lookLeftOut
	}
	look.SetPack(pack, leftOut, p.look.retry)
	if pack.Ghosts {
		_, err := clientpack.AddGhosts(s.server.GameData()) // the same answer clientGameData got
		look.SetNoGhosts(err)
	}
	s.look = look
}

// hudPanel is what a session knows about the info panel. The panel is fed by title texts, and the game has
// room for one title, so the panel waits while a title of the server is on screen.
type hudPanel struct {
	shown     bool
	waitUntil time.Time
	times     titleTimes
}

// titleTimes is how long a title fades in, stays and fades out, in ticks.
type titleTimes struct{ in, stay, out int32 }

var defaultTitleTimes = titleTimes{10, 70, 20}

func (t titleTimes) length() time.Duration {
	return time.Duration(t.in+t.stay+t.out) * 50 * time.Millisecond
}

func (h *hudPanel) titleTimes() titleTimes {
	if h.times == (titleTimes{}) {
		return defaultTitleTimes
	}
	return h.times
}

// observe follows the titles the server shows.
func (h *hudPanel) observe(pk packet.Packet, now time.Time) {
	p, ok := pk.(*packet.SetTitle)
	if !ok {
		return
	}
	own := titleTimes{p.FadeInDuration, p.RemainDuration, p.FadeOutDuration}
	set := own.in >= 0 && own.stay > 0 && own.out >= 0
	switch p.ActionType {
	case packet.TitleActionClear:
		h.waitUntil = time.Time{}
	case packet.TitleActionReset:
		h.waitUntil, h.times = time.Time{}, titleTimes{}
	case packet.TitleActionSetDurations:
		if set {
			h.times = own
		}
	case packet.TitleActionSetTitle, packet.TitleActionSetSubtitle,
		packet.TitleActionTitleTextObject, packet.TitleActionSubtitleTextObject:
		times := h.titleTimes()
		if set {
			times = own
		}
		if until := now.Add(times.length()); until.After(h.waitUntil) {
			h.waitUntil = until
		}
	}
}

// showHUDLocked brings the HUD line up to date: in the info panel when this game has one, else on the action
// bar.
func (s *session) showHUDLocked(now time.Time) error {
	on := s.hudEnabled && s.privateAllowed
	if view, has := s.look.Panel(); on && has {
		if now.Before(s.panel.waitUntil) {
			return nil
		}
		text := s.formatHUDLocked()
		if text == "" {
			return nil
		}
		s.panel.shown = true
		return s.writePanelLocked(panelText(text, view))
	}
	if s.panel.shown && !now.Before(s.panel.waitUntil) {
		if err := s.hidePanelLocked(); err != nil {
			return err
		}
	}
	if !on || (s.hacks != nil && s.hacks.World().ActionbarBusy(hack.ActionbarHUD)) {
		return nil
	}
	if text := s.formatHUDLocked(); text != "" {
		return s.client.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: text})
	}
	return nil
}

// panelRow is how many letters fit in a row of the panel at the top of the screen.
const panelRow = 48

// panelText lays the HUD line out for the panel: one fact per line at a side of the screen, and as few rows
// as fit at the top. The jobs and warnings follow, each on its own line.
func panelText(hud string, view hack.PanelView) string {
	rows := strings.Split(hud, " | ")
	if view.Top {
		facts := rows
		rows = facts[:1:1]
		for _, fact := range facts[1:] {
			last := &rows[len(rows)-1]
			if utf8.RuneCountInString(*last)+len(" | ")+utf8.RuneCountInString(fact) <= panelRow {
				*last += " | " + fact
			} else {
				rows = append(rows, fact)
			}
		}
	}
	return strings.Join(append(rows, view.Lines...), "\n")
}

// hidePanelLocked empties the info panel, which hides it.
func (s *session) hidePanelLocked() error {
	if !s.panel.shown {
		return nil
	}
	s.panel.shown = false
	return s.writePanelLocked("")
}

func (s *session) writePanelLocked(text string) error {
	// The game keeps the times of the last title, so send the server's own along.
	times := s.panel.titleTimes()
	return s.client.WritePacket(&packet.SetTitle{
		ActionType: packet.TitleActionSetTitle, Text: clientpack.PanelKey + text,
		FadeInDuration: times.in, RemainDuration: times.stay, FadeOutDuration: times.out,
	})
}
